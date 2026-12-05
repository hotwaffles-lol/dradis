// Command dradis runs the DRADIS server.
//
//	dradis serve   start the web server (configured by DRADIS_* environment variables; see
//	               internal/config)
//
// Logs are JSON lines on stderr.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hotwaffles-lol/dradis/internal/config"
	"github.com/hotwaffles-lol/dradis/internal/logging"
	"github.com/hotwaffles-lol/dradis/internal/store"
	"github.com/hotwaffles-lol/dradis/internal/web"
)

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2

	// How long in-flight requests get to finish after SIGINT/SIGTERM. Under Docker's default
	// 10 s grace period before SIGKILL, leaving time to close the database.
	shutdownTimeout = 8 * time.Second

	usage = "usage: dradis serve"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, stderr io.Writer) int {
	if len(args) != 1 || args[0] != "serve" {
		// If stderr itself can't be written, there's nowhere left to report that.
		_, _ = fmt.Fprintln(stderr, usage)
		return exitUsage
	}
	logger := logging.New(stderr)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Restore default signal handling once the first signal arrives, so if graceful shutdown
	// hangs, a second Ctrl-C kills the process.
	go func() {
		<-ctx.Done()
		stop()
	}()

	cfg, err := config.Load(os.LookupEnv)
	if err != nil {
		logger.Error("invalid configuration", "error", err)
		return exitError
	}
	// Listen before anything else, so a port already in use fails startup cleanly.
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.ListenAddr)
	if err != nil {
		logger.Error("can't listen", "error", err)
		return exitError
	}
	if err := serve(ctx, logger, cfg, listener, shutdownTimeout); err != nil {
		logger.Error("dradis stopped with an error", "error", err)
		return exitError
	}
	return exitOK
}

// serve runs the server on listener until ctx is cancelled, then shuts down gracefully and
// closes the database. It closes listener.
func serve(ctx context.Context, logger *slog.Logger, cfg config.Config, listener net.Listener,
	shutdownTimeout time.Duration) error {
	for _, warning := range cfg.Warnings() {
		logger.Warn(warning)
	}

	db, err := store.Open(ctx, cfg.DataDir)
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	defer func() {
		if err := db.Close(); err != nil {
			logger.Error("close database", "error", err)
		}
	}()
	warnIfDataDirOpen(logger, cfg.DataDir)

	app, err := web.NewServer(cfg, db, logger)
	if err != nil {
		return errors.Join(fmt.Errorf("load templates: %w", err), listener.Close())
	}
	logger.Info("listening", "addr", listener.Addr().String(),
		"base_url", cfg.BaseURL.String(), "data_dir", cfg.DataDir)
	return serveHTTP(ctx, logger, listener, app.Handler(), shutdownTimeout)
}

// serveHTTP serves handler on listener until ctx is cancelled, then stops accepting
// connections and waits up to shutdownTimeout for in-flight requests.
//
// If they don't finish in time, their request contexts are cancelled and their connections
// closed, so handlers waiting on the database or the network give up before the caller
// closes the database. Go can't stop a goroutine from outside, so a handler that ignores
// its context can still be running when this returns.
func serveHTTP(ctx context.Context, logger *slog.Logger, listener net.Listener,
	handler http.Handler, shutdownTimeout time.Duration) error {
	// Every request context derives from this, so cancelling it reaches every handler. The
	// deferred cancel runs before serveHTTP returns, so before the caller closes the database.
	handlerCtx, cancelHandlers := context.WithCancel(context.Background())
	defer cancelHandlers()
	httpServer := web.NewHTTPServer(listener.Addr().String(), handler, logger)
	httpServer.BaseContext = func(net.Listener) context.Context { return handlerCtx }

	serveErr := make(chan error, 1)
	go func() { serveErr <- httpServer.Serve(listener) }()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		return errors.Join(fmt.Errorf("shutdown: %w", err), httpServer.Close())
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	logger.Info("stopped")
	return nil
}

// warnIfDataDirOpen warns when other accounts can read or enter the data directory. store.Open
// creates it 0700 but leaves an existing directory's permissions alone.
func warnIfDataDirOpen(logger *slog.Logger, dir string) {
	info, err := os.Stat(dir)
	if err != nil {
		logger.Warn("can't check data directory permissions", "error", err)
		return
	}
	if info.Mode().Perm()&0o077 != 0 {
		logger.Warn("data directory is accessible to other accounts; run chmod 700 on it",
			"data_dir", dir, "mode", fmt.Sprintf("%#o", info.Mode().Perm()))
	}
}
