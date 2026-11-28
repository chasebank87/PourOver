package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/ui"
	"github.com/spf13/cobra"
)

// showPlan loads config, discovers state, builds a preview plan (no stored
// generation), and prints it.
func showPlan(cmd *cobra.Command, runner discovery.Runner, flags planFlags) error {
	configPath, verbose, asJSON, err := planDisplayOptions(cmd)
	if err != nil {
		return err
	}
	if err := requireConfigForRun(configPath); err != nil {
		return err
	}
	if verbose {
		ui.Mutedf(cmd.ErrOrStderr(), "using config %s", configPath)
	}

	stateDir, err := paths.DefaultStateDir()
	if err != nil {
		return err
	}
	res, err := engine.PlanFor(cmd.Context(), engine.PlanOptions{
		ConfigPath:             configPath,
		Runner:                 runner,
		DefaultsRunner:         discovery.NewExecDefaultsRunner(),
		StateDir:               stateDir,
		At:                     time.Now(),
		AllowFirstApplyRemoves: flags.prune,
	})
	if err != nil {
		return err
	}
	printConfigWarnings(cmd.ErrOrStderr(), res.Warnings)
	if err := printPlan(cmd, newPlanView(res, stateDir, filepath.Dir(configPath), flags.diff), asJSON); err != nil {
		return err
	}
	if flags.exitCode && len(res.Plan.Actions) > 0 {
		return &ExitCodeError{Code: 2}
	}
	return nil
}

func requireConfigForRun(configPath string) error {
	if _, err := os.Stat(configPath); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("config not found at %s (run `pourover init` to scaffold)", configPath)
		}
		return fmt.Errorf("config file: %w", err)
	}
	return nil
}

func planDisplayOptions(cmd *cobra.Command) (configPath string, verbose, asJSON bool, err error) {
	root := cmd.Root()
	verbose, err = root.PersistentFlags().GetBool("verbose")
	if err != nil {
		return "", false, false, err
	}
	configFlag, err := configFlagPath(cmd)
	if err != nil {
		return "", false, false, err
	}
	asJSON, err = root.PersistentFlags().GetBool("json")
	if err != nil {
		return "", false, false, err
	}
	configPath, err = paths.ResolveConfigFile(configFlag)
	if err != nil {
		return "", false, false, err
	}
	return configPath, verbose, asJSON, nil
}

// printConfigWarnings prints unknown-key (typo) warnings from config.Load.
func printConfigWarnings(w io.Writer, warnings []config.Warning) {
	for _, warn := range warnings {
		ui.Warnf(w, "warning: %s", warn)
	}
}

// planView is a plan plus the package removes held back from it and, with
// --diff, the unified diffs of its file write actions.
type planView struct {
	Plan     plan.Plan
	Deferred []plan.Action
	// ShowDiff prints Diffs (text) or adds "diff" to file actions (JSON).
	ShowDiff bool
	Diffs    []plan.FileDiff // plan order of file write actions
	// Title is the terminal header mode, e.g. "upgrade (dry run)"
	// (empty → "plan").
	Title string
}

// title returns the terminal header mode for v.
func (v planView) title() string {
	if v.Title == "" {
		return "plan"
	}
	return v.Title
}

// newPlanView builds the view of res; with diff it computes file diffs.
func newPlanView(res engine.PlanResult, stateDir, configDir string, diff bool) planView {
	v := planView{Plan: res.Plan, Deferred: res.DeferredRemoves, ShowDiff: diff}
	if diff {
		v.Diffs = engine.PlanFileDiffs(res, stateDir, configDir)
	}
	return v
}

// planJSON is the --json plan document: the original "actions" array plus a
// summary. New fields are additive; existing tooling keeps working.
type planJSON struct {
	Actions         []planActionJSON   `json:"actions"`
	Summary         engine.PlanSummary `json:"summary"`
	HasChanges      bool               `json:"has_changes"`
	DeferredRemoves []plan.Action      `json:"deferred_removes,omitempty"`
}

// planActionJSON is a plan action plus, with --diff, its unified diff.
type planActionJSON struct {
	plan.Action
	Diff *string `json:"diff,omitempty"`
}

func renderPlanJSON(v planView) ([]byte, error) {
	actions := make([]planActionJSON, 0, len(v.Plan.Actions))
	next := 0
	for _, a := range v.Plan.Actions {
		item := planActionJSON{Action: a}
		if v.ShowDiff && next < len(v.Diffs) && isFileWriteAction(a.Type) {
			d := v.Diffs[next].Diff
			item.Diff = &d
			next++
		}
		actions = append(actions, item)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(planJSON{
		Actions:         actions,
		Summary:         engine.SummarizePlan(v.Plan),
		HasChanges:      len(v.Plan.Actions) > 0,
		DeferredRemoves: v.Deferred,
	}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// isFileWriteAction matches the actions plan.FileDiffs diffs.
func isFileWriteAction(t plan.ActionType) bool {
	switch t {
	case plan.ActionLinkCreate, plan.ActionLinkUpdate, plan.ActionLinkReplace, plan.ActionManagedCopy, plan.ActionTemplateWrite:
		return true
	}
	return false
}

// planSummaryLine is the closing text line, e.g. "Plan: 2 to add, 1 to change, 0 to remove."
func planSummaryLine(s engine.PlanSummary) string {
	return fmt.Sprintf("Plan: %d to add, %d to change, %d to remove.", s.Add, s.Change, s.Remove)
}

// heldBackLines renders held-back removes under a "Held back" heading
// (one per line, e.g. "  remove formula wget").
func heldBackLines(deferred []plan.Action) []string {
	out := make([]string, 0, len(deferred))
	for _, a := range deferred {
		line := strings.TrimSuffix(plan.RenderText(plan.Plan{Actions: []plan.Action{a}}), "\n")
		if line != "" {
			out = append(out, "  "+line)
		}
	}
	return out
}

// noChangesHeldBackLine is the plan text when only held-back removes exist.
func noChangesHeldBackLine(n int) string {
	return fmt.Sprintf("No changes. (%s held back: run with --prune to remove)", plural(n, "removal", "removals"))
}

func printPlan(cmd *cobra.Command, v planView, asJSON bool) error {
	out := cmd.OutOrStdout()
	if asJSON {
		data, err := renderPlanJSON(v)
		if err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	}
	fancy := ui.Enabled(out, false)
	style := func(line string) string {
		if fancy {
			return ui.Warning().Render(line)
		}
		return line
	}
	if len(v.Plan.Actions) == 0 && len(v.Deferred) > 0 {
		line := noChangesHeldBackLine(len(v.Deferred))
		if fancy {
			ui.Header(out, v.title())
			ui.Mutedf(out, "☕ %s", line)
		} else {
			fmt.Fprintln(out, line)
		}
		fmt.Fprintln(out, style("Held back (not removed; run with --prune to remove):"))
		for _, l := range heldBackLines(v.Deferred) {
			fmt.Fprintln(out, style(l))
		}
		return nil
	}
	if fancy {
		writeFancyPlan(out, v.title(), v.Plan)
	} else {
		fmt.Fprint(out, plan.RenderText(v.Plan))
	}
	if len(v.Deferred) > 0 {
		fmt.Fprintln(out, style(fmt.Sprintf("Held back (%d; not removed; run with --prune to remove):", len(v.Deferred))))
		for _, l := range heldBackLines(v.Deferred) {
			fmt.Fprintln(out, style(l))
		}
	}
	if v.ShowDiff && len(v.Diffs) > 0 {
		fmt.Fprintln(out)
		fmt.Fprint(out, plan.RenderFileDiffs(v.Diffs, diffColor(out)))
	}
	if len(v.Plan.Actions) > 0 {
		line := planSummaryLine(engine.SummarizePlan(v.Plan))
		if fancy {
			ui.Mutedf(out, "%s", line)
		} else {
			fmt.Fprintln(out, line)
		}
	}
	return nil
}

// writeFancyPlan is ui.WritePlan with the header naming the command (e.g.
// "upgrade (dry run)") instead of always "plan".
func writeFancyPlan(out io.Writer, title string, p plan.Plan) {
	ui.Header(out, title)
	if len(p.Actions) == 0 {
		ui.Mutedf(out, "☕ No changes.")
		return
	}
	for _, a := range p.Actions {
		line := strings.TrimSuffix(plan.RenderText(plan.Plan{Actions: []plan.Action{a}}), "\n")
		if line == "" {
			continue
		}
		fmt.Fprintln(out, ui.PlanActionStyle(a).Render(line))
	}
}

// diffColor reports whether diffs on out get ANSI color: only on a terminal
// with NO_COLOR unset.
func diffColor(out io.Writer) bool {
	return ui.Enabled(out, false)
}
