package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
			t.Errorf("mode %o: warned = %v, want %v: %s", tt.perm, warned, tt.wantWarn, buf.String())
		}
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
