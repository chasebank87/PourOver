package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/state"
)

type backupTab int

const (
	backupTabBackup backupTab = iota
	backupTabRestore
	backupTabFiles
	backupTabCount
)

type snapshotItem struct {
	name string
	path string
}

// BackupModel offers Backup action and Restore with local snapshot selection.
type BackupModel struct {
	configPath string
	stateDir   string
	home       HomeModel

	tab       backupTab
	snapshots []snapshotItem
	cursor    int
	top       int

	// File backups (the files apply backed up before replacing them).
	files      []engine.FileBackupRecord
	fileCur    int
	fileTop    int
	filesErr   string
	pendingRec *engine.FileBackupRecord // file restore awaiting confirm

	confirm ConfirmModel
	busy    bool
	status  string
	err     string
	loading bool

	width  int
	height int
}

// NewBackupModel constructs a backup/restore view, returning to home on esc when idle.
func NewBackupModel(configPath string, home HomeModel) BackupModel {
	stateDir, err := paths.DefaultStateDir()
	m := BackupModel{
		configPath: configPath,
		home:       home,
		loading:    true,
		width:      home.width,
		height:     home.height,
	}
	if err != nil {
		m.err = friendlyErr(err)
		m.loading = false
		return m
	}
	m.stateDir = stateDir
	return m
}

type snapshotsLoadedMsg struct {
	snapshots []snapshotItem
	err       error
}

type backupDoneMsg struct {
	result engine.BackupResult
	// nothing is true when there is no state to back up yet (not an error).
	nothing bool
	err     error
}

type restoreDoneMsg struct {
	result engine.RestoreResult
	err    error
}

type fileBackupsLoadedMsg struct {
	records []engine.FileBackupRecord
	err     error
}

type fileRestorePreviewMsg struct {
	preview engine.FileRestorePreview
	err     error
}

type fileRestoreDoneMsg struct {
	result engine.FileRestoreResult
	err    error
}

func (m BackupModel) Init() tea.Cmd {
	return tea.Batch(loadSnapshotsCmd(m.stateDir), loadFileBackupsCmd(m.stateDir))
}

// listFileBackupsFn lists file backups; tests replace it.
var listFileBackupsFn = engine.ListFileBackups

func loadFileBackupsCmd(stateDir string) tea.Cmd {
	if stateDir == "" {
		return nil
	}
	return func() tea.Msg {
		groups, err := listFileBackupsFn(stateDir, "")
		if err != nil {
			return fileBackupsLoadedMsg{err: err}
		}
		var recs []engine.FileBackupRecord
		for _, g := range groups {
			recs = append(recs, g.Backups...)
		}
		return fileBackupsLoadedMsg{records: recs}
	}
}

// Seams for file restore; tests replace them.
var (
	previewFileRestoreFn = engine.PreviewFileRestore
	restoreFileBackupFn  = engine.RestoreFileBackup
)

func previewFileRestoreCmd(rec engine.FileBackupRecord) tea.Cmd {
	return func() tea.Msg {
		pv, err := previewFileRestoreFn(rec)
		return fileRestorePreviewMsg{preview: pv, err: err}
	}
}

func runFileRestoreCmd(stateDir string, rec engine.FileBackupRecord) tea.Cmd {
	return func() tea.Msg {
		lk, err := engine.AcquireRunLock(stateDir)
		if err != nil {
			return fileRestoreDoneMsg{err: err}
		}
		defer lk.Release()
		res, err := restoreFileBackupFn(stateDir, rec, time.Now())
		return fileRestoreDoneMsg{result: res, err: err}
	}
}

// fileRestorePrompt is the confirm text for restoring rec.
func fileRestorePrompt(pv engine.FileRestorePreview) string {
	b := pv.Backup
	q := fmt.Sprintf("Restore %s from the backup of %s?", paths.DisplayHome(b.Target), b.CreatedAt.Local().Format("2006-01-02 15:04:05"))
	switch {
	case !pv.LiveExists:
		return q + "\nNothing is there now; the backup is copied into place."
	case !pv.LiveDiffers:
		return q + "\nThe current file already matches this backup; nothing will change."
	default:
		return q + "\nThe current file differs: it is backed up first, so this can be undone."
	}
}

func formatFileRestoreResult(r engine.FileRestoreResult) string {
	target := paths.DisplayHome(r.Backup.Target)
	switch {
	case r.Unchanged:
		return target + " already matches that backup; nothing changed."
	case r.LiveBackup != "":
		return fmt.Sprintf("Restored %s (previous version backed up to %s)", target, paths.DisplayHome(r.LiveBackup))
	default:
		return "Restored " + target
	}
}

func fileBackupLine(r engine.FileBackupRecord) string {
	kind := ""
	if r.Dir {
		kind = " (dir)"
	}
	return fmt.Sprintf("%s  %s%s  %s", r.CreatedAt.Local().Format("2006-01-02 15:04:05"), paths.DisplayHome(r.Target), kind, formatBytes(r.Size))
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func loadSnapshotsCmd(stateDir string) tea.Cmd {
	return func() tea.Msg {
		items, err := listSnapshots(stateDir)
		return snapshotsLoadedMsg{snapshots: items, err: err}
	}
}

func listSnapshots(stateDir string) ([]snapshotItem, error) {
	dir := paths.SnapshotsDir(stateDir)
	ents, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, e := range ents {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	items := make([]snapshotItem, 0, len(names))
	for _, name := range names {
		items = append(items, snapshotItem{
			name: name,
			path: filepath.Join(dir, name),
		})
	}
	return items, nil
}

func runBackupCmd(configPath, stateDir string) tea.Cmd {
	return func() tea.Msg {
		lk, err := engine.AcquireRunLock(stateDir)
		if err != nil {
			return backupDoneMsg{err: err}
		}
		defer lk.Release()
		manifest, err := config.LoadManifest(configPath)
		if err != nil {
			return backupDoneMsg{err: fmt.Errorf("load config: %w", err)}
		}
		result, err := engine.Backup(context.Background(), engine.BackupOptions{
			StateDir: stateDir,
			Manifest: manifest,
		})
		if errors.Is(err, state.ErrNothingToSnapshot) {
			return backupDoneMsg{nothing: true}
		}
		return backupDoneMsg{result: result, err: err}
	}
}

func runRestoreCmd(configPath, stateDir, snapshot string) tea.Cmd {
	return func() tea.Msg {
		lk, err := engine.AcquireRunLock(stateDir)
		if err != nil {
			return restoreDoneMsg{err: err}
		}
		defer lk.Release()
		var manifest config.Manifest
		if m, err := config.LoadManifest(configPath); err == nil {
			manifest = m
		}
		result, err := engine.Restore(context.Background(), engine.RestoreOptions{
			StateDir: stateDir,
			Manifest: manifest,
			Snapshot: snapshot,
		})
		return restoreDoneMsg{result: result, err: err}
	}
}

func (m BackupModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.top = ensureVisible(m.top, m.cursor, len(m.snapshots), m.listRows())
		m.fileTop = ensureVisible(m.fileTop, m.fileCur, len(m.files), m.listRows())
		return m, nil

	case fileBackupsLoadedMsg:
		if msg.err != nil {
			m.filesErr = friendlyErr(msg.err)
			m.files = nil
			return m, nil
		}
		m.filesErr = ""
		m.files = msg.records
		m.fileCur = clampIndex(m.fileCur, len(m.files))
		m.fileTop = ensureVisible(m.fileTop, m.fileCur, len(m.files), m.listRows())
		return m, nil

	case fileRestorePreviewMsg:
		m.busy = false
		if msg.err != nil {
			m.err = friendlyErr(msg.err)
			return m, nil
		}
		rec := msg.preview.Backup
		m.pendingRec = &rec
		m.confirm = ConfirmModel{Prompt: fileRestorePrompt(msg.preview), Active: true}
		return m, nil

	case fileRestoreDoneMsg:
		m.busy = false
		if msg.err != nil {
			m.err = friendlyErr(msg.err)
			m.status = ""
			return m, nil
		}
		m.err = ""
		m.status = formatFileRestoreResult(msg.result)
		// A restore that backed up the live file adds a new backup.
		return m, loadFileBackupsCmd(m.stateDir)

	case snapshotsLoadedMsg:
		m.loading = false
		if msg.err != nil {
			m.err = friendlyErr(msg.err)
			m.snapshots = nil
			return m, nil
		}
		m.err = ""
		m.snapshots = msg.snapshots
		m.cursor = clampIndex(m.cursor, len(m.snapshots))
		m.top = ensureVisible(m.top, m.cursor, len(m.snapshots), m.listRows())
		return m, nil

	case backupDoneMsg:
		m.busy = false
		if msg.err != nil {
			m.err = friendlyErr(msg.err)
			m.status = ""
			return m, nil
		}
		m.err = ""
		if msg.nothing {
			m.status = "Nothing to back up yet: run apply first."
			return m, nil
		}
		m.status = formatBackupResult(msg.result)
		return m, loadSnapshotsCmd(m.stateDir)

	case restoreDoneMsg:
		m.busy = false
		if msg.err != nil {
			m.err = friendlyErr(msg.err)
			m.status = ""
			return m, nil
		}
		m.err = ""
		m.status = fmt.Sprintf("Restored from %s into %s", paths.DisplayHome(msg.result.SnapshotPath), paths.DisplayHome(msg.result.StateDir))
		if msg.result.Warning != "" {
			m.status += "\n" + tildeHome(msg.result.Warning)
		}
		return m, nil

	case tea.KeyMsg:
		if m.busy {
			// Backup/restore are short local copies; let them finish, but
			// ctrl+c still quits.
			if msg.String() == "ctrl+c" {
				return m, tea.Quit
			}
			return m, nil
		}

		if m.confirm.Active {
			switch msg.String() {
			case "esc":
				m.confirm.Active = false
				m.pendingRec = nil
				return m, nil
			case "ctrl+c":
				return m, tea.Quit
			}
			var answered *bool
			m.confirm, answered = m.confirm.Update(msg)
			if answered == nil {
				return m, nil
			}
			if m.pendingRec != nil {
				rec := *m.pendingRec
				m.pendingRec = nil
				if !*answered {
					return m, nil
				}
				m.busy = true
				m.err = ""
				m.status = ""
				return m, runFileRestoreCmd(m.stateDir, rec)
			}
			if !*answered {
				return m, nil
			}
			if m.cursor < 0 || m.cursor >= len(m.snapshots) {
				return m, nil
			}
			snap := m.snapshots[m.cursor]
			m.busy = true
			m.err = ""
			m.status = ""
			return m, runRestoreCmd(m.configPath, m.stateDir, snap.path)
		}

		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "q":
			return m, tea.Quit
		case "esc":
			return backHome(m.home, m.width, m.height)
		case "tab", "right", "l":
			m.tab = (m.tab + 1) % backupTabCount
			return m, nil
		case "shift+tab", "left", "h":
			m.tab = (m.tab + backupTabCount - 1) % backupTabCount
			return m, nil
		case "enter":
			return m.activate()
		case "r":
			m.loading = true
			m.err = ""
			return m, tea.Batch(loadSnapshotsCmd(m.stateDir), loadFileBackupsCmd(m.stateDir))
		}
		rows := m.listRows()
		switch m.tab {
		case backupTabRestore:
			if c, ok := moveCursor(msg.String(), m.cursor, len(m.snapshots), rows); ok {
				m.cursor = c
				m.top = ensureVisible(m.top, c, len(m.snapshots), rows)
			}
		case backupTabFiles:
			if c, ok := moveCursor(msg.String(), m.fileCur, len(m.files), rows); ok {
				m.fileCur = c
				m.fileTop = ensureVisible(m.fileTop, c, len(m.files), rows)
			}
		}
	}
	return m, nil
}

func (m BackupModel) activate() (tea.Model, tea.Cmd) {
	switch m.tab {
	case backupTabBackup:
		m.busy = true
		m.err = ""
		m.status = ""
		return m, runBackupCmd(m.configPath, m.stateDir)
	case backupTabRestore:
		if len(m.snapshots) == 0 {
			return m, nil
		}
		snap := m.snapshots[m.cursor]
		m.confirm = ConfirmModel{
			Prompt: fmt.Sprintf("Restore state from %s?", snap.name),
			Active: true,
		}
		return m, nil
	case backupTabFiles:
		if len(m.files) == 0 {
			return m, nil
		}
		m.busy = true
		m.err = ""
		m.status = ""
		return m, previewFileRestoreCmd(m.files[clampIndex(m.fileCur, len(m.files))])
	}
	return m, nil
}

func formatBackupResult(r engine.BackupResult) string {
	var b strings.Builder
	b.WriteString("Snapshot: ")
	b.WriteString(paths.DisplayHome(r.LocalSnapshot))
	if r.MirroredTo != "" {
		b.WriteString("\nMirrored to: ")
		b.WriteString(paths.DisplayHome(r.MirroredTo))
	} else if r.ICloudEnabled {
		b.WriteString("\nMirrored to: skipped (path unavailable)")
	}
	return b.String()
}

func (m BackupModel) header() string {
	var b strings.Builder
	b.WriteString(styleTitle.Render("PourOver"))
	b.WriteString("\n\n")
	if m.stateDir != "" {
		b.WriteString(styleMuted.Render("state: " + paths.DisplayHome(m.stateDir)))
		b.WriteString("\n")
	}
	b.WriteString(styleSummary.Render("Backup / Restore"))
	b.WriteString("\n\n")
	b.WriteString(m.renderTabs())
	b.WriteString("\n\n")
	return b.String()
}

func (m BackupModel) footerBlock() string {
	var b strings.Builder
	if m.status != "" && !m.confirm.Active {
		b.WriteString("\n")
		b.WriteString(styleSummary.Render(m.status))
		b.WriteString("\n")
	}
	if m.err != "" && !m.confirm.Active && !m.busy {
		b.WriteString("\n")
		b.WriteString(styleFail.Render("error: " + tildeHome(m.err)))
		b.WriteString("\n")
	}
	b.WriteString("\n")
	b.WriteString(styleMuted.Render(m.footer()))
	b.WriteString("\n")
	return b.String()
}

// listRows is the height available to the snapshot list.
func (m BackupModel) listRows() int {
	return bodyRows(m.height, m.header(), m.footerBlock())
}

func (m BackupModel) View() string {
	var b strings.Builder
	b.WriteString(m.header())

	if m.busy {
		b.WriteString(styleMuted.Render("working…"))
		b.WriteString("\n")
	} else if m.confirm.Active {
		b.WriteString(m.confirm.View())
	} else {
		switch m.tab {
		case backupTabBackup:
			b.WriteString(m.renderBackupTab())
		case backupTabRestore:
			b.WriteString(m.renderRestoreTab())
		case backupTabFiles:
			b.WriteString(m.renderFilesTab())
		}
	}

	b.WriteString(m.footerBlock())
	return b.String()
}

func (m BackupModel) renderTabs() string {
	labels := []string{"Backup", "Restore", "File backups"}
	out := make([]string, len(labels))
	for i, l := range labels {
		if backupTab(i) == m.tab {
			out[i] = styleSelected.Render("[" + l + "]")
		} else {
			out[i] = styleMenu.Render(l)
		}
	}
	return strings.Join(out, "  ")
}

func (m BackupModel) renderFilesTab() string {
	switch {
	case m.filesErr != "":
		return styleFail.Render("error: "+tildeHome(m.filesErr)) + "\n"
	case len(m.files) == 0:
		return styleMuted.Render("no file backups (apply backs up files before replacing them)") + "\n"
	}
	lines := make([]string, len(m.files))
	for i, r := range m.files {
		lines[i] = cursorLine(i == m.fileCur, fileBackupLine(r))
	}
	rows := m.listRows()
	return renderWindow(lines, ensureVisible(m.fileTop, m.fileCur, len(lines), rows), rows, m.width)
}

func (m BackupModel) renderBackupTab() string {
	var b strings.Builder
	b.WriteString(styleMenu.Render("> Run backup"))
	b.WriteString("\n")
	b.WriteString(styleMuted.Render("Creates a local snapshot and mirrors to iCloud when enabled."))
	b.WriteString("\n")
	return b.String()
}

func (m BackupModel) renderRestoreTab() string {
	var b strings.Builder
	switch {
	case m.loading:
		b.WriteString(styleMuted.Render("loading snapshots…"))
		b.WriteString("\n")
	case len(m.snapshots) == 0:
		b.WriteString(styleMuted.Render("no snapshots"))
		b.WriteString("\n")
	default:
		lines := make([]string, len(m.snapshots))
		for i, item := range m.snapshots {
			lines[i] = cursorLine(i == m.cursor, item.name)
		}
		rows := m.listRows()
		b.WriteString(renderWindow(lines, ensureVisible(m.top, m.cursor, len(lines), rows), rows, m.width))
	}
	return b.String()
}

func (m BackupModel) footer() string {
	if m.busy {
		return "please wait…"
	}
	if m.confirm.Active {
		return "y yes · n no · esc cancel"
	}
	switch m.tab {
	case backupTabBackup:
		return "tab switch · enter run backup · esc back · q quit"
	case backupTabFiles:
		return "↑/↓ or j/k · enter restore file · tab switch · r refresh · esc back · q quit"
	}
	return "↑/↓ or j/k · enter restore · tab switch · r refresh · esc back · q quit"
}
