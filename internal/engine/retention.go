package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/state"
)

// Retention limits, applied automatically after every successful apply (see
// ApplyRetention). Keep every retention number here.
const (
	// RetainGenerations is how many distinct activated generations (most
	// recently activated) apply keeps besides the current one (see
	// PruneGenerations).
	RetainGenerations = generation.DefaultKeep
	// RetainUnactivatedGenerations is how many never-activated generations
	// (build-only, failed or declined applies) apply and build keep.
	RetainUnactivatedGenerations = generation.DefaultKeepUnactivated
	// RetainSnapshots is how many local state snapshots are kept.
	RetainSnapshots = 20
	// RetainHistory is how many apply/rollback/upgrade history records are kept.
	RetainHistory = 50
	// RetainFileBackupAge is how long file backups are kept. The newest
	// backup of each target is kept whatever its age.
	RetainFileBackupAge = 90 * 24 * time.Hour
	// RetainFileBackupsPerTarget is how many of each target's newest backups
	// are always kept.
	RetainFileBackupsPerTarget = 1
)

// PruneGenerations deletes old generations (see generation.Prune): it keeps
// the current generation, the RetainGenerations most recently activated
// distinct generations and the RetainUnactivatedGenerations newest
// never-activated ones. When the activated set cannot be read (history or
// activations.json unreadable) it deletes nothing and returns an error, so a
// rollback target is never pruned as "never activated". Callers hold the
// run lock.
func PruneGenerations(stateDir string) error {
	// An interrupted activations.json repair means the log may not know every
	// activated generation yet; only the next apply finishes the repair.
	if activationRepairPending(stateDir) {
		return fmt.Errorf("skipped: activation log repair is pending (finished by the next apply)")
	}
	activated, order, err := pruneActivations(stateDir)
	if err != nil {
		return fmt.Errorf("skipped: cannot tell which generations were activated: %w", err)
	}
	return generation.Prune(stateDir, generation.PruneOptions{
		Activated:       activated,
		ActivationOrder: order,
		KeepActivated:   RetainGenerations,
		KeepUnactivated: RetainUnactivatedGenerations,
	})
}

// RetentionResult reports what ApplyRetention removed.
type RetentionResult struct {
	Snapshots   []string           // removed snapshot dirs
	History     []string           // removed history file names
	FileBackups []FileBackupRecord // removed file backups
}

// ApplyRetention removes state older than the retention limits: snapshots
// beyond RetainSnapshots, history records beyond RetainHistory, and file
// backups older than RetainFileBackupAge (keeping each target's newest).
// Generations are pruned separately when one is activated. Every step runs;
// errors are joined. Callers hold the run lock.
func ApplyRetention(stateDir string, now time.Time) (RetentionResult, error) {
	var res RetentionResult
	var errs []error
	if stateDir == "" {
		return res, nil
	}
	snaps, err := pruneSnapshots(stateDir, RetainSnapshots)
	res.Snapshots = snaps
	if err != nil {
		errs = append(errs, err)
	}
	hist, err := pruneHistory(stateDir, RetainHistory)
	res.History = hist
	if err != nil {
		errs = append(errs, err)
	}
	pr, err := PruneFileBackups(stateDir, FileBackupPruneOptions{
		Keep:      RetainFileBackupsPerTarget,
		OlderThan: RetainFileBackupAge,
		Now:       now,
	})
	res.FileBackups = pr.Removed
	if err != nil {
		errs = append(errs, err)
	}
	return res, errors.Join(errs...)
}

// snapshotLayouts are the snapshot directory name formats (UTC).
var snapshotLayouts = []string{"2006-01-02T15-04-05Z", "2006-01-02T15-04-05.000000000Z"}

func parseSnapshotName(name string) (time.Time, bool) {
	for _, layout := range snapshotLayouts {
		if t, err := time.Parse(layout, name); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// pruneSnapshots keeps the newest keep snapshot dirs. Dirs whose names are
// not snapshot timestamps are never touched.
func pruneSnapshots(stateDir string, keep int) ([]string, error) {
	dir := paths.SnapshotsDir(stateDir)
	ents, err := os.ReadDir(dir)
	if err != nil {
		if missingDir(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("list snapshots: %w", err)
	}
	type snap struct {
		name string
		at   time.Time
	}
	var snaps []snap
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		if at, ok := parseSnapshotName(e.Name()); ok {
			snaps = append(snaps, snap{e.Name(), at})
		}
	}
	if len(snaps) <= keep {
		return nil, nil
	}
	sort.SliceStable(snaps, func(i, j int) bool { return snaps[i].at.After(snaps[j].at) })
	var removed []string
	var errs []error
	for _, s := range snaps[keep:] {
		p := filepath.Join(dir, s.name)
		if err := os.RemoveAll(p); err != nil {
			errs = append(errs, fmt.Errorf("remove snapshot %s: %w", p, err))
			continue
		}
		removed = append(removed, p)
	}
	return removed, errors.Join(errs...)
}

// pruneHistory keeps the newest keep history records. Files whose names are
// not history stamps are never touched.
func pruneHistory(stateDir string, keep int) ([]string, error) {
	dir := paths.HistoryDir(stateDir)
	ents, err := os.ReadDir(dir)
	if err != nil {
		if missingDir(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("list history: %w", err)
	}
	var names []string
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if _, _, ok := state.ParseHistoryFileName(e.Name()); ok {
			names = append(names, e.Name())
		}
	}
	if len(names) <= keep {
		return nil, nil
	}
	state.SortHistoryFiles(names)
	var removed []string
	var errs []error
	for _, name := range names[keep:] {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("remove history %s: %w", name, err))
			continue
		}
		removed = append(removed, name)
	}
	return removed, errors.Join(errs...)
}

// missingDir reports a directory that does not exist or is not a directory
// (nothing to prune; the snapshot or history writer reports the real problem).
func missingDir(err error) bool {
	return os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR)
}
