package tui

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync"
)

// terminalController is the part of *tea.Program used to hand the terminal
// to an interactive child (sudo's Password: prompt) and take it back.
type terminalController interface {
	ReleaseTerminal() error
	RestoreTerminal() error
}

// terminal hands the TTY from Bubble Tea to a sudo prompt and back. The
// engine calls BeforeAuth right before `sudo -v`; release gives the prompt a
// clean, cooked terminal. The engine has no "after auth" hook, so the next
// thing the engine reports (progress line, phase, confirm prompt, done)
// restores the TUI first: the engine runs on one goroutine, so that event
// can only come after sudo returned.
//
// A nil *terminal (tests, models built without Run) is a no-op.
type terminal struct {
	mu       sync.Mutex
	ctl      terminalController
	out      io.Writer
	released bool
	stopSig  func()
}

func newTerminal(ctl terminalController) *terminal {
	return &terminal{ctl: ctl, out: os.Stderr}
}

func (t *terminal) setController(ctl terminalController) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.ctl = ctl
	t.mu.Unlock()
}

// release hands the terminal over for an interactive prompt. While it is
// released, Ctrl-C (SIGINT, since the TTY is no longer raw) calls
// onInterrupt so a cancelled password prompt also cancels the run.
func (t *terminal) release(note string, onInterrupt func()) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ctl == nil || t.released {
		return
	}
	if err := t.ctl.ReleaseTerminal(); err != nil {
		return
	}
	t.released = true
	if note != "" && t.out != nil {
		fmt.Fprintf(t.out, "\n%s\n", note)
	}
	if onInterrupt != nil {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, os.Interrupt)
		done := make(chan struct{})
		go func() {
			select {
			case <-ch:
				onInterrupt()
			case <-done:
			}
		}()
		t.stopSig = func() {
			signal.Stop(ch)
			close(done)
		}
	}
}

// restore gives the terminal back to Bubble Tea if it was released.
func (t *terminal) restore() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.released {
		return
	}
	t.released = false
	if t.stopSig != nil {
		t.stopSig()
		t.stopSig = nil
	}
	if t.ctl != nil {
		_ = t.ctl.RestoreTerminal()
	}
}

func (t *terminal) isReleased() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.released
}

// sudoCached reports whether sudo can run without a password right now
// (cached timestamp or NOPASSWD), so the TUI can skip the handoff flicker.
// Tests replace it.
var sudoCached = func(ctx context.Context) bool {
	cmd := exec.CommandContext(ctx, "sudo", "-n", "-v")
	return cmd.Run() == nil
}

const sudoHandoffNote = "PourOver needs administrator access. Enter your password below (Ctrl-C cancels the run); the TUI resumes afterwards."
