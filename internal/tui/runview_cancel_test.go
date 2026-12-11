package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/selfupdate"
)

func TestRunUpdate_CtrlCCancelsThenQuits(t *testing.T) {
	m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())

	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	rm := next.(RunModel)
	if cmd != nil {
		if _, ok := cmd().(tea.QuitMsg); ok {
			t.Fatal("first ctrl+c must cancel, not quit")
		}
	}
	if !rm.cancelling {
		t.Fatal("expected cancelling after first ctrl+c")
	}
	if rm.ctx.Err() == nil {
		t.Fatal("first ctrl+c must cancel the run context")
	}
	view := rm.View()
	if !strings.Contains(view, "cancelling…") || strings.Contains(view, "not implemented") {
		t.Fatalf("View() = %q, want cancelling state", view)
	}

	_, cmd = rm.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil {
		t.Fatal("second ctrl+c must quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("second ctrl+c: want tea.QuitMsg")
	}
}

func TestRunUpdate_CancelledDoneShowsPartialSummary(t *testing.T) {
	m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	rm := next.(RunModel)

	summary := formatApplySummary(engine.ApplyResult{Formulae: 2})
	next, _ = rm.Update(runDoneMsg{summary: summary, err: fmt.Errorf("apply formulae: %w", context.Canceled)})
	rm = next.(RunModel)
	if !rm.done || !rm.cancelled || rm.cancelling {
		t.Fatalf("done=%v cancelled=%v cancelling=%v", rm.done, rm.cancelled, rm.cancelling)
	}
	if rm.err != "" {
		t.Fatalf("err = %q, cancellation is not an error", rm.err)
	}
	view := rm.View()
	if !strings.Contains(view, "Cancelled") || !strings.Contains(view, summary) {
		t.Fatalf("View() = %q, want cancelled + partial summary", view)
	}
}

func TestRunUpdate_CtrlCDuringConfirmAnswersNo(t *testing.T) {
	m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())
	result := make(chan bool, 1)
	go func() { result <- m.confirmer.Confirm("uninstall foo?") }()

	needed := waitConfirmCmd(m.confirmer)().(confirmNeededMsg)
	next, _ := m.Update(needed)
	next, _ = next.(RunModel).Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	rm := next.(RunModel)
	if rm.confirm.Active {
		t.Fatal("confirm should close on cancel")
	}
	select {
	case yes := <-result:
		if yes {
			t.Fatal("cancelled confirm must answer no")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Confirm still blocked after cancel")
	}
}

func TestRunUpdate_ConfirmAnswerArmsOnlyConfirmReader(t *testing.T) {
	c := NewAsyncConfirmer()
	m := RunModel{kind: RunApply, confirmer: c, events: make(chan tea.Msg, 1)}
	go c.Confirm("remove?")
	next, _ := m.Update(waitConfirmCmd(c)().(confirmNeededMsg))

	_, cmd := next.(RunModel).Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if cmd == nil {
		t.Fatal("expected the confirm reader to be re-armed")
	}
	c.Close()
	// A tea.Batch would return a BatchMsg (and spawn a second events reader).
	if msg := cmd(); msg != nil {
		t.Fatalf("cmd() = %T, want a single confirm reader that returns nil once closed", msg)
	}
}

func TestRunView_ConfirmStaysVisibleWithLongLog(t *testing.T) {
	t.Parallel()
	m := RunModel{kind: RunApply, configPath: "/tmp/pourover.lua", phase: "removes", width: 80, height: 20}
	for i := 0; i < 150; i++ {
		m.lines = append(m.lines, fmt.Sprintf("line %03d", i))
	}
	m.confirm = ConfirmModel{Prompt: "Uninstall undeclared packages: foo?", Active: true}
	view := m.View()
	if !strings.Contains(view, "Uninstall undeclared packages: foo?") {
		t.Fatalf("confirm prompt missing:\n%s", view)
	}
	if n := countLines(view); n > m.height {
		t.Fatalf("view is %d rows, terminal is %d:\n%s", n, m.height, view)
	}
	if !strings.Contains(view, "line 149") || strings.Contains(view, "line 000") {
		t.Fatalf("log should follow the tail:\n%s", view)
	}
}

func TestRunUpdate_ScrollLog(t *testing.T) {
	m := RunModel{kind: RunApply, phase: "x", width: 80, height: 20}
	for i := 0; i < 100; i++ {
		m.lines = append(m.lines, fmt.Sprintf("line %03d", i))
	}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	rm := next.(RunModel)
	if !rm.logScrolled || rm.logTop != 0 {
		t.Fatalf("g: scrolled=%v top=%d", rm.logScrolled, rm.logTop)
	}
	if !strings.Contains(rm.View(), "line 000") {
		t.Fatal("g should show the first line")
	}
	// New lines while scrolled up do not move the view.
	next, _ = rm.Update(progressLineMsg{line: "line 100"})
	rm = next.(RunModel)
	if rm.logTop != 0 {
		t.Fatalf("top moved to %d while scrolled", rm.logTop)
	}
	next, _ = rm.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	if next.(RunModel).logTop == 0 {
		t.Fatal("pgdown should scroll")
	}
	next, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	rm = next.(RunModel)
	if rm.logScrolled {
		t.Fatal("G should resume following the tail")
	}
	if !strings.Contains(rm.View(), "line 100") {
		t.Fatal("G should show the last line")
	}
}

type fakeTerm struct {
	mu                 sync.Mutex
	released, restored int
}

func (f *fakeTerm) ReleaseTerminal() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released++
	return nil
}

func (f *fakeTerm) RestoreTerminal() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restored++
	return nil
}

func (f *fakeTerm) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.released, f.restored
}

func stubSudoCached(t *testing.T, cached bool) {
	t.Helper()
	prev := sudoCached
	sudoCached = func(context.Context) bool { return cached }
	t.Cleanup(func() { sudoCached = prev })
}

func TestSudoHandoff_ReleasesUntilNextEngineEvent(t *testing.T) {
	stubSudoCached(t, false)
	ft := &fakeTerm{}
	home := newTestHome()
	home.term = newTerminal(ft)
	home.term.out = io.Discard
	m := NewRunModel(RunApply, "/tmp/pourover.lua", home)
	env := newRunEnv(m)

	env.beforeAuth()
	if rel, res := ft.counts(); rel != 1 || res != 0 {
		t.Fatalf("after BeforeAuth: released=%d restored=%d, want 1/0", rel, res)
	}
	if !home.term.isReleased() {
		t.Fatal("terminal should stay released while sudo prompts")
	}
	// The hint line was queued before the handoff.
	if msg := (<-m.events).(progressLineMsg); !strings.Contains(msg.line, "authentication required") {
		t.Fatalf("first event = %q", msg.line)
	}

	// The next engine event (sudo returned) restores the TUI exactly once.
	env.line("installing firefox")
	env.send(phaseMsg{phase: "casks"})
	if rel, res := ft.counts(); rel != 1 || res != 1 {
		t.Fatalf("after next event: released=%d restored=%d, want 1/1", rel, res)
	}
	if home.term.isReleased() {
		t.Fatal("terminal should be restored")
	}
}

func TestSudoHandoff_SkipsWhenSudoCached(t *testing.T) {
	stubSudoCached(t, true)
	ft := &fakeTerm{}
	home := newTestHome()
	home.term = newTerminal(ft)
	env := newRunEnv(NewRunModel(RunApply, "/tmp/pourover.lua", home))
	env.beforeAuth()
	if rel, _ := ft.counts(); rel != 0 {
		t.Fatalf("released %d times with cached sudo", rel)
	}
}

func TestSudoHandoff_ConfirmRestoresTerminal(t *testing.T) {
	stubSudoCached(t, false)
	ft := &fakeTerm{}
	home := newTestHome()
	home.term = newTerminal(ft)
	home.term.out = io.Discard
	m := NewRunModel(RunApply, "/tmp/pourover.lua", home)
	newRunEnv(m).beforeAuth()

	go m.confirmer.Confirm("remove?")
	waitConfirmCmd(m.confirmer)()
	if _, res := ft.counts(); res != 1 {
		t.Fatalf("restored=%d, want the TUI back before a confirm prompt", res)
	}
	m.cancel()
}

func TestRunEngine_ClosesChannelsWhenDone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	m := NewRunModel(RunApply, filepath.Join(home, "missing", "pourover.lua"), newTestHome())

	finished := make(chan struct{})
	go func() {
		runEngine(m)
		close(finished)
	}()
	var done *runDoneMsg
	for msg := range m.events {
		if d, ok := msg.(runDoneMsg); ok {
			done = &d
		}
	}
	<-finished
	if done == nil || done.err == nil {
		t.Fatalf("done = %+v, want an error for the missing config", done)
	}
	if got := friendlyErr(done.err); got != missingConfigMsg {
		t.Fatalf("friendlyErr = %q, want missing config", got)
	}
	if msg := waitConfirmCmd(m.confirmer)(); msg != nil {
		t.Fatalf("confirm reader got %T after done, want nil (closed)", msg)
	}
	if msg := waitRunEventCmd(m.events)(); msg != nil {
		t.Fatalf("event reader got %T after done, want nil (closed)", msg)
	}
	// The run lock was released.
	lk, err := engine.AcquireRunLock("")
	if err != nil {
		t.Fatalf("lock still held: %v", err)
	}
	lk.Release()
}

func stubTUIHomebrewManaged(t *testing.T, managed bool) {
	t.Helper()
	prev := homebrewManagedFn
	homebrewManagedFn = func() bool { return managed }
	t.Cleanup(func() { homebrewManagedFn = prev })
}

func TestUpgradeSelfUpdateLines_HomebrewSkipped(t *testing.T) {
	prev := selfUpdateFn
	t.Cleanup(func() { selfUpdateFn = prev })
	stubTUIHomebrewManaged(t, true)
	selfUpdateFn = func(selfupdate.Options) (selfupdate.Result, error) {
		t.Fatal("self-update must not run for a Homebrew install")
		return selfupdate.Result{}, nil
	}
	lines := upgradeSelfUpdateLines("1.2.3", io.Discard)
	if len(lines) != 1 || !strings.Contains(lines[0], "Homebrew manages pourover") || !strings.Contains(lines[0], "brew upgrade pourover") {
		t.Fatalf("homebrew: %v", lines)
	}
}

func TestSelfUpdateErrText_Homebrew(t *testing.T) {
	got := selfUpdateErrText(fmt.Errorf("wrapped: %w", selfupdate.ErrHomebrewManaged))
	if !strings.Contains(got, "installed with Homebrew") || !strings.Contains(got, "brew upgrade pourover") {
		t.Fatalf("err text = %q", got)
	}
}

func TestUpgradeSelfUpdateLines(t *testing.T) {
	prev := selfUpdateFn
	t.Cleanup(func() { selfUpdateFn = prev })
	stubTUIHomebrewManaged(t, false)
	calls := 0

	selfUpdateFn = func(selfupdate.Options) (selfupdate.Result, error) {
		calls++
		return selfupdate.Result{}, errors.New("offline")
	}
	if lines := upgradeSelfUpdateLines("dev", io.Discard); len(lines) != 1 || !strings.Contains(lines[0], "development build") || calls != 0 {
		t.Fatalf("dev build: lines=%v calls=%d", lines, calls)
	}
	lines := upgradeSelfUpdateLines("1.2.3", io.Discard)
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "warning: self-update failed: offline") || calls != 1 {
		t.Fatalf("failure should be a warning: %v", lines)
	}
	selfUpdateFn = func(o selfupdate.Options) (selfupdate.Result, error) {
		return selfupdate.Result{Updated: true, CurrentTag: o.Current, LatestTag: "1.2.4"}, nil
	}
	lines = upgradeSelfUpdateLines("1.2.3", io.Discard)
	if len(lines) != 1 || !strings.Contains(lines[0], "1.2.4 takes effect on the next run") {
		t.Fatalf("updated: %v", lines)
	}
	selfUpdateFn = func(o selfupdate.Options) (selfupdate.Result, error) {
		return selfupdate.Result{CurrentTag: o.Current, LatestTag: o.Current}, nil
	}
	if lines := upgradeSelfUpdateLines("1.2.3", io.Discard); len(lines) != 0 {
		t.Fatalf("up to date: %v", lines)
	}
}

func TestRunEnv_AutoPushLogsResult(t *testing.T) {
	prev := autoPushFn
	t.Cleanup(func() { autoPushFn = prev })
	var gotPath string
	autoPushFn = func(configPath string, _ config.Manifest, _ time.Time) engine.AutoPushResult {
		gotPath = configPath
		return engine.AutoPushResult{Attempted: true, Pushed: true}
	}
	m := NewRunModel(RunApply, "/cfg/pourover.lua", newTestHome())
	env := newRunEnv(m)
	env.autoPush(config.Manifest{})
	if gotPath != "/cfg/pourover.lua" {
		t.Fatalf("auto-push config path = %q", gotPath)
	}
	if msg := (<-m.events).(progressLineMsg); msg.line != "config synced to git remote" {
		t.Fatalf("line = %q", msg.line)
	}

	autoPushFn = func(string, config.Manifest, time.Time) engine.AutoPushResult {
		return engine.AutoPushResult{Attempted: true, Warning: "warning: config git auto-push failed: boom"}
	}
	env.autoPush(config.Manifest{})
	if msg := (<-m.events).(progressLineMsg); !strings.Contains(msg.line, "auto-push failed") {
		t.Fatalf("line = %q", msg.line)
	}
}

func TestPlanNoteLines(t *testing.T) {
	t.Parallel()
	lines := planNoteLines(
		[]config.Warning{{Path: "policy.x", Message: "unknown key"}},
		[]plan.Action{{Type: plan.ActionFormulaRemove, Name: "wget"}},
	)
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "warning: ") {
		t.Fatalf("lines = %v", lines)
	}
	if !strings.Contains(lines[1], "Held back (1;") || !strings.Contains(lines[1], "--prune") || !strings.Contains(lines[2], "remove formula wget") {
		t.Fatalf("deferred lines = %v", lines[1:])
	}
}
