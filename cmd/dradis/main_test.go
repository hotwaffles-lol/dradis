package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hotwaffles-lol/dradis/internal/config"
	"github.com/hotwaffles-lol/dradis/internal/logging"
)

func TestWarnIfDataDirOpen(t *testing.T) {
	for _, tt := range []struct {
		perm     os.FileMode
		wantWarn bool
	}{
		{0o700, false},
		{0o750, true},
		{0o755, true},
		{0o701, true},
	} {
		t.Run(fmt.Sprintf("%#o", tt.perm), func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "data")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			// Chmod, not Mkdir's mode, so the umask doesn't interfere.
			if err := os.Chmod(dir, tt.perm); err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			warnIfDataDirOpen(logging.New(&buf), dir)
			warned := strings.Contains(buf.String(), `"level":"WARN"`)
			if warned != tt.wantWarn {
				t.Errorf("warned = %v, want %v: %s", warned, tt.wantWarn, buf.String())
			}
		})
	}
}

func TestRunUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"nope"}} {
		var stderr bytes.Buffer
		if code := run(args, &stderr); code != exitUsage {
			t.Errorf("run(%v) = %d, want %d", args, code, exitUsage)
		}
		if !strings.Contains(stderr.String(), "usage: dradis serve") {
			t.Errorf("run(%v) stderr = %q, want usage", args, stderr.String())
		}
	}
}

// syncBuffer is a bytes.Buffer safe to write from the server's goroutines while the test
// reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// testClient has a timeout, unlike http.DefaultClient, so a hung server fails the test
// instead of hanging it.
func testClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Second}
}

func listenLocal(t *testing.T) net.Listener {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	return listener
}

// The whole life of `dradis serve`: start, answer a request, stop cleanly on cancel.
func TestServeStartsAndStopsCleanly(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	cfg, err := config.Load(func(key string) (string, bool) {
		if key == "DRADIS_DATA_DIR" {
			return dataDir, true
		}
		return "", false
	})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	listener := listenLocal(t)
	var logs syncBuffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, logging.New(&logs), cfg, listener, shutdownTimeout) }()

	// The listener is already open, so this connects even if Serve hasn't started yet.
	req, err := http.NewRequestWithContext(t.Context(),
		"GET", "http://"+listener.Addr().String()+"/healthz", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Host = cfg.BaseURL.Host // the port differs, and the Host check wants an exact match
	resp, err := testClient().Do(req)
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "ok\n" {
		t.Fatalf("GET /healthz = %d %q, %v; want 200 ok", resp.StatusCode, body, err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve returned %v, want nil", err)
		}
	case <-time.After(shutdownTimeout + time.Second):
		t.Fatal("serve didn't return after cancel")
	}
	if !strings.Contains(logs.String(), `"msg":"stopped"`) {
		t.Errorf("no clean stop logged: %s", logs.String())
	}
}

// A handler still running when the shutdown timeout expires has its context cancelled, so
// it stops before the database is closed under it.
func TestServeHTTPCancelsHandlersAfterShutdownTimeout(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	slow := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(cancelled)
	})
	listener := listenLocal(t)
	var logs syncBuffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serveHTTP(ctx, logging.New(&logs), listener, slow, 50*time.Millisecond) }()

	// A POST whose body the handler never reads: net/http then has no background read on the
	// connection, so closing the connection alone wouldn't cancel the request context. Only
	// the cancelled base context does.
	req, err := http.NewRequestWithContext(t.Context(), "POST",
		"http://"+listener.Addr().String()+"/", strings.NewReader("unread body"))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	go func() {
		// The request fails when the server closes the connection, which is expected.
		resp, err := testClient().Do(req)
		if err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("handler never started")
	}

	cancel()
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("handler's context was never cancelled")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("serveHTTP returned %v, want the shutdown deadline error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serveHTTP didn't return")
	}
}
