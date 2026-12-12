package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/policy"
	"github.com/chasebank87/PourOver/internal/selfupdate"
	"github.com/chasebank87/PourOver/internal/state"
	"github.com/chasebank87/PourOver/internal/ui"
	"github.com/chasebank87/PourOver/internal/version"
	"github.com/spf13/cobra"
)

// NewUpgradeCmd returns the upgrade subcommand.
func NewUpgradeCmd() *cobra.Command {
	var dryRun bool
	var autoYes bool
	var skipSelf bool
	var quiet bool
	var prune bool
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Update pourover, upgrade declared packages, then reapply",
		Long: `Upgrade first self-updates the pourover binary from GitHub Releases,
then runs brew update, upgrades each declared formula/cask (brew) and
Mac App Store app (mas) that is installed and outdated, then rebuilds the
apply plan and reconciles.
A failed self-update (offline, rate-limited) prints a warning and the package
upgrades continue. A successful self-update takes effect on the next run; the
rest of this upgrade runs with the current binary. Development builds skip
self-update (use pourover self-update --force). A pourover installed with
Homebrew is upgraded by brew with the other packages instead, whether or not
packages.lua declares it; the new version takes effect on the next run.
A failed brew update (for example one tap whose repository is gone) also
prints a warning, and the upgrade continues with Homebrew's existing index.
Use --dry-run to preview package upgrade and apply actions without modifying
the system: it skips self-update and brew update, so outdated detection uses
Homebrew's existing local index.
Use --skip-self-update to only upgrade packages (a Homebrew-installed
pourover is then only upgraded when packages.lua declares it).
By default each action is printed as it runs on interactive terminals with a
progress bar; use --quiet for summary-only output.
Ctrl-C cancels the running brew/mas step, skips the rest, and exits 130.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runUpgrade(cmd, upgradeFlags{dryRun: dryRun, autoYes: autoYes, skipSelf: skipSelf, quiet: quiet, prune: prune})
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "preview upgrade and apply actions without modifying the system (skips self-update and brew update)")
	cmd.Flags().BoolVar(&autoYes, "yes", false, "skip confirmation prompts during the apply phase")
	cmd.Flags().BoolVar(&skipSelf, "skip-self-update", false, "do not self-update the pourover binary")
	cmd.Flags().BoolVarP(&quiet, "quiet", "q", false, "suppress per-action progress output")
	cmd.Flags().BoolVar(&prune, "prune", false, "also remove installed packages/taps/apps that config does not declare: removes held-back undeclared packages and saves the opt-in")
	return markJSON(cmd)
}

type upgradeFlags struct {
	dryRun, autoYes, skipSelf, quiet, prune bool
}

func runUpgrade(cmd *cobra.Command, flags upgradeFlags) error {
	dryRun, quiet := flags.dryRun, flags.quiet
	configPath, verbose, asJSON, err := planDisplayOptions(cmd)
	if err != nil {
		return err
	}
	if asJSON && !dryRun {
		return usageErrorf("--json is only supported with upgrade --dry-run")
	}
	stateDir, err := paths.DefaultStateDir()
	if err != nil {
		return err
	}
	if !dryRun {
		lk, err := engine.AcquireRunLock(stateDir)
		if err != nil {
			return err
		}
		defer lk.Release()
	}
	if !dryRun && !flags.skipSelf {
		upgradeSelfUpdate(cmd, version.Version)
	}

	if err := requireConfigForRun(configPath); err != nil {
		return err
	}
	if verbose {
		ui.Mutedf(cmd.ErrOrStderr(), "using config %s", configPath)
	}

	runner := discovery.NewExecRunner()
	upgradePlan, err := upgradePlanFor(cmd.Context(), configPath, runner, dryRun, engine.UpgradePlanOptions{
		IncludeSelf: !flags.skipSelf,
		Warn: func(msg string) {
			ui.Warnf(cmd.ErrOrStderr(), "Warning: %s", msg)
		},
	})
	if err != nil {
		return err
	}

	if dryRun {
		// Same plan options as the real run below (minus Persist), so
		// --prune previews exactly the removes the upgrade would make.
		applyRes, err := engine.PlanFor(cmd.Context(), upgradeApplyPlanOptions(configPath, runner, stateDir, flags.prune, false))
		if err != nil {
			return err
		}
		printConfigWarnings(cmd.ErrOrStderr(), applyRes.Warnings)
		combined := plan.MergePlans(upgradePlan, applyRes.Plan)
		return printPlan(cmd, planView{Plan: combined, Deferred: applyRes.DeferredRemoves, Title: "upgrade (dry run)"}, asJSON)
	}

	out := cmd.ErrOrStderr()
	var session *ui.Session
	var progress engine.Progress
	var brewOut io.Writer = out
	fancy := ui.Enabled(out, quiet) && len(upgradePlan.Actions) > 0
	var beforeAuth func()
	if fancy {
		session = ui.NewSession(out, "upgrade")
		session.Start(len(upgradePlan.Actions))
		session.SetPhase("packages")
		progress = session.ProgressAdapter()
		brewOut = session
		beforeAuth = session.PrepareAuth
	} else {
		if p := applyProgress(out, quiet); p != nil {
			progress = engine.Progress(p)
		}
	}

	var upgradeErr error
	if len(upgradePlan.Actions) == 0 {
		if ui.Enabled(out, quiet) {
			ui.Mutedf(out, "☕ No package upgrades.")
		} else {
			fmt.Fprintln(out, "No package upgrades.")
		}
	} else {
		result, err := engine.UpgradePackages(cmd.Context(), runner, upgradePlan, engine.UpgradeOptions{
			Quiet:      quiet,
			Progress:   progress,
			Stdout:     brewOut,
			Stderr:     brewOut,
			BeforeAuth: beforeAuth,
		})
		upgradeErr = err
		selfUpgraded := engine.UpgradesSelf(upgradePlan) && result.Failures == 0 && err == nil
		if session != nil {
			failures := result.Failures
			if failures == 0 {
				failures = session.FailureCount()
			}
			session.Finish(ui.Summary{Upgraded: result.Upgraded, Failures: failures})
		} else if result.Upgraded > 0 || result.Failures > 0 {
			ui.WriteSummary(out, ui.Summary{Upgraded: result.Upgraded, Failures: result.Failures}, fancy)
		}
		if selfUpgraded {
			ui.Mutedf(out, "%s", selfupdate.HomebrewUpgradedNote)
		}
	}

	if err := cmd.Context().Err(); err != nil {
		return errors.Join(upgradeErr, err)
	}
	applyRes, err := engine.PlanFor(cmd.Context(), upgradeApplyPlanOptions(configPath, runner, stateDir, flags.prune, true))
	if err != nil {
		return errors.Join(upgradeErr, err)
	}
	printConfigWarnings(cmd.ErrOrStderr(), applyRes.Warnings)
	applyRes, optedIn, err := resolveDeferredRemoves(cmd, stateDir, applyRes, flags.autoYes)
	if err != nil {
		return errors.Join(upgradeErr, err)
	}
	opts := applyOptions{
		mode:              policy.ResolveModeFromManifest(applyRes.Manifest),
		autoYes:           flags.autoYes,
		quiet:             quiet,
		configPath:        configPath,
		configDir:         filepath.Dir(configPath),
		stateDir:          stateDir,
		manifest:          applyRes.Manifest,
		generationID:      applyRes.GenerationID,
		now:               time.Now,
		kind:              state.HistoryKindUpgrade,
		removalsConfirmed: flags.prune || optedIn,
		removesConfirmed:  optedIn,
	}
	return errors.Join(upgradeErr, executeApply(cmd, runner, applyRes.Plan, opts))
}

// upgradeApplyPlanOptions are the reapply plan options for upgrade; dry runs
// pass persist=false and otherwise plan exactly like the real run.
func upgradeApplyPlanOptions(configPath string, runner discovery.Runner, stateDir string, prune, persist bool) engine.PlanOptions {
	return engine.PlanOptions{
		ConfigPath:             configPath,
		Runner:                 runner,
		DefaultsRunner:         discovery.NewExecDefaultsRunner(),
		StateDir:               stateDir,
		At:                     time.Now(),
		Persist:                persist,
		AllowFirstApplyRemoves: prune,
	}
}

// upgradeSelfUpdate runs the self-update step of upgrade. It never fails the
// upgrade: development builds are skipped with a note, and errors (offline,
// rate-limited, checksum failure) are reported as warnings on stderr.
// A Homebrew-managed install is left to the package step, which upgrades the
// pourover formula with brew (see engine.UpgradePlanOptions.IncludeSelf).
func upgradeSelfUpdate(cmd *cobra.Command, current string) {
	errOut := cmd.ErrOrStderr()
	if homebrewManagedFn() {
		return
	}
	if !selfupdate.IsReleaseVersion(current) {
		ui.Mutedf(errOut, "Skipping self-update: development build (version %q); run `pourover self-update --force` to install the latest release.", current)
		return
	}
	res, err := selfUpdateFn(selfupdate.Options{Current: current, Stdout: cmd.OutOrStdout()})
	if err != nil {
		ui.Warnf(errOut, "Warning: self-update failed: %v (continuing with package upgrades)", err)
		return
	}
	if res.Updated {
		ui.Mutedf(errOut, "pourover %s takes effect on the next run; this upgrade continues with %s.", res.LatestTag, current)
	}
}

// upgradePlanFor builds the package upgrade plan. Dry runs skip `brew update`
// because it rewrites Homebrew's local index.
// A failed brew update is passed to opts.Warn and the upgrade continues.
func upgradePlanFor(ctx context.Context, configPath string, runner discovery.Runner, dryRun bool, opts engine.UpgradePlanOptions) (plan.Plan, error) {
	if dryRun {
		opts.Warn = nil
		return engine.PreviewUpgradePlan(ctx, configPath, runner, nil, opts)
	}
	return engine.BuildUpgradePlan(ctx, configPath, runner, nil, opts)
}

// buildUpgradePlanForTest is used by tests with a custom runner.
func buildUpgradePlanForTest(ctx context.Context, configPath string, runner discovery.Runner) (plan.Plan, error) {
	return engine.BuildUpgradePlan(ctx, configPath, runner, nil, engine.UpgradePlanOptions{})
}
