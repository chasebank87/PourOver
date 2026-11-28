package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/exec"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/policy"
	"github.com/chasebank87/PourOver/internal/state"
	"github.com/chasebank87/PourOver/internal/ui"
	"github.com/spf13/cobra"
)

// NewHistoryCmd returns the history subcommand.
func NewHistoryCmd() *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "history",
		Short: "List past apply runs (newest first)",
		Long: `List recorded apply attempts from the state directory, newest first,
with their outcome and action count. Use --json for the full records,
including each run's actions.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runHistory(cmd, limit)
		},
	}
	cmd.Flags().IntVarP(&limit, "limit", "n", 0, "show at most this many entries (0 = all)")
	return markJSON(cmd)
}

type historyEntryJSON struct {
	File string `json:"file"`
	state.HistoryEntry
}

func runHistory(cmd *cobra.Command, limit int) error {
	if limit < 0 {
		return usageErrorf("--limit must be >= 0")
	}
	stateDir, err := paths.DefaultStateDir()
	if err != nil {
		return err
	}
	records, err := engine.ListHistory(stateDir)
	if err != nil {
		return err
	}
	if limit > 0 && len(records) > limit {
		records = records[:limit]
	}
	return printHistory(cmd.OutOrStdout(), records, jsonFlag(cmd))
}

func printHistory(out io.Writer, records []engine.HistoryRecord, asJSON bool) error {
	if asJSON {
		doc := struct {
			Entries []historyEntryJSON `json:"entries"`
		}{Entries: make([]historyEntryJSON, 0, len(records))}
		for _, r := range records {
			doc.Entries = append(doc.Entries, historyEntryJSON{File: r.File, HistoryEntry: r.Entry})
		}
		data, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(data))
		return nil
	}
	if len(records) == 0 {
		fmt.Fprintln(out, "No apply history yet.")
		return nil
	}
	for _, r := range records {
		e := r.Entry
		status := "ok"
		if !e.Success {
			status = "FAIL"
		}
		kind := string(e.Kind)
		if kind == "" {
			kind = string(state.HistoryKindApply)
		}
		line := fmt.Sprintf("[%s] %s  %-8s %s", status, e.Timestamp, kind, plural(e.ActionCount, "action", "actions"))
		if e.GenerationID != "" {
			line += "  gen " + e.GenerationID
		}
		if e.Error != "" {
			line += "  " + tildeHomeText(e.Error)
		}
		fmt.Fprintln(out, line)
	}
	return nil
}

// NewGenerationsCmd returns the generations parent command.
func NewGenerationsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "generations",
		Short: "Inspect stored activation generations",
		Long: `Inspect stored activation generations. With no subcommand it runs
generations list.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return groupRunE(cmd, args)
			}
			return runGenerationsList(cmd)
		},
	}
	cmd.AddCommand(markJSON(&cobra.Command{
		Use:   "list",
		Short: "List stored generations (newest first; * marks the current one, - one never applied)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGenerationsList(cmd)
		},
	}))
	return markJSON(cmd)
}

func runGenerationsList(cmd *cobra.Command) error {
	stateDir, err := paths.DefaultStateDir()
	if err != nil {
		return err
	}
	gens, err := engine.ListGenerations(stateDir)
	if err != nil {
		return err
	}
	return printGenerations(cmd.OutOrStdout(), gens, jsonFlag(cmd))
}

func printGenerations(out io.Writer, gens []engine.GenerationInfo, asJSON bool) error {
	if asJSON {
		doc := struct {
			Generations []engine.GenerationInfo `json:"generations"`
		}{Generations: gens}
		if doc.Generations == nil {
			doc.Generations = []engine.GenerationInfo{}
		}
		data, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(data))
		return nil
	}
	if len(gens) == 0 {
		fmt.Fprintln(out, "No generations stored yet (pourover apply or pourover build creates one).")
		return nil
	}
	marked := false
	for _, g := range gens {
		mark := " "
		switch {
		case g.Current:
			mark = "*"
		case !g.Activated:
			mark = "-"
		}
		marked = marked || mark != " "
		fmt.Fprintf(out, "%s %s  %s  %s, %s, %d mas, %s\n",
			mark, g.ID, g.CreatedAt, plural(g.Formulae, "formula", "formulae"), plural(g.Casks, "cask", "casks"),
			g.Mas, plural(g.Files, "file", "files"))
	}
	if marked {
		fmt.Fprintln(out, generationsLegend)
	}
	return nil
}

// generationsLegend explains the generations list markers.
const generationsLegend = "(* = current, - = never applied)"

// NewRollbackCmd returns the rollback subcommand.
func NewRollbackCmd() *cobra.Command {
	var flags rollbackFlags
	cmd := &cobra.Command{
		Use:   "rollback [generation-id]",
		Short: "Re-activate a stored generation (default: the previously applied one)",
		Long: `Rollback re-applies a stored generation's frozen packages, macOS settings
and file contents through the normal apply path: the plan is shown, then you
confirm (unless --yes). Use --dry-run to only show the plan, and
--dry-run --diff to also see unified diffs of the file changes.

Without an id, the target is the most recent generation that was applied
successfully before the current one (never a build-only or failed one). An
explicit id may name any stored generation.

Packages are reconciled to that generation's package list at their current
versions (no downgrades), so packages added since then may be removed
(following policy.uninstall_mode and the removal opt-in, see apply --help).
macOS defaults declared there are written again; defaults it does not declare
keep their current values. pourover.lua is not changed: the next pourover
apply returns to your current config. See pourover generations list for ids.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				flags.id = args[0]
			}
			return runRollback(cmd, discovery.NewExecRunner(), flags)
		},
	}
	cmd.Flags().BoolVar(&flags.dryRun, "dry-run", false, "show the rollback plan without changing anything")
	cmd.Flags().BoolVar(&flags.autoYes, "yes", false, "skip confirmation prompts")
	cmd.Flags().BoolVarP(&flags.quiet, "quiet", "q", false, "suppress per-action progress output")
	cmd.Flags().BoolVar(&flags.prune, "prune", false, "also remove installed packages/taps/apps the generation does not declare: removes held-back undeclared packages and saves the opt-in")
	cmd.Flags().BoolVar(&flags.diff, "diff", false, "with --dry-run, show unified diffs of file and template changes")
	return markJSON(cmd)
}

type rollbackFlags struct {
	id      string
	dryRun  bool
	autoYes bool
	quiet   bool
	prune   bool
	diff    bool
}

func runRollback(cmd *cobra.Command, runner discovery.Runner, flags rollbackFlags) error {
	configPath, verbose, asJSON, err := planDisplayOptions(cmd)
	if err != nil {
		return err
	}
	if asJSON && !flags.dryRun {
		return usageErrorf("--json is only supported with rollback --dry-run")
	}
	if flags.diff && !flags.dryRun {
		return usageErrorf("--diff is only supported with rollback --dry-run")
	}
	stateDir, err := paths.DefaultStateDir()
	if err != nil {
		return err
	}
	if verbose {
		ui.Mutedf(cmd.ErrOrStderr(), "state dir %s", stateDir)
	}
	if !flags.dryRun {
		lk, err := engine.AcquireRunLock(stateDir)
		if err != nil {
			return err
		}
		defer lk.Release()
	}
	return rollbackWith(cmd, runner, configPath, stateDir, flags, asJSON)
}

// rollbackWith plans and (unless dry run) applies the rollback against stateDir.
func rollbackWith(cmd *cobra.Command, runner discovery.Runner, configPath, stateDir string, flags rollbackFlags, asJSON bool) error {
	res, err := engine.BuildRollbackPlan(cmd.Context(), engine.RollbackOptions{
		ConfigPath:             configPath,
		StateDir:               stateDir,
		GenerationID:           flags.id,
		Runner:                 runner,
		DefaultsRunner:         discovery.NewExecDefaultsRunner(),
		AllowFirstApplyRemoves: flags.prune,
	})
	if err != nil {
		return err
	}
	errOut := cmd.ErrOrStderr()
	ui.Mutedf(errOut, "Rolling back to generation %s (created %s).", res.GenerationID, res.Generation.CreatedAt)
	if res.NeverActivated {
		ui.Warnf(errOut, "warning: generation %s was never applied successfully (built only, or its apply failed).", res.GenerationID)
	}
	view := newPlanView(res, stateDir, filepath.Dir(configPath), flags.diff && flags.dryRun)
	view.Title = "rollback"
	if flags.dryRun {
		view.Title = "rollback (dry run)"
	}
	if err := printPlan(cmd, view, asJSON); err != nil {
		return err
	}
	if flags.dryRun {
		if !asJSON {
			ui.Mutedf(errOut, "%s", engine.RollbackLimitsNote)
		}
		return nil
	}
	// The plan above already listed held-back removes; only offer the
	// one-time opt-in here (no second list).
	optedIn, err := askDeferredRemoves(cmd, stateDir, res, flags.autoYes)
	if err != nil {
		return err
	}
	if optedIn {
		res = engine.IncludeDeferredRemoves(res)
	}
	if len(res.Plan.Actions) > 0 {
		ui.Mutedf(errOut, "%s", engine.RollbackLimitsNote)
	}
	if len(res.Plan.Actions) > 0 && !flags.autoYes {
		if !exec.ConfirmYesContext(cmd.Context(), exec.SharedReader(cmd.InOrStdin()), errOut, fmt.Sprintf("Roll back to generation %s?", res.GenerationID)) {
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			return fmt.Errorf("rollback cancelled")
		}
	}
	return executeApply(cmd, runner, res.Plan, applyOptions{
		mode:              policy.ResolveModeFromManifest(res.Manifest),
		autoYes:           flags.autoYes,
		quiet:             flags.quiet,
		configPath:        configPath,
		configDir:         filepath.Dir(configPath),
		stateDir:          stateDir,
		manifest:          res.Manifest,
		generationID:      res.GenerationID,
		now:               time.Now,
		skipAutoPush:      true,
		kind:              state.HistoryKindRollback,
		removalsConfirmed: flags.prune || optedIn,
		removesConfirmed:  optedIn,
		planShown:         true,
	})
}
