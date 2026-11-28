package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/state"
)

// stubApplyFlow replaces the apply planner and executor for one test.
func stubApplyFlow(t *testing.T, res engine.PlanResult, applied *[]engine.PlanResult) {
	t.Helper()
	prevPlan, prevApply, prevDiffs := applyPlanForFn, applyPlanFn, planFileDiffsFn
	t.Cleanup(func() { applyPlanForFn, applyPlanFn, planFileDiffsFn = prevPlan, prevApply, prevDiffs })
	applyPlanForFn = func(*runEnv, string) (engine.PlanResult, error) { return res, nil }
	applyPlanFn = func(_ *runEnv, got engine.PlanResult, _ string, _ state.HistoryKind) (engine.ApplyResult, error) {
		*applied = append(*applied, got)
		return engine.ApplyResult{Formulae: len(got.Plan.Actions)}, nil
	}
	planFileDiffsFn = func(engine.PlanResult, string, string) []plan.FileDiff {
		return []plan.FileDiff{{Target: "/x/.zshrc", Diff: "--- a\n+++ b\n@@ -1 +1 @@\n-old\n+new\n"}}
	}
}

// drainUntilDone collects run events until runDoneMsg.
func drainUntilDone(t *testing.T, events <-chan tea.Msg) (msgs []tea.Msg, done runDoneMsg) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case msg := <-events:
			msgs = append(msgs, msg)
			if d, ok := msg.(runDoneMsg); ok {
				return msgs, d
			}
		case <-timeout:
			t.Fatal("timed out waiting for runDoneMsg")
		}
	}
}

func reviewPlan() engine.PlanResult {
	return engine.PlanResult{
		GenerationID: "gen-reviewed",
		Plan: plan.Plan{Actions: []plan.Action{
			{Type: plan.ActionFormulaInstall, Name: "ripgrep"},
			{Type: plan.ActionLinkReplace, Name: "/x/.zshrc", LocalEdits: true},
		}},
		DeferredRemoves: []plan.Action{{Type: plan.ActionFormulaRemove, Name: "wget"}},
	}
}

func TestApplyFlow_AppliesTheReviewedPlan(t *testing.T) {
	var applied []engine.PlanResult
	res := reviewPlan()
	stubApplyFlow(t, res, &applied)
	m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())
	env := newRunEnv(m)

	go runApplyFlow(env, t.TempDir())

	var review *applyReviewMsg
	for review == nil {
		select {
		case msg := <-m.events:
			if r, ok := msg.(applyReviewMsg); ok {
				review = &r
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no review message")
		}
	}
	if review.res.GenerationID != "gen-reviewed" || len(review.diffs) != 1 {
		t.Fatalf("review = %+v", review)
	}
	if len(applied) != 0 {
		t.Fatal("applied before the review was answered")
	}

	// The view answers yes; the engine applies the same plan.
	rm := m
	next, _ := rm.Update(*review)
	rm = next.(RunModel)
	next, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	rm = next.(RunModel)
	if !rm.decided || rm.declined {
		t.Fatalf("decided=%v declined=%v", rm.decided, rm.declined)
	}
	_, done := drainUntilDone(t, m.events)
	if done.err != nil {
		t.Fatalf("done err = %v", done.err)
	}
	if len(applied) != 1 || applied[0].GenerationID != "gen-reviewed" || len(applied[0].Plan.Actions) != 2 {
		t.Fatalf("applied = %+v, want the reviewed plan", applied)
	}
	// Held-back removes stay held back.
	for _, a := range applied[0].Plan.Actions {
		if a.Type == plan.ActionFormulaRemove {
			t.Fatal("held-back remove was applied")
		}
	}
}

func TestApplyFlow_DeclineAppliesNothingAndReturnsHome(t *testing.T) {
	var applied []engine.PlanResult
	stubApplyFlow(t, reviewPlan(), &applied)
	m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())
	env := newRunEnv(m)
	go runApplyFlow(env, t.TempDir())

	var rm tea.Model = m
	for {
		msg := <-m.events
		rm, _ = rm.Update(msg)
		if _, ok := msg.(applyReviewMsg); ok {
			break
		}
	}
	rm, _ = rm.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if !rm.(RunModel).declined {
		t.Fatal("esc at the review should decline")
	}
	_, done := drainUntilDone(t, m.events)
	if done.err != nil {
		t.Fatalf("done err = %v, want nil for a declined review", done.err)
	}
	if len(applied) != 0 {
		t.Fatalf("applied = %+v, want nothing", applied)
	}
	next, _ := rm.Update(done)
	if _, ok := next.(HomeModel); !ok {
		t.Fatalf("after decline got %T, want HomeModel", next)
	}
}

func TestApplyFlow_EmptyPlanSaysNothingToApply(t *testing.T) {
	var applied []engine.PlanResult
	stubApplyFlow(t, engine.PlanResult{
		GenerationID:    "gen-empty",
		FirstApply:      true, // held back with no opt-in offered
		DeferredRemoves: []plan.Action{{Type: plan.ActionCaskRemove, Name: "zoom"}},
	}, &applied)
	m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())
	go runApplyFlow(newRunEnv(m), t.TempDir())

	msgs, done := drainUntilDone(t, m.events)
	if done.summary != nothingToApply || done.err != nil {
		t.Fatalf("done = %+v", done)
	}
	var log []string
	for _, msg := range msgs {
		if _, ok := msg.(applyReviewMsg); ok {
			t.Fatal("empty plan must not ask for review")
		}
		if l, ok := msg.(progressLineMsg); ok {
			log = append(log, l.line)
		}
	}
	// Still finalized like the CLI: the generation is activated and the run
	// recorded, with nothing applied.
	if len(applied) != 1 || applied[0].GenerationID != "gen-empty" || len(applied[0].Plan.Actions) != 0 {
		t.Fatalf("applied = %+v, want the empty plan finalized once", applied)
	}
	if joined := strings.Join(log, "\n"); !strings.Contains(joined, "remove cask zoom") || !strings.Contains(joined, "--prune") {
		t.Fatalf("log = %q, want the held-back list", joined)
	}
}

func TestRunReview_ViewShowsSummaryNotesAndDiffToggle(t *testing.T) {
	m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())
	res := reviewPlan()
	next, _ := m.Update(applyReviewMsg{res: res, diffs: []plan.FileDiff{{Target: "/x/.zshrc", Diff: "--- a\n+++ b\n-old\n+new\n"}}})
	rm := next.(RunModel)
	view := rm.View()
	for _, want := range []string{
		"Plan: 1 to add, 1 to change, 0 to remove.",
		"install formula ripgrep",
		"local edits will be backed up",
		"1 removal held back",
		"Apply these changes?",
		"d diff",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("review view missing %q:\n%s", want, view)
		}
	}

	next, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	rm = next.(RunModel)
	view = rm.View()
	if !strings.Contains(view, "+new") || strings.Contains(view, "install formula ripgrep") {
		t.Fatalf("diff view = %q", view)
	}
	next, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	if !strings.Contains(next.(RunModel).View(), "install formula ripgrep") {
		t.Fatal("second d should return to the plan")
	}

	// Enter approves.
	next, _ = rm.Update(tea.KeyMsg{Type: tea.KeyEnter})
	select {
	case ans := <-next.(RunModel).approve:
		if !ans.yes {
			t.Fatal("enter should approve")
		}
	default:
		t.Fatal("enter sent no answer")
	}
	if next.(RunModel).reviewing() {
		t.Fatal("still reviewing after approval")
	}
}

func TestRunReview_QuitDeclines(t *testing.T) {
	m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())
	next, _ := m.Update(applyReviewMsg{res: reviewPlan()})
	next, cmd := next.(RunModel).Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	// The quit waits for the decline cleanup (runDoneMsg).
	if cmd != nil {
		t.Fatal("ctrl+c at review should wait for the decline cleanup before quitting")
	}
	if ans := <-next.(RunModel).approve; ans.yes {
		t.Fatal("quit must answer no")
	}
	_, cmd = next.(RunModel).Update(runDoneMsg{})
	if cmd == nil {
		t.Fatal("runDoneMsg after quit at review should quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("want tea.QuitMsg")
	}
}

func TestPlanView_DiffToggleAndSummaryFooter(t *testing.T) {
	m := PlanModel{
		configPath: "/tmp/pourover.lua",
		plan: plan.Plan{Actions: []plan.Action{
			{Type: plan.ActionFormulaInstall, Name: "git"},
			{Type: plan.ActionTemplateWrite, Name: "/x/.gitconfig"},
			{Type: plan.ActionFormulaRemove, Name: "old"},
		}},
		diffs: []plan.FileDiff{{Target: "/x/.gitconfig", Diff: "--- a\n+++ b\n@@ -1 +1 @@\n-\tname = a\n+\tname = b\n"}},
	}
	view := m.View()
	if !strings.Contains(view, "Plan: 1 to add, 1 to change, 1 to remove.") || !strings.Contains(view, "d diff") {
		t.Fatalf("view = %q", view)
	}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	pm := next.(PlanModel)
	view = pm.View()
	if !strings.Contains(view, "name = b") || strings.Contains(view, "\t") {
		t.Fatalf("diff view = %q (tabs must be expanded)", view)
	}
	// esc leaves the diff view first.
	next, _ = pm.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if pm2, ok := next.(PlanModel); !ok || pm2.showDiff {
		t.Fatalf("esc from diff = %T", next)
	}
	// No file changes: a note, not an empty screen.
	empty := PlanModel{configPath: "/tmp/pourover.lua", showDiff: true}
	if !strings.Contains(empty.View(), "no file or template changes") {
		t.Fatal("want empty diff note")
	}
}

func TestPlanView_HeldBackOnly(t *testing.T) {
	m := PlanModel{configPath: "/tmp/pourover.lua"}
	next, _ := m.Update(planLoadedMsg{
		deferred: []plan.Action{{Type: plan.ActionFormulaRemove, Name: "wget"}},
		notes:    planNoteLines(nil, []plan.Action{{Type: plan.ActionFormulaRemove, Name: "wget"}}),
	})
	view := next.(PlanModel).View()
	if !strings.Contains(view, "No changes. (1 removal held back") || !strings.Contains(view, "remove formula wget") {
		t.Fatalf("view = %q", view)
	}
	if strings.Contains(view, "Plan: ") {
		t.Fatal("no summary line for an empty plan")
	}
}

func TestRollbackReview_ShowsSummaryFooter(t *testing.T) {
	m := NewRollbackRunModel("/tmp/pourover.lua", "g1", newTestHome())
	next, _ := m.Update(applyReviewMsg{res: engine.PlanResult{
		GenerationID: "g1",
		Plan:         plan.Plan{Actions: []plan.Action{{Type: plan.ActionCaskInstall, Name: "firefox"}}},
	}})
	if view := next.(RunModel).View(); !strings.Contains(view, "Plan: 1 to add, 0 to change, 0 to remove.") || !strings.Contains(view, "Roll back to generation g1?") {
		t.Fatalf("view = %q", view)
	}
	m.cancel()
}

func TestUpgradeOptions_PassBeforeAuth(t *testing.T) {
	m := NewRunModel(RunUpgrade, "/tmp/pourover.lua", newTestHome())
	env := newRunEnv(m)
	opts := env.upgradeOptions()
	if opts.BeforeAuth == nil || opts.Progress == nil || opts.Stdout == nil {
		t.Fatalf("opts = %+v, want BeforeAuth/Progress/Stdout set", opts)
	}
	stubSudoCached(t, true)
	opts.BeforeAuth()
	if l := (<-m.events).(progressLineMsg); !strings.Contains(l.line, "authentication required") {
		t.Fatalf("line = %q", l.line)
	}
	m.cancel()
}

func TestFormatDriftLine(t *testing.T) {
	t.Parallel()
	cases := []struct {
		n, held int
		want    string
	}{
		{0, 0, "drift: in sync (0 actions)"},
		{0, 3, "drift: in sync · 3 removals held back (press Apply, then p to include them)"},
		{2, 0, "drift: 2 actions"},
		{2, 1, "drift: 2 actions · 1 removal held back (press Apply, then p to include them)"},
		{1, 0, "drift: 1 action"},
	}
	for _, tc := range cases {
		if got := formatDriftLine(tc.n, tc.held, true); got != tc.want {
			t.Fatalf("formatDriftLine(%d,%d) = %q, want %q", tc.n, tc.held, got, tc.want)
		}
	}
	if renderHomeStatus(formatDriftLine(0, 3, true)) != styleWarning.Render(formatDriftLine(0, 3, true)) {
		t.Fatal("held-back drift should render as a warning")
	}
}

func TestFormatStateLine(t *testing.T) {
	t.Parallel()
	if got := formatStateLine("", nil); got != "generation: none · last apply: never" {
		t.Fatalf("got %q", got)
	}
	at := time.Date(2026, 11, 28, 18, 4, 0, 0, time.UTC)
	ok := &state.HistoryEntry{Timestamp: at.Format(time.RFC3339), Success: true}
	want := "generation: g1 · last apply: " + at.Local().Format("2006-01-02 15:04") + " (ok)"
	if got := formatStateLine("g1", ok); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	failed := &state.HistoryEntry{Timestamp: at.Format(time.RFC3339), Kind: state.HistoryKindUpgrade}
	got := formatStateLine("g1", failed)
	if !strings.Contains(got, "last upgrade: ") || !strings.HasSuffix(got, "(failed)") {
		t.Fatalf("got %q", got)
	}
	if renderStateLine(got) != styleWarning.Render(got) {
		t.Fatal("failed last run should render as a warning")
	}
}

func TestHomeView_ShowsStateLine(t *testing.T) {
	m := newTestHome()
	next, _ := m.Update(summaryMsg{configPath: m.configPath, driftLine: "drift: in sync (0 actions)", doctorLine: "doctor: ok (1 checks)", stateLine: "generation: g1 · last apply: never"})
	if view := next.(HomeModel).View(); !strings.Contains(view, "generation: g1 · last apply: never") {
		t.Fatalf("view = %q", view)
	}
}

func TestLoadStateLine_ReadsCurrentAndHistory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if got := loadStateLine(); got != "generation: none · last apply: never" {
		t.Fatalf("empty state: %q", got)
	}
}

func TestImportAutoPush_RunsAfterImport(t *testing.T) {
	dir := t.TempDir()
	if err := engine.InitConfig(dir, false); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "pourover.lua")
	if _, err := os.Stat(configPath); err != nil {
		t.Fatal(err)
	}
	prev := autoPushFn
	t.Cleanup(func() { autoPushFn = prev })
	var asked string
	autoPushFn = func(p string, _ config.Manifest, _ time.Time) engine.AutoPushResult {
		asked = p
		return engine.AutoPushResult{Attempted: true, Pushed: true}
	}
	if got := importAutoPush(configPath); got != "config synced to git remote" || asked != configPath {
		t.Fatalf("got %q asked %q", got, asked)
	}
	autoPushFn = func(string, config.Manifest, time.Time) engine.AutoPushResult {
		return engine.AutoPushResult{Attempted: true, Warning: "warning: push failed"}
	}
	if got := importAutoPush(configPath); got != "warning: push failed" {
		t.Fatalf("got %q", got)
	}
	autoPushFn = func(string, config.Manifest, time.Time) engine.AutoPushResult { return engine.AutoPushResult{} }
	if got := importAutoPush(configPath); got != "" {
		t.Fatalf("got %q, want nothing when auto-push is off", got)
	}

	m := ImportModel{busy: true}
	next, _ := m.Update(importDoneMsg{pushNote: "config synced to git remote"})
	if s := next.(ImportModel).status; !strings.Contains(s, "config synced to git remote") {
		t.Fatalf("status = %q", s)
	}
}

func TestDoctorView_ScrollsLongChecklist(t *testing.T) {
	var checks []engine.DoctorCheck
	for i := 0; i < 30; i++ {
		checks = append(checks, engine.DoctorCheck{Name: "check" + string(rune('a'+i%26)), OK: true, Detail: "fine"})
	}
	m := DoctorModel{configPath: "/tmp/pourover.lua", report: engine.DoctorReport{Checks: checks}, height: 16}
	view := m.View()
	if !strings.Contains(view, "of 30") {
		t.Fatalf("want a scroll indicator, got %q", view)
	}
	if n := countLines(view); n > 16 {
		t.Fatalf("view is %d rows, want <= 16", n)
	}
	var tm tea.Model = m
	for i := 0; i < 29; i++ {
		tm, _ = tm.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	dm := tm.(DoctorModel)
	if dm.cursor != 29 || !strings.Contains(dm.View(), "> ") {
		t.Fatalf("cursor = %d", dm.cursor)
	}
	if !strings.Contains(dm.View(), "All checks passed.") {
		t.Fatal("summary should stay visible in the footer")
	}
}

func TestDoctorConfigBackup_UseFriendlyErr(t *testing.T) {
	_, readErr := os.ReadFile(filepath.Join(t.TempDir(), "pourover.lua"))
	missing := fmt.Errorf("load config: config file: %w", readErr)

	dm, _ := DoctorModel{loading: true}.Update(doctorLoadedMsg{err: missing})
	if got := dm.(DoctorModel).err; got != missingConfigMsg {
		t.Fatalf("doctor err = %q", got)
	}
	cm, _ := ConfigModel{loading: true}.Update(configStatusMsg{err: missing})
	if got := cm.(ConfigModel).err; got != missingConfigMsg {
		t.Fatalf("config err = %q", got)
	}
	bm, _ := BackupModel{busy: true}.Update(backupDoneMsg{err: errors.New("snapshot:\n  disk full\n")})
	if got := bm.(BackupModel).err; got != "snapshot:; disk full" {
		t.Fatalf("backup err = %q", got)
	}
}

func TestBackupFiles_ListAndRestore(t *testing.T) {
	stateDir := t.TempDir()
	created := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	rec := engine.FileBackupRecord{Target: "/x/.zshrc", Path: filepath.Join(stateDir, "b", ".zshrc"), CreatedAt: created, Size: 2048}

	prevList, prevPreview, prevRestore := listFileBackupsFn, previewFileRestoreFn, restoreFileBackupFn
	t.Cleanup(func() {
		listFileBackupsFn, previewFileRestoreFn, restoreFileBackupFn = prevList, prevPreview, prevRestore
	})
	listFileBackupsFn = func(string, string) ([]engine.FileBackupGroup, error) {
		return []engine.FileBackupGroup{{Target: rec.Target, Backups: []engine.FileBackupRecord{rec}}}, nil
	}
	previewFileRestoreFn = func(b engine.FileBackupRecord) (engine.FileRestorePreview, error) {
		return engine.FileRestorePreview{Backup: b, LiveExists: true, LiveDiffers: true}, nil
	}
	var restored []engine.FileBackupRecord
	restoreFileBackupFn = func(sd string, b engine.FileBackupRecord, _ time.Time) (engine.FileRestoreResult, error) {
		if sd != stateDir {
			t.Errorf("stateDir = %q", sd)
		}
		restored = append(restored, b)
		return engine.FileRestoreResult{Backup: b, LiveBackup: "/state/backups/files/new/.zshrc"}, nil
	}

	m := BackupModel{stateDir: stateDir, tab: backupTabFiles}
	next, _ := m.Update(loadFileBackupsCmd(stateDir)())
	bm := next.(BackupModel)
	view := bm.View()
	if !strings.Contains(view, "[File backups]") || !strings.Contains(view, "/x/.zshrc") || !strings.Contains(view, "2.0 KB") {
		t.Fatalf("view = %q", view)
	}

	next, cmd := bm.Update(tea.KeyMsg{Type: tea.KeyEnter})
	bm = next.(BackupModel)
	if !bm.busy || cmd == nil {
		t.Fatal("enter should preview the restore")
	}
	next, _ = bm.Update(cmd())
	bm = next.(BackupModel)
	if !bm.confirm.Active || !strings.Contains(bm.confirm.Prompt, "backed up first") {
		t.Fatalf("confirm = %+v", bm.confirm)
	}
	if len(restored) != 0 {
		t.Fatal("restored before confirmation")
	}

	// n cancels without restoring.
	next, cmd = bm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if cmd != nil || len(restored) != 0 || next.(BackupModel).pendingRec != nil {
		t.Fatal("n must not restore")
	}

	// Ask again and say yes.
	next, cmd = next.(BackupModel).Update(tea.KeyMsg{Type: tea.KeyEnter})
	next, _ = next.(BackupModel).Update(cmd())
	next, cmd = next.(BackupModel).Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if cmd == nil {
		t.Fatal("y should run the restore")
	}
	next, reload := next.(BackupModel).Update(cmd())
	bm = next.(BackupModel)
	if len(restored) != 1 || restored[0].Path != rec.Path {
		t.Fatalf("restored = %+v", restored)
	}
	if !strings.Contains(bm.status, "Restored /x/.zshrc") || !strings.Contains(bm.status, "previous version backed up") {
		t.Fatalf("status = %q", bm.status)
	}
	if reload == nil {
		t.Fatal("restore should reload the file backups list")
	}
}

func TestBackupFiles_RestoreErrorUsesFriendlyErr(t *testing.T) {
	m := BackupModel{busy: true, tab: backupTabFiles}
	next, _ := m.Update(fileRestoreDoneMsg{err: errors.New("restore /x:\n  permission denied")})
	if got := next.(BackupModel).err; got != "restore /x:; permission denied" {
		t.Fatalf("err = %q", got)
	}
}
