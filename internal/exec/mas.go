package exec

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/plan"
)

// InstallMas runs `mas install <id>`, falling back to `mas get <id>` on failure.
func InstallMas(ctx context.Context, runner discovery.MasRunner, id string) error {
	_, installErr := runner.Run(ctx, "install", id)
	if installErr == nil {
		return nil
	}
	_, getErr := runner.Run(ctx, "get", id)
	if getErr == nil {
		return nil
	}
	installCmd := "mas install " + id
	if masGetUnknown(getErr) {
		return fmt.Errorf(
			"%w; sign in to the App Store (Media & Purchases) and retry. First-time apps must be gotten onto this Apple Account. Open the page with: mas open %s",
			wrapRunErr(installCmd, installErr), id,
		)
	}
	// ExecMasRunner errors already start with "mas install <id>: "; drop it
	// so the composite names each command once.
	installMsg := strings.TrimPrefix(installErr.Error(), installCmd+": ")
	return fmt.Errorf(
		"%w (after %s failed: %s); sign in to the App Store (Media & Purchases) and retry. First-time apps must be gotten onto this Apple Account. Open the page with: mas open %s",
		wrapRunErr("mas get "+id, getErr), installCmd, installMsg, id,
	)
}

func masGetUnknown(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "unknown command") && strings.Contains(s, "get")
}

// RemoveMas runs `mas uninstall <id>`.
func RemoveMas(ctx context.Context, runner discovery.MasRunner, id string) error {
	return RemoveMasApps(ctx, runner, []string{id})
}

// RemoveMasApps runs `mas uninstall` for all App Store IDs in one invocation.
func RemoveMasApps(ctx context.Context, runner discovery.MasRunner, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	args := append([]string{"uninstall"}, ids...)
	if _, err := runner.Run(ctx, args...); err != nil {
		return wrapRunErr("mas uninstall "+strings.Join(ids, " "), err)
	}
	return nil
}

// ApplyMasInstalls runs mas install for each mas_install action in plan order.
// Failures are collected so later installs still run. Returns successes and joined errors.
func ApplyMasInstalls(ctx context.Context, runner discovery.MasRunner, p plan.Plan, progress Progress) (int, error) {
	n := 0
	var errs []error
	for _, a := range p.Actions {
		if a.Type != plan.ActionMasInstall {
			continue
		}
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		report(progress, a)
		if err := InstallMas(ctx, runner, a.Value); err != nil {
			reportFailure(progress, err)
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}
