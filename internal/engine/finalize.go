package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/chasebank87/PourOver/internal/backup"
	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/state"
)

// FinalizeOptions configures post-apply history and state persistence.
type FinalizeOptions struct {
	StateDir     string
	ConfigDir    string // used to resolve owned file paths; may be empty
	Manifest     config.Manifest
	GenerationID string
	PrunedPaths  []string // absolute paths successfully pruned this apply
	// SucceededFileTargets are absolute paths written by link/managed/template.
	SucceededFileTargets []string
	// UnlinkedPaths are absolute paths successfully removed via file_unlink.
	UnlinkedPaths []string
	Now           func() time.Time // optional; defaults to time.Now
	// Warn receives non-fatal problems after a successful apply (snapshot or
	// iCloud mirror failure). When nil, FinalizeApply returns them as a
	// *WarningError instead, so they are not lost.
	Warn func(msg string)
	// Context is the run's context. When it is cancelled the run is recorded
	// as interrupted (history success=false, generation not marked current,
	// lock.json not marked applied) even if applyErr is nil. Optional.
	Context context.Context
	// Kind is the command that ran, for the history record (empty → apply).
	Kind state.HistoryKind
	// RemovalsConfirmed records the user's one-time opt-in to removing
	// undeclared packages (apply --prune, or a yes to the
	// DeferredRemovesPrompt) in lock.json. It is saved even when the apply
	// fails: it is the user's decision, not an apply outcome.
	RemovalsConfirmed bool
	// SkipRetention skips the automatic cleanup of old snapshots, history
	// records and file backups after a successful apply (see ApplyRetention).
	SkipRetention bool
}

// WarningError wraps a non-fatal finalize problem (snapshot/iCloud mirror
// failure after a successful apply). The apply itself succeeded.
type WarningError struct {
	Err error
}

func (e *WarningError) Error() string { return e.Err.Error() }

func (e *WarningError) Unwrap() error { return e.Err }

// IsWarning reports whether err is (only) a *WarningError.
func IsWarning(err error) bool {
	var w *WarningError
	return err != nil && errors.As(err, &w) && w == err
}

// FinalizeApply records apply history and merges succeeded file ownership into
// lock.json even when applyErr != nil (partial apply). Snapshot/mirror and
// generation.SetCurrent run only on full success so a failed apply does not
// look fully activated.
func FinalizeApply(opts FinalizeOptions, p plan.Plan, applyErr error) error {
	if opts.StateDir == "" {
		return applyErr
	}
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	at := now()
	if opts.Context != nil {
		if err := opts.Context.Err(); err != nil && (applyErr == nil || !errors.Is(applyErr, err)) {
			applyErr = errors.Join(applyErr, fmt.Errorf("apply interrupted: %w", err))
		}
	}

	histErr := appendApplyHistory(opts, p, at, applyErr)
	if histErr != nil && applyErr == nil {
		return histErr
	}

	ownedErr := mergeOwnedFiles(opts)
	if applyErr != nil {
		if ownedErr != nil {
			return errors.Join(applyErr, ownedErr)
		}
		return applyErr
	}
	if ownedErr != nil {
		return ownedErr
	}
	if err := persistApplyState(opts.StateDir, opts.ConfigDir, opts.Manifest, p, opts.PrunedPaths, opts.SucceededFileTargets, opts.UnlinkedPaths, opts.GenerationID, at); err != nil {
		return err
	}
	// Snapshot/mirror and retention are conveniences: a failure there does
	// not undo a successful apply, so it is a warning (like config git
	// auto-push).
	var warns []error
	if _, err := backup.SnapshotAndMirror(opts.StateDir, opts.Manifest, at); err != nil {
		warns = append(warns, fmt.Errorf("snapshot/mirror: %w", err))
	}
	if !opts.SkipRetention {
		if _, err := ApplyRetention(opts.StateDir, at); err != nil {
			warns = append(warns, fmt.Errorf("cleanup of old backups: %w", err))
		}
	}
	if len(warns) == 0 {
		return nil
	}
	if opts.Warn != nil {
		for _, w := range warns {
			opts.Warn("warning: " + w.Error())
		}
		return nil
	}
	return &WarningError{Err: errors.Join(warns...)}
}

func appendApplyHistory(opts FinalizeOptions, p plan.Plan, at time.Time, applyErr error) error {
	hash, err := state.ManifestHash(opts.Manifest)
	if err != nil {
		return fmt.Errorf("history manifest hash: %w", err)
	}
	kind := opts.Kind
	if kind == "" {
		kind = state.HistoryKindApply
	}
	entry := state.NewHistoryEntry(p, hash, at, applyErr).WithKind(kind)
	entry.GenerationID = opts.GenerationID
	if _, err := state.AppendHistory(opts.StateDir, entry, at); err != nil {
		return fmt.Errorf("persist history: %w", err)
	}
	return nil
}

// mergeOwnedFiles updates lock.json owned_files from succeeded file ops without
// claiming a successful apply (preserves prior ManifestHash / GenerationID).
func mergeOwnedFiles(opts FinalizeOptions) error {
	prev, err := state.LoadLock(opts.StateDir)
	if err != nil {
		return fmt.Errorf("load lock: %w", err)
	}
	owned := state.AddOwnedPaths(prev.OwnedFiles, opts.SucceededFileTargets)
	owned = state.RemoveOwnedPaths(owned, opts.UnlinkedPaths)
	owned = state.RemoveOwnedPaths(owned, opts.PrunedPaths)
	// Record what this (possibly partial) apply wrote, so the next plan does
	// not mistake our own writes for local edits.
	hashes := state.RecordAppliedHashes(prev.AppliedHashes, opts.SucceededFileTargets, owned)
	confirmed := prev.RemovalsConfirmed || opts.RemovalsConfirmed
	if sameStringSlice(prev.OwnedFiles, owned) && maps.Equal(prev.AppliedHashes, hashes) && confirmed == prev.RemovalsConfirmed {
		return nil
	}
	prev.OwnedFiles = owned
	prev.AppliedHashes = hashes
	prev.RemovalsConfirmed = confirmed
	if err := state.WriteJSONAtomic(paths.LockFile(opts.StateDir), prev); err != nil {
		return fmt.Errorf("write lock owned_files: %w", err)
	}
	return nil
}

func sameStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func persistApplyState(stateDir, configDir string, manifest config.Manifest, p plan.Plan, prunedPaths, succeededFiles, unlinkedPaths []string, generationID string, at time.Time) error {
	prev, err := state.LoadLock(stateDir)
	if err != nil {
		return fmt.Errorf("load lock: %w", err)
	}
	// Prefer succeeded paths; fall back to plan-derived ownership for older callers.
	var owned []string
	if len(succeededFiles) > 0 || len(unlinkedPaths) > 0 || len(prunedPaths) > 0 {
		owned = state.AddOwnedPaths(prev.OwnedFiles, succeededFiles)
		owned = state.RemoveOwnedPaths(owned, unlinkedPaths)
		owned = state.RemoveOwnedPaths(owned, prunedPaths)
	} else {
		owned, err = state.ComputeOwnedFiles(prev.OwnedFiles, p, configDir)
		if err != nil {
			return fmt.Errorf("compute owned files: %w", err)
		}
		owned = state.RemoveOwnedPaths(owned, prunedPaths)
	}
	if err := state.PersistApplyState(stateDir, manifest, p, at, owned, generationID); err != nil {
		return fmt.Errorf("persist state: %w", err)
	}
	if generationID != "" {
		if err := generation.SetCurrent(stateDir, generationID); err != nil {
			return fmt.Errorf("set current generation: %w", err)
		}
		_ = generation.Prune(stateDir, RetainGenerations)
	}
	return nil
}
