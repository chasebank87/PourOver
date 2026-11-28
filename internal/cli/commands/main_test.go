package commands

import (
	"context"
	"os"
	"testing"

	"github.com/chasebank87/PourOver/internal/exec"
)

// TestMain stubs `sudo -v` so cask install/remove tests never prompt for (or
// wait on) a real admin password.
func TestMain(m *testing.M) {
	restore := exec.StubSudoForTesting(func(context.Context, func()) error { return nil })
	code := m.Run()
	restore()
	os.Exit(code)
}
