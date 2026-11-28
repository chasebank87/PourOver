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
	pexec "github.com/chasebank87/PourOver/internal/exec"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/state"
)

// q at the review quits only after the decline cleanup removed the
// generation the plan stored, showing "cancelling…" meanwhile.
func TestApplyReview_QuitWaitsForDeclineCleanup(t *testing.T) {
	for _, key := range []tea.KeyMsg{keyRune('q'), {Type: tea.KeyCtrlC}} {
		stateDir := t.TempDir()
		var applied []engine.PlanResult
		stubApplyFlow(t, reviewPlan(), &applied)
		var genID string
		applyPlanForFn = func(*runEnv, string) (engine.PlanResult, error) {
			g := buildStoredGeneration(t, stateDir, time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
			genID = g.ID
			res := reviewPlan()
			res.GenerationID = g.ID
			return res, nil
		}
		m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())
		go runApplyFlow(newRunEnv(m), stateDir)
		rm := waitReview(t, m)

		next, cmd := rm.Update(key)
		if cmd != nil {
			t.Fatalf("%s at review quit before the decline cleanup", key)
		}
		if v := next.View(); !strings.Contains(v, "cancelling…") {
			t.Fatalf("view while waiting:\n%s", v)
		}
		_, done := drainUntilDone(t, m.events)
		if _, err := os.Stat(generation.Dir(stateDir, genID)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("declined generation not discarded before done: %v", err)
		}
		_, cmd = next.Update(done)
		if cmd == nil {
			t.Fatal("no quit after the decline cleanup")
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatal("want tea.QuitMsg")
		}
		if len(applied) != 0 {
			t.Fatalf("applied = %+v", applied)
		}
	}
}

// Declining a rollback opened from History → Generations returns there.
func TestRollbackDeclineFromHistoryReturnsToGenerations(t *testing.T) {
	h := HistoryModel{
		stateDir:   t.TempDir(),
		configPath: "/tmp/pourover.lua",
		home:       newTestHome(),
		tab:        historyTabGenerations,
		gens:       []engine.GenerationInfo{{ID: "g-new", Current: true}, {ID: "g-old"}},
		genCur:     1,
		width:      80,
		height:     30,
	}
	next, _ := h.Update(keyRune('R'))
	rm, ok := next.(RunModel)
	if !ok {
		t.Fatalf("R opened %T", next)
	}
	defer rm.cancel()
	res := rollbackResult()
	res.GenerationID = "g-old"
	next, _ = rm.Update(applyReviewMsg{res: res})
	next, _ = next.(RunModel).Update(keyRune('n'))
	if !strings.Contains(next.View(), "returning…") {
		t.Fatalf("view after n:\n%s", next.View())
	}
	back, cmd := next.Update(runDoneMsg{})
	hm, ok := back.(HistoryModel)
	if !ok {
		t.Fatalf("decline returned to %T, want HistoryModel", back)
	}
	if hm.tab != historyTabGenerations || hm.genCur != 1 || !hm.loading || cmd == nil {
		t.Fatalf("tab=%v genCur=%d loading=%v cmd=%v", hm.tab, hm.genCur, hm.loading, cmd != nil)
	}
}

// A confirmed rollback with no actions says the generation was re-activated.
func TestRollbackFlow_ZeroActionsSaysReactivated(t *testing.T) {
	var applied []engine.PlanResult
	var kinds []state.HistoryKind
	res := rollbackResult()
	res.Plan = plan.Plan{}
	stubRollbackFlow(t, res, &applied, &kinds)
	applyPlanFn = func(_ *runEnv, got engine.PlanResult, _ string, kind state.HistoryKind) (engine.ApplyResult, error) {
		applied = append(applied, got)
		return engine.ApplyResult{}, nil
	}
	m := NewRollbackRunModel("/tmp/pourover.lua", res.GenerationID, newTestHome())
	go runRollbackFlow(newRunEnv(m), t.TempDir())
	rm := waitReview(t, m)
	_, _ = rm.Update(keyRune('y'))
	_, done := drainUntilDone(t, m.events)
	want := "Re-activated generation " + res.GenerationID + " (no file or package changes)."
	if done.err != nil || done.summary != want || len(applied) != 1 {
		t.Fatalf("done = %+v applied=%d, want summary %q", done, len(applied), want)
	}
}

// A saved "no" (e.g. from the CLI) does not hide p; a TUI opt-in overrides
// it and is recorded in lock.json.
func TestApplyFlow_OptInOverridesSavedDecline(t *testing.T) {
	stateDir := t.TempDir()
	res := reviewPlan()
	res.RemovalsDeclined = true
	key := engine.DeferredRemovesKey(res.DeferredRemoves)
	if err := state.WriteJSONAtomic(paths.LockFile(stateDir), state.Lock{AppliedAt: "2026-01-01T00:00:00Z", RemovalsDeclinedSet: key}); err != nil {
		t.Fatal(err)
	}
	var applied []engine.PlanResult
	stubApplyFlow(t, res, &applied)
	m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())
	go runApplyFlow(newRunEnv(m), stateDir)
	rm := waitReview(t, m)
	if !strings.Contains(rm.View(), "p include removals") {
		t.Fatalf("p not offered after a saved no:\n%s", rm.View())
	}
	next, _ := rm.Update(keyRune('p'))
	_, _ = next.(RunModel).Update(keyRune('y'))
	if _, done := drainUntilDone(t, m.events); done.err != nil {
		t.Fatal(done.err)
	}
	if len(applied) != 1 || len(applied[0].Plan.Actions) != 3 {
		t.Fatalf("applied = %+v", applied)
	}
	lk, err := state.LoadLock(stateDir)
	if err != nil || !lk.RemovalsConfirmed || lk.RemovalsDeclinedSet != "" {
		t.Fatalf("lock = %+v err=%v, want confirmed and no saved decline", lk, err)
	}
}

func TestPluralCounts(t *testing.T) {
	if got := formatDriftLine(1, 1, true); got != "drift: 1 action · 1 removal held back (press Apply, then p to include them)" {
		t.Fatalf("drift = %q", got)
	}
	if got := heldBackSummary(1); !strings.HasPrefix(got, "1 removal held back") {
		t.Fatalf("held back = %q", got)
	}
	if got := formatHistorySummary(state.HistoryEntry{Success: true, ActionCount: 1}); !strings.HasSuffix(got, " 1 action") {
		t.Fatalf("history = %q", got)
	}
	m := HistoryModel{gens: []engine.GenerationInfo{{ID: "g1", Formulae: 1, Casks: 1, Taps: 1, Files: 1}}, height: 20}
	if got := m.renderGenerations(10); !strings.Contains(got, "1 formula, 1 cask, 1 tap, 0 mas, 1 file") {
		t.Fatalf("generations = %q", got)
	}
	if got := formatImportResult(engine.ImportResult{PackagesDone: true, Taps: []string{"a/b"}, FilesDone: true, Links: make([]config.FileLink, 1)}); !strings.Contains(got, "1 tap, 0 formulae, 0 casks, 0 mas apps") || !strings.Contains(got, "files: 1 link") || strings.Contains(got, "(s)") {
		t.Fatalf("import = %q", got)
	}
	if got := renderHomeWarnings([]string{"w"}); !strings.Contains(got, "1 config warning:") {
		t.Fatalf("warnings = %q", got)
	}
	if got := renderHomeStatus("drift: 1 action"); got != styleWarning.Render("drift: 1 action") {
		t.Fatalf("drift style = %q", got)
	}
}

func TestBackupAndDoctorPathsUseTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	live := filepath.Join(home, "Library", "x", "backups", "files", "s", ".zshrc")
	r := engine.FileRestoreResult{Backup: engine.FileBackupRecord{Target: filepath.Join(home, ".zshrc")}, LiveBackup: live}
	if got := formatFileRestoreResult(r); got != "Restored ~/.zshrc (previous version backed up to ~/Library/x/backups/files/s/.zshrc)" {
		t.Fatalf("restore result = %q", got)
	}
	if got := formatBackupResult(engine.BackupResult{LocalSnapshot: filepath.Join(home, "snap"), MirroredTo: filepath.Join(home, "icloud")}); got != "Snapshot: ~/snap\nMirrored to: ~/icloud" {
		t.Fatalf("backup result = %q", got)
	}
	line := pexec.BackupProgressPrefix + filepath.Join(home, ".zshrc") + " -> " + live
	if got := displayBackupLine(line); got != "backed up ~/.zshrc -> ~/Library/x/backups/files/s/.zshrc" {
		t.Fatalf("backup line = %q", got)
	}
	if got := displayBackupLine("installed wget"); got != "installed wget" {
		t.Fatalf("other line changed: %q", got)
	}

	d := DoctorModel{report: engine.DoctorReport{Checks: []engine.DoctorCheck{
		{Name: "state", OK: false, Detail: home + "/Library/state is not a directory"},
		{Name: "config", OK: true, Detail: home + "x/pourover.lua"},
	}}}
	lines := strings.Join(d.bodyLines(), "\n")
	if !strings.Contains(lines, "state: ~/Library/state is not a directory") || !strings.Contains(lines, home+"x/pourover.lua") {
		t.Fatalf("doctor lines:\n%s", lines)
	}
	if got := tildeHome("at " + home + ": /a" + home + "/b " + home); got != "at ~: /a"+home+"/b ~" {
		t.Fatalf("tildeHome = %q", got)
	}
}

func TestBackupsRestoreLines_SkipsHintForUnrestorable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	prev := copyTreeSupportedFn
	t.Cleanup(func() { copyTreeSupportedFn = prev })
	copyTreeSupportedFn = func(p string) error {
		if strings.HasSuffix(p, "sock") {
			return errors.New("socket not supported")
		}
		return nil
	}
	sock := pexec.FileBackup{Target: filepath.Join(home, "sock"), Path: filepath.Join(home, "b", "sock")}
	file := pexec.FileBackup{Target: filepath.Join(home, ".zshrc"), Path: filepath.Join(home, "b", ".zshrc")}
	got := backupsRestoreLines([]pexec.FileBackup{sock})
	if len(got) != 1 || !strings.Contains(got[0], "~/sock cannot be restored") || strings.Contains(got[0], backupsRestoreHint) {
		t.Fatalf("socket only = %q", got)
	}
	got = backupsRestoreLines([]pexec.FileBackup{sock, file})
	if len(got) != 2 || got[1] != backupsRestoreHint {
		t.Fatalf("mixed = %q", got)
	}
	if got := backupsRestoreLines(nil); len(got) != 0 {
		t.Fatalf("none = %q", got)
	}
}
