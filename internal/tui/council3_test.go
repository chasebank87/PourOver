package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/state"
)

func keyRune(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

// waitReview drives m with run events until the review arrives.
func waitReview(t *testing.T, m RunModel) RunModel {
	t.Helper()
	var rm tea.Model = m
	timeout := time.After(5 * time.Second)
	for {
		select {
		case msg := <-m.events:
			rm, _ = rm.Update(msg)
			if _, ok := msg.(applyReviewMsg); ok {
				return rm.(RunModel)
			}
			if d, ok := msg.(runDoneMsg); ok {
				t.Fatalf("run ended before review: %+v", d)
			}
		case <-timeout:
			t.Fatal("no review message")
		}
	}
}

// buildStoredGeneration stores a generation for an empty manifest at at.
func buildStoredGeneration(t *testing.T, stateDir string, at time.Time) generation.Manifest {
	t.Helper()
	res, err := generation.Build(stateDir, t.TempDir(), config.Manifest{}, at)
	if err != nil {
		t.Fatal(err)
	}
	return res.Manifest
}

func TestApplyAndFinalize_EmptyPlanRecordsActivation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	stateDir := filepath.Join(home, "state")
	gen := buildStoredGeneration(t, stateDir, time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC))

	m := NewRunModel(RunApply, filepath.Join(home, "cfg", "pourover.lua"), newTestHome())
	env := newRunEnv(m)
	go func() {
		for range m.events { // drain log lines
		}
	}()
	_, err := env.applyAndFinalize(engine.PlanResult{GenerationID: gen.ID, Generation: gen}, stateDir, false, state.HistoryKindApply)
	if err != nil && !engine.IsWarning(err) {
		t.Fatalf("finalize: %v", err)
	}
	close(m.events)
	if cur, _ := generation.Current(stateDir); cur != gen.ID {
		t.Fatalf("current = %q, want %q", cur, gen.ID)
	}
	recs, err := engine.ListHistory(stateDir)
	if err != nil || len(recs) != 1 || !recs[0].Entry.Success || recs[0].Entry.GenerationID != gen.ID {
		t.Fatalf("history = %+v err=%v", recs, err)
	}
	acts, _ := engine.ListActivations(stateDir)
	if len(acts) != 1 || acts[0].GenerationID != gen.ID {
		t.Fatalf("activations = %+v", acts)
	}
}

func TestApplyFlow_DeclineRemovesNewGenerationOnly(t *testing.T) {
	stateDir := t.TempDir()
	old := buildStoredGeneration(t, stateDir, time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC))

	cases := []struct {
		name     string
		plan     func() generation.Manifest // runs at plan time
		wantKept bool
	}{
		{"new generation is removed", func() generation.Manifest {
			return buildStoredGeneration(t, stateDir, time.Date(2026, 8, 2, 0, 0, 0, 0, time.UTC))
		}, false},
		{"reused generation is kept", func() generation.Manifest { return old }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var applied []engine.PlanResult
			stubApplyFlow(t, engine.PlanResult{}, &applied)
			var gen generation.Manifest
			applyPlanForFn = func(*runEnv, string) (engine.PlanResult, error) {
				gen = tc.plan()
				res := reviewPlan()
				res.GenerationID, res.Generation = gen.ID, gen
				return res, nil
			}
			m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())
			go runApplyFlow(newRunEnv(m), stateDir)
			rm := waitReview(t, m)
			_, _ = rm.Update(tea.KeyMsg{Type: tea.KeyEsc})
			_, done := drainUntilDone(t, m.events)
			if done.err != nil || len(applied) != 0 {
				t.Fatalf("done=%+v applied=%d", done, len(applied))
			}
			_, err := os.Stat(generation.Dir(stateDir, gen.ID))
			if kept := err == nil; kept != tc.wantKept {
				t.Fatalf("generation %s kept=%v, want %v", gen.ID, kept, tc.wantKept)
			}
		})
	}
}

func TestDiscardNewGeneration_KeepsCurrentAndActivated(t *testing.T) {
	stateDir := t.TempDir()
	cur := buildStoredGeneration(t, stateDir, time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC))
	if err := generation.SetCurrent(stateDir, cur.ID); err != nil {
		t.Fatal(err)
	}
	if err := discardNewGeneration(stateDir, cur.ID, map[string]struct{}{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(generation.Dir(stateDir, cur.ID)); err != nil {
		t.Fatal("current generation was removed")
	}
	act := buildStoredGeneration(t, stateDir, time.Date(2026, 8, 2, 0, 0, 0, 0, time.UTC))
	if err := state.AppendActivations(stateDir, state.ActivationRecord{GenerationID: act.ID, At: "2026-08-02T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if err := discardNewGeneration(stateDir, act.ID, map[string]struct{}{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(generation.Dir(stateDir, act.ID)); err != nil {
		t.Fatal("activated generation was removed")
	}
	// Unreadable "before" set: never remove.
	fresh := buildStoredGeneration(t, stateDir, time.Date(2026, 8, 3, 0, 0, 0, 0, time.UTC))
	if err := discardNewGeneration(stateDir, fresh.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(generation.Dir(stateDir, fresh.ID)); err != nil {
		t.Fatal("generation removed without a before set")
	}
}

func TestApplyFlow_OptInIncludesHeldBackRemovesAndSavesIt(t *testing.T) {
	stateDir := t.TempDir()
	var applied []engine.PlanResult
	stubApplyFlow(t, reviewPlan(), &applied)
	var confirmed bool
	applyPlanFn = func(env *runEnv, got engine.PlanResult, _ string, _ state.HistoryKind) (engine.ApplyResult, error) {
		applied = append(applied, got)
		confirmed = env.removesConfirmed
		return engine.ApplyResult{}, nil
	}
	m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())
	go runApplyFlow(newRunEnv(m), stateDir)
	rm := waitReview(t, m)
	if !strings.Contains(rm.View(), "p include removals") || !strings.Contains(rm.View(), "0 to remove") {
		t.Fatalf("review view:\n%s", rm.View())
	}

	next, _ := rm.Update(keyRune('p'))
	rm = next.(RunModel)
	view := rm.View()
	for _, want := range []string{"Review — 3 actions", "1 to remove.", "remove formula wget", "p hold removals back", "saves the opt-in"} {
		if !strings.Contains(view, want) {
			t.Fatalf("opted-in view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "held back:") {
		t.Fatalf("opted-in view still says held back:\n%s", view)
	}
	// p again restores the held-back view; p once more opts in.
	next, _ = rm.Update(keyRune('p'))
	if back := next.(RunModel); back.review.optIn || !strings.Contains(back.View(), "Held back (1;") || !strings.Contains(back.View(), "Review — 2 actions") {
		t.Fatalf("second p should hold the removes back again:\n%s", back.View())
	}
	next, _ = next.(RunModel).Update(keyRune('p'))
	_, _ = next.(RunModel).Update(keyRune('y'))

	_, done := drainUntilDone(t, m.events)
	if done.err != nil {
		t.Fatalf("done err = %v", done.err)
	}
	if len(applied) != 1 || len(applied[0].Plan.Actions) != 3 || len(applied[0].DeferredRemoves) != 0 || !confirmed {
		t.Fatalf("applied = %+v confirmed=%v", applied, confirmed)
	}
	lk, err := state.LoadLock(stateDir)
	if err != nil || !lk.RemovalsConfirmed {
		t.Fatalf("lock = %+v err=%v, want removals_confirmed", lk, err)
	}
}

func TestApplyFlow_WithoutOptInKeepsRemovesHeldBack(t *testing.T) {
	stateDir := t.TempDir()
	var applied []engine.PlanResult
	stubApplyFlow(t, reviewPlan(), &applied)
	m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())
	go runApplyFlow(newRunEnv(m), stateDir)
	rm := waitReview(t, m)
	_, _ = rm.Update(keyRune('y'))
	if _, done := drainUntilDone(t, m.events); done.err != nil {
		t.Fatal(done.err)
	}
	if len(applied) != 1 || len(applied[0].Plan.Actions) != 2 {
		t.Fatalf("applied = %+v", applied)
	}
	if lk, _ := state.LoadLock(stateDir); lk.RemovalsConfirmed {
		t.Fatal("opt-in saved without p")
	}
}

func TestRunReview_PNotOfferedOnFirstApply(t *testing.T) {
	for _, res := range []engine.PlanResult{
		func() engine.PlanResult { r := reviewPlan(); r.FirstApply = true; return r }(),
	} {
		m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())
		next, _ := m.Update(applyReviewMsg{res: res})
		next, _ = next.(RunModel).Update(keyRune('p'))
		rm := next.(RunModel)
		if rm.review.optIn || strings.Contains(rm.View(), "p include") {
			t.Fatalf("p offered for %+v:\n%s", res, rm.View())
		}
		next, _ = rm.Update(keyRune('y'))
		if ans := <-next.(RunModel).approve; !ans.yes || ans.optIn {
			t.Fatalf("answer = %+v", ans)
		}
		m.cancel()
	}
}

func TestRunReview_EscClosesDiffThenDeclines(t *testing.T) {
	m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())
	next, _ := m.Update(applyReviewMsg{res: reviewPlan(), diffs: []plan.FileDiff{{Target: "/x/.zshrc", Diff: "--- a\n+++ b\n-old\n+new\n"}}})
	next, _ = next.(RunModel).Update(keyRune('d'))
	rm := next.(RunModel)
	if !strings.Contains(rm.View(), "esc plan") {
		t.Fatalf("diff view footer:\n%s", rm.View())
	}
	next, _ = rm.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = next.(RunModel)
	if !rm.reviewing() || rm.review.showDiff || rm.decided {
		t.Fatalf("first esc: reviewing=%v showDiff=%v decided=%v", rm.reviewing(), rm.review.showDiff, rm.decided)
	}
	next, _ = rm.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = next.(RunModel)
	if !rm.declined {
		t.Fatal("second esc should decline")
	}
	if ans := <-rm.approve; ans.yes {
		t.Fatal("second esc answered yes")
	}
	m.cancel()
}

func rollbackResult() engine.PlanResult {
	return engine.PlanResult{
		GenerationID:   "20260815T000000Z-aaaa",
		Generation:     generation.Manifest{ID: "20260815T000000Z-aaaa", CreatedAt: "2026-08-15T00:00:00Z"},
		NeverActivated: true,
		Plan:           plan.Plan{Actions: []plan.Action{{Type: plan.ActionFormulaRemove, Name: "wget"}}},
	}
}

func stubRollbackFlow(t *testing.T, res engine.PlanResult, applied *[]engine.PlanResult, kinds *[]state.HistoryKind) {
	t.Helper()
	stubApplyFlow(t, res, applied)
	prev := rollbackPlanForFn
	t.Cleanup(func() { rollbackPlanForFn = prev })
	rollbackPlanForFn = func(*runEnv, string) (engine.PlanResult, error) { return res, nil }
	applyPlanFn = func(_ *runEnv, got engine.PlanResult, _ string, kind state.HistoryKind) (engine.ApplyResult, error) {
		*applied = append(*applied, got)
		*kinds = append(*kinds, kind)
		return engine.ApplyResult{Removed: 1}, nil
	}
}

func TestRollbackFlow_ReviewsThenAppliesTheReviewedPlan(t *testing.T) {
	var applied []engine.PlanResult
	var kinds []state.HistoryKind
	stubRollbackFlow(t, rollbackResult(), &applied, &kinds)
	m := NewRollbackRunModel("/tmp/pourover.lua", "20260815T000000Z-aaaa", newTestHome())
	go runRollbackFlow(newRunEnv(m), t.TempDir())
	rm := waitReview(t, m)
	if len(applied) != 0 {
		t.Fatal("applied before the review was answered")
	}
	view := rm.View()
	for _, want := range []string{
		"Rollback to 20260815T000000Z-aaaa",
		"generation 20260815T000000Z-aaaa (created 2026-08-15T00:00:00Z)",
		"remove formula wget",
		"Plan: 0 to add, 0 to change, 1 to remove.",
		"was never applied successfully",
		"Rollback limits:",
		"Roll back to generation 20260815T000000Z-aaaa?",
		"y/enter roll back",
		"d diff",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("rollback review missing %q:\n%s", want, view)
		}
	}
	next, _ := rm.Update(keyRune('d'))
	if v := next.(RunModel).View(); !strings.Contains(v, "+new") {
		t.Fatalf("d should show diffs:\n%s", v)
	}
	_, _ = next.(RunModel).Update(keyRune('y'))
	_, done := drainUntilDone(t, m.events)
	if done.err != nil || done.summary != "Done: 1 removed" {
		t.Fatalf("done = %+v", done)
	}
	if len(applied) != 1 || applied[0].GenerationID != "20260815T000000Z-aaaa" || len(applied[0].Plan.Actions) != 1 || kinds[0] != state.HistoryKindRollback {
		t.Fatalf("applied = %+v kinds=%v", applied, kinds)
	}
}

func TestRollbackFlow_DeclineAppliesNothing(t *testing.T) {
	var applied []engine.PlanResult
	var kinds []state.HistoryKind
	res := rollbackResult()
	res.Plan = plan.Plan{} // even an empty rollback is reviewed
	stubRollbackFlow(t, res, &applied, &kinds)
	m := NewRollbackRunModel("/tmp/pourover.lua", res.GenerationID, newTestHome())
	go runRollbackFlow(newRunEnv(m), t.TempDir())
	rm := waitReview(t, m)
	if !strings.Contains(rm.View(), "confirming re-activates it") {
		t.Fatalf("empty rollback review:\n%s", rm.View())
	}
	next, _ := rm.Update(keyRune('n'))
	_, done := drainUntilDone(t, m.events)
	if done.err != nil || len(applied) != 0 {
		t.Fatalf("done=%+v applied=%d", done, len(applied))
	}
	if _, ok := mustUpdate(next, done).(HomeModel); !ok {
		t.Fatal("decline should return home")
	}
}

func mustUpdate(m tea.Model, msg tea.Msg) tea.Model {
	next, _ := m.Update(msg)
	return next
}

func TestBackupAndUnmanage_TakeRunLock(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	stateDir, err := paths.DefaultStateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lk, err := engine.AcquireRunLock(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lk.Release()
	cfg := filepath.Join(home, "missing", "pourover.lua")

	if msg := runBackupCmd(cfg, stateDir)().(backupDoneMsg); msg.err == nil || !strings.Contains(msg.err.Error(), "another pourover run") {
		t.Fatalf("backup err = %v, want busy lock", msg.err)
	}
	if msg := runUnmanageCmd(cfg, []string{"~/.zshrc"})().(unmanageDoneMsg); msg.err == nil || !strings.Contains(msg.err.Error(), "another pourover run") {
		t.Fatalf("unmanage err = %v, want busy lock", msg.err)
	}
	lk.Release()
	// Released: the commands get past the lock (and fail on the missing config).
	if msg := runBackupCmd(cfg, stateDir)().(backupDoneMsg); msg.err == nil || strings.Contains(msg.err.Error(), "another pourover run") {
		t.Fatalf("backup after release err = %v", msg.err)
	}
}

func TestHistoryView_ShowsKindGenerationAndMarks(t *testing.T) {
	e := state.HistoryEntry{Timestamp: "2026-08-15T00:00:00Z", Success: true, ActionCount: 2, Kind: state.HistoryKindRollback, GenerationID: "g-1"}
	if got := formatHistorySummary(e); !strings.Contains(got, "rollback") || !strings.Contains(got, "gen g-1") {
		t.Fatalf("summary = %q", got)
	}
	if got := formatHistorySummary(state.HistoryEntry{Timestamp: "t", Success: false}); !strings.Contains(got, "[FAIL]") || !strings.Contains(got, "apply") || strings.Contains(got, "gen ") {
		t.Fatalf("legacy summary = %q", got)
	}
	m := HistoryModel{entries: []historyItem{{entry: e}}, detail: true}
	detail := strings.Join(m.detailLines(), "\n")
	if !strings.Contains(detail, "kind: rollback") || !strings.Contains(detail, "generation: g-1") {
		t.Fatalf("detail = %q", detail)
	}

	gm := historyWithGens()
	gm.gens = append(gm.gens, engine.GenerationInfo{ID: "20260814T000000Z-cccc", CreatedAt: "2026-08-14T00:00:00Z", Activated: true})
	view := gm.View()
	for _, want := range []string{"* 20260816T000000Z-bbbb", "- 20260815T000000Z-aaaa", "  20260814T000000Z-cccc", generationsLegend} {
		if !strings.Contains(view, want) {
			t.Fatalf("generations view missing %q:\n%s", want, view)
		}
	}
}

func TestDoctorView_SummaryCountsWarnings(t *testing.T) {
	m := DoctorModel{configPath: "/tmp/pourover.lua", height: 40, report: engine.DoctorReport{Checks: []engine.DoctorCheck{
		{Name: "brew", OK: true, Detail: "available"},
		{Name: "pourover", OK: true, Warn: true, Detail: "not on PATH"},
	}}}
	if view := m.View(); !strings.Contains(view, "All checks passed (1 warning).") {
		t.Fatalf("view = %q, want the warning count in the summary", view)
	}
}

func TestHistoryView_TabKeepsLoadError(t *testing.T) {
	m := HistoryModel{}
	next, _ := m.Update(historyLoadedMsg{err: errors.New("permission denied")})
	m = next.(HistoryModel)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = next.(HistoryModel)
	if m.err != "permission denied" {
		t.Fatalf("err after tab = %q, want the load error kept", m.err)
	}
}
