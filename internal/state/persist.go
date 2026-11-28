package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
)

// Lock is the fingerprint written after a successful apply.
type Lock struct {
	ManifestHash string   `json:"manifest_hash"`
	AppliedAt    string   `json:"applied_at"`
	GenerationID string   `json:"generation_id,omitempty"`
	OwnedFiles   []string `json:"owned_files,omitempty"` // absolute target paths PourOver manages
	// AppliedHashes maps an owned absolute target to the SHA-256 of the
	// content PourOver last wrote there. Plan compares it to the live file to
	// spot local edits. Locks written before this field load with nil.
	AppliedHashes map[string]string `json:"applied_hashes,omitempty"`
	// RemovalsConfirmed records that the user opted in once (apply --prune or
	// an interactive yes) to removing undeclared packages/taps/apps. Until
	// then plan holds those removes back. PersistApplyState keeps it.
	RemovalsConfirmed bool `json:"removals_confirmed,omitempty"`
	// RemovalsDeclinedSet records an interactive "no" to removing the
	// held-back packages: a key of the sorted held-back set (see
	// engine.DeferredRemovesKey). The question is not asked again while the
	// held-back set has this key. PersistApplyState keeps it.
	RemovalsDeclinedSet string `json:"removals_declined_set,omitempty"`
}

// ManifestHash returns a stable SHA-256 hex digest of the manifest JSON.
func ManifestHash(m config.Manifest) (string, error) {
	data, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("marshal manifest: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// LoadLock reads stateDir/lock.json. A missing file returns an empty Lock with
// nil OwnedFiles (not an error). Corrupt JSON returns an error. Old locks
// without owned_files unmarshal with nil OwnedFiles.
func LoadLock(stateDir string) (Lock, error) {
	path := paths.LockFile(stateDir)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Lock{}, nil
		}
		return Lock{}, fmt.Errorf("read lock.json: %w", err)
	}
	var lock Lock
	if err := json.Unmarshal(data, &lock); err != nil {
		return Lock{}, fmt.Errorf("parse lock.json: %w", err)
	}
	return lock, nil
}

// PersistApplyState writes last-plan.json and then lock.json under stateDir.
// lock.json is written last: it is the commit point of a successful apply
// (applied_at, generation_id), so a failed last-plan.json write leaves the
// previous lock in place. owned is the updated absolute path set callers
// computed (may be nil/empty). generationID may be empty for older callers.
//
// Call it after a fully successful apply: applied_hashes keeps the previous
// lock's entries and records, for every file write target in p, the hash of
// the payload that write installed (WrittenPayloadHashes), never the live
// bytes at this point (a local edit made during the run would otherwise be
// recorded as PourOver's write). All entries are limited to owned. When
// generationID names a stored generation, owned declared targets that were
// in sync at plan time (no write action in p) and still match the
// generation now are recorded too (see RecordInSyncHashes).
func PersistApplyState(stateDir string, manifest config.Manifest, p plan.Plan, appliedAt time.Time, owned []string, generationID string) error {
	hash, err := ManifestHash(manifest)
	if err != nil {
		return err
	}
	var prevHashes map[string]string
	removalsConfirmed := false
	declinedSet := ""
	if prev, err := LoadLock(stateDir); err == nil {
		prevHashes = prev.AppliedHashes
		removalsConfirmed = prev.RemovalsConfirmed
		declinedSet = prev.RemovalsDeclinedSet
	}
	lock := Lock{
		ManifestHash:  hash,
		AppliedAt:     appliedAt.UTC().Format(time.RFC3339),
		GenerationID:  generationID,
		OwnedFiles:    owned,
		AppliedHashes: RecordWrittenHashes(prevHashes, WrittenPayloadHashes(p, generationID, FileWriteTargets(p)), owned),

		RemovalsConfirmed:   removalsConfirmed,
		RemovalsDeclinedSet: declinedSet,
	}
	if generationID != "" {
		lock = RecordInSyncHashes(lock, planInSyncStatuses(stateDir, generationID, p))
	}
	if err := WriteJSONAtomic(paths.LastPlanFile(stateDir), p); err != nil {
		return fmt.Errorf("write last-plan.json: %w", err)
	}
	if err := WriteJSONAtomic(paths.LockFile(stateDir), lock); err != nil {
		return fmt.Errorf("write lock.json: %w", err)
	}
	return nil
}

// FileWriteTargets returns the absolute targets of p's file write actions
// (link_create / link_update / link_replace / managed_copy / template_write).
// Targets that do not resolve to an absolute path are skipped.
func FileWriteTargets(p plan.Plan) []string {
	var out []string
	for _, a := range p.Actions {
		switch a.Type {
		case plan.ActionLinkCreate, plan.ActionLinkUpdate, plan.ActionLinkReplace, plan.ActionManagedCopy, plan.ActionTemplateWrite:
			if abs, err := absOwnedTarget(a.Name); err == nil {
				out = append(out, abs)
			}
		}
	}
	return out
}

// WrittenPayloadHashes maps each written target (cleaned) to the SHA-256 of
// the payload p's write action for it installed: the action's blob hash
// (Value) when the payload came from generation generationID, as exec does.
// A target whose payload hash is not known (no generation, no matching write
// action) maps to "", which RecordWrittenHashes drops rather than guessing
// from the live file.
func WrittenPayloadHashes(p plan.Plan, generationID string, written []string) map[string]string {
	payload := make(map[string]string)
	if generationID != "" {
		for _, a := range p.Actions {
			switch a.Type {
			case plan.ActionLinkCreate, plan.ActionLinkUpdate, plan.ActionLinkReplace, plan.ActionManagedCopy, plan.ActionTemplateWrite:
			default:
				continue
			}
			if a.Value == "" {
				continue
			}
			if abs, err := absOwnedTarget(a.Name); err == nil {
				payload[abs] = a.Value
			}
		}
	}
	out := make(map[string]string, len(written))
	for _, path := range written {
		if path == "" {
			continue
		}
		path = filepath.Clean(path)
		out[path] = payload[path]
	}
	return out
}

// RecordWrittenHashes returns a copy of prev with written's hashes set (a ""
// hash removes the entry: the content is unknown), then keeps only keys in
// owned. Returns nil when nothing remains.
func RecordWrittenHashes(prev map[string]string, written map[string]string, owned []string) map[string]string {
	out := make(map[string]string, len(prev)+len(written))
	for k, v := range prev {
		if k != "" && v != "" {
			out[filepath.Clean(k)] = v
		}
	}
	for path, sum := range written {
		if path == "" {
			continue
		}
		path = filepath.Clean(path)
		dropCaseVariants(out, path)
		if sum == "" {
			delete(out, path)
			continue
		}
		out[path] = sum
	}
	return keepOwnedHashes(out, owned)
}

func keepOwnedHashes(out map[string]string, owned []string) map[string]string {
	keep := make(map[string]struct{}, len(owned))
	for _, path := range owned {
		keep[filepath.Clean(path)] = struct{}{}
	}
	for k := range out {
		if _, ok := keep[k]; !ok {
			delete(out, k)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// RecordAppliedHashes returns a copy of prev with the SHA-256 of each written
// path's current on-disk content (symlinks followed), then keeps only keys in
// owned. A written path that cannot be read is dropped rather than recorded.
// Returns nil when nothing remains. It hashes live bytes, so apply finalize
// uses RecordWrittenHashes with payload hashes instead (a file edited during
// the run must not be recorded as PourOver's write).
func RecordAppliedHashes(prev map[string]string, written []string, owned []string) map[string]string {
	out := make(map[string]string, len(prev)+len(written))
	for k, v := range prev {
		if k != "" && v != "" {
			out[filepath.Clean(k)] = v
		}
	}
	for _, path := range written {
		if path == "" {
			continue
		}
		path = filepath.Clean(path)
		sum, err := generation.HashFile(path)
		if err != nil {
			delete(out, path)
			continue
		}
		out[path] = sum
	}
	return keepOwnedHashes(out, owned)
}

// RecordInSyncHashes returns lock with applied_hashes set for every owned
// declared target whose live bytes already match the generation (statuses of
// kind same or mode_drift with a live hash equal to the entry hash). Apply
// writes nothing to such targets, so without this they would keep no record
// (e.g. owned files from a lock written before applied_hashes) and a later
// edit could not be told apart from PourOver's own content. Targets outside
// lock.OwnedFiles are skipped: RecordAppliedHashes keeps only owned keys.
// lock.AppliedHashes is not mutated; the returned lock holds a copy. Pass
// only entries that were in sync when the applied plan was built (see
// planInSyncStatuses), with their status discovered now.
func RecordInSyncHashes(lock Lock, statuses []generation.FileStatus) Lock {
	owned := make(map[string]struct{}, len(lock.OwnedFiles))
	for _, path := range lock.OwnedFiles {
		if path != "" {
			owned[filepath.Clean(path)] = struct{}{}
		}
	}
	out := make(map[string]string, len(lock.AppliedHashes)+len(statuses))
	for k, v := range lock.AppliedHashes {
		out[k] = v
	}
	for _, st := range statuses {
		if st.Kind != generation.FileStatusSame && st.Kind != generation.FileStatusModeDrift {
			continue
		}
		if st.LiveHash == "" || st.LiveHash != st.Entry.Hash {
			continue
		}
		path := st.TargetPath
		if path == "" {
			path = st.Entry.Target
		}
		if path == "" {
			continue
		}
		path = filepath.Clean(path)
		if _, ok := owned[path]; !ok {
			continue
		}
		out[path] = st.LiveHash
	}
	if len(out) == 0 {
		lock.AppliedHashes = nil
	} else {
		lock.AppliedHashes = out
	}
	return lock
}

// planInSyncStatuses returns the current live status of each file entry of
// stored generation id that was in sync when p was planned: the plan builder
// emits a write action for every entry that was not (missing, differing,
// mode drift, blocked), so these are the entries with no write action in p.
// The statuses are discovered now, so RecordInSyncHashes only records entries
// that were in sync at plan time and still match. Entries that cannot be
// inspected are skipped; a missing generation yields nil.
func planInSyncStatuses(stateDir, id string, p plan.Plan) []generation.FileStatus {
	man, err := generation.Load(stateDir, id)
	if err != nil {
		return nil
	}
	planned := make(map[string]struct{})
	for _, t := range FileWriteTargets(p) {
		planned[t] = struct{}{}
	}
	opts := generation.DiscoverOptions{StateDir: stateDir}
	out := make([]generation.FileStatus, 0, len(man.Files))
	for _, e := range man.Files {
		if abs, err := absOwnedTarget(e.Target); err == nil {
			if _, ok := planned[abs]; ok {
				continue
			}
		}
		st, err := generation.DiscoverFiles([]generation.FileEntry{e}, opts)
		if err != nil || len(st) != 1 {
			continue
		}
		out = append(out, st[0])
	}
	return out
}

// ComputeOwnedFiles updates the previous owned set from plan file actions.
// link_create / link_update / link_replace / managed_copy / template_write add
// absolute targets; file_unlink removes them. file_prune is not applied here —
// callers must pass actually pruned absolute paths to RemoveOwnedPaths after a
// successful apply. configDir is reserved for resolving relative paths in later
// phases; targets must already be absolute or ~/….
func ComputeOwnedFiles(prev []string, p plan.Plan, configDir string) ([]string, error) {
	_ = configDir
	set := make(map[string]struct{}, len(prev)+len(p.Actions))
	for _, path := range prev {
		if path == "" {
			continue
		}
		set[path] = struct{}{}
	}
	for _, a := range p.Actions {
		switch a.Type {
		case plan.ActionLinkCreate, plan.ActionLinkUpdate, plan.ActionLinkReplace, plan.ActionManagedCopy, plan.ActionTemplateWrite:
			abs, err := absOwnedTarget(a.Name)
			if err != nil {
				return nil, err
			}
			set[abs] = struct{}{}
		case plan.ActionFileUnlink:
			abs, err := absOwnedTarget(a.Name)
			if err != nil {
				return nil, err
			}
			delete(set, abs)
		}
	}
	out := make([]string, 0, len(set))
	for path := range set {
		out = append(out, path)
	}
	sort.Strings(out)
	return paths.FilterOwnedPaths(out), nil
}

// dropCaseVariants deletes keys of m that equal path ignoring case but are
// spelled differently.
func dropCaseVariants[V any](m map[string]V, path string) {
	for k := range m {
		if k != path && strings.EqualFold(k, path) {
			delete(m, k)
		}
	}
}

// AddOwnedPaths merges absolute paths into the owned set. Returns a sorted copy.
func AddOwnedPaths(owned []string, add []string) []string {
	set := make(map[string]struct{}, len(owned)+len(add))
	for _, path := range owned {
		if path == "" {
			continue
		}
		set[filepath.Clean(path)] = struct{}{}
	}
	for _, path := range add {
		if path == "" {
			continue
		}
		path = filepath.Clean(path)
		// macOS volumes are case-insensitive by default: the newly written
		// spelling replaces an older one for the same file (~/Foo -> ~/foo).
		dropCaseVariants(set, path)
		set[path] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for path := range set {
		out = append(out, path)
	}
	sort.Strings(out)
	return paths.FilterOwnedPaths(out)
}

// RemoveOwnedPaths drops absolute paths from the owned set (e.g. successfully pruned).
// Unknown paths are ignored. Returns a sorted copy.
func RemoveOwnedPaths(owned []string, remove []string) []string {
	if len(owned) == 0 || len(remove) == 0 {
		out := append([]string(nil), owned...)
		sort.Strings(out)
		return out
	}
	drop := make(map[string]struct{}, len(remove))
	for _, path := range remove {
		if path == "" {
			continue
		}
		drop[filepath.Clean(path)] = struct{}{}
	}
	out := make([]string, 0, len(owned))
	for _, path := range owned {
		if _, ok := drop[filepath.Clean(path)]; ok {
			continue
		}
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

func absOwnedTarget(target string) (string, error) {
	expanded, err := expandHomePath(target)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(expanded) {
		return "", fmt.Errorf("owned target %q must be absolute or start with ~", target)
	}
	return filepath.Clean(expanded), nil
}

func expandHomePath(path string) (string, error) {
	if path == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return home, nil
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, path[2:]), nil
	}
	return path, nil
}
