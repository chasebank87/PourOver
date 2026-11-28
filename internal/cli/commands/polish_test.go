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
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/state"
	"github.com/spf13/cobra"
)

// testRoot builds a root with the global persistent flags and one child.
func testRoot(child *cobra.Command, args ...string) (*cobra.Command, *bytes.Buffer, *bytes.Buffer) {
	root := &cobra.Command{Use: "pourover", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().String("config", "", "")
	root.PersistentFlags().Bool("json", false, "")
	root.PersistentFlags().BoolP("verbose", "v", false, "")
	root.AddCommand(child)
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetIn(strings.NewReader(""))
	root.SetArgs(args)
	return root, &out, &errOut
}

func TestPrintPlan_TextSummaryAndDeferred(t *testing.T) {
	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)
	v := planView{
		Plan: plan.Plan{Actions: []plan.Action{
			{Type: plan.ActionFormulaInstall, Name: "fzf"},
			{Type: plan.ActionDefaultsWrite, Name: "com.apple.dock autohide", Domain: "com.apple.dock", Key: "autohide", Value: "true", Kind: "bool"},
		}},
		Deferred: []plan.Action{{Type: plan.ActionFormulaRemove, Name: "wget"}},
	}
	if err := printPlan(cmd, v, false); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"install formula fzf",
		"Held back (1; not removed; run with --prune to remove):\n  remove formula wget\n",
		"Plan: 1 to add, 1 to change, 0 to remove.",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("output missing %q:\n%s", want, got)
		}
	}

	out.Reset()
	if err := printPlan(cmd, planView{}, false); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "No changes." {
		t.Fatalf("empty plan output = %q", out.String())
	}
}

func TestPrintPlan_JSONSummaryKeepsActions(t *testing.T) {
	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)
	v := planView{Plan: plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionFormulaInstall, Name: "fzf"},
		{Type: plan.ActionCaskRemove, Name: "vlc"},
	}}}
	if err := printPlan(cmd, v, true); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Actions    []plan.Action      `json:"actions"`
		Summary    engine.PlanSummary `json:"summary"`
		HasChanges bool               `json:"has_changes"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, out.String())
	}
	if len(doc.Actions) != 2 || doc.Actions[0].Name != "fzf" || !doc.HasChanges {
		t.Fatalf("doc = %+v", doc)
	}
	if doc.Summary != (engine.PlanSummary{Add: 1, Remove: 1, Total: 2}) {
		t.Fatalf("summary = %+v", doc.Summary)
	}
	if strings.Contains(out.String(), "deferred_removes") {
		t.Fatal("deferred_removes should be omitted when empty")
	}
}

func TestShowPlan_ExitCode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	configPath := filepath.Join(home, "cfg", "pourover.lua")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(`return { packages = { formulae = { "git", "fzf" } } }`), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(runner *stubBrewRunner) error {
		root, _, _ := testRoot(&cobra.Command{Use: "plan", RunE: func(cmd *cobra.Command, args []string) error {
			return showPlan(cmd, runner, planFlags{exitCode: true})
		}}, "--config", configPath, "plan")
		root.SetContext(context.Background())
		return root.Execute()
	}
	err := run(&stubBrewRunner{formulae: "git\n"})
	var codeErr *ExitCodeError
	if !errors.As(err, &codeErr) || codeErr.Code != 2 {
		t.Fatalf("pending changes err = %v, want exit code 2", err)
	}
	if err := run(&stubBrewRunner{formulae: "git\nfzf\n"}); err != nil {
		t.Fatalf("no changes err = %v, want nil", err)
	}
	stateDir, _ := paths.DefaultStateDir()
	if _, err := os.Stat(generation.GenerationsDir(stateDir)); !os.IsNotExist(err) {
		t.Fatalf("plan stored a generation (err=%v)", err)
	}
}

func TestDoctorJSON(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	configPath := filepath.Join(home, "pourover.lua")
	if err := os.WriteFile(configPath, []byte(`return { packages = { formulae = {} } }`), 0o644); err != nil {
		t.Fatal(err)
	}
	root, out, _ := testRoot(NewDoctorCmd(), "--config", configPath, "--json", "doctor")
	err := root.Execute()
	var doc struct {
		Checks []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Detail string `json:"detail"`
		} `json:"checks"`
		OK bool `json:"ok"`
	}
	if jerr := json.Unmarshal(out.Bytes(), &doc); jerr != nil {
		t.Fatalf("json: %v\n%s", jerr, out.String())
	}
	var state string
	for _, c := range doc.Checks {
		if c.Name == "state" {
			state = c.Status
		}
	}
	// The temp HOME has no state dir yet: doctor warns (fresh machine) and must not create it.
	if state != "warn" || !doc.OK || err != nil {
		t.Fatalf("state=%q ok=%v err=%v", state, doc.OK, err)
	}
	stateDir, _ := paths.DefaultStateDir()
	if _, statErr := os.Stat(stateDir); !os.IsNotExist(statErr) {
		t.Fatalf("doctor created %s", stateDir)
	}
}

func TestHistoryAndGenerationsOutput(t *testing.T) {
	var out bytes.Buffer
	recs := []engine.HistoryRecord{{File: "b.json"}, {File: "a.json"}}
	recs[0].Entry.Timestamp = "2026-01-02T00:00:00Z"
	recs[0].Entry.Success = false
	recs[0].Entry.Error = "brew failed"
	recs[0].Entry.ActionCount = 3
	if err := printHistory(&out, recs, false); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "[FAIL] 2026-01-02T00:00:00Z  apply    3 action(s)  brew failed\n") {
		t.Fatalf("history text = %q", out.String())
	}
	out.Reset()
	if err := printHistory(&out, recs, true); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Entries []struct {
			File        string `json:"file"`
			ActionCount int    `json:"action_count"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || len(doc.Entries) != 2 || doc.Entries[0].ActionCount != 3 {
		t.Fatalf("history json = %s (%v)", out.String(), err)
	}

	out.Reset()
	gens := []engine.GenerationInfo{{ID: "g2", CreatedAt: "t2", Current: true, Activated: true, Formulae: 2}, {ID: "g1", CreatedAt: "t1", Activated: true}, {ID: "g0", CreatedAt: "t0"}}
	if err := printGenerations(&out, gens, false); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[0], "* g2") || !strings.HasPrefix(lines[1], "  g1") || !strings.HasPrefix(lines[2], "- g0") || lines[3] != generationsLegend {
		t.Fatalf("generations text = %q", out.String())
	}
	out.Reset()
	if err := printGenerations(&out, gens[1:2], false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), generationsLegend) {
		t.Fatalf("legend printed without markers: %q", out.String())
	}
	out.Reset()
	if err := printGenerations(&out, nil, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"generations": []`) {
		t.Fatalf("empty generations json = %s", out.String())
	}
}

func TestRollback_DryRunThenApply(t *testing.T) {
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
	build := func(formulae []string, at time.Time) string {
		res, err := generation.Build(stateDir, cfgDir, config.Manifest{Packages: config.Packages{Formulae: formulae}}, at)
		if err != nil {
			t.Fatal(err)
		}
		return res.Manifest.ID
	}
	prev := build([]string{"git", "fzf"}, t0)
	cur := build([]string{"git"}, t0.Add(time.Hour))
	if err := generation.SetCurrent(stateDir, cur); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{prev, cur} {
		at := t0.Add(time.Duration(i)*time.Hour + time.Minute)
		entry := state.NewHistoryEntry(plan.Plan{}, "", at, nil)
		entry.GenerationID = id
		if _, err := state.AppendHistory(stateDir, entry, at); err != nil {
			t.Fatal(err)
		}
	}

	runner := &installRecordingRunner{listFormula: []byte("git\n"), listCask: []byte("")}
	exec := func(flags rollbackFlags, in string) (string, string, error) {
		cmd := &cobra.Command{}
		var out, errOut bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		cmd.SetIn(strings.NewReader(in))
		cmd.SetContext(context.Background())
		err := rollbackWith(cmd, runner, configPath, stateDir, flags, false)
		return out.String(), errOut.String(), err
	}

	out, errOut, err := exec(rollbackFlags{dryRun: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "install formula fzf") || !strings.Contains(errOut, prev) || !strings.Contains(errOut, "at their current versions") {
		t.Fatalf("dry run out=%q err=%q", out, errOut)
	}
	if len(runner.installs) != 0 {
		t.Fatalf("dry run installed %v", runner.installs)
	}

	if _, _, err := exec(rollbackFlags{}, "n\n"); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("declined rollback err = %v", err)
	}
	if len(runner.installs) != 0 {
		t.Fatalf("declined rollback installed %v", runner.installs)
	}

	if _, _, err := exec(rollbackFlags{}, "y\n"); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if strings.Join(runner.installs, ",") != "fzf" {
		t.Fatalf("installs = %v", runner.installs)
	}
	got, err := generation.Current(stateDir)
	if err != nil || got != prev {
		t.Fatalf("current = %q (%v), want %s", got, err, prev)
	}
}

func TestExpandHomeAndConfigFlag(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	got, err := ExpandHome("~/cfg/pourover.lua")
	if err != nil || got != filepath.Join(home, "cfg", "pourover.lua") {
		t.Fatalf("ExpandHome = %q, %v", got, err)
	}
	if got, _ := ExpandHome("/abs/x"); got != "/abs/x" {
		t.Fatalf("abs = %q", got)
	}
	if got, _ := ExpandHome("~user/x"); got != "~user/x" {
		t.Fatalf("~user = %q", got)
	}

	var seen string
	root, _, _ := testRoot(&cobra.Command{Use: "x", RunE: func(cmd *cobra.Command, args []string) error {
		p, _, _, err := planDisplayOptions(cmd)
		seen = p
		return err
	}}, "--config", "~/my/pourover.lua", "x")
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if seen != filepath.Join(home, "my", "pourover.lua") {
		t.Fatalf("config = %q", seen)
	}
}

func TestGroupRunE_UnknownSubcommandIsUsageError(t *testing.T) {
	root, _, _ := testRoot(NewFilesCmd(), "files", "bogus")
	err := root.Execute()
	var u *UsageError
	if !errors.As(err, &u) || !strings.Contains(err.Error(), `unknown command "bogus"`) {
		t.Fatalf("err = %v, want usage error", err)
	}
}
