package exec

import (
	"context"
	"errors"
	"fmt"

	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/plan"
)

// UpgradeFormula runs `brew upgrade <name>`.
func UpgradeFormula(ctx context.Context, runner discovery.Runner, name string) error {
	if _, err := runner.Run(ctx, "upgrade", name); err != nil {
		return fmt.Errorf("brew upgrade %s: %w", name, err)
	}
	return nil
}

// UpgradeCask runs `brew upgrade --cask <name>`.
func UpgradeCask(ctx context.Context, runner discovery.Runner, name string) error {
	if _, err := runner.Run(ctx, "upgrade", "--cask", name); err != nil {
		return fmt.Errorf("brew upgrade --cask %s: %w", name, err)
	}
	return nil
}

// UpgradeMas runs `mas upgrade <id>`.
func UpgradeMas(ctx context.Context, runner discovery.MasRunner, id string) error {
	if _, err := runner.Run(ctx, "upgrade", id); err != nil {
		return fmt.Errorf("mas upgrade %s: %w", id, err)
	}
	return nil
}

// ApplyUpgrades runs formula_upgrade, cask_upgrade, and mas_upgrade actions in plan order.
// Per-package failures are collected; remaining upgrades still run.
// When masRunner is nil and a mas_upgrade is encountered, NewExecMasRunner is used.
//
// Like ApplyCaskInstalls, when any cask is upgraded admin credentials are
// cached first with EnsureSudo (some cask upgrades run installers that need
// sudo); beforeAuth parks fancy UI before the password prompt. The check runs
// once, right before the first cask upgrade. If it fails, cask upgrades are
// skipped (reported as one failure) and the other upgrades still run.
func ApplyUpgrades(ctx context.Context, runner discovery.Runner, masRunner discovery.MasRunner, p plan.Plan, beforeAuth func(), progress Progress) (int, error) {
	n := 0
	var errs []error
	sudoChecked := false
	var sudoErr error
	for _, a := range p.Actions {
		switch a.Type {
		case plan.ActionFormulaUpgrade, plan.ActionCaskUpgrade, plan.ActionMasUpgrade:
		default:
			continue
		}
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		var err error
		switch a.Type {
		case plan.ActionFormulaUpgrade:
			report(progress, a)
			err = UpgradeFormula(ctx, runner, a.Name)
		case plan.ActionCaskUpgrade:
			if !sudoChecked {
				sudoChecked = true
				if sudoErr = EnsureSudo(ctx, beforeAuth); sudoErr != nil {
					reportFailure(progress, sudoErr)
					errs = append(errs, sudoErr)
				}
			}
			if sudoErr != nil {
				continue
			}
			report(progress, a)
			err = UpgradeCask(ctx, runner, a.Name)
		case plan.ActionMasUpgrade:
			if masRunner == nil {
				masRunner = discovery.NewExecMasRunner()
			}
			report(progress, a)
			err = UpgradeMas(ctx, masRunner, a.Value)
		default:
			continue
		}
		if err != nil {
			reportFailure(progress, err)
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}
