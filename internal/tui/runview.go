package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/engine"
	pexec "github.com/chasebank87/PourOver/internal/exec"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/policy"
	"github.com/chasebank87/PourOver/internal/selfupdate"
	"github.com/chasebank87/PourOver/internal/state"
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

	// review is the plan awaiting confirmation (RunApply and RunRollback).
	// The engine goroutine holds the run lock and waits on approve, then
	// applies exactly review.res (plus the held-back removes when the user
	// opted in with p): the plan the user saw.
	review *applyReview
	// approve carries the review answer to the engine goroutine (buffered).
	approve chan reviewAnswer
	// decided: the review was answered; declined: the answer was no (return
	// home once the run goroutine ends).
	decided  bool
	declined bool
	// quitOnDone: the review was left with q/ctrl+c; quit once the run
	// goroutine has finished the decline cleanup (runDoneMsg) instead of
	// returning.
	quitOnDone bool
	// onDeclined, when set, is where a declined review returns (e.g. the
	// History → Generations tab a rollback was opened from); nil is Home.
	onDeclined func(width, height int) (tea.Model, tea.Cmd)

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
		approve:    make(chan reviewAnswer, 1),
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

// applyReview is a stored apply plan shown for confirmation.
type applyReview struct {
	res      engine.PlanResult
	diffs    []plan.FileDiff
	showDiff bool
	top      int
	diffTop  int
	// canOptIn: p may include the held-back removes (see
	// canOptInAtReview); optIn: the user toggled them in.
	canOptIn bool
	optIn    bool
}

// shown is the plan the review displays and, on a yes, applies: res with
// the held-back removes moved in when the user opted in.
func (r *applyReview) shown() engine.PlanResult {
	if r.optIn {
		return engine.IncludeDeferredRemoves(r.res)
	}
	return r.res
}

// reviewAnswer is the user's answer at the review: yes applies; optIn also
// removes the held-back packages (saved like apply --prune).
type reviewAnswer struct {
	yes   bool
	optIn bool
}

// applyReviewMsg hands the planned apply to the view for confirmation.
type applyReviewMsg struct {
	res   engine.PlanResult
	diffs []plan.FileDiff
}

// nothingToApply is the summary of an apply whose plan is empty.
const nothingToApply = "Nothing to apply."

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
	// removesConfirmed: the user opted in to the held-back removes at the
	// review, so apply does not ask about them again.
	removesConfirmed bool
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
	env.progress = func(line string) { env.line(displayBackupLine(line)) }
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

// applyAndFinalize applies res.Plan, records it as a kind run, and (unless
// skipped, failed or cancelled) auto-pushes the config like the CLI does.
func (env *runEnv) applyAndFinalize(res engine.PlanResult, stateDir string, autoPush bool, kind state.HistoryKind) (engine.ApplyResult, error) {
	m := env.m
	opts := applyOptsFromPlan(
		m.configPath, res, stateDir, env.progress, m.confirmer, env.brewLog, env.brewLog,
		func(phase string) { env.send(phaseMsg{phase: phase}) },
		env.beforeAuth,
	)
	opts.Warn = env.line
	opts.RemovesConfirmed = env.removesConfirmed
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
		Context:              env.ctx,
		Kind:                 kind,
		RemovalsConfirmed:    env.removesConfirmed,
	}, res.Plan, applyErr)
	for _, l := range backupsRestoreLines(result.Backups) {
		env.line(l)
	}
	if finalErr == nil && autoPush && env.ctx.Err() == nil {
		env.autoPush(res.Manifest)
	}
	return result, finalErr
}

// backupsRestoreHint follows the "backed up …" lines of a run.
const backupsRestoreHint = "Restore replaced files from Backup/Restore → File backups (or `pourover backups restore <target>`)."

// copyTreeSupportedFn is exec.CopyTreeSupported; tests replace it.
var copyTreeSupportedFn = pexec.CopyTreeSupported

// backupsRestoreLines follows a run's "backed up …" lines: a note for each
// backup restore cannot copy back (a socket or device), and the restore
// hint when at least one backup can be restored.
func backupsRestoreLines(backups []pexec.FileBackup) []string {
	var out []string
	restorable := false
	for _, b := range backups {
		if err := copyTreeSupportedFn(b.Path); err != nil {
			out = append(out, fmt.Sprintf("%s cannot be restored with pourover backups restore (%v); its backup is at %s", paths.DisplayHome(b.Target), err, paths.DisplayHome(b.Path)))
			continue
		}
		restorable = true
	}
	if restorable {
		out = append(out, backupsRestoreHint)
	}
	return out
}

// displayBackupLine shows the paths of a "backed up <target> -> <backup>"
// progress line with ~ for $HOME; other lines are returned unchanged.
func displayBackupLine(line string) string {
	rest, ok := strings.CutPrefix(line, pexec.BackupProgressPrefix)
	if !ok {
		return line
	}
	i := strings.LastIndex(rest, " -> ")
	if i < 0 {
		return line
	}
	return pexec.BackupProgressPrefix + paths.DisplayHome(rest[:i]) + " -> " + paths.DisplayHome(rest[i+len(" -> "):])
}

// applyPlanForFn plans the apply (stored generation); rollbackPlanForFn
// plans a rollback; applyPlanFn applies and finalizes a reviewed plan as a
// kind run. Tests replace them.
var (
	applyPlanForFn = func(env *runEnv, stateDir string) (engine.PlanResult, error) {
		return env.planFor(stateDir)
	}
	rollbackPlanForFn = func(env *runEnv, stateDir string) (engine.PlanResult, error) {
		return engine.BuildRollbackPlan(env.ctx, engine.RollbackOptions{
			ConfigPath:     env.m.configPath,
			StateDir:       stateDir,
			GenerationID:   env.m.generationID,
			Runner:         env.runner,
			DefaultsRunner: discovery.NewExecDefaultsRunner(),
		})
	}
	applyPlanFn = func(env *runEnv, res engine.PlanResult, stateDir string, kind state.HistoryKind) (engine.ApplyResult, error) {
		// Rollback leaves config as is, so there is nothing to auto-push.
		return env.applyAndFinalize(res, stateDir, kind != state.HistoryKindRollback, kind)
	}
)

// awaitApproval blocks until the review is answered (or the run cancelled).
func (env *runEnv) awaitApproval() reviewAnswer {
	select {
	case ans := <-env.m.approve:
		if env.ctx.Err() != nil {
			return reviewAnswer{}
		}
		return ans
	case <-env.ctx.Done():
		return reviewAnswer{}
	}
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

// runApplyFlow plans once (storing the generation), shows that plan for
// review, and applies the same plan after a yes. The run lock is held from
// planning to finalize, so no other run can change state in between. An
// empty plan is not reviewed but still finalized, like the CLI (the
// generation is activated and history recorded). A declined review removes
// the generation the plan just stored.
func runApplyFlow(env *runEnv, stateDir string) {
	env.send(phaseMsg{phase: "planning"})
	before := storedGenerationIDs(stateDir)
	res, err := applyPlanForFn(env, stateDir)
	if err != nil {
		env.done("", err)
		return
	}
	if len(res.Plan.Actions) == 0 && !canOptInAtReview(res) {
		env.reportPlanNotes(res)
		env.send(phaseMsg{phase: "apply"})
		_, err := applyPlanFn(env, res, stateDir, state.HistoryKindApply)
		env.done(nothingToApply, err)
		return
	}
	reviewAndApply(env, stateDir, res, state.HistoryKindApply, func() {
		if err := discardNewGeneration(stateDir, res.GenerationID, before); err != nil {
			env.line("warning: " + err.Error())
		}
	})
}

// runRollbackFlow plans the rollback once under the run lock, shows it for
// review (always: confirming re-activates the generation even when nothing
// changes) and applies exactly that plan after a yes.
func runRollbackFlow(env *runEnv, stateDir string) {
	env.send(phaseMsg{phase: "planning"})
	res, err := rollbackPlanForFn(env, stateDir)
	if err != nil {
		env.done("", err)
		return
	}
	env.line(fmt.Sprintf("Rolling back to generation %s (created %s); pourover.lua is not changed.", res.GenerationID, res.Generation.CreatedAt))
	reviewAndApply(env, stateDir, res, state.HistoryKindRollback, nil)
}

// reviewAndApply sends res for review, waits for the answer and, on a yes,
// records an opt-in to the held-back removes (engine.OptInDeferredRemoves,
// as apply --prune does) and applies the reviewed plan as a kind run. On a
// no it calls onDecline (when set) and ends the run without applying.
func reviewAndApply(env *runEnv, stateDir string, res engine.PlanResult, kind state.HistoryKind, onDecline func()) {
	diffs := planFileDiffsFn(res, stateDir, filepath.Dir(env.m.configPath))
	env.send(applyReviewMsg{res: res, diffs: diffs})
	ans := env.awaitApproval()
	if !ans.yes {
		if onDecline != nil {
			onDecline()
		}
		env.done("", env.ctx.Err())
		return
	}
	if ans.optIn && canOptInAtReview(res) {
		opted, err := optInDeferredRemovesFn(stateDir, res)
		if err != nil {
			env.done("", fmt.Errorf("save removal opt-in: %w", err))
			return
		}
		res = opted
		env.removesConfirmed = true
	}
	env.send(phaseMsg{phase: "apply"})
	result, err := applyPlanFn(env, res, stateDir, kind)
	summary := formatApplySummary(result)
	if kind == state.HistoryKindRollback && err == nil && len(res.Plan.Actions) == 0 {
		// Finalize still re-points current at the generation.
		summary = fmt.Sprintf("Re-activated generation %s (no file or package changes).", res.GenerationID)
	}
	env.done(summary, err)
}

// canOptInAtReview reports whether the review offers p (include the
// held-back removes). Unlike engine.CanOptInDeferredRemoves it ignores a
// saved "no" (RemovalsDeclined): pressing p is an explicit opt-in, which a
// yes records with engine.OptInDeferredRemoves (clearing the saved no).
func canOptInAtReview(res engine.PlanResult) bool {
	return len(res.DeferredRemoves) > 0 && !res.FirstApply
}

// optInDeferredRemovesFn is engine.OptInDeferredRemoves; tests replace it.
var optInDeferredRemovesFn = engine.OptInDeferredRemoves

// storedGenerationIDs is the set of generation ids stored in stateDir (nil
// when it cannot be read).
func storedGenerationIDs(stateDir string) map[string]struct{} {
	ids, err := generation.ListIDs(stateDir)
	if err != nil {
		return nil
	}
	out := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out
}

// discardNewGeneration removes generation id after a declined review when
// the plan just created it: it was not stored before planning (before), is
// not the current generation and no run ever activated it. A reused or
// activated generation is kept. Callers hold the run lock.
func discardNewGeneration(stateDir, id string, before map[string]struct{}) error {
	if before == nil || id == "" || id != filepath.Base(id) || id == "." || id == ".." {
		return nil
	}
	if _, ok := before[id]; ok {
		return nil
	}
	if cur, err := generation.Current(stateDir); err != nil || cur == id {
		return nil
	}
	acts, err := engine.ListActivations(stateDir)
	if err != nil {
		return nil
	}
	for _, a := range acts {
		if a.GenerationID == id {
			return nil
		}
	}
	if err := os.RemoveAll(generation.Dir(stateDir, id)); err != nil {
		return fmt.Errorf("remove unapplied generation %s: %w", id, err)
	}
	return nil
}

// selfUpdateFn, homebrewManagedFn and currentVersion are seams for the
// upgrade self-update step.
var (
	selfUpdateFn      = engine.SelfUpdate
	homebrewManagedFn = selfupdate.HomebrewManaged
	currentVersion    = func() string { return version.Version }
)

// upgradeSelfUpdateLines runs the upgrade's self-update step with the same
// rules as the CLI: development builds are skipped, and a failure is only a
// warning (package upgrades continue). A Homebrew-managed install is left to
// the package step, which upgrades the pourover formula with brew.
func upgradeSelfUpdateLines(current string, w io.Writer) []string {
	if homebrewManagedFn() {
		return nil
	}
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

// upgradeOptions streams upgrade output into the run log and hands the
// terminal to sudo before cask upgrades (the same handoff as apply).
func (env *runEnv) upgradeOptions() engine.UpgradeOptions {
	return engine.UpgradeOptions{
		Progress:   env.progress,
		Stdout:     env.brewLog,
		Stderr:     env.brewLog,
		BeforeAuth: env.beforeAuth,
	}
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
	upPlan, err := engine.BuildUpgradePlan(env.ctx, env.m.configPath, env.runner, nil, engine.UpgradePlanOptions{
		IncludeSelf: true,
		Warn: func(msg string) {
			env.line("warning: " + msg)
		},
	})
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
		upResult, upErr = engine.UpgradePackages(env.ctx, env.runner, upPlan, env.upgradeOptions())
		if engine.UpgradesSelf(upPlan) && upResult.Failures == 0 && upErr == nil {
			env.line(selfupdate.HomebrewUpgradedNote)
		}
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
	applyResult, finalErr := env.applyAndFinalize(res, stateDir, true, state.HistoryKindUpgrade)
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

	case applyReviewMsg:
		if m.cancelling {
			// Cancelled while planning: the engine sees ctx and stops.
			return m, waitRunEventCmd(m.events)
		}
		m.review = &applyReview{res: msg.res, diffs: msg.diffs, canOptIn: canOptInAtReview(msg.res)}
		m.phase = "review"
		return m, waitRunEventCmd(m.events)

	case runDoneMsg:
		if m.declined {
			// The user said no at the review: nothing ran, and the decline
			// cleanup (discarding the generation the plan stored) is done.
			if m.cancel != nil {
				m.cancel()
			}
			if m.quitOnDone {
				return m, tea.Quit
			}
			if m.onDeclined != nil {
				return m.onDeclined(m.width, m.height)
			}
			return backHome(m.home, m.width, m.height)
		}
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
		if m.reviewing() {
			return m.updateReview(key)
		}
		if m.declined {
			// Waiting for the run goroutine to finish the decline cleanup
			// and release the lock; ctrl+c quits without waiting.
			if key == "ctrl+c" {
				return m, tea.Quit
			}
			return m, nil
		}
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

// reviewing reports whether the apply plan is shown awaiting a yes/no.
func (m RunModel) reviewing() bool {
	return m.review != nil && !m.decided && !m.done
}

// answerReview sends the review answer to the engine goroutine once.
func (m RunModel) answerReview(yes bool) RunModel {
	if m.decided {
		return m
	}
	m.decided = true
	m.declined = !yes
	ans := reviewAnswer{yes: yes, optIn: yes && m.review != nil && m.review.canOptIn && m.review.optIn}
	if m.approve != nil {
		m.approve <- ans // buffered; read once by awaitApproval
	}
	if yes {
		m.phase = "apply"
	}
	return m
}

// updateReview handles keys on the review: y/enter apply, n/esc back (esc
// first closes the diff view), d toggles file diffs, p toggles the held-back
// removes (when they may be opted in), arrows scroll, q/ctrl+c quit without
// applying (once the decline cleanup is done; see quitOnDone).
func (m RunModel) updateReview(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "y", "Y", "enter":
		return m.answerReview(true), nil
	case "esc":
		if m.review.showDiff {
			r := *m.review
			r.showDiff = false
			m.review = &r
			return m, nil
		}
		return m.answerReview(false), nil
	case "n", "N":
		return m.answerReview(false), nil
	case "p":
		if !m.review.canOptIn {
			return m, nil
		}
		r := *m.review
		r.optIn = !r.optIn
		r.top = 0
		m.review = &r
		return m, nil
	case "q", "ctrl+c":
		// Quit only after the run goroutine has discarded the generation
		// the plan stored (runDoneMsg), so nothing is left half done.
		m = m.answerReview(false)
		m.quitOnDone = true
		return m, nil
	case "d":
		r := *m.review
		r.showDiff = !r.showDiff
		m.review = &r
		return m, nil
	}
	r := *m.review
	n, rows := len(m.reviewLines()), m.logRows()
	if r.showDiff {
		if top, ok := scrollKey(key, r.diffTop, n, rows); ok {
			r.diffTop = top
		}
	} else if top, ok := scrollKey(key, r.top, n, rows); ok {
		r.top = top
	}
	m.review = &r
	return m, nil
}

// reviewLines is the review body: the plan with its notes, or its diffs.
func (m RunModel) reviewLines() []string {
	r := m.review
	if r == nil {
		return nil
	}
	if r.showDiff {
		return diffLines(r.diffs)
	}
	res := r.shown()
	var lines []string
	if m.kind == RunRollback {
		lines = append(lines, styleMuted.Render(fmt.Sprintf("generation %s (created %s)", res.GenerationID, res.Generation.CreatedAt)), "")
		if len(res.Plan.Actions) == 0 {
			lines = append(lines, styleSuccess.Render("no changes: live state already matches this generation; confirming re-activates it."))
		}
	}
	lines = append(lines, planActionLines(res.Plan)...)
	if notes := planNoteLines(res.Warnings, res.DeferredRemoves); len(notes) > 0 {
		lines = append(lines, "")
		for _, n := range notes {
			lines = append(lines, styleWarning.Render(n))
		}
	}
	if r.optIn {
		lines = append(lines, "", styleWarning.Render(optInNote))
	}
	if m.kind == RunRollback {
		lines = append(lines, "", styleMuted.Render(engine.RollbackLimitsNote))
	}
	return lines
}

// optInNote explains what p (include held-back removes) saves.
const optInNote = "Held-back removals included. Applying saves the opt-in (like apply --prune): later applies remove undeclared packages per policy.uninstall_mode."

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
	if m.reviewing() {
		label := "Review — " + plural(len(m.review.shown().Plan.Actions), "action", "actions")
		if m.review.showDiff {
			label += " · file diffs"
		}
		b.WriteString(styleWarning.Render(label))
		b.WriteString("\n\n")
	}
	return b.String()
}

// footer is everything drawn below the log; it always fits, so a confirm
// prompt stays visible however long the log is.
func (m RunModel) footer() string {
	var b strings.Builder
	switch {
	case m.reviewing():
		r := m.review
		shown := r.shown()
		b.WriteString("\n")
		b.WriteString(styleSummary.Render(planSummaryText(shown.Plan)))
		b.WriteString("\n")
		if n := len(shown.DeferredRemoves); n > 0 {
			b.WriteString(styleWarning.Render(heldBackSummary(n)))
			b.WriteString("\n")
		}
		if m.kind == RunRollback && shown.NeverActivated {
			b.WriteString(styleWarning.Render(fmt.Sprintf("warning: generation %s was never applied successfully (built only, or its apply failed).", shown.GenerationID)))
			b.WriteString("\n")
		}
		b.WriteString("\n")
		question, yes := "Apply these changes?", "y/enter apply"
		if m.kind == RunRollback {
			question, yes = fmt.Sprintf("Roll back to generation %s?", shown.GenerationID), "y/enter roll back"
		}
		b.WriteString(styleSummary.Render(question))
		b.WriteString("\n")
		keys := []string{yes, "n/esc back"}
		if r.showDiff {
			keys = []string{yes, "n back", "esc plan"}
		}
		keys = append(keys, diffToggleLabel(r.showDiff))
		if r.canOptIn {
			if r.optIn {
				keys = append(keys, "p hold removals back")
			} else {
				keys = append(keys, "p include removals")
			}
		}
		keys = append(keys, "↑/↓ scroll", "q quit")
		b.WriteString(styleMuted.Render(strings.Join(keys, " · ")))
		b.WriteString("\n")
	case m.declined && m.quitOnDone:
		b.WriteString("\n")
		b.WriteString(styleWarning.Render("cancelling… (ctrl+c again to quit now)"))
		b.WriteString("\n")
	case m.declined:
		b.WriteString("\n")
		b.WriteString(styleMuted.Render("not applied; returning…"))
		b.WriteString("\n")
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
	if m.reviewing() {
		top := m.review.top
		if m.review.showDiff {
			top = m.review.diffTop
		}
		b.WriteString(renderWindow(m.reviewLines(), top, m.logRows(), m.width))
		b.WriteString(m.footer())
		return b.String()
	}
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
