package commands

import (
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/spf13/cobra"
)

// NewPlanCmd returns the plan subcommand.
func NewPlanCmd() *cobra.Command {
	var exitCode bool
	var prune bool
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Show changes that apply would make",
		Long: `Plan shows the changes apply would make, without changing anything
(no generation is stored either).

With --exit-code the exit status tells scripts whether anything is pending:
0 no changes, 2 changes pending, 1 error.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return showPlan(cmd, discovery.NewExecRunner(), planFlags{exitCode: exitCode, prune: prune})
		},
	}
	cmd.Flags().BoolVar(&exitCode, "exit-code", false, "exit 0 when there are no changes, 2 when changes are pending, 1 on error")
	cmd.Flags().BoolVar(&prune, "prune", false, "include package removes held back on the first apply (shows what apply --prune would do)")
	return markJSON(cmd)
}

type planFlags struct {
	exitCode bool
	prune    bool
}
