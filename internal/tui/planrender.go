package tui

import (
	"fmt"
	"os"
	"strings"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/ui"
)

// Plan rendering shared by the Plan view, the Apply review and the rollback
// preview.

// pruneHint tells TUI users how to remove held-back packages.
const pruneHint = "run `pourover apply --prune` to remove"

// planFileDiffsFn computes file diffs for a plan; tests replace it.
var planFileDiffsFn = engine.PlanFileDiffs

// planActionLines renders one styled line per plan action.
func planActionLines(p plan.Plan) []string {
	lines := make([]string, 0, len(p.Actions))
	for _, a := range p.Actions {
		line := strings.TrimSuffix(plan.RenderText(plan.Plan{Actions: []plan.Action{a}}), "\n")
		lines = append(lines, ui.PlanActionStyle(a).Render(line))
	}
	return lines
}

// planSummaryText is the closing line, e.g. "Plan: 2 to add, 1 to change, 0 to remove."
func planSummaryText(p plan.Plan) string {
	s := engine.SummarizePlan(p)
	return fmt.Sprintf("Plan: %d to add, %d to change, %d to remove.", s.Add, s.Change, s.Remove)
}

// heldBackSummary is the one-line note for removals the plan held back.
func heldBackSummary(n int) string {
	return fmt.Sprintf("%s held back: %s", plural(n, "removal", "removals"), pruneHint)
}

// planNoteLines renders config warnings and the held-back removals list.
func planNoteLines(warnings []config.Warning, deferred []plan.Action) []string {
	var out []string
	for _, w := range warnings {
		out = append(out, "warning: "+w.String())
	}
	if len(deferred) > 0 {
		out = append(out, fmt.Sprintf("Held back (%d; not removed; %s):", len(deferred), pruneHint))
		for _, a := range deferred {
			line := strings.TrimSuffix(plan.RenderText(plan.Plan{Actions: []plan.Action{a}}), "\n")
			if line == "" {
				continue
			}
			out = append(out, "  "+line)
		}
	}
	return out
}

// diffColor reports whether diffs get ANSI color (NO_COLOR unset).
func diffColor() bool {
	return os.Getenv("NO_COLOR") == ""
}

// diffLines renders file diffs as display lines (tabs expanded so width
// truncation matches what the terminal draws).
func diffLines(diffs []plan.FileDiff) []string {
	if len(diffs) == 0 {
		return []string{styleMuted.Render("no file or template changes to diff.")}
	}
	text := strings.TrimRight(plan.RenderFileDiffs(diffs, diffColor()), "\n")
	text = strings.ReplaceAll(text, "\t", "    ")
	return strings.Split(text, "\n")
}

// diffToggleLabel is the footer hint for the d key.
func diffToggleLabel(showDiff bool) string {
	if showDiff {
		return "d plan"
	}
	return "d diff"
}
