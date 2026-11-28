package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/policy"
	"github.com/chasebank87/PourOver/internal/selfupdate"
	"github.com/chasebank87/PourOver/internal/version"
)

// RunKind selects apply vs upgrade vs rollback execution.
type RunKind string

const (
	RunApply    RunKind = "apply"
	RunUpgrade  RunKind = "upgrade"
	RunRollback RunKind = "rollback"
)

const maxRunLogLines = 200

// RunModel shows phase + scrolling progress for Apply, Upgrade or Rollback.
// Ctrl-C cancels the run's context: the engine stops between actions, the
// partial summary is shown, and a second Ctrl-C quits immediately.
type RunModel struct {
	kind       RunKind
	configPath string
	home       HomeModel
	// generationID is the rollback target (RunRollback only).
	generationID string

	phase      string
	lines      []string
	done       bool
	summary    string
	err        string
	cancelling bool
	cancelled  bool

	confirm   ConfirmModel
	confirmer *AsyncConfirmer
	events    chan tea.Msg
	ctx       context.Context
	cancel    context.CancelFunc

	// logTop is the first visible log line when logScrolled; otherwise the
	// view follows the tail.
	logTop      int
	logScrolled bool

	width  int
	height int
}

// NewRunModel constructs an apply/upgrade run view returning to home on esc when done.
func NewRunModel(kind RunKind, configPath string, home HomeModel) RunModel {
	ctx, cancel := context.WithCancel(context.Background())
	confirmer := NewAsyncConfirmer()
	confirmer.ctx = ctx
	confirmer.beforeAsk = home.term.restore
	return RunModel{
		kind:       kind,
		configPath: configPath,
		home:       home,
		confirmer:  confirmer,
		events:     make(chan tea.Msg, 64),
		ctx:        ctx,
		cancel:     cancel,
		phase:      "starting",
		width:      home.width,
		height:     home.height,
	}
}

// NewRollbackRunModel constructs a run view that rolls back to generationID.
func NewRollbackRunModel(configPath, generationID string, home HomeModel) RunModel {
	m := NewRunModel(RunRollback, configPath, home)
	m.generationID = generationID
	return m
}

type progressLineMsg struct {
	line string
}

type phaseMsg struct {
	phase string
}

type runDoneMsg struct {
	summary string
	err     error
}

func (m RunModel) Init() tea.Cmd {
	return tea.Batch(
		waitConfirmCmd(m.confirmer),
		waitRunEventCmd(m.events),
		startRunCmd(m),
	)
}

func waitRunEventCmd(events <-chan tea.Msg) tea.Cmd {
	if events == nil {
		return nil
	}
	return func() tea.Msg {
		msg, ok := <-events
		if !ok {
			return nil
		}
		return msg
	}
}

func startRunCmd(m RunModel) tea.Cmd {
	return func() tea.Msg {
		runEngine(m)
		return nil
	}
}

// logWriter streams brew stdout/stderr into the run log as line messages.
type logWriter struct {
	send func(string)
	mu   sync.Mutex
	buf  bytes.Buffer
}

func (w *logWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	for {
		data := w.buf.Bytes()
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		line := string(bytes.TrimRight(data[:i], "\r"))
		w.buf.Next(i + 1)
		if line != "" && w.send != nil {
			w.send(line)
		}
	}
	return len(p), nil
}

// runEnv carries the engine-goroutine side of a run.
type runEnv struct {
	m          RunModel
	ctx        context.Context
	runner     discovery.Runner
	progress   engine.Progress
	brewLog    *logWriter
	send       func(tea.Msg)
	line       func(string)
	done       func(string, error)
	beforeAuth func()
}

func newRunEnv(m RunModel) *runEnv {
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	term := m.home.term
	// Every engine event first takes the terminal back from a sudo prompt:
	// the engine is sequential, so an event means sudo has returned.
	send := func(msg tea.Msg) {
		term.restore()
		m.events <- msg
	}
	env := &runEnv{
		m:      m,
		ctx:    ctx,
		runner: discovery.NewExecRunner(),
		send:   send,
	}
	env.line = func(line string) { send(progressLineMsg{line: line}) }
	env.done = func(summary string, err error) { send(runDoneMsg{summary: summary, err: err}) }
	env.progress = engine.Progress(env.line)
	env.brewLog = &logWriter{send: env.line}
	env.beforeAuth = sudoHandoff(ctx, term, env.line, m.cancel)
	return env
}

// sudoHandoff returns the BeforeAuth hook: it logs the hint and, unless sudo
// is already authenticated, hands the terminal to the Password: prompt.
func sudoHandoff(ctx context.Context, term *terminal, line func(string), cancel context.CancelFunc) func() {
	return func() {
		line("authentication required — enter your password if prompted")
		if term == nil || sudoCached(ctx) {
			return
		}
		var onInterrupt func()
		if cancel != nil {
			onInterrupt = cancel
		}
		term.release(sudoHandoffNote, onInterrupt)
	}
}

func runEngine(m RunModel) {
	env := newRunEnv(m)
	defer func() {
		m.home.term.restore()
		if m.confirmer != nil {
			m.confirmer.Close()
		}
		close(m.events)
	}()

	stateDir, err := paths.DefaultStateDir()
	if err != nil {
		env.done("", err)
		return
	}
	lk, err := engine.AcquireRunLock(stateDir)
	if err != nil {
		env.done("", err)
		return
	}
	defer lk.Release()

	switch m.kind {
	case RunUpgrade:
		runUpgradeFlow(env, stateDir)
	case RunRollback:
		runRollbackFlow(env, stateDir)
	default:
		runApplyFlow(env, stateDir)
	}
}

func (env *runEnv) planFor(stateDir string) (engine.PlanResult, error) {
	return engine.PlanFor(env.ctx, engine.PlanOptions{
		ConfigPath:     env.m.configPath,
		Runner:         env.runner,
		DefaultsRunner: discovery.NewExecDefaultsRunner(),
		StateDir:       stateDir,
		At:             time.Now(),
		Persist:        true,
	})
}

// reportPlanNotes logs config warnings and first-apply deferred removes.
func (env *runEnv) reportPlanNotes(res engine.PlanResult) {
	for _, l := range planNoteLines(res.Warnings, res.DeferredRemoves) {
		env.line(l)
	}
}

func planNoteLines(warnings []config.Warning, deferred []plan.Action) []string {
	var out []string
	for _, w := range warnings {
		out = append(out, "warning: "+w.String())
	}
	if len(deferred) > 0 {
		out = append(out, fmt.Sprintf("First apply on this machine: not removing %d undeclared package(s)/tap(s). Run apply again to remove them.", len(deferred)))
		for _, a := range deferred {
			line := strings.TrimSuffix(plan.RenderText(plan.Plan{Actions: []plan.Action{a}}), "\n")
			if line == "" {
				continue
			}
			out = append(out, fmt.Sprintf("  would %s (%s)", line, engine.FirstApplyRemoveNote))
		}
	}
	return out
}

// applyAndFinalize applies res.Plan, records it, and (unless skipped, failed
// or cancelled) auto-pushes the config like the CLI does.
func (env *runEnv) applyAndFinalize(res engine.PlanResult, stateDir string, autoPush bool) (engine.ApplyResult, error) {
	m := env.m
	opts := applyOptsFromPlan(
		m.configPath, res, stateDir, env.progress, m.confirmer, env.brewLog, env.brewLog,
		func(phase string) { env.send(phaseMsg{phase: phase}) },
		env.beforeAuth,
	)
	opts.Warn = env.line
	result, applyErr := engine.Apply(env.ctx, env.runner, res.Plan, opts)
	finalErr := engine.FinalizeApply(engine.FinalizeOptions{
		StateDir:             stateDir,
		ConfigDir:            filepath.Dir(m.configPath),
		Manifest:             res.Manifest,
		GenerationID:         res.GenerationID,
		PrunedPaths:          result.PrunedPaths,
		SucceededFileTargets: result.SucceededFileTargets(),
		UnlinkedPaths:        result.UnlinkedPaths,
		Warn:                 env.line,
	}, res.Plan, applyErr)
	if finalErr == nil && autoPush && env.ctx.Err() == nil {
		env.autoPush(res.Manifest)
	}
	return result, finalErr
}

// autoPushFn is engine.AutoPushConfig; tests replace it.
var autoPushFn = engine.AutoPushConfig

func (env *runEnv) autoPush(manifest config.Manifest) {
	res := autoPushFn(env.m.configPath, manifest, time.Now())
	if res.Warning != "" {
		env.line(res.Warning)
	}
	if res.Pushed {
		env.line("config synced to git remote")
	}
}

func runApplyFlow(env *runEnv, stateDir string) {
	res, err := env.planFor(stateDir)
	if err != nil {
		env.done("", err)
		return
	}
	env.reportPlanNotes(res)
	result, err := env.applyAndFinalize(res, stateDir, true)
	env.done(formatApplySummary(result), err)
}

func runRollbackFlow(env *runEnv, stateDir string) {
	res, err := engine.BuildRollbackPlan(env.ctx, engine.RollbackOptions{
		ConfigPath:     env.m.configPath,
		StateDir:       stateDir,
		GenerationID:   env.m.generationID,
		Runner:         env.runner,
		DefaultsRunner: discovery.NewExecDefaultsRunner(),
	})
	if err != nil {
		env.done("", err)
		return
	}
	env.line(fmt.Sprintf("Rolling back to generation %s (created %s); pourover.lua is not changed.", res.GenerationID, res.Generation.CreatedAt))
	env.reportPlanNotes(res)
	// Rollback leaves config as is, so there is nothing to auto-push.
	result, err := env.applyAndFinalize(res, stateDir, false)
	env.done(formatApplySummary(result), err)
}

// selfUpdateFn and currentVersion are seams for the upgrade self-update step.
var (
	selfUpdateFn   = engine.SelfUpdate
	currentVersion = func() string { return version.Version }
)

// upgradeSelfUpdateLines runs the upgrade's self-update step with the same
// rules as the CLI: development builds are skipped, and a failure is only a
// warning (package upgrades continue).
func upgradeSelfUpdateLines(current string, w io.Writer) []string {
	if !selfupdate.IsReleaseVersion(current) {
		return []string{fmt.Sprintf("Skipping self-update: development build (version %q); use Self-update with a release build or `pourover self-update --force`.", current)}
	}
	res, err := selfUpdateFn(selfupdate.Options{Current: current, Stdout: w})
	if err != nil {
		return []string{fmt.Sprintf("warning: self-update failed: %v (continuing with package upgrades)", err)}
	}
	if res.Updated {
		return []string{fmt.Sprintf("pourover %s takes effect on the next run; this upgrade continues with %s.", res.LatestTag, current)}
	}
	return nil
}

func runUpgradeFlow(env *runEnv, stateDir string) {
	env.send(phaseMsg{phase: "self-update"})
	for _, l := range upgradeSelfUpdateLines(currentVersion(), env.brewLog) {
		env.line(l)
	}
	if err := env.ctx.Err(); err != nil {
		env.done("", err)
		return
	}

	env.send(phaseMsg{phase: "brew update"})
	upPlan, err := engine.BuildUpgradePlan(env.ctx, env.m.configPath, env.runner, nil)
	if err != nil {
		env.done("", err)
		return
	}
	env.send(phaseMsg{phase: "upgrade"})
	var upResult engine.UpgradeResult
	var upErr error
	if len(upPlan.Actions) == 0 {
		env.line("No package upgrades.")
	} else {
		upResult, upErr = engine.UpgradePackages(env.ctx, env.runner, upPlan, engine.UpgradeOptions{
			Progress: env.progress,
			Stdout:   env.brewLog,
			Stderr:   env.brewLog,
		})
	}
	if err := env.ctx.Err(); err != nil {
		env.done(formatUpgradeSummary(upResult), errors.Join(upErr, err))
		return
	}

	res, err := env.planFor(stateDir)
	if err != nil {
		env.done(formatUpgradeSummary(upResult), errors.Join(upErr, err))
		return
	}
	env.reportPlanNotes(res)
	env.send(phaseMsg{phase: "apply"})
	applyResult, finalErr := env.applyAndFinalize(res, stateDir, true)
	summary := joinSummaries(formatUpgradeSummary(upResult), formatApplySummary(applyResult))
	env.done(summary, errors.Join(upErr, finalErr))
}

func applyOptsFromPlan(
	configPath string,
	res engine.PlanResult,
	stateDir string,
	progress engine.Progress,
	confirm engine.Confirmer,
	stdout, stderr io.Writer,
	onPhase func(string),
	beforeAuth func(),
) engine.ApplyOptions {
	return engine.ApplyOptions{
		ConfigPath:   configPath,
		ConfigDir:    filepath.Dir(configPath),
		StateDir:     stateDir,
		GenerationID: res.GenerationID,
		Mode:         policy.ResolveModeFromManifest(res.Manifest),
		FileReplace:  policy.ResolveFileReplaceFromManifest(res.Manifest),
		FilesMode:    policy.ResolveFilesModeFromManifest(res.Manifest),
		AutoYes:      false,
		Progress:     progress,
		Confirm:      confirm,
		Stdout:       stdout,
		Stderr:       stderr,
		OnPhase:      onPhase,
		BeforeAuth:   beforeAuth,
	}
}

func joinSummaries(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || p == "No changes." || p == "No upgrades." {
			continue
		}
		out = append(out, strings.TrimPrefix(p, "Done: "))
	}
	if len(out) == 0 {
		return "No changes."
	}
	return "Done: " + strings.Join(out, "; ")
}

// requestCancel cancels the run's context (first Ctrl-C).
func (m RunModel) requestCancel() RunModel {
	m.cancelling = true
	if m.cancel != nil {
		m.cancel()
	}
	if m.confirm.Active {
		m.confirm.Active = false
		// ctx is cancelled, so Answer cannot block.
		if m.confirmer != nil && m.ctx != nil {
			m.confirmer.Answer(false)
		}
	}
	return m
}

func (m RunModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if m.logScrolled {
			m.logTop = clampTop(m.logTop, len(m.lines), m.logRows())
		}
		return m, nil

	case progressLineMsg:
		m.lines = append(m.lines, msg.line)
		if over := len(m.lines) - maxRunLogLines; over > 0 {
			m.lines = m.lines[over:]
			if m.logScrolled {
				m.logTop -= over
				if m.logTop < 0 {
					m.logTop = 0
				}
			}
		}
		return m, waitRunEventCmd(m.events)

	case phaseMsg:
		m.phase = msg.phase
		return m, waitRunEventCmd(m.events)

	case runDoneMsg:
		m.done = true
		m.phase = "done"
		m.summary = msg.summary
		cancelErr := errors.Is(msg.err, context.Canceled)
		m.cancelled = m.cancelling || cancelErr
		m.cancelling = false
		// A cancelled run's error is the cancellation itself; the summary
		// already counts any failures before it.
		if msg.err != nil && !cancelErr {
			m.err = friendlyErr(msg.err)
		}
		if m.cancel != nil {
			m.cancel() // release the context's resources
		}
		return m, nil

	case confirmNeededMsg:
		if m.cancelling || m.done {
			if m.confirmer != nil && m.ctx != nil {
				m.confirmer.Answer(false)
			}
			return m, waitConfirmCmd(m.confirmer)
		}
		m.confirm = ConfirmModel{Prompt: msg.Prompt, Active: true}
		return m, nil

	case tea.KeyMsg:
		key := msg.String()
		if key == "ctrl+c" {
			if m.done || m.cancelling {
				return m, tea.Quit
			}
			return m.requestCancel(), nil
		}

		if m.confirm.Active {
			var answered *bool
			m.confirm, answered = m.confirm.Update(msg)
			if answered != nil {
				if m.confirmer != nil {
					m.confirmer.Answer(*answered)
				}
				// The event reader is still armed; only re-arm the confirm reader.
				return m, waitConfirmCmd(m.confirmer)
			}
		}

		if next, ok := m.scrolled(key); ok {
			return next, nil
		}
		if m.confirm.Active {
			return m, nil
		}

		switch key {
		case "q":
			if m.done {
				return m, tea.Quit
			}
		case "esc":
			if m.done {
				return backHome(m.home, m.width, m.height)
			}
		}
	}
	return m, nil
}

func (m RunModel) scrolled(key string) (RunModel, bool) {
	n := len(m.lines)
	rows := m.logRows()
	top := m.visibleTop()
	next, ok := scrollKey(key, top, n, rows)
	if !ok {
		return m, false
	}
	m.logTop = next
	m.logScrolled = next < maxTop(n, rows)
	return m, true
}

func (m RunModel) visibleTop() int {
	rows := m.logRows()
	if !m.logScrolled {
		return maxTop(len(m.lines), rows)
	}
	return clampTop(m.logTop, len(m.lines), rows)
}

func (m RunModel) title() string {
	switch m.kind {
	case RunUpgrade:
		return "Upgrade"
	case RunRollback:
		return "Rollback"
	default:
		return "Apply"
	}
}

func (m RunModel) header() string {
	var b strings.Builder
	b.WriteString(styleTitle.Render("PourOver"))
	b.WriteString("\n\n")
	title := m.title()
	if m.kind == RunRollback && m.generationID != "" {
		title += " to " + m.generationID
	}
	b.WriteString(styleSummary.Render(title))
	b.WriteString("\n")
	b.WriteString(styleMuted.Render("config: " + m.configPath))
	b.WriteString("\n")
	b.WriteString(styleMuted.Render("phase: " + m.phase))
	b.WriteString("\n\n")
	return b.String()
}

// footer is everything drawn below the log; it always fits, so a confirm
// prompt stays visible however long the log is.
func (m RunModel) footer() string {
	var b strings.Builder
	switch {
	case m.done:
		b.WriteString("\n")
		if m.cancelled {
			b.WriteString(styleWarning.Render("Cancelled — partial results:"))
			b.WriteString("\n")
		}
		if m.summary != "" {
			b.WriteString(runSummaryStyle(m.summary).Render(m.summary))
			b.WriteString("\n")
		}
		if m.err != "" {
			b.WriteString(styleFail.Render("error: " + m.err))
			b.WriteString("\n")
		}
		b.WriteString("\n")
		b.WriteString(styleMuted.Render("↑/↓ scroll · esc back · q quit"))
		b.WriteString("\n")
	case m.confirm.Active:
		b.WriteString("\n")
		b.WriteString(m.confirm.View())
		b.WriteString(styleMuted.Render("ctrl+c cancel run"))
		b.WriteString("\n")
	case m.cancelling:
		b.WriteString("\n")
		b.WriteString(styleWarning.Render("cancelling… (ctrl+c again to quit now)"))
		b.WriteString("\n")
	default:
		b.WriteString("\n")
		b.WriteString(styleMuted.Render("running… · ↑/↓ scroll · ctrl+c cancel"))
		b.WriteString("\n")
	}
	return b.String()
}

func (m RunModel) logRows() int {
	return bodyRows(m.height, m.header(), m.footer())
}

func (m RunModel) View() string {
	var b strings.Builder
	b.WriteString(m.header())
	b.WriteString(renderWindow(m.lines, m.visibleTop(), m.logRows(), m.width))
	b.WriteString(m.footer())
	return b.String()
}

func formatApplySummary(r engine.ApplyResult) string {
	parts := []string{}
	add := func(n int, singular, plural string) {
		if n == 0 {
			return
		}
		label := singular
		if n != 1 {
			label = plural
		}
		parts = append(parts, fmt.Sprintf("%d %s", n, label))
	}
	add(r.Taps, "tap", "taps")
	add(r.AutoUpdate, "autoupdate action", "autoupdate actions")
	add(r.Formulae, "formula", "formulae")
	add(r.Casks, "cask", "casks")
	add(r.Mas, "mas app", "mas apps")
	add(r.PAM, "PAM change", "PAM changes")
	add(r.Removed, "removed", "removed")
	add(r.Defaults, "default", "defaults")
	add(r.Linked, "file", "files")
	add(r.Managed, "managed copy", "managed copies")
	add(r.Templates, "template", "templates")
	add(r.Unlinked, "unlink", "unlinks")
	add(r.Pruned, "prune", "prunes")
	add(r.Renames, "rename note", "rename notes")
	add(r.Skipped, "skipped", "skipped")
	add(r.Failures, "failure", "failures")
	if len(parts) == 0 {
		return "No changes."
	}
	return "Done: " + strings.Join(parts, ", ")
}

func formatUpgradeSummary(r engine.UpgradeResult) string {
	parts := []string{}
	if r.Upgraded > 0 {
		parts = append(parts, fmt.Sprintf("%d upgraded", r.Upgraded))
	}
	if r.Failures > 0 {
		label := "failure"
		if r.Failures != 1 {
			label = "failures"
		}
		parts = append(parts, fmt.Sprintf("%d %s", r.Failures, label))
	}
	if len(parts) == 0 {
		return "No upgrades."
	}
	return "Done: " + strings.Join(parts, ", ")
}
