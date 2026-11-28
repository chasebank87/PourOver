package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/configimport"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/ui"
)

type importOpt int

const (
	importOptPackages importOpt = iota
	importOptFiles
	importOptForce
	importOptDryRun
	importOptRun
	importOptCount
)

type importPhase int

const (
	importPhaseOptions importPhase = iota
	importPhasePick
)

// ImportModel offers CLI-mirrored import flags and runs engine.Import.
type ImportModel struct {
	configPath string
	configDir  string
	home       HomeModel

	packages bool
	files    bool
	force    bool
	dryRun   bool
	cursor   importOpt

	phase   importPhase
	pick    []ui.FilePickItem
	pickCur int
	pickTop int
	managed map[string]struct{}

	busy       bool
	cancel     context.CancelFunc // cancels a running import (ctrl+c/esc)
	cancelling bool
	status     string
	err        string

	width  int
	height int
}

// NewImportModel constructs an import view, returning to home on esc when idle.
func NewImportModel(configPath string, home HomeModel) ImportModel {
	return ImportModel{
		configPath: configPath,
		configDir:  filepath.Dir(configPath),
		home:       home,
		packages:   true,
		files:      true,
		force:      false,
		dryRun:     false,
		cursor:     importOptPackages,
		phase:      importPhaseOptions,
		width:      home.width,
		height:     home.height,
	}
}

const nothingSelectedMsg = "nothing selected"

type importDoneMsg struct {
	result engine.ImportResult
	// pushNote reports the config git auto-push after a real import ("" when
	// auto-push is off or did nothing).
	pushNote string
	err      error
}

type importCandidatesMsg struct {
	items []ui.FilePickItem
	err   error
}

func (m ImportModel) Init() tea.Cmd {
	return nil
}

func loadImportCandidates(configPath, home string, force bool) tea.Cmd {
	return func() tea.Msg {
		managed := map[string]struct{}{}
		if man, err := config.LoadManifest(configPath); err == nil {
			for _, l := range man.Files.Links {
				managed[configimport.NormalizeTargetDecl(l.Target)] = struct{}{}
			}
		}
		if home == "" {
			var err error
			home, err = os.UserHomeDir()
			if err != nil {
				return importCandidatesMsg{err: err}
			}
		}
		cands, err := configimport.ExistingImportable(configimport.DefaultHomeCandidates(home))
		if err != nil {
			return importCandidatesMsg{err: err}
		}
		var selectable []configimport.FileCandidate
		for _, c := range cands {
			if !force {
				if _, ok := managed[c.TargetDecl]; ok {
					continue
				}
			}
			selectable = append(selectable, c)
		}
		return importCandidatesMsg{items: ui.BuildFilePickItems(selectable, managed)}
	}
}

func runImportCmd(ctx context.Context, configDir, configPath string, packages, files, force, dryRun bool, fileTargets []string, filesAll bool) tea.Cmd {
	return func() tea.Msg {
		if _, err := os.Stat(configPath); os.IsNotExist(err) {
			if !dryRun {
				return importDoneMsg{err: fmt.Errorf("config missing — run pourover init")}
			}
		} else if err != nil {
			return importDoneMsg{err: err}
		}
		if !dryRun {
			lk, err := engine.AcquireRunLock("")
			if err != nil {
				return importDoneMsg{err: err}
			}
			defer lk.Release()
		}

		var runner discovery.Runner
		if packages {
			runner = discovery.NewExecRunner()
		}
		result, err := engine.Import(ctx, runner, engine.ImportOptions{
			ConfigDir:   configDir,
			ConfigPath:  configPath,
			Packages:    packages,
			Files:       files,
			DryRun:      dryRun,
			Force:       force,
			FileTargets: fileTargets,
			FilesAll:    filesAll,
		})
		if err != nil || dryRun {
			return importDoneMsg{result: result, err: err}
		}
		return importDoneMsg{result: result, pushNote: importAutoPush(configPath)}
	}
}

// importAutoPush commits and pushes the config after a successful import
// when backup.git auto-push is on, like CLI import. It returns the line to
// show ("" when nothing happened).
func importAutoPush(configPath string) string {
	man, err := config.LoadManifest(configPath)
	if err != nil {
		return ""
	}
	res := autoPushFn(configPath, man, time.Now())
	switch {
	case res.Warning != "":
		return res.Warning
	case res.Pushed:
		return "config synced to git remote"
	}
	return ""
}

// startImport marks the view busy and runs a cancellable import.
func (m ImportModel) startImport(files bool, targets []string, filesAll bool) (ImportModel, tea.Cmd) {
	ctx, cancel := context.WithCancel(context.Background())
	m.busy = true
	m.cancel = cancel
	m.cancelling = false
	m.err = ""
	m.status = ""
	return m, runImportCmd(ctx, m.configDir, m.configPath, m.packages, files, m.force, m.dryRun, targets, filesAll)
}

func (m ImportModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case importCandidatesMsg:
		m.busy = false
		if msg.err != nil {
			m.err = msg.err.Error()
			return m, nil
		}
		if len(msg.items) == 0 {
			if !m.packages {
				m.status = nothingSelectedMsg + ": no new files to import"
				return m, nil
			}
			// Nothing new to pick; still run packages-only / empty files.
			return m.startImport(m.files, nil, true)
		}
		m.phase = importPhasePick
		m.pick = msg.items
		m.pickCur = 0
		m.pickTop = 0
		m.err = ""
		return m, nil

	case importDoneMsg:
		m.busy = false
		m.phase = importPhaseOptions
		if m.cancel != nil {
			m.cancel()
			m.cancel = nil
		}
		cancelled := m.cancelling
		m.cancelling = false
		if msg.err != nil {
			if cancelled && errors.Is(msg.err, context.Canceled) {
				m.err = ""
				m.status = "import cancelled"
				return m, nil
			}
			m.err = friendlyErr(msg.err)
			m.status = ""
			return m, nil
		}
		m.err = ""
		m.status = formatImportResult(msg.result)
		if msg.pushNote != "" {
			m.status += "\n" + msg.pushNote
		}
		return m, nil

	case tea.KeyMsg:
		if m.busy {
			return m.updateBusy(msg.String())
		}
		if m.phase == importPhasePick {
			return m.updatePick(msg)
		}

		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "q":
			return m, tea.Quit
		case "esc":
			return backHome(m.home, m.width, m.height)
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < importOptCount-1 {
				m.cursor++
			}
		case " ":
			if m.cursor != importOptRun {
				return m.activate()
			}
		case "enter":
			return m.activate()
		}
	}
	return m, nil
}

// updateBusy handles keys while candidates load or an import runs: the first
// ctrl+c/esc cancels a running import, a second ctrl+c quits.
func (m ImportModel) updateBusy(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "ctrl+c":
		if m.cancel == nil || m.cancelling {
			return m, tea.Quit
		}
		m.cancelling = true
		m.cancel()
	case "esc":
		if m.cancel != nil && !m.cancelling {
			m.cancelling = true
			m.cancel()
		}
	}
	return m, nil
}

func (m ImportModel) updatePick(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c", "q":
		return m, tea.Quit
	case "esc":
		m.phase = importPhaseOptions
		m.pick = nil
		return m, nil
	case " ":
		if m.pickCur < len(m.pick) {
			m.pick[m.pickCur].Selected = !m.pick[m.pickCur].Selected
		}
	case "a":
		for i := range m.pick {
			m.pick[i].Selected = true
		}
	case "n":
		for i := range m.pick {
			m.pick[i].Selected = false
		}
	case "enter":
		var targets []string
		for _, it := range m.pick {
			if it.Selected {
				targets = append(targets, it.Candidate.TargetDecl)
			}
		}
		if len(targets) == 0 {
			if !m.packages {
				// No files picked and packages off: nothing to do, not an error.
				m.phase = importPhaseOptions
				m.pick = nil
				m.err = ""
				m.status = nothingSelectedMsg
				return m, nil
			}
			// Packages only: no file targets.
			return m.startImport(false, nil, false)
		}
		return m.startImport(m.files, targets, false)
	default:
		rows := m.pickRows()
		if c, ok := moveCursor(msg.String(), m.pickCur, len(m.pick), rows); ok {
			m.pickCur = c
			m.pickTop = ensureVisible(m.pickTop, c, len(m.pick), rows)
		}
	}
	return m, nil
}

func (m ImportModel) activate() (tea.Model, tea.Cmd) {
	switch m.cursor {
	case importOptPackages:
		m.packages = !m.packages
		return m, nil
	case importOptFiles:
		m.files = !m.files
		return m, nil
	case importOptForce:
		m.force = !m.force
		return m, nil
	case importOptDryRun:
		m.dryRun = !m.dryRun
		return m, nil
	case importOptRun:
		m.err = ""
		m.status = ""
		if !m.packages && !m.files {
			m.status = nothingSelectedMsg + ": enable Packages and/or Files"
			return m, nil
		}
		if m.files {
			m.busy = true
			m.cancel = nil
			return m, loadImportCandidates(m.configPath, "", m.force)
		}
		return m.startImport(false, nil, false)
	}
	return m, nil
}

func formatImportResult(r engine.ImportResult) string {
	var b strings.Builder
	if r.PackagesDone {
		pkgCount := len(r.Taps) + len(r.Formulae) + len(r.Casks) + len(r.Mas)
		fmt.Fprintf(&b, "packages: %d (%s, %s, %s, %s)", pkgCount,
			plural(len(r.Taps), "tap", "taps"), plural(len(r.Formulae), "formula", "formulae"),
			plural(len(r.Casks), "cask", "casks"), plural(len(r.Mas), "mas app", "mas apps"))
		b.WriteString("\n")
	}
	if r.FilesDone {
		fmt.Fprintf(&b, "files: %s", plural(len(r.Links), "link", "links"))
		b.WriteString("\n")
		for _, line := range r.FileLines {
			if line.Note != "" {
				fmt.Fprintf(&b, "%s: %s\n", line.TargetDecl, line.Note)
			}
		}
		if n := len(r.SkippedLinks); n > 0 {
			fmt.Fprintf(&b, "skipped: %s", plural(n, "existing link", "existing links"))
			b.WriteString("\n")
		}
		if n := len(r.AddedLinks); n > 0 {
			fmt.Fprintf(&b, "added: %s", plural(n, "link", "links"))
			b.WriteString("\n")
		}
	}
	if r.DryRun {
		b.WriteString("Dry run only; no files were modified.")
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m ImportModel) header() string {
	var b strings.Builder
	b.WriteString(styleTitle.Render("PourOver"))
	b.WriteString("\n\n")
	b.WriteString(styleMuted.Render("config: " + m.configPath))
	b.WriteString("\n")
	b.WriteString(styleSummary.Render("Import"))
	b.WriteString("\n\n")
	if !m.busy && m.phase == importPhasePick {
		b.WriteString(styleMuted.Render("Select paths to manage (~/.config is opt-in)"))
		b.WriteString("\n\n")
	}
	return b.String()
}

func (m ImportModel) footerBlock() string {
	var b strings.Builder
	if m.status != "" && !m.busy && m.phase == importPhaseOptions {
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
	b.WriteString(styleMuted.Render(m.footer()))
	b.WriteString("\n")
	return b.String()
}

func (m ImportModel) pickRows() int {
	return bodyRows(m.height, m.header(), m.footerBlock())
}

func (m ImportModel) View() string {
	var b strings.Builder
	b.WriteString(m.header())

	switch {
	case m.busy && m.cancelling:
		b.WriteString(styleWarning.Render("cancelling…"))
		b.WriteString("\n")
	case m.busy:
		b.WriteString(styleMuted.Render("working…"))
		b.WriteString("\n")
	case m.phase == importPhasePick:
		lines := make([]string, len(m.pick))
		for i, it := range m.pick {
			mark := "[ ]"
			if it.Selected {
				mark = "[x]"
			}
			kind := "file"
			if it.IsDir {
				kind = "dir"
			}
			line := fmt.Sprintf("%s %s %s", mark, kind, it.Candidate.TargetDecl)
			if it.Managed {
				line += " (managed)"
			}
			lines[i] = cursorLine(i == m.pickCur, line)
		}
		rows := m.pickRows()
		b.WriteString(renderWindow(lines, ensureVisible(m.pickTop, m.pickCur, len(lines), rows), rows, m.width))
	default:
		b.WriteString(m.renderToggle(importOptPackages, "Packages", m.packages))
		b.WriteString(m.renderToggle(importOptFiles, "Files", m.files))
		b.WriteString(m.renderToggle(importOptForce, "Force", m.force))
		b.WriteString(m.renderToggle(importOptDryRun, "Dry-run", m.dryRun))
		b.WriteString(m.renderRun())
	}

	b.WriteString(m.footerBlock())
	return b.String()
}

func (m ImportModel) renderToggle(opt importOpt, label string, on bool) string {
	mark := "[ ]"
	if on {
		mark = "[x]"
	}
	line := mark + " " + label
	cursor := "  "
	if m.cursor == opt {
		cursor = styleAccent.Render("> ")
		line = styleSelected.Render(line)
	} else {
		line = styleMenu.Render(line)
	}
	return cursor + line + "\n"
}

func (m ImportModel) renderRun() string {
	line := "Run import"
	cursor := "  "
	if m.cursor == importOptRun {
		cursor = styleAccent.Render("> ")
		line = styleSelected.Render(line)
	} else {
		line = styleMenu.Render(line)
	}
	return cursor + line + "\n"
}

func (m ImportModel) footer() string {
	if m.busy {
		if m.cancel != nil && !m.cancelling {
			return "please wait… · ctrl+c/esc cancel"
		}
		return "please wait… · ctrl+c quit"
	}
	if m.phase == importPhasePick {
		return "↑/↓ · space · a all · n none · enter import · esc back · q quit"
	}
	return "↑/↓ or j/k · space/enter toggle · enter run · esc back · q quit"
}
