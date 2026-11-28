package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/state"
)

// RollbackLimitsNote is the paragraph frontends show above the rollback
// confirmation.
const RollbackLimitsNote = "Rollback limits: packages are reconciled to that generation's list at their current versions (no downgrades). " +
	"macOS defaults declared there are written again, but defaults not declared there keep their current values. " +
	"pourover.lua is not changed, so the next pourover apply returns to your current config."

// GenerationInfo summarizes one stored activation generation.
type GenerationInfo struct {
	ID        string `json:"id"`
	CreatedAt string `json:"created_at"`
	Current   bool   `json:"current"`
	// Activated is true when a successful apply, upgrade or rollback
	// activated this generation (per history), or it is the current one.
	// Build-only and failed-apply generations are false.
	Activated bool `json:"activated"`
	Taps      int  `json:"taps"`
	Formulae  int  `json:"formulae"`
	Casks     int  `json:"casks"`
	Mas       int  `json:"mas"`
	Files     int  `json:"files"`
}

// ListGenerations returns stored generations, newest first by creation time.
// Dirs without a readable manifest are skipped.
func ListGenerations(stateDir string) ([]GenerationInfo, error) {
	ids, err := generation.ListIDs(stateDir)
	if err != nil {
		return nil, err
	}
	current, err := generation.Current(stateDir)
	if err != nil {
		return nil, fmt.Errorf("read current generation: %w", err)
	}
	activated := activatedSet(stateDir)
	out := make([]GenerationInfo, 0, len(ids))
	for i := len(ids) - 1; i >= 0; i-- {
		man, err := generation.Load(stateDir, ids[i])
		if err != nil {
			continue
		}
		_, act := activated[ids[i]]
		out = append(out, GenerationInfo{
			ID:        man.ID,
			CreatedAt: man.CreatedAt,
			Current:   ids[i] == current,
			Activated: act || ids[i] == current,
			Taps:      len(man.Packages.Taps),
			Formulae:  len(man.Packages.Formulae),
			Casks:     len(man.Packages.Casks),
			Mas:       len(man.Packages.Mas),
			Files:     len(man.Files),
		})
	}
	return out, nil
}

// Activation is one successful run that activated a generation.
type Activation struct {
	GenerationID string
	At           string            // activation time (RFC 3339, UTC; nanoseconds when known)
	Kind         state.HistoryKind // apply, upgrade or rollback
}

// ListActivations returns successful generation activations, newest first.
// Sources, deduplicated: stateDir/activations.json (written by FinalizeApply
// and independent of history retention), successful history records that
// carry a generation id, and, until activations.json exists, what state
// written before generation ids were recorded implies (see
// legacyActivations). Failed or interrupted runs are not activations.
func ListActivations(stateDir string) ([]Activation, error) {
	recs, err := ListHistory(stateDir)
	if err != nil {
		return nil, err
	}
	var all []timedActivation
	seen := map[string]struct{}{}
	add := func(a Activation, t time.Time) {
		if a.GenerationID == "" {
			return
		}
		key := a.GenerationID + "@" + strconv.FormatInt(t.UnixNano(), 10)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		if a.Kind == "" {
			a.Kind = state.HistoryKindApply
		}
		a.At = state.ActivationStamp(t)
		all = append(all, timedActivation{a, t})
	}
	// A corrupt activations.json is skipped: history still names the
	// generations, and the next FinalizeApply moves it aside and rebuilds
	// it (doctor warns about it meanwhile).
	stored, exists, loadErr := state.LoadActivations(stateDir)
	for _, r := range stored {
		if r.Recovered {
			continue // not a known activation (see pruneActivations)
		}
		t, err := time.Parse(time.RFC3339Nano, r.At)
		if err != nil {
			continue
		}
		add(Activation{GenerationID: r.GenerationID, Kind: r.Kind}, t)
	}
	for _, r := range recs {
		e := r.Entry
		if !e.Success || e.GenerationID == "" {
			continue
		}
		add(Activation{GenerationID: e.GenerationID, Kind: e.Kind}, historyRecordTime(r))
	}
	if !exists || loadErr != nil {
		// FinalizeApply seeds activations.json with these on its first
		// write, so they outlive history retention.
		for _, a := range legacyActivations(stateDir, recs, seen) {
			add(a.Activation, a.t)
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].t.After(all[j].t) })
	out := make([]Activation, len(all))
	for i, a := range all {
		out[i] = a.Activation
	}
	return out, nil
}

// historyRecordTime is the run time of a history record: the time encoded in
// its file name (nanoseconds since history names carried them), else its
// timestamp field.
func historyRecordTime(r HistoryRecord) time.Time {
	if t, _, ok := state.ParseHistoryFileName(r.File); ok {
		return t
	}
	t, _ := time.Parse(time.RFC3339, r.Entry.Timestamp)
	return t
}

type timedActivation struct {
	Activation
	t time.Time
}

// legacyActivations infers activations from state written before history
// records carried generation ids, so upgraded installs keep a default
// rollback target and generations list does not mark every older generation
// as never activated:
//
//   - a successful record without a generation id activated the newest stored
//     generation created after the previous history record and no later than
//     itself (apply and upgrade build their generation right before running);
//     when none was built in that window and the record's manifest hash
//     matches lock.json, the generation lock.json names;
//   - the generation lock.json names (written only by a fully successful
//     apply), when no other source lists it.
//
// seen holds the keys already listed (generation id @ unix nanos); it is
// only read.
func legacyActivations(stateDir string, recs []HistoryRecord, seen map[string]struct{}) []timedActivation {
	lock, _ := state.LoadLock(stateDir)
	ids, _ := generation.ListIDs(stateDir)
	type gen struct {
		id string
		t  time.Time
	}
	var gens []gen // oldest first
	for _, id := range ids {
		if t, _, ok := generation.ParseID(id); ok {
			gens = append(gens, gen{id, t})
		}
	}
	var out []timedActivation
	listed := map[string]struct{}{}
	for k := range seen {
		listed[k[:strings.LastIndex(k, "@")]] = struct{}{}
	}
	// recs is newest first; recs[i+1] is the record before recs[i].
	for i, r := range recs {
		e := r.Entry
		if !e.Success || e.GenerationID != "" {
			continue
		}
		at := historyRecordTime(r)
		var after time.Time
		hasAfter := i+1 < len(recs)
		if hasAfter {
			after = historyRecordTime(recs[i+1])
		}
		id := ""
		for j := len(gens) - 1; j >= 0; j-- {
			g := gens[j]
			if g.t.After(at) {
				continue
			}
			if hasAfter && !g.t.After(after) {
				break
			}
			id = g.id
			break
		}
		if id == "" && e.ManifestHash != "" && e.ManifestHash == lock.ManifestHash && lock.GenerationID != "" {
			id = lock.GenerationID
		}
		if id == "" {
			continue
		}
		listed[id] = struct{}{}
		out = append(out, timedActivation{Activation{GenerationID: id, Kind: e.Kind}, at})
	}
	if lock.GenerationID != "" && lock.AppliedAt != "" {
		if _, ok := listed[lock.GenerationID]; !ok {
			if t, err := time.Parse(time.RFC3339, lock.AppliedAt); err == nil {
				out = append(out, timedActivation{Activation{GenerationID: lock.GenerationID}, t})
			}
		}
	}
	return out
}

// pruneActivations returns what generation pruning needs: the set of
// activated ids and the order in which they claim the KeepActivated slots
// (see generation.PruneOptions.ActivationOrder). Confirmed activations (see
// ListActivations) come first, most recently activated first; after them
// the generations a rebuild of a corrupt activations.json recorded as
// Recovered (they may have been activated), newest created first. Recovered
// generations so only fill slots that confirmed ones leave free and never
// push a confirmed rollback target out. An error means the activated set is
// not known (history or activations.json unreadable), and callers must not
// prune.
func pruneActivations(stateDir string) (map[string]struct{}, []string, error) {
	stored, _, err := state.LoadActivations(stateDir)
	if err != nil {
		return nil, nil, err
	}
	acts, err := ListActivations(stateDir)
	if err != nil {
		return nil, nil, err
	}
	type timedID struct {
		id string
		t  time.Time
	}
	var recovered []timedID
	for _, r := range stored {
		if !r.Recovered {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, r.At)
		if err != nil {
			continue
		}
		recovered = append(recovered, timedID{r.GenerationID, t})
	}
	sort.SliceStable(recovered, func(i, j int) bool { return recovered[i].t.After(recovered[j].t) })
	set := make(map[string]struct{}, len(acts)+len(recovered))
	order := make([]string, 0, len(acts)+len(recovered))
	for _, a := range acts { // already most recent first
		set[a.GenerationID] = struct{}{}
		order = append(order, a.GenerationID)
	}
	for _, r := range recovered {
		set[r.id] = struct{}{}
		order = append(order, r.id)
	}
	return set, order, nil
}

// activatedSet returns the ids of every activated generation (see
// ListActivations).
func activatedSet(stateDir string) map[string]struct{} {
	acts, _ := ListActivations(stateDir)
	out := make(map[string]struct{}, len(acts))
	for _, a := range acts {
		out[a.GenerationID] = struct{}{}
	}
	return out
}

// RollbackTarget is the generation a rollback re-activates.
type RollbackTarget struct {
	Manifest generation.Manifest
	// NeverActivated is true for an explicit id that no successful run ever
	// activated (a build-only or failed-apply generation): frontends warn.
	NeverActivated bool
}

// ResolveRollbackTarget returns the generation to roll back to. With an id it
// loads that stored generation. Without one it picks the most recent
// successfully activated generation other than the current one (see
// ListActivations), never a build-only or failed-apply generation.
func ResolveRollbackTarget(stateDir, id string) (generation.Manifest, error) {
	t, err := ResolveRollbackTargetInfo(stateDir, id)
	return t.Manifest, err
}

// ResolveRollbackTargetInfo is ResolveRollbackTarget that also reports
// whether an explicit target was ever activated.
func ResolveRollbackTargetInfo(stateDir, id string) (RollbackTarget, error) {
	if id != "" {
		if id != filepath.Base(id) || id == "." || id == ".." {
			return RollbackTarget{}, fmt.Errorf("invalid generation id %q", id)
		}
		if _, err := os.Stat(generation.Dir(stateDir, id)); err != nil {
			return RollbackTarget{}, fmt.Errorf("generation %q not found (see pourover generations list)", id)
		}
		man, err := generation.Load(stateDir, id)
		if err != nil {
			return RollbackTarget{}, err
		}
		current, _ := generation.Current(stateDir)
		_, act := activatedSet(stateDir)[id]
		return RollbackTarget{Manifest: man, NeverActivated: !act && id != current}, nil
	}
	current, err := generation.Current(stateDir)
	if err != nil {
		return RollbackTarget{}, fmt.Errorf("read current generation: %w", err)
	}
	if current == "" {
		return RollbackTarget{}, fmt.Errorf("no current generation recorded yet (run pourover apply first, or pass a generation id)")
	}
	acts, err := ListActivations(stateDir)
	if err != nil {
		return RollbackTarget{}, err
	}
	for _, a := range acts {
		if a.GenerationID == current {
			continue
		}
		if _, err := os.Stat(filepath.Join(generation.Dir(stateDir, a.GenerationID), "manifest.json")); err != nil {
			continue // pruned since
		}
		man, err := generation.Load(stateDir, a.GenerationID)
		if err != nil {
			continue
		}
		return RollbackTarget{Manifest: man}, nil
	}
	return RollbackTarget{}, fmt.Errorf("no earlier successfully applied generation is stored (current: %s); pass a generation id (see pourover generations list)", current)
}

// RollbackOptions configures BuildRollbackPlan.
type RollbackOptions struct {
	// ConfigPath locates the config dir (for unlink paths and legacy-link
	// detection) and supplies backup settings for the post-apply snapshot.
	// The generation's frozen packages/files are what gets applied.
	ConfigPath     string
	StateDir       string // empty → paths.DefaultStateDir
	GenerationID   string // empty → the previous successfully activated generation
	Runner         discovery.Runner
	DefaultsRunner discovery.DefaultsRunner
	MasRunner      discovery.MasRunner
	// AllowFirstApplyRemoves: see PlanOptions.
	AllowFirstApplyRemoves bool
}

// BuildRollbackPlan plans live state against a stored generation's frozen
// manifest and file blobs. Apply the result like any plan (Apply then
// FinalizeApply with GenerationID = result.GenerationID and Kind =
// state.HistoryKindRollback); that re-activates the generation. See
// RollbackLimitsNote for what a rollback does and does not restore.
// pourover.lua is not changed, so the next pourover apply moves back to the
// current config.
func BuildRollbackPlan(ctx context.Context, opts RollbackOptions) (PlanResult, error) {
	stateDir := opts.StateDir
	if stateDir == "" {
		var err error
		stateDir, err = paths.DefaultStateDir()
		if err != nil {
			return PlanResult{}, fmt.Errorf("state directory: %w", err)
		}
	}
	target, err := ResolveRollbackTargetInfo(stateDir, opts.GenerationID)
	if err != nil {
		return PlanResult{}, err
	}
	gen := target.Manifest
	configDir := ""
	if opts.ConfigPath != "" {
		configDir = filepath.Dir(opts.ConfigPath)
	}
	res, err := planGeneration(ctx, generationPlanInput{
		gen:                    gen,
		stored:                 true,
		historical:             true,
		configDir:              configDir,
		stateDir:               stateDir,
		runner:                 opts.Runner,
		defaultsRunner:         opts.DefaultsRunner,
		masRunner:              opts.MasRunner,
		allowFirstApplyRemoves: opts.AllowFirstApplyRemoves,
	})
	if err != nil {
		return PlanResult{}, err
	}
	res.Manifest = rollbackManifest(gen, opts.ConfigPath)
	res.NeverActivated = target.NeverActivated
	return res, nil
}

// rollbackManifest rebuilds a config.Manifest from a generation for history,
// lock and snapshot. Backup settings come from the current config when it
// loads (they are not frozen in generations).
func rollbackManifest(gen generation.Manifest, configPath string) config.Manifest {
	m := config.Manifest{
		Packages: gen.Packages,
		Policy:   gen.Policy,
		MacOS:    gen.MacOS,
	}
	m.Files.Unlink = append([]string(nil), gen.Unlink...)
	if configPath != "" {
		if cur, err := config.LoadManifest(configPath); err == nil {
			m.Backup = cur.Backup
		}
	}
	return m
}
