package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/exec"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/state"
)

func TestPlural(t *testing.T) {
	cases := []struct {
		n    int
		want string
	}{{0, "0 files"}, {1, "1 file"}, {2, "2 files"}}
	for _, c := range cases {
		if got := plural(c.n, "file", "files"); got != c.want {
			t.Errorf("plural(%d) = %q, want %q", c.n, got, c.want)
		}
	}
	if got := plural(1, "formula", "formulae"); got != "1 formula" {
		t.Errorf("got %q", got)
	}
}

func TestPrintGenerations_PluralizesCounts(t *testing.T) {
	var out bytes.Buffer
	gens := []engine.GenerationInfo{
		{ID: "g2", CreatedAt: "t2", Formulae: 1, Casks: 2, Mas: 1, Files: 1},
		{ID: "g1", CreatedAt: "t1", Formulae: 2, Casks: 1, Files: 0},
	}
	if err := printGenerations(&out, gens, false); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"1 formula, 2 casks, 1 mas, 1 file\n", "2 formulae, 1 cask, 0 mas, 0 files\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %q", want, text)
		}
	}
}

func TestPrintHistory_OneAction(t *testing.T) {
	var out bytes.Buffer
	recs := []engine.HistoryRecord{{File: "a.json"}}
	recs[0].Entry.Timestamp = "t"
	recs[0].Entry.Success = true
	recs[0].Entry.Kind = state.HistoryKindApply
	recs[0].Entry.ActionCount = 1
	if err := printHistory(&out, recs, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), " 1 action\n") {
		t.Fatalf("history = %q", out.String())
	}
}

func TestHeldBackText_Pluralizes(t *testing.T) {
	if got := noChangesHeldBackLine(1); got != "No changes. (1 removal held back: run with --prune to remove)" {
		t.Fatalf("got %q", got)
	}
	if got := noChangesHeldBackLine(2); !strings.Contains(got, "2 removals held back") {
		t.Fatalf("got %q", got)
	}
	var out bytes.Buffer
	printDeferredRemoves(&out, engine.PlanResult{DeferredRemoves: []plan.Action{{Type: plan.ActionFormulaRemove, Name: "wget"}}})
	if !strings.Contains(out.String(), "1 removal of undeclared packages held back") {
		t.Fatalf("deferred = %q", out.String())
	}
	if got := warningSuffix(1); got != " (1 warning)" {
		t.Fatalf("warningSuffix(1) = %q", got)
	}
	if got := warningSuffix(3); got != " (3 warnings)" {
		t.Fatalf("warningSuffix(3) = %q", got)
	}
}

func TestPruneFlagHelp_SaysOptInIsSaved(t *testing.T) {
	for _, cmd := range []string{"apply", "upgrade", "rollback"} {
		var usage string
		switch cmd {
		case "apply":
			usage = NewApplyCmd().Flags().Lookup("prune").Usage
		case "upgrade":
			usage = NewUpgradeCmd().Flags().Lookup("prune").Usage
		case "rollback":
			usage = NewRollbackCmd().Flags().Lookup("prune").Usage
		}
		if !strings.Contains(usage, "removes held-back undeclared packages and saves the opt-in") || strings.Contains(usage, "a no is also saved") {
			t.Errorf("%s --prune usage = %q", cmd, usage)
		}
	}
}

func TestGenerations_NoSubcommandRunsList(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, out, _ := testRoot(NewGenerationsCmd(), "generations")
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "No generations stored yet") {
		t.Fatalf("generations = %q", out.String())
	}

	root, out, _ = testRoot(NewGenerationsCmd(), "--json", "generations")
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"generations": []`) {
		t.Fatalf("generations --json = %q", out.String())
	}

	root, _, _ = testRoot(NewGenerationsCmd(), "generations", "bogus")
	var usage *UsageError
	if err := root.Execute(); !errors.As(err, &usage) {
		t.Fatalf("generations bogus err = %v, want usage error", err)
	}

	root, out, _ = testRoot(NewGenerationsCmd(), "generations", "list")
	if err := root.Execute(); err != nil || !strings.Contains(out.String(), "No generations stored yet") {
		t.Fatalf("generations list = %q (%v)", out.String(), err)
	}
}

func TestWithHomeTilde_OnlyRewritesGivenPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	stateDir := filepath.Join(home, "Library", "Application Support", "PourOver", "state")
	got := withHomeTilde(stateDir+"/activations.json: bad (move it aside)", stateDir, filepath.Join(home, "cfg", "pourover.lua"))
	if got != "~/Library/Application Support/PourOver/state/activations.json: bad (move it aside)" {
		t.Fatalf("got %q", got)
	}
	hint := `export PATH="` + home + `/bin:$PATH"`
	if got := withHomeTilde(hint, stateDir); got != hint {
		t.Fatalf("export hint rewritten: %q", got)
	}
	if got := withHomeTilde("/elsewhere/x", "/elsewhere/x"); got != "/elsewhere/x" {
		t.Fatalf("path outside HOME rewritten: %q", got)
	}
}

// stubDoctorPath puts brew and pourover stubs that exit 0 first on PATH.
func stubDoctorPath(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	for _, name := range []string{"brew", "pourover"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\necho stub 1.0\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
}

func TestDoctorText_ShowsHomePathsWithTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	stubDoctorPath(t)
	configPath := filepath.Join(home, ".pourover", "pourover.lua")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(`return { packages = { formulae = {} } }`), 0o644); err != nil {
		t.Fatal(err)
	}
	stateDir, err := paths.DefaultStateDir()
	if err != nil {
		t.Fatal(err)
	}

	root, out, _ := testRoot(NewDoctorCmd(), "--config", configPath, "doctor")
	if err := root.Execute(); err != nil {
		t.Fatalf("doctor: %v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{"config: ~/.pourover/pourover.lua\n", "state: " + paths.DisplayHome(stateDir) + " does not exist yet"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, home) {
		t.Errorf("text output still has absolute HOME paths:\n%s", text)
	}
	if strings.Contains(text, "(s)") {
		t.Errorf("unpluralized count in:\n%s", text)
	}

	root, out, _ = testRoot(NewDoctorCmd(), "--config", configPath, "--json", "doctor")
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var doc doctorJSON
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	for _, c := range doc.Checks {
		if c.Name == "config" && c.Detail != configPath {
			t.Errorf("json config detail = %q, want absolute %q", c.Detail, configPath)
		}
	}
}

func TestPrintBackups_TildePathsAndHintOnlyForRestorable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "b")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "zshrc")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	printBackups(&out, []exec.FileBackup{{Target: filepath.Join(home, ".zshrc"), Path: file}})
	if !strings.Contains(out.String(), "backed up ~/.zshrc -> ~/b/zshrc") || !strings.Contains(out.String(), "Restore with: pourover backups restore ~/.zshrc") {
		t.Fatalf("output = %q", out.String())
	}

	out.Reset()
	printBackups(&out, []exec.FileBackup{{Target: filepath.Join(home, ".pipe"), Path: fifo}})
	if !strings.Contains(out.String(), "Restore with: pourover backups restore ~/.pipe") {
		t.Fatalf("FIFO backup should get a restore hint: %q", out.String())
	}

	// A unix socket path must be short (104 bytes), so bind it relative to
	// the backup dir.
	t.Chdir(dir)
	ln, err := net.Listen("unix", "sock")
	if err != nil {
		t.Skipf("cannot create a unix socket: %v", err)
	}
	defer ln.Close()
	sock := filepath.Join(dir, "sock")

	out.Reset()
	printBackups(&out, []exec.FileBackup{{Target: filepath.Join(home, ".sock"), Path: sock}})
	if strings.Contains(out.String(), "Restore with") || !strings.Contains(out.String(), "~/.sock cannot be restored with pourover backups restore") {
		t.Fatalf("socket backup output = %q", out.String())
	}

	out.Reset()
	printBackups(&out, []exec.FileBackup{
		{Target: filepath.Join(home, ".sock"), Path: sock},
		{Target: filepath.Join(home, ".zshrc"), Path: file},
	})
	if !strings.Contains(out.String(), "Restore with: pourover backups restore ~/.zshrc") {
		t.Fatalf("mixed output should name the one restorable target: %q", out.String())
	}

	out.Reset()
	printBackups(&out, []exec.FileBackup{
		{Target: filepath.Join(home, ".pipe"), Path: fifo},
		{Target: filepath.Join(home, ".zshrc"), Path: file},
	})
	if !strings.Contains(out.String(), "Restore with: pourover backups restore <target>") {
		t.Fatalf("several restorable backups = %q", out.String())
	}
}
