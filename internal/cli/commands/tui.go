package commands

import (
	"github.com/chasebank87/PourOver/internal/tui"
	"github.com/spf13/cobra"
)

// runTUI starts the TUI; tests replace it.
var runTUI = tui.RunWith

// NewTUICmd returns the tui subcommand (always launches the interactive TUI).
// The global --config flag selects the manifest every TUI view uses.
func NewTUICmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Open the interactive PourOver TUI",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts := tui.Options{}
			if cmd.Root().PersistentFlags().Lookup("config") != nil {
				p, err := configFlagPath(cmd)
				if err != nil {
					return err
				}
				opts.ConfigPath = p
			}
			return runTUI(opts)
		},
	}
}
