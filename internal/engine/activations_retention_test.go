package engine

import (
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

// finalizeWithRetention is finalizeOK with the automatic cleanup on, as a
// real apply runs it.
func finalizeWithRetention(t *testing.T, stateDir, id string, at time.Time) {
	t.Helper()
	err := FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: id, Now: func() time.Time { return at }}, plan.Plan{}, nil)
	if err != nil && !IsWarning(err) {
		t.Fatal(err)
	}
}

// Two generations, 100 no-op applies, 3 builds, 1 no-op apply: the earlier
// generation stays activated, stored and the default rollback target.
func TestFinalizeApply_NoOpAppliesKeepEarlierRollbackTarget(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	cfg := filepath.Join(root, "cfg")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a := buildGen(t, stateDir, cfg, []string{"git"}, t0)
	finalizeWithRetention(t, stateDir, a, t0.Add(time.Minute))
	b := buildGen(t, stateDir, cfg, []string{"git", "jq"}, t0.Add(time.Hour))
	finalizeWithRetention(t, stateDir, b, t0.Add(time.Hour+time.Minute))
	for i := 0; i < 100; i++ {
		finalizeWithRetention(t, stateDir, b, t0.Add(2*time.Hour+time.Duration(i)*time.Second))
	}
	for i := 0; i < 3; i++ {
		buildGen(t, stateDir, cfg, []string{"git", string(rune('a' + i))}, t0.Add(3*time.Hour+time.Duration(i)*time.Minute))
	}
	finalizeWithRetention(t, stateDir, b, t0.Add(4*time.Hour))

	recs, _, err := state.LoadActivations(stateDir)
	if err != nil || len(recs) != 2 || recs[0].GenerationID != a || recs[1].GenerationID != b {
		t.Fatalf("activations.json = %+v (%v), want one record each for %s and %s", recs, err, a, b)
	}
	if recs[1].At != state.ActivationStamp(t0.Add(4*time.Hour)) {
		t.Fatalf("latest activation at = %s, want the last no-op apply", recs[1].At)
	}
	if _, err := os.Stat(generation.Dir(stateDir, a)); err != nil {
		t.Fatalf("generation %s pruned: %v", a, err)
	}
	target, err := ResolveRollbackTarget(stateDir, "")
	if err != nil || target.ID != a {
		t.Fatalf("rollback target = %q (%v), want %s", target.ID, err, a)
	}
}

// Prune keeps the most recently activated generations, not the newest
// created: after a rollback to an old generation and a new apply, the old
// one is the default rollback target and must survive.
func TestPruneGenerations_KeepsByActivationRecency(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	cfg := filepath.Join(root, "cfg")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	old := buildGen(t, stateDir, cfg, []string{"old"}, t0)
	finalizeOK(t, stateDir, old, t0.Add(time.Second))
	for i := 0; i < RetainGenerations; i++ {
		at := t0.Add(time.Duration(i+1) * time.Hour)
		id := buildGen(t, stateDir, cfg, []string{"git", string(rune('a' + i))}, at)
		finalizeOK(t, stateDir, id, at.Add(time.Second))
	}
	// Roll back to the oldest generation, then apply a new one.
	finalizeOK(t, stateDir, old, t0.Add(20*time.Hour))
	at := t0.Add(21 * time.Hour)
	latest := buildGen(t, stateDir, cfg, []string{"latest"}, at)
	finalizeOK(t, stateDir, latest, at.Add(time.Second))

	if _, err := os.Stat(generation.Dir(stateDir, old)); err != nil {
		t.Fatalf("most recently activated generation %s pruned: %v", old, err)
	}
	target, err := ResolveRollbackTarget(stateDir, "")
	if err != nil || target.ID != old {
		t.Fatalf("rollback target = %q (%v), want %s", target.ID, err, old)
	}
	ids, _ := generation.ListIDs(stateDir)
	if len(ids) != RetainGenerations+1 {
		t.Fatalf("generations = %v, want current + %d activated", ids, RetainGenerations)
	}
}

// When the activated set cannot be read, generation prune deletes nothing.
func TestPruneGenerations_SkipsWhenActivationsUnknown(t *testing.T) {
	for _, tc := range []struct {
		name    string
		corrupt func(t *testing.T, stateDir string)
	}{
		{"history unreadable", func(t *testing.T, stateDir string) {
			if err := os.RemoveAll(paths.HistoryDir(stateDir)); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(paths.HistoryDir(stateDir), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"activations.json corrupt", func(t *testing.T, stateDir string) {
			if err := os.WriteFile(state.ActivationsFile(stateDir), []byte("{not json"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			stateDir := filepath.Join(root, "state")
			cfg := filepath.Join(root, "cfg")
			t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
			a := buildGen(t, stateDir, cfg, []string{"git"}, t0)
			finalizeOK(t, stateDir, a, t0.Add(time.Second))
			for i := 0; i < RetainUnactivatedGenerations+3; i++ {
				buildGen(t, stateDir, cfg, []string{"git", string(rune('a' + i))}, t0.Add(time.Duration(i+1)*time.Minute))
			}
			b := buildGen(t, stateDir, cfg, []string{"jq"}, t0.Add(time.Hour))
			if err := generation.SetCurrent(stateDir, b); err != nil {
				t.Fatal(err)
			}
			before, _ := generation.ListIDs(stateDir)
			tc.corrupt(t, stateDir)
			err := PruneGenerations(stateDir)
			if err == nil || !strings.Contains(err.Error(), "skipped") {
				t.Fatalf("err = %v, want a skipped warning", err)
			}
			after, _ := generation.ListIDs(stateDir)
			if len(after) != len(before) {
				t.Fatalf("generations %v -> %v, want none deleted", before, after)
			}
		})
	}
}

// A current marker that cannot be written leaves lock.json as it was: no
// applied_at/generation_id for the new generation.
func TestFinalizeApply_CurrentMarkerFailureLeavesLock(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	cfg := filepath.Join(root, "cfg")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a := buildGen(t, stateDir, cfg, []string{"git"}, t0)
	finalizeOK(t, stateDir, a, t0.Add(time.Second))
	prevLock, err := state.LoadLock(stateDir)
	if err != nil || prevLock.GenerationID != a {
		t.Fatalf("lock = %+v (%v)", prevLock, err)
	}
	b := buildGen(t, stateDir, cfg, []string{"git", "jq"}, t0.Add(time.Hour))
	// A non-empty directory at current.tmp makes the marker write fail.
	if err := os.MkdirAll(filepath.Join(generation.CurrentPath(stateDir)+".tmp", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	at := t0.Add(time.Hour + time.Second)
	err = FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: b, SkipRetention: true, Now: func() time.Time { return at }}, plan.Plan{}, nil)
	if err == nil || IsWarning(err) || !strings.Contains(err.Error(), "set current generation") {
		t.Fatalf("err = %v, want a current marker error", err)
	}
	lock, _ := state.LoadLock(stateDir)
	if lock.GenerationID != a || lock.AppliedAt != prevLock.AppliedAt {
		t.Fatalf("lock = %+v, want unchanged %+v", lock, prevLock)
	}
	if cur, _ := generation.Current(stateDir); cur != a {
		t.Fatalf("current = %q, want %s", cur, a)
	}
	acts, _ := ListActivations(stateDir)
	if len(acts) != 1 || acts[0].GenerationID != a {
		t.Fatalf("activations = %+v, want only %s", acts, a)
	}
}

// When last-plan.json/lock.json cannot be written after the current marker
// moved, the previous marker is restored.
func TestFinalizeApply_StateWriteFailureRestoresCurrent(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	cfg := filepath.Join(root, "cfg")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a := buildGen(t, stateDir, cfg, []string{"git"}, t0)
	finalizeOK(t, stateDir, a, t0.Add(time.Second))
	b := buildGen(t, stateDir, cfg, []string{"git", "jq"}, t0.Add(time.Hour))
	if err := os.Remove(paths.LastPlanFile(stateDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(paths.LastPlanFile(stateDir), "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: b, SkipRetention: true}, plan.Plan{}, nil)
	if err == nil || IsWarning(err) {
		t.Fatalf("err = %v, want a real error", err)
	}
	if cur, _ := generation.Current(stateDir); cur != a {
		t.Fatalf("current = %q, want restored %s", cur, a)
	}
	if lock, _ := state.LoadLock(stateDir); lock.GenerationID != a {
		t.Fatalf("lock generation = %q, want %s", lock.GenerationID, a)
	}
}

// A corrupt activations.json is moved aside and rebuilt from history.
func TestFinalizeApply_HealsCorruptActivations(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	cfg := filepath.Join(root, "cfg")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a := buildGen(t, stateDir, cfg, []string{"git"}, t0)
	finalizeOK(t, stateDir, a, t0.Add(time.Second))
	if err := os.WriteFile(state.ActivationsFile(stateDir), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := buildGen(t, stateDir, cfg, []string{"git", "jq"}, t0.Add(time.Hour))
	var warns []string
	at := t0.Add(time.Hour + time.Second)
	err := FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: b, SkipRetention: true, Now: func() time.Time { return at }, Warn: func(m string) { warns = append(warns, m) }}, plan.Plan{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(warns) != 2 || !strings.Contains(warns[0], "activations.json") || !strings.Contains(warns[0], "moved it to "+paths.DisplayHome(state.ActivationsFile(stateDir))+".corrupt-") || !strings.HasSuffix(warns[0], "and rebuilt it from history") {
		t.Fatalf("warnings = %q, want a move-aside warning", warns)
	}
	if warns[1] != "warning: skipped generation prune: activation log was rebuilt this run" {
		t.Fatalf("warnings = %q, want a skipped-prune warning", warns)
	}
	matches, _ := filepath.Glob(state.ActivationsFile(stateDir) + ".corrupt-*")
	if len(matches) != 1 {
		t.Fatalf("corrupt copies = %v, want one", matches)
	}
	recs, exists, err := state.LoadActivations(stateDir)
	if err != nil || !exists || len(recs) != 2 || recs[0].GenerationID != a || recs[1].GenerationID != b {
		t.Fatalf("activations.json = %+v (%v), want %s then %s", recs, err, a, b)
	}
}

func TestDoctor_WarnsOnCorruptActivations(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "pourover.lua")
	if err := os.WriteFile(configPath, []byte(`return { packages = { formulae = {} } }`), 0o644); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "state")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	find := func() *DoctorCheck {
		report, err := Doctor(DoctorInputs{ConfigPath: configPath, StateDir: stateDir, BrewOK: true, PouroverOK: true})
		if err != nil {
			t.Fatal(err)
		}
		for i := range report.Checks {
			if report.Checks[i].Name == "activations" {
				return &report.Checks[i]
			}
		}
		return nil
	}
	if c := find(); c != nil {
		t.Fatalf("activations check without the file: %+v", c)
	}
	if err := os.WriteFile(state.ActivationsFile(stateDir), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := find()
	if c == nil || !c.OK || !c.Warn || !strings.Contains(c.Detail, state.ActivationsFile(stateDir)) || !strings.Contains(c.Detail, "(PourOver moves it aside and rebuilds it from history on the next apply)") {
		t.Fatalf("activations check = %+v, want a warning naming the file and the fix", c)
	}
}

// pourover build prunes never-activated generations beyond the newest few,
// never the current or an activated one.
func TestBuildGeneration_PrunesUnactivated(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	cfg := filepath.Join(root, "cfg")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a := buildGen(t, stateDir, cfg, []string{"git"}, t0)
	finalizeOK(t, stateDir, a, t0.Add(time.Second))
	b := buildGen(t, stateDir, cfg, []string{"jq"}, t0.Add(time.Minute))
	finalizeOK(t, stateDir, b, t0.Add(time.Minute+time.Second))
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(cfg, "pourover.lua")
	var last string
	for i := 0; i < RetainUnactivatedGenerations+3; i++ {
		lua := `return { packages = { formulae = { "f` + string(rune('a'+i)) + `" } } }`
		if err := os.WriteFile(configPath, []byte(lua), 0o644); err != nil {
			t.Fatal(err)
		}
		res, _, err := BuildGeneration(configPath, stateDir, t0.Add(time.Hour+time.Duration(i)*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		last = res.Manifest.ID
	}
	ids, _ := generation.ListIDs(stateDir)
	got := map[string]bool{}
	for _, id := range ids {
		got[id] = true
	}
	if !got[a] || !got[b] || !got[last] || len(ids) != 2+RetainUnactivatedGenerations {
		t.Fatalf("generations = %v, want %s, %s and the newest %d builds", ids, a, b, RetainUnactivatedGenerations)
	}
}

func TestBuildGeneration_ReusesIdenticalCurrent(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	configPath := filepath.Join(dir, "cfg", "pourover.lua")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(`return { packages = { formulae = { "jq" } } }`), 0o644); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	first, _, err := BuildGeneration(configPath, stateDir, t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := generation.SetCurrent(stateDir, first.Manifest.ID); err != nil {
		t.Fatal(err)
	}
	second, _, err := BuildGeneration(configPath, stateDir, t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if second.Manifest.ID != first.Manifest.ID {
		t.Fatalf("identical build stored %s, want reuse of current %s", second.Manifest.ID, first.Manifest.ID)
	}
	if ids, _ := generation.ListIDs(stateDir); len(ids) != 1 {
		t.Fatalf("generations = %v, want 1", ids)
	}
}
