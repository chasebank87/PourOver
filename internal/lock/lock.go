// Package lock serializes PourOver runs that mutate the system or state dir
// (apply, upgrade, build, restore, import, rollback, files unmanage, config
// git restore, backup, backups restore/prune) with an exclusive, non-blocking
// flock on a file in the state directory.
package lock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// FileName is the run lock file created inside the state directory. It is
// separate from lock.json (the applied-state record).
const FileName = "run.lock"

// BusyError reports that another process holds the run lock.
type BusyError struct {
	Path string
	PID  int // 0 when the holder's pid could not be read
}

func (e *BusyError) Error() string {
	if e.PID > 0 {
		return fmt.Sprintf("another pourover run is in progress (pid %d)", e.PID)
	}
	return "another pourover run is in progress"
}

// Lock is a held run lock. Release it when the run ends; process exit also
// releases it.
type Lock struct {
	f    *os.File
	path string
}

// Path returns the lock file path for stateDir.
func Path(stateDir string) string {
	return filepath.Join(stateDir, FileName)
}

// Acquire takes the exclusive run lock in stateDir (created if missing). It
// never blocks: when another process holds the lock it returns a *BusyError
// naming that process's pid.
func Acquire(stateDir string) (*Lock, error) {
	if stateDir == "" {
		return nil, errors.New("run lock: state directory required")
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return nil, fmt.Errorf("run lock: create state dir: %w", err)
	}
	path := Path(stateDir)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, fmt.Errorf("run lock: open %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, &BusyError{Path: path, PID: readPID(path)}
		}
		return nil, fmt.Errorf("run lock: flock %s: %w", path, err)
	}
	// Record our pid for contenders. Best effort: the flock is what matters.
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	}
	return &Lock{f: f, path: path}, nil
}

// Release drops the lock. It is safe to call on a nil Lock and more than once.
func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	f := l.f
	l.f = nil
	// Clear the pid so a stale file does not name a finished process.
	_ = f.Truncate(0)
	unlockErr := syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	closeErr := f.Close()
	return errors.Join(unlockErr, closeErr)
}

func readPID(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}
