package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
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
	if err := printPlan(cmd, planView{Plan: res.Plan, Deferred: res.DeferredRemoves}, asJSON); err != nil {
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

// planView is a plan plus the package removes held back on the first apply.
type planView struct {
	Plan     plan.Plan
	Deferred []plan.Action
}

// planJSON is the --json plan document: the original "actions" array plus a
// summary. New fields are additive; existing tooling keeps working.
type planJSON struct {
	Actions         []plan.Action      `json:"actions"`
	Summary         engine.PlanSummary `json:"summary"`
	HasChanges      bool               `json:"has_changes"`
	DeferredRemoves []plan.Action      `json:"deferred_removes,omitempty"`
}

func renderPlanJSON(v planView) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(planJSON{
		Actions:         v.Plan.Actions,
		Summary:         engine.SummarizePlan(v.Plan),
		HasChanges:      len(v.Plan.Actions) > 0,
		DeferredRemoves: v.Deferred,
	}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// planSummaryLine is the closing text line, e.g. "Plan: 2 to add, 1 to change, 0 to remove."
func planSummaryLine(s engine.PlanSummary) string {
	return fmt.Sprintf("Plan: %d to add, %d to change, %d to remove.", s.Add, s.Change, s.Remove)
}

// deferredLines renders held-back removes, e.g.
// "would remove formula wget (skipped: first apply — ...)".
func deferredLines(deferred []plan.Action) []string {
	out := make([]string, 0, len(deferred))
	for _, a := range deferred {
		line := strings.TrimSuffix(plan.RenderText(plan.Plan{Actions: []plan.Action{a}}), "\n")
		if line == "" {
			continue
		}
		out = append(out, fmt.Sprintf("would %s (%s)", line, engine.FirstApplyRemoveNote))
	}
	return out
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
	if fancy {
		ui.WritePlan(out, v.Plan)
	} else {
		fmt.Fprint(out, plan.RenderText(v.Plan))
	}
	for _, line := range deferredLines(v.Deferred) {
		if fancy {
			line = ui.Warning().Render(line)
		}
		fmt.Fprintln(out, line)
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
