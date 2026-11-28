package exec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/plan"
	tmpl "github.com/chasebank87/PourOver/internal/template"
)

func TestApplyFileLinks_CreateAndUpdate(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	srcA := filepath.Join(configDir, "a")
	srcB := filepath.Join(configDir, "b")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcA, []byte("content-a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcB, []byte("content-b\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	createTgt := filepath.Join(root, "create-link")
	updateTgt := filepath.Join(root, "update-link")
	if err := os.Symlink(filepath.Join(root, "wrong"), updateTgt); err != nil {
		t.Fatal(err)
	}

	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionFormulaInstall, Name: "fzf"},
		{Type: plan.ActionLinkCreate, Name: createTgt, Source: "a"},
		{Type: plan.ActionLinkUpdate, Name: updateTgt, Source: "b"},
	}}

	paths, err := ApplyFileLinks(context.Background(), p, FileApplyOptions{ConfigDir: configDir}, nil)
	if err != nil {
		t.Fatalf("ApplyFileLinks: %v", err)
	}
	if len(paths) != 2 {
		t.Fatalf("n=%d, want 2", len(paths))
	}

	gotA, err := os.ReadFile(createTgt)
	if err != nil || string(gotA) != "content-a\n" {
		t.Fatalf("create file = %q err=%v", gotA, err)
	}
	info, err := os.Lstat(updateTgt)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("update target should be a regular file, not a symlink")
	}
	gotB, err := os.ReadFile(updateTgt)
	if err != nil || string(gotB) != "content-b\n" {
		t.Fatalf("update file = %q err=%v", gotB, err)
	}
}

func TestApplyFileLinks_OverwritesRegularFile(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "a"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tgt := filepath.Join(root, "file")
	if err := os.WriteFile(tgt, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionLinkCreate, Name: tgt, Source: "a"},
	}}
	if _, err := ApplyFileLinks(context.Background(), p, FileApplyOptions{ConfigDir: configDir}, nil); err != nil {
		t.Fatalf("ApplyFileLinks: %v", err)
	}
	got, err := os.ReadFile(tgt)
	if err != nil || string(got) != "new\n" {
		t.Fatalf("got %q err=%v", got, err)
	}
}

func TestApplyFileLinks_ContinuesAfterFailure(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "ok"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirBlocked := filepath.Join(root, "blocked-dir")
	if err := os.Mkdir(dirBlocked, 0o755); err != nil {
		t.Fatal(err)
	}
	okTgt := filepath.Join(root, "missing-parent", "zshrc")
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionLinkCreate, Name: dirBlocked, Source: "ok"},
		{Type: plan.ActionLinkCreate, Name: okTgt, Source: "ok"},
	}}
	paths, err := ApplyFileLinks(context.Background(), p, FileApplyOptions{ConfigDir: configDir}, nil)
	if err == nil {
		t.Fatal("expected error for directory target")
	}
	if len(paths) != 1 {
		t.Fatalf("n=%d, want 1", len(paths))
	}
	got, err := os.ReadFile(okTgt)
	if err != nil || string(got) != "ok\n" {
		t.Fatalf("ok target = %q err=%v", got, err)
	}
}

func TestApplyManagedCopies_CreatesAndOverwrites(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	srcDir := filepath.Join(configDir, "config")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcA := filepath.Join(srcDir, "a.conf")
	srcB := filepath.Join(srcDir, "b.conf")
	if err := os.WriteFile(srcA, []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcB, []byte("bravo"), 0o644); err != nil {
		t.Fatal(err)
	}

	createTgt := filepath.Join(root, "home", "nested", "a.conf")
	overwriteTgt := filepath.Join(root, "home", "b.conf")
	if err := os.MkdirAll(filepath.Dir(overwriteTgt), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overwriteTgt, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionFormulaInstall, Name: "fzf"},
		{Type: plan.ActionManagedCopy, Name: createTgt, Source: "config/a.conf"},
		{Type: plan.ActionManagedCopy, Name: overwriteTgt, Source: "config/b.conf"},
	}}

	paths, err := ApplyManagedCopies(context.Background(), p, FileApplyOptions{ConfigDir: configDir}, nil)
	if err != nil {
		t.Fatalf("ApplyManagedCopies: %v", err)
	}
	if len(paths) != 2 {
		t.Fatalf("n=%d, want 2", len(paths))
	}

	if got, err := os.ReadFile(createTgt); err != nil || string(got) != "alpha" {
		t.Fatalf("create = %q err=%v, want alpha", got, err)
	}
	if got, err := os.ReadFile(overwriteTgt); err != nil || string(got) != "bravo" {
		t.Fatalf("overwrite = %q err=%v, want bravo", got, err)
	}
	info, err := os.Lstat(createTgt)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("managed copy must write a regular file, not a symlink")
	}
}

func TestApplyManagedCopies_ReplacesSymlinkWithFile(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(configDir, "src.txt")
	if err := os.WriteFile(src, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(root, "elsewhere")
	if err := os.WriteFile(elsewhere, []byte("linked"), 0o644); err != nil {
		t.Fatal(err)
	}
	tgt := filepath.Join(root, "target.txt")
	if err := os.Symlink(elsewhere, tgt); err != nil {
		t.Fatal(err)
	}

	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionManagedCopy, Name: tgt, Source: "src.txt"},
	}}
	paths, err := ApplyManagedCopies(context.Background(), p, FileApplyOptions{ConfigDir: configDir}, nil)
	if err != nil {
		t.Fatalf("ApplyManagedCopies: %v", err)
	}
	if len(paths) != 1 {
		t.Fatalf("n=%d, want 1", len(paths))
	}
	info, err := os.Lstat(tgt)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("target should no longer be a symlink")
	}
	got, err := os.ReadFile(tgt)
	if err != nil || string(got) != "content" {
		t.Fatalf("got %q err=%v", got, err)
	}
	// Original symlink destination must remain untouched.
	if got, err := os.ReadFile(elsewhere); err != nil || string(got) != "linked" {
		t.Fatalf("elsewhere = %q err=%v", got, err)
	}
}

func TestApplyManagedCopies_ContinuesAfterFailure(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	okSrc := filepath.Join(configDir, "ok.txt")
	if err := os.WriteFile(okSrc, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirTgt := filepath.Join(root, "isdir")
	if err := os.Mkdir(dirTgt, 0o755); err != nil {
		t.Fatal(err)
	}
	okTgt := filepath.Join(root, "ok.txt")

	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionManagedCopy, Name: dirTgt, Source: "ok.txt"},
		{Type: plan.ActionManagedCopy, Name: okTgt, Source: "ok.txt"},
	}}
	paths, err := ApplyManagedCopies(context.Background(), p, FileApplyOptions{ConfigDir: configDir}, nil)
	if err == nil {
		t.Fatal("expected error for directory target")
	}
	if len(paths) != 1 {
		t.Fatalf("n=%d, want 1 successful copy after failure", len(paths))
	}
	if got, err := os.ReadFile(okTgt); err != nil || string(got) != "ok" {
		t.Fatalf("ok = %q err=%v", got, err)
	}
}

func TestApplyFileUnlinks_RemovesSymlinkAndFile(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "file.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkTarget := filepath.Join(root, "link-dest")
	if err := os.WriteFile(linkTarget, []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(root, "link.txt")
	if err := os.Symlink(linkTarget, linkPath); err != nil {
		t.Fatal(err)
	}

	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionFileUnlink, Name: filePath},
		{Type: plan.ActionFileUnlink, Name: linkPath},
		{Type: plan.ActionFormulaInstall, Name: "fzf"},
	}}
	paths, err := ApplyFileUnlinks(context.Background(), p, nil)
	if err != nil {
		t.Fatalf("ApplyFileUnlinks: %v", err)
	}
	if len(paths) != 2 {
		t.Fatalf("n=%d, want 2", len(paths))
	}
	if _, err := os.Lstat(filePath); !os.IsNotExist(err) {
		t.Fatalf("file still exists: %v", err)
	}
	if _, err := os.Lstat(linkPath); !os.IsNotExist(err) {
		t.Fatalf("link still exists: %v", err)
	}
	if _, err := os.Stat(linkTarget); err != nil {
		t.Fatalf("link destination should remain: %v", err)
	}
}

func TestApplyFileUnlinks_RefusesDirectory(t *testing.T) {
	root := t.TempDir()
	dirPath := filepath.Join(root, "dir")
	if err := os.Mkdir(dirPath, 0o755); err != nil {
		t.Fatal(err)
	}
	okFile := filepath.Join(root, "ok.txt")
	if err := os.WriteFile(okFile, []byte("z"), 0o644); err != nil {
		t.Fatal(err)
	}

	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionFileUnlink, Name: dirPath},
		{Type: plan.ActionFileUnlink, Name: okFile},
	}}
	paths, err := ApplyFileUnlinks(context.Background(), p, nil)
	if err == nil {
		t.Fatal("expected error refusing directory unlink")
	}
	if len(paths) != 1 {
		t.Fatalf("n=%d, want 1", len(paths))
	}
	if _, err := os.Stat(dirPath); err != nil {
		t.Fatalf("directory should remain: %v", err)
	}
	if _, err := os.Lstat(okFile); !os.IsNotExist(err) {
		t.Fatalf("ok file should be removed: %v", err)
	}
}

func TestApplyFileLinks_ReplaceBacksUpThenWrites(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	stateDir := filepath.Join(root, "state")
	src := filepath.Join(configDir, "zshrc")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("export NEW=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tgt := filepath.Join(root, "home", ".zshrc")
	if err := os.MkdirAll(filepath.Dir(tgt), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgt, []byte("old-zshrc\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	at := time.Date(2026, 8, 15, 5, 30, 0, 0, time.UTC)
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionLinkReplace, Name: tgt, Source: "zshrc"},
	}}
	paths, err := ApplyFileLinks(context.Background(), p, FileApplyOptions{
		ConfigDir: configDir,
		StateDir:  stateDir,
		Now:       func() time.Time { return at },
	}, nil)
	if err != nil {
		t.Fatalf("ApplyFileLinks: %v", err)
	}
	if len(paths) != 1 {
		t.Fatalf("n=%d, want 1", len(paths))
	}

	got, err := os.ReadFile(tgt)
	if err != nil || string(got) != "export NEW=1\n" {
		t.Fatalf("target = %q err=%v", got, err)
	}
	info, err := os.Lstat(tgt)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("target should be a regular file")
	}

	backup := wantBackupPath(stateDir, at, tgt)
	data, err := os.ReadFile(backup)
	if err != nil {
		t.Fatalf("backup missing at %s: %v", backup, err)
	}
	if string(data) != "old-zshrc\n" {
		t.Fatalf("backup content = %q", data)
	}
}

func TestApplyFileLinks_MaterializesDirectorySymlinkRoot(t *testing.T) {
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
	target := filepath.Join(liveNvim, "init.lua")
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionLinkUpdate, Name: target, Source: "nvim/init.lua"},
	}}
	paths, err := ApplyFileLinks(context.Background(), p, FileApplyOptions{ConfigDir: configDir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 {
		t.Fatalf("n=%d", len(paths))
	}
	info, err := os.Lstat(liveNvim)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("nvim root should be a real directory after apply")
	}
	if !info.IsDir() {
		t.Fatal("nvim root should be a directory")
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "-- init\n" {
		t.Fatalf("got %q err=%v", got, err)
	}
	src, err := os.ReadFile(filepath.Join(srcDir, "init.lua"))
	if err != nil || string(src) != "-- init\n" {
		t.Fatalf("source mutated: %q err=%v", src, err)
	}
}

func TestApplyManagedCopies_BackupUnexpectedDirectory(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	stateDir := filepath.Join(root, "state")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(configDir, "foo.conf")
	if err := os.WriteFile(src, []byte("managed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tgt := filepath.Join(root, "home", "foo.conf")
	if err := os.MkdirAll(tgt, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(tgt, "was-dir.txt")
	if err := os.WriteFile(marker, []byte("inside\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	at := time.Date(2026, 8, 15, 6, 0, 0, 0, time.UTC)
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionManagedCopy, Name: tgt, Source: "foo.conf", Kind: "backup"},
	}}
	paths, err := ApplyManagedCopies(context.Background(), p, FileApplyOptions{
		ConfigDir:   configDir,
		StateDir:    stateDir,
		FileReplace: config.FileReplaceBackup,
		Now:         func() time.Time { return at },
	}, nil)
	if err != nil {
		t.Fatalf("ApplyManagedCopies: %v", err)
	}
	if len(paths) != 1 {
		t.Fatalf("n=%d, want 1", len(paths))
	}

	got, err := os.ReadFile(tgt)
	if err != nil || string(got) != "managed\n" {
		t.Fatalf("target = %q err=%v", got, err)
	}
	backup := wantBackupPath(stateDir, at, tgt)
	info, err := os.Stat(backup)
	if err != nil || !info.IsDir() {
		t.Fatalf("backup dir = %#v err=%v", info, err)
	}
	if data, err := os.ReadFile(filepath.Join(backup, "was-dir.txt")); err != nil || string(data) != "inside\n" {
		t.Fatalf("backed-up contents = %q err=%v", data, err)
	}
}

// wantBackupPath is the first backup slot BackupAside/BackupCopy use for path.
func wantBackupPath(stateDir string, at time.Time, path string) string {
	return filepath.Join(BackupDir(stateDir), at.UTC().Format(backupStampLayout), strings.TrimPrefix(filepath.Clean(path), "/"))
}

func TestApplyFilePrunes_ByMode(t *testing.T) {
	root := t.TempDir()
	pathA := filepath.Join(root, "a.txt")
	pathB := filepath.Join(root, "b.txt")
	write := func(t *testing.T) {
		t.Helper()
		if err := os.WriteFile(pathA, []byte("a"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pathB, []byte("b"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionFilePrune, Name: pathA},
		{Type: plan.ActionFilePrune, Name: pathB},
		{Type: plan.ActionFormulaInstall, Name: "fzf"},
	}}

	t.Run("safe_confirm_false", func(t *testing.T) {
		write(t)
		var prompted bool
		confirm := func(paths []string) bool {
			prompted = true
			if len(paths) != 2 {
				t.Fatalf("paths = %v, want 2", paths)
			}
			return false
		}
		removed, err := ApplyFilePrunes(context.Background(), p, config.FilesModeSafe, confirm, nil, FileApplyOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !prompted {
			t.Fatal("expected confirm prompt")
		}
		if len(removed) != 0 {
			t.Fatalf("removed=%v, want none", removed)
		}
		if _, err := os.Stat(pathA); err != nil {
			t.Fatalf("pathA should remain: %v", err)
		}
		if _, err := os.Stat(pathB); err != nil {
			t.Fatalf("pathB should remain: %v", err)
		}
	})

	t.Run("safe_confirm_true", func(t *testing.T) {
		write(t)
		var gotPaths []string
		confirm := func(paths []string) bool {
			gotPaths = append([]string(nil), paths...)
			return true
		}
		removed, err := ApplyFilePrunes(context.Background(), p, config.FilesModeSafe, confirm, nil, FileApplyOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(removed) != 2 || removed[0] != pathA || removed[1] != pathB {
			t.Fatalf("removed=%v, want [%s %s]", removed, pathA, pathB)
		}
		if len(gotPaths) != 2 || gotPaths[0] != pathA || gotPaths[1] != pathB {
			t.Fatalf("confirm paths = %v", gotPaths)
		}
		if _, err := os.Lstat(pathA); !os.IsNotExist(err) {
			t.Fatalf("pathA should be removed: %v", err)
		}
		if _, err := os.Lstat(pathB); !os.IsNotExist(err) {
			t.Fatalf("pathB should be removed: %v", err)
		}
	})

	t.Run("strict_no_confirm", func(t *testing.T) {
		write(t)
		var prompted bool
		confirm := func(paths []string) bool {
			prompted = true
			return false
		}
		removed, err := ApplyFilePrunes(context.Background(), p, config.FilesModeStrict, confirm, nil, FileApplyOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if prompted {
			t.Fatal("strict should not prompt")
		}
		if len(removed) != 2 {
			t.Fatalf("removed=%v, want 2", removed)
		}
		if _, err := os.Lstat(pathA); !os.IsNotExist(err) {
			t.Fatalf("pathA should be removed: %v", err)
		}
	})

	t.Run("non_destructive_skips", func(t *testing.T) {
		write(t)
		var prompted bool
		confirm := func(paths []string) bool {
			prompted = true
			return true
		}
		removed, err := ApplyFilePrunes(context.Background(), p, config.FilesModeNonDestructive, confirm, nil, FileApplyOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if prompted {
			t.Fatal("non_destructive should not prompt")
		}
		if len(removed) != 0 {
			t.Fatalf("removed=%v, want none", removed)
		}
		if _, err := os.Stat(pathA); err != nil {
			t.Fatalf("pathA should remain: %v", err)
		}
	})

	t.Run("no_prunes_no_prompt", func(t *testing.T) {
		onlyInstall := plan.Plan{Actions: []plan.Action{{Type: plan.ActionFormulaInstall, Name: "fzf"}}}
		var prompted bool
		confirm := func(paths []string) bool {
			prompted = true
			return true
		}
		removed, err := ApplyFilePrunes(context.Background(), onlyInstall, config.FilesModeSafe, confirm, nil, FileApplyOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(removed) != 0 || prompted {
			t.Fatalf("removed=%v prompted=%v, want no work", removed, prompted)
		}
	})
}

func TestApplyTemplateWrites_CreatesAndUpdates(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(configDir, "host.tmpl")
	if err := os.WriteFile(src, []byte("host={{.Hostname}}\nuser={{.User}}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, err := tmpl.DefaultContext()
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("host=%s\nuser=%s\n", ctx.Hostname, ctx.User)

	createTgt := filepath.Join(root, "home", "nested", "out.conf")
	updateTgt := filepath.Join(root, "home", "update.conf")
	if err := os.MkdirAll(filepath.Dir(updateTgt), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(updateTgt, []byte("stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionFormulaInstall, Name: "fzf"},
		{Type: plan.ActionTemplateWrite, Name: createTgt, Source: "host.tmpl", Value: "--- ignore me\n"},
		{Type: plan.ActionTemplateWrite, Name: updateTgt, Source: "host.tmpl", Value: "diff junk"},
	}}
	paths, err := ApplyTemplateWrites(context.Background(), p, FileApplyOptions{ConfigDir: configDir}, nil)
	if err != nil {
		t.Fatalf("ApplyTemplateWrites: %v", err)
	}
	if len(paths) != 2 {
		t.Fatalf("n=%d, want 2", len(paths))
	}
	for _, tgt := range []string{createTgt, updateTgt} {
		got, err := os.ReadFile(tgt)
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q err=%v, want %q", tgt, got, err, want)
		}
	}
}

func TestApplyTemplateWrites_IgnoresActionValueDiff(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(configDir, "plain.tmpl")
	if err := os.WriteFile(src, []byte("rendered-live\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tgt := filepath.Join(root, "out.txt")
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionTemplateWrite, Name: tgt, Source: "plain.tmpl", Value: "this-is-a-diff-not-content"},
	}}
	if _, err := ApplyTemplateWrites(context.Background(), p, FileApplyOptions{ConfigDir: configDir}, nil); err != nil {
		t.Fatalf("ApplyTemplateWrites: %v", err)
	}
	got, err := os.ReadFile(tgt)
	if err != nil || string(got) != "rendered-live\n" {
		t.Fatalf("got %q err=%v", got, err)
	}
}

func TestApplyTemplateWrites_ContinuesAfterFailure(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(configDir, "ok.tmpl")
	if err := os.WriteFile(src, []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirTgt := filepath.Join(root, "isdir")
	if err := os.Mkdir(dirTgt, 0o755); err != nil {
		t.Fatal(err)
	}
	okTgt := filepath.Join(root, "ok.txt")

	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionTemplateWrite, Name: dirTgt, Source: "ok.tmpl"},
		{Type: plan.ActionTemplateWrite, Name: okTgt, Source: "ok.tmpl"},
	}}
	paths, err := ApplyTemplateWrites(context.Background(), p, FileApplyOptions{ConfigDir: configDir}, nil)
	if err == nil {
		t.Fatal("expected error for directory target")
	}
	if len(paths) != 1 {
		t.Fatalf("n=%d, want 1 successful write after failure", len(paths))
	}
	if got, err := os.ReadFile(okTgt); err != nil || string(got) != "ok\n" {
		t.Fatalf("ok = %q err=%v", got, err)
	}
}

func TestApplyTemplateWrites_BackupUnexpectedDirectory(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	stateDir := filepath.Join(root, "state")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(configDir, "foo.tmpl")
	if err := os.WriteFile(src, []byte("from-template\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tgt := filepath.Join(root, "home", "foo.conf")
	if err := os.MkdirAll(tgt, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(tgt, "was-dir.txt")
	if err := os.WriteFile(marker, []byte("inside\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	at := time.Date(2026, 8, 15, 7, 0, 0, 0, time.UTC)
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionTemplateWrite, Name: tgt, Source: "foo.tmpl", Kind: "backup"},
	}}
	paths, err := ApplyTemplateWrites(context.Background(), p, FileApplyOptions{
		ConfigDir:   configDir,
		StateDir:    stateDir,
		FileReplace: config.FileReplaceBackup,
		Now:         func() time.Time { return at },
	}, nil)
	if err != nil {
		t.Fatalf("ApplyTemplateWrites: %v", err)
	}
	if len(paths) != 1 {
		t.Fatalf("n=%d, want 1", len(paths))
	}
	got, err := os.ReadFile(tgt)
	if err != nil || string(got) != "from-template\n" {
		t.Fatalf("target = %q err=%v", got, err)
	}
	backup := wantBackupPath(stateDir, at, tgt)
	info, err := os.Stat(backup)
	if err != nil || !info.IsDir() {
		t.Fatalf("backup dir = %#v err=%v", info, err)
	}
	if data, err := os.ReadFile(filepath.Join(backup, "was-dir.txt")); err != nil || string(data) != "inside\n" {
		t.Fatalf("backed-up contents = %q err=%v", data, err)
	}
}

func writeFileMode(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestApplyFileLinks_FollowsUserSymlinkedDir(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	writeFileMode(t, filepath.Join(configDir, "nvim", "init.lua"), "-- new\n", 0o644)

	// ~/.config -> ~/dotfiles/config is the user's layout, not a PourOver link.
	userReal := filepath.Join(root, "dotfiles", "config")
	writeFileMode(t, filepath.Join(userReal, "nvim", "init.lua"), "-- old\n", 0o644)
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".config")
	if err := os.Symlink(userReal, link); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(link, "nvim", "init.lua")
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionLinkUpdate, Name: target, Source: "nvim/init.lua"},
	}}
	if _, err := ApplyFileLinks(context.Background(), p, FileApplyOptions{ConfigDir: configDir, StateDir: filepath.Join(root, "state")}, nil); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("user's symlinked ~/.config must be left intact")
	}
	got, err := os.ReadFile(filepath.Join(userReal, "nvim", "init.lua"))
	if err != nil || string(got) != "-- new\n" {
		t.Fatalf("write should go through the user's symlink: got %q err=%v", got, err)
	}
}

func TestMaterializeSymlinkAncestors_OnlyLegacyLinks(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	stateDir := filepath.Join(root, "state")
	if err := os.MkdirAll(filepath.Join(configDir, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(root, "elsewhere")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(home, "legacy")
	user := filepath.Join(home, "user")
	if err := os.Symlink(filepath.Join(configDir, "app"), legacy); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, user); err != nil {
		t.Fatal(err)
	}
	o := ManagedCopyOptions{ConfigDir: configDir, StateDir: stateDir}
	if err := materializeSymlinkAncestors(filepath.Join(legacy, "f"), o, "test"); err != nil {
		t.Fatal(err)
	}
	if err := materializeSymlinkAncestors(filepath.Join(user, "f"), o, "test"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(legacy); err != nil || !info.IsDir() {
		t.Fatalf("legacy link should be a real dir: %v err=%v", info, err)
	}
	if info, err := os.Lstat(user); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("user link should stay a symlink: %v err=%v", info, err)
	}
}

func TestBackupAside_NoCollisions(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	at := time.Date(2026, 8, 15, 5, 30, 0, 0, time.UTC)
	flat := filepath.Join(root, "a_b")
	nested := filepath.Join(root, "a", "b")
	writeFileMode(t, flat, "flat\n", 0o644)
	writeFileMode(t, nested, "nested\n", 0o644)

	d1, err := BackupAside(stateDir, flat, at)
	if err != nil {
		t.Fatal(err)
	}
	d2, err := BackupAside(stateDir, nested, at)
	if err != nil {
		t.Fatal(err)
	}
	if d1 == d2 {
		t.Fatalf("collision: both backed up to %s", d1)
	}
	if d1 != wantBackupPath(stateDir, at, flat) || d2 != wantBackupPath(stateDir, at, nested) {
		t.Fatalf("backup paths = %s, %s; want directory structure preserved", d1, d2)
	}

	// Same path, same instant: second backup must not overwrite the first.
	writeFileMode(t, flat, "flat v2\n", 0o644)
	d3, err := BackupAside(stateDir, flat, at)
	if err != nil {
		t.Fatal(err)
	}
	if d3 == d1 {
		t.Fatalf("second backup reused %s", d1)
	}
	if want := filepath.Join(BackupDir(stateDir), at.UTC().Format(backupStampLayout)+"-1", strings.TrimPrefix(flat, "/")); d3 != want {
		t.Fatalf("d3 = %s, want suffixed slot %s", d3, want)
	}
	for path, want := range map[string]string{d1: "flat\n", d2: "nested\n", d3: "flat v2\n"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q err=%v, want %q", path, got, err, want)
		}
	}
}

func TestBackupAside_NeverWritesThroughBackedUpSymlink(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	at := time.Date(2026, 8, 15, 5, 30, 0, 0, time.UTC)
	cfg := filepath.Join(root, "cfg")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "home", "nvim")
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cfg, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := BackupAside(stateDir, dir, at); err != nil {
		t.Fatal(err)
	}
	// Now a real dir with a file at the same path, backed up in the same slot.
	writeFileMode(t, filepath.Join(dir, "init.lua"), "x\n", 0o644)
	dest, err := BackupAside(stateDir, filepath.Join(dir, "init.lua"), at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(cfg, "init.lua")); !os.IsNotExist(err) {
		t.Fatalf("backup followed the backed-up symlink into %s (dest %s)", cfg, dest)
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "x\n" {
		t.Fatalf("dest %s = %q err=%v", dest, got, err)
	}
}

func TestBackupCopy_LeavesOriginalInPlace(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", ".zshrc")
	writeFileMode(t, target, "old\n", 0o600)
	link := filepath.Join(root, "home", ".link")
	if err := os.Symlink("/nonexistent/dest", link); err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	dest, err := BackupCopy(stateDir, target, at)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "old\n" {
		t.Fatalf("original changed: %q err=%v", got, err)
	}
	info, err := os.Stat(dest)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("backup = %v err=%v, want 0600 copy", info, err)
	}
	ldest, err := BackupCopy(stateDir, link, at)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(ldest); err != nil || got != "/nonexistent/dest" {
		t.Fatalf("symlink backup = %q err=%v", got, err)
	}
}

func TestCopyTree_PreservesModesAndLinks(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	writeFileMode(t, filepath.Join(src, "sub", "secret"), "s\n", 0o600)
	if err := os.Symlink("sub/secret", filepath.Join(src, "ln")); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(root, "dst")
	if err := copyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dst, "sub", "secret"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("copied file = %v err=%v", info, err)
	}
	if got, err := os.Readlink(filepath.Join(dst, "ln")); err != nil || got != "sub/secret" {
		t.Fatalf("copied link = %q err=%v", got, err)
	}
}

func TestApplyManagedCopies_BackupReplaceKeepsTargetAndMode(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	genID := "g1"
	data := []byte("secret=new\n")
	hash := generation.HashBytes(data)
	writeFileMode(t, generation.BlobPath(stateDir, genID, hash), string(data), 0o600)

	target := filepath.Join(root, "home", ".secret")
	writeFileMode(t, target, "secret=old\n", 0o600)

	at := time.Date(2026, 8, 15, 5, 30, 0, 0, time.UTC)
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionManagedCopy, Name: target, Value: hash, Kind: "0600", Backup: true},
	}}
	if _, err := ApplyManagedCopies(context.Background(), p, FileApplyOptions{
		StateDir:     stateDir,
		GenerationID: genID,
		FileReplace:  config.FileReplaceBackup,
		Now:          func() time.Time { return at },
	}, nil); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("target mode = %o, want 600 after backup-replace", info.Mode().Perm())
	}
	if got, _ := os.ReadFile(target); string(got) != string(data) {
		t.Fatalf("target = %q", got)
	}
	if got, err := os.ReadFile(wantBackupPath(stateDir, at, target)); err != nil || string(got) != "secret=old\n" {
		t.Fatalf("backup = %q err=%v", got, err)
	}
}

func TestApplyFileLinks_LocalEditsBackedUpRegardlessOfPolicy(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	genID := "g1"
	data := []byte("managed v2\n")
	hash := generation.HashBytes(data)
	writeFileMode(t, generation.BlobPath(stateDir, genID, hash), string(data), 0o644)
	target := filepath.Join(root, "home", ".zshrc")
	writeFileMode(t, target, "user edit\n", 0o644)

	at := time.Date(2026, 8, 15, 5, 30, 0, 0, time.UTC)
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionLinkUpdate, Name: target, Value: hash, Kind: "0644", Backup: true, LocalEdits: true},
	}}
	if _, err := ApplyFileLinks(context.Background(), p, FileApplyOptions{
		StateDir:     stateDir,
		GenerationID: genID,
		FileReplace:  config.FileReplaceError,
		Now:          func() time.Time { return at },
	}, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != string(data) {
		t.Fatalf("target = %q", got)
	}
	if got, err := os.ReadFile(wantBackupPath(stateDir, at, target)); err != nil || string(got) != "user edit\n" {
		t.Fatalf("local edits backup = %q err=%v", got, err)
	}
}

func TestApplyManagedCopies_ModeOnlyChmodsInPlace(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	genID := "g1"
	data := []byte("token\n")
	hash := generation.HashBytes(data)
	writeFileMode(t, generation.BlobPath(stateDir, genID, hash), string(data), 0o600)
	target := filepath.Join(root, "home", ".netrc")
	writeFileMode(t, target, string(data), 0o644)
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}

	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionManagedCopy, Name: target, Value: hash, Kind: "0600", ModeOnly: true},
	}}
	if _, err := ApplyManagedCopies(context.Background(), p, FileApplyOptions{
		StateDir:     stateDir,
		GenerationID: genID,
		FileReplace:  config.FileReplaceBackup,
	}, nil); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if after.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", after.Mode().Perm())
	}
	if !os.SameFile(before, after) {
		t.Fatal("mode-only fix should chmod in place, not rewrite")
	}
	if _, err := os.Stat(BackupDir(stateDir)); !os.IsNotExist(err) {
		t.Fatalf("mode-only fix should not create backups (stat err=%v)", err)
	}
}

func TestApplyTemplateWrites_InheritsSourceMode(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	writeFileMode(t, filepath.Join(configDir, "secret.tmpl"), "k=v\n", 0o600)
	target := filepath.Join(root, "home", "secret.conf")
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionTemplateWrite, Name: target, Source: "secret.tmpl"},
	}}
	if _, err := ApplyTemplateWrites(context.Background(), p, FileApplyOptions{ConfigDir: configDir}, nil); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("template target = %v err=%v, want 0600", info, err)
	}
}

func TestApplyFilePrunes_BacksUpRegularFiles(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	target := filepath.Join(dir, "home", ".edited")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("local edits"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := plan.Plan{Actions: []plan.Action{{Type: plan.ActionFilePrune, Name: target}}}
	removed, err := ApplyFilePrunes(context.Background(), p, config.FilesModeStrict, nil, nil, FileApplyOptions{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 {
		t.Fatalf("removed=%v, want 1", removed)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("target should be gone: %v", err)
	}
	var found []string
	_ = filepath.Walk(BackupDir(stateDir), func(path string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			found = append(found, path)
		}
		return nil
	})
	if len(found) != 1 {
		t.Fatalf("backups=%v, want 1", found)
	}
	if b, _ := os.ReadFile(found[0]); string(b) != "local edits" {
		t.Fatalf("backup content = %q", b)
	}
}

func TestBackupCopy_NeverSharesInode(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", ".zshrc")
	writeFileMode(t, target, "old\n", 0o644)
	dest, err := BackupCopy(stateDir, target, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ti, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	bi, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(ti, bi) {
		t.Fatal("backup shares an inode with the live file")
	}
	// An in-place write to the live file must not reach the backup.
	if err := os.WriteFile(target, []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dest); string(got) != "old\n" {
		t.Fatalf("backup = %q, want old", got)
	}
}

// genBlob stores data as a blob of generation genID and returns its hash.
func genBlob(t *testing.T, stateDir, genID, data string) string {
	t.Helper()
	hash := generation.HashBytes([]byte(data))
	writeFileMode(t, generation.BlobPath(stateDir, genID, hash), data, 0o644)
	return hash
}

// backupRecorder collects progress lines and OnBackup events.
type backupRecorder struct {
	lines   []string
	backups []FileBackup
}

func (r *backupRecorder) progress(line string)  { r.lines = append(r.lines, line) }
func (r *backupRecorder) onBackup(b FileBackup) { r.backups = append(r.backups, b) }

func (r *backupRecorder) backupLines() []string {
	var out []string
	for _, l := range r.lines {
		if strings.HasPrefix(l, BackupProgressPrefix) {
			out = append(out, l)
		}
	}
	return out
}

func TestApplyFiles_WriteTimeBackupRules(t *testing.T) {
	at := time.Date(2026, 11, 28, 18, 33, 53, 0, time.UTC)
	cases := []struct {
		name        string
		live        string // "" = missing
		appliedHash func(newHash, liveHash string) string
		modeOnly    bool
		wantBackup  bool
	}{
		// First apply over an existing ~/.zshrc: no record, plan not flagged.
		{"existing file, no recorded hash", "user zshrc\n", func(_, _ string) string { return "" }, false, true},
		// Live file is exactly what PourOver last wrote: safe to replace.
		{"live matches recorded hash", "pourover v1\n", func(_, live string) string { return live }, false, false},
		// Planned when live matched the record; edited before the write (TOCTOU).
		{"edited after planning", "edited after plan\n", func(_, _ string) string { return generation.HashBytes([]byte("pourover v1\n")) }, false, true},
		// Mode-only action whose bytes changed after planning.
		{"mode-only, bytes changed", "edited after plan\n", func(n, _ string) string { return n }, true, true},
		{"missing target", "", func(_, _ string) string { return "" }, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			stateDir := filepath.Join(root, "state")
			hash := genBlob(t, stateDir, "g1", "pourover v2\n")
			target := filepath.Join(root, "home", ".zshrc")
			liveHash := ""
			if tc.live != "" {
				writeFileMode(t, target, tc.live, 0o644)
				liveHash = generation.HashBytes([]byte(tc.live))
			}
			p := plan.Plan{Actions: []plan.Action{{
				Type: plan.ActionLinkUpdate, Name: target, Value: hash, Kind: "0600",
				ModeOnly: tc.modeOnly, AppliedHash: tc.appliedHash(hash, liveHash),
			}}}
			var rec backupRecorder
			written, err := ApplyFileLinks(context.Background(), p, FileApplyOptions{
				StateDir: stateDir, GenerationID: "g1", FileReplace: config.FileReplaceError,
				Now: func() time.Time { return at }, OnBackup: rec.onBackup,
			}, rec.progress)
			if err != nil || len(written) != 1 {
				t.Fatalf("written=%v err=%v", written, err)
			}
			if got, _ := os.ReadFile(target); string(got) != "pourover v2\n" {
				t.Fatalf("target = %q", got)
			}
			bpath := wantBackupPath(stateDir, at, target)
			got, err := os.ReadFile(bpath)
			if tc.wantBackup {
				if err != nil || string(got) != tc.live {
					t.Fatalf("backup = %q err=%v, want %q", got, err, tc.live)
				}
				wantLine := fmt.Sprintf("backed up %s -> %s", target, bpath)
				if lines := rec.backupLines(); len(lines) != 1 || lines[0] != wantLine {
					t.Fatalf("backup lines = %q, want %q", lines, wantLine)
				}
				if len(rec.backups) != 1 || rec.backups[0] != (FileBackup{Target: target, Path: bpath}) {
					t.Fatalf("OnBackup = %+v", rec.backups)
				}
				return
			}
			if err == nil {
				t.Fatalf("unexpected backup %s = %q", bpath, got)
			}
			if len(rec.backupLines()) != 0 || len(rec.backups) != 0 {
				t.Fatalf("unexpected backup reports: %q %+v", rec.lines, rec.backups)
			}
		})
	}
}

func TestApplyFiles_NoStateDirSkipsImplicitBackup(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "cfg")
	writeFileMode(t, filepath.Join(configDir, "zshrc"), "new\n", 0o644)
	target := filepath.Join(root, "home", ".zshrc")
	writeFileMode(t, target, "user\n", 0o644)
	p := plan.Plan{Actions: []plan.Action{{Type: plan.ActionManagedCopy, Name: target, Source: "zshrc"}}}
	if _, err := ApplyManagedCopies(context.Background(), p, FileApplyOptions{ConfigDir: configDir}, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "new\n" {
		t.Fatalf("target = %q", got)
	}
}

func TestApplyFiles_StopWhenCancelled(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	hash := genBlob(t, stateDir, "g1", "x\n")
	a := filepath.Join(root, "home", "a")
	b := filepath.Join(root, "home", "b")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	opts := FileApplyOptions{StateDir: stateDir, GenerationID: "g1"}
	// Cancel after the first action is reported: the second must not run.
	progress := func(line string) {
		if strings.HasPrefix(line, "create file") {
			cancel()
		}
	}
	links := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionLinkCreate, Name: a, Value: hash},
		{Type: plan.ActionLinkCreate, Name: b, Value: hash},
	}}
	written, err := ApplyFileLinks(ctx, links, opts, progress)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(written) != 1 || written[0] != a {
		t.Fatalf("written = %v, want only %s", written, a)
	}
	if _, err := os.Lstat(b); !os.IsNotExist(err) {
		t.Fatalf("second target written after cancel: %v", err)
	}

	// Already-cancelled ctx: every phase stops before its first item.
	for name, run := range map[string]func() ([]string, error){
		"managed": func() ([]string, error) {
			return ApplyManagedCopies(ctx, plan.Plan{Actions: []plan.Action{{Type: plan.ActionManagedCopy, Name: b, Value: hash}}}, opts, nil)
		},
		"template": func() ([]string, error) {
			return ApplyTemplateWrites(ctx, plan.Plan{Actions: []plan.Action{{Type: plan.ActionTemplateWrite, Name: b, Value: hash}}}, opts, nil)
		},
		"unlink": func() ([]string, error) {
			return ApplyFileUnlinks(ctx, plan.Plan{Actions: []plan.Action{{Type: plan.ActionFileUnlink, Name: a}}}, nil)
		},
		"prune": func() ([]string, error) {
			return ApplyFilePrunes(ctx, plan.Plan{Actions: []plan.Action{{Type: plan.ActionFilePrune, Name: a}}}, config.FilesModeStrict, nil, nil, opts)
		},
	} {
		got, err := run()
		if !errors.Is(err, context.Canceled) || len(got) != 0 {
			t.Fatalf("%s: got=%v err=%v, want nothing and context.Canceled", name, got, err)
		}
	}
	if _, err := os.Lstat(a); err != nil {
		t.Fatalf("cancelled unlink/prune touched %s: %v", a, err)
	}
	if _, err := os.Lstat(b); !os.IsNotExist(err) {
		t.Fatalf("cancelled write created %s", b)
	}
}

func TestApplyFilePrunes_ReportsBackup(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", ".old")
	writeFileMode(t, target, "keep me\n", 0o644)
	at := time.Date(2026, 11, 28, 1, 2, 3, 4, time.UTC)
	var rec backupRecorder
	p := plan.Plan{Actions: []plan.Action{{Type: plan.ActionFilePrune, Name: target}}}
	if _, err := ApplyFilePrunes(context.Background(), p, config.FilesModeStrict, nil, rec.progress, FileApplyOptions{
		StateDir: stateDir, Now: func() time.Time { return at }, OnBackup: rec.onBackup,
	}); err != nil {
		t.Fatal(err)
	}
	bpath := wantBackupPath(stateDir, at, target)
	if got, err := os.ReadFile(bpath); err != nil || string(got) != "keep me\n" {
		t.Fatalf("backup = %q err=%v", got, err)
	}
	if lines := rec.backupLines(); len(lines) != 1 || lines[0] != "backed up "+target+" -> "+bpath {
		t.Fatalf("lines = %q", rec.lines)
	}
	if len(rec.backups) != 1 || rec.backups[0].Path != bpath {
		t.Fatalf("OnBackup = %+v", rec.backups)
	}
}

func TestApplyManagedCopies_ReportsDirectoryBackup(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	hash := genBlob(t, stateDir, "g1", "x\n")
	target := filepath.Join(root, "home", "dir")
	writeFileMode(t, filepath.Join(target, "inner"), "inner\n", 0o644)
	var rec backupRecorder
	p := plan.Plan{Actions: []plan.Action{{Type: plan.ActionManagedCopy, Name: target, Value: hash, Backup: true}}}
	if _, err := ApplyManagedCopies(context.Background(), p, FileApplyOptions{
		StateDir: stateDir, GenerationID: "g1", OnBackup: rec.onBackup,
	}, rec.progress); err != nil {
		t.Fatal(err)
	}
	if len(rec.backups) != 1 || rec.backups[0].Target != target {
		t.Fatalf("OnBackup = %+v", rec.backups)
	}
	if got, err := os.ReadFile(filepath.Join(rec.backups[0].Path, "inner")); err != nil || string(got) != "inner\n" {
		t.Fatalf("dir backup inner = %q err=%v", got, err)
	}
}
