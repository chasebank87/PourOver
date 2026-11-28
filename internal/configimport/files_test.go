package configimport

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/config"
)

func TestImportFile_RegularFile(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	target := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(target, []byte("export HI=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := FileCandidate{
		TargetPath: target,
		TargetDecl: "~/.zshrc",
		RelSource:  "config/home/zshrc",
	}
	out, err := ImportFile(cfgDir, c)
	if err != nil {
		t.Fatal(err)
	}
	if link := out.Link; link.Source != "config/home/zshrc" || link.Target != "~/.zshrc" || out.Skipped {
		t.Fatalf("outcome = %+v", out)
	}
	src := filepath.Join(cfgDir, "config", "home", "zshrc")
	data, err := os.ReadFile(src)
	if err != nil || string(data) != "export HI=1\n" {
		t.Fatalf("copied = %q err=%v", data, err)
	}
	info, err := os.Lstat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("live target must be a regular file, not a symlink")
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "export HI=1\n" {
		t.Fatalf("live = %q err=%v", got, err)
	}
}

func TestImportFile_ExistingSymlink(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	oldSrc := filepath.Join(home, "old-nvim")
	if err := os.MkdirAll(oldSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldSrc, "init.lua"), []byte("-- nvim\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	configRoot := filepath.Join(home, ".config")
	if err := os.MkdirAll(configRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(configRoot, "nvim")
	if err := os.Symlink(oldSrc, target); err != nil {
		t.Fatal(err)
	}
	c := FileCandidate{
		TargetPath: target,
		TargetDecl: "~/.config/nvim",
		RelSource:  "config/nvim",
	}
	if _, err := ImportFile(cfgDir, c); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(cfgDir, "config", "nvim", "init.lua")
	if _, err := os.Stat(copied); err != nil {
		t.Fatal(err)
	}
	// Import never rewrites the live path: the symlink stays as it was.
	got, err := os.Readlink(target)
	if err != nil || got != oldSrc {
		t.Fatalf("live symlink = %q err=%v, want untouched -> %s", got, err, oldSrc)
	}
}

func TestImportFile_DirectoryWithNestedDir(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	configRoot := filepath.Join(home, ".config")
	nvim := filepath.Join(configRoot, "nvim")
	if err := os.MkdirAll(filepath.Join(nvim, "lua", "plugins"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nvim, "init.lua"), []byte("-- root\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nvim, "lua", "plugins", "init.lua"), []byte("-- plug\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := FileCandidate{
		TargetPath: nvim,
		TargetDecl: "~/.config/nvim",
		RelSource:  "config/nvim",
	}
	if _, err := ImportFile(cfgDir, c); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{
		"config/nvim/init.lua",
		"config/nvim/lua/plugins/init.lua",
	} {
		if _, err := os.Stat(filepath.Join(cfgDir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("missing %s: %v", rel, err)
		}
	}
}

func TestImportFile_SymlinkToDirectoryInsideTree(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	configRoot := filepath.Join(home, ".config")
	nvim := filepath.Join(configRoot, "nvim")
	realLua := filepath.Join(home, "real-lua")
	if err := os.MkdirAll(filepath.Join(realLua, "plugins"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realLua, "plugins", "x.lua"), []byte("return {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nvim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nvim, "init.lua"), []byte("-- nvim\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Symlink-to-directory: DirEntry.IsDir() is false; import must still recurse.
	if err := os.Symlink(realLua, filepath.Join(nvim, "lua")); err != nil {
		t.Fatal(err)
	}
	c := FileCandidate{
		TargetPath: nvim,
		TargetDecl: "~/.config/nvim",
		RelSource:  "config/nvim",
	}
	if _, err := ImportFile(cfgDir, c); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(cfgDir, "config", "nvim", "lua", "plugins", "x.lua")
	data, err := os.ReadFile(copied)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "return {}\n" {
		t.Fatalf("copied = %q", data)
	}
}

func TestImportFile_ReimportWhenAlreadySymlinkedIntoConfig(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	src := filepath.Join(cfgDir, "config", "home", "zshrc")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("export HI=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, ".zshrc")
	if err := os.Symlink(src, target); err != nil {
		t.Fatal(err)
	}
	c := FileCandidate{
		TargetPath: target,
		TargetDecl: "~/.zshrc",
		RelSource:  "config/home/zshrc",
	}
	if _, err := ImportFile(cfgDir, c); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(src)
	if err != nil || string(data) != "export HI=1\n" {
		t.Fatalf("content = %q err=%v", data, err)
	}
	// The legacy symlink is left for apply to reconcile; it still resolves.
	if got, err := os.Readlink(target); err != nil || got != src {
		t.Fatalf("live symlink = %q err=%v, want untouched -> %s", got, err, src)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "export HI=1\n" {
		t.Fatalf("live = %q err=%v", got, err)
	}
	assertNoStageDirs(t, filepath.Dir(src))
}

func TestImportFile_ClearsLeftoverFileWhereDirectoryNeeded(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	configRoot := filepath.Join(home, ".config")
	nvim := filepath.Join(configRoot, "nvim")
	if err := os.MkdirAll(filepath.Join(nvim, "lua"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nvim, "lua", "init.lua"), []byte("-- ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Simulate v0.1.3 failure residue: empty file at the path that should be a directory.
	leftover := filepath.Join(cfgDir, "config", "nvim", "lua")
	if err := os.MkdirAll(filepath.Dir(leftover), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leftover, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	c := FileCandidate{
		TargetPath: nvim,
		TargetDecl: "~/.config/nvim",
		RelSource:  "config/nvim",
	}
	if _, err := ImportFile(cfgDir, c); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(leftover)
	if err != nil || !info.IsDir() {
		t.Fatalf("lua path = %#v err=%v, want directory", info, err)
	}
	if _, err := os.Stat(filepath.Join(leftover, "init.lua")); err != nil {
		t.Fatal(err)
	}
}

func TestFormatRootLua(t *testing.T) {
	got := FormatRootLua(
		[]config.FileLink{{Source: "config/nvim", Target: "~/.config/nvim"}},
		config.Policy{UninstallMode: config.UninstallModeSafe},
		config.Backup{},
	)
	for _, frag := range []string{`require("packages")`, `source = "config/nvim"`, `uninstall_mode = "safe"`, `git = {`, `auto_push = false`} {
		if !strings.Contains(got, frag) {
			t.Fatalf("missing %q in %s", frag, got)
		}
	}
}

func TestDefaultHomeCandidates_SkipsJunkNames(t *testing.T) {
	home := t.TempDir()
	configRoot := filepath.Join(home, ".config")
	if err := os.MkdirAll(configRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nvim", ".DS_Store", "~", "ghostty"} {
		path := filepath.Join(configRoot, name)
		if name == "nvim" || name == "ghostty" {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cands := DefaultHomeCandidates(home)
	for _, c := range cands {
		base := filepath.Base(c.TargetPath)
		if base == ".DS_Store" || base == "~" {
			t.Fatalf("unexpected junk candidate: %+v", c)
		}
	}
	var sawNvim, sawGhostty bool
	for _, c := range cands {
		if c.TargetDecl == "~/.config/nvim" {
			sawNvim = true
		}
		if c.TargetDecl == "~/.config/ghostty" {
			sawGhostty = true
		}
	}
	if !sawNvim || !sawGhostty {
		t.Fatalf("expected real config apps, got %+v", cands)
	}
}

func TestImportFile_SkipsNestedJunk(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	configRoot := filepath.Join(home, ".config")
	app := filepath.Join(configRoot, "blackbird")
	if err := os.MkdirAll(filepath.Join(app, "epm-dashboard"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "readme.txt"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, ".DS_Store"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "epm-dashboard", ".DS_Store"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := FileCandidate{
		TargetPath: app,
		TargetDecl: "~/.config/blackbird",
		RelSource:  "config/blackbird",
	}
	if _, err := ImportFile(cfgDir, c); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(cfgDir, "config", "blackbird")
	if _, err := os.Stat(filepath.Join(copied, "readme.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(copied, ".DS_Store")); !os.IsNotExist(err) {
		t.Fatalf("copied top-level .DS_Store, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(copied, "epm-dashboard", ".DS_Store")); !os.IsNotExist(err) {
		t.Fatalf("copied nested .DS_Store, err=%v", err)
	}
}

func assertNoStageDirs(t *testing.T, dir string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, ".*.pourover-import-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("stage dirs left behind: %v", matches)
	}
}

func TestImportFile_LeavesLiveGitTreeUntouched(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	nvim := filepath.Join(home, ".config", "nvim")
	gitDir := filepath.Join(nvim, ".git")
	if err := os.MkdirAll(filepath.Join(gitDir, "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nvim, "init.lua"), []byte("-- nvim\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nvim, ".DS_Store"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(nvim)
	if err != nil {
		t.Fatal(err)
	}

	c := FileCandidate{TargetPath: nvim, TargetDecl: "~/.config/nvim", RelSource: "config/nvim"}
	if _, err := ImportFile(cfgDir, c); err != nil {
		t.Fatal(err)
	}

	// Live tree keeps its git history, junk, and identity.
	if data, err := os.ReadFile(filepath.Join(gitDir, "HEAD")); err != nil || string(data) != "ref: refs/heads/main\n" {
		t.Fatalf("live .git/HEAD = %q err=%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(nvim, ".DS_Store")); err != nil {
		t.Fatalf("live .DS_Store removed: %v", err)
	}
	after, err := os.Stat(nvim)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Fatal("live nvim directory was replaced")
	}

	// Config copy skips .git and junk.
	copied := filepath.Join(cfgDir, "config", "nvim")
	if _, err := os.Stat(filepath.Join(copied, "init.lua")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(copied, ".git")); !os.IsNotExist(err) {
		t.Fatalf("config copy has .git, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(copied, ".DS_Store")); !os.IsNotExist(err) {
		t.Fatalf("config copy has .DS_Store, err=%v", err)
	}
	assertNoStageDirs(t, filepath.Dir(copied))
}

func TestImportFile_CopyFailureKeepsPreviousCopy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	nvim := filepath.Join(home, ".config", "nvim")
	if err := os.MkdirAll(nvim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nvim, "init.lua"), []byte("-- new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	unreadable := filepath.Join(nvim, "secret.lua")
	if err := os.WriteFile(unreadable, []byte("x"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o644) })

	prev := filepath.Join(cfgDir, "config", "nvim")
	if err := os.MkdirAll(prev, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prev, "init.lua"), []byte("-- old\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	c := FileCandidate{TargetPath: nvim, TargetDecl: "~/.config/nvim", RelSource: "config/nvim"}
	if _, err := ImportFile(cfgDir, c); err == nil {
		t.Fatal("expected copy error for unreadable file")
	}
	data, err := os.ReadFile(filepath.Join(prev, "init.lua"))
	if err != nil || string(data) != "-- old\n" {
		t.Fatalf("previous copy = %q err=%v, want untouched", data, err)
	}
	if _, err := os.Stat(filepath.Join(prev, "secret.lua")); !os.IsNotExist(err) {
		t.Fatalf("partial copy leaked into config dir, err=%v", err)
	}
	assertNoStageDirs(t, filepath.Dir(prev))
	if data, err := os.ReadFile(filepath.Join(nvim, "init.lua")); err != nil || string(data) != "-- new\n" {
		t.Fatalf("live init.lua = %q err=%v", data, err)
	}
}
