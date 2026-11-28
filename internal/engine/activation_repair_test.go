package engine

import (
	"context"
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

// A, B, 51 no-op applies of B (history forgets A), 3 builds, a corrupt
// activations.json, then an apply: the rebuilt log does not know A, so the
// run must not prune; A survives and rollback still works.
func TestFinalizeApply_RebuiltActivationsSkipsPrune(t *testing.T) {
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
	for _, r := range mustHistory(t, stateDir) {
		if r.Entry.GenerationID == a {
			t.Fatalf("history still records %s; the scenario needs it forgotten", a)
		}
	}
	for i := 0; i < 3; i++ {
		buildGen(t, stateDir, cfg, []string{"git", string(rune('a' + i))}, t0.Add(3*time.Hour+time.Duration(i)*time.Minute))
	}
	if err := os.WriteFile(state.ActivationsFile(stateDir), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := buildGen(t, stateDir, cfg, []string{"git", "jq", "fd"}, t0.Add(4*time.Hour))
	var warns []string
	at := t0.Add(4*time.Hour + time.Minute)
	err := FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: c, Now: func() time.Time { return at }, Warn: func(m string) { warns = append(warns, m) }}, plan.Plan{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !containsLine(warns, "warning: skipped generation prune: activation log was rebuilt this run") {
		t.Fatalf("warnings = %q, want the skipped-prune warning", warns)
	}
	if _, err := os.Stat(generation.Dir(stateDir, a)); err != nil {
		t.Fatalf("generation %s pruned after the activation log was rebuilt: %v", a, err)
	}
	target, err := ResolveRollbackTarget(stateDir, "")
	if err != nil || target.ID != b {
		t.Fatalf("default rollback target = %q (%v), want %s", target.ID, err, b)
	}
	if target, err := ResolveRollbackTarget(stateDir, a); err != nil || target.ID != a {
		t.Fatalf("rollback to %s = %q (%v)", a, target.ID, err)
	}

	// Later runs prune again: the rebuild recorded A (and the build-only
	// generations) as recovered, so neither the next activation (here a
	// rollback to B) nor a build's prune deletes A, and recovered records
	// are never rollback targets.
	finalizeWithRetention(t, stateDir, b, t0.Add(5*time.Hour))
	if err := PruneGenerations(stateDir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(generation.Dir(stateDir, a)); err != nil {
		t.Fatalf("generation %s pruned on a run after the rebuild: %v", a, err)
	}
	if target, err := ResolveRollbackTarget(stateDir, ""); err != nil || target.ID != c {
		t.Fatalf("default rollback target after rollback to B = %q (%v), want %s", target.ID, err, c)
	}
	if target, err := ResolveRollbackTargetInfo(stateDir, a); err != nil || !target.NeverActivated {
		t.Fatalf("recovered %s: NeverActivated = %v (%v), want true", a, target.NeverActivated, err)
	}
}

func containsLine(lines []string, want string) bool {
	for _, l := range lines {
		if l == want {
			return true
		}
	}
	return false
}

// Only the newest 3 activations.json.corrupt-* copies are kept.
func TestFinalizeApply_KeepsNewestCorruptActivationCopies(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a := buildGen(t, stateDir, filepath.Join(root, "cfg"), []string{"git"}, t0)
	finalizeOK(t, stateDir, a, t0.Add(time.Second))
	src := state.ActivationsFile(stateDir)
	var old []string
	for i := 0; i < 4; i++ {
		p := src + ".corrupt-" + t0.Add(time.Duration(i)*time.Minute).Format("20060102T150405.000000000Z")
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		old = append(old, p)
	}
	if err := os.WriteFile(src, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	finalizeOK(t, stateDir, a, t0.Add(time.Hour))
	matches, _ := filepath.Glob(src + ".corrupt-*")
	if len(matches) != 3 {
		t.Fatalf("corrupt copies = %v, want 3", matches)
	}
	newest := src + ".corrupt-" + t0.Add(time.Hour).UTC().Format("20060102T150405.000000000Z")
	want := map[string]bool{old[2]: true, old[3]: true, newest: true}
	for _, m := range matches {
		if !want[m] {
			t.Fatalf("corrupt copies = %v, want %v", matches, want)
		}
	}
}

// When the run cannot commit, the corrupt-activations warning is still
// shown and does not claim a rebuild.
func TestFinalizeApply_CorruptActivationsWarningOnFailedCommit(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	cfg := filepath.Join(root, "cfg")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a := buildGen(t, stateDir, cfg, []string{"git"}, t0)
	finalizeOK(t, stateDir, a, t0.Add(time.Second))
	if err := os.WriteFile(state.ActivationsFile(stateDir), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(paths.LastPlanFile(stateDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(paths.LastPlanFile(stateDir), "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	b := buildGen(t, stateDir, cfg, []string{"jq"}, t0.Add(time.Hour))
	at := t0.Add(time.Hour + time.Second)
	var warns []string
	err := FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: b, SkipRetention: true, Now: func() time.Time { return at }, Warn: func(m string) { warns = append(warns, m) }}, plan.Plan{}, nil)
	if err == nil || IsWarning(err) {
		t.Fatalf("err = %v, want a real error", err)
	}
	dst := state.ActivationsFile(stateDir) + ".corrupt-" + at.UTC().Format("20060102T150405.000000000Z")
	if len(warns) != 1 || !strings.HasSuffix(warns[0], "; moved aside to "+paths.DisplayHome(dst)+"; it will be rebuilt on the next successful apply") || strings.Contains(warns[0], "rebuilt it from history") {
		t.Fatalf("warnings = %q, want a moved-aside warning without a rebuild claim", warns)
	}
	if _, exists, _ := state.LoadActivations(stateDir); exists {
		t.Fatal("activations.json written for a failed run")
	}
}

// A history write failure after the commit still shows the warnings
// collected so far.
func TestFinalizeApply_HistoryFailureEmitsWarnings(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a := buildGen(t, stateDir, filepath.Join(root, "cfg"), []string{"git"}, t0)
	finalizeOK(t, stateDir, a, t0.Add(time.Second))
	if err := os.WriteFile(state.ActivationsFile(stateDir), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(paths.HistoryDir(stateDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.HistoryDir(stateDir), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var warns []string
	err := FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: a, SkipRetention: true, Now: func() time.Time { return t0.Add(time.Hour) }, Warn: func(m string) { warns = append(warns, m) }}, plan.Plan{}, nil)
	if err == nil || !strings.Contains(err.Error(), "persist history") {
		t.Fatalf("err = %v, want a history error", err)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "activations.json") {
		t.Fatalf("warnings = %q, want the corrupt-activations warning", warns)
	}
}

// managedFixture writes a config with one managed file whose content is body.
func managedFixture(t *testing.T, root, body string) (configPath, target string) {
	t.Helper()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(filepath.Join(cfgDir, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config", "foo.conf"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	configPath = writeConfig(t, cfgDir, `return {
  packages = { formulae = {} },
  files = { managed = { { source = "config/foo.conf", target = "~/.config/foo.conf" } } },
}
`)
	return configPath, filepath.Join(home, ".config", "foo.conf")
}

// A current generation that lost a blob is not reused: build stores a fresh
// generation and apply of it succeeds.
func TestBuildGeneration_DoesNotReuseCurrentWithMissingBlob(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	configPath, target := managedFixture(t, root, "body\n")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	first, _, err := BuildGeneration(configPath, stateDir, t0)
	if err != nil {
		t.Fatal(err)
	}
	cur := first.Manifest
	if err := generation.SetCurrent(stateDir, cur.ID); err != nil {
		t.Fatal(err)
	}
	// Intact: an identical build reuses current.
	again, _, err := BuildGeneration(configPath, stateDir, t0.Add(time.Minute))
	if err != nil || again.Manifest.ID != cur.ID {
		t.Fatalf("rebuild = %q (%v), want reuse of %s", again.Manifest.ID, err, cur.ID)
	}
	if err := os.Remove(generation.BlobPath(stateDir, cur.ID, cur.Files[0].Hash)); err != nil {
		t.Fatal(err)
	}

	res, err := BuildPlanResult(context.Background(), configPath, &stubBrewRunner{}, discovery.NewExecDefaultsRunner(), nil, stateDir, t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if res.GenerationID == cur.ID {
		t.Fatalf("plan reused incomplete current generation %s", cur.ID)
	}
	if _, err := os.Stat(generation.BlobPath(stateDir, res.GenerationID, cur.Files[0].Hash)); err != nil {
		t.Fatalf("fresh generation lacks the blob: %v", err)
	}
	if _, err := Apply(context.Background(), &stubBrewRunner{}, res.Plan, ApplyOptions{
		ConfigPath:   configPath,
		StateDir:     stateDir,
		GenerationID: res.GenerationID,
		Mode:         config.UninstallModeSafe,
		AutoYes:      true,
		Quiet:        true,
	}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "body\n" {
		t.Fatalf("target = %q (%v)", got, err)
	}
}

// A same-size blob with the wrong content is not reused either.
func TestBuildGeneration_DoesNotReuseCurrentWithCorruptBlob(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	configPath, _ := managedFixture(t, root, "body\n")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	first, _, err := BuildGeneration(configPath, stateDir, t0)
	if err != nil {
		t.Fatal(err)
	}
	cur := first.Manifest
	if err := generation.SetCurrent(stateDir, cur.ID); err != nil {
		t.Fatal(err)
	}
	blob := generation.BlobPath(stateDir, cur.ID, cur.Files[0].Hash)
	if err := os.Chmod(blob, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blob, []byte("BODY\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	next, _, err := BuildGeneration(configPath, stateDir, t0.Add(time.Minute))
	if err != nil || next.Manifest.ID == cur.ID {
		t.Fatalf("rebuild = %q (%v), want a fresh generation", next.Manifest.ID, err)
	}
}

// Rollback to a generation missing a blob its plan needs fails at plan
// time with a short message, and doctor warns about it.
func TestBuildRollbackPlan_IncompleteGeneration(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	configPath, _ := managedFixture(t, root, "old\n")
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
	doctorRollback := func() *DoctorCheck {
		t.Helper()
		report, err := Doctor(DoctorInputs{ConfigPath: configPath, StateDir: stateDir, BrewOK: true, PouroverOK: true})
		if err != nil {
			t.Fatal(err)
		}
		for i := range report.Checks {
			if report.Checks[i].Name == "rollback" {
				return &report.Checks[i]
			}
		}
		return nil
	}
	if c := doctorRollback(); c != nil {
		t.Fatalf("rollback check for a complete target: %+v", c)
	}
	if err := os.Remove(generation.BlobPath(stateDir, a.Manifest.ID, a.Manifest.Files[0].Hash)); err != nil {
		t.Fatal(err)
	}

	_, err = BuildRollbackPlan(context.Background(), RollbackOptions{ConfigPath: configPath, StateDir: stateDir, Runner: &stubBrewRunner{}})
	want := "generation " + a.Manifest.ID + " is incomplete: missing frozen content for ~/.config/foo.conf (pick another generation: pourover generations list)"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	c := doctorRollback()
	if c == nil || !c.OK || !c.Warn || !strings.Contains(c.Detail, want) {
		t.Fatalf("rollback check = %+v, want a warning containing %q", c, want)
	}
}

// Files already in place need no blob: a rollback whose plan writes nothing
// is not blocked by a missing blob.
func TestBuildRollbackPlan_MissingBlobRefusedEvenWhenLiveMatches(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	configPath, target := managedFixture(t, root, "same\n")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a, _, err := BuildGeneration(configPath, stateDir, t0)
	if err != nil {
		t.Fatal(err)
	}
	finalizeOK(t, stateDir, a.Manifest.ID, t0.Add(time.Second))
	b := buildGen(t, stateDir, filepath.Join(root, "cfg"), []string{"git"}, t0.Add(time.Hour))
	finalizeOK(t, stateDir, b, t0.Add(time.Hour+time.Second))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("same\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(generation.BlobPath(stateDir, a.Manifest.ID, a.Manifest.Files[0].Hash)); err != nil {
		t.Fatal(err)
	}
	// A rollback re-activates the whole generation: a missing blob refuses
	// it before brew runs, even though the live file already matches.
	runner := &stubBrewRunner{formulae: "git\n"}
	_, err = BuildRollbackPlan(context.Background(), RollbackOptions{ConfigPath: configPath, StateDir: stateDir, Runner: runner})
	if err == nil || !strings.Contains(err.Error(), "is incomplete") {
		t.Fatalf("rollback plan err = %v, want incomplete-generation refusal", err)
	}
}
