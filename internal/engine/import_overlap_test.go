package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/configimport"
)

// writeImportConfigLinks writes a root config declaring links (Lua source).
func writeImportConfigLinks(t *testing.T, cfgDir, links string) string {
	t.Helper()
	configPath := writeImportConfig(t, cfgDir, "return { formulae = {}, casks = {} }\n")
	root := "local packages = require(\"packages\")\nreturn {\n  packages = packages,\n  files = { links = {\n" + links + "  } },\n  policy = { uninstall_mode = \"safe\" },\n}\n"
	if err := os.WriteFile(configPath, []byte(root), 0o644); err != nil {
		t.Fatal(err)
	}
	return configPath
}

// Sol's scenario: ~/.zprofile's source "alias" is a symlink inside the config
// dir to config/home/zshrc. import --force --target ~/.zshrc must not replace
// the bytes both declarations use.
func TestImport_ForceRefusesSymlinkAliasedSource(t *testing.T) {
	for _, zshrcDeclared := range []bool{true, false} {
		for _, dry := range []bool{false, true} {
			home := t.TempDir()
			t.Setenv("HOME", home)
			cfgDir := filepath.Join(home, ".pourover")
			links := `    { source = "alias", target = "~/.zprofile" },` + "\n"
			if zshrcDeclared {
				links = `    { source = "config/home/zshrc", target = "~/.zshrc" },` + "\n" + links
			}
			configPath := writeImportConfigLinks(t, cfgDir, links)
			shared := filepath.Join(cfgDir, "config", "home", "zshrc")
			if err := os.MkdirAll(filepath.Dir(shared), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(shared, []byte("shared\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("config/home/zshrc", filepath.Join(cfgDir, "alias")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("new live zshrc\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			rootBefore := readOrEmpty(configPath)

			_, err := Import(context.Background(), nil, ImportOptions{
				ConfigDir: cfgDir, ConfigPath: configPath, Files: true, Home: home,
				Force: true, DryRun: dry, FileTargets: []string{"~/.zshrc"},
			})
			if err == nil || !strings.Contains(err.Error(), "resolves to the same path as alias (source of link ~/.zprofile)") {
				t.Fatalf("declared=%v dry=%v err = %v, want refusal", zshrcDeclared, dry, err)
			}
			if got := readOrEmpty(shared); got != "shared\n" {
				t.Fatalf("declared=%v dry=%v shared source replaced: %q", zshrcDeclared, dry, got)
			}
			if got := readOrEmpty(configPath); got != rootBefore {
				t.Fatalf("declared=%v dry=%v pourover.lua changed:\n%s", zshrcDeclared, dry, got)
			}
			assertNoStageDirs(t, filepath.Join(cfgDir, "config", "home"))
		}
	}
}

func TestImport_RefusesOverlappingTarget(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".pourover")
	configPath := writeImportConfigLinks(t, cfgDir, `    { source = "config/app-a.conf", target = "~/.config/app/a.conf" },`+"\n")
	appDir := filepath.Join(home, ".config", "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "a.conf"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rootBefore := readOrEmpty(configPath)

	for _, force := range []bool{false, true} {
		_, err := Import(context.Background(), nil, ImportOptions{
			ConfigDir: cfgDir, ConfigPath: configPath, Files: true, Home: home,
			Force: force, FileTargets: []string{"~/.config/app"},
		})
		if err == nil || !strings.Contains(err.Error(), "~/.config/app (this import) contains ~/.config/app/a.conf (declared link target)") ||
			!strings.Contains(err.Error(), "pourover files unmanage ~/.config/app/a.conf") {
			t.Fatalf("force=%v err = %v", force, err)
		}
		if _, err := os.Lstat(filepath.Join(cfgDir, "config", "app")); !os.IsNotExist(err) {
			t.Fatalf("force=%v config/app created despite refusal: %v", force, err)
		}
		if got := readOrEmpty(configPath); got != rootBefore {
			t.Fatalf("force=%v pourover.lua changed:\n%s", force, got)
		}
	}
}

// BeforeWrite runs only once the checks pass, so a refused import never
// reaches it, and it is skipped in a dry run.
func TestImport_BeforeWriteOnlyAfterChecks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".pourover")
	configPath := writeImportConfig(t, cfgDir, "return { formulae = {}, casks = {} }\n")
	homeTreeFixture(t, home)

	calls := 0
	hook := func() error { calls++; return nil }
	if _, err := Import(context.Background(), nil, ImportOptions{
		ConfigDir: cfgDir, ConfigPath: configPath, Files: true, Home: home,
		FileTargets: []string{"~/.zshrc", "~/.config/home"}, BeforeWrite: hook,
	}); err == nil {
		t.Fatal("want nested-source refusal")
	}
	if _, err := Import(context.Background(), nil, ImportOptions{
		ConfigDir: cfgDir, ConfigPath: configPath, Files: true, Home: home, DryRun: true,
		FileTargets: []string{"~/.zshrc"}, BeforeWrite: hook,
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("BeforeWrite ran %d times before a passing real import", calls)
	}
	if _, err := Import(context.Background(), nil, ImportOptions{
		ConfigDir: cfgDir, ConfigPath: configPath, Files: true, Home: home,
		FileTargets: []string{"~/.zshrc"}, BeforeWrite: hook,
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("BeforeWrite ran %d times, want 1", calls)
	}
}

func TestSelectFileCandidates_PluralizesCount(t *testing.T) {
	_, err := selectFileCandidates(ImportOptions{FileTargets: []string{"~/.nope"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "among 0 candidates") || strings.Contains(err.Error(), "(s)") {
		t.Fatalf("err = %v", err)
	}
	_, err = selectFileCandidates(ImportOptions{FileTargets: []string{"~/.nope"}}, []configimport.FileCandidate{{TargetDecl: "~/.zshrc"}})
	if err == nil || !strings.Contains(err.Error(), "among 1 candidate") || strings.Contains(err.Error(), "candidates") {
		t.Fatalf("err = %v", err)
	}
}
