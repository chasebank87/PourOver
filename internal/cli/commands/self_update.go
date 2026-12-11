package commands

import (
	"fmt"

	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/selfupdate"
	"github.com/chasebank87/PourOver/internal/ui"
	"github.com/chasebank87/PourOver/internal/version"
	"github.com/spf13/cobra"
)

// NewSelfUpdateCmd returns the self-update subcommand.
func NewSelfUpdateCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "self-update",
		Short: "Update the pourover binary from GitHub Releases",
		Long: `Self-update checks GitHub Releases for a newer PourOver build and replaces
the running binary in place (similar to how brew update refreshes Homebrew).
The downloaded archive is verified against the release's checksums.txt before
the binary is replaced.

Development builds (version "dev" or any non-release version) are not updated
unless --force is given, since that replaces your local build with the latest
release. Set GH_TOKEN or GITHUB_TOKEN to raise the GitHub API rate limit.

If Homebrew installed pourover (brew install chasebank87/tap/pourover),
self-update leaves the binary alone, even with --force, and tells you to run
brew upgrade pourover instead. Replacing a file inside Homebrew's Cellar would
leave Homebrew's record of the installed version wrong.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSelfUpdate(cmd, version.Version, force)
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "replace a development (non-release) build with the latest release")
	return cmd
}

func runSelfUpdate(cmd *cobra.Command, current string, force bool) error {
	if homebrewManagedFn() {
		ui.Mutedf(cmd.OutOrStdout(), "pourover was installed with Homebrew. Update it with: %s", selfupdate.HomebrewUpgradeHint)
		return nil
	}
	if !force && !selfupdate.IsReleaseVersion(current) {
		return fmt.Errorf("this is a development build (version %q), not a release; rerun with --force to replace it with the latest release", current)
	}
	_, err := selfUpdateFn(selfupdate.Options{
		Current: current,
		Stdout:  cmd.OutOrStdout(),
		Force:   force,
	})
	return err
}

// selfUpdateFn is the self-update implementation; tests replace it.
var selfUpdateFn = engine.SelfUpdate

// homebrewManagedFn reports whether Homebrew installed the running binary;
// tests replace it.
var homebrewManagedFn = selfupdate.HomebrewManaged
