package engine

import (
	"context"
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
