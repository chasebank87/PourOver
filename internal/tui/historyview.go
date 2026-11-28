package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/state"
)

type historyItem struct {
	name  string
	path  string
	entry state.HistoryEntry
}

type historyTab int

const (
	historyTabApplies historyTab = iota
	historyTabGenerations
)

// HistoryModel lists apply history entries (newest first) with optional
// detail, and stored generations with rollback (R opens the rollback run,
// which plans under the run lock and shows the plan for review).
type HistoryModel struct {
	stateDir   string
	configPath string
	home       HomeModel
	tab        historyTab

	entries []historyItem
	cursor  int
	top     int
	detail  bool
	dTop    int // detail scroll offset

	gens   []engine.GenerationInfo
	genCur int
	genTop int
	genErr string

	err     string
	loading bool
	width   int
	height  int
	// loadErr is a failed history load; it survives tab switches (err is
	// also used for transient messages that a tab switch clears).
	loadErr string
}

// NewHistoryModel constructs a history list view, returning to home on esc.
func NewHistoryModel(home HomeModel) HistoryModel {
	m := HistoryModel{
		home:       home,
		configPath: home.configPath,
		width:      home.width,
		height:     home.height,
	}
	stateDir, err := paths.DefaultStateDir()
	if err != nil {
		m.err = err.Error()
		m.loadErr = m.err
		return m
	}
	m.stateDir = stateDir
	m.loading = true
	return m
}

type historyLoadedMsg struct {
	entries []historyItem
	gens    []engine.GenerationInfo
	err     error
	genErr  error
}

func (m HistoryModel) Init() tea.Cmd {
	return loadHistoryCmd(m.stateDir)
}

func loadHistoryCmd(stateDir string) tea.Cmd {
	return func() tea.Msg {
		items, err := loadHistoryEntries(stateDir)
		if err != nil {
			return historyLoadedMsg{err: err}
		}
		gens, genErr := engine.ListGenerations(stateDir)
		return historyLoadedMsg{entries: items, gens: gens, genErr: genErr}
	}
}

func loadHistoryEntries(stateDir string) ([]historyItem, error) {
	recs, err := engine.ListHistory(stateDir)
	if err != nil {
		return nil, err
	}
	dir := paths.HistoryDir(stateDir)
	items := make([]historyItem, 0, len(recs))
	for _, r := range recs {
		items = append(items, historyItem{name: r.File, path: filepath.Join(dir, r.File), entry: r.Entry})
	}
	return items, nil
}

func (m HistoryModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.top = ensureVisible(m.top, m.cursor, len(m.entries), m.bodyRows())
		m.genTop = ensureVisible(m.genTop, m.genCur, len(m.gens), m.bodyRows())
		return m, nil

	case historyLoadedMsg:
		m.loading = false
		if msg.err != nil {
			m.err = msg.err.Error()
			m.loadErr = m.err
			m.entries = nil
			m.gens = nil
			return m, nil
		}
		m.err = ""
		m.loadErr = ""
		m.entries = msg.entries
		m.gens = msg.gens
		m.genErr = ""
		if msg.genErr != nil {
			m.genErr = msg.genErr.Error()
		}
		m.cursor = clampIndex(m.cursor, len(m.entries))
		m.genCur = clampIndex(m.genCur, len(m.gens))
		m.top = ensureVisible(m.top, m.cursor, len(m.entries), m.bodyRows())
		m.genTop = ensureVisible(m.genTop, m.genCur, len(m.gens), m.bodyRows())
		return m, nil

	case tea.KeyMsg:
		key := msg.String()
		if key == "ctrl+c" {
			return m, tea.Quit
		}
		if m.detail {
			switch key {
			case "q":
				return m, tea.Quit
			case "esc":
				m.detail = false
				m.dTop = 0
				return m, nil
			}
			if top, ok := scrollKey(key, m.dTop, len(m.detailLines()), m.bodyRows()); ok {
				m.dTop = top
			}
			return m, nil
		}

		switch key {
		case "q":
			return m, tea.Quit
		case "esc":
			return backHome(m.home, m.width, m.height)
		case "tab":
			if m.tab == historyTabApplies {
				m.tab = historyTabGenerations
			} else {
				m.tab = historyTabApplies
			}
			m.err = m.loadErr
			return m, nil
		case "enter":
			if m.tab == historyTabApplies && len(m.entries) > 0 {
				m.detail = true
				m.dTop = 0
			}
			return m, nil
		case "R":
			return m.startRollback()
		case "r":
			m.loading = true
			m.err = ""
			m.detail = false
			return m, loadHistoryCmd(m.stateDir)
		}

		rows := m.bodyRows()
		if m.tab == historyTabGenerations {
			if c, ok := moveCursor(key, m.genCur, len(m.gens), rows); ok {
				m.genCur = c
				m.genTop = ensureVisible(m.genTop, c, len(m.gens), rows)
			}
			return m, nil
		}
		if c, ok := moveCursor(key, m.cursor, len(m.entries), rows); ok {
			m.cursor = c
			m.top = ensureVisible(m.top, c, len(m.entries), rows)
		}
	}
	return m, nil
}

func (m HistoryModel) startRollback() (tea.Model, tea.Cmd) {
	if m.tab != historyTabGenerations || len(m.gens) == 0 {
		return m, nil
	}
	g := m.gens[m.genCur]
	if g.Current {
		m.err = "that generation is already current; pick an older one"
		return m, nil
	}
	m.err = ""
	rm := NewRollbackRunModel(m.configPath, g.ID, m.home)
	rm.width, rm.height = m.width, m.height
	// Declining the review returns to this Generations tab (reloaded: the
	// rollback run held the lock but changed nothing).
	back := m
	rm.onDeclined = func(width, height int) (tea.Model, tea.Cmd) {
		h := back
		if width > 0 || height > 0 {
			h.width, h.height = width, height
		}
		h.tab = historyTabGenerations
		h.detail = false
		h.err = ""
		h.loading = true
		return h, h.Init()
	}
	return rm, rm.Init()
}

func clampIndex(i, n int) int {
	if i >= n {
		i = n - 1
	}
	if i < 0 {
		i = 0
	}
	return i
}

func (m HistoryModel) header() string {
	var b strings.Builder
	b.WriteString(styleTitle.Render("PourOver"))
	b.WriteString("\n\n")
	b.WriteString(styleMuted.Render("state: " + m.stateDir))
	b.WriteString("\n")
	b.WriteString(styleSummary.Render("History"))
	b.WriteString("\n")
	if m.detail {
		b.WriteString("\n")
		return b.String()
	}
	applies, gens := styleMenu.Render("Applies"), styleMenu.Render("Generations")
	if m.tab == historyTabApplies {
		applies = styleSelected.Render("[Applies]")
	} else {
		gens = styleSelected.Render("[Generations]")
	}
	b.WriteString(applies + "  " + gens)
	b.WriteString("\n\n")
	return b.String()
}

func (m HistoryModel) footer() string {
	var b strings.Builder
	if m.err != "" && !m.loading && m.tab == historyTabGenerations {
		b.WriteString("\n")
		b.WriteString(styleFail.Render("error: " + m.err))
		b.WriteString("\n")
	}
	b.WriteString("\n")
	switch {
	case m.detail:
		b.WriteString(styleMuted.Render("↑/↓ scroll · esc back · q quit"))
	case m.tab == historyTabGenerations:
		b.WriteString(styleMuted.Render(generationsLegend))
		b.WriteString("\n")
		b.WriteString(styleMuted.Render("↑/↓ · R roll back · tab applies · r refresh · esc back · q quit"))
	default:
		b.WriteString(styleMuted.Render("↑/↓ or j/k · enter detail · tab generations · r refresh · esc back · q quit"))
	}
	b.WriteString("\n")
	return b.String()
}

func (m HistoryModel) bodyRows() int {
	return bodyRows(m.height, m.header(), m.footer())
}

func (m HistoryModel) View() string {
	var b strings.Builder
	b.WriteString(m.header())
	rows := m.bodyRows()
	switch {
	case m.detail && len(m.entries) > 0:
		b.WriteString(renderWindow(m.detailLines(), m.dTop, rows, m.width))
	case m.loading:
		b.WriteString(styleMuted.Render("loading history…"))
		b.WriteString("\n")
	case m.err != "" && m.tab == historyTabApplies:
		b.WriteString(styleFail.Render("error: " + m.err))
		b.WriteString("\n")
	case m.tab == historyTabGenerations:
		b.WriteString(m.renderGenerations(rows))
	case len(m.entries) == 0:
		b.WriteString(styleMuted.Render("no history"))
		b.WriteString("\n")
	default:
		lines := make([]string, len(m.entries))
		for i, item := range m.entries {
			lines[i] = cursorLine(i == m.cursor, formatHistorySummary(item.entry))
		}
		b.WriteString(renderWindow(lines, ensureVisible(m.top, m.cursor, len(lines), rows), rows, m.width))
	}
	b.WriteString(m.footer())
	return b.String()
}

// cursorLine renders one selectable list row.
func cursorLine(selected bool, text string) string {
	if selected {
		return styleAccent.Render("> ") + styleSelected.Render(text)
	}
	return "  " + styleMenu.Render(text)
}

func (m HistoryModel) renderGenerations(rows int) string {
	if m.genErr != "" {
		return styleFail.Render("error: "+m.genErr) + "\n"
	}
	if len(m.gens) == 0 {
		return styleMuted.Render("no generations yet (run apply first)") + "\n"
	}
	lines := make([]string, len(m.gens))
	for i, g := range m.gens {
		text := fmt.Sprintf("%s %s  %s — %s, %s, %s, %d mas, %s",
			generationMark(g), g.ID, g.CreatedAt, plural(g.Formulae, "formula", "formulae"),
			plural(g.Casks, "cask", "casks"), plural(g.Taps, "tap", "taps"), g.Mas, plural(g.Files, "file", "files"))
		if g.Current {
			text += " (current)"
		}
		lines[i] = cursorLine(i == m.genCur, text)
	}
	return renderWindow(lines, ensureVisible(m.genTop, m.genCur, len(lines), rows), rows, m.width)
}

func (m HistoryModel) detailLines() []string {
	if len(m.entries) == 0 {
		return nil
	}
	e := m.entries[clampIndex(m.cursor, len(m.entries))].entry

	status := "ok"
	if !e.Success {
		status = "FAIL"
	}
	statusLine := fmt.Sprintf("[%s] %s", status, e.Timestamp)
	var lines []string
	if e.Success {
		lines = append(lines, styleSuccess.Render(statusLine))
	} else {
		lines = append(lines, styleFail.Render(statusLine))
	}
	lines = append(lines, "kind: "+historyKind(e))
	if e.GenerationID != "" {
		lines = append(lines, "generation: "+e.GenerationID)
	}
	lines = append(lines, fmt.Sprintf("actions: %d", e.ActionCount))
	if e.ManifestHash != "" {
		lines = append(lines, styleMuted.Render("manifest: "+e.ManifestHash))
	}
	if e.Error != "" {
		for _, l := range strings.Split(strings.TrimSpace(e.Error), "\n") {
			lines = append(lines, styleFail.Render("error: "+l))
		}
	}
	if len(e.Actions) > 0 {
		lines = append(lines, "")
		for _, a := range e.Actions {
			lines = append(lines, fmt.Sprintf("  %s %s", a.Type, a.Name))
		}
	}
	return lines
}

func formatHistorySummary(e state.HistoryEntry) string {
	status := "ok"
	if !e.Success {
		status = "FAIL"
	}
	line := fmt.Sprintf("[%s] %s  %-8s %s", status, e.Timestamp, historyKind(e), plural(e.ActionCount, "action", "actions"))
	if e.GenerationID != "" {
		line += "  gen " + e.GenerationID
	}
	return line
}

// historyKind is the record's command (apply when unset, as in older records).
func historyKind(e state.HistoryEntry) string {
	if e.Kind == "" {
		return string(state.HistoryKindApply)
	}
	return string(e.Kind)
}

// generationsLegend explains the marks in the generations list (as
// pourover generations list does).
const generationsLegend = "* current · - never applied successfully (built only, or its apply failed)"

// generationMark is "*" for the current generation, "-" for one no
// successful run activated, else " ".
func generationMark(g engine.GenerationInfo) string {
	switch {
	case g.Current:
		return "*"
	case !g.Activated:
		return "-"
	}
	return " "
}
