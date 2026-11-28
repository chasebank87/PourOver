package discovery

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run must not write to the shared Stdout/Stderr writer from more than one
// goroutine at a time, and the heartbeat must be stopped before Run returns.
// Run under -race.
func TestExecRunner_MutationSharedWriterNoRace(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-brew")
	content := "#!/bin/sh\ni=0\nwhile [ $i -lt 200 ]; do echo out$i; echo err$i >&2; i=$((i+1)); done\nsleep 0.06\n"
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r := &ExecRunner{
		Path:              script,
		MutationTimeout:   5 * time.Second,
		IdleTimeout:       -1,
		HeartbeatInterval: 5 * time.Millisecond,
		Stdin:             strings.NewReader(""),
		Stdout:            &out,
		Stderr:            &out,
	}
	if _, err := r.Run(context.Background(), "install", "pkg"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	// Reading out here races with any heartbeat write that outlives Run.
	got := out.String()
	if !strings.Contains(got, "out199") || !strings.Contains(got, "err199") {
		t.Fatalf("missing output: %q", got)
	}
}

func TestStartBrewHeartbeat_StopWaitsForGoroutine(t *testing.T) {
	var buf bytes.Buffer
	w := newActivityWriter(&buf)
	stop := startBrewHeartbeat(w, []string{"install", "x"}, time.Millisecond)
	time.Sleep(10 * time.Millisecond)
	stop()
	n := buf.Len()
	time.Sleep(10 * time.Millisecond)
	if buf.Len() != n {
		t.Fatal("heartbeat wrote after stop returned")
	}
	stop() // idempotent
}
