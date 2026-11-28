package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/config"
)

// homeTreeFixture creates a live ~/.zshrc and a live ~/.config/home directory
// whose default config copies nest (config/home/zshrc inside config/home).
func homeTreeFixture(t *testing.T, home string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("live zshrc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".config", "home")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readOrEmpty(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

func TestImport_RefusesNestedSourcesInSameImport(t *testing.T) {
	for _, dry := range []bool{false, true} {
		home := t.TempDir()
		t.Setenv("HOME", home)
		cfgDir := filepath.Join(home, ".pourover")
		configPath := writeImportConfig(t, cfgDir, "return { formulae = {}, casks = {} }\n")
		homeTreeFixture(t, home)
		rootBefore := readOrEmpty(configPath)

		_, err := Import(context.Background(), nil, ImportOptions{
			ConfigDir:   cfgDir,
			ConfigPath:  configPath,
			Files:       true,
			DryRun:      dry,
			Home:        home,
			FileTargets: []string{"~/.zshrc", "~/.config/home"},
		})
		if err == nil || !strings.Contains(err.Error(), "config/home/zshrc (for ~/.zshrc) is inside config/home (for ~/.config/home)") {
			t.Fatalf("dry=%v err = %v, want nested-source refusal", dry, err)
		}
		if _, err := os.Lstat(filepath.Join(cfgDir, "config", "home")); !os.IsNotExist(err) {
			t.Fatalf("dry=%v config/home created despite refusal: %v", dry, err)
		}
		if got := readOrEmpty(configPath); got != rootBefore {
			t.Fatalf("dry=%v pourover.lua changed:\n%s", dry, got)
		}
		assertNoStageDirs(t, cfgDir)
		assertNoStageDirs(t, filepath.Join(cfgDir, "config"))
	}
}

func TestImport_ForceDoesNotReplaceAnotherDeclarationsSource(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".pourover")
	configPath := writeImportConfig(t, cfgDir, "return { formulae = {}, casks = {} }\n")
	homeTreeFixture(t, home)

	// ~/.zshrc is already managed from config/home/zshrc.
	if _, err := Import(context.Background(), nil, ImportOptions{
		ConfigDir: cfgDir, ConfigPath: configPath, Files: true, Home: home,
		FileTargets: []string{"~/.zshrc"},
	}); err != nil {
		t.Fatal(err)
	}
	zshrcSrc := filepath.Join(cfgDir, "config", "home", "zshrc")
	if readOrEmpty(zshrcSrc) != "live zshrc\n" {
		t.Fatalf("setup: zshrc source = %q", readOrEmpty(zshrcSrc))
	}
	rootBefore := readOrEmpty(configPath)

	for _, force := range []bool{true, false} {
		_, err := Import(context.Background(), nil, ImportOptions{
			ConfigDir: cfgDir, ConfigPath: configPath, Files: true, Home: home, Force: force,
			FileTargets: []string{"~/.config/home"},
		})
		if force {
			if err == nil || !strings.Contains(err.Error(), "config/home (for ~/.config/home) contains config/home/zshrc (source of link ~/.zshrc)") {
				t.Fatalf("force err = %v, want refusal naming both sources", err)
			}
		} else if err != nil {
			// Without --force the differing config/home is left alone.
			t.Fatalf("merge err = %v", err)
		}
		if readOrEmpty(zshrcSrc) != "live zshrc\n" {
			t.Fatalf("force=%v deleted or changed another declaration's source", force)
		}
		if _, err := os.Lstat(filepath.Join(cfgDir, "config", "home", "settings")); !os.IsNotExist(err) {
			t.Fatalf("force=%v installed config/home over zshrc source", force)
		}
		if got := readOrEmpty(configPath); got != rootBefore {
			t.Fatalf("force=%v pourover.lua changed:\n%s", force, got)
		}
	}

	// --force on the same declaration still replaces its own source.
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("new zshrc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(context.Background(), nil, ImportOptions{
		ConfigDir: cfgDir, ConfigPath: configPath, Files: true, Home: home, Force: true,
		FileTargets: []string{"~/.zshrc"},
	}); err != nil {
		t.Fatal(err)
	}
	if readOrEmpty(zshrcSrc) != "new zshrc\n" {
		t.Fatalf("force re-import of same declaration: source = %q", readOrEmpty(zshrcSrc))
	}
	m, err := config.LoadManifest(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Files.Links) != 1 || m.Files.Links[0] != (config.FileLink{Source: "config/home/zshrc", Target: "~/.zshrc"}) {
		t.Fatalf("links = %+v", m.Files.Links)
	}
}

func TestImport_ForceTargetReportsMergedLinks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".pourover")
	configPath := writeImportConfig(t, cfgDir, "return { formulae = {}, casks = {} }\n")
	homeTreeFixture(t, home)
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(context.Background(), nil, ImportOptions{
		ConfigDir: cfgDir, ConfigPath: configPath, Files: true, Home: home,
		FileTargets: []string{"~/.bashrc"},
	}); err != nil {
		t.Fatal(err)
	}
	result, err := Import(context.Background(), nil, ImportOptions{
		ConfigDir: cfgDir, ConfigPath: configPath, Files: true, Home: home, Force: true,
		FileTargets: []string{"~/.zshrc"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ReplacedLinks || len(result.ImportedLinks) != 1 || len(result.AddedLinks) != 1 || len(result.Links) != 2 {
		t.Fatalf("replaced=%v imported=%v added=%v links=%v", result.ReplacedLinks, result.ImportedLinks, result.AddedLinks, result.Links)
	}
}

func assertNoStageDirs(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".pourover-import-") {
			t.Fatalf("leftover stage dir %s", e.Name())
		}
	}
}
