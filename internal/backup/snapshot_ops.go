package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/state"
)

// SnapshotResult describes a local snapshot and optional iCloud mirror destination.
type SnapshotResult struct {
	LocalSnapshot string
	MirroredTo    string
}

// SnapshotAndMirror writes a local snapshot and mirrors it to iCloud when enabled
// and available. Disabled or unavailable iCloud leaves MirroredTo empty (not an error).
func SnapshotAndMirror(stateDir string, m config.Manifest, at time.Time) (SnapshotResult, error) {
	local, err := state.WriteLocalSnapshot(stateDir, at)
	if err != nil {
		return SnapshotResult{}, err
	}
	result := SnapshotResult{LocalSnapshot: local}

	icloud, enabled, err := ResolveICloudDir(m)
	if err != nil {
		return result, err
	}
	if !enabled {
		return result, nil
	}
	mirrored, err := MirrorSnapshot(local, icloud)
	if err != nil {
		return result, err
	}
	result.MirroredTo = mirrored
	return result, nil
}

// restoreFiles are the state files a snapshot may hold, in restore order.
// Keep in sync with the file list in state.WriteLocalSnapshot.
var restoreFiles = []string{"lock.json", "last-plan.json"}

// ErrEmptySnapshot is returned when a snapshot directory holds none of the
// expected state files.
var ErrEmptySnapshot = errors.New("snapshot contains no lock.json or last-plan.json")

// RestoreReport lists which state files a restore copied and which the
// snapshot did not contain.
type RestoreReport struct {
	Restored []string
	Missing  []string
}

// Partial reports whether some expected files were absent from the snapshot.
func (r RestoreReport) Partial() bool { return len(r.Restored) > 0 && len(r.Missing) > 0 }

// Warning returns a user-facing warning for a partial restore, or "" when the
// snapshot held every expected file.
func (r RestoreReport) Warning() string {
	if !r.Partial() {
		return ""
	}
	return fmt.Sprintf("partial snapshot: %s not in snapshot; existing copy left unchanged", strings.Join(r.Missing, ", "))
}

// RestoreSnapshot copies lock.json and last-plan.json from snapshotDir into
// stateDir. It refuses (ErrEmptySnapshot) when the snapshot holds neither file.
// A partial snapshot restores what it has; use RestoreSnapshotReport to learn
// which files were missing.
func RestoreSnapshot(snapshotDir, stateDir string) error {
	_, err := RestoreSnapshotReport(snapshotDir, stateDir)
	return err
}

// RestoreSnapshotReport is RestoreSnapshot that also reports which files were
// restored and which were missing from the snapshot. All present files are
// read before anything is written, so a read error leaves stateDir untouched.
func RestoreSnapshotReport(snapshotDir, stateDir string) (RestoreReport, error) {
	var report RestoreReport
	info, err := os.Stat(snapshotDir)
	if err != nil {
		return report, fmt.Errorf("snapshot: %w", err)
	}
	if !info.IsDir() {
		return report, fmt.Errorf("snapshot %s is not a directory", snapshotDir)
	}
	contents := make(map[string][]byte, len(restoreFiles))
	for _, base := range restoreFiles {
		data, err := os.ReadFile(filepath.Join(snapshotDir, base))
		if err != nil {
			if os.IsNotExist(err) {
				report.Missing = append(report.Missing, base)
				continue
			}
			return RestoreReport{}, fmt.Errorf("read %s: %w", base, err)
		}
		contents[base] = data
	}
	if len(contents) == 0 {
		return RestoreReport{}, fmt.Errorf("snapshot %s: %w", snapshotDir, ErrEmptySnapshot)
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return RestoreReport{}, fmt.Errorf("state dir: %w", err)
	}
	for _, base := range restoreFiles {
		data, ok := contents[base]
		if !ok {
			continue
		}
		if err := writeBytesAtomic(filepath.Join(stateDir, base), data); err != nil {
			return report, fmt.Errorf("restore %s: %w", base, err)
		}
		report.Restored = append(report.Restored, base)
	}
	return report, nil
}

// snapshotHasState reports whether dir holds at least one expected state file.
func snapshotHasState(dir string) bool {
	for _, base := range restoreFiles {
		if info, err := os.Stat(filepath.Join(dir, base)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func writeBytesAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// LatestSnapshot returns the newest snapshot directory under stateDir/snapshots
// that holds at least one expected state file. Empty snapshot directories are
// skipped.
func LatestSnapshot(stateDir string) (string, error) {
	dir := paths.SnapshotsDir(stateDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("list snapshots: %w", err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return "", fmt.Errorf("no snapshots in %s", dir)
	}
	sort.Strings(names)
	for i := len(names) - 1; i >= 0; i-- {
		p := filepath.Join(dir, names[i])
		if snapshotHasState(p) {
			return p, nil
		}
	}
	return "", fmt.Errorf("no usable snapshots in %s: all %d snapshot directories are empty", dir, len(names))
}

// ResolveSnapshotPath returns an explicit snapshot path, or the latest under stateDir
// or under iCloud when fromICloud is true.
func ResolveSnapshotPath(stateDir string, m config.Manifest, explicit string, fromICloud bool) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	if fromICloud {
		icloud, enabled, err := ResolveICloudDir(m)
		if err != nil {
			return "", err
		}
		if !enabled {
			return "", fmt.Errorf("iCloud backup is not enabled or unavailable")
		}
		// LatestSnapshot expects a state-like root containing snapshots/
		return LatestSnapshot(icloud)
	}
	return LatestSnapshot(stateDir)
}
