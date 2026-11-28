package generation_test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/generation"
)

// withTimeout fails the test if fn does not return promptly (a FIFO open or
// read would block forever).
func withTimeout(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("blocked on a FIFO")
	}
}

func TestDiscoverFiles_FIFOTargetIsBlockedWithoutReading(t *testing.T) {
	target := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(target, 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	withTimeout(t, func() {
		statuses, err := generation.DiscoverFiles([]generation.FileEntry{{
			Target: target, Hash: generation.HashBytes([]byte("x")), Mode: "0644", Kind: generation.FileKindLink,
		}})
		if err != nil {
			t.Error(err)
			return
		}
		if statuses[0].Kind != generation.FileStatusBlocked {
			t.Errorf("kind = %q, want blocked", statuses[0].Kind)
		}
	})
	withTimeout(t, func() {
		if _, err := generation.HashFile(target); err == nil {
			t.Error("HashFile on a FIFO succeeded")
		}
	})
}

func TestBuild_FIFOSourceIsAnErrorNotAHang(t *testing.T) {
	root := t.TempDir()
	cfg := filepath.Join(root, "cfg")
	if err := os.MkdirAll(filepath.Join(cfg, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(cfg, "config", "fifo"), 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	m := config.Manifest{Files: config.Files{
		Links: []config.FileLink{{Source: "config/fifo", Target: filepath.Join(root, "home", "fifo")}},
	}}
	withTimeout(t, func() {
		_, err := generation.Build(filepath.Join(root, "state"), cfg, m, time.Now())
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("Build err = %v, want not a regular file", err)
		}
	})
}
