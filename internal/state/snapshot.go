package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/chasebank87/PourOver/internal/paths"
)

// ErrNothingToSnapshot is returned by WriteLocalSnapshot when the state
// directory holds neither lock.json nor last-plan.json. No snapshot directory
// is created in that case.
var ErrNothingToSnapshot = errors.New("nothing to back up: no lock.json or last-plan.json yet (run apply first)")

// snapshotFiles are the state files copied into a snapshot, in order.
var snapshotFiles = []string{"lock.json", "last-plan.json"}

// WriteLocalSnapshot copies current lock.json and last-plan.json into
// stateDir/snapshots/<timestamp>/ and returns that directory. When neither
// file exists it returns an error wrapping ErrNothingToSnapshot and creates
// nothing.
func WriteLocalSnapshot(stateDir string, at time.Time) (string, error) {
	contents := make(map[string][]byte, len(snapshotFiles))
	for _, base := range snapshotFiles {
		data, err := os.ReadFile(filepath.Join(stateDir, base))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return "", fmt.Errorf("read %s: %w", base, err)
		}
		contents[base] = data
	}
	if len(contents) == 0 {
		return "", fmt.Errorf("snapshot %s: %w", stateDir, ErrNothingToSnapshot)
	}

	name := at.UTC().Format("2006-01-02T15-04-05Z")
	dest := filepath.Join(paths.SnapshotsDir(stateDir), name)
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return "", fmt.Errorf("create snapshot dir: %w", err)
	}
	for _, base := range snapshotFiles {
		data, ok := contents[base]
		if !ok {
			continue
		}
		if err := os.WriteFile(filepath.Join(dest, base), data, 0o644); err != nil {
			return "", fmt.Errorf("write snapshot %s: %w", base, err)
		}
	}
	return dest, nil
}
