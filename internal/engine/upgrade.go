package engine

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/exec"
	"github.com/chasebank87/PourOver/internal/plan"
)

// UpgradeOptions configures package upgrade execution (not self-update).
type UpgradeOptions struct {
	Quiet     bool
	Progress  Progress
	Stdout    io.Writer
	Stderr    io.Writer
	MasRunner discovery.MasRunner // nil → NewExecMasRunner when mas upgrades run
	// BeforeAuth parks fancy UI (or hands the terminal over, in the TUI)
	// before the sudo password prompt that precedes cask upgrades.
	BeforeAuth func()
}

// UpgradeResult summarizes brew/mas upgrade outcomes for declared outdated packages.
type UpgradeResult struct {
	Upgraded int
	Failures int
}

// BuildUpgradePlan loads config, runs `brew update`, discovers brew + outdated
// packages (and mas outdated when packages.mas is configured), and returns the
// upgrade-only plan for declared formulae/casks/apps that are installed and outdated.
// When masRunner is nil and mas is configured, NewExecMasRunner is used.
// When DiscoverMasOutdated fails because mas is not on PATH, planning continues
// without mas upgrades (same soft-skip as BuildPlanWith).
//
// A failed `brew update` does not stop the upgrade: brew exits non-zero when
// any single tap fails to fetch (for example a tap whose repository was
// deleted) even though the other taps refreshed. The failure is passed to
// warn (when non-nil) and planning continues with the index brew has.
// Cancellation is still returned as an error.
func BuildUpgradePlan(ctx context.Context, configPath string, runner discovery.Runner, masRunner discovery.MasRunner, warn func(string)) (plan.Plan, error) {
	return buildUpgradePlan(ctx, configPath, runner, masRunner, true, warn)
}

// PreviewUpgradePlan is BuildUpgradePlan without `brew update`, for dry runs:
// `brew update` rewrites Homebrew's local index, so a preview must not run it.
// Outdated detection uses whatever index Homebrew already has.
func PreviewUpgradePlan(ctx context.Context, configPath string, runner discovery.Runner, masRunner discovery.MasRunner) (plan.Plan, error) {
	return buildUpgradePlan(ctx, configPath, runner, masRunner, false, nil)
}

func buildUpgradePlan(ctx context.Context, configPath string, runner discovery.Runner, masRunner discovery.MasRunner, refreshBrew bool, warn func(string)) (plan.Plan, error) {
	manifest, err := config.LoadManifest(configPath)
	if err != nil {
		return plan.Plan{}, fmt.Errorf("load config: %w", err)
	}
	// Refresh Homebrew's formula/cask index before outdated discovery so
	// upgrade sees current versions (same as a manual brew update).
	if refreshBrew {
		if err := exec.UpdateBrew(ctx, runner); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return plan.Plan{}, errors.Join(err, ctxErr)
			}
			if warn != nil {
				warn(fmt.Sprintf("%v (continuing with the existing Homebrew index)", err))
			}
		}
	}
	brewState, err := discovery.DiscoverBrew(ctx, runner)
	if err != nil {
		return plan.Plan{}, fmt.Errorf("discover brew: %w", err)
	}
	outdated, err := discovery.DiscoverOutdated(ctx, runner)
	if err != nil {
		return plan.Plan{}, fmt.Errorf("discover outdated: %w", err)
	}
	brewState.OutdatedFormulae = outdated.Formulae
	if brewState.OutdatedFormulae == nil {
		brewState.OutdatedFormulae = []string{}
	}
	brewState.OutdatedCasks = outdated.Casks
	if brewState.OutdatedCasks == nil {
		brewState.OutdatedCasks = []string{}
	}

	masState := discovery.MasState{}
	if manifest.Packages.MasConfigured {
		if masRunner == nil {
			masRunner = discovery.NewExecMasRunner()
		}
		masOutdated, err := discovery.DiscoverMasOutdated(ctx, masRunner)
		if err != nil {
			// Soft-continue when mas is not on PATH (same as BuildPlanWith).
			if !discovery.IsMasNotFound(err) {
				return plan.Plan{}, fmt.Errorf("discover mas outdated: %w", err)
			}
		} else {
			if masOutdated == nil {
				masOutdated = []int64{}
			}
			masState.Outdated = masOutdated
		}
	}

	return plan.BuildUpgradePlan(manifest.Packages, brewState, masState), nil
}

// UpgradePackages runs formula_upgrade, cask_upgrade, and mas_upgrade actions.
// It does not self-update pourover, build apply plans, or create UI sessions.
// Cancelling ctx kills the running brew/mas subprocess and skips the rest.
// Failures are counted whether or not opts.Progress is set.
func UpgradePackages(ctx context.Context, runner discovery.Runner, p plan.Plan, opts UpgradeOptions) (UpgradeResult, error) {
	brewOut := opts.Stderr
	if brewOut == nil {
		brewOut = opts.Stdout
	}
	mutRunner := brewRunnerWithProgress(runner, brewOut, opts.Quiet)
	masRunner := masRunnerWithProgress(opts.MasRunner, brewOut, opts.Quiet)

	counter := newFailureCounter(opts.Progress)
	var n int
	err := counter.track(func() (err error) {
		n, err = exec.ApplyUpgrades(ctx, mutRunner, resolveMasRunner(masRunner), p, opts.BeforeAuth, counter.progress)
		return err
	})
	return UpgradeResult{Upgraded: n, Failures: counter.n}, err
}
