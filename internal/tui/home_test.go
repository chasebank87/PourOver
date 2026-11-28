package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestFriendlyErr_ConfigMissing(t *testing.T) {
	t.Parallel()

	_, readErr := os.ReadFile(filepath.Join(t.TempDir(), "pourover.lua"))
	cases := []error{
		fmt.Errorf("load config: config file: %w", readErr),
		errors.New("config not found at ~/.pourover/pourover.lua (run `pourover init` first)"),
	}
	for _, err := range cases {
		got := friendlyErr(err)
		if got != "config missing — run pourover init" {
			t.Fatalf("friendlyErr(%q) = %q, want config missing message", err, got)
		}
	}
}

func TestFriendlyErr_BrewNotFoundNotMislabelled(t *testing.T) {
	t.Parallel()

	err := errors.New(`discover brew: exec: "brew": executable file not found in $PATH`)
	got := friendlyErr(err)
	if strings.Contains(got, "config missing") {
		t.Fatalf("friendlyErr(%q) = %q, must not claim missing config", err, got)
	}
	if !strings.Contains(got, "brew") && !strings.Contains(got, "discover brew") {
		t.Fatalf("friendlyErr(%q) = %q, want brew/discover context preserved", err, got)
	}
}

func TestFriendlyErr_SyntaxAndValidationErrorsShown(t *testing.T) {
	t.Parallel()

	_, missingSource := os.ReadFile(filepath.Join(t.TempDir(), "nvim", "init.vim"))
	cases := []struct {
		err  error
		want string
	}{
		// Lua syntax error: used to be mislabelled because of the "load config:" prefix.
		{errors.New("load config: pourover.lua:3: syntax error near 'x'"), "pourover.lua:3: syntax error near 'x'"},
		// Validation errors joined over several lines become one trimmed line.
		{errors.New("load config: invalid config:\n  packages.formulae[0]: empty name\n"), "invalid config:; packages.formulae[0]: empty name"},
		// A missing file that is not the Lua config is not "config missing".
		{fmt.Errorf("build generation: %w", missingSource), "build generation"},
	}
	for _, tc := range cases {
		got := friendlyErr(tc.err)
		if got == missingConfigMsg {
			t.Fatalf("friendlyErr(%q) = config missing, want the real error", tc.err)
		}
		if !strings.Contains(got, tc.want) || strings.Contains(got, "\n") {
			t.Fatalf("friendlyErr(%q) = %q, want one line containing %q", tc.err, got, tc.want)
		}
	}
	long := friendlyErr(errors.New(strings.Repeat("é", 500)))
	if r := []rune(long); len(r) != 201 || !strings.HasSuffix(long, "…") {
		t.Fatalf("long error not truncated by runes: %d runes", len(r))
	}
}

func TestNewHomeModel_UsesConfigFlagPath(t *testing.T) {
	var asked []string
	prev := homeSummaryFn
	homeSummaryFn = func(configPath string) summaryMsg {
		asked = append(asked, configPath)
		return summaryMsg{configPath: configPath, driftLine: "drift: in sync (0 actions)", doctorLine: "doctor: ok (1 checks)"}
	}
	t.Cleanup(func() { homeSummaryFn = prev })

	m := NewHomeModel("/custom/dir/pourover.lua")
	if m.configPath != "/custom/dir/pourover.lua" {
		t.Fatalf("configPath = %q", m.configPath)
	}
	msg := m.Init()()
	if len(asked) != 1 || asked[0] != "/custom/dir/pourover.lua" {
		t.Fatalf("summary loaded for %v, want the --config path", asked)
	}
	next, _ := m.Update(msg)
	hm := next.(HomeModel)
	if hm.configPath != "/custom/dir/pourover.lua" || !strings.Contains(hm.driftLine, "in sync") {
		t.Fatalf("home after summary = %+v", hm)
	}

	// Sub-views inherit the path.
	hm.cursor = 0
	pv, _ := hm.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if pm := pv.(PlanModel); pm.configPath != "/custom/dir/pourover.lua" {
		t.Fatalf("plan configPath = %q", pm.configPath)
	}
}

func TestHomeUpdate_RRefreshesAndDropsStaleSummary(t *testing.T) {
	m := newTestHome()
	m.driftLine = "drift: 2 action(s)"

	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	hm := next.(HomeModel)
	if cmd == nil || hm.driftLine != driftLoading || hm.doctorLine != doctorLoading {
		t.Fatalf("r: drift=%q doctor=%q cmd=%v", hm.driftLine, hm.doctorLine, cmd != nil)
	}
	if hm.seq != m.seq+1 {
		t.Fatalf("seq = %d, want %d", hm.seq, m.seq+1)
	}

	// A summary from before the refresh is ignored...
	next, _ = hm.Update(summaryMsg{seq: m.seq, configPath: hm.configPath, driftLine: "drift: stale"})
	if got := next.(HomeModel).driftLine; got != driftLoading {
		t.Fatalf("stale summary applied: %q", got)
	}
	// ...the current one is applied, with config warnings.
	next, _ = hm.Update(summaryMsg{seq: hm.seq, configPath: hm.configPath, driftLine: "drift: in sync (0 actions)", doctorLine: "doctor: ok (3 checks)",
		warnings: []string{"policy.uninstal_mode: unknown key (did you mean uninstall_mode?)"}})
	hm = next.(HomeModel)
	view := hm.View()
	if !strings.Contains(view, "in sync") || !strings.Contains(view, "config warnings: 1") || !strings.Contains(view, "uninstal_mode") {
		t.Fatalf("View() = %q, want summary and warnings", view)
	}
}

func TestHomeView_WarningsCapped(t *testing.T) {
	t.Parallel()
	m := newTestHome()
	m.warnings = []string{"a: x", "b: x", "c: x", "d: x", "e: x"}
	view := m.View()
	if !strings.Contains(view, "…and 2 more") || strings.Contains(view, "d: x") {
		t.Fatalf("View() = %q, want 3 warnings + overflow note", view)
	}
}

func TestBackHome_RefreshesSummary(t *testing.T) {
	home := newTestHome() // driftLine "drift: 0 actions" — pretend it was stuck loading
	home.driftLine = driftLoading
	pm := PlanModel{configPath: home.configPath, home: home, width: 100, height: 40}

	next, cmd := pm.Update(tea.KeyMsg{Type: tea.KeyEsc})
	hm, ok := next.(HomeModel)
	if !ok {
		t.Fatalf("got %T, want HomeModel", next)
	}
	if cmd == nil {
		t.Fatal("esc to home must reload drift/doctor")
	}
	if hm.seq != home.seq+1 || hm.width != 100 || hm.height != 40 {
		t.Fatalf("home seq=%d size=%dx%d", hm.seq, hm.width, hm.height)
	}
}

func TestHomeUpdate_DownMovesSelection(t *testing.T) {
	m := newTestHome()
	if m.cursor != 0 {
		t.Fatalf("cursor = %d, want 0", m.cursor)
	}

	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
	hm, ok := next.(HomeModel)
	if !ok {
		t.Fatalf("got %T, want HomeModel", next)
	}
	if hm.cursor != 1 {
		t.Fatalf("cursor = %d, want 1", hm.cursor)
	}
}

func TestHomeUpdate_UpMovesSelection(t *testing.T) {
	m := newTestHome()
	m.cursor = 2

	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyUp})
	hm, ok := next.(HomeModel)
	if !ok {
		t.Fatalf("got %T, want HomeModel", next)
	}
	if hm.cursor != 1 {
		t.Fatalf("cursor = %d, want 1", hm.cursor)
	}
}

func TestHomeUpdate_JKNavigate(t *testing.T) {
	m := newTestHome()

	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	hm := next.(HomeModel)
	if hm.cursor != 1 {
		t.Fatalf("j: cursor = %d, want 1", hm.cursor)
	}

	next, _ = hm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	hm = next.(HomeModel)
	if hm.cursor != 0 {
		t.Fatalf("k: cursor = %d, want 0", hm.cursor)
	}
}

func TestHomeUpdate_EnterOnQuitQuits(t *testing.T) {
	m := newTestHome()
	m.cursor = quitMenuIndex(m)

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected quit command")
	}
	msg := cmd()
	if _, ok := msg.(tea.QuitMsg); !ok {
		t.Fatalf("got %T, want tea.QuitMsg", msg)
	}
}

func TestHomeUpdate_QQuits(t *testing.T) {
	m := newTestHome()

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if cmd == nil {
		t.Fatal("expected quit command")
	}
	msg := cmd()
	if _, ok := msg.(tea.QuitMsg); !ok {
		t.Fatalf("got %T, want tea.QuitMsg", msg)
	}
}

func newTestHome() HomeModel {
	return HomeModel{
		items:      defaultMenuItems(),
		configPath: "/tmp/pourover.lua",
		driftLine:  "drift: 0 actions",
		doctorLine: "doctor: not checked",
	}
}

func quitMenuIndex(m HomeModel) int {
	for i, item := range m.items {
		if item.id == menuQuit {
			return i
		}
	}
	panic("quit menu item missing")
}
