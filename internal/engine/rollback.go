package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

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
	At           string            // history timestamp (RFC 3339)
	Kind         state.HistoryKind // apply, upgrade or rollback
}

// ListActivations returns successful generation activations from history,
// newest first. Failed or interrupted runs, and records written before
// history stored generation ids, are not activations.
func ListActivations(stateDir string) ([]Activation, error) {
	recs, err := ListHistory(stateDir)
	if err != nil {
		return nil, err
	}
	var out []Activation
	for _, r := range recs {
		e := r.Entry
		if !e.Success || e.GenerationID == "" {
			continue
		}
		kind := e.Kind
		if kind == "" {
			kind = state.HistoryKindApply
		}
		out = append(out, Activation{GenerationID: e.GenerationID, At: e.Timestamp, Kind: kind})
	}
	return out, nil
}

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
