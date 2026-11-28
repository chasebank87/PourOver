package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
)

// GenerationInfo summarizes one stored activation generation.
type GenerationInfo struct {
	ID        string `json:"id"`
	CreatedAt string `json:"created_at"`
	Current   bool   `json:"current"`
	Taps      int    `json:"taps"`
	Formulae  int    `json:"formulae"`
	Casks     int    `json:"casks"`
	Mas       int    `json:"mas"`
	Files     int    `json:"files"`
}

// ListGenerations returns stored generations, newest first. Generation ids
// start with a UTC timestamp, so id order is creation order. Dirs without a
// readable manifest are skipped.
func ListGenerations(stateDir string) ([]GenerationInfo, error) {
	ids, err := generationIDs(stateDir)
	if err != nil {
		return nil, err
	}
	current, err := generation.Current(stateDir)
	if err != nil {
		return nil, fmt.Errorf("read current generation: %w", err)
	}
	out := make([]GenerationInfo, 0, len(ids))
	for i := len(ids) - 1; i >= 0; i-- {
		man, err := generation.Load(stateDir, ids[i])
		if err != nil {
			continue
		}
		out = append(out, GenerationInfo{
			ID:        man.ID,
			CreatedAt: man.CreatedAt,
			Current:   ids[i] == current,
			Taps:      len(man.Packages.Taps),
			Formulae:  len(man.Packages.Formulae),
			Casks:     len(man.Packages.Casks),
			Mas:       len(man.Packages.Mas),
			Files:     len(man.Files),
		})
	}
	return out, nil
}

// generationIDs returns ids of generation dirs holding a manifest, oldest first.
func generationIDs(stateDir string) ([]string, error) {
	ents, err := os.ReadDir(generation.GenerationsDir(stateDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var ids []string
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(generation.Dir(stateDir, e.Name()), "manifest.json")); err != nil {
			continue
		}
		ids = append(ids, e.Name())
	}
	sort.Strings(ids)
	return ids, nil
}

// ResolveRollbackTarget returns the generation to roll back to. With an id it
// loads that generation. Without one it picks the generation created just
// before the current one.
func ResolveRollbackTarget(stateDir, id string) (generation.Manifest, error) {
	if id != "" {
		if id != filepath.Base(id) || id == "." || id == ".." {
			return generation.Manifest{}, fmt.Errorf("invalid generation id %q", id)
		}
		if _, err := os.Stat(generation.Dir(stateDir, id)); err != nil {
			return generation.Manifest{}, fmt.Errorf("generation %q not found (see pourover generations list)", id)
		}
		return generation.Load(stateDir, id)
	}
	current, err := generation.Current(stateDir)
	if err != nil {
		return generation.Manifest{}, fmt.Errorf("read current generation: %w", err)
	}
	if current == "" {
		return generation.Manifest{}, fmt.Errorf("no current generation recorded yet (run pourover apply first, or pass a generation id)")
	}
	ids, err := generationIDs(stateDir)
	if err != nil {
		return generation.Manifest{}, err
	}
	idx := sort.SearchStrings(ids, current)
	if idx >= len(ids) || ids[idx] != current {
		return generation.Manifest{}, fmt.Errorf("current generation %s is missing; pass a generation id (see pourover generations list)", current)
	}
	if idx == 0 {
		return generation.Manifest{}, fmt.Errorf("no generation older than the current one (%s) to roll back to", current)
	}
	return generation.Load(stateDir, ids[idx-1])
}

// RollbackOptions configures BuildRollbackPlan.
type RollbackOptions struct {
	// ConfigPath locates the config dir (for unlink paths and legacy-link
	// detection) and supplies backup settings for the post-apply snapshot.
	// The generation's frozen packages/files are what gets applied.
	ConfigPath     string
	StateDir       string // empty → paths.DefaultStateDir
	GenerationID   string // empty → the generation before the current one
	Runner         discovery.Runner
	DefaultsRunner discovery.DefaultsRunner
	MasRunner      discovery.MasRunner
	// AllowFirstApplyRemoves: see PlanOptions.
	AllowFirstApplyRemoves bool
}

// BuildRollbackPlan plans live state against a stored generation's frozen
// manifest and file blobs. Apply the result like any plan (Apply then
// FinalizeApply with GenerationID = result.GenerationID); that re-activates
// the generation. Packages are reconciled to that generation's package list.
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
	gen, err := ResolveRollbackTarget(stateDir, opts.GenerationID)
	if err != nil {
		return PlanResult{}, err
	}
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
