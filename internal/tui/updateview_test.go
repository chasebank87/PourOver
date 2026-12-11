package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chasebank87/PourOver/internal/selfupdate"
)

func TestSelfUpdateView_BusyAndResult(t *testing.T) {
	t.Parallel()

	busy := SelfUpdateModel{busy: true}
	if !strings.Contains(busy.View(), "checking") {
		t.Fatalf("busy View() = %q, want checking state", busy.View())
	}

	done := SelfUpdateModel{
		done: true,
		result: selfupdate.Result{
			Updated:    true,
			CurrentTag: "0.1.0",
			LatestTag:  "0.2.0",
		},
	}
	view := done.View()
	if !strings.Contains(view, "Updated v0.1.0 → v0.2.0") {
		t.Fatalf("View() = %q, want human update text", view)
	}
	if strings.Contains(view, "CurrentTag") || strings.Contains(view, "LatestTag") {
		t.Fatalf("View() = %q, must not show raw field names", view)
	}
}

func TestFormatSelfUpdateResult(t *testing.T) {
	t.Parallel()
	cases := []struct {
		r    selfupdate.Result
		want string
	}{
		{selfupdate.Result{CurrentTag: "1.2.3", LatestTag: "1.2.3"}, "Already up to date (v1.2.3)"},
		{selfupdate.Result{CurrentTag: "1.2.3"}, "Already up to date (v1.2.3)"},
		{selfupdate.Result{Updated: true, CurrentTag: "1.2.2", LatestTag: "v1.2.3"}, "Updated v1.2.2 → v1.2.3"},
	}
	for _, tc := range cases {
		if got := formatSelfUpdateResult(tc.r); !strings.HasPrefix(got, tc.want) {
			t.Fatalf("formatSelfUpdateResult(%+v) = %q, want prefix %q", tc.r, got, tc.want)
		}
	}
	if got := selfUpdateErrText(fmt.Errorf("x: %w", selfupdate.ErrDevBuild)); !strings.Contains(got, "development build") {
		t.Fatalf("dev build text = %q", got)
	}
}

func TestSelfUpdateUpdate_CtrlCQuitsWhileBusy(t *testing.T) {
	m := SelfUpdateModel{busy: true}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil {
		t.Fatal("expected quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("expected tea.QuitMsg")
	}
}

func TestSelfUpdateView_Error(t *testing.T) {
	t.Parallel()

	m := SelfUpdateModel{err: "network down", done: true}
	if !strings.Contains(m.View(), "network down") {
		t.Fatalf("View() = %q, want error text", m.View())
	}
}

func TestSelfUpdateUpdate_DoneMsg(t *testing.T) {
	m := SelfUpdateModel{busy: true}

	next, _ := m.Update(selfUpdateDoneMsg{
		result: selfupdate.Result{Updated: false, CurrentTag: "0.2.0", LatestTag: "0.2.0"},
	})
	sm := next.(SelfUpdateModel)
	if sm.busy || !sm.done {
		t.Fatalf("busy=%v done=%v after done msg", sm.busy, sm.done)
	}
	if sm.result.CurrentTag != "0.2.0" || sm.result.LatestTag != "0.2.0" {
		t.Fatalf("result = %+v", sm.result)
	}
}

func TestSelfUpdateUpdate_DoneMsgError(t *testing.T) {
	m := SelfUpdateModel{busy: true}

	next, _ := m.Update(selfUpdateDoneMsg{err: errors.New("boom")})
	sm := next.(SelfUpdateModel)
	if sm.busy || sm.err != "boom" {
		t.Fatalf("busy=%v err=%q", sm.busy, sm.err)
	}
}

func TestSelfUpdateUpdate_BusyGatesKeys(t *testing.T) {
	m := SelfUpdateModel{busy: true, home: newTestHome()}

	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	sm, ok := next.(SelfUpdateModel)
	if !ok {
		t.Fatalf("got %T, want SelfUpdateModel while busy", next)
	}
	if !sm.busy {
		t.Fatal("busy should remain while downloading")
	}
	if cmd != nil {
		t.Fatal("expected no command while busy")
	}
}

func TestSelfUpdateUpdate_EscReturnsHome(t *testing.T) {
	home := newTestHome()
	m := SelfUpdateModel{home: home, done: true}

	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	hm, ok := next.(HomeModel)
	if !ok {
		t.Fatalf("got %T, want HomeModel", next)
	}
	if hm.configPath != home.configPath {
		t.Fatalf("home configPath = %q, want %q", hm.configPath, home.configPath)
	}
}

func TestSelfUpdateUpdate_QQuits(t *testing.T) {
	m := SelfUpdateModel{done: true}

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if cmd == nil {
		t.Fatal("expected quit command")
	}
	msg := cmd()
	if _, ok := msg.(tea.QuitMsg); !ok {
		t.Fatalf("got %T, want tea.QuitMsg", msg)
	}
}

func TestHomeUpdate_EnterOnSelfUpdateOpensView(t *testing.T) {
	m := newTestHome()
	m.cursor = selfUpdateMenuIndex(m)

	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	sm, ok := next.(SelfUpdateModel)
	if !ok {
		t.Fatalf("got %T, want SelfUpdateModel", next)
	}
	if !sm.busy {
		t.Fatal("expected busy=true when opening self-update view")
	}
	if cmd == nil {
		t.Fatal("expected Init/run command when opening self-update view")
	}
}

func selfUpdateMenuIndex(m HomeModel) int {
	for i, item := range m.items {
		if item.id == menuSelfUpdate {
			return i
		}
	}
	panic("self-update menu item missing")
}

func TestSelfUpdateView_HomebrewIsInformational(t *testing.T) {
	t.Parallel()
	m := SelfUpdateModel{busy: true}
	next, _ := m.Update(selfUpdateDoneMsg{err: fmt.Errorf("x: %w", selfupdate.ErrHomebrewManaged)})
	got := next.(SelfUpdateModel)
	view := got.View()
	if !strings.Contains(view, "brew upgrade pourover") {
		t.Fatalf("View() = %q, want brew upgrade advice", view)
	}
	if strings.Contains(view, "error:") || strings.Contains(view, "retry") {
		t.Fatalf("View() = %q, must not show a Homebrew install as a retryable error", view)
	}
	after, cmd := got.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if cmd != nil || after.(SelfUpdateModel).busy {
		t.Fatal("r must not retry a Homebrew-managed self-update")
	}
}
