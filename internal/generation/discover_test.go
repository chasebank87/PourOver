package generation_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chasebank87/PourOver/internal/generation"
)

func TestDiscoverFiles_DirectorySymlinkAncestorIsDiffer(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	srcDir := filepath.Join(configDir, "nvim")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "init.lua"), []byte("-- init\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	liveRoot := filepath.Join(root, "home", ".config")
	if err := os.MkdirAll(liveRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	liveNvim := filepath.Join(liveRoot, "nvim")
	if err := os.Symlink(srcDir, liveNvim); err != nil {
		t.Fatal(err)
	}
	// Nested file is a regular file through the symlink; content matches source.
	liveFile := filepath.Join(liveNvim, "init.lua")
	hash, err := generation.HashFile(filepath.Join(srcDir, "init.lua"))
	if err != nil {
		t.Fatal(err)
	}
	statuses, err := generation.DiscoverFiles([]generation.FileEntry{{
		Target: liveFile,
		Hash:   hash,
		Kind:   generation.FileKindLink,
		Source: "nvim/init.lua",
		Mode:   "0644",
	}}, generation.DiscoverOptions{ConfigDir: configDir})
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 1 || statuses[0].Kind != generation.FileStatusDiffer {
		t.Fatalf("status = %+v, want Differ (symlink ancestor)", statuses)
	}
}

func TestDiscoverFiles_UserSymlinkedDirIsFollowed(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// ~/.config -> ~/dotfiles/config is the user's own layout, not PourOver's.
	userReal := filepath.Join(root, "dotfiles", "config", "nvim")
	if err := os.MkdirAll(userReal, 0o755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "dotfiles", "config"), filepath.Join(home, ".config")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userReal, "init.lua"), []byte("-- init\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, ".config", "nvim", "init.lua")
	opts := generation.DiscoverOptions{ConfigDir: configDir, StateDir: filepath.Join(root, "state")}

	same := generation.FileEntry{Target: target, Hash: generation.HashBytes([]byte("-- init\n")), Kind: generation.FileKindLink, Mode: "0644"}
	other := generation.FileEntry{Target: target, Hash: generation.HashBytes([]byte("-- new\n")), Kind: generation.FileKindLink, Mode: "0644"}
	statuses, err := generation.DiscoverFiles([]generation.FileEntry{same, other}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if statuses[0].Kind != generation.FileStatusSame {
		t.Fatalf("matching file behind user symlink: kind = %s, want same", statuses[0].Kind)
	}
	if statuses[1].Kind != generation.FileStatusDiffer {
		t.Fatalf("different file behind user symlink: kind = %s, want differ", statuses[1].Kind)
	}
	if statuses[1].LiveHash != same.Hash {
		t.Fatalf("LiveHash = %q, want hash of live bytes", statuses[1].LiveHash)
	}
}

func TestDiscoverFiles_SymlinkIntoGenerationDirIsLegacy(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	blobDir := filepath.Join(stateDir, "generations", "g1", "files")
	if err := os.MkdirAll(blobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blobDir, "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(blobDir, filepath.Join(home, "linked")); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "linked", "x")
	statuses, err := generation.DiscoverFiles([]generation.FileEntry{{
		Target: target, Hash: generation.HashBytes([]byte("x")), Kind: generation.FileKindLink, Mode: "0644",
	}}, generation.DiscoverOptions{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	if statuses[0].Kind != generation.FileStatusDiffer {
		t.Fatalf("kind = %s, want differ for link into generation dir", statuses[0].Kind)
	}
}

func TestDiscoverFiles_ModeDrift(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "secret")
	if err := os.WriteFile(target, []byte("token\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o644); err != nil {
		t.Fatal(err)
	}
	hash := generation.HashBytes([]byte("token\n"))
	statuses, err := generation.DiscoverFiles([]generation.FileEntry{
		{Target: target, Hash: hash, Kind: generation.FileKindManaged, Mode: "0600"},
		{Target: target, Hash: hash, Kind: generation.FileKindManaged, Mode: "0644"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if statuses[0].Kind != generation.FileStatusModeDrift {
		t.Fatalf("kind = %s, want mode_drift", statuses[0].Kind)
	}
	if statuses[0].LiveMode != 0o644 {
		t.Fatalf("LiveMode = %o, want 644", statuses[0].LiveMode)
	}
	if statuses[1].Kind != generation.FileStatusSame {
		t.Fatalf("kind = %s, want same when mode matches", statuses[1].Kind)
	}
}

func TestPourOverRoots_SkipsHomeAndAncestors(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	roots := generation.PourOverRoots(home, "/")
	for _, r := range roots {
		if r == "/" || r == home || r == filepath.Dir(home) {
			t.Fatalf("roots = %v, must not include / or $HOME", roots)
		}
	}
	want := filepath.Join(home, ".pourover")
	found := false
	for _, r := range roots {
		if r == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("roots = %v, want default config dir %s", roots, want)
	}
}
