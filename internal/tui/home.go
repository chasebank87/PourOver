package tui

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/state"
)

type menuID string

const (
	menuPlan          menuID = "plan"
	menuApply         menuID = "apply"
	menuUpgrade       menuID = "upgrade"
	menuDoctor        menuID = "doctor"
	menuHistory       menuID = "history"
	menuBackupRestore menuID = "backup"
	menuImport        menuID = "import"
	menuUnmanage      menuID = "unmanage"
	menuConfig        menuID = "config"
	menuSelfUpdate    menuID = "self-update"
	menuQuit          menuID = "quit"
)

type menuItem struct {
	id    menuID
	label string
}

func defaultMenuItems() []menuItem {
	return []menuItem{
		{menuPlan, "Plan"},
		{menuApply, "Apply"},
		{menuUpgrade, "Upgrade"},
		{menuDoctor, "Doctor"},
		{menuHistory, "History"},
		{menuBackupRestore, "Backup/Restore"},
		{menuImport, "Import"},
		{menuUnmanage, "Unmanage files"},
		{menuConfig, "Config"},
		{menuSelfUpdate, "Self-update"},
		{menuQuit, "Quit"},
	}
}

const (
	driftLoading  = "drift: loading…"
	doctorLoading = "doctor: checking…"
	// maxHomeWarnings caps config warnings listed on Home.
	maxHomeWarnings = 3
)

// HomeModel is the TUI root: status strip + action menu.
type HomeModel struct {
	items      []menuItem
	cursor     int
	configPath string
	driftLine  string
	doctorLine string
	stateLine  string   // current generation + last run
	warnings   []string // config unknown-key warnings
	stub       string   // non-empty when showing a stub screen
	// seq numbers summary loads so a stale result never overwrites a newer one.
	seq    int
	term   *terminal
	width  int
	height int
}

// NewHomeModel constructs the home screen for configPath (empty → default
// config file). Summary fields fill in via Init.
func NewHomeModel(configPath string) HomeModel {
	resolved, err := paths.ResolveConfigFile(configPath)
	if err != nil {
		resolved = "(unknown)"
	}
	return HomeModel{
		items:      defaultMenuItems(),
		configPath: resolved,
		driftLine:  driftLoading,
		doctorLine: doctorLoading,
	}
}

type summaryMsg struct {
	seq        int
	configPath string
	driftLine  string
	doctorLine string
	stateLine  string
	warnings   []string
}

func (m HomeModel) Init() tea.Cmd {
	return loadHomeSummaryCmd(m.configPath, m.seq)
}

// homeSummaryFn computes the drift/doctor strip; tests replace it.
var homeSummaryFn = loadHomeSummary

func loadHomeSummaryCmd(configPath string, seq int) tea.Cmd {
	return func() tea.Msg {
		msg := homeSummaryFn(configPath)
		msg.seq = seq
		return msg
	}
}

func loadHomeSummary(configPath string) summaryMsg {
	if configPath == "" || configPath == "(unknown)" {
		resolved, err := paths.ResolveConfigFile("")
		if err != nil {
			return summaryMsg{
				configPath: "(unknown)",
				driftLine:  "drift: " + friendlyErr(err),
				doctorLine: "doctor: not checked",
			}
		}
		configPath = resolved
	}
	driftLine, warnings := loadDriftLine(configPath)
	return summaryMsg{
		configPath: configPath,
		driftLine:  driftLine,
		doctorLine: loadDoctorLine(configPath),
		stateLine:  loadStateLine(),
		warnings:   warnings,
	}
}

// loadStateLine reads the current generation and the newest history record.
func loadStateLine() string {
	stateDir, err := paths.DefaultStateDir()
	if err != nil {
		return "state: " + friendlyErr(err)
	}
	current, err := generation.Current(stateDir)
	if err != nil {
		current = ""
	}
	var last *state.HistoryEntry
	if recs, err := engine.ListHistory(stateDir); err == nil && len(recs) > 0 {
		last = &recs[0].Entry
	}
	return formatStateLine(current, last)
}

// formatStateLine renders e.g.
// "generation: 20261128T…-ab12 · last apply: 2026-11-28 10:04 (ok)".
func formatStateLine(current string, last *state.HistoryEntry) string {
	gen := current
	if gen == "" {
		gen = "none"
	}
	if last == nil {
		return "generation: " + gen + " · last apply: never"
	}
	kind := last.Kind
	if kind == "" {
		kind = state.HistoryKindApply
	}
	when := last.Timestamp
	if t, err := time.Parse(time.RFC3339Nano, last.Timestamp); err == nil {
		when = t.Local().Format("2006-01-02 15:04")
	}
	result := "ok"
	if !last.Success {
		result = "failed"
	}
	return fmt.Sprintf("generation: %s · last %s: %s (%s)", gen, kind, when, result)
}

func loadDriftLine(configPath string) (string, []string) {
	res, err := engine.PlanFor(context.Background(), engine.PlanOptions{
		ConfigPath: configPath,
		Runner:     discovery.NewExecRunner(),
	})
	if err != nil {
		return "drift: " + friendlyErr(err), nil
	}
	warnings := make([]string, 0, len(res.Warnings))
	for _, w := range res.Warnings {
		warnings = append(warnings, w.String())
	}
	return formatDriftLine(len(res.Plan.Actions), len(res.DeferredRemoves), canOptInAtReview(res)), warnings
}

// formatDriftLine renders the drift strip for n planned actions and
// heldBack removals held back by the removal guard. canOptIn is whether the
// Apply review offers p for them (see canOptInAtReview); on the first apply
// it does not, and only the CLI apply --prune includes them.
func formatDriftLine(n, heldBack int, canOptIn bool) string {
	line := "drift: " + plural(n, "action", "actions")
	if n == 0 {
		line = "drift: in sync (0 actions)"
	}
	if heldBack > 0 {
		if n == 0 {
			line = "drift: in sync"
		}
		hint := "press Apply, then p to include them"
		if !canOptIn {
			hint = "held until the first apply succeeds, or use CLI apply --prune"
		}
		line += fmt.Sprintf(" · %s held back (%s)", plural(heldBack, "removal", "removals"), hint)
	}
	return line
}

func loadDoctorLine(configPath string) string {
	report, err := runDoctorChecks(configPath)
	if err != nil {
		return "doctor: " + friendlyErr(err)
	}
	fail := 0
	for _, c := range report.Checks {
		if !c.OK {
			fail++
		}
	}
	if fail == 0 {
		return fmt.Sprintf("doctor: ok (%d checks)", len(report.Checks))
	}
	return "doctor: " + plural(fail, "issue", "issues")
}

// lookPath is exec.LookPath; tests may replace it.
var lookPath = exec.LookPath

const missingConfigMsg = "config missing — run pourover init"

// friendlyErr turns an engine error into one display line. Only a genuinely
// missing config file maps to the init hint; syntax and validation errors
// are shown as they are (one line, trimmed).
func friendlyErr(err error) string {
	if err == nil {
		return ""
	}
	if isMissingConfigErr(err) {
		return missingConfigMsg
	}
	return oneLine(err.Error(), 200)
}

// isMissingConfigErr reports whether err means the Lua config file does not
// exist: an fs.ErrNotExist for a .lua path, or the engine's
// "config not found at …" error (which it only returns for a missing file).
func isMissingConfigErr(err error) bool {
	if errors.Is(err, fs.ErrNotExist) {
		var pe *fs.PathError
		if errors.As(err, &pe) && filepath.Ext(pe.Path) == ".lua" {
			return true
		}
	}
	return strings.Contains(err.Error(), "config not found at ")
}

// oneLine joins a possibly multi-line message into one trimmed line of at
// most max runes.
func oneLine(msg string, max int) string {
	parts := strings.Split(strings.TrimSpace(msg), "\n")
	kept := parts[:0]
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			kept = append(kept, p)
		}
	}
	return truncateErr(strings.Join(kept, "; "), max)
}

func truncateErr(msg string, max int) string {
	msg = strings.TrimSpace(msg)
	r := []rune(msg)
	if max > 0 && len(r) > max {
		return string(r[:max]) + "…"
	}
	return msg
}

// refresh reloads the drift/doctor strip.
func (m HomeModel) refresh() (HomeModel, tea.Cmd) {
	m.seq++
	m.driftLine = driftLoading
	m.doctorLine = doctorLoading
	return m, loadHomeSummaryCmd(m.configPath, m.seq)
}

// backHome returns to home from a sub-view, carrying the latest terminal
// size and refreshing drift/doctor (the sub-view may have changed state, and
// a summary that finished while the sub-view was open never reached home).
func backHome(home HomeModel, width, height int) (tea.Model, tea.Cmd) {
	if width > 0 || height > 0 {
		home.width = width
		home.height = height
	}
	return home.refresh()
}

func (m HomeModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case summaryMsg:
		if msg.seq != m.seq {
			return m, nil // stale
		}
		m.configPath = msg.configPath
		m.driftLine = msg.driftLine
		m.doctorLine = msg.doctorLine
		m.stateLine = msg.stateLine
		m.warnings = msg.warnings
		return m, nil

	case tea.KeyMsg:
		if m.stub != "" {
			switch msg.String() {
			case "ctrl+c":
				return m, tea.Quit
			case "esc", "q":
				m.stub = ""
			}
			return m, nil
		}

		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < len(m.items)-1 {
				m.cursor++
			}
		case "r":
			return m.refresh()
		case "enter":
			return m.activate()
		}
	}
	return m, nil
}

func (m HomeModel) activate() (tea.Model, tea.Cmd) {
	if len(m.items) == 0 {
		return m, nil
	}
	item := m.items[m.cursor]
	switch item.id {
	case menuQuit:
		return m, tea.Quit
	case menuPlan:
		pm := NewPlanModel(m.configPath, m)
		return pm, pm.Init()
	case menuApply:
		rm := NewRunModel(RunApply, m.configPath, m)
		return rm, rm.Init()
	case menuUpgrade:
		rm := NewRunModel(RunUpgrade, m.configPath, m)
		return rm, rm.Init()
	case menuDoctor:
		dm := NewDoctorModel(m.configPath, m)
		return dm, dm.Init()
	case menuHistory:
		hm := NewHistoryModel(m)
		return hm, hm.Init()
	case menuBackupRestore:
		bm := NewBackupModel(m.configPath, m)
		return bm, bm.Init()
	case menuImport:
		im := NewImportModel(m.configPath, m)
		return im, im.Init()
	case menuUnmanage:
		um := NewUnmanageModel(m.configPath, m)
		return um, um.Init()
	case menuConfig:
		cm := NewConfigModel(m.configPath, m)
		return cm, cm.Init()
	case menuSelfUpdate:
		um := NewSelfUpdateModel(m)
		return um, um.Init()
	default:
		m.stub = stubTitle(item)
		return m, nil
	}
}

func stubTitle(item menuItem) string {
	return fmt.Sprintf("%s view: coming soon (esc to return)", item.label)
}

func (m HomeModel) View() string {
	if m.stub != "" {
		return styleTitle.Render("PourOver") + "\n\n" +
			styleMuted.Render(m.stub) + "\n"
	}

	var b strings.Builder
	b.WriteString(styleTitle.Render("PourOver"))
	b.WriteString("\n\n")
	b.WriteString(styleMuted.Render("config: " + m.configPath))
	b.WriteString("\n")
	b.WriteString(renderHomeStatus(m.driftLine))
	b.WriteString("\n")
	b.WriteString(renderHomeStatus(m.doctorLine))
	b.WriteString("\n")
	if m.stateLine != "" {
		b.WriteString(renderStateLine(m.stateLine))
		b.WriteString("\n")
	}
	b.WriteString(renderHomeWarnings(m.warnings))
	b.WriteString("\n")

	for i, item := range m.items {
		cursor := "  "
		label := item.label
		if i == m.cursor {
			cursor = styleAccent.Render("> ")
			label = styleSelected.Render(item.label)
		} else {
			label = styleMenu.Render(item.label)
		}
		b.WriteString(cursor)
		b.WriteString(label)
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(styleMuted.Render("↑/↓ or j/k · enter · r refresh · q quit"))
	b.WriteString("\n")
	return b.String()
}

func renderHomeWarnings(warnings []string) string {
	if len(warnings) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(styleWarning.Render(plural(len(warnings), "config warning:", "config warnings:")))
	b.WriteString("\n")
	for i, w := range warnings {
		if i == maxHomeWarnings {
			b.WriteString(styleMuted.Render(fmt.Sprintf("  …and %d more (pourover config validate)", len(warnings)-maxHomeWarnings)))
			b.WriteString("\n")
			break
		}
		b.WriteString(styleWarning.Render("  " + truncateErr(w, 160)))
		b.WriteString("\n")
	}
	return b.String()
}

// renderStateLine styles the generation/last-run line (a failed last run
// stands out).
func renderStateLine(line string) string {
	if strings.HasSuffix(line, "(failed)") {
		return styleWarning.Render(line)
	}
	return styleMuted.Render(line)
}

func renderHomeStatus(line string) string {
	switch {
	case strings.Contains(line, "held back"):
		return styleWarning.Render(line)
	case strings.Contains(line, "in sync"), strings.Contains(line, "doctor: ok"):
		return styleSuccess.Render(line)
	case strings.HasPrefix(line, "drift: ") && (strings.HasSuffix(line, " action") || strings.HasSuffix(line, " actions")), strings.Contains(line, "issue"):
		return styleWarning.Render(line)
	case line == driftLoading, line == doctorLoading, strings.HasSuffix(line, "not checked"):
		return styleMuted.Render(line)
	default:
		// Anything else is an error (missing config, syntax error, brew…).
		return styleFail.Render(line)
	}
}
