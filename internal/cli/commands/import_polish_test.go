package commands

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/engine"
)

func TestPrintImportResult_NoSpaceBeforeSemicolon(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	r := importResultFixture(home)
	for _, force := range []bool{false, true} {
		r.DryRun, r.ForceReplace = true, force
		var out bytes.Buffer
		printImportResult(&out, io.Discard, false, r)
		if got := out.String(); strings.Contains(got, " ;") || !strings.Contains(got, "s; would write ~/.pourover/packages.lua\n") && !strings.Contains(got, "); would write ~/.pourover/packages.lua\n") {
			t.Fatalf("force=%v output:\n%s", force, got)
		}
		r.DryRun = false
		out.Reset()
		printImportResult(&out, io.Discard, false, r)
		if got := out.String(); strings.Contains(got, "  ->") || !strings.Contains(got, " -> ~/.pourover/packages.lua\n") {
			t.Fatalf("force=%v output:\n%s", force, got)
		}
	}
}

func TestPrintImportResult_SkippedTargets(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	r := importResultFixture(home)
	r.SkippedTargets = []engine.SkippedTarget{
		{Target: "~/.config/x/y", Reason: "inside ~/.config/x"},
		{Target: "~/.nonexistent", Reason: "path does not exist"},
	}
	var out bytes.Buffer
	printImportResult(&out, io.Discard, false, r)
	got := out.String()
	for _, want := range []string{"skipped ~/.config/x/y (inside ~/.config/x)\n", "skipped ~/.nonexistent (path does not exist)\n"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
}

func TestRunImport_VerboseShowsConfigDirWithTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("z\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd, _ := importTestCmd(t, filepath.Join(home, ".pourover", "pourover.lua"))
	if err := cmd.Root().PersistentFlags().Set("verbose", "true"); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	cmd.SetErr(&errOut)
	if err := runImport(cmd, importFlags{files: true, dryRun: true, targets: []string{"~/.zshrc"}}); err != nil {
		t.Fatal(err)
	}
	if got := errOut.String(); !strings.Contains(got, "import into ~/.pourover") || strings.Contains(got, home) {
		t.Fatalf("stderr:\n%s", got)
	}
}
