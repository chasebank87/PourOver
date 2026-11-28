package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/state"
)

func writeConfig(t *testing.T, dir, lua string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "pourover.lua")
	if err := os.WriteFile(path, []byte(lua), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func generationDirs(t *testing.T, stateDir string) []string {
	t.Helper()
	ents, err := os.ReadDir(generation.GenerationsDir(stateDir))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func TestPlanPreviews_DoNotStoreGenerations(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	configPath := writeConfig(t, filepath.Join(root, "cfg"), `return { packages = { formulae = { "git" } } }`)
	stateDir := filepath.Join(root, "state")
	runner := &stubBrewRunner{formulae: "git\n"}

	if _, err := BuildPlanWith(context.Background(), configPath, runner, discovery.NewExecDefaultsRunner(), nil, stateDir); err != nil {
		t.Fatal(err)
	}
	res, err := PreviewPlanResult(context.Background(), configPath, runner, discovery.NewExecDefaultsRunner(), nil, stateDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !res.Preview || res.GenerationID == "" {
		t.Fatalf("preview result = %+v", res)
	}
	if dirs := generationDirs(t, stateDir); len(dirs) != 0 {
		t.Fatalf("previews stored generations: %v", dirs)
	}
	if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
		t.Fatalf("preview created the state dir (err=%v)", err)
	}
}

func TestBuildPlanResult_ReusesCurrentGenerationWhenUnchanged(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	cfgDir := filepath.Join(root, "cfg")
	configPath := writeConfig(t, cfgDir, `return { packages = { formulae = { "git" } } }`)
	stateDir := filepath.Join(root, "state")
	runner := &stubBrewRunner{formulae: "git\n"}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	first, err := BuildPlanResult(context.Background(), configPath, runner, discovery.NewExecDefaultsRunner(), nil, stateDir, t0)
	if err != nil {
		t.Fatal(err)
	}
	if first.Preview {
		t.Fatal("BuildPlanResult must persist")
	}
	if _, err := generation.Load(stateDir, first.GenerationID); err != nil {
		t.Fatalf("generation not stored: %v", err)
	}
	if err := generation.SetCurrent(stateDir, first.GenerationID); err != nil {
		t.Fatal(err)
	}

	again, err := BuildPlanResult(context.Background(), configPath, runner, discovery.NewExecDefaultsRunner(), nil, stateDir, t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if again.GenerationID != first.GenerationID {
		t.Fatalf("unchanged config got new generation %s (current %s)", again.GenerationID, first.GenerationID)
	}
	if dirs := generationDirs(t, stateDir); len(dirs) != 1 {
		t.Fatalf("generation dirs = %v, want 1", dirs)
	}

	writeConfig(t, cfgDir, `return { packages = { formulae = { "git", "fzf" } } }`)
	changed, err := BuildPlanResult(context.Background(), configPath, runner, discovery.NewExecDefaultsRunner(), nil, stateDir, t0.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if changed.GenerationID == first.GenerationID {
		t.Fatal("changed config must get a new generation")
	}
	if dirs := generationDirs(t, stateDir); len(dirs) != 2 {
		t.Fatalf("generation dirs = %v, want 2", dirs)
	}
	ents, _ := os.ReadDir(stateDir)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".generation-build-") {
			t.Fatalf("leftover build dir %s", e.Name())
		}
	}
}

func TestPlanFor_FirstApplyDefersPackageRemoves(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	cfgDir := filepath.Join(root, "cfg")
	configPath := writeConfig(t, cfgDir, `return { packages = { formulae = { "git" } }, policy = { uninstall_mode = "strict" } }`)
	stateDir := filepath.Join(root, "state")
	runner := &stubBrewRunner{formulae: "git\nwget\n"}
	ctx := context.Background()

	res, err := PlanFor(ctx, PlanOptions{ConfigPath: configPath, Runner: runner, StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	if names := plan.ActionNames(res.Plan, plan.ActionFormulaRemove); len(names) != 0 {
		t.Fatalf("first apply plan removes %v", names)
	}
	if len(res.DeferredRemoves) != 1 || res.DeferredRemoves[0].Name != "wget" {
		t.Fatalf("deferred = %+v, want wget", res.DeferredRemoves)
	}

	res, err = PlanFor(ctx, PlanOptions{ConfigPath: configPath, Runner: runner, StateDir: stateDir, AllowFirstApplyRemoves: true})
	if err != nil {
		t.Fatal(err)
	}
	if names := plan.ActionNames(res.Plan, plan.ActionFormulaRemove); len(names) != 1 || len(res.DeferredRemoves) != 0 {
		t.Fatalf("--prune plan removes %v deferred %v", names, res.DeferredRemoves)
	}

	if !res.FirstApply || CanOptInDeferredRemoves(res) {
		t.Fatalf("first apply: FirstApply=%v CanOptIn=%v", res.FirstApply, CanOptInDeferredRemoves(res))
	}

	// A failed/partial first apply writes lock.json without applied_at:
	// still the first apply.
	if err := FinalizeApply(FinalizeOptions{StateDir: stateDir, SucceededFileTargets: []string{filepath.Join(root, "home", ".x")}}, plan.Plan{}, errors.New("brew failed")); err != nil && err.Error() != "brew failed" {
		t.Fatal(err)
	}
	if _, err := os.Stat(paths.LockFile(stateDir)); err != nil {
		t.Fatalf("partial apply wrote no lock.json: %v", err)
	}
	res, err = PlanFor(ctx, PlanOptions{ConfigPath: configPath, Runner: runner, StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.DeferredRemoves) != 1 || !res.FirstApply {
		t.Fatalf("after partial first apply: deferred %v FirstApply=%v", res.DeferredRemoves, res.FirstApply)
	}

	// After a successful apply, removes stay held back until the opt-in,
	// but may now be offered interactively.
	if err := state.PersistApplyState(stateDir, config.Manifest{}, plan.Plan{}, time.Now(), nil, ""); err != nil {
		t.Fatal(err)
	}
	res, err = PlanFor(ctx, PlanOptions{ConfigPath: configPath, Runner: runner, StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	if names := plan.ActionNames(res.Plan, plan.ActionFormulaRemove); len(names) != 0 || len(res.DeferredRemoves) != 1 {
		t.Fatalf("after first apply without opt-in: removes %v deferred %v", names, res.DeferredRemoves)
	}
	if res.FirstApply || !CanOptInDeferredRemoves(res) {
		t.Fatalf("after first apply: FirstApply=%v CanOptIn=%v", res.FirstApply, CanOptInDeferredRemoves(res))
	}
	in := IncludeDeferredRemoves(res)
	if names := plan.ActionNames(in.Plan, plan.ActionFormulaRemove); len(names) != 1 || len(in.DeferredRemoves) != 0 {
		t.Fatalf("IncludeDeferredRemoves: removes %v deferred %v", names, in.DeferredRemoves)
	}
	if !strings.Contains(DeferredRemovesPrompt(res.DeferredRemoves), "formula wget") {
		t.Fatalf("prompt = %q", DeferredRemovesPrompt(res.DeferredRemoves))
	}

	// The opt-in is saved by finalize and kept by later successful applies.
	if err := FinalizeApply(FinalizeOptions{StateDir: stateDir, RemovalsConfirmed: true, SkipRetention: true}, plan.Plan{}, nil); err != nil && !IsWarning(err) {
		t.Fatal(err)
	}
	if err := FinalizeApply(FinalizeOptions{StateDir: stateDir, SkipRetention: true}, plan.Plan{}, nil); err != nil && !IsWarning(err) {
		t.Fatal(err)
	}
	lock, err := state.LoadLock(stateDir)
	if err != nil || !lock.RemovalsConfirmed {
		t.Fatalf("lock.RemovalsConfirmed = %v (%v), want true", lock.RemovalsConfirmed, err)
	}
	res, err = PlanFor(ctx, PlanOptions{ConfigPath: configPath, Runner: runner, StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	if names := plan.ActionNames(res.Plan, plan.ActionFormulaRemove); len(names) != 1 || len(res.DeferredRemoves) != 0 {
		t.Fatalf("after opt-in: removes %v deferred %v", names, res.DeferredRemoves)
	}
}

func TestFinalizeApply_RemovalsConfirmedSavedOnFailedApply(t *testing.T) {
	stateDir := t.TempDir()
	applyErr := errors.New("brew failed")
	if err := FinalizeApply(FinalizeOptions{StateDir: stateDir, RemovalsConfirmed: true}, plan.Plan{}, applyErr); !errors.Is(err, applyErr) {
		t.Fatalf("err = %v", err)
	}
	lock, err := state.LoadLock(stateDir)
	if err != nil || !lock.RemovalsConfirmed || lock.AppliedAt != "" {
		t.Fatalf("lock = %+v (%v), want removals_confirmed without applied_at", lock, err)
	}
}

func TestPlanFor_ReturnsConfigWarnings(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	configPath := writeConfig(t, filepath.Join(root, "cfg"), `return { packages = { formulae = {} }, policy = { uninstal_mode = "safe" } }`)
	res, err := PlanFor(context.Background(), PlanOptions{ConfigPath: configPath, Runner: &stubBrewRunner{}, StateDir: filepath.Join(root, "state")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 1 || res.Warnings[0].Path != "policy.uninstal_mode" {
		t.Fatalf("warnings = %+v", res.Warnings)
	}
}

type anyBrewRunner struct {
	calls  [][]string
	onCall func(args []string)
}

func (r *anyBrewRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.calls = append(r.calls, append([]string(nil), args...))
	if r.onCall != nil {
		r.onCall(args)
	}
	return nil, nil
}

func manyRemoves(n int) plan.Plan {
	var p plan.Plan
	for i := 0; i < n; i++ {
		p.Actions = append(p.Actions, plan.Action{Type: plan.ActionFormulaRemove, Name: fmt.Sprintf("pkg%d", i)})
	}
	return p
}

func TestApply_LargeRemoveAlwaysConfirmsInStrictMode(t *testing.T) {
	runner := &anyBrewRunner{}
	conf := &promptConfirmer{}
	_, err := Apply(context.Background(), runner, manyRemoves(LargeRemoveThreshold+1), ApplyOptions{
		Mode:    config.UninstallModeStrict,
		Confirm: conf,
		Quiet:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if conf.prompt == "" {
		t.Fatal("strict mode with a large remove batch must prompt")
	}
	if len(runner.calls) != 0 {
		t.Fatalf("declined prompt still ran %v", runner.calls)
	}

	// At the threshold strict mode keeps removing without a prompt.
	runner = &anyBrewRunner{}
	conf = &promptConfirmer{}
	res, err := Apply(context.Background(), runner, manyRemoves(LargeRemoveThreshold), ApplyOptions{
		Mode:    config.UninstallModeStrict,
		Confirm: conf,
		Quiet:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if conf.prompt != "" || res.Removed != LargeRemoveThreshold {
		t.Fatalf("prompt=%q removed=%d", conf.prompt, res.Removed)
	}
}

func TestApply_LargeRemoveWithYesWarns(t *testing.T) {
	runner := &anyBrewRunner{}
	var warnings []string
	res, err := Apply(context.Background(), runner, manyRemoves(LargeRemoveThreshold+5), ApplyOptions{
		Mode:    config.UninstallModeSafe,
		AutoYes: true,
		Quiet:   true,
		Warn:    func(msg string) { warnings = append(warnings, msg) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Removed != LargeRemoveThreshold+5 {
		t.Fatalf("Removed = %d", res.Removed)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "WARNING") || !strings.Contains(warnings[0], "25 packages") {
		t.Fatalf("warnings = %v", warnings)
	}
}

func TestApply_FailuresCountedWithoutProgress(t *testing.T) {
	runner := &recordingApplyRunner{failInstall: map[string]bool{"bad": true}}
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionFormulaInstall, Name: "bad"},
		{Type: plan.ActionFormulaInstall, Name: "good"},
	}}
	res, err := Apply(context.Background(), runner, p, ApplyOptions{Quiet: true})
	if err == nil {
		t.Fatal("want error")
	}
	if res.Failures != 1 {
		t.Fatalf("Failures = %d with nil Progress, want 1", res.Failures)
	}
}

func TestFailureCounter_ErrorWithoutFailedLineCounts(t *testing.T) {
	c := newFailureCounter(nil)
	_ = c.track(func() error { return errors.New("sudo -v: denied") })
	if c.n != 1 {
		t.Fatalf("n = %d, want 1", c.n)
	}
	_ = c.track(func() error {
		c.progress("failed: x")
		return errors.New("x")
	})
	if c.n != 2 {
		t.Fatalf("n = %d, want 2 (no double count)", c.n)
	}
}

func TestApply_CancelStopsBetweenActions(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner := &anyBrewRunner{onCall: func(args []string) {
		if len(args) == 2 && args[0] == "install" && args[1] == "first" {
			cancel()
		}
	}}
	target := filepath.Join(root, "file")
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionFormulaInstall, Name: "first"},
		{Type: plan.ActionFormulaInstall, Name: "second"},
		{Type: plan.ActionFileUnlink, Name: target},
	}}
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Apply(ctx, runner, p, ApplyOptions{Quiet: true})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if res.Formulae != 1 || len(runner.calls) != 1 {
		t.Fatalf("formulae=%d calls=%v, want only the first install", res.Formulae, runner.calls)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("later phase ran after cancel: %v", err)
	}
}

func TestFinalizeApply_PartialApplyRecordsAppliedHashes(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "zshrc")
	// The live file was edited after apply wrote it (e.g. at a prompt): the
	// payload hash is recorded, not the live bytes.
	if err := os.WriteFile(target, []byte("edited during the run\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	payload := generation.HashBytes([]byte("written\n"))
	p := plan.Plan{Actions: []plan.Action{{Type: plan.ActionLinkCreate, Name: target, Value: payload}}}
	applyErr := errors.New("brew install failed")
	err := FinalizeApply(FinalizeOptions{
		StateDir:             dir,
		GenerationID:         "g1",
		SucceededFileTargets: []string{target},
	}, p, applyErr)
	if !errors.Is(err, applyErr) {
		t.Fatalf("err = %v", err)
	}
	lock, err := state.LoadLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if lock.AppliedHashes[target] != payload {
		t.Fatalf("applied hashes = %v, want payload %s for %s", lock.AppliedHashes, payload, target)
	}
}

func TestFinalizeApply_SnapshotFailureIsWarning(t *testing.T) {
	dir := t.TempDir()
	// A file where the snapshots dir should be makes the snapshot fail.
	if err := os.WriteFile(paths.SnapshotsDir(dir), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := plan.Plan{Actions: []plan.Action{{Type: plan.ActionFormulaInstall, Name: "git"}}}

	var warned []string
	err := FinalizeApply(FinalizeOptions{StateDir: dir, Warn: func(m string) { warned = append(warned, m) }}, p, nil)
	if err != nil {
		t.Fatalf("err = %v, want nil (warning only)", err)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "snapshot") {
		t.Fatalf("warned = %v", warned)
	}

	err = FinalizeApply(FinalizeOptions{StateDir: dir}, p, nil)
	if !IsWarning(err) {
		t.Fatalf("err = %v, want *WarningError without Warn", err)
	}
	if _, statErr := os.Stat(paths.LockFile(dir)); statErr != nil {
		t.Fatalf("lock not written: %v", statErr)
	}
	if IsWarning(errors.Join(errors.New("real"), err)) {
		t.Fatal("a joined real error is not just a warning")
	}
}

func buildGen(t *testing.T, stateDir, cfgDir string, formulae []string, at time.Time) string {
	t.Helper()
	m := config.Manifest{Packages: config.Packages{Formulae: formulae}}
	res, err := generation.Build(stateDir, cfgDir, m, at)
	if err != nil {
		t.Fatal(err)
	}
	return res.Manifest.ID
}

// recordActivation writes a history record as FinalizeApply does for a run
// that activated (success) or tried to activate generation id.
func recordActivation(t *testing.T, stateDir, id string, at time.Time, success bool) {
	t.Helper()
	var applyErr error
	if !success {
		applyErr = errors.New("brew failed")
	}
	entry := state.NewHistoryEntry(plan.Plan{}, "", at, applyErr).WithKind(state.HistoryKindApply)
	entry.GenerationID = id
	if _, err := state.AppendHistory(stateDir, entry, at); err != nil {
		t.Fatal(err)
	}
}

func TestResolveRollbackTarget(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	cfgDir := filepath.Join(root, "cfg")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a := buildGen(t, stateDir, cfgDir, []string{"git", "fzf"}, t0)
	b := buildGen(t, stateDir, cfgDir, []string{"git"}, t0.Add(time.Hour))
	c := buildGen(t, stateDir, cfgDir, []string{"git", "jq"}, t0.Add(2*time.Hour))

	if _, err := ResolveRollbackTarget(stateDir, ""); err == nil {
		t.Fatal("no current generation: want error")
	}
	if err := generation.SetCurrent(stateDir, c); err != nil {
		t.Fatal(err)
	}
	// Only a and c were applied successfully; b's apply failed.
	recordActivation(t, stateDir, a, t0.Add(10*time.Minute), true)
	recordActivation(t, stateDir, b, t0.Add(70*time.Minute), false)
	recordActivation(t, stateDir, c, t0.Add(130*time.Minute), true)
	got, err := ResolveRollbackTarget(stateDir, "")
	if err != nil || got.ID != a {
		t.Fatalf("previous activated before %s = %s (%v), want %s (not failed %s)", c, got.ID, err, a, b)
	}
	info, err := ResolveRollbackTargetInfo(stateDir, b)
	if err != nil || info.Manifest.ID != b || !info.NeverActivated {
		t.Fatalf("explicit failed gen = %s never=%v (%v)", info.Manifest.ID, info.NeverActivated, err)
	}
	info, err = ResolveRollbackTargetInfo(stateDir, a)
	if err != nil || info.Manifest.ID != a || info.NeverActivated {
		t.Fatalf("explicit = %s never=%v (%v)", info.Manifest.ID, info.NeverActivated, err)
	}
	got, err = ResolveRollbackTarget(stateDir, a)
	if err != nil || got.ID != a {
		t.Fatalf("explicit = %s (%v)", got.ID, err)
	}
	if _, err := ResolveRollbackTarget(stateDir, "nope"); err == nil {
		t.Fatal("unknown id: want error")
	}
	if _, err := ResolveRollbackTarget(stateDir, "../state"); err == nil {
		t.Fatal("path id: want error")
	}
	// After rolling back to a, the default target is c (undo the rollback).
	if err := generation.SetCurrent(stateDir, a); err != nil {
		t.Fatal(err)
	}
	recordActivation(t, stateDir, a, t0.Add(200*time.Minute), true)
	got, err = ResolveRollbackTarget(stateDir, "")
	if err != nil || got.ID != c {
		t.Fatalf("after rollback to a: default = %s (%v), want %s", got.ID, err, c)
	}

	list, err := ListGenerations(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0].ID != c || list[2].ID != a || !list[2].Current || list[0].Current {
		t.Fatalf("list = %+v", list)
	}
	if !list[0].Activated || list[1].Activated || !list[2].Activated {
		t.Fatalf("activated flags = %v %v %v, want true false true", list[0].Activated, list[1].Activated, list[2].Activated)
	}

	// Only build-only generations besides the current: no default target.
	only := filepath.Join(root, "state2")
	x := buildGen(t, only, cfgDir, []string{"git"}, t0)
	y := buildGen(t, only, cfgDir, []string{"git", "jq"}, t0.Add(time.Hour))
	if err := generation.SetCurrent(only, y); err != nil {
		t.Fatal(err)
	}
	recordActivation(t, only, y, t0.Add(2*time.Hour), true)
	if _, err := ResolveRollbackTarget(only, ""); err == nil {
		t.Fatalf("build-only %s: want error", x)
	}
	if list[0].Formulae != 2 {
		t.Fatalf("formulae count = %d", list[0].Formulae)
	}
}

func TestBuildRollbackPlan_ReconcilesToGenerationPackages(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	stateDir := filepath.Join(root, "state")
	cfgDir := filepath.Join(root, "cfg")
	configPath := writeConfig(t, cfgDir, `return { packages = { formulae = { "git" } } }`)
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	prev := buildGen(t, stateDir, cfgDir, []string{"git", "fzf"}, t0)
	cur := buildGen(t, stateDir, cfgDir, []string{"git"}, t0.Add(time.Hour))
	if err := generation.SetCurrent(stateDir, cur); err != nil {
		t.Fatal(err)
	}
	recordActivation(t, stateDir, prev, t0.Add(time.Minute), true)
	recordActivation(t, stateDir, cur, t0.Add(61*time.Minute), true)

	res, err := BuildRollbackPlan(context.Background(), RollbackOptions{
		ConfigPath: configPath,
		StateDir:   stateDir,
		Runner:     &stubBrewRunner{formulae: "git\n"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.GenerationID != prev {
		t.Fatalf("GenerationID = %s, want %s", res.GenerationID, prev)
	}
	if names := plan.ActionNames(res.Plan, plan.ActionFormulaInstall); len(names) != 1 || names[0] != "fzf" {
		t.Fatalf("installs = %v, want [fzf]", names)
	}
	if len(res.Manifest.Packages.Formulae) != 2 {
		t.Fatalf("manifest packages = %+v", res.Manifest.Packages)
	}
	if dirs := generationDirs(t, stateDir); len(dirs) != 2 {
		t.Fatalf("rollback plan built a generation: %v", dirs)
	}
}

func TestListHistory_NewestFirst(t *testing.T) {
	dir := t.TempDir()
	for i, at := range []time.Time{
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
	} {
		entry := state.NewHistoryEntry(plan.Plan{Actions: make([]plan.Action, i)}, "", at, nil)
		if _, err := state.AppendHistory(dir, entry, at); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ListHistory(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Entry.ActionCount != 1 || got[2].Entry.ActionCount != 0 {
		t.Fatalf("history = %+v", got)
	}
	empty, err := ListHistory(filepath.Join(dir, "missing"))
	if err != nil || len(empty) != 0 {
		t.Fatalf("missing dir = %v, %v", empty, err)
	}
}

func TestSummarizePlan(t *testing.T) {
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionFormulaInstall},
		{Type: plan.ActionLinkCreate},
		{Type: plan.ActionDefaultsWrite},
		{Type: plan.ActionFormulaUpgrade},
		{Type: plan.ActionCaskRemove},
		{Type: plan.ActionFilePrune},
	}}
	got := SummarizePlan(p)
	if got != (PlanSummary{Add: 2, Change: 2, Remove: 2, Total: 6}) {
		t.Fatalf("summary = %+v", got)
	}
}

func TestRestore_PartialSnapshotWarns(t *testing.T) {
	root := t.TempDir()
	snap := filepath.Join(root, "snap")
	if err := os.MkdirAll(snap, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(snap, "lock.json"), []byte(`{"manifest_hash":"x","applied_at":"now"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Restore(context.Background(), RestoreOptions{StateDir: filepath.Join(root, "state"), Snapshot: snap})
	if err != nil {
		t.Fatal(err)
	}
	if res.Warning == "" || len(res.Missing) != 1 || res.Missing[0] != "last-plan.json" {
		t.Fatalf("restore = %+v", res)
	}
}
