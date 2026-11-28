package commands

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/state"
)

// rollbackFixture writes a config and stores generation gen in <home>/state.
func rollbackFixture(t *testing.T, m config.Manifest, files map[string]string) (configPath, stateDir, id string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".pourover")
	configPath = filepath.Join(cfgDir, "pourover.lua")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(`return { packages = { formulae = { "git" } } }`), 0o644); err != nil {
		t.Fatal(err)
	}
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(cfgDir, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stateDir = filepath.Join(home, "state")
	built, err := generation.Build(stateDir, cfgDir, m, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return configPath, stateDir, built.Manifest.ID
}

func TestRollback_NoChangesPrintedOnce(t *testing.T) {
	configPath, stateDir, id := rollbackFixture(t, config.Manifest{Packages: config.Packages{Formulae: []string{"git"}}}, nil)
	runner := &installRecordingRunner{listFormula: []byte("git\n"), listCask: []byte("")}
	cmd, out, errOut := bufferedCmd("")
	if err := rollbackWith(cmd, runner, configPath, stateDir, rollbackFlags{id: id, autoYes: true}, false); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String()+errOut.String(), "No changes."); n != 1 {
		t.Fatalf("\"No changes.\" printed %d times\nstdout=%q\nstderr=%q", n, out.String(), errOut.String())
	}
}

func TestRollback_DryRunDiff(t *testing.T) {
	m := config.Manifest{Files: config.Files{Managed: []config.ManagedFile{{Source: "rc", Target: "~/.rc"}}}}
	configPath, stateDir, id := rollbackFixture(t, m, map[string]string{"rc": "from generation\n"})
	home, _ := os.UserHomeDir()
	if err := os.WriteFile(filepath.Join(home, ".rc"), []byte("live\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := &installRecordingRunner{listFormula: []byte(""), listCask: []byte("")}
	cmd, out, _ := bufferedCmd("")
	if err := rollbackWith(cmd, runner, configPath, stateDir, rollbackFlags{id: id, dryRun: true, diff: true}, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"-live", "+from generation"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("dry-run --diff output missing %q:\n%s", want, out.String())
		}
	}

	cmd, out, _ = bufferedCmd("")
	if err := rollbackWith(cmd, runner, configPath, stateDir, rollbackFlags{id: id, dryRun: true}, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "+from generation") {
		t.Fatalf("diff shown without --diff:\n%s", out.String())
	}
}

func TestRollback_DiffNeedsDryRun(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _, _ := testRoot(NewRollbackCmd(), "rollback", "--diff")
	err := root.Execute()
	var u *UsageError
	if !errors.As(err, &u) || !strings.Contains(err.Error(), "--diff") {
		t.Fatalf("err = %v, want --diff usage error", err)
	}
}

func TestWriteFancyPlan_HeaderNamesCommand(t *testing.T) {
	var buf bytes.Buffer
	writeFancyPlan(&buf, "upgrade (dry run)", plan.Plan{Actions: []plan.Action{{Type: plan.ActionFormulaInstall, Name: "fzf"}}})
	got := buf.String()
	if !strings.HasPrefix(got, "☕ PourOver  upgrade (dry run)\n") || !strings.Contains(got, "install formula fzf") {
		t.Fatalf("output = %q", got)
	}
	if (planView{}).title() != "plan" {
		t.Fatal("default title should be plan")
	}
}

func TestInit_PrintsHomeAbbreviatedPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root, out, _ := testRoot(NewInitCmd(), "init")
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "in ~/.pourover") || strings.Contains(out.String(), home) {
		t.Fatalf("init output = %q", out.String())
	}
	root, _, _ = testRoot(NewInitCmd(), "init")
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "~/.pourover/pourover.lua") || strings.Contains(err.Error(), home) {
		t.Fatalf("second init err = %v", err)
	}
}

func TestResolveDeferredRemoves_NoIsRememberedForThatSet(t *testing.T) {
	stubInteractive(t, true)
	stateDir := t.TempDir()
	cmd, _, _ := bufferedCmd("n\n")
	res := heldBackResult(false)
	if _, optedIn, err := resolveDeferredRemoves(cmd, stateDir, res, false); err != nil || optedIn {
		t.Fatalf("no: optedIn=%v err=%v", optedIn, err)
	}
	lock, err := state.LoadLock(stateDir)
	if err != nil || lock.RemovalsDeclinedSet != engine.DeferredRemovesKey(res.DeferredRemoves) || lock.RemovalsConfirmed {
		t.Fatalf("lock = %+v (%v), want the declined set recorded", lock, err)
	}

	// A plan that reports this set as declined is not asked about again.
	res.RemovalsDeclined = true
	cmd, _, errOut := bufferedCmd("y\n")
	if _, optedIn, err := resolveDeferredRemoves(cmd, stateDir, res, false); err != nil || optedIn {
		t.Fatalf("declined set: optedIn=%v err=%v", optedIn, err)
	}
	if strings.Contains(errOut.String(), engine.DeferredRemovesPrompt(res.DeferredRemoves)) {
		t.Fatalf("asked again: %q", errOut.String())
	}
}
