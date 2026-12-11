package commands

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/selfupdate"
	"github.com/spf13/cobra"
)

func TestNewUpgradeCmd_HasFlags(t *testing.T) {
	cmd := NewUpgradeCmd()
	if cmd.Flags().Lookup("dry-run") == nil || cmd.Flags().Lookup("yes") == nil || cmd.Flags().Lookup("skip-self-update") == nil || cmd.Flags().Lookup("quiet") == nil {
		t.Fatal("upgrade missing flags")
	}
}

func TestBuildUpgradePlanForTest_FromFixture(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "pourover.lua")
	if err := os.WriteFile(configPath, []byte(`return {
  packages = { formulae = { "git", "fzf" }, casks = { "raycast" } },
  files = { links = {} },
  policy = { uninstall_mode = "safe" },
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := &stubBrewRunner{formulae: "git\n", casks: "raycast\n"}
	p, err := buildUpgradePlanForTest(context.Background(), configPath, runner)
	if err != nil {
		t.Fatal(err)
	}
	if names := plan.ActionNames(p, plan.ActionFormulaUpgrade); len(names) != 1 || names[0] != "git" {
		t.Fatalf("formula upgrades = %v", names)
	}
	if names := plan.ActionNames(p, plan.ActionCaskUpgrade); len(names) != 1 || names[0] != "raycast" {
		t.Fatalf("cask upgrades = %v", names)
	}
}

func TestUpgradeDryRun_MergesPlans(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "pourover.lua")
	if err := os.WriteFile(configPath, []byte(`return {
  packages = { formulae = { "git", "fzf" }, casks = {} },
  files = { links = {} },
  policy = { uninstall_mode = "safe" },
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := &stubBrewRunner{formulae: "git\n", casks: ""}
	up, err := buildUpgradePlanForTest(context.Background(), configPath, runner)
	if err != nil {
		t.Fatal(err)
	}
	ap, _ := isolatedPlan(t, configPath, runner)
	combined := plan.MergePlans(up, ap)
	types := plan.ActionTypes(combined)
	if len(types) < 2 || types[0] != plan.ActionFormulaUpgrade || types[1] != plan.ActionFormulaInstall {
		t.Fatalf("combined types = %v, want upgrade then install", types)
	}
	_ = cobra.Command{}
}

func stubSelfUpdate(t *testing.T, fn func(selfupdate.Options) (selfupdate.Result, error)) {
	t.Helper()
	prev := selfUpdateFn
	selfUpdateFn = fn
	t.Cleanup(func() { selfUpdateFn = prev })
	stubHomebrewManaged(t, false)
}

func stubHomebrewManaged(t *testing.T, managed bool) {
	t.Helper()
	prev := homebrewManagedFn
	homebrewManagedFn = func() bool { return managed }
	t.Cleanup(func() { homebrewManagedFn = prev })
}

func TestUpgradeSelfUpdate_HomebrewSkipped(t *testing.T) {
	stubSelfUpdate(t, func(selfupdate.Options) (selfupdate.Result, error) {
		t.Fatal("self-update must not run for a Homebrew install")
		return selfupdate.Result{}, nil
	})
	stubHomebrewManaged(t, true)
	for _, current := range []string{"0.3.0", "dev"} {
		cmd, out, errOut := newBufferedCmd()
		upgradeSelfUpdate(cmd, current)
		if !strings.Contains(errOut.String(), "Skipping self-update: Homebrew manages pourover") ||
			!strings.Contains(errOut.String(), "brew upgrade pourover") {
			t.Fatalf("stderr = %q", errOut.String())
		}
		if n := strings.Count(strings.TrimSpace(errOut.String()), "\n"); n != 0 {
			t.Fatalf("note should be one line, got %q", errOut.String())
		}
		if out.Len() != 0 {
			t.Fatalf("stdout = %q, want empty", out.String())
		}
	}
}

func TestSelfUpdateCmd_HomebrewLeavesBinaryAlone(t *testing.T) {
	stubSelfUpdate(t, func(selfupdate.Options) (selfupdate.Result, error) {
		t.Fatal("self-update must not run for a Homebrew install")
		return selfupdate.Result{}, nil
	})
	stubHomebrewManaged(t, true)
	for _, tc := range []struct {
		current string
		force   bool
	}{{"0.3.0", false}, {"0.3.0", true}, {"dev", false}, {"dev", true}} {
		cmd, out, _ := newBufferedCmd()
		if err := runSelfUpdate(cmd, tc.current, tc.force); err != nil {
			t.Fatalf("%+v: err = %v, want nil", tc, err)
		}
		if !strings.Contains(out.String(), "pourover was installed with Homebrew. Update it with: brew upgrade pourover") {
			t.Fatalf("%+v: stdout = %q", tc, out.String())
		}
	}
}

func newBufferedCmd() (*cobra.Command, *bytes.Buffer, *bytes.Buffer) {
	cmd := &cobra.Command{}
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	return cmd, &out, &errOut
}

func TestUpgradeSelfUpdate_DevBuildSkipped(t *testing.T) {
	for _, current := range []string{"dev", "", "abc123"} {
		stubSelfUpdate(t, func(selfupdate.Options) (selfupdate.Result, error) {
			t.Fatalf("self-update must not run for %q", current)
			return selfupdate.Result{}, nil
		})
		cmd, _, errOut := newBufferedCmd()
		upgradeSelfUpdate(cmd, current)
		if !strings.Contains(errOut.String(), "Skipping self-update: development build") {
			t.Fatalf("stderr = %q", errOut.String())
		}
		if n := strings.Count(strings.TrimSpace(errOut.String()), "\n"); n != 0 {
			t.Fatalf("note should be one line, got %q", errOut.String())
		}
	}
}

func TestUpgradeSelfUpdate_FailureIsWarning(t *testing.T) {
	stubSelfUpdate(t, func(selfupdate.Options) (selfupdate.Result, error) {
		return selfupdate.Result{}, errors.New("fetch release: HTTP 403: rate limited")
	})
	cmd, out, errOut := newBufferedCmd()
	upgradeSelfUpdate(cmd, "0.1.0")
	if !strings.Contains(errOut.String(), "Warning: self-update failed: fetch release: HTTP 403") ||
		!strings.Contains(errOut.String(), "continuing with package upgrades") {
		t.Fatalf("stderr = %q", errOut.String())
	}
	if out.Len() != 0 {
		t.Fatalf("warning should go to stderr, stdout = %q", out.String())
	}
}

func TestUpgradeSelfUpdate_UpdatedNotesNextRun(t *testing.T) {
	var got selfupdate.Options
	stubSelfUpdate(t, func(o selfupdate.Options) (selfupdate.Result, error) {
		got = o
		return selfupdate.Result{Updated: true, CurrentTag: "0.1.0", LatestTag: "0.2.0"}, nil
	})
	cmd, _, errOut := newBufferedCmd()
	upgradeSelfUpdate(cmd, "0.1.0")
	if got.Current != "0.1.0" || got.Force {
		t.Fatalf("options = %+v", got)
	}
	if !strings.Contains(errOut.String(), "pourover 0.2.0 takes effect on the next run") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestUpgradeSelfUpdate_UpToDateNoNote(t *testing.T) {
	stubSelfUpdate(t, func(selfupdate.Options) (selfupdate.Result, error) {
		return selfupdate.Result{CurrentTag: "0.2.0", LatestTag: "0.2.0"}, nil
	})
	cmd, _, errOut := newBufferedCmd()
	upgradeSelfUpdate(cmd, "0.2.0")
	if errOut.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", errOut.String())
	}
}

func TestSelfUpdateCmd_DevBuildRequiresForce(t *testing.T) {
	called := false
	var got selfupdate.Options
	stubSelfUpdate(t, func(o selfupdate.Options) (selfupdate.Result, error) {
		called = true
		got = o
		return selfupdate.Result{Updated: true}, nil
	})
	cmd, _, _ := newBufferedCmd()
	err := runSelfUpdate(cmd, "dev", false)
	if err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("err = %v, want --force hint", err)
	}
	if called {
		t.Fatal("self-update ran without --force on a dev build")
	}
	if err := runSelfUpdate(cmd, "dev", true); err != nil {
		t.Fatal(err)
	}
	if !called || !got.Force || got.Current != "dev" {
		t.Fatalf("forced options = %+v called=%v", got, called)
	}
}

func TestSelfUpdateCmd_HasForceFlag(t *testing.T) {
	if NewSelfUpdateCmd().Flags().Lookup("force") == nil {
		t.Fatal("self-update missing --force")
	}
}

type brewUpdateRecorder struct {
	stubBrewRunner
	updated bool
}

func (r *brewUpdateRecorder) Run(ctx context.Context, args ...string) ([]byte, error) {
	if len(args) == 1 && args[0] == "update" {
		r.updated = true
	}
	return r.stubBrewRunner.Run(ctx, args...)
}

func TestUpgradePlanFor_DryRunSkipsBrewUpdate(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "pourover.lua")
	if err := os.WriteFile(configPath, []byte(`return {
  packages = { formulae = { "git" }, casks = {} },
  files = { links = {} },
  policy = { uninstall_mode = "safe" },
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	dry := &brewUpdateRecorder{stubBrewRunner: stubBrewRunner{formulae: "git\n"}}
	p, err := upgradePlanFor(context.Background(), configPath, dry, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if dry.updated {
		t.Fatal("dry run ran brew update")
	}
	if names := plan.ActionNames(p, plan.ActionFormulaUpgrade); len(names) != 1 || names[0] != "git" {
		t.Fatalf("formula upgrades = %v", names)
	}

	live := &brewUpdateRecorder{stubBrewRunner: stubBrewRunner{formulae: "git\n"}}
	if _, err := upgradePlanFor(context.Background(), configPath, live, false, nil); err != nil {
		t.Fatal(err)
	}
	if !live.updated {
		t.Fatal("real upgrade should run brew update")
	}
}
