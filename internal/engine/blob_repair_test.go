package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/state"
)

// countingRunner is a brew runner that records every call.
type countingRunner struct {
	stubBrewRunner
	calls [][]string
}

func (r *countingRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	r.calls = append(r.calls, args)
	return r.stubBrewRunner.Run(ctx, args...)
}

// rollbackFixture activates a generation A with one managed file ("old"),
// then a generation B with new content; A is the default rollback target.
func rollbackFixture(t *testing.T) (root, stateDir, configPath string, a generation.BuildResult) {
	t.Helper()
	root = t.TempDir()
	stateDir = filepath.Join(root, "state")
	configPath, _ = managedFixture(t, root, "old\n")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a, _, err := BuildGeneration(configPath, stateDir, t0)
	if err != nil {
		t.Fatal(err)
	}
	finalizeOK(t, stateDir, a.Manifest.ID, t0.Add(time.Second))
	if err := os.WriteFile(filepath.Join(filepath.Dir(configPath), "config", "foo.conf"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b, _, err := BuildGeneration(configPath, stateDir, t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	finalizeOK(t, stateDir, b.Manifest.ID, t0.Add(time.Hour+time.Second))
	return root, stateDir, configPath, a
}

func doctorCheck(t *testing.T, configPath, stateDir, name string) *DoctorCheck {
	t.Helper()
	report, err := Doctor(DoctorInputs{ConfigPath: configPath, StateDir: stateDir, BrewOK: true, PouroverOK: true})
	if err != nil {
		t.Fatal(err)
	}
	for i := range report.Checks {
		if report.Checks[i].Name == name {
			return &report.Checks[i]
		}
	}
	return nil
}

// A default rollback target whose blob is truncated to 0 bytes (or altered
// at the same size) is damaged: doctor warns, and rollback fails at plan
// time before brew is ever invoked.
func TestBuildRollbackPlan_DamagedBlob(t *testing.T) {
	for _, body := range []string{"", "odd\n"} {
		_, stateDir, configPath, a := rollbackFixture(t)
		if c := doctorCheck(t, configPath, stateDir, "rollback"); c != nil {
			t.Fatalf("rollback check for an intact target: %+v", c)
		}
		blob := generation.BlobPath(stateDir, a.Manifest.ID, a.Manifest.Files[0].Hash)
		if err := os.WriteFile(blob, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		want := "generation " + a.Manifest.ID + " is damaged: frozen content for ~/.config/foo.conf does not match its hash (pick another generation: pourover generations list)"

		runner := &countingRunner{}
		_, err := BuildRollbackPlan(context.Background(), RollbackOptions{ConfigPath: configPath, StateDir: stateDir, Runner: runner})
		if err == nil || err.Error() != want {
			t.Fatalf("blob %q: err = %v, want %q", body, err, want)
		}
		if len(runner.calls) != 0 {
			t.Fatalf("blob %q: brew invoked before the blob check: %v", body, runner.calls)
		}
		c := doctorCheck(t, configPath, stateDir, "rollback")
		if c == nil || !c.OK || !c.Warn || c.Detail != "default rollback target: "+want {
			t.Fatalf("blob %q: rollback check = %+v, want a warning with %q", body, c, want)
		}
	}
}

// A missing blob also fails before brew runs, with the rollback hint.
func TestBuildRollbackPlan_MissingBlobBeforeBrew(t *testing.T) {
	_, stateDir, configPath, a := rollbackFixture(t)
	if err := os.Remove(generation.BlobPath(stateDir, a.Manifest.ID, a.Manifest.Files[0].Hash)); err != nil {
		t.Fatal(err)
	}
	runner := &countingRunner{}
	_, err := BuildRollbackPlan(context.Background(), RollbackOptions{ConfigPath: configPath, StateDir: stateDir, Runner: runner})
	if err == nil || !strings.HasSuffix(err.Error(), "(pick another generation: pourover generations list)") || len(runner.calls) != 0 {
		t.Fatalf("err = %v, brew calls = %v; want the incomplete error before brew", err, runner.calls)
	}
}

// The current config's stored generation gets the rebuild hint.
func TestPlanGeneration_CurrentGenerationDamagedHint(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	configPath, _ := managedFixture(t, root, "body\n")
	b, _, err := BuildGeneration(configPath, stateDir, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(generation.BlobPath(stateDir, b.Manifest.ID, b.Manifest.Files[0].Hash), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = planGeneration(context.Background(), generationPlanInput{
		gen: b.Manifest, stored: true, configDir: filepath.Dir(configPath), stateDir: stateDir, runner: &countingRunner{},
	})
	want := "generation " + b.Manifest.ID + " is damaged: frozen content for ~/.config/foo.conf does not match its hash (run pourover build)"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

// activate 6, build 3, corrupt activations.json, reapply the current
// generation (a repair run records the builds as recovered), then build:
// every confirmed rollback target within keep-5 by recency survives; the
// recovered build-only generations only fill free slots.
func TestPruneGenerations_ConfirmedBeforeRecovered(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	cfg := filepath.Join(root, "cfg")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	var acts []string
	for i := 0; i < 6; i++ {
		at := t0.Add(time.Duration(i) * time.Hour)
		id := buildGen(t, stateDir, cfg, []string{"git", string(rune('a' + i))}, at)
		finalizeWithRetention(t, stateDir, id, at.Add(time.Minute))
		acts = append(acts, id)
	}
	for i := 0; i < 3; i++ {
		buildGen(t, stateDir, cfg, []string{"jq", string(rune('a' + i))}, t0.Add(10*time.Hour+time.Duration(i)*time.Minute))
	}
	if err := os.WriteFile(state.ActivationsFile(stateDir), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	current := acts[5]
	finalizeWithRetention(t, stateDir, current, t0.Add(11*time.Hour))
	buildGen(t, stateDir, cfg, []string{"fd"}, t0.Add(12*time.Hour))
	if err := PruneGenerations(stateDir); err != nil {
		t.Fatal(err)
	}
	for _, id := range acts {
		if _, err := os.Stat(generation.Dir(stateDir, id)); err != nil {
			t.Fatalf("confirmed generation %s pruned: %v", id, err)
		}
	}
	if target, err := ResolveRollbackTarget(stateDir, ""); err != nil || target.ID != acts[4] {
		t.Fatalf("default rollback target = %q (%v), want %s", target.ID, err, acts[4])
	}
}

// A run moves a corrupt activations.json aside but cannot commit; the next
// successful run still finishes the repair: it records the generations only
// the lost file knew as recovered and skips the prune, so A survives.
func TestFinalizeApply_RepairAfterFailedRepairRun(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	cfg := filepath.Join(root, "cfg")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a := buildGen(t, stateDir, cfg, []string{"git"}, t0)
	finalizeWithRetention(t, stateDir, a, t0.Add(time.Minute))
	b := buildGen(t, stateDir, cfg, []string{"git", "jq"}, t0.Add(time.Hour))
	finalizeWithRetention(t, stateDir, b, t0.Add(time.Hour+time.Minute))
	for i := 0; i < RetainHistory+1; i++ {
		finalizeWithRetention(t, stateDir, b, t0.Add(2*time.Hour+time.Duration(i)*time.Second))
	}
	for i := 0; i < 3; i++ {
		buildGen(t, stateDir, cfg, []string{"git", string(rune('a' + i))}, t0.Add(3*time.Hour+time.Duration(i)*time.Minute))
	}
	if err := os.WriteFile(state.ActivationsFile(stateDir), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Run 1: moves activations.json aside, then cannot write last-plan.json.
	lastPlan := paths.LastPlanFile(stateDir)
	if err := os.Remove(lastPlan); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(lastPlan, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := buildGen(t, stateDir, cfg, []string{"git", "jq", "fd"}, t0.Add(4*time.Hour))
	err := FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: c, Now: func() time.Time { return t0.Add(4*time.Hour + time.Minute) }}, plan.Plan{}, nil)
	if err == nil || IsWarning(err) {
		t.Fatalf("run 1 err = %v, want a real error", err)
	}
	if _, exists, _ := state.LoadActivations(stateDir); exists {
		t.Fatal("run 1 wrote activations.json")
	}
	if !activationRepairPending(stateDir) {
		t.Fatal("repair not pending after a failed repair run")
	}
	// build's prune (and any other) must wait for the repair to finish.
	if err := PruneGenerations(stateDir); err == nil || !strings.Contains(err.Error(), "repair is pending") {
		t.Fatalf("PruneGenerations during pending repair = %v, want skipped", err)
	}
	if err := os.RemoveAll(lastPlan); err != nil {
		t.Fatal(err)
	}

	// Run 2 succeeds: it is a repair run.
	var warns []string
	at := t0.Add(5 * time.Hour)
	err = FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: c, Now: func() time.Time { return at }, Warn: func(m string) { warns = append(warns, m) }}, plan.Plan{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !containsLine(warns, "warning: skipped generation prune: activation log was rebuilt this run") {
		t.Fatalf("warnings = %q, want the skipped-prune warning", warns)
	}
	if _, err := os.Stat(generation.Dir(stateDir, a)); err != nil {
		t.Fatalf("generation %s pruned on the run after a failed repair: %v", a, err)
	}
	recs, _, err := state.LoadActivations(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	recovered := false
	for _, r := range recs {
		if r.GenerationID == a && r.Recovered {
			recovered = true
		}
	}
	if !recovered {
		t.Fatalf("activations.json = %+v, want %s recorded as recovered", recs, a)
	}
	if activationRepairPending(stateDir) {
		t.Fatal("repair still pending after the rebuilt log was committed")
	}

	// Run 3 is an ordinary run again (prunes; A survives as recovered).
	warns = nil
	err = FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: c, Now: func() time.Time { return at.Add(time.Hour) }, Warn: func(m string) { warns = append(warns, m) }}, plan.Plan{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if containsLine(warns, "warning: skipped generation prune: activation log was rebuilt this run") {
		t.Fatalf("run 3 warnings = %q, want an ordinary run", warns)
	}
	if _, err := os.Stat(generation.Dir(stateDir, a)); err != nil {
		t.Fatalf("generation %s pruned on run 3: %v", a, err)
	}
}

// A .corrupt-* copy newer than the last confirmed activation in an existing
// activations.json means a repair is pending; one from the same run that
// rebuilt the log does not.
func TestActivationRepairPending_NewerCorruptCopy(t *testing.T) {
	stateDir := t.TempDir()
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	src := state.ActivationsFile(stateDir)
	if activationRepairPending(stateDir) {
		t.Fatal("pending with no corrupt copy")
	}
	if err := os.WriteFile(src+".corrupt-"+t0.Format(corruptActivationsStamp), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !activationRepairPending(stateDir) {
		t.Fatal("not pending with a corrupt copy and no activations.json")
	}
	if err := state.AppendActivations(stateDir, state.ActivationRecord{GenerationID: "g", At: state.ActivationStamp(t0), Kind: state.HistoryKindApply}); err != nil {
		t.Fatal(err)
	}
	if activationRepairPending(stateDir) {
		t.Fatal("pending although the log was rebuilt by the run that moved it aside")
	}
	if err := os.WriteFile(src+".corrupt-"+t0.Add(time.Minute).Format(corruptActivationsStamp), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !activationRepairPending(stateDir) {
		t.Fatal("not pending with a corrupt copy newer than the last activation")
	}
}

// The moved-aside warning shows the path under $HOME as ~/...
func TestFinalizeApply_CorruptActivationsWarningDisplayHome(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	stateDir := filepath.Join(root, "state")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a := buildGen(t, stateDir, filepath.Join(root, "cfg"), []string{"git"}, t0)
	finalizeOK(t, stateDir, a, t0.Add(time.Second))
	if err := os.WriteFile(state.ActivationsFile(stateDir), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	at := t0.Add(time.Hour)
	var warns []string
	err := FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: a, SkipRetention: true, Now: func() time.Time { return at }, Warn: func(m string) { warns = append(warns, m) }}, plan.Plan{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "moved it to ~/state/activations.json.corrupt-" + at.Format(corruptActivationsStamp) + " and rebuilt it from history"
	if len(warns) == 0 || !strings.HasSuffix(warns[0], want) {
		t.Fatalf("warnings = %q, want one ending %q", warns, want)
	}
}
