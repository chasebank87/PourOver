package generation_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/generation"
)

func TestBuild_StoresLinkBlobAndManifest(t *testing.T) {
	configDir := t.TempDir()
	stateDir := t.TempDir()
	src := filepath.Join(configDir, "config", "gitconfig")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("content-a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "gitconfig")

	m := config.Manifest{
		Files: config.Files{
			Links: []config.FileLink{{Source: "config/gitconfig", Target: target}},
		},
	}
	at := time.Date(2026, 8, 15, 12, 0, 0, 0, time.UTC)
	res, err := generation.Build(stateDir, configDir, m, at)
	if err != nil {
		t.Fatal(err)
	}
	if res.Manifest.ID == "" {
		t.Fatal("empty generation id")
	}
	if len(res.Manifest.Files) != 1 {
		t.Fatalf("files = %d, want 1", len(res.Manifest.Files))
	}
	e := res.Manifest.Files[0]
	if e.Kind != generation.FileKindLink || e.Target != target {
		t.Fatalf("entry = %+v", e)
	}
	data, err := generation.ReadBlob(stateDir, res.Manifest.ID, e.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "content-a\n" {
		t.Fatalf("blob = %q", data)
	}
	loaded, err := generation.Load(stateDir, res.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ID != res.Manifest.ID {
		t.Fatalf("load id = %s", loaded.ID)
	}
}

func TestBuild_ExpandsDirectoryLink(t *testing.T) {
	configDir := t.TempDir()
	stateDir := t.TempDir()
	srcDir := filepath.Join(configDir, "config", "nvim")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "init.lua"), []byte("-- init\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(srcDir, "lua"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "lua", "x.lua"), []byte("-- x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	targetRoot := filepath.Join(t.TempDir(), "nvim")

	m := config.Manifest{
		Files: config.Files{
			Links: []config.FileLink{{Source: "config/nvim", Target: targetRoot}},
		},
	}
	res, err := generation.Build(stateDir, configDir, m, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Manifest.Files) != 2 {
		t.Fatalf("files = %d, want 2: %+v", len(res.Manifest.Files), res.Manifest.Files)
	}
}

func TestBuild_SkipsJunkFilesInDirectoryLink(t *testing.T) {
	configDir := t.TempDir()
	stateDir := t.TempDir()
	srcDir := filepath.Join(configDir, "config", "blackbird")
	if err := os.MkdirAll(filepath.Join(srcDir, "epm-dashboard", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "init.lua"), []byte("-- ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, ".DS_Store"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "epm-dashboard", ".DS_Store"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "epm-dashboard", "app.txt"), []byte("app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "epm-dashboard", ".git", "HEAD"), []byte("ref\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	targetRoot := filepath.Join(t.TempDir(), "blackbird")

	m := config.Manifest{
		Files: config.Files{
			Links: []config.FileLink{{Source: "config/blackbird", Target: targetRoot}},
		},
	}
	res, err := generation.Build(stateDir, configDir, m, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Manifest.Files) != 2 {
		t.Fatalf("files = %d, want 2 (junk skipped): %+v", len(res.Manifest.Files), res.Manifest.Files)
	}
	for _, e := range res.Manifest.Files {
		base := filepath.Base(e.Target)
		if base == ".DS_Store" || strings.Contains(e.Source, ".git") {
			t.Fatalf("junk entry in generation: %+v", e)
		}
	}
}

func TestCurrentAndPrune(t *testing.T) {
	stateDir := t.TempDir()
	configDir := t.TempDir()
	src := filepath.Join(configDir, "a")
	if err := os.WriteFile(src, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "a")
	m := config.Manifest{Files: config.Files{Links: []config.FileLink{{Source: "a", Target: target}}}}

	var ids []string
	for i := 0; i < 7; i++ {
		at := time.Date(2026, 8, 15, 12, i, 0, 0, time.UTC)
		// change content so hash/id differs when needed; timestamps already uniquify
		_ = os.WriteFile(src, []byte{byte('a' + i)}, 0o644)
		res, err := generation.Build(stateDir, configDir, m, at)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.Manifest.ID)
	}
	if err := generation.SetCurrent(stateDir, ids[len(ids)-1]); err != nil {
		t.Fatal(err)
	}
	cur, err := generation.Current(stateDir)
	if err != nil || cur != ids[len(ids)-1] {
		t.Fatalf("current = %q, err=%v", cur, err)
	}
	if err := generation.Prune(stateDir, 3); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(generation.GenerationsDir(stateDir))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("after prune got %d gens, want 3", len(entries))
	}
}

func TestBuild_PreservesSourceModes(t *testing.T) {
	configDir := t.TempDir()
	stateDir := t.TempDir()
	home := t.TempDir()
	write := func(name, body string, mode os.FileMode) {
		t.Helper()
		path := filepath.Join(configDir, name)
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	write("secret", "token\n", 0o600)
	write("public", "hello\n", 0o644)
	write("secret.tmpl", "key={{ .Hostname }}\n", 0o600)
	write("public.tmpl", "plain\n", 0o644)

	m := config.Manifest{Files: config.Files{
		Managed: []config.ManagedFile{
			{Source: "secret", Target: filepath.Join(home, "secret")},
			{Source: "public", Target: filepath.Join(home, "public")},
		},
		Templates: []config.TemplateFile{
			{Source: "secret.tmpl", Target: filepath.Join(home, "secret.conf")},
			{Source: "public.tmpl", Target: filepath.Join(home, "public.conf")},
		},
	}}
	res, err := generation.Build(stateDir, configDir, m, time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		filepath.Join(home, "secret"):      "0600",
		filepath.Join(home, "public"):      "0644",
		filepath.Join(home, "secret.conf"): "0600",
		filepath.Join(home, "public.conf"): "0644",
	}
	for _, e := range res.Manifest.Files {
		if e.Mode != want[e.Target] {
			t.Errorf("%s: entry mode = %s, want %s", e.Target, e.Mode, want[e.Target])
		}
		info, err := os.Stat(generation.BlobPath(stateDir, res.Manifest.ID, e.Hash))
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprintf("%04o", info.Mode().Perm()); got != want[e.Target] {
			t.Errorf("%s: blob mode = %s, want %s", e.Target, got, want[e.Target])
		}
	}
}

func TestBuild_SharedBlobUsesMostRestrictiveMode(t *testing.T) {
	configDir := t.TempDir()
	stateDir := t.TempDir()
	home := t.TempDir()
	for name, mode := range map[string]os.FileMode{"a": 0o644, "b": 0o600} {
		path := filepath.Join(configDir, name)
		if err := os.WriteFile(path, []byte("same\n"), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	m := config.Manifest{Files: config.Files{Managed: []config.ManagedFile{
		{Source: "a", Target: filepath.Join(home, "a")},
		{Source: "b", Target: filepath.Join(home, "b")},
	}}}
	res, err := generation.Build(stateDir, configDir, m, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(generation.BlobPath(stateDir, res.Manifest.ID, res.Manifest.Files[0].Hash))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("shared blob mode = %o, want 600", info.Mode().Perm())
	}
}
