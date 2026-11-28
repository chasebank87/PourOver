package commands

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/exec"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/policy"
	"github.com/chasebank87/PourOver/internal/state"
	"github.com/chasebank87/PourOver/internal/ui"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

type applyOptions struct {
	mode         config.UninstallMode
	autoYes      bool
	quiet        bool
	configPath   string
	configDir    string
	stateDir     string
	manifest     config.Manifest
	generationID string
	now          func() time.Time
	// skipAutoPush skips config git auto-push (rollback leaves config as is).
	skipAutoPush bool
	// kind is the history record kind (empty → apply).
	kind state.HistoryKind
	// removalsConfirmed records the one-time opt-in to removing undeclared
	// packages (--prune or a yes to the opt-in prompt) in lock.json.
	removalsConfirmed bool
	// removesConfirmed: the user just confirmed this plan's removes at the
	// opt-in prompt, so apply does not ask again.
	removesConfirmed bool
	// planShown: the full plan was already printed (rollback), so cask
	// rename / unsupported action lines are not listed again afterwards.
	planShown bool
}

func runApply(cmd *cobra.Command, flags applyFlags) error {
	configPath, verbose, asJSON, err := planDisplayOptions(cmd)
	if err != nil {
		return err
	}
	if asJSON && !flags.dryRun {
		return usageErrorf("--json is only supported with apply --dry-run")
	}
	if flags.diff && !flags.dryRun {
		return usageErrorf("--diff is only supported with apply --dry-run (or pourover plan --diff)")
	}
	if err := requireConfigForRun(configPath); err != nil {
		return err
	}
	if verbose {
		ui.Mutedf(cmd.ErrOrStderr(), "using config %s", configPath)
	}

	runner := discovery.NewExecRunner()
	stateDir, err := paths.DefaultStateDir()
	if err != nil {
		return err
	}
	if !flags.dryRun {
		lk, err := engine.AcquireRunLock(stateDir)
		if err != nil {
			return err
		}
		defer lk.Release()
	}
	res, err := engine.PlanFor(cmd.Context(), engine.PlanOptions{
		ConfigPath:             configPath,
		Runner:                 runner,
		DefaultsRunner:         discovery.NewExecDefaultsRunner(),
		StateDir:               stateDir,
		At:                     time.Now(),
		Persist:                !flags.dryRun,
		AllowFirstApplyRemoves: flags.prune,
	})
	if err != nil {
		return err
	}
	printConfigWarnings(cmd.ErrOrStderr(), res.Warnings)

	if flags.dryRun {
		v := newPlanView(res, stateDir, filepath.Dir(configPath), flags.diff)
		v.Title = "apply (dry run)"
		return printPlan(cmd, v, asJSON)
	}
	res, optedIn, err := resolveDeferredRemoves(cmd, stateDir, res, flags.autoYes)
	if err != nil {
		return err
	}

	opts := applyOptions{
		mode:              policy.ResolveModeFromManifest(res.Manifest),
		autoYes:           flags.autoYes,
		quiet:             flags.quiet,
		configPath:        configPath,
		configDir:         filepath.Dir(configPath),
		stateDir:          stateDir,
		manifest:          res.Manifest,
		generationID:      res.GenerationID,
		now:               time.Now,
		removalsConfirmed: flags.prune || optedIn,
		removesConfirmed:  optedIn,
	}
	return executeApply(cmd, runner, res.Plan, opts)
}

// stdinInteractive reports whether prompts can be answered on cmd's stdin
// (a terminal). Tests replace it.
var stdinInteractive = func(cmd *cobra.Command) bool {
	f, ok := cmd.InOrStdin().(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// resolveDeferredRemoves handles removes the plan held back. On an
// interactive terminal (not --yes, not the first apply, not a set the user
// already declined) it asks once whether to remove them now; a yes moves
// them into the plan (optedIn, saved in lock.json by finalize) and a no is
// saved in stateDir's lock.json so the same set is not asked about again.
// Otherwise it lists them with how to remove them. A Ctrl-C at the prompt is
// returned as the context error.
func resolveDeferredRemoves(cmd *cobra.Command, stateDir string, res engine.PlanResult, autoYes bool) (engine.PlanResult, bool, error) {
	if len(res.DeferredRemoves) == 0 {
		return res, false, nil
	}
	errOut := cmd.ErrOrStderr()
	optedIn, err := askDeferredRemoves(cmd, stateDir, res, autoYes)
	if err != nil {
		return res, false, err
	}
	if optedIn {
		return engine.IncludeDeferredRemoves(res), true, nil
	}
	printDeferredRemoves(errOut, res)
	return res, false, nil
}

// askDeferredRemoves asks the one-time removal opt-in when it may be asked
// (see engine.CanOptInDeferredRemoves) and reports a yes. A no is recorded in
// stateDir's lock.json (engine.DeclineDeferredRemoves); failing to record it
// is a warning. A Ctrl-C at the prompt is returned as the context error.
func askDeferredRemoves(cmd *cobra.Command, stateDir string, res engine.PlanResult, autoYes bool) (bool, error) {
	if autoYes || !engine.CanOptInDeferredRemoves(res) || !stdinInteractive(cmd) {
		return false, nil
	}
	errOut := cmd.ErrOrStderr()
	if exec.ConfirmYesContext(cmd.Context(), exec.SharedReader(cmd.InOrStdin()), errOut, engine.DeferredRemovesPrompt(res.DeferredRemoves)) {
		return true, nil
	}
	if err := cmd.Context().Err(); err != nil {
		return false, err
	}
	if stateDir != "" {
		if err := engine.DeclineDeferredRemoves(stateDir, res); err != nil {
			ui.Warnf(errOut, "warning: could not save your answer: %v", err)
		}
	}
	return false, nil
}

// printDeferredRemoves tells the user which removes were held back and how
// to remove them.
func printDeferredRemoves(w io.Writer, res engine.PlanResult) {
	n := len(res.DeferredRemoves)
	if n == 0 {
		return
	}
	if res.FirstApply {
		ui.Warnf(w, "First apply on this machine: %s of undeclared packages held back. Run with --prune to remove them.", plural(n, "removal", "removals"))
	} else {
		ui.Warnf(w, "%s of undeclared packages held back. Run with --prune to remove them (the opt-in is saved for later applies).", plural(n, "removal", "removals"))
	}
	for _, line := range heldBackLines(res.DeferredRemoves) {
		fmt.Fprintln(w, line)
	}
}

func executeApply(cmd *cobra.Command, runner discovery.Runner, p plan.Plan, opts applyOptions) error {
	result, applyErr := runApplyActions(cmd, runner, p, opts)
	errOut := cmd.ErrOrStderr()
	if err := engine.FinalizeApply(engine.FinalizeOptions{
		StateDir:             opts.stateDir,
		ConfigDir:            opts.configDir,
		Manifest:             opts.manifest,
		GenerationID:         opts.generationID,
		PrunedPaths:          result.PrunedPaths,
		SucceededFileTargets: result.SucceededFileTargets(),
		UnlinkedPaths:        result.UnlinkedPaths,
		Now:                  opts.now,
		Warn:                 func(msg string) { ui.Warnf(errOut, "%s", msg) },
		Context:              cmd.Context(),
		Kind:                 opts.kind,
		RemovalsConfirmed:    opts.removalsConfirmed,
	}, p, applyErr); err != nil {
		return err
	}
	if !opts.skipAutoPush && cmd.Context().Err() == nil {
		maybeAutoPushConfig(cmd, opts.configPath, opts.manifest)
	}
	return nil
}

func runApplyActions(cmd *cobra.Command, runner discovery.Runner, p plan.Plan, opts applyOptions) (engine.ApplyResult, error) {
	out := cmd.ErrOrStderr()
	if len(p.Actions) == 0 {
		if opts.planShown {
			// The plan above already said "No changes." (rollback).
			return engine.ApplyResult{Plan: p}, nil
		}
		if ui.Enabled(out, opts.quiet) {
			ui.Header(out, "apply")
			ui.Mutedf(out, "☕ No changes.")
		} else {
			fmt.Fprintln(out, "No changes.")
		}
		return engine.ApplyResult{Plan: p}, nil
	}

	renames := exec.CaskRenameActions(p)
	skipped := exec.UnsupportedApplyActions(p)
	total := len(p.Actions) - len(skipped) - len(renames)

	var session *ui.Session
	var progress engine.Progress
	var brewOut io.Writer = out
	fancy := ui.Enabled(out, opts.quiet)
	if fancy {
		session = ui.NewSession(out, "apply")
		session.Start(total)
		if total > 0 {
			progress = session.ProgressAdapter()
			brewOut = session
		}
	} else {
		if p := applyProgress(out, opts.quiet); p != nil {
			progress = engine.Progress(p)
		}
	}
	// Backups are listed once after the summary (from result.Backups), not
	// as progress steps.
	progress = withoutBackupLines(progress)

	engineOpts := engine.ApplyOptions{
		ConfigPath:   opts.configPath,
		ConfigDir:    opts.configDir,
		StateDir:     opts.stateDir,
		GenerationID: opts.generationID,
		Mode:         opts.mode,
		FileReplace:  policy.ResolveFileReplaceFromManifest(opts.manifest),
		FilesMode:    policy.ResolveFilesModeFromManifest(opts.manifest),
		AutoYes:      opts.autoYes,
		Quiet:        opts.quiet,
		Progress:     progress,
		Confirm:      stdinConfirmer{ctx: cmd.Context(), in: exec.SharedReader(cmd.InOrStdin()), out: out},
		Stdout:       brewOut,
		Stderr:       brewOut,
		Now:          opts.now,
		Warn:         func(msg string) { ui.Warnf(brewOut, "%s", msg) },

		RemovesConfirmed: opts.removesConfirmed,
	}
	if session != nil && total > 0 {
		engineOpts.OnPhase = session.SetPhase
		engineOpts.BeforeAuth = session.PrepareAuth
		engineOpts.BeforePrompt = session.PreparePrompt
	}

	result, err := engine.Apply(cmd.Context(), runner, p, engineOpts)

	n := result.Taps + result.AutoUpdate + result.Formulae + result.Casks + result.Mas + result.PAM + result.Removed + result.Defaults +
		result.Linked + result.Managed + result.Templates + result.Unlinked + result.Pruned

	sum := ui.Summary{
		Taps:       result.Taps,
		AutoUpdate: result.AutoUpdate,
		Formulae:   result.Formulae,
		Casks:      result.Casks,
		Mas:        result.Mas,
		PAM:        result.PAM,
		Removed:    result.Removed,
		Defaults:   result.Defaults,
		Linked:     result.Linked,
		Managed:    result.Managed,
		Templates:  result.Templates,
		Unlinked:   result.Unlinked,
		Pruned:     result.Pruned,
		Renames:    result.Renames,
		Skipped:    result.Skipped,
		Failures:   result.Failures,
	}

	renameNote := 0
	if opts.planShown {
		// The plan above already listed these lines.
		renameNote = len(renames)
		renames, skipped = nil, nil
	}
	if session != nil {
		session.Finish(sum)
		printCaskRenameAdvice(out, renames)
		printUnsupportedActions(out, skipped)
	} else {
		if n > 0 || result.Failures > 0 || result.Skipped > 0 {
			ui.WriteSummary(out, sum, fancy)
		} else if n == 0 && len(skipped) == 0 && len(renames) == 0 && err == nil {
			ui.WriteSummary(out, ui.Summary{}, fancy)
		}
		printCaskRenameAdvice(out, renames)
		printUnsupportedActions(out, skipped)
	}
	if renameNote > 0 {
		printCaskRenameNote(out, renameNote)
	}
	printBackups(out, result.Backups)
	return result, err
}

// withoutBackupLines drops "backed up ..." progress lines (printed once by
// printBackups after the run instead).
func withoutBackupLines(progress engine.Progress) engine.Progress {
	if progress == nil {
		return nil
	}
	return func(line string) {
		if strings.HasPrefix(line, exec.BackupProgressPrefix) {
			return
		}
		progress(line)
	}
}

// printBackups lists the file backups apply made, e.g.
// "backed up ~/.zshrc -> ~/Library/Application Support/.../backups/files/<stamp>/...",
// then a restore hint. The hint only names backups pourover backups restore
// can restore (regular files, directories, symlinks and FIFOs); a backup
// holding a socket or device gets a note instead.
func printBackups(out io.Writer, backups []exec.FileBackup) {
	if len(backups) == 0 {
		return
	}
	var restorable []exec.FileBackup
	for _, b := range backups {
		ui.Mutedf(out, "%s", backupLine(b))
		if err := exec.CopyTreeSupported(b.Path); err != nil {
			ui.Mutedf(out, "  %s cannot be restored with pourover backups restore: %v", paths.DisplayHome(b.Target), err)
			continue
		}
		restorable = append(restorable, b)
	}
	switch len(restorable) {
	case 0:
		return
	case 1:
		ui.Mutedf(out, "Restore with: pourover backups restore %s", paths.DisplayHome(restorable[0].Target))
	default:
		ui.Mutedf(out, "Restore with: pourover backups restore <target>")
	}
}

func backupLine(b exec.FileBackup) string {
	return fmt.Sprintf("%s%s -> %s", exec.BackupProgressPrefix, paths.DisplayHome(b.Target), paths.DisplayHome(b.Path))
}

// stdinConfirmer answers prompts from one shared buffered reader, so several
// prompts in one run (removes, prunes) never lose read-ahead input.
type stdinConfirmer struct {
	ctx context.Context
	in  *bufio.Reader
	out io.Writer
}

func (c stdinConfirmer) Confirm(prompt string) bool {
	return exec.ConfirmYesContext(c.ctx, c.in, c.out, prompt)
}

func printCaskRenameAdvice(out io.Writer, renames []plan.Action) {
	if len(renames) == 0 {
		return
	}
	fancy := ui.Enabled(out, false)
	for _, a := range renames {
		line := strings.TrimSuffix(plan.RenderText(plan.Plan{Actions: []plan.Action{a}}), "\n")
		line = "  " + line
		if fancy {
			line = ui.Warning().Render(line)
		}
		fmt.Fprintln(out, line)
	}
	printCaskRenameNote(out, len(renames))
}

func printCaskRenameNote(out io.Writer, n int) {
	fancy := ui.Enabled(out, false)
	note := fmt.Sprintf("☕ Update packages.lua to use the new cask names (%d).", n)
	if fancy {
		ui.Warnf(out, "%s", note)
		return
	}
	fmt.Fprintln(out, note)
}

func printUnsupportedActions(out io.Writer, skipped []plan.Action) {
	fancy := ui.Enabled(out, false)
	for _, a := range skipped {
		line := strings.TrimSuffix(plan.RenderText(plan.Plan{Actions: []plan.Action{a}}), "\n")
		line = "  " + line
		if fancy {
			line = ui.Warning().Render(line)
		}
		fmt.Fprintln(out, line)
	}
}

func applyProgress(out io.Writer, quiet bool) exec.Progress {
	if quiet {
		return nil
	}
	return func(line string) {
		fmt.Fprintf(out, "☕ %s\n", line)
	}
}
