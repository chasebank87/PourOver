package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/paths"
)

// UnmanageModel lists files.links and removes selected targets from management.
type UnmanageModel struct {
	configPath string
	home       HomeModel

	links  []config.FileLink
	sel    []bool
	cursor int
	top    int
	busy   bool
	status string
	err    string
	width  int
	height int
}

// NewUnmanageModel constructs the unmanage view.
func NewUnmanageModel(configPath string, home HomeModel) UnmanageModel {
	return UnmanageModel{configPath: configPath, home: home, width: home.width, height: home.height}
}

type unmanageLoadMsg struct {
	links []config.FileLink
	err   error
}

type unmanageDoneMsg struct {
	result engine.UnmanageFilesResult
	err    error
}

func (m UnmanageModel) Init() tea.Cmd {
	return loadUnmanageLinks(m.configPath)
}

func loadUnmanageLinks(configPath string) tea.Cmd {
	return func() tea.Msg {
		man, err := config.LoadManifest(configPath)
		if err != nil {
			return unmanageLoadMsg{err: err}
		}
		return unmanageLoadMsg{links: append([]config.FileLink(nil), man.Files.Links...)}
	}
}

func runUnmanageCmd(configPath string, targets []string) tea.Cmd {
	return func() tea.Msg {
		stateDir, err := paths.DefaultStateDir()
		if err != nil {
			return unmanageDoneMsg{err: err}
		}
		lk, err := engine.AcquireRunLock(stateDir)
		if err != nil {
			return unmanageDoneMsg{err: err}
		}
		defer lk.Release()
		result, err := engine.UnmanageFiles(engine.UnmanageFilesOptions{
			ConfigPath: configPath,
			StateDir:   stateDir,
			Targets:    targets,
		})
		return unmanageDoneMsg{result: result, err: err}
	}
}

func (m UnmanageModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.top = ensureVisible(m.top, m.cursor, len(m.links), m.listRows())
		return m, nil
	case unmanageLoadMsg:
		if msg.err != nil {
			m.err = friendlyErr(msg.err)
			return m, nil
		}
		m.links = msg.links
		m.sel = make([]bool, len(m.links))
		// The list shrinks after an unmanage; keep the cursor on a real row.
		m.cursor = clampIndex(m.cursor, len(m.links))
		m.top = ensureVisible(m.top, m.cursor, len(m.links), m.listRows())
		m.err = ""
		return m, nil
	case unmanageDoneMsg:
		m.busy = false
		if msg.err != nil {
			m.err = msg.err.Error()
			return m, nil
		}
		var b strings.Builder
		for _, l := range msg.result.RemovedLinks {
			fmt.Fprintf(&b, "unmanaged %s\n", l.Target)
		}
		if n := len(msg.result.ClearedOwned); n > 0 {
			fmt.Fprintf(&b, "cleared %s\n", plural(n, "owned path", "owned paths"))
		}
		m.status = strings.TrimRight(b.String(), "\n")
		m.err = ""
		return m, loadUnmanageLinks(m.configPath)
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
		case " ":
			if len(m.sel) == len(m.links) && m.cursor < len(m.sel) {
				m.sel[m.cursor] = !m.sel[m.cursor]
			}
		case "enter":
			var targets []string
			for i, on := range m.sel {
				if on && i < len(m.links) {
					targets = append(targets, m.links[i].Target)
				}
			}
			if len(targets) == 0 {
				m.err = "select at least one link (space)"
				return m, nil
			}
			m.busy = true
			m.err = ""
			m.status = ""
			return m, runUnmanageCmd(m.configPath, targets)
		default:
			rows := m.listRows()
			if c, ok := moveCursor(msg.String(), m.cursor, len(m.links), rows); ok {
				m.cursor = c
				m.top = ensureVisible(m.top, c, len(m.links), rows)
			}
		}
	}
	return m, nil
}

func (m UnmanageModel) header() string {
	var b strings.Builder
	b.WriteString(styleTitle.Render("PourOver"))
	b.WriteString("\n\n")
	b.WriteString(styleMuted.Render("config: " + m.configPath))
	b.WriteString("\n")
	b.WriteString(styleSummary.Render("Unmanage files"))
	b.WriteString("\n")
	b.WriteString(styleMuted.Render("Stop managing paths without deleting live files."))
	b.WriteString("\n\n")
	return b.String()
}

func (m UnmanageModel) footer() string {
	var b strings.Builder
	if m.status != "" && !m.busy {
		b.WriteString("\n")
		b.WriteString(styleSummary.Render(m.status))
		b.WriteString("\n")
	}
	if m.err != "" && !m.busy {
		b.WriteString("\n")
		b.WriteString(styleFail.Render("error: " + m.err))
		b.WriteString("\n")
	}
	b.WriteString("\n")
	b.WriteString(styleMuted.Render("↑/↓ · space select · enter unmanage · esc back · q quit"))
	b.WriteString("\n")
	return b.String()
}

func (m UnmanageModel) listRows() int {
	return bodyRows(m.height, m.header(), m.footer())
}

func (m UnmanageModel) View() string {
	var b strings.Builder
	b.WriteString(m.header())

	if m.busy {
		b.WriteString(styleMuted.Render("updating…"))
		b.WriteString("\n")
	} else if len(m.links) == 0 {
		b.WriteString(styleMuted.Render("No files.links declared."))
		b.WriteString("\n")
	} else {
		lines := make([]string, len(m.links))
		for i, link := range m.links {
			mark := "[ ]"
			if i < len(m.sel) && m.sel[i] {
				mark = "[x]"
			}
			lines[i] = cursorLine(i == m.cursor, fmt.Sprintf("%s %s", mark, link.Target))
		}
		rows := m.listRows()
		b.WriteString(renderWindow(lines, ensureVisible(m.top, m.cursor, len(lines), rows), rows, m.width))
	}

	b.WriteString(m.footer())
	return b.String()
}
