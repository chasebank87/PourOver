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

Installed packages, taps and App Store apps that config does not declare are
held back (listed, not removed) until you opt in once: pass --prune, or answer
yes when apply asks on an interactive terminal (never asked on the first apply
or with --yes). The opt-in is saved in lock.json; after that, undeclared
packages are removed according to policy.uninstall_mode.

Files PourOver replaces are backed up first; apply lists each backup, and
pourover backups list / restore manage them.

Use --dry-run --diff to see unified diffs of file and template changes.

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
	cmd.Flags().BoolVar(&flags.prune, "prune", false, "also remove installed packages/taps/apps that config does not declare (saved; a no is also saved until the held-back list changes)")
	cmd.Flags().BoolVar(&flags.diff, "diff", false, "with --dry-run, show unified diffs of file and template changes")
	return markJSON(cmd)
}

type applyFlags struct {
	dryRun  bool
	autoYes bool
	quiet   bool
	prune   bool
	diff    bool
}
