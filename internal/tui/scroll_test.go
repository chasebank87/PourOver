package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/state"
	"github.com/chasebank87/PourOver/internal/ui"
)

func TestScrollHelpers(t *testing.T) {
	t.Parallel()
	// Unlimited height renders everything.
	if got := windowRows(50, 0); got != 50 {
		t.Fatalf("windowRows unlimited = %d", got)
	}
	// Overflow keeps one row for the indicator.
	if got := windowRows(50, 10); got != 9 {
		t.Fatalf("windowRows = %d, want 9", got)
	}
	if got := ensureVisible(0, 20, 50, 10); got != 12 {
		t.Fatalf("ensureVisible down = %d, want 12", got)
	}
	if got := ensureVisible(12, 5, 50, 10); got != 5 {
		t.Fatalf("ensureVisible up = %d, want 5", got)
	}
	for _, tc := range []struct {
		key  string
		from int
		want int
	}{
		{"j", 0, 1}, {"k", 0, 0}, {"pgdown", 0, 9}, {"pgup", 5, 0}, {"G", 0, 49}, {"g", 30, 0}, {"end", 0, 49},
	} {
		got, ok := moveCursor(tc.key, tc.from, 50, 10)
		if !ok || got != tc.want {
			t.Fatalf("moveCursor(%q, %d) = %d,%v want %d", tc.key, tc.from, got, ok, tc.want)
		}
	}
	if _, ok := moveCursor("x", 0, 50, 10); ok {
		t.Fatal("x is not a navigation key")
	}
	if got, _ := scrollKey("G", 0, 50, 10); got != 41 {
		t.Fatalf("scrollKey G = %d, want 41", got)
	}
	if got := bodyRows(20, "a\nb\n", "c\n"); got != 17 {
		t.Fatalf("bodyRows = %d, want 17", got)
	}
	if got := bodyRows(4, "a\nb\nc\nd\n"); got != minBodyRows {
		t.Fatalf("bodyRows floor = %d", got)
	}

	lines := make([]string, 30)
	for i := range lines {
		lines[i] = fmt.Sprintf("row %02d %s", i, strings.Repeat("x", 100))
	}
	out := renderWindow(lines, 5, 10, 40)
	if countLines(out) != 10 || !strings.Contains(out, "row 05") || strings.Contains(out, "row 04") || !strings.Contains(out, "6–14 of 30") {
		t.Fatalf("renderWindow:\n%s", out)
	}
	for _, l := range strings.Split(strings.TrimSuffix(out, "\n"), "\n")[:9] {
		if len([]rune(l)) > 40 {
			t.Fatalf("line not truncated to width: %q", l)
		}
	}
}

func TestTerminal_NilAndIdempotent(t *testing.T) {
	t.Parallel()
	var nilTerm *terminal
	nilTerm.release("x", nil)
	nilTerm.restore()
	if nilTerm.isReleased() {
		t.Fatal("nil terminal is never released")
	}

	ft := &fakeTerm{}
	term := newTerminal(ft)
	term.out = nil
	term.release("", func() {})
	term.release("", nil)
	term.restore()
	term.restore()
	if rel, res := ft.counts(); rel != 1 || res != 1 {
		t.Fatalf("released=%d restored=%d, want 1/1", rel, res)
	}
}

func historyWithGens() HistoryModel {
	return HistoryModel{
		configPath: "/tmp/pourover.lua",
		stateDir:   "/tmp/state",
		home:       newTestHome(),
		tab:        historyTabGenerations,
		gens: []engine.GenerationInfo{
			{ID: "20260816T000000Z-bbbb", CreatedAt: "2026-08-16T00:00:00Z", Current: true},
			{ID: "20260815T000000Z-aaaa", CreatedAt: "2026-08-15T00:00:00Z", Formulae: 3},
		},
	}
}

func TestHistoryRollback_PreviewConfirmRuns(t *testing.T) {
	var planned string
	prev := rollbackPlanFn
	rollbackPlanFn = func(_ context.Context, configPath, stateDir, id string) (engine.PlanResult, error) {
		planned = id
		return engine.PlanResult{
			GenerationID: id,
			Plan:         plan.Plan{Actions: []plan.Action{{Type: plan.ActionFormulaRemove, Name: "wget"}}},
		}, nil
	}
	t.Cleanup(func() { rollbackPlanFn = prev })

	m := historyWithGens()
	if v := m.View(); !strings.Contains(v, "20260815T000000Z-aaaa") || !strings.Contains(v, "(current)") {
		t.Fatalf("generations tab:\n%s", v)
	}

	// R on the current generation is refused.
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}})
	hm := next.(HistoryModel)
	if cmd != nil || hm.err == "" {
		t.Fatalf("R on current: cmd=%v err=%q", cmd != nil, hm.err)
	}

	next, _ = hm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	next, cmd = next.(HistoryModel).Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}})
	hm = next.(HistoryModel)
	if !hm.planning || cmd == nil {
		t.Fatalf("R: planning=%v cmd=%v", hm.planning, cmd != nil)
	}
	next, _ = hm.Update(cmd())
	hm = next.(HistoryModel)
	if planned != "20260815T000000Z-aaaa" || hm.preview == nil {
		t.Fatalf("planned=%q preview=%v", planned, hm.preview)
	}
	view := hm.View()
	if !strings.Contains(view, "Roll back to generation 20260815T000000Z-aaaa? (1 action(s))") || !strings.Contains(view, "wget") {
		t.Fatalf("preview view:\n%s", view)
	}

	// n cancels back to the list.
	next, _ = hm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if next.(HistoryModel).preview != nil {
		t.Fatal("n should drop the preview")
	}

	// y starts a rollback run for that generation.
	next, cmd = hm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	rm, ok := next.(RunModel)
	if !ok || cmd == nil {
		t.Fatalf("y: got %T cmd=%v, want RunModel", next, cmd != nil)
	}
	if rm.kind != RunRollback || rm.generationID != "20260815T000000Z-aaaa" || rm.configPath != "/tmp/pourover.lua" {
		t.Fatalf("run = kind %q gen %q config %q", rm.kind, rm.generationID, rm.configPath)
	}
	if !strings.Contains(rm.View(), "Rollback to 20260815T000000Z-aaaa") {
		t.Fatalf("run view:\n%s", rm.View())
	}
	rm.cancel()
}

func TestHistoryRollback_EscWhilePlanningDropsResult(t *testing.T) {
	m := historyWithGens()
	m.planning = true
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	hm := next.(HistoryModel)
	if hm.planning {
		t.Fatal("esc should stop waiting for the rollback plan")
	}
	next, _ = hm.Update(rollbackPreviewMsg{preview: rollbackPreview{id: "x"}})
	if next.(HistoryModel).preview != nil {
		t.Fatal("a cancelled plan must not open the preview")
	}
	_, _ = hm.Update(rollbackPreviewMsg{err: errors.New("ignored")})
}

func TestHistoryUpdate_TabSwitchesAndScrolls(t *testing.T) {
	m := HistoryModel{height: 15, width: 80}
	for i := 0; i < 40; i++ {
		m.entries = append(m.entries, historyItem{entry: state.HistoryEntry{Timestamp: fmt.Sprintf("t%02d", i), Success: true}})
	}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	hm := next.(HistoryModel)
	if hm.cursor != 39 || hm.top == 0 {
		t.Fatalf("G: cursor=%d top=%d", hm.cursor, hm.top)
	}
	view := hm.View()
	if !strings.Contains(view, "t39") || strings.Contains(view, "t00") || countLines(view) > 15 {
		t.Fatalf("scrolled view (%d rows):\n%s", countLines(view), view)
	}
	next, _ = hm.Update(tea.KeyMsg{Type: tea.KeyTab})
	if next.(HistoryModel).tab != historyTabGenerations {
		t.Fatal("tab should switch to generations")
	}
}

func TestUnmanageUpdate_ReloadClampsCursor(t *testing.T) {
	m := UnmanageModel{
		links:  []config.FileLink{{Target: "~/.a"}, {Target: "~/.b"}, {Target: "~/.c"}},
		sel:    make([]bool, 3),
		cursor: 2,
	}
	next, _ := m.Update(unmanageLoadMsg{links: []config.FileLink{{Target: "~/.a"}}})
	um := next.(UnmanageModel)
	if um.cursor != 0 {
		t.Fatalf("cursor = %d, want 0 after list shrank", um.cursor)
	}
	// space on the clamped cursor must not panic and selects the row.
	next, _ = um.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	if !next.(UnmanageModel).sel[0] {
		t.Fatal("space should select the remaining row")
	}
	next, _ = um.Update(unmanageLoadMsg{})
	if c := next.(UnmanageModel).cursor; c != 0 {
		t.Fatalf("empty list cursor = %d", c)
	}
}

func TestImport_NothingSelectedIsNotAnError(t *testing.T) {
	m := NewImportModel("/tmp/pourover.lua", newTestHome())
	m.packages = false
	m.phase = importPhasePick
	m.pick = []ui.FilePickItem{{}}

	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	im := next.(ImportModel)
	if cmd != nil || im.busy || im.err != "" {
		t.Fatalf("cmd=%v busy=%v err=%q, want no run and no error", cmd != nil, im.busy, im.err)
	}
	if im.status != nothingSelectedMsg || im.phase != importPhaseOptions {
		t.Fatalf("status=%q phase=%v", im.status, im.phase)
	}
	if !strings.Contains(im.View(), nothingSelectedMsg) {
		t.Fatalf("View() = %q", im.View())
	}

	// Both toggles off on the options screen.
	m = NewImportModel("/tmp/pourover.lua", newTestHome())
	m.packages, m.files = false, false
	m.cursor = importOptRun
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	im = next.(ImportModel)
	if cmd != nil || im.busy || !strings.HasPrefix(im.status, nothingSelectedMsg) {
		t.Fatalf("both off: cmd=%v busy=%v status=%q", cmd != nil, im.busy, im.status)
	}

	// No new candidates with packages off.
	m = NewImportModel("/tmp/pourover.lua", newTestHome())
	m.packages = false
	m.busy = true
	next, cmd = m.Update(importCandidatesMsg{})
	im = next.(ImportModel)
	if cmd != nil || im.busy || !strings.HasPrefix(im.status, nothingSelectedMsg) {
		t.Fatalf("no candidates: cmd=%v busy=%v status=%q", cmd != nil, im.busy, im.status)
	}
}

func TestFormatImportResult_IncludesMas(t *testing.T) {
	t.Parallel()
	got := formatImportResult(engine.ImportResult{
		PackagesDone: true,
		Formulae:     []string{"git"},
		Mas:          []config.MasApp{{}, {}},
	})
	if !strings.Contains(got, "packages: 3") || !strings.Contains(got, "2 mas apps") {
		t.Fatalf("formatImportResult = %q", got)
	}
}

func TestImport_CtrlCCancelsRunningImport(t *testing.T) {
	cancelled := false
	m := ImportModel{busy: true, cancel: func() { cancelled = true }}
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	im := next.(ImportModel)
	if cmd != nil || !cancelled || !im.cancelling {
		t.Fatalf("first ctrl+c: cmd=%v cancelled=%v cancelling=%v", cmd != nil, cancelled, im.cancelling)
	}
	if !strings.Contains(im.View(), "cancelling") {
		t.Fatalf("View() = %q", im.View())
	}
	_, cmd = im.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil {
		t.Fatal("second ctrl+c should quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("want QuitMsg")
	}
	next, _ = im.Update(importDoneMsg{err: fmt.Errorf("discover brew: %w", context.Canceled)})
	im = next.(ImportModel)
	if im.err != "" || im.status != "import cancelled" || im.busy {
		t.Fatalf("after cancel: err=%q status=%q busy=%v", im.err, im.status, im.busy)
	}
}

func TestPlanUpdate_EscWhileLoadingCancels(t *testing.T) {
	m := NewPlanModel("/tmp/pourover.lua", newTestHome())
	ctx := m.loadCtx
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if _, ok := next.(HomeModel); !ok || cmd == nil {
		t.Fatalf("got %T cmd=%v, want HomeModel with refresh", next, cmd != nil)
	}
	if ctx.Err() == nil {
		t.Fatal("esc while loading should cancel the plan build")
	}
}

func TestPlanView_ScrollsAndShowsNotes(t *testing.T) {
	m := PlanModel{configPath: "/tmp/pourover.lua", width: 80, height: 15}
	for i := 0; i < 40; i++ {
		m.plan.Actions = append(m.plan.Actions, plan.Action{Type: plan.ActionFormulaInstall, Name: fmt.Sprintf("pkg%02d", i)})
	}
	m.notes = []string{"warning: policy.x: unknown key"}
	if v := m.View(); countLines(v) > 15 || !strings.Contains(v, "pkg00") || strings.Contains(v, "pkg39") {
		t.Fatalf("top of plan (%d rows):\n%s", countLines(v), v)
	}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	v := next.(PlanModel).View()
	if !strings.Contains(v, "pkg39") || !strings.Contains(v, "unknown key") {
		t.Fatalf("bottom of plan:\n%s", v)
	}
}

func TestBackup_RestoreWarningAndNothingToSnapshot(t *testing.T) {
	m := BackupModel{busy: true}
	next, cmd := m.Update(backupDoneMsg{nothing: true})
	bm := next.(BackupModel)
	if cmd != nil || bm.err != "" || !strings.Contains(bm.status, "Nothing to back up") {
		t.Fatalf("nothing: cmd=%v err=%q status=%q", cmd != nil, bm.err, bm.status)
	}
	next, _ = m.Update(restoreDoneMsg{result: engine.RestoreResult{SnapshotPath: "/s", StateDir: "/d", Warning: "snapshot had no last-plan.json"}})
	if st := next.(BackupModel).status; !strings.Contains(st, "Restored from /s") || !strings.Contains(st, "no last-plan.json") {
		t.Fatalf("restore status = %q", st)
	}
}

func TestBackup_RestoreListScrolls(t *testing.T) {
	m := BackupModel{tab: backupTabRestore, width: 80, height: 16}
	for i := 0; i < 30; i++ {
		m.snapshots = append(m.snapshots, snapshotItem{name: fmt.Sprintf("snap%02d", i)})
	}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	next, _ = next.(BackupModel).Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	bm := next.(BackupModel)
	v := bm.View()
	if bm.cursor != 29 || !strings.Contains(v, "snap29") || strings.Contains(v, "snap00") || countLines(v) > 16 {
		t.Fatalf("cursor=%d rows=%d:\n%s", bm.cursor, countLines(v), v)
	}
}
