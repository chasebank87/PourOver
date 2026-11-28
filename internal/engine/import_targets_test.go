package engine

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestImport_ExplainsUnmatchedTargets(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".pourover")
	configPath := writeImportConfig(t, cfgDir, "return { formulae = {}, casks = {} }\n")
	if err := os.MkdirAll(filepath.Join(home, ".config", "x", "y"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("z\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(targets ...string) (ImportResult, error) {
		return Import(context.Background(), nil, ImportOptions{
			ConfigDir: cfgDir, ConfigPath: configPath, Files: true, Home: home,
			DryRun: true, FileTargets: targets,
		})
	}

	// Nested targets: the inner one is reported, not silently dropped.
	r, err := run("~/.config/x", "~/.config/x/y")
	if err != nil {
		t.Fatal(err)
	}
	want := []SkippedTarget{{Target: "~/.config/x/y", Reason: "inside ~/.config/x"}}
	if !reflect.DeepEqual(r.SkippedTargets, want) || len(r.ImportedLinks) != 1 {
		t.Fatalf("skipped = %+v, imported = %+v", r.SkippedTargets, r.ImportedLinks)
	}

	// A missing path alongside a valid one.
	r, err = run("~/.zshrc", filepath.Join(home, ".nonexistent"))
	if err != nil {
		t.Fatal(err)
	}
	want = []SkippedTarget{{Target: "~/.nonexistent", Reason: "path does not exist"}}
	if !reflect.DeepEqual(r.SkippedTargets, want) {
		t.Fatalf("skipped = %+v", r.SkippedTargets)
	}

	// Only a missing path: the error says so.
	if _, err := run("~/.nonexistent"); err == nil || !strings.Contains(err.Error(), "~/.nonexistent: path does not exist") {
		t.Fatalf("err = %v", err)
	}
	// An existing path that is not a candidate.
	if _, err := run("~/.config/x/y"); err == nil || !strings.Contains(err.Error(), "~/.config/x/y: not an import candidate") {
		t.Fatalf("err = %v", err)
	}
}
