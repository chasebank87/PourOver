package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/exec"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/pam"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/policy"
	"github.com/chasebank87/PourOver/internal/selfupdate"
	"github.com/chasebank87/PourOver/internal/state"
)

// PlanResult is a reconcile plan plus the generation it was built from.
type PlanResult struct {
	Plan         plan.Plan
	Manifest     config.Manifest
	GenerationID string
	Generation   generation.Manifest
	// Warnings are non-fatal config findings (unknown keys, likely typos).
	Warnings []config.Warning
	// DeferredRemoves are package/tap/mas removes held back from Plan, so
	// apply skips them. They are held back until the first fully successful
	// apply on this machine (FirstApply) and, after that, until the user opts
	// in once (apply --prune, or an interactive yes recorded in lock.json as
	// removals_confirmed). PlanOptions.AllowFirstApplyRemoves keeps them.
	DeferredRemoves []plan.Action
	// FirstApply is true when no apply has fully succeeded on this machine
	// yet (lock.json has no applied_at). A failed or partial first apply
	// leaves it true.
	FirstApply bool
	// RemovalsConfirmed mirrors lock.json removals_confirmed: the user opted
	// in to removing undeclared packages.
	RemovalsConfirmed bool
	// RemovalsDeclined is true when the user already answered no to removing
	// exactly this held-back set (lock.json removals_declined_set equals
	// DeferredRemovesKey(DeferredRemoves)); frontends do not ask again until
	// the set changes.
	RemovalsDeclined bool
	// NeverActivated is set on rollback plans whose explicitly chosen
	// generation no successful run ever activated (frontends warn).
	NeverActivated bool
	// Preview is true when the generation was built in a temp dir and
	// discarded: GenerationID names no stored generation, so Plan is for
	// display only and must not be applied.
	Preview bool
}

// CanOptInDeferredRemoves reports whether a frontend may ask the user,
// interactively, to remove res.DeferredRemoves now (see
// IncludeDeferredRemoves). It is false on the first apply (removes stay held
// back until one apply fully succeeds; only --prune overrides that), when
// nothing is held back, and when the user already declined this exact
// held-back set (RemovalsDeclined). Never ask under --yes or without a
// terminal. Record a "no" with DeclineDeferredRemoves.
func CanOptInDeferredRemoves(res PlanResult) bool {
	return len(res.DeferredRemoves) > 0 && !res.FirstApply && !res.RemovalsDeclined
}

// IncludeDeferredRemoves returns res with DeferredRemoves moved into Plan,
// for a user who just confirmed them interactively. Apply the result with
// ApplyOptions.RemovesConfirmed (so the list is not asked again) and finalize
// with FinalizeOptions.RemovalsConfirmed (so lock.json records the opt-in),
// or use OptInDeferredRemoves, which records the opt-in right away.
func IncludeDeferredRemoves(res PlanResult) PlanResult {
	if len(res.DeferredRemoves) == 0 {
		return res
	}
	actions := make([]plan.Action, 0, len(res.Plan.Actions)+len(res.DeferredRemoves))
	actions = append(actions, res.Plan.Actions...)
	actions = append(actions, res.DeferredRemoves...)
	res.Plan = plan.Plan{Actions: actions}
	res.DeferredRemoves = nil
	return res
}

// OptInDeferredRemoves records the user's opt-in to removing undeclared
// packages in stateDir/lock.json now (removals_confirmed, as apply --prune
// does) and returns res with its held-back removes moved into the plan (see
// IncludeDeferredRemoves). It is the frontend API for a yes on a reviewed
// plan: apply the returned plan with ApplyOptions.RemovesConfirmed = true so
// the list is not asked again. Callers hold the run lock.
func OptInDeferredRemoves(stateDir string, res PlanResult) (PlanResult, error) {
	if err := updateRemovalsDecision(stateDir, func(l *state.Lock) {
		l.RemovalsConfirmed = true
		l.RemovalsDeclinedSet = ""
	}); err != nil {
		return res, err
	}
	return IncludeDeferredRemoves(res), nil
}

// DeclineDeferredRemoves records a "no" to removing res.DeferredRemoves in
// stateDir/lock.json (removals_declined_set), so later plans with the same
// held-back set do not ask again (CanOptInDeferredRemoves is false); a
// changed set is asked about again. --prune still opts in. A no-op when
// nothing is held back. Callers hold the run lock.
func DeclineDeferredRemoves(stateDir string, res PlanResult) error {
	if len(res.DeferredRemoves) == 0 {
		return nil
	}
	key := DeferredRemovesKey(res.DeferredRemoves)
	return updateRemovalsDecision(stateDir, func(l *state.Lock) {
		l.RemovalsDeclinedSet = key
	})
}

func updateRemovalsDecision(stateDir string, set func(*state.Lock)) error {
	if stateDir == "" {
		var err error
		if stateDir, err = paths.DefaultStateDir(); err != nil {
			return fmt.Errorf("state directory: %w", err)
		}
	}
	lock, err := state.LoadLock(stateDir)
	if err != nil {
		return fmt.Errorf("load lock: %w", err)
	}
	set(&lock)
	if err := state.WriteJSONAtomic(paths.LockFile(stateDir), lock); err != nil {
		return fmt.Errorf("write lock.json: %w", err)
	}
	return nil
}

// DeferredRemovesKey identifies a held-back remove set independent of order:
// the SHA-256 of its sorted "type name value" lines.
func DeferredRemovesKey(deferred []plan.Action) string {
	lines := make([]string, 0, len(deferred))
	for _, a := range deferred {
		lines = append(lines, string(a.Type)+"\x00"+a.Name+"\x00"+a.Value)
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// DeferredRemovesPrompt is the opt-in question for held-back removes.
func DeferredRemovesPrompt(deferred []plan.Action) string {
	names := make([]string, 0, len(deferred))
	for _, a := range deferred {
		names = append(names, removeLabel(a))
	}
	return exec.FormatListPrompt("Remove these installed packages that your config does not declare? "+
		"(asked once per list: the answer is saved. Yes also lets later applies remove undeclared packages per policy.uninstall_mode; "+
		"no keeps them and is asked again only if this list changes; --prune opts in at any time)", names)
}

// removeLabel names a package remove for prompts ("formula wget").
func removeLabel(a plan.Action) string {
	switch a.Type {
	case plan.ActionFormulaRemove:
		return "formula " + a.Name
	case plan.ActionCaskRemove:
		return "cask " + a.Name
	case plan.ActionTapRemove:
		return "tap " + a.Name
	case plan.ActionMasRemove:
		return fmt.Sprintf("mas %s (%s)", a.Name, a.Value)
	}
	return a.Name
}

// PlanOptions configures PlanFor.
type PlanOptions struct {
	ConfigPath     string
	Runner         discovery.Runner
	DefaultsRunner discovery.DefaultsRunner // nil → discovery.NewExecDefaultsRunner
	// MasRunner is used when packages.mas is configured (nil → NewExecMasRunner).
	MasRunner discovery.MasRunner
	StateDir  string    // empty → paths.DefaultStateDir
	At        time.Time // zero → time.Now
	// Persist stores the generation under StateDir so the plan can be
	// applied. When false (previews: plan, apply --dry-run, drift checks) the
	// generation is built in a temp dir that is removed before PlanFor
	// returns, so previews never accumulate generation dirs.
	Persist bool
	// AllowFirstApplyRemoves (--prune) keeps package/tap/mas removes in the
	// plan even on the first apply or before the user opted in (see
	// PlanResult.DeferredRemoves).
	AllowFirstApplyRemoves bool
}

// BuildPlan loads config at configPath, discovers current state via runner, and
// returns the merged reconcile plan. It is a read-only preview: the generation
// is built in a temp dir and discarded. Defaults discovery uses the system
// defaults runner. State is read from paths.DefaultStateDir for owned-file
// prune. MAS discovery uses discovery.NewExecMasRunner when packages.mas is
// configured.
func BuildPlan(ctx context.Context, configPath string, runner discovery.Runner) (plan.Plan, error) {
	res, err := PlanFor(ctx, PlanOptions{ConfigPath: configPath, Runner: runner})
	if err != nil {
		return plan.Plan{}, err
	}
	return res.Plan, nil
}

// BuildPlanWith is like BuildPlan but accepts explicit DefaultsRunner and
// MasRunner (useful for tests) and optional stateDir. It is a read-only
// preview (no generation is stored).
// When stateDir is empty, paths.DefaultStateDir is used for LoadLock / prune.
// When masRunner is nil and packages.mas is configured, NewExecMasRunner is used.
// When packages.mas is not configured, DiscoverMas is skipped.
// When DiscoverMas fails because mas is not on PATH, planning continues with
// an empty MasState so the implied formula_install mas can bootstrap.
func BuildPlanWith(ctx context.Context, configPath string, runner discovery.Runner, defaultsRunner discovery.DefaultsRunner, masRunner discovery.MasRunner, stateDir string) (plan.Plan, error) {
	res, err := PlanFor(ctx, PlanOptions{
		ConfigPath:     configPath,
		Runner:         runner,
		DefaultsRunner: defaultsRunner,
		MasRunner:      masRunner,
		StateDir:       stateDir,
	})
	if err != nil {
		return plan.Plan{}, err
	}
	return res.Plan, nil
}

// BuildGeneration evaluates Lua and writes a new activation generation (no
// live writes), then prunes old generations (PruneGenerations) so repeated
// builds do not pile up never-activated generations. The prune is best
// effort: the build succeeded, and the next apply prunes (and reports) again.
// Callers hold the run lock.
func BuildGeneration(configPath, stateDir string, at time.Time) (generation.BuildResult, config.Manifest, error) {
	manifest, err := config.LoadManifest(configPath)
	if err != nil {
		return generation.BuildResult{}, config.Manifest{}, fmt.Errorf("load config: %w", err)
	}
	if stateDir == "" {
		stateDir, err = paths.DefaultStateDir()
		if err != nil {
			return generation.BuildResult{}, config.Manifest{}, fmt.Errorf("state directory: %w", err)
		}
	}
	if at.IsZero() {
		at = time.Now()
	}
	// Same path as apply: an identical build reuses the current generation
	// instead of storing a duplicate.
	gen, err := buildPlanGeneration(stateDir, filepath.Dir(configPath), manifest, at, true)
	if err != nil {
		return generation.BuildResult{}, config.Manifest{}, err
	}
	_ = PruneGenerations(stateDir)
	return generation.BuildResult{Manifest: gen, Dir: generation.Dir(stateDir, gen.ID)}, manifest, nil
}

// BuildPlanResult builds and stores a generation, then plans live state
// against it. Use it when the plan will be applied; PreviewPlanResult is the
// read-only variant.
func BuildPlanResult(ctx context.Context, configPath string, runner discovery.Runner, defaultsRunner discovery.DefaultsRunner, masRunner discovery.MasRunner, stateDir string, at time.Time) (PlanResult, error) {
	return PlanFor(ctx, PlanOptions{
		ConfigPath:     configPath,
		Runner:         runner,
		DefaultsRunner: defaultsRunner,
		MasRunner:      masRunner,
		StateDir:       stateDir,
		At:             at,
		Persist:        true,
	})
}

// PreviewPlanResult is BuildPlanResult without storing the generation (for
// plan, apply --dry-run and drift checks). The result must not be applied.
func PreviewPlanResult(ctx context.Context, configPath string, runner discovery.Runner, defaultsRunner discovery.DefaultsRunner, masRunner discovery.MasRunner, stateDir string, at time.Time) (PlanResult, error) {
	return PlanFor(ctx, PlanOptions{
		ConfigPath:     configPath,
		Runner:         runner,
		DefaultsRunner: defaultsRunner,
		MasRunner:      masRunner,
		StateDir:       stateDir,
		At:             at,
	})
}

// PlanFor loads config, builds a generation (stored only when opts.Persist),
// and plans live state against it.
func PlanFor(ctx context.Context, opts PlanOptions) (PlanResult, error) {
	loaded, err := config.Load(opts.ConfigPath, config.LoadOptions{})
	if err != nil {
		return PlanResult{}, fmt.Errorf("load config: %w", err)
	}
	manifest := loaded.Manifest

	stateDir := opts.StateDir
	if stateDir == "" {
		stateDir, err = paths.DefaultStateDir()
		if err != nil {
			return PlanResult{}, fmt.Errorf("state directory: %w", err)
		}
	}
	at := opts.At
	if at.IsZero() {
		at = time.Now()
	}
	configDir := filepath.Dir(opts.ConfigPath)
	gen, err := buildPlanGeneration(stateDir, configDir, manifest, at, opts.Persist)
	if err != nil {
		return PlanResult{}, fmt.Errorf("build generation: %w", err)
	}

	res, err := planGeneration(ctx, generationPlanInput{
		gen:                    gen,
		stored:                 opts.Persist,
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
	res.Manifest = manifest
	res.Warnings = loaded.Warnings
	res.Preview = !opts.Persist
	return res, nil
}

// buildPlanGeneration evaluates the generation for a plan. Previews build into
// a temp dir that is removed on return. Persisted builds reuse the current
// generation when its content is identical (so repeated applies do not push
// real history out of the retention window), else store a new one.
func buildPlanGeneration(stateDir, configDir string, m config.Manifest, at time.Time, persist bool) (generation.Manifest, error) {
	if !persist {
		tmp, err := os.MkdirTemp("", "pourover-plan-")
		if err != nil {
			return generation.Manifest{}, err
		}
		defer os.RemoveAll(tmp)
		res, err := generation.Build(tmp, configDir, m, at)
		if err != nil {
			return generation.Manifest{}, err
		}
		return res.Manifest, nil
	}

	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return generation.Manifest{}, fmt.Errorf("create state dir: %w", err)
	}
	// Build next to the generations dir so the final rename stays on one filesystem.
	tmp, err := os.MkdirTemp(stateDir, ".generation-build-")
	if err != nil {
		return generation.Manifest{}, err
	}
	defer os.RemoveAll(tmp)
	res, err := generation.Build(tmp, configDir, m, at)
	if err != nil {
		return generation.Manifest{}, err
	}
	id := res.Manifest.ID
	// Reuse a stored copy only when it still holds every blob the fresh
	// build references; else store the fresh generation, so apply never
	// activates a generation with missing frozen content.
	if cur, err := generation.Current(stateDir); err == nil && cur != "" && generation.ContentKey(cur) == generation.ContentKey(id) && hasFreshBlobs(stateDir, cur, res.Manifest) {
		if man, err := generation.Load(stateDir, cur); err == nil {
			return man, nil
		}
	}
	dest := generation.Dir(stateDir, id)
	if _, err := os.Stat(dest); err == nil {
		// Same timestamp and same content: the stored copy is identical.
		if hasFreshBlobs(stateDir, id, res.Manifest) {
			if man, err := generation.Load(stateDir, id); err == nil {
				return man, nil
			}
		}
		if err := os.RemoveAll(dest); err != nil {
			return generation.Manifest{}, fmt.Errorf("replace incomplete generation %s: %w", id, err)
		}
	}
	if err := os.MkdirAll(generation.GenerationsDir(stateDir), 0o755); err != nil {
		return generation.Manifest{}, fmt.Errorf("generation mkdir: %w", err)
	}
	if err := os.Rename(res.Dir, dest); err != nil {
		return generation.Manifest{}, fmt.Errorf("store generation %s: %w", id, err)
	}
	return res.Manifest, nil
}

// hasFreshBlobs reports whether stored generation id holds every blob that
// fresh references, each a regular file whose content hashes to its name.
func hasFreshBlobs(stateDir, id string, fresh generation.Manifest) bool {
	return generationBlobError(stateDir, id, fresh.Files, "") == nil
}

// blobState is what checkBlob found.
type blobState int

const (
	blobGood    blobState = iota
	blobMissing           // absent, not a regular file, or unreadable
	blobDamaged           // a regular file whose content does not hash to its name
)

// checkBlob checks the blob at path the way apply reads it (symlinks
// followed): a regular file whose SHA-256 is hash. The whole file is hashed,
// streamed: a truncated or altered blob must fail before any package or
// defaults action runs, not halfway through an apply.
func checkBlob(path, hash string) blobState {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return blobMissing
	}
	got, err := generation.HashFile(path)
	if err != nil {
		return blobMissing
	}
	if got != hash {
		return blobDamaged
	}
	return blobGood
}

// Hints for the incomplete/damaged generation error: a historical
// generation (rollback, doctor's default rollback target) cannot be rebuilt,
// so the user picks another one; the current config's generation is rebuilt.
const (
	blobHintHistorical = "pick another generation: pourover generations list"
	blobHintCurrent    = "run pourover build"
	// blobHintApply is for Apply's own preflight, which does not know
	// whether its plan came from rollback or the current config.
	blobHintApply = "pick another generation or run pourover build"
)

// generationBlobError checks the blob of every entry in files (each hash
// once) in stored generation id and returns the error for the first that is
// missing or damaged (see incompleteGenerationError), or nil when all are
// good. hint is the parenthesized advice.
func generationBlobError(stateDir, id string, files []generation.FileEntry, hint string) error {
	checked := map[string]struct{}{}
	for _, f := range files {
		if f.Hash == "" {
			continue
		}
		if _, ok := checked[f.Hash]; ok {
			continue
		}
		checked[f.Hash] = struct{}{}
		switch checkBlob(generation.BlobPath(stateDir, id, f.Hash), f.Hash) {
		case blobMissing:
			return incompleteGenerationError(id, f.Target, false, hint)
		case blobDamaged:
			return incompleteGenerationError(id, f.Target, true, hint)
		}
	}
	return nil
}

// planBlobError is generationBlobError for the file writes in p (the only
// blobs an apply of p reads).
func planBlobError(stateDir, id string, p plan.Plan, hint string) error {
	var files []generation.FileEntry
	for _, a := range p.Actions {
		switch a.Type {
		case plan.ActionLinkCreate, plan.ActionLinkUpdate, plan.ActionLinkReplace, plan.ActionManagedCopy, plan.ActionTemplateWrite:
			files = append(files, generation.FileEntry{Target: a.Name, Hash: a.Value})
		}
	}
	return generationBlobError(stateDir, id, files, hint)
}

// incompleteGenerationError reports a stored generation whose frozen content
// for target is missing or (damaged) does not match its hash.
func incompleteGenerationError(id, target string, damaged bool, hint string) error {
	msg := fmt.Sprintf("generation %s is incomplete: missing frozen content for %s", id, tildePath(target))
	if damaged {
		msg = fmt.Sprintf("generation %s is damaged: frozen content for %s does not match its hash", id, tildePath(target))
	}
	if hint != "" {
		msg += " (" + hint + ")"
	}
	return errors.New(msg)
}

// tildePath shows path under $HOME as ~/...
func tildePath(path string) string { return paths.DisplayHome(path) }

type generationPlanInput struct {
	gen generation.Manifest
	// stored is true when gen is a stored generation (not a discarded
	// preview build): its file blobs must exist for the plan to apply.
	stored bool
	// historical is true for a generation other than the current config's
	// (rollback): it cannot be rebuilt, which the blob error's hint says.
	historical             bool
	configDir              string
	stateDir               string
	runner                 discovery.Runner
	defaultsRunner         discovery.DefaultsRunner
	masRunner              discovery.MasRunner
	allowFirstApplyRemoves bool
}

// planGeneration plans live state against a generation manifest (fresh or
// stored). Manifest/Warnings/Preview are left for the caller to fill.
func planGeneration(ctx context.Context, in generationPlanInput) (PlanResult, error) {
	gen := in.gen
	runner := in.runner
	defaultsRunner := in.defaultsRunner
	if defaultsRunner == nil {
		defaultsRunner = discovery.NewExecDefaultsRunner()
	}
	masRunner := in.masRunner

	lock, err := state.LoadLock(in.stateDir)
	if err != nil {
		return PlanResult{}, fmt.Errorf("load lock: %w", err)
	}
	// Only a fully successful apply writes applied_at (state.PersistApplyState);
	// a partial apply's lock.json carries owned_files alone.
	firstApply := lock.AppliedAt == ""

	// Files are planned first: a stored generation whose frozen content the
	// file writes need is missing or damaged fails here, before any package,
	// mas or defaults discovery runs (and so long before any action).
	replaceMode := policy.ResolveFileReplace(string(gen.Policy.FileReplace))
	genStatuses, err := generation.DiscoverFiles(gen.Files, generation.DiscoverOptions{ConfigDir: in.configDir, StateDir: in.stateDir})
	if err != nil {
		return PlanResult{}, fmt.Errorf("discover generation files: %w", err)
	}
	filePlan, err := plan.BuildGenerationFilePlanWithHashes(genStatuses, replaceMode, lock.AppliedHashes)
	if err != nil {
		return PlanResult{}, err
	}
	if in.stored {
		hint := blobHintCurrent
		if in.historical {
			hint = blobHintHistorical
		}
		// A rollback re-activates the whole generation, so every frozen file
		// must be intact, not just the ones this plan writes: otherwise a
		// damaged generation could become current after packages changed.
		var blobErr error
		if in.historical {
			blobErr = generationBlobError(in.stateDir, gen.ID, gen.Files, hint)
		} else {
			blobErr = planBlobError(in.stateDir, gen.ID, filePlan, hint)
		}
		if blobErr != nil {
			return PlanResult{}, blobErr
		}
	}

	brewState, err := discovery.DiscoverBrew(ctx, runner)
	if err != nil {
		return PlanResult{}, fmt.Errorf("discover brew: %w", err)
	}
	pamCfg := gen.MacOS.Security.PAM.SudoLocal
	packages := plan.ExpandPAMFormulae(gen.Packages, pamCfg)
	packages = plan.ExpandMasFormulae(packages)

	var autoPlan plan.Plan
	autoInstalled := false
	if packages.AutoUpdate.Configured {
		autoState, err := discovery.DefaultAutoupdateProbe.Discover()
		if err != nil {
			return PlanResult{}, fmt.Errorf("discover autoupdate: %w", err)
		}
		autoInstalled = autoState.Installed || autoState.Running
		autoPlan = plan.BuildAutoUpdatePlan(packages.AutoUpdate, autoState)
	}
	packages = plan.ExpandAutoUpdateTap(packages, brewState.Taps, autoInstalled)
	deps, err := discovery.FormulaDependencyClosure(ctx, runner, packages.Formulae)
	if err != nil {
		return PlanResult{}, fmt.Errorf("formula deps: %w", err)
	}
	brewState.ProtectedFormulae = deps
	brewState = protectSelfInstall(brewState, homebrewManagedFn())
	brewPlan := plan.BuildBrewPlan(packages, brewState)
	brewPlan, err = plan.AdviseCaskRenames(ctx, runner, brewPlan, brewState.Casks)
	if err != nil {
		return PlanResult{}, fmt.Errorf("detect cask renames: %w", err)
	}

	var masPlan plan.Plan
	if packages.MasConfigured {
		if masRunner == nil {
			masRunner = discovery.NewExecMasRunner()
		}
		masState, err := discovery.DiscoverMas(ctx, masRunner)
		if err != nil {
			if discovery.IsMasNotFound(err) {
				masState = discovery.MasState{}
			} else {
				return PlanResult{}, fmt.Errorf("discover mas: %w", err)
			}
		}
		// mas list uses Spotlight; after wipe/restore apps may sit on disk while
		// the index is cold. Treat desired on-disk apps as installed so we do
		// not re-run mas install (and so we never invent undeclared removes).
		masState = discovery.MergeDesiredMasOnDisk(masState, packages.Mas, discovery.DefaultMasDiskProbe)
		masPlan = plan.BuildMasPlan(packages, masState)
	}

	pamPlan, err := buildPAMPlan(ctx, runner, pamCfg, plan.DefaultPAMSudoLocalPath, plan.DefaultPAMSudoPath)
	if err != nil {
		return PlanResult{}, fmt.Errorf("plan pam: %w", err)
	}

	desired := config.FlattenDefaults(gen.MacOS.Defaults)
	statuses, err := discovery.DiscoverDefaults(ctx, defaultsRunner, desired)
	if err != nil {
		return PlanResult{}, fmt.Errorf("discover macos defaults: %w", err)
	}
	defaultsPlan := plan.BuildDefaultsPlan(statuses)

	unlinkStatuses, err := discovery.DiscoverUnlinkPaths(gen.Unlink, in.configDir)
	if err != nil {
		return PlanResult{}, fmt.Errorf("discover unlink paths: %w", err)
	}
	unlinkPlan, err := plan.BuildUnlinkPlan(unlinkStatuses)
	if err != nil {
		return PlanResult{}, err
	}

	filesMode := policy.ResolveFilesMode(string(gen.Policy.FilesMode))
	prunePlan := plan.BuildFilePrunePlan(lock.OwnedFiles, generation.DeclaredTargets(gen), filesMode)

	// brew (incl. autoupdate) → mas → pam → macos defaults → generation files → unlinks → prune
	merged := plan.MergePlans(brewPlan, autoPlan, masPlan, pamPlan, defaultsPlan, filePlan, unlinkPlan, prunePlan)

	var deferred []plan.Action
	mode := policy.ResolveMode(string(gen.Policy.UninstallMode))
	if (firstApply || !lock.RemovalsConfirmed) && !in.allowFirstApplyRemoves && mode != config.UninstallModeNonDestructive {
		merged, deferred = splitPackageRemoves(merged)
	}
	declined := len(deferred) > 0 && lock.RemovalsDeclinedSet != "" && lock.RemovalsDeclinedSet == DeferredRemovesKey(deferred)
	return PlanResult{
		Plan:              merged,
		GenerationID:      gen.ID,
		Generation:        gen,
		DeferredRemoves:   deferred,
		FirstApply:        firstApply,
		RemovalsConfirmed: lock.RemovalsConfirmed,
		RemovalsDeclined:  declined,
	}, nil
}

// IsPackageRemove reports whether a is a formula/cask/tap/mas remove.
func IsPackageRemove(a plan.Action) bool {
	switch a.Type {
	case plan.ActionFormulaRemove, plan.ActionCaskRemove, plan.ActionTapRemove, plan.ActionMasRemove:
		return true
	}
	return false
}

func splitPackageRemoves(p plan.Plan) (plan.Plan, []plan.Action) {
	var kept, removes []plan.Action
	for _, a := range p.Actions {
		if IsPackageRemove(a) {
			removes = append(removes, a)
			continue
		}
		kept = append(kept, a)
	}
	return plan.Plan{Actions: kept}, removes
}

func buildPAMPlan(ctx context.Context, runner discovery.Runner, cfg config.SudoLocalPAM, sudoLocalPath, sudoPath string) (plan.Plan, error) {
	if !cfg.Configured {
		return plan.Plan{}, nil
	}

	reattachPath, watchidPath, err := resolvePAMModulePaths(ctx, runner, cfg)
	if err != nil {
		return plan.Plan{}, err
	}

	sudoLocalContent, sudoLocalExists, err := readOptionalFile(sudoLocalPath)
	if err != nil {
		return plan.Plan{}, fmt.Errorf("read %s: %w", sudoLocalPath, err)
	}
	sudoContent, _, err := readOptionalFile(sudoPath)
	if err != nil {
		return plan.Plan{}, fmt.Errorf("read %s: %w", sudoPath, err)
	}

	return plan.BuildPAMPlan(plan.PAMDiffInput{
		Config:           cfg,
		SudoLocalPath:    sudoLocalPath,
		SudoPath:         sudoPath,
		SudoLocalContent: sudoLocalContent,
		SudoLocalExists:  sudoLocalExists,
		SudoContent:      sudoContent,
		ReattachPath:     reattachPath,
		WatchIDPath:      watchidPath,
	}), nil
}

func resolvePAMModulePaths(ctx context.Context, runner discovery.Runner, cfg config.SudoLocalPAM) (reattach, watchid string, err error) {
	if !cfg.Enable {
		return "", "", nil
	}
	if cfg.Reattach {
		prefix, err := discovery.BrewPrefix(ctx, runner, "pam-reattach")
		if err != nil {
			return "", "", err
		}
		reattach = pam.ModulePath(prefix, "pam_reattach.so")
	}
	if cfg.WatchIDAuth {
		// pam-watchid is not a Homebrew core formula; search common install paths.
		brewRoot, _ := discovery.BrewPrefix(ctx, runner, "")
		candidates := pam.DefaultWatchIDSearchPaths(brewRoot)
		found, ok := pam.FindModule(candidates)
		if ok {
			watchid = found
		}
		// Missing watchid: omit the line (reattach/Touch ID still apply). Doctor warns.
	}
	return reattach, watchid, nil
}

func readOptionalFile(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

// PlanFileDiffs returns unified diffs (live -> new) for res's file write
// actions, in plan order (see plan.FileDiffs). Stored generations supply the
// new bytes from their blobs; previews (res.Preview, whose temp generation
// is gone) read the config sources under configDir instead.
func PlanFileDiffs(res PlanResult, stateDir, configDir string) []plan.FileDiff {
	opts := plan.FileDiffOptions{StateDir: stateDir, ConfigDir: configDir}
	if !res.Preview {
		opts.GenerationID = res.GenerationID
	}
	return plan.FileDiffs(res.Plan, opts)
}

// homebrewManagedFn reports whether Homebrew installed the running binary;
// tests replace it.
var homebrewManagedFn = selfupdate.HomebrewManaged

// protectSelfInstall keeps a Homebrew-installed pourover from planning its
// own removal. When homebrewManaged is true, the pourover formula and its tap
// are protected even if packages.lua does not declare them, so apply and
// upgrade --prune never uninstall the running binary or untap its source.
func protectSelfInstall(state discovery.BrewState, homebrewManaged bool) discovery.BrewState {
	if !homebrewManaged {
		return state
	}
	state.ProtectedFormulae = append(append([]string{}, state.ProtectedFormulae...), selfupdate.HomebrewFormula)
	state.ProtectedTaps = append(append([]string{}, state.ProtectedTaps...), selfupdate.HomebrewTap)
	return state
}
