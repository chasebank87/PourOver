package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/state"
)

func finalizeOK(t *testing.T, stateDir, id string, at time.Time) {
	t.Helper()
	err := FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: id, SkipRetention: true, Now: func() time.Time { return at }}, plan.Plan{}, nil)
	if err != nil && !IsWarning(err) {
		t.Fatal(err)
	}
}

func TestFinalizeApply_LastPlanFailureIsNotActivation(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	id := buildGen(t, stateDir, filepath.Join(root, "cfg"), []string{"git"}, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	// A directory where last-plan.json goes makes its write fail.
	if err := os.MkdirAll(filepath.Join(paths.LastPlanFile(stateDir), "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: id, SkipRetention: true}, plan.Plan{}, nil)
	if err == nil || IsWarning(err) {
		t.Fatalf("err = %v, want a real error", err)
	}
	recs, _ := ListHistory(stateDir)
	if len(recs) != 1 || recs[0].Entry.Success || recs[0].Entry.Error == "" {
		t.Fatalf("history = %+v, want one failed record", recs)
	}
	if acts, _ := ListActivations(stateDir); len(acts) != 0 {
		t.Fatalf("activations = %+v, want none", acts)
	}
	if cur, _ := generation.Current(stateDir); cur != "" {
		t.Fatalf("current = %q, want unset", cur)
	}
	if lock, _ := state.LoadLock(stateDir); lock.AppliedAt != "" || lock.GenerationID != "" {
		t.Fatalf("lock = %+v, want no applied_at/generation_id", lock)
	}
	if _, exists, _ := state.LoadActivations(stateDir); exists {
		t.Fatal("activations.json written for a failed run")
	}
}

func TestFinalizeApply_ActivationsOutliveHistoryRetention(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	cfg := filepath.Join(root, "cfg")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a := buildGen(t, stateDir, cfg, []string{"git"}, t0)
	finalizeOK(t, stateDir, a, t0.Add(time.Minute))
	b := buildGen(t, stateDir, cfg, []string{"git", "jq"}, t0.Add(time.Hour))
	finalizeOK(t, stateDir, b, t0.Add(time.Hour+time.Minute))
	// Many later failed runs push the activations out of history.
	for i := 0; i < RetainHistory+5; i++ {
		at := t0.Add(2*time.Hour + time.Duration(i)*time.Second)
		if err := FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: b, Now: func() time.Time { return at }}, plan.Plan{}, errors.New("brew failed")); err == nil {
			t.Fatal("want error")
		}
	}
	if _, err := pruneHistory(stateDir, RetainHistory); err != nil {
		t.Fatal(err)
	}
	for _, r := range mustHistory(t, stateDir) {
		if r.Entry.Success {
			t.Fatalf("successful record %s survived retention", r.File)
		}
	}
	target, err := ResolveRollbackTarget(stateDir, "")
	if err != nil || target.ID != a {
		t.Fatalf("rollback target = %q (%v), want %s", target.ID, err, a)
	}
}

func mustHistory(t *testing.T, stateDir string) []HistoryRecord {
	t.Helper()
	recs, err := ListHistory(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// apply, 6x build, apply: generation prune keeps the first activated
// generation, so the default rollback still finds it.
func TestFinalizeApply_PruneKeepsActivatedGenerations(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	cfg := filepath.Join(root, "cfg")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	first := buildGen(t, stateDir, cfg, []string{"git"}, t0)
	finalizeOK(t, stateDir, first, t0.Add(time.Second))
	var builds []string
	for i := 0; i < 6; i++ {
		builds = append(builds, buildGen(t, stateDir, cfg, []string{"git", string(rune('a' + i))}, t0.Add(time.Duration(i+1)*time.Minute)))
	}
	second := buildGen(t, stateDir, cfg, []string{"git", "jq"}, t0.Add(time.Hour))
	finalizeOK(t, stateDir, second, t0.Add(time.Hour+time.Second))

	ids, err := generation.ListIDs(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	want := append([]string{first}, builds[3:]...)
	want = append(want, second)
	if len(ids) != len(want) {
		t.Fatalf("generations = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("generations = %v, want %v", ids, want)
		}
	}
	target, err := ResolveRollbackTarget(stateDir, "")
	if err != nil || target.ID != first {
		t.Fatalf("rollback target = %q (%v), want %s", target.ID, err, first)
	}
}

func TestPrune_NeverDeletesCurrentOrNewestActivated(t *testing.T) {
	stateDir := t.TempDir()
	cfg := t.TempDir()
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	var acts []string
	activated := map[string]struct{}{}
	for i := 0; i < 7; i++ {
		id := buildGen(t, stateDir, cfg, []string{string(rune('a' + i))}, t0.Add(time.Duration(i)*time.Minute))
		acts = append(acts, id)
		activated[id] = struct{}{}
	}
	// The current generation is the oldest one (a rollback to it).
	if err := generation.SetCurrent(stateDir, acts[0]); err != nil {
		t.Fatal(err)
	}
	if err := generation.Prune(stateDir, generation.PruneOptions{Activated: activated}); err != nil {
		t.Fatal(err)
	}
	ids, _ := generation.ListIDs(stateDir)
	got := map[string]bool{}
	for _, id := range ids {
		got[id] = true
	}
	if !got[acts[0]] || got[acts[1]] || len(ids) != 1+generation.DefaultKeep {
		t.Fatalf("after prune = %v", ids)
	}
	for _, id := range acts[2:] {
		if !got[id] {
			t.Fatalf("newest activated %s deleted: %v", id, ids)
		}
	}
}

// Upgraded state: history records without generation ids and a lock.json
// naming the current generation still yield activations.
func TestListActivations_LegacyHistory(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	cfg := filepath.Join(root, "cfg")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	legacy := func(at time.Time, success bool, hash string) {
		t.Helper()
		var applyErr error
		if !success {
			applyErr = errors.New("brew failed")
		}
		if _, err := state.AppendHistory(stateDir, state.NewHistoryEntry(plan.Plan{}, hash, at, applyErr), at); err != nil {
			t.Fatal(err)
		}
	}
	a := buildGen(t, stateDir, cfg, []string{"git"}, t0)
	legacy(t0.Add(time.Second), true, "ha")
	built := buildGen(t, stateDir, cfg, []string{"git", "x"}, t0.Add(time.Minute)) // build only
	failed := buildGen(t, stateDir, cfg, []string{"git", "y"}, t0.Add(2*time.Minute))
	legacy(t0.Add(2*time.Minute+time.Second), false, "hf")
	b := buildGen(t, stateDir, cfg, []string{"git", "jq"}, t0.Add(time.Hour))
	legacy(t0.Add(time.Hour+time.Second), true, "hb")
	if err := generation.SetCurrent(stateDir, b); err != nil {
		t.Fatal(err)
	}
	if err := state.WriteJSONAtomic(paths.LockFile(stateDir), state.Lock{ManifestHash: "hb", GenerationID: b, AppliedAt: t0.Add(time.Hour + time.Second).Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}

	acts, err := ListActivations(stateDir)
	if err != nil || len(acts) != 2 || acts[0].GenerationID != b || acts[1].GenerationID != a {
		t.Fatalf("activations = %+v (%v), want %s then %s", acts, err, b, a)
	}
	target, err := ResolveRollbackTarget(stateDir, "")
	if err != nil || target.ID != a {
		t.Fatalf("rollback target = %q (%v), want %s", target.ID, err, a)
	}
	infos, err := ListGenerations(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range infos {
		wantAct := g.ID == a || g.ID == b
		if g.Activated != wantAct {
			t.Fatalf("%s activated = %v, want %v (built %s, failed %s)", g.ID, g.Activated, wantAct, built, failed)
		}
	}

	// The first activations.json write keeps the legacy activations.
	c := buildGen(t, stateDir, cfg, []string{"git", "fd"}, t0.Add(2*time.Hour))
	finalizeOK(t, stateDir, c, t0.Add(2*time.Hour+time.Second))
	stored, _, err := state.LoadActivations(stateDir)
	if err != nil || len(stored) != 3 || stored[0].GenerationID != a || stored[1].GenerationID != b || stored[2].GenerationID != c {
		t.Fatalf("activations.json = %+v (%v)", stored, err)
	}
	acts, _ = ListActivations(stateDir)
	if len(acts) != 3 {
		t.Fatalf("activations after seeding = %+v, want 3 (no duplicates)", acts)
	}
}

func TestFinalizeApply_RecordsPayloadHashNotLiveEdit(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	cfgDir := filepath.Join(root, "cfg")
	target := filepath.Join(root, "home", ".zshrc")
	other := filepath.Join(root, "home", ".vimrc")
	for path, body := range map[string]string{
		filepath.Join(cfgDir, "zshrc"): "new\n",
		filepath.Join(cfgDir, "vimrc"): "vim\n",
		other:                          "vim\n", // in sync at plan time
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := config.Manifest{Files: config.Files{Managed: []config.ManagedFile{{Source: "zshrc", Target: target}, {Source: "vimrc", Target: other}}}}
	res, err := generation.Build(stateDir, cfgDir, m, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	payload := generation.HashBytes([]byte("new\n"))
	p := plan.Plan{Actions: []plan.Action{{Type: plan.ActionManagedCopy, Name: target, Value: payload}}}
	// Apply wrote "new\n"; the user then edited both files before finalize.
	if err := os.WriteFile(target, []byte("edited at the prompt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("vim edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = FinalizeApply(FinalizeOptions{
		StateDir:             stateDir,
		Manifest:             m,
		GenerationID:         res.Manifest.ID,
		SucceededFileTargets: []string{target},
		SkipRetention:        true,
	}, p, nil)
	if err != nil && !IsWarning(err) {
		t.Fatal(err)
	}
	lock, err := state.LoadLock(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if lock.AppliedHashes[target] != payload {
		t.Fatalf("applied hash = %q, want payload %q", lock.AppliedHashes[target], payload)
	}
	if h, ok := lock.AppliedHashes[other]; ok {
		t.Fatalf("changed-since-plan file recorded: %s", h)
	}
}

func TestDeferredRemoves_DeclineSavedPerSet(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	configPath := writeConfig(t, filepath.Join(root, "cfg"), `return { packages = { formulae = { "git" } }, policy = { uninstall_mode = "strict" } }`)
	stateDir := filepath.Join(root, "state")
	ctx := context.Background()
	if err := state.PersistApplyState(stateDir, config.Manifest{}, plan.Plan{}, time.Now(), nil, ""); err != nil {
		t.Fatal(err)
	}
	planWith := func(formulae string) PlanResult {
		t.Helper()
		res, err := PlanFor(ctx, PlanOptions{ConfigPath: configPath, Runner: &stubBrewRunner{formulae: formulae}, StateDir: stateDir})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := planWith("git\nwget\n")
	if !CanOptInDeferredRemoves(res) {
		t.Fatal("want the question before any answer")
	}
	if err := DeclineDeferredRemoves(stateDir, res); err != nil {
		t.Fatal(err)
	}
	if res = planWith("git\nwget\n"); !res.RemovalsDeclined || CanOptInDeferredRemoves(res) || len(res.DeferredRemoves) != 1 {
		t.Fatalf("same set after no: declined=%v deferred=%v", res.RemovalsDeclined, res.DeferredRemoves)
	}
	// A successful apply keeps the saved answer.
	if err := FinalizeApply(FinalizeOptions{StateDir: stateDir, SkipRetention: true}, plan.Plan{}, nil); err != nil && !IsWarning(err) {
		t.Fatal(err)
	}
	if res = planWith("wget\ngit\n"); CanOptInDeferredRemoves(res) {
		t.Fatal("same set (other order) asked again")
	}
	if res = planWith("git\nwget\ncurl\n"); res.RemovalsDeclined || !CanOptInDeferredRemoves(res) {
		t.Fatal("changed set: want the question again")
	}

	// Opt-in for a reviewed plan (TUI): recorded now, removes included.
	in, err := OptInDeferredRemoves(stateDir, res)
	if err != nil {
		t.Fatal(err)
	}
	if names := plan.ActionNames(in.Plan, plan.ActionFormulaRemove); len(names) != 2 || len(in.DeferredRemoves) != 0 {
		t.Fatalf("opt-in plan removes %v deferred %v", names, in.DeferredRemoves)
	}
	lock, err := state.LoadLock(stateDir)
	if err != nil || !lock.RemovalsConfirmed || lock.RemovalsDeclinedSet != "" {
		t.Fatalf("lock = %+v (%v), want confirmed and no declined set", lock, err)
	}
	if res = planWith("git\nwget\n"); len(res.DeferredRemoves) != 0 {
		t.Fatalf("after opt-in: deferred %v", res.DeferredRemoves)
	}
}

func TestFinalizeApply_PruneOptInClearsDecline(t *testing.T) {
	stateDir := t.TempDir()
	if err := state.WriteJSONAtomic(paths.LockFile(stateDir), state.Lock{RemovalsDeclinedSet: "abc"}); err != nil {
		t.Fatal(err)
	}
	if err := FinalizeApply(FinalizeOptions{StateDir: stateDir, RemovalsConfirmed: true}, plan.Plan{}, errors.New("brew failed")); err == nil {
		t.Fatal("want error")
	}
	lock, err := state.LoadLock(stateDir)
	if err != nil || !lock.RemovalsConfirmed || lock.RemovalsDeclinedSet != "" {
		t.Fatalf("lock = %+v (%v)", lock, err)
	}
}
