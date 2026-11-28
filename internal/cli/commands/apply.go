package commands

import (
	"github.com/spf13/cobra"
)

// NewApplyCmd returns the apply subcommand.
func NewApplyCmd() *cobra.Command {
	var flags applyFlags
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Reconcile system state to match config",
		Long: `Apply reconciles the system toward config: Homebrew packages (installs and
policy-aware removes), macOS defaults, then declared files.

On an interactive terminal, apply shows a PourOver header and progress bar with
colored status while Homebrew output scrolls underneath (restyled with ☕).
Use --quiet for summary-only output. Respects NO_COLOR.
In safe uninstall mode, removes require confirmation unless --yes is set.
Removing more than 20 packages at once always asks first (even in strict
mode); with --yes it proceeds but prints a warning.

On the first apply on a machine (no lock.json yet) installed packages and taps
that config does not declare are not removed: the plan lists them as held
back. Run apply again, or pass --prune, to remove them.

Ctrl-C stops apply between actions (the running brew/mas step is cancelled),
records what completed, and exits 130.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runApply(cmd, flags)
		},
	}
	cmd.Flags().BoolVar(&flags.dryRun, "dry-run", false, "preview changes without modifying the system (same as plan)")
	cmd.Flags().BoolVar(&flags.autoYes, "yes", false, "skip confirmation prompts (for CI / non-interactive use)")
	cmd.Flags().BoolVarP(&flags.quiet, "quiet", "q", false, "suppress per-action progress output")
	cmd.Flags().BoolVar(&flags.prune, "prune", false, "on the first apply, also remove installed packages/taps that config does not declare")
	return markJSON(cmd)
}

type applyFlags struct {
	dryRun  bool
	autoYes bool
	quiet   bool
	prune   bool
}
