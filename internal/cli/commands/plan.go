package commands

import (
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/spf13/cobra"
)

// NewPlanCmd returns the plan subcommand.
func NewPlanCmd() *cobra.Command {
	var exitCode bool
	var prune bool
	var diff bool
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Show changes that apply would make",
		Long: `Plan shows the changes apply would make, without changing anything
(no generation is stored either).

With --exit-code the exit status tells scripts whether anything is pending:
0 no changes, 2 changes pending, 1 error.

With --diff, file and template changes are followed by unified diffs of the
live file against the new content (colored on a terminal unless NO_COLOR is
set). With --json, each file action gains a "diff" field.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return showPlan(cmd, discovery.NewExecRunner(), planFlags{exitCode: exitCode, prune: prune, diff: diff})
		},
	}
	cmd.Flags().BoolVar(&exitCode, "exit-code", false, "exit 0 when there are no changes, 2 when changes are pending, 1 on error")
	cmd.Flags().BoolVar(&prune, "prune", false, "include held-back removes of undeclared packages (shows what apply --prune would do)")
	cmd.Flags().BoolVar(&diff, "diff", false, "show unified diffs of file and template changes")
	return markJSON(cmd)
}

type planFlags struct {
	exitCode bool
	prune    bool
	diff     bool
}
