package configimport

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/config"
)

func mustWrite(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil { // umask-proof
		t.Fatal(err)
	}
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestImportFile_PreservesFileModes(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")

	secret := filepath.Join(home, ".netrc-ish")
	mustWrite(t, secret, "machine x password y\n", 0o600)
	if _, err := ImportFile(cfgDir, FileCandidate{TargetPath: secret, TargetDecl: "~/.netrc-ish", RelSource: "config/home/netrc"}); err != nil {
		t.Fatal(err)
	}
	if got := modeOf(t, filepath.Join(cfgDir, "config", "home", "netrc")); got != 0o600 {
		t.Fatalf("0600 file copied as %o", got)
	}

	tool := filepath.Join(home, ".config", "tool")
	mustWrite(t, filepath.Join(tool, "bin", "run.sh"), "#!/bin/sh\n", 0o755)
	mustWrite(t, filepath.Join(tool, "private", "token"), "t\n", 0o600)
	if err := os.Chmod(filepath.Join(tool, "private"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportFile(cfgDir, FileCandidate{TargetPath: tool, TargetDecl: "~/.config/tool", RelSource: "config/tool"}); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(cfgDir, "config", "tool")
	if got := modeOf(t, filepath.Join(copied, "bin", "run.sh")); got != 0o755 {
		t.Fatalf("0755 file copied as %o", got)
	}
	if got := modeOf(t, filepath.Join(copied, "private", "token")); got != 0o600 {
		t.Fatalf("0600 nested file copied as %o", got)
	}
	if got := modeOf(t, filepath.Join(copied, "private")); got != 0o700 {
		t.Fatalf("0700 dir copied as %o", got)
	}
}

func TestImportFile_ReadOnlySourceDirCopies(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	ro := filepath.Join(home, ".config", "ro")
	mustWrite(t, filepath.Join(ro, "a.conf"), "a\n", 0o444)
	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })
	if _, err := ImportFile(cfgDir, FileCandidate{TargetPath: ro, TargetDecl: "~/.config/ro", RelSource: "config/ro"}); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(cfgDir, "config", "ro")
	// Group/other bits are kept; owner rwx is forced so the copy stays
	// replaceable by later imports.
	if got := modeOf(t, copied); got != 0o755 {
		t.Fatalf("dir mode = %o, want 755", got)
	}
	if got := modeOf(t, filepath.Join(copied, "a.conf")); got != 0o444 {
		t.Fatalf("file mode = %o, want 444", got)
	}
	// A second import must be able to replace the previous copy.
	if _, err := ImportFile(cfgDir, FileCandidate{TargetPath: ro, TargetDecl: "~/.config/ro", RelSource: "config/ro"}); err != nil {
		t.Fatalf("reimport: %v", err)
	}
	assertNoStageDirs(t, filepath.Dir(copied))
}

// A legacy symlink from the live path into the config copy must not be
// staged and swapped: that would replace the tree being read and drop its
// .git, which the copy skips.
func TestImportFile_LegacySymlinkIntoConfigCopyIsSkipped(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	dest := filepath.Join(cfgDir, "config", "nvim")
	mustWrite(t, filepath.Join(dest, ".git", "HEAD"), "ref: refs/heads/main\n", 0o644)
	mustWrite(t, filepath.Join(dest, "init.lua"), "-- nvim\n", 0o644)
	before, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(home, ".config", "nvim")
	if err := os.MkdirAll(filepath.Dir(live), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dest, live); err != nil {
		t.Fatal(err)
	}

	out, err := ImportFile(cfgDir, FileCandidate{TargetPath: live, TargetDecl: "~/.config/nvim", RelSource: "config/nvim"})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Skipped || out.Note != "already in config dir; skipped" {
		t.Fatalf("outcome = %+v, want skipped with note", out)
	}
	if want := (config.FileLink{Source: "config/nvim", Target: "~/.config/nvim"}); out.Link != want {
		t.Fatalf("link = %+v, want %+v", out.Link, want)
	}
	if data, err := os.ReadFile(filepath.Join(dest, ".git", "HEAD")); err != nil || string(data) != "ref: refs/heads/main\n" {
		t.Fatalf(".git/HEAD = %q err=%v", data, err)
	}
	after, err := os.Stat(dest)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("config copy was replaced (err=%v)", err)
	}
	assertNoStageDirs(t, filepath.Dir(dest))
}

func TestImportFile_HardLinkedFileIsSameObject(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	dest := filepath.Join(cfgDir, "config", "home", "zshrc")
	mustWrite(t, dest, "x\n", 0o644)
	live := filepath.Join(home, ".zshrc")
	if err := os.Link(dest, live); err != nil {
		t.Fatal(err)
	}
	out, err := ImportFile(cfgDir, FileCandidate{TargetPath: live, TargetDecl: "~/.zshrc", RelSource: "config/home/zshrc"})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Skipped || !out.Declared() {
		t.Fatalf("outcome = %+v, want skipped and declared", out)
	}
}

func TestImportFile_LiveInsideConfigCopyIsSkippedUndeclared(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	dest := filepath.Join(cfgDir, "config", "nvim")
	mustWrite(t, filepath.Join(dest, ".git", "HEAD"), "ref\n", 0o644)
	mustWrite(t, filepath.Join(dest, "lua", "x.lua"), "return 1\n", 0o644)
	live := filepath.Join(home, ".config", "nvim")
	if err := os.MkdirAll(filepath.Dir(live), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dest, "lua"), live); err != nil {
		t.Fatal(err)
	}
	out, err := ImportFile(cfgDir, FileCandidate{TargetPath: live, TargetDecl: "~/.config/nvim", RelSource: "config/nvim"})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Skipped || out.Declared() || !strings.Contains(out.Note, "skipped") {
		t.Fatalf("outcome = %+v, want skipped, undeclared", out)
	}
	if _, err := os.Stat(filepath.Join(dest, ".git", "HEAD")); err != nil {
		t.Fatalf(".git lost: %v", err)
	}
}

func TestImportFile_LiveContainingConfigDirIsSkipped(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	mustWrite(t, filepath.Join(cfgDir, ".git", "HEAD"), "ref\n", 0o644)
	mustWrite(t, filepath.Join(cfgDir, "pourover.lua"), "return {}\n", 0o644)
	live := filepath.Join(home, ".config", "pourover")
	if err := os.MkdirAll(filepath.Dir(live), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cfgDir, live); err != nil {
		t.Fatal(err)
	}
	out, err := ImportFile(cfgDir, FileCandidate{TargetPath: live, TargetDecl: "~/.config/pourover", RelSource: "config/pourover"})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Skipped || out.Declared() || !strings.Contains(out.Note, "contains config copy") {
		t.Fatalf("outcome = %+v, want skipped, undeclared", out)
	}
	if _, err := os.Lstat(filepath.Join(cfgDir, "config", "pourover")); !os.IsNotExist(err) {
		t.Fatalf("config dir copied into itself, err=%v", err)
	}
	assertNoStageDirs(t, filepath.Join(cfgDir, "config"))
}

func TestImportFile_DirectorySymlinkLoop(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	nvim := filepath.Join(home, ".config", "nvim")
	mustWrite(t, filepath.Join(nvim, "init.lua"), "-- nvim\n", 0o644)
	mustWrite(t, filepath.Join(nvim, "sub", "a.lua"), "return 1\n", 0o644)
	// Relative loop back to the root and an absolute loop to a parent.
	if err := os.Symlink("..", filepath.Join(nvim, "sub", "up")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(nvim, "sub"), filepath.Join(nvim, "sub", "self")); err != nil {
		t.Fatal(err)
	}

	if _, err := ImportFile(cfgDir, FileCandidate{TargetPath: nvim, TargetDecl: "~/.config/nvim", RelSource: "config/nvim"}); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(cfgDir, "config", "nvim")
	for name, want := range map[string]string{"up": "..", "self": "."} {
		p := filepath.Join(copied, "sub", name)
		got, err := os.Readlink(p)
		if err != nil || got != want {
			t.Fatalf("%s -> %q err=%v, want symlink to %q", name, got, err, want)
		}
	}
	if data, err := os.ReadFile(filepath.Join(copied, "sub", "up", "sub", "a.lua")); err != nil || string(data) != "return 1\n" {
		t.Fatalf("loop link does not resolve inside the copy: %q err=%v", data, err)
	}
}

func TestNormalizeTargetDecl_Cleans(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for in, want := range map[string]string{
		"~/.config/nvim/":                    "~/.config/nvim",
		"~//.config/./nvim":                  "~/.config/nvim",
		"~":                                  "~",
		"~/":                                 "~",
		home + "/.zshrc":                     "~/.zshrc",
		home + "/.config//nvim/":             "~/.config/nvim",
		"/etc//hosts":                        "/etc/hosts",
		"  " + home + "/.gitconfig  ":        "~/.gitconfig",
		filepath.Join(home, "..", "x", ".z"): filepath.ToSlash(filepath.Clean(filepath.Join(home, "..", "x", ".z"))),
	} {
		if got := NormalizeTargetDecl(in); got != want {
			t.Errorf("NormalizeTargetDecl(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLinkTargets_Normalizes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	got := LinkTargets([]config.FileLink{
		{Target: home + "/.zshrc"},
		{Target: "~/.config/nvim/"},
	})
	for _, k := range []string{"~/.zshrc", "~/.config/nvim"} {
		if _, ok := got[k]; !ok {
			t.Fatalf("missing %q in %v", k, got)
		}
	}
	merged, added := MergeFileLinks(
		[]config.FileLink{{Source: "config/home/zshrc", Target: home + "/.zshrc"}},
		[]config.FileLink{{Source: "config/home/zshrc", Target: "~/.zshrc"}},
	)
	if len(merged) != 1 || len(added) != 0 {
		t.Fatalf("merged=%v added=%v, want the absolute and ~ forms deduped", merged, added)
	}
}
