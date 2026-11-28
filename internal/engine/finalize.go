package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
// lock.json even when applyErr != nil (partial apply). A run counts as a
// successful activation only when every step that defines success has
// committed, in this order: owned files, the current generation marker,
// last-plan.json and, last, lock.json (applied_at, generation_id). Only then
// are the activation (activations.json) and
// the successful history record written; if one of those steps fails, the
// run is recorded as failed. Snapshot/mirror and retention run only on full
// success.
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

	if applyErr != nil {
		histErr := appendApplyHistory(opts, p, at, applyErr)
		ownedErr := mergeOwnedFiles(opts, p)
		return errors.Join(applyErr, ownedErr, histErr)
	}

	var warns []error
	// A corrupt activations.json is moved aside so it is rebuilt from
	// history (the seed below) instead of failing every activation write.
	var aside corruptActivations
	if opts.GenerationID != "" {
		aside = setAsideCorruptActivations(opts.StateDir, at)
		if aside.moveErr != nil {
			warns = append(warns, aside.moveErr)
		}
	}
	// Read before this run changes lock.json, so a first activations.json
	// write keeps what older state says was activated.
	seed := activationSeed(opts)
	// A repair run rebuilds the log: it moved a corrupt activations.json
	// aside now, or an earlier run did and never wrote the rebuilt log.
	repair := aside.moved || (opts.GenerationID != "" && aside.moveErr == nil && activationRepairPending(opts.StateDir))
	if repair {
		seed = append(recoveredActivations(opts.StateDir, opts.GenerationID, seed), seed...)
	}
	if err := mergeOwnedFiles(opts, p); err != nil {
		emitWarnings(opts, append(warns, aside.warning(false)...))
		return failFinalize(opts, p, at, err)
	}
	if err := persistApplyState(opts, p, at); err != nil {
		emitWarnings(opts, append(warns, aside.warning(false)...))
		return failFinalize(opts, p, at, err)
	}

	// Committed: record the activation, then the successful run.
	rebuilt := false
	if opts.GenerationID != "" {
		if err := appendActivation(opts, at, seed); err != nil {
			warns = append(warns, fmt.Errorf("record activation: %w", err))
		} else {
			rebuilt = true
		}
	}
	warns = append(warns, aside.warning(rebuilt)...)
	if err := appendApplyHistory(opts, p, at, nil); err != nil {
		emitWarnings(opts, warns)
		return err
	}
	if opts.GenerationID != "" {
		if repair {
			// The rebuilt log only knows what history still records; the
			// stored generations it cannot vouch for were written as
			// Recovered (see recoveredActivations), which keeps later
			// prunes from deleting them. This run skips pruning too.
			warns = append(warns, errors.New("skipped generation prune: activation log was rebuilt this run"))
		} else if err := PruneGenerations(opts.StateDir); err != nil {
			warns = append(warns, fmt.Errorf("prune generations: %w", err))
		}
	}
	// Snapshot/mirror and retention are conveniences: a failure there does
	// not undo a successful apply, so it is a warning (like config git
	// auto-push).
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
		emitWarnings(opts, warns)
		return nil
	}
	return &WarningError{Err: errors.Join(warns...)}
}

// emitWarnings passes warns to opts.Warn, when set (used on paths that
// return an error, where a *WarningError cannot carry them).
func emitWarnings(opts FinalizeOptions, warns []error) {
	if opts.Warn == nil {
		return
	}
	for _, w := range warns {
		opts.Warn("warning: " + w.Error())
	}
}

// keepCorruptActivations is how many activations.json.corrupt-* copies are
// kept (the newest); older ones are removed when another is set aside.
const keepCorruptActivations = 3

// corruptActivations reports what setAsideCorruptActivations did.
type corruptActivations struct {
	parseErr error  // why activations.json did not parse
	moved    bool   // it was renamed to path
	path     string // where it was moved
	moveErr  error  // it could not be moved (a complete warning)
}

// warning is the one-line warning for a moved file: it claims a rebuild
// only when rebuilt (this run's activation write committed).
func (c corruptActivations) warning(rebuilt bool) []error {
	if !c.moved {
		return nil
	}
	if rebuilt {
		return []error{fmt.Errorf("%v; moved it to %s and rebuilt it from history", c.parseErr, paths.DisplayHome(c.path))}
	}
	return []error{fmt.Errorf("%v; moved aside to %s; it will be rebuilt on the next successful apply", c.parseErr, paths.DisplayHome(c.path))}
}

// corruptActivationsStamp is the time layout of the
// activations.json.corrupt-<stamp> suffix (fixed width, so names sort by
// time).
const corruptActivationsStamp = "20060102T150405.000000000Z"

// activationRepairPending reports whether an earlier run moved a corrupt
// activations.json aside but no rebuilt log was committed after it: a
// .corrupt-* copy exists and activations.json is missing, or its newest
// copy is newer than the last confirmed activation activations.json
// records. Such a run is finished as a repair (recovered records, no
// prune), so generations only the lost file knew are not pruned.
func activationRepairPending(stateDir string) bool {
	src := state.ActivationsFile(stateDir)
	matches, err := filepath.Glob(src + ".corrupt-*")
	if err != nil || len(matches) == 0 {
		return false
	}
	recs, exists, err := state.LoadActivations(stateDir)
	if err != nil {
		return false // unreadable: setAsideCorruptActivations handles it
	}
	if !exists {
		return true
	}
	sort.Strings(matches)
	movedAt, err := time.Parse(corruptActivationsStamp, strings.TrimPrefix(matches[len(matches)-1], src+".corrupt-"))
	if err != nil {
		return false
	}
	var last time.Time
	for _, r := range recs {
		if r.Recovered {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, r.At); err == nil && t.After(last) {
			last = t
		}
	}
	return movedAt.After(last)
}

// setAsideCorruptActivations renames an activations.json that does not parse
// to activations.json.corrupt-<stamp>, so the next activation write rebuilds
// it from history and lock.json (see activationSeed), and keeps only the
// newest keepCorruptActivations such copies.
func setAsideCorruptActivations(stateDir string, at time.Time) corruptActivations {
	_, exists, err := state.LoadActivations(stateDir)
	if !exists || err == nil {
		return corruptActivations{}
	}
	src := state.ActivationsFile(stateDir)
	dst := src + ".corrupt-" + at.UTC().Format(corruptActivationsStamp)
	if rerr := os.Rename(src, dst); rerr != nil {
		return corruptActivations{parseErr: err, moveErr: fmt.Errorf("%v; could not move it aside: %w", err, rerr)}
	}
	pruneCorruptActivations(src)
	return corruptActivations{parseErr: err, moved: true, path: dst}
}

// pruneCorruptActivations removes all but the newest keepCorruptActivations
// <src>.corrupt-<stamp> files (the fixed-width UTC stamps sort by time).
// Best effort: a copy that cannot be removed is left.
func pruneCorruptActivations(src string) {
	matches, err := filepath.Glob(src + ".corrupt-*")
	if err != nil || len(matches) <= keepCorruptActivations {
		return
	}
	sort.Strings(matches)
	for _, m := range matches[:len(matches)-keepCorruptActivations] {
		_ = os.Remove(m)
	}
}

// failFinalize records a run whose apply succeeded but whose state could not
// be committed as failed (not an activation) and returns err.
func failFinalize(opts FinalizeOptions, p plan.Plan, at time.Time, err error) error {
	return errors.Join(err, appendApplyHistory(opts, p, at, err))
}

// activationSeed returns the activations to write ahead of this run's when
// activations.json does not exist yet (older state: history records and
// lock.json, see ListActivations), oldest first. nil once the file exists.
func activationSeed(opts FinalizeOptions) []state.ActivationRecord {
	if opts.GenerationID == "" {
		return nil
	}
	if _, exists, err := state.LoadActivations(opts.StateDir); exists || err != nil {
		return nil
	}
	acts, err := ListActivations(opts.StateDir)
	if err != nil {
		return nil
	}
	out := make([]state.ActivationRecord, 0, len(acts))
	for i := len(acts) - 1; i >= 0; i-- {
		out = append(out, state.ActivationRecord{GenerationID: acts[i].GenerationID, At: acts[i].At, Kind: acts[i].Kind})
	}
	return out
}

// recoveredActivations returns a Recovered record (oldest first, at its
// creation time) for each stored generation that is not in seed, not
// activeID and not already in activations.json (when it exists). They are written when a corrupt activations.json is rebuilt:
// the lost file may have been the only record that such a generation was
// activated (history retention forgets old runs), so pruning must keep
// treating it as activated on later runs too (see pruneActivations).
func recoveredActivations(stateDir, activeID string, seed []state.ActivationRecord) []state.ActivationRecord {
	ids, err := generation.ListIDs(stateDir)
	if err != nil {
		return nil
	}
	existing, _, _ := state.LoadActivations(stateDir)
	known := make(map[string]struct{}, len(seed)+len(existing)+1)
	for _, r := range seed {
		known[r.GenerationID] = struct{}{}
	}
	for _, r := range existing {
		known[r.GenerationID] = struct{}{}
	}
	known[activeID] = struct{}{}
	type timedID struct {
		id string
		t  time.Time
	}
	var found []timedID
	for _, id := range ids {
		if _, ok := known[id]; ok {
			continue
		}
		t, _, ok := generation.ParseID(id)
		if !ok {
			continue
		}
		found = append(found, timedID{id, t})
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].t.Before(found[j].t) })
	out := make([]state.ActivationRecord, 0, len(found))
	for _, f := range found {
		out = append(out, state.ActivationRecord{GenerationID: f.id, At: state.ActivationStamp(f.t), Recovered: true})
	}
	return out
}

// appendActivation appends this run's activation (after seed) to
// activations.json.
func appendActivation(opts FinalizeOptions, at time.Time, seed []state.ActivationRecord) error {
	hash, _ := state.ManifestHash(opts.Manifest)
	kind := opts.Kind
	if kind == "" {
		kind = state.HistoryKindApply
	}
	recs := append(seed, state.ActivationRecord{
		GenerationID: opts.GenerationID,
		At:           state.ActivationStamp(at),
		Kind:         kind,
		ManifestHash: hash,
	})
	return state.AppendActivations(opts.StateDir, recs...)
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
func mergeOwnedFiles(opts FinalizeOptions, p plan.Plan) error {
	prev, err := state.LoadLock(opts.StateDir)
	if err != nil {
		return fmt.Errorf("load lock: %w", err)
	}
	owned := state.AddOwnedPaths(prev.OwnedFiles, opts.SucceededFileTargets)
	owned = state.RemoveOwnedPaths(owned, opts.UnlinkedPaths)
	owned = state.RemoveOwnedPaths(owned, opts.PrunedPaths)
	// Record what this (possibly partial) apply wrote, so the next plan does
	// not mistake our own writes for local edits: the hash of each payload
	// installed, never the live bytes now (an edit made during the run, e.g.
	// at a prompt, is not PourOver's write).
	written := state.WrittenPayloadHashes(p, opts.GenerationID, opts.SucceededFileTargets)
	hashes := state.RecordWrittenHashes(prev.AppliedHashes, written, owned)
	confirmed := prev.RemovalsConfirmed || opts.RemovalsConfirmed
	declined := prev.RemovalsDeclinedSet
	if confirmed {
		declined = ""
	}
	if sameStringSlice(prev.OwnedFiles, owned) && maps.Equal(prev.AppliedHashes, hashes) && confirmed == prev.RemovalsConfirmed && declined == prev.RemovalsDeclinedSet {
		return nil
	}
	prev.OwnedFiles = owned
	prev.AppliedHashes = hashes
	prev.RemovalsConfirmed = confirmed
	prev.RemovalsDeclinedSet = declined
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

// persistApplyState commits a successful apply: the current generation
// marker, then last-plan.json and lock.json (state.PersistApplyState).
// lock.json (applied_at, generation_id) is the last commit step, so it never
// claims an activation whose current marker was not written; when
// last-plan.json or lock.json cannot be written, the previous current marker
// is restored.
func persistApplyState(opts FinalizeOptions, p plan.Plan, at time.Time) error {
	stateDir := opts.StateDir
	prev, err := state.LoadLock(stateDir)
	if err != nil {
		return fmt.Errorf("load lock: %w", err)
	}
	// Prefer succeeded paths; fall back to plan-derived ownership for older callers.
	var owned []string
	if len(opts.SucceededFileTargets) > 0 || len(opts.UnlinkedPaths) > 0 || len(opts.PrunedPaths) > 0 {
		owned = state.AddOwnedPaths(prev.OwnedFiles, opts.SucceededFileTargets)
		owned = state.RemoveOwnedPaths(owned, opts.UnlinkedPaths)
		owned = state.RemoveOwnedPaths(owned, opts.PrunedPaths)
	} else {
		owned, err = state.ComputeOwnedFiles(prev.OwnedFiles, p, opts.ConfigDir)
		if err != nil {
			return fmt.Errorf("compute owned files: %w", err)
		}
		owned = state.RemoveOwnedPaths(owned, opts.PrunedPaths)
	}
	prevCurrent := ""
	if opts.GenerationID != "" {
		prevCurrent, err = generation.Current(stateDir)
		if err != nil {
			return fmt.Errorf("read current generation: %w", err)
		}
		if err := generation.SetCurrent(stateDir, opts.GenerationID); err != nil {
			return fmt.Errorf("set current generation: %w", err)
		}
	}
	if err := state.PersistApplyState(stateDir, opts.Manifest, p, at, owned, opts.GenerationID); err != nil {
		err = fmt.Errorf("persist state: %w", err)
		if opts.GenerationID != "" && prevCurrent != opts.GenerationID {
			if rerr := restoreCurrent(stateDir, prevCurrent); rerr != nil {
				err = errors.Join(err, fmt.Errorf("restore current generation %q: %w", prevCurrent, rerr))
			}
		}
		return err
	}
	return nil
}

// restoreCurrent puts the current generation marker back to id (removing it
// when id is empty: there was no current generation).
func restoreCurrent(stateDir, id string) error {
	if id == "" {
		if err := os.Remove(generation.CurrentPath(stateDir)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return generation.SetCurrent(stateDir, id)
}
