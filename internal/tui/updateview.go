package tui

import (
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/selfupdate"
)

// SelfUpdateModel runs engine.SelfUpdate and shows the result.
// While busy, esc waits (the binary may be mid-replace) and ctrl+c quits: the
// new binary is renamed into place atomically, so quitting never leaves a
// half-written executable. esc returns home when idle.
type SelfUpdateModel struct {
	home HomeModel

	busy   bool
	result selfupdate.Result
	err    string
	// note is an informational outcome, such as a Homebrew-managed install
	// that brew updates instead. It is not an error and cannot be retried.
	note string
	done bool

	width  int
	height int
}

// NewSelfUpdateModel constructs a self-update view that starts checking immediately.
func NewSelfUpdateModel(home HomeModel) SelfUpdateModel {
	return SelfUpdateModel{
		home:   home,
		busy:   true,
		width:  home.width,
		height: home.height,
	}
}

type selfUpdateDoneMsg struct {
	result selfupdate.Result
	err    error
}

func (m SelfUpdateModel) Init() tea.Cmd {
	return runSelfUpdateCmd()
}

func runSelfUpdateCmd() tea.Cmd {
	return func() tea.Msg {
		res, err := engine.SelfUpdate(selfupdate.Options{})
		return selfUpdateDoneMsg{result: res, err: err}
	}
}

func (m SelfUpdateModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case selfUpdateDoneMsg:
		m.busy = false
		m.done = true
		if errors.Is(msg.err, selfupdate.ErrHomebrewManaged) {
			m.err = ""
			m.note = homebrewNote
			m.result = selfupdate.Result{}
			return m, nil
		}
		if msg.err != nil {
			m.err = selfUpdateErrText(msg.err)
			m.result = selfupdate.Result{}
			return m, nil
		}
		m.err = ""
		m.result = msg.result
		return m, nil

	case tea.KeyMsg:
		if m.busy {
			if msg.String() == "ctrl+c" {
				return m, tea.Quit
			}
			return m, nil
		}
		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "esc":
			return backHome(m.home, m.width, m.height)
		case "r":
			if m.note != "" {
				return m, nil
			}
			m.busy = true
			m.done = false
			m.err = ""
			m.result = selfupdate.Result{}
			return m, runSelfUpdateCmd()
		}
	}
	return m, nil
}

func (m SelfUpdateModel) View() string {
	var b strings.Builder
	b.WriteString(styleTitle.Render("PourOver"))
	b.WriteString("\n\n")
	b.WriteString(styleSummary.Render("Self-update"))
	b.WriteString("\n\n")

	switch {
	case m.busy:
		b.WriteString(styleMuted.Render("checking for updates…"))
		b.WriteString("\n")
	case m.note != "":
		b.WriteString(styleSummary.Render(m.note))
		b.WriteString("\n")
	case m.err != "":
		b.WriteString(styleFail.Render("error: " + m.err))
		b.WriteString("\n")
	case m.done:
		b.WriteString(styleSummary.Render(formatSelfUpdateResult(m.result)))
		b.WriteString("\n")
	default:
		b.WriteString(styleMuted.Render("ready"))
		b.WriteString("\n")
	}

	b.WriteString("\n")
	switch {
	case m.busy:
		b.WriteString(styleMuted.Render("updating… · ctrl+c quit"))
	case m.note != "":
		b.WriteString(styleMuted.Render("esc back · q quit"))
	default:
		b.WriteString(styleMuted.Render("r retry · esc back · q quit"))
	}
	b.WriteString("\n")
	return b.String()
}

func formatSelfUpdateResult(r selfupdate.Result) string {
	if r.Updated {
		return fmt.Sprintf("Updated %s → %s (takes effect the next time pourover starts)", vtag(r.CurrentTag), vtag(r.LatestTag))
	}
	tag := r.LatestTag
	if tag == "" {
		tag = r.CurrentTag
	}
	if tag == "" {
		return "Already up to date"
	}
	return fmt.Sprintf("Already up to date (%s)", vtag(tag))
}

// vtag renders a version tag with a single leading "v".
func vtag(tag string) string {
	if tag == "" {
		return "unknown"
	}
	return "v" + strings.TrimPrefix(tag, "v")
}

// homebrewNote is shown instead of an update when Homebrew owns the binary.
const homebrewNote = "pourover was installed with Homebrew. Update it with: " + selfupdate.HomebrewUpgradeHint

func selfUpdateErrText(err error) string {
	if errors.Is(err, selfupdate.ErrHomebrewManaged) {
		return homebrewNote
	}
	if errors.Is(err, selfupdate.ErrDevBuild) {
		return "this is a development build; run `pourover self-update --force` to replace it with the latest release"
	}
	return oneLine(err.Error(), 200)
}
