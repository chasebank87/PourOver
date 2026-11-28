package tui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadImportCandidates_AbsoluteTargetCountsAsManaged(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("# z\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgDir := filepath.Join(home, ".pourover")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(cfgDir, "pourover.lua")
	root := "return {\n  files = { links = {\n    { source = \"config/home/zshrc\", target = \"" + filepath.Join(home, ".zshrc") + "\" },\n  } },\n}\n"
	if err := os.WriteFile(configPath, []byte(root), 0o644); err != nil {
		t.Fatal(err)
	}

	msg := loadImportCandidates(configPath, home, false)().(importCandidatesMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	for _, it := range msg.items {
		if it.Candidate.TargetDecl == "~/.zshrc" {
			t.Fatalf("~/.zshrc offered as unmanaged although declared by absolute path: %+v", it)
		}
	}

	msg = loadImportCandidates(configPath, home, true)().(importCandidatesMsg)
	found := false
	for _, it := range msg.items {
		if it.Candidate.TargetDecl == "~/.zshrc" {
			found = true
			if !it.Managed {
				t.Fatalf("~/.zshrc not marked managed under force: %+v", it)
			}
		}
	}
	if !found {
		t.Fatal("~/.zshrc missing under force")
	}
}
