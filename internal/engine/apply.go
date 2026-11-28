package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/exec"
	"github.com/chasebank87/PourOver/internal/plan"
)

// LargeRemoveThreshold is the number of package removes above which apply
// always asks for confirmation (even in strict uninstall mode) and --yes
// prints a loud warning.
const LargeRemoveThreshold = 20

// Apply runs the reconcile mutation loop for taps, brew autoupdate, formulae, PAM, casks, MAS,
// removes, defaults, declared files, managed copies, templates, unlinks, and
// owned-file prunes. It does not create UI sessions or print summaries;
// frontends pass Progress / Confirmer / writers via opts.
//
// ctx cancellation (e.g. SIGINT) kills running brew/mas subprocesses and stops
// apply before the next action; the result reports what completed and the
// returned error wraps ctx.Err(), so callers should still FinalizeApply.
// Failures are counted whether or not opts.Progress is set.
func Apply(ctx context.Context, runner discovery.Runner, p plan.Plan, opts ApplyOptions) (ApplyResult, error) {
	renames := exec.CaskRenameActions(p)
	skipped := exec.UnsupportedApplyActions(p)
	result := ApplyResult{
		Plan:    p,
		Renames: len(renames),
		Skipped: len(skipped),
	}
	if len(p.Actions) == 0 {
		return result, nil
	}
	// Planning checked these blobs, but one can be damaged or removed while
	// the plan waits for confirmation. Check again before any package or
	// defaults action runs, so a bad blob stops apply before it changes
	// anything rather than at the file phase.
	if opts.StateDir != "" && opts.GenerationID != "" {
		if err := planBlobError(opts.StateDir, opts.GenerationID, p, blobHintApply); err != nil {
			// Count it so summaries report a failure, not "No changes."
			result.Failures++
			return result, err
		}
	}

	configDir := opts.ConfigDir
	if configDir == "" && opts.ConfigPath != "" {
		configDir = filepath.Dir(opts.ConfigPath)
	}

	brewOut := opts.Stderr
	if brewOut == nil {
		brewOut = opts.Stdout
	}
	mutRunner := brewRunnerWithProgress(runner, brewOut, opts.Quiet)
	masRunner := masRunnerWithProgress(opts.MasRunner, brewOut, opts.Quiet)

	counter := newFailureCounter(opts.Progress)
	progress := counter.progress

	total := len(p.Actions) - len(skipped) - len(renames)

	removeMode := opts.Mode
	nRemoves := countPackageRemoves(p)
	if nRemoves > LargeRemoveThreshold && removeMode == config.UninstallModeStrict {
		// A large batch always gets a confirmation, even in strict mode.
		removeMode = config.UninstallModeSafe
	}

	fileOpts := exec.FileApplyOptions{
		ConfigDir:    configDir,
		StateDir:     opts.StateDir,
		GenerationID: opts.GenerationID,
		FileReplace:  opts.FileReplace,
		Now:          opts.Now,
		OnBackup: func(b exec.FileBackup) {
			result.Backups = append(result.Backups, b)
			if opts.StateDir != "" {
				if err := RecordFileBackup(opts.StateDir, b, fileClock(opts.Now)); err != nil {
					warnApply(opts, fmt.Sprintf("warning: record backup of %s: %v", b.Target, err))
				}
			}
		},
	}

	phases := []struct {
		name string
		run  func() error
	}{
		{"taps", func() (err error) {
			result.Taps, err = exec.ApplyTapAdds(ctx, mutRunner, p, progress)
			return err
		}},
		{"autoupdate", func() (err error) {
			result.AutoUpdate, err = exec.ApplyAutoUpdate(ctx, mutRunner, p, progress)
			return err
		}},
		{"formulae", func() (err error) {
			result.Formulae, err = exec.ApplyFormulaInstalls(ctx, mutRunner, p, progress)
			return err
		}},
		{"pam", func() (err error) {
			result.PAM, err = exec.ApplyPAM(ctx, p, exec.PAMApplyOptions{
				SudoLocalPath: opts.PAMSudoLocalPath,
				SudoPath:      opts.PAMSudoPath,
				BeforeAuth:    opts.BeforeAuth,
			}, progress)
			return err
		}},
		{"casks", func() (err error) {
			result.Casks, err = exec.ApplyCaskInstalls(ctx, mutRunner, p, opts.BeforeAuth, progress)
			return err
		}},
		{"mas", func() (err error) {
			result.Mas, err = exec.ApplyMasInstalls(ctx, resolveMasRunner(masRunner), p, progress)
			return err
		}},
		{"removes", func() (err error) {
			result.Removed, err = exec.ApplyRemoves(ctx, mutRunner, resolveMasRunner(masRunner), p, removeMode, confirmRemoves(opts), opts.BeforeAuth, progress)
			return err
		}},
		{"defaults", func() (err error) {
			result.Defaults, err = exec.ApplyDefaultsWrites(ctx, exec.NewExecDefaultsApplier(), p, exec.DefaultsApplyOptions{
				BeforeAuth: opts.BeforeAuth,
			}, progress)
			return err
		}},
		{"links", func() (err error) {
			result.LinkedPaths, err = exec.ApplyFileLinks(ctx, p, fileOpts, progress)
			return err
		}},
		{"managed", func() (err error) {
			result.ManagedPaths, err = exec.ApplyManagedCopies(ctx, p, fileOpts, progress)
			return err
		}},
		{"templates", func() (err error) {
			result.TemplatePaths, err = exec.ApplyTemplateWrites(ctx, p, fileOpts, progress)
			return err
		}},
		{"unlink", func() (err error) {
			result.UnlinkedPaths, err = exec.ApplyFileUnlinks(ctx, p, progress)
			return err
		}},
		{"prune", func() (err error) {
			result.PrunedPaths, err = exec.ApplyFilePrunes(ctx, p, opts.FilesMode, confirmPrunes(opts), progress, fileOpts)
			return err
		}},
	}

	var errs []error
	interrupted := false
	for _, ph := range phases {
		if err := ctx.Err(); err != nil {
			// The phase that saw the cancel may have returned a bare
			// "context canceled"; this line says it once.
			errs = append(dropCtxErrs(errs, err), fmt.Errorf("apply interrupted before %s: %w", ph.name, err))
			interrupted = true
			break
		}
		if opts.OnPhase != nil && total > 0 {
			opts.OnPhase(ph.name)
		}
		if err := counter.track(ph.run); err != nil {
			errs = append(errs, err)
		}
	}
	// A cancel during the last phase (e.g. Ctrl-C at the prune prompt, which
	// reads as "no") must not let the run look successful.
	if err := ctx.Err(); err != nil && !interrupted && !errorsIsCtx(errs, err) {
		errs = append(errs, fmt.Errorf("apply interrupted: %w", err))
	}

	result.Linked = len(result.LinkedPaths)
	result.Managed = len(result.ManagedPaths)
	result.Templates = len(result.TemplatePaths)
	result.Unlinked = len(result.UnlinkedPaths)
	result.Pruned = len(result.PrunedPaths)
	result.Failures = counter.n
	return result, errors.Join(errs...)
}

// failureCounter counts "failed:" progress lines and forwards every line to
// the frontend's Progress (which may be nil, e.g. --quiet).
type failureCounter struct {
	n       int
	forward Progress
}

func newFailureCounter(forward Progress) *failureCounter {
	return &failureCounter{forward: forward}
}

func (c *failureCounter) progress(line string) {
	if strings.HasPrefix(line, "failed:") {
		c.n++
	}
	if c.forward != nil {
		c.forward(line)
	}
}

// track runs one phase. A phase that returns an error without reporting any
// failed: line (e.g. setup errors) still counts as one failure.
func (c *failureCounter) track(run func() error) error {
	before := c.n
	err := run()
	if err != nil && c.n == before {
		c.n++
	}
	return err
}

func countPackageRemoves(p plan.Plan) int {
	n := 0
	for _, a := range p.Actions {
		if IsPackageRemove(a) {
			n++
		}
	}
	return n
}

// errorsIsCtx reports whether some error in errs already wraps ctxErr.
// dropCtxErrs flattens joined phase errors and drops the ones that are only
// ctxErr's message (e.g. "context canceled"), keeping real failures.
func dropCtxErrs(errs []error, ctxErr error) []error {
	var out []error
	for _, e := range errs {
		parts := []error{e}
		if j, ok := e.(interface{ Unwrap() []error }); ok {
			parts = j.Unwrap()
		}
		for _, p := range parts {
			if p != nil && p.Error() != ctxErr.Error() {
				out = append(out, p)
			}
		}
	}
	return out
}

func errorsIsCtx(errs []error, ctxErr error) bool {
	for _, e := range errs {
		if errors.Is(e, ctxErr) {
			return true
		}
	}
	return false
}

func fileClock(now func() time.Time) time.Time {
	if now != nil {
		return now()
	}
	return time.Now()
}

func confirmRemoves(opts ApplyOptions) exec.ConfirmRemoves {
	return func(names []string) bool {
		if opts.RemovesConfirmed {
			return true
		}
		if opts.AutoYes {
			if len(names) > LargeRemoveThreshold {
				warnApply(opts, fmt.Sprintf("WARNING: --yes is uninstalling %d packages without confirmation", len(names)))
			}
			return true
		}
		if opts.Confirm == nil {
			return false
		}
		if opts.BeforePrompt != nil {
			opts.BeforePrompt()
		}
		return opts.Confirm.Confirm(exec.FormatListPrompt("Uninstall undeclared packages", names))
	}
}

// warnApply reports a non-fatal apply warning via opts.Warn, else to the
// brew/mas log writer.
func warnApply(opts ApplyOptions, msg string) {
	if opts.Warn != nil {
		opts.Warn(msg)
		return
	}
	w := opts.Stderr
	if w == nil {
		w = opts.Stdout
	}
	if w != nil {
		fmt.Fprintln(w, msg)
	}
}

func confirmPrunes(opts ApplyOptions) exec.ConfirmPrunes {
	return func(paths []string) bool {
		if opts.AutoYes {
			return true
		}
		if opts.Confirm == nil {
			return false
		}
		if opts.BeforePrompt != nil {
			opts.BeforePrompt()
		}
		return opts.Confirm.Confirm(exec.FormatListPrompt("Remove PourOver-owned undeclared files", paths))
	}
}

func brewRunnerWithProgress(runner discovery.Runner, out io.Writer, quiet bool) discovery.Runner {
	if quiet || out == nil {
		return runner
	}
	if er, ok := runner.(*discovery.ExecRunner); ok {
		styled := discovery.NewBrewStyleWriter(out)
		return er.WithOutput(styled, styled)
	}
	return runner
}

func resolveMasRunner(runner discovery.MasRunner) discovery.MasRunner {
	if runner == nil {
		return discovery.NewExecMasRunner()
	}
	return runner
}

func masRunnerWithProgress(runner discovery.MasRunner, out io.Writer, quiet bool) discovery.MasRunner {
	if runner == nil {
		runner = discovery.NewExecMasRunner()
	}
	if quiet || out == nil {
		return runner
	}
	if er, ok := runner.(*discovery.ExecMasRunner); ok {
		styled := discovery.NewBrewStyleWriter(out)
		return er.WithOutput(styled, styled)
	}
	return runner
}
