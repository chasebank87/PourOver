package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Sol's scenario: managed source alias -> config/home/zshrc -> vault/zshrc
// (old content). import --force --target ~/.zshrc would replace the
// config/home/zshrc symlink and change what alias reads, so it is refused.
func TestImport_ForceRefusesIntermediateSymlinkHop(t *testing.T) {
	for _, zshrcDeclared := range []bool{true, false} {
		for _, dry := range []bool{false, true} {
			home := t.TempDir()
			t.Setenv("HOME", home)
			cfgDir := filepath.Join(home, ".pourover")
			configPath := writeImportConfig(t, cfgDir, "return { formulae = {}, casks = {} }\n")
			links := ""
			if zshrcDeclared {
				links = `{ source = "config/home/zshrc", target = "~/.zshrc" }`
			}
			root := "local packages = require(\"packages\")\nreturn {\n  packages = packages,\n  files = {\n    links = { " + links + " },\n" +
				"    managed = { { source = \"alias\", target = \"~/.zsh-alias\" } },\n  },\n  policy = { uninstall_mode = \"safe\" },\n}\n"
			if err := os.WriteFile(configPath, []byte(root), 0o644); err != nil {
				t.Fatal(err)
			}
			vault := filepath.Join(cfgDir, "vault", "zshrc")
			if err := os.MkdirAll(filepath.Dir(vault), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(vault, []byte("old\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			hop := filepath.Join(cfgDir, "config", "home", "zshrc")
			if err := os.MkdirAll(filepath.Dir(hop), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../../vault/zshrc", hop); err != nil {
				t.Fatal(err)
			}
			alias := filepath.Join(cfgDir, "alias")
			if err := os.Symlink("config/home/zshrc", alias); err != nil {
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
			if err == nil || !strings.Contains(err.Error(), "config/home/zshrc (for ~/.zshrc) is a symlink in the chain of alias (source of managed ~/.zsh-alias)") {
				t.Fatalf("declared=%v dry=%v err = %v, want refusal", zshrcDeclared, dry, err)
			}
			if got := readOrEmpty(alias); got != "old\n" {
				t.Fatalf("declared=%v dry=%v alias now reads %q", zshrcDeclared, dry, got)
			}
			if fi, err := os.Lstat(hop); err != nil || fi.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("declared=%v dry=%v config/home/zshrc symlink replaced: %v", zshrcDeclared, dry, err)
			}
			if got := readOrEmpty(configPath); got != rootBefore {
				t.Fatalf("declared=%v dry=%v pourover.lua changed:\n%s", zshrcDeclared, dry, got)
			}
			assertNoStageDirs(t, filepath.Join(cfgDir, "config", "home"))
		}
	}
}

// ~/.zprofile -> config/home/zprofile -> zshrc is declared without a copy
// ("already in config dir"); copying ~/.zshrc in the same import would
// replace what it reads.
func TestImport_RefusesCopyOverSkippedSymlinkLeaf(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".pourover")
	configPath := writeImportConfig(t, cfgDir, "return { formulae = {}, casks = {} }\n")
	zshrc := filepath.Join(cfgDir, "config", "home", "zshrc")
	if err := os.MkdirAll(filepath.Dir(zshrc), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zshrc, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	zprofile := filepath.Join(cfgDir, "config", "home", "zprofile")
	if err := os.Symlink("zshrc", zprofile); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(zprofile, filepath.Join(home, ".zprofile")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rootBefore := readOrEmpty(configPath)

	_, err := Import(context.Background(), nil, ImportOptions{
		ConfigDir: cfgDir, ConfigPath: configPath, Files: true, Home: home,
		Force: true, FileTargets: []string{"~/.zprofile", "~/.zshrc"},
	})
	if err == nil || !strings.Contains(err.Error(), "config/home/zshrc (for ~/.zshrc) resolves to the same path as config/home/zprofile (for ~/.zprofile), both in this import") {
		t.Fatalf("err = %v", err)
	}
	if got := readOrEmpty(zprofile); got != "old\n" {
		t.Fatalf("zprofile now reads %q", got)
	}
	if got := readOrEmpty(configPath); got != rootBefore {
		t.Fatalf("pourover.lua changed:\n%s", got)
	}
}
