package commands

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/engine"
)

func importResultFixture(home string) engine.ImportResult {
	cfgDir := filepath.Join(home, ".pourover")
	link := config.FileLink{Source: "config/home/zshrc", Target: "~/.zshrc"}
	return engine.ImportResult{
		ConfigDir:     cfgDir,
		ConfigPath:    filepath.Join(cfgDir, "pourover.lua"),
		PackagesDone:  true,
		PackagesPath:  filepath.Join(cfgDir, "packages.lua"),
		FilesDone:     true,
		FileLines:     []engine.ImportFileLine{{TargetDecl: "~/.zshrc", RelSource: "config/home/zshrc"}},
		Links:         []config.FileLink{{Source: "config/home/bashrc", Target: "~/.bashrc"}, link},
		AddedLinks:    []config.FileLink{link},
		ImportedLinks: []config.FileLink{link},
		WroteRoot:     true,
	}
}

func TestPrintImportResult_DryRunSaysWouldWrite(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	r := importResultFixture(home)
	r.DryRun = true
	var out bytes.Buffer
	printImportResult(&out, io.Discard, false, r)
	got := out.String()
	for _, want := range []string{"; would write ~/.pourover/packages.lua\n", "would write ~/.pourover/pourover.lua\n"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	for _, bad := range []string{"writing ", "-> ~/.pourover", home} {
		if strings.Contains(got, bad) {
			t.Fatalf("dry run output contains %q:\n%s", bad, got)
		}
	}

	r.DryRun = false
	out.Reset()
	printImportResult(&out, io.Discard, false, r)
	if got := out.String(); !strings.Contains(got, "-> ~/.pourover/packages.lua\n") || !strings.Contains(got, "wrote ~/.pourover/pourover.lua\n") {
		t.Fatalf("output:\n%s", got)
	}
}

func TestPrintImportResult_ForceTargetDoesNotClaimReplaceAll(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	r := importResultFixture(home)
	r.ForceReplace = true
	var out bytes.Buffer
	printImportResult(&out, io.Discard, false, r)
	got := out.String()
	if strings.Contains(got, "files: replace with") || !strings.Contains(got, "files: add/replace 1 link (+1 new, total 2)\n") {
		t.Fatalf("output:\n%s", got)
	}

	r.ReplacedLinks = true // --force --files-all
	out.Reset()
	printImportResult(&out, io.Discard, false, r)
	if got := out.String(); !strings.Contains(got, "files: replace with 2 links\n") {
		t.Fatalf("output:\n%s", got)
	}
}
