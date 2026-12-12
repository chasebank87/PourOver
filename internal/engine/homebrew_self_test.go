package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/plan"
)

func stubEngineHomebrewManaged(t *testing.T, managed bool) {
	t.Helper()
	prev := homebrewManagedFn
	homebrewManagedFn = func() bool { return managed }
	t.Cleanup(func() { homebrewManagedFn = prev })
}

func TestProtectSelfInstall(t *testing.T) {
	in := discovery.BrewState{ProtectedFormulae: []string{"openssl@3"}}
	if got := protectSelfInstall(in, false); len(got.ProtectedFormulae) != 1 || len(got.ProtectedTaps) != 0 {
		t.Fatalf("script install: protected = %v / %v", got.ProtectedFormulae, got.ProtectedTaps)
	}
	got := protectSelfInstall(in, true)
	if !slices.Contains(got.ProtectedFormulae, "pourover") || !slices.Contains(got.ProtectedFormulae, "openssl@3") {
		t.Fatalf("ProtectedFormulae = %v", got.ProtectedFormulae)
	}
	if !slices.Equal(got.ProtectedTaps, []string{"chasebank87/tap"}) {
		t.Fatalf("ProtectedTaps = %v", got.ProtectedTaps)
	}
	if len(in.ProtectedFormulae) != 1 {
		t.Fatal("protectSelfInstall must not modify its input")
	}
}

// A Homebrew-installed pourover that packages.lua does not declare must never
// be planned for removal, even with removals opted in (--prune).
func TestPlanFor_HomebrewPouroverNeverRemoved(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	configPath := writeConfig(t, filepath.Join(root, "cfg"), `return { packages = { formulae = { "git" } }, policy = { uninstall_mode = "strict" } }`)
	runner := &stubBrewRunner{formulae: "git\npourover\nwget\n"}
	ctx := context.Background()

	for _, managed := range []bool{true, false} {
		stubEngineHomebrewManaged(t, managed)
		res, err := PlanFor(ctx, PlanOptions{ConfigPath: configPath, Runner: runner, StateDir: filepath.Join(root, "state"), AllowFirstApplyRemoves: true})
		if err != nil {
			t.Fatal(err)
		}
		names := plan.ActionNames(res.Plan, plan.ActionFormulaRemove)
		want := []string{"wget"}
		if !managed {
			want = []string{"pourover", "wget"}
		}
		if !slices.Equal(names, want) {
			t.Fatalf("managed=%v: formula removes = %v, want %v", managed, names, want)
		}
	}
}

// upgrade upgrades a Homebrew-installed pourover with brew, so the user does
// not have to run `brew upgrade pourover` separately.
func TestBuildUpgradePlan_HomebrewSelf(t *testing.T) {
	configPath := writeUpgradeFixture(t) // declares only git
	for _, tc := range []struct {
		name        string
		managed     bool
		includeSelf bool
		outdated    string
		want        []string
	}{
		{"managed and outdated", true, true, "git\npourover\n", []string{"git", "pourover"}},
		{"managed, up to date", true, true, "git\n", []string{"git"}},
		{"skip self-update", true, false, "git\npourover\n", []string{"git"}},
		{"script install", false, true, "git\npourover\n", []string{"git"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubEngineHomebrewManaged(t, tc.managed)
			runner := &stubBrewRunner{
				formulae:         "git\npourover\n",
				outdatedFormulae: tc.outdated,
				outdatedSet:      true,
			}
			p, err := BuildUpgradePlan(context.Background(), configPath, runner, nil, UpgradePlanOptions{IncludeSelf: tc.includeSelf})
			if err != nil {
				t.Fatal(err)
			}
			if got := plan.ActionNames(p, plan.ActionFormulaUpgrade); !slices.Equal(got, tc.want) {
				t.Fatalf("formula upgrades = %v, want %v", got, tc.want)
			}
			if got, want := UpgradesSelf(p), slices.Contains(tc.want, "pourover"); got != want {
				t.Fatalf("UpgradesSelf = %v, want %v", got, want)
			}
			// The dry-run preview plans the same upgrade.
			preview, err := PreviewUpgradePlan(context.Background(), configPath, runner, nil, UpgradePlanOptions{IncludeSelf: tc.includeSelf})
			if err != nil {
				t.Fatal(err)
			}
			if got := plan.ActionNames(preview, plan.ActionFormulaUpgrade); !slices.Equal(got, tc.want) {
				t.Fatalf("preview formula upgrades = %v, want %v", got, tc.want)
			}
		})
	}
}

// A pourover that packages.lua already declares is upgraded once, not twice.
func TestBuildUpgradePlan_HomebrewSelfDeclared(t *testing.T) {
	stubEngineHomebrewManaged(t, true)
	configPath := filepath.Join(t.TempDir(), "pourover.lua")
	if err := os.WriteFile(configPath, []byte(`return {
  packages = { formulae = { "pourover" }, casks = {} },
  files = { links = {} },
  policy = { uninstall_mode = "safe" },
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := &stubBrewRunner{formulae: "pourover\n", outdatedFormulae: "pourover\n", outdatedSet: true}
	p, err := BuildUpgradePlan(context.Background(), configPath, runner, nil, UpgradePlanOptions{IncludeSelf: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.ActionNames(p, plan.ActionFormulaUpgrade); !slices.Equal(got, []string{"pourover"}) {
		t.Fatalf("formula upgrades = %v", got)
	}
}

func TestUpgradesSelf_TapQualified(t *testing.T) {
	p := plan.Plan{Actions: []plan.Action{{Type: plan.ActionFormulaUpgrade, Name: "chasebank87/tap/pourover"}}}
	if !UpgradesSelf(p) {
		t.Fatal("tap-qualified pourover not detected")
	}
	p = plan.Plan{Actions: []plan.Action{{Type: plan.ActionFormulaUpgrade, Name: "pourover-extra"}}}
	if UpgradesSelf(p) {
		t.Fatal("look-alike formula detected as pourover")
	}
}
