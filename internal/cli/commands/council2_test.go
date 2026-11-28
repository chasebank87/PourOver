package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/exec"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/lock"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/spf13/cobra"
)

func bufferedCmd(in string) (*cobra.Command, *bytes.Buffer, *bytes.Buffer) {
	cmd := &cobra.Command{}
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(in))
	cmd.SetContext(context.Background())
	return cmd, &out, &errOut
}

func stubInteractive(t *testing.T, v bool) {
	t.Helper()
	prev := stdinInteractive
	stdinInteractive = func(*cobra.Command) bool { return v }
	t.Cleanup(func() { stdinInteractive = prev })
}

func TestPrintPlan_OnlyHeldBackRemoves(t *testing.T) {
	cmd, out, _ := bufferedCmd("")
	v := planView{Deferred: []plan.Action{{Type: plan.ActionFormulaRemove, Name: "wget"}, {Type: plan.ActionCaskRemove, Name: "vlc"}}}
	if err := printPlan(cmd, v, false); err != nil {
		t.Fatal(err)
	}
	want := "No changes. (2 removals held back: run with --prune to remove)\n" +
		"Held back (not removed; run with --prune to remove):\n" +
		"  remove formula wget\n" +
		"  remove cask vlc\n"
	if out.String() != want {
		t.Fatalf("output =\n%s\nwant\n%s", out.String(), want)
	}
}

func TestPrintPlan_DiffTextAndJSON(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, ".rc")
	if err := os.WriteFile(target, []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionFormulaInstall, Name: "fzf"},
		{Type: plan.ActionLinkUpdate, Name: target, Source: "rc"},
	}}
	v := planView{Plan: p, ShowDiff: true, Diffs: []plan.FileDiff{{Target: target, Type: plan.ActionLinkUpdate, Diff: "--- a\n+++ b\n@@ -1 +1,2 @@\n a\n+b\n"}}}

	cmd, out, _ := bufferedCmd("")
	if err := printPlan(cmd, v, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "+b\n") || strings.Contains(out.String(), "\x1b[") {
		t.Fatalf("text diff (no color off a terminal) =\n%q", out.String())
	}

	cmd, out, _ = bufferedCmd("")
	if err := printPlan(cmd, v, true); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Actions []map[string]any `json:"actions"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc.Actions[0]["diff"]; ok {
		t.Fatal("non-file action has a diff")
	}
	if d, _ := doc.Actions[1]["diff"].(string); !strings.Contains(d, "+b") || doc.Actions[1]["type"] != string(plan.ActionLinkUpdate) {
		t.Fatalf("file action = %+v", doc.Actions[1])
	}

	// Without --diff the JSON has no diff fields.
	v.ShowDiff = false
	cmd, out, _ = bufferedCmd("")
	if err := printPlan(cmd, v, true); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), `"diff"`) {
		t.Fatalf("diff without --diff:\n%s", out.String())
	}
}

func TestApply_DiffRequiresDryRun(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _, _ := testRoot(NewApplyCmd(), "apply", "--diff")
	root.SetContext(context.Background())
	err := root.Execute()
	var u *UsageError
	if !errors.As(err, &u) {
		t.Fatalf("err = %v, want usage error", err)
	}
}

func heldBackResult(first bool) engine.PlanResult {
	return engine.PlanResult{
		Plan:            plan.Plan{Actions: []plan.Action{{Type: plan.ActionFormulaInstall, Name: "fzf"}}},
		DeferredRemoves: []plan.Action{{Type: plan.ActionFormulaRemove, Name: "wget"}},
		FirstApply:      first,
	}
}

func TestResolveDeferredRemoves(t *testing.T) {
	stubInteractive(t, true)

	cmd, _, errOut := bufferedCmd("y\n")
	res, optedIn, err := resolveDeferredRemoves(cmd, "", heldBackResult(false), false)
	if err != nil || !optedIn || len(res.DeferredRemoves) != 0 || len(plan.ActionNames(res.Plan, plan.ActionFormulaRemove)) != 1 {
		t.Fatalf("yes: optedIn=%v res=%+v err=%v", optedIn, res, err)
	}
	if !strings.Contains(errOut.String(), "asked once") {
		t.Fatalf("prompt = %q", errOut.String())
	}

	cmd, _, errOut = bufferedCmd("n\n")
	res, optedIn, err = resolveDeferredRemoves(cmd, "", heldBackResult(false), false)
	if err != nil || optedIn || len(res.DeferredRemoves) != 1 || !strings.Contains(errOut.String(), "Run with --prune") {
		t.Fatalf("no: optedIn=%v deferred=%v err=%v out=%q", optedIn, res.DeferredRemoves, err, errOut.String())
	}

	// --yes never opts in: it lists what is held back.
	cmd, _, errOut = bufferedCmd("y\n")
	res, optedIn, err = resolveDeferredRemoves(cmd, "", heldBackResult(false), true)
	if err != nil || optedIn || len(res.DeferredRemoves) != 1 {
		t.Fatalf("--yes: optedIn=%v err=%v", optedIn, err)
	}
	if got := errOut.String(); strings.Contains(got, "Remove installed packages") || !strings.Contains(got, "  remove formula wget\n") || strings.Contains(got, "would remove") {
		t.Fatalf("--yes output = %q", got)
	}

	// The first apply is never asked.
	cmd, _, errOut = bufferedCmd("y\n")
	_, optedIn, _ = resolveDeferredRemoves(cmd, "", heldBackResult(true), false)
	if optedIn || !strings.Contains(errOut.String(), "First apply") {
		t.Fatalf("first apply: optedIn=%v out=%q", optedIn, errOut.String())
	}

	// Not a terminal: listed, not asked.
	stubInteractive(t, false)
	cmd, _, _ = bufferedCmd("y\n")
	if _, optedIn, _ := resolveDeferredRemoves(cmd, "", heldBackResult(false), false); optedIn {
		t.Fatal("non-interactive stdin opted in")
	}
}

func TestResolveDeferredRemoves_CancelAtPrompt(t *testing.T) {
	stubInteractive(t, true)
	cmd, _, _ := bufferedCmd("")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd.SetContext(ctx)
	if _, _, err := resolveDeferredRemoves(cmd, "", heldBackResult(false), false); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestUpgradeApplyPlanOptions_DryRunMatchesRealRun(t *testing.T) {
	dry := upgradeApplyPlanOptions("/c/pourover.lua", nil, "/s", true, false)
	real := upgradeApplyPlanOptions("/c/pourover.lua", nil, "/s", true, true)
	if !dry.AllowFirstApplyRemoves || !real.AllowFirstApplyRemoves || dry.Persist || !real.Persist {
		t.Fatalf("dry=%+v real=%+v", dry, real)
	}
}

func TestPrintBackups_UsesHomeTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var out bytes.Buffer
	backupPath := filepath.Join(home, "backups", ".zshrc")
	if err := os.MkdirAll(filepath.Dir(backupPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backupPath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	printBackups(&out, []exec.FileBackup{{Target: filepath.Join(home, ".zshrc"), Path: backupPath}})
	if !strings.Contains(out.String(), "backed up ~/.zshrc -> ~/backups/.zshrc") {
		t.Fatalf("output = %q", out.String())
	}
}

func writeBackupFixture(t *testing.T, stateDir, target, content string, at time.Time) string {
	t.Helper()
	dest := filepath.Join(exec.BackupDir(stateDir), at.UTC().Format("20060102T150405.000000000Z"), strings.TrimPrefix(target, "/"))
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := engine.RecordFileBackup(stateDir, exec.FileBackup{Target: target, Path: dest}, at); err != nil {
		t.Fatal(err)
	}
	return dest
}

func TestBackupsListRestore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	stateDir := filepath.Join(home, "state")
	target := filepath.Join(home, ".zshrc")
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	writeBackupFixture(t, stateDir, target, "old", t0)
	newest := writeBackupFixture(t, stateDir, target, "new", t0.Add(time.Hour))
	if err := os.WriteFile(target, []byte("live"), 0o644); err != nil {
		t.Fatal(err)
	}

	groups, err := engine.ListFileBackups(stateDir, "")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := printFileBackups(&out, groups, false); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 || lines[0] != "~/.zshrc" || !strings.HasSuffix(lines[1], paths.DisplayHome(newest)) || !strings.Contains(lines[1], "3 B") {
		t.Fatalf("list =\n%s", out.String())
	}
	out.Reset()
	if err := printFileBackups(&out, groups, true); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Targets []engine.FileBackupGroup `json:"targets"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || len(doc.Targets) != 1 || len(doc.Targets[0].Backups) != 2 {
		t.Fatalf("json = %s (%v)", out.String(), err)
	}

	// Declined: nothing changes.
	cmd, _, _ := bufferedCmd("n\n")
	if err := backupsRestoreIn(cmd, stateDir, "~/.zshrc", false, t0.Add(2*time.Hour)); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("declined err = %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "live" {
		t.Fatalf("declined restore changed target: %q", got)
	}

	cmd, stdout, errOut := bufferedCmd("y\n")
	if err := backupsRestoreIn(cmd, stateDir, "~/.zshrc", false, t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "new" {
		t.Fatalf("target = %q, want newest backup", got)
	}
	if !strings.Contains(errOut.String(), "will be backed up first") || !strings.Contains(stdout.String(), "backed up ~/.zshrc -> ") {
		t.Fatalf("stdout=%q stderr=%q", stdout.String(), errOut.String())
	}

	// By backup path, with --yes.
	old := filepath.Join(exec.BackupDir(stateDir), t0.Format("20060102T150405.000000000Z"), strings.TrimPrefix(target, "/"))
	cmd, _, _ = bufferedCmd("")
	if err := backupsRestoreIn(cmd, stateDir, old, true, t0.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "old" {
		t.Fatalf("target = %q, want old", got)
	}
}

func TestBackupsPruneOptions(t *testing.T) {
	opts, err := backupsPruneOptions(false, 1, "")
	if err != nil || opts.Keep != 1 || opts.OlderThan != engine.RetainFileBackupAge {
		t.Fatalf("defaults = %+v (%v)", opts, err)
	}
	opts, err = backupsPruneOptions(true, 3, "")
	if err != nil || opts.Keep != 3 || opts.OlderThan != 0 {
		t.Fatalf("--keep 3 = %+v (%v)", opts, err)
	}
	opts, err = backupsPruneOptions(false, 1, "2w")
	if err != nil || opts.OlderThan != 14*24*time.Hour {
		t.Fatalf("--older-than 2w = %+v (%v)", opts, err)
	}
	if _, err := backupsPruneOptions(true, 0, ""); err == nil {
		t.Fatal("--keep 0: want error")
	}
	for in, want := range map[string]time.Duration{"90d": 90 * 24 * time.Hour, "12h": 12 * time.Hour, "1.5d": 36 * time.Hour} {
		if got, err := parseAge(in); err != nil || got != want {
			t.Fatalf("parseAge(%q) = %v (%v), want %v", in, got, err, want)
		}
	}
	if _, err := parseAge("soon"); err == nil {
		t.Fatal("parseAge(soon): want error")
	}
}

func TestRollback_ExplicitNeverAppliedWarnsAndLimitsAboveConfirm(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".pourover")
	configPath := filepath.Join(cfgDir, "pourover.lua")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(`return { packages = { formulae = { "git" } } }`), 0o644); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(home, "state")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	built, err := generation.Build(stateDir, cfgDir, config.Manifest{Packages: config.Packages{Formulae: []string{"git", "fzf"}}}, t0)
	if err != nil {
		t.Fatal(err)
	}
	runner := &installRecordingRunner{listFormula: []byte("git\n"), listCask: []byte("")}
	cmd, out, errOut := bufferedCmd("n\n")
	err = rollbackWith(cmd, runner, configPath, stateDir, rollbackFlags{id: built.Manifest.ID}, false)
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("err = %v", err)
	}
	e := errOut.String()
	limits := strings.Index(e, "Rollback limits:")
	prompt := strings.Index(e, "Roll back to generation")
	if !strings.Contains(e, "was never applied successfully") || limits < 0 || prompt < 0 || limits > prompt {
		t.Fatalf("stderr = %q", e)
	}
	if strings.Count(out.String(), "install formula fzf") != 1 {
		t.Fatalf("plan printed %d times:\n%s", strings.Count(out.String(), "install formula fzf"), out.String())
	}
}

func TestMutatingCommandsTakeRunLock(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".pourover")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "pourover.lua"), []byte(`return { files = { links = { { source = "a", target = "~/.a" } } } }`), 0o644); err != nil {
		t.Fatal(err)
	}
	stateDir, err := paths.DefaultStateDir()
	if err != nil {
		t.Fatal(err)
	}
	held, err := engine.AcquireRunLock(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()

	for name, tc := range map[string]struct {
		cmd  *cobra.Command
		args []string
	}{
		"files unmanage":     {NewFilesCmd(), []string{"files", "unmanage", "~/.a"}},
		"backup":             {NewBackupCmd(), []string{"backup"}},
		"backups prune":      {NewBackupsCmd(), []string{"backups", "prune"}},
		"backups restore":    {NewBackupsCmd(), []string{"backups", "restore", "~/.a", "--yes"}},
		"config git restore": {NewConfigCmd(), []string{"config", "git", "restore", "https://example.invalid/x.git", "--force"}},
	} {
		root, _, _ := testRoot(tc.cmd, tc.args...)
		root.SetContext(context.Background())
		err := root.Execute()
		var busy *lock.BusyError
		if !errors.As(err, &busy) {
			t.Fatalf("%s: err = %v, want run lock busy", name, err)
		}
	}
}
