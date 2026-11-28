package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/config"
)

// legacyLinkedNvim sets up a config copy at cfgDir/config/nvim holding its own
// .git, with ~/.config/nvim a legacy symlink into it.
func legacyLinkedNvim(t *testing.T, home, cfgDir string) (gitHead string) {
	t.Helper()
	dest := filepath.Join(cfgDir, "config", "nvim")
	gitHead = filepath.Join(dest, ".git", "HEAD")
	if err := os.MkdirAll(filepath.Dir(gitHead), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gitHead, []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "init.lua"), []byte("-- nvim\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(home, ".config", "nvim")
	if err := os.MkdirAll(filepath.Dir(live), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dest, live); err != nil {
		t.Fatal(err)
	}
	return gitHead
}

func assertGitHead(t *testing.T, gitHead string) {
	t.Helper()
	if data, err := os.ReadFile(gitHead); err != nil || string(data) != "ref: refs/heads/main\n" {
		t.Fatalf("config copy .git lost: %q err=%v", data, err)
	}
}

func TestImport_ReimportLegacySymlinkKeepsGit(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	configPath := writeImportConfig(t, cfgDir, "return { formulae = {}, casks = {} }\n")
	gitHead := legacyLinkedNvim(t, home, cfgDir)

	result, err := Import(context.Background(), nil, ImportOptions{
		ConfigDir:   cfgDir,
		ConfigPath:  configPath,
		Files:       true,
		Home:        home,
		FileTargets: []string{"~/.config/nvim"},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertGitHead(t, gitHead)
	if len(result.FileLines) != 1 || result.FileLines[0].Note != "already in config dir; skipped" {
		t.Fatalf("FileLines = %+v, want skip note", result.FileLines)
	}
	m, err := config.LoadManifest(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Files.Links) != 1 || m.Files.Links[0] != (config.FileLink{Source: "config/nvim", Target: "~/.config/nvim"}) {
		t.Fatalf("links = %+v", m.Files.Links)
	}
}

func TestImport_ReimportLegacySymlinkFailingPatchKeepsGit(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	writeImportConfig(t, cfgDir, "return { formulae = {}, casks = {} }\n")
	configPath := filepath.Join(cfgDir, "pourover.lua")
	// The links table is overwritten after the constructor, so the surgical
	// patch cannot take effect and must be refused.
	body := `local packages = require("packages")
local cfg = {
  packages = packages,
  files = { links = {} },
  policy = { uninstall_mode = "safe" },
}
cfg.files.links = {}
return cfg
`
	if err := os.WriteFile(configPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	gitHead := legacyLinkedNvim(t, home, cfgDir)

	_, err := Import(context.Background(), nil, ImportOptions{
		ConfigDir:   cfgDir,
		ConfigPath:  configPath,
		Files:       true,
		Home:        home,
		FileTargets: []string{"~/.config/nvim"},
	})
	if err == nil || !strings.Contains(err.Error(), "did not take effect") {
		t.Fatalf("err = %v, want refused patch", err)
	}
	assertGitHead(t, gitHead)
	if got, _ := os.ReadFile(configPath); string(got) != body {
		t.Fatalf("config changed despite refused patch:\n%s", got)
	}
}

func TestImport_DeclaredAbsoluteTargetMatchesTildeCandidate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".pourover")
	writeImportConfig(t, cfgDir, "return { formulae = {}, casks = {} }\n")
	configPath := filepath.Join(cfgDir, "pourover.lua")
	root := `local packages = require("packages")
return {
  packages = packages,
  files = { links = { { source = "config/home/zshrc", target = "` + home + `/.zshrc/" } } },
  policy = { uninstall_mode = "safe" },
}
`
	if err := os.WriteFile(configPath, []byte(root), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[user]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := Import(context.Background(), nil, ImportOptions{
		ConfigDir: cfgDir, ConfigPath: configPath, Files: true, Home: home, FilesAll: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.SkippedLinks) != 1 || result.SkippedLinks[0] != "~/.zshrc" {
		t.Fatalf("SkippedLinks = %v, want [~/.zshrc]", result.SkippedLinks)
	}
	for _, l := range result.Links {
		if l.Target == "~/.zshrc" {
			t.Fatalf("duplicate ~/.zshrc link added: %+v", result.Links)
		}
	}
}

func TestImport_PackagesLuaWrittenAtomicallyThroughSymlink(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	configPath := writeImportConfig(t, cfgDir, "return { formulae = {}, casks = {} }\n")
	// packages.lua is a symlink into a dotfiles checkout with a private mode.
	real := filepath.Join(home, "dotfiles", "packages.lua")
	if err := os.MkdirAll(filepath.Dir(real), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte("return { formulae = {}, casks = {} }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pkgPath := filepath.Join(cfgDir, "packages.lua")
	if err := os.Remove(pkgPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, pkgPath); err != nil {
		t.Fatal(err)
	}

	_, err := Import(context.Background(), &stubBrewRunner{formulae: "git\n"}, ImportOptions{
		ConfigDir:  cfgDir,
		ConfigPath: configPath,
		Packages:   true,
		MasRunner:  &stubMasRunner{err: &exec.Error{Name: "mas", Err: exec.ErrNotFound}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if li, err := os.Lstat(pkgPath); err != nil || li.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("packages.lua symlink replaced (err=%v)", err)
	}
	info, err := os.Stat(real)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}
	if data, _ := os.ReadFile(real); !strings.Contains(string(data), `"git"`) {
		t.Fatalf("packages.lua not updated:\n%s", data)
	}
	leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(real), ".packages.lua.tmp-*"))
	if len(leftovers) != 0 {
		t.Fatalf("temp files left: %v", leftovers)
	}
}

func TestImport_TargetAlreadyDeclaredIsSkippedNotError(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[user]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	configPath := writeImportConfig(t, cfgDir, "return { formulae = {}, casks = {} }\n")
	opts := ImportOptions{
		ConfigDir:   cfgDir,
		ConfigPath:  configPath,
		Files:       true,
		Home:        home,
		FileTargets: []string{"~/.gitconfig"},
	}
	if _, err := Import(context.Background(), nil, opts); err != nil {
		t.Fatal(err)
	}
	result, err := Import(context.Background(), nil, opts)
	if err != nil {
		t.Fatalf("reimport of declared target: %v", err)
	}
	if len(result.FileLines) != 1 || result.FileLines[0].Note != "already declared; skipped" {
		t.Fatalf("FileLines = %+v", result.FileLines)
	}
	if len(result.AddedLinks) != 0 || result.WroteRoot {
		t.Fatalf("added=%v wroteRoot=%v", result.AddedLinks, result.WroteRoot)
	}
}

func TestImport_DryRunRefusesWhatRealImportRefuses(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".pourover")
	if err := os.MkdirAll(filepath.Join(home, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "real", "item"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".config"), 0o755); err != nil {
		t.Fatal(err)
	}
	// ~/.config/app is a symlink to ~/real, which already holds a declared target.
	if err := os.Symlink(filepath.Join(home, "real"), filepath.Join(home, ".config", "app")); err != nil {
		t.Fatal(err)
	}
	configPath := writeImportConfig(t, cfgDir, "return { formulae = {}, casks = {} }\n")
	if err := os.WriteFile(configPath, []byte(`return { files = { links = { { source = "item", target = "~/real/item" } } } }`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := ImportOptions{ConfigDir: cfgDir, ConfigPath: configPath, Files: true, Home: home, FileTargets: []string{"~/.config/app"}, DryRun: true}
	_, err := Import(context.Background(), nil, opts)
	if err == nil {
		t.Fatal("dry run accepted an import the real run refuses")
	}
	if !strings.Contains(err.Error(), "overlap") && !strings.Contains(err.Error(), "refused") {
		t.Fatalf("dry-run err = %v, want an overlap refusal", err)
	}
	if testing.Verbose() {
		t.Log(err)
	}
}
