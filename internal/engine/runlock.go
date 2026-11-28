package engine

import (
	"fmt"

	"github.com/chasebank87/PourOver/internal/lock"
	"github.com/chasebank87/PourOver/internal/paths"
)

// AcquireRunLock takes the exclusive, non-blocking run lock in stateDir
// (empty → paths.DefaultStateDir) for a mutating run: apply, upgrade, build,
// restore, import, rollback, files unmanage, config git restore, backup
// (snapshot) and backups restore/prune. On contention it fails fast with a
// *lock.BusyError ("another pourover run is in progress (pid N)"). Read-only
// commands (plan, dry runs, doctor) do not need it. Release the lock when the
// run ends; CLI and TUI should take it once per run, around plan + apply +
// finalize.
func AcquireRunLock(stateDir string) (*lock.Lock, error) {
	if stateDir == "" {
		var err error
		stateDir, err = paths.DefaultStateDir()
		if err != nil {
			return nil, fmt.Errorf("state directory: %w", err)
		}
	}
	return lock.Acquire(stateDir)
}
