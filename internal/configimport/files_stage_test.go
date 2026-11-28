package configimport

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStageImportFile_NoReplaceSkipsDifferingSource(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	live := filepath.Join(home, ".zshrc")
	mustWrite(t, live, "# live\n", 0o644)
	src := filepath.Join(cfgDir, "config", "home", "zshrc")
	mustWrite(t, src, "# previous\n", 0o644)

	st, err := StageImportFile(cfgDir, FileCandidate{TargetPath: live, TargetDecl: "~/.zshrc", RelSource: "config/home/zshrc"}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	if st.Outcome.Declared() || !st.Outcome.Skipped || !strings.Contains(st.Outcome.Note, "--force") {
		t.Fatalf("outcome = %+v", st.Outcome)
	}
	assertNoStageDirs(t, filepath.Dir(src))
	if err := st.Install(); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(src); string(data) != "# previous\n" {
		t.Fatalf("source = %q", data)
	}
}

func TestStageImportFile_NoReplaceDeclaresMatchingTree(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	live := filepath.Join(home, ".config", "nvim")
	mustWrite(t, filepath.Join(live, "init.lua"), "-- nvim\n", 0o644)
	mustWrite(t, filepath.Join(live, ".git", "HEAD"), "ref\n", 0o644) // skipped by the copy
	mustWrite(t, filepath.Join(live, ".DS_Store"), "x", 0o644)
	src := filepath.Join(cfgDir, "config", "nvim")
	mustWrite(t, filepath.Join(src, "init.lua"), "-- nvim\n", 0o644)

	c := FileCandidate{TargetPath: live, TargetDecl: "~/.config/nvim", RelSource: "config/nvim"}
	out, err := PreviewImportFile(cfgDir, c, false)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Declared() || !out.Skipped {
		t.Fatalf("outcome = %+v, want declared without copy", out)
	}

	mustWrite(t, filepath.Join(live, "lua", "plugins.lua"), "return {}\n", 0o644)
	out, err = PreviewImportFile(cfgDir, c, false)
	if err != nil {
		t.Fatal(err)
	}
	if out.Declared() {
		t.Fatalf("outcome = %+v, want skipped for differing tree", out)
	}
}

func TestStagedFile_RevertRestoresPreviousSource(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	live := filepath.Join(home, ".zshrc")
	mustWrite(t, live, "# live\n", 0o644)
	src := filepath.Join(cfgDir, "config", "home", "zshrc")
	mustWrite(t, src, "# previous\n", 0o644)

	st, err := StageImportFile(cfgDir, FileCandidate{TargetPath: live, TargetDecl: "~/.zshrc", RelSource: "config/home/zshrc"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(src); string(data) != "# previous\n" {
		t.Fatalf("staging touched source: %q", data)
	}
	if err := st.Install(); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(src); string(data) != "# live\n" {
		t.Fatalf("installed source = %q", data)
	}
	if err := st.Revert(); err != nil {
		t.Fatal(err)
	}
	st.Cleanup()
	if data, _ := os.ReadFile(src); string(data) != "# previous\n" {
		t.Fatalf("reverted source = %q", data)
	}
	assertNoStageDirs(t, filepath.Dir(src))
}

func TestStagedFile_RevertRemovesCreatedDirs(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(home, ".zshrc")
	mustWrite(t, live, "# live\n", 0o644)
	c := FileCandidate{TargetPath: live, TargetDecl: "~/.zshrc", RelSource: "config/home/zshrc"}

	if _, err := PreviewImportFile(cfgDir, c, false); err != nil {
		t.Fatal(err)
	}
	st, err := StageImportFile(cfgDir, c, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "config")); !os.IsNotExist(err) {
		t.Fatalf("preview/stage created config/: %v", err)
	}
	if err := st.Install(); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(cfgDir, "config", "home", "zshrc")); string(data) != "# live\n" {
		t.Fatalf("installed = %q", data)
	}
	if err := st.Revert(); err != nil {
		t.Fatal(err)
	}
	st.Cleanup()
	entries, err := os.ReadDir(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("config dir not restored: %v", entries)
	}
}
