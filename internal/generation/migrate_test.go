package generation_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/exec"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/state"
)

func TestApplyMigratesLegacySymlinkToRegularFile(t *testing.T) {
	configDir := t.TempDir()
	stateDir := t.TempDir()
	src := filepath.Join(configDir, "config", "zshrc")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("export NEW=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), ".zshrc")
	if err := os.Symlink(src, target); err != nil {
		t.Fatal(err)
	}

	m := config.Manifest{
		Files: config.Files{
			Links: []config.FileLink{{Source: "config/zshrc", Target: target}},
		},
	}
	res, err := generation.Build(stateDir, configDir, m, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	statuses, err := generation.DiscoverFiles(res.Manifest.Files)
	if err != nil {
		t.Fatal(err)
	}
	p, err := plan.BuildGenerationFilePlan(statuses, config.FileReplaceError)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Actions) != 1 || p.Actions[0].Type != plan.ActionLinkUpdate {
		t.Fatalf("plan = %+v, want link_update for legacy symlink", p.Actions)
	}

	paths, err := exec.ApplyFileLinks(context.Background(), p, exec.FileApplyOptions{
		StateDir:     stateDir,
		GenerationID: res.Manifest.ID,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 {
		t.Fatalf("n=%d", len(paths))
	}
	info, err := os.Lstat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("target still a symlink after apply")
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "export NEW=1\n" {
		t.Fatalf("got %q err=%v", got, err)
	}
}

func TestLocalEditsBackedUpEndToEnd(t *testing.T) {
	configDir := t.TempDir()
	stateDir := t.TempDir()
	target := filepath.Join(t.TempDir(), ".zshrc")
	src := filepath.Join(configDir, "zshrc")
	if err := os.WriteFile(src, []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := config.Manifest{Files: config.Files{
		Managed: []config.ManagedFile{{Source: "zshrc", Target: target}},
	}}
	opts := generation.DiscoverOptions{ConfigDir: configDir, StateDir: stateDir}

	apply := func(at time.Time, applied map[string]string) (plan.Plan, []string) {
		t.Helper()
		res, err := generation.Build(stateDir, configDir, m, at)
		if err != nil {
			t.Fatal(err)
		}
		statuses, err := generation.DiscoverFiles(res.Manifest.Files, opts)
		if err != nil {
			t.Fatal(err)
		}
		p, err := plan.BuildGenerationFilePlanWithHashes(statuses, config.FileReplaceError, applied)
		if err != nil {
			t.Fatal(err)
		}
		written, err := exec.ApplyManagedCopies(context.Background(), p, exec.FileApplyOptions{
			ConfigDir: configDir, StateDir: stateDir, GenerationID: res.Manifest.ID,
			Now: func() time.Time { return at },
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return p, written
	}

	t1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	_, written := apply(t1, nil)
	applied := state.RecordAppliedHashes(nil, written, written)

	// User edits the live file, then the config changes.
	if err := os.WriteFile(target, []byte("user edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t2 := t1.Add(time.Hour)
	p, _ := apply(t2, applied)
	if len(p.Actions) != 1 || !p.Actions[0].LocalEdits {
		t.Fatalf("plan = %+v, want one action flagged LocalEdits", p.Actions)
	}
	if !strings.Contains(plan.RenderText(p), "(local edits will be backed up)") {
		t.Fatalf("render = %q", plan.RenderText(p))
	}
	if got, _ := os.ReadFile(target); string(got) != "v2\n" {
		t.Fatalf("target = %q, want v2", got)
	}
	backup := filepath.Join(exec.BackupDir(stateDir), t2.UTC().Format("20060102T150405.000000000Z"), strings.TrimPrefix(target, "/"))
	if got, err := os.ReadFile(backup); err != nil || string(got) != "user edit\n" {
		t.Fatalf("backup %s = %q err=%v", backup, got, err)
	}
}

func TestFirstApplyBacksUpExistingFileEndToEnd(t *testing.T) {
	configDir := t.TempDir()
	stateDir := t.TempDir()
	target := filepath.Join(t.TempDir(), ".zshrc")
	if err := os.WriteFile(filepath.Join(configDir, "zshrc"), []byte("declared\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("pre-existing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := config.Manifest{Files: config.Files{Links: []config.FileLink{{Source: "zshrc", Target: target}}}}
	at := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	res, err := generation.Build(stateDir, configDir, m, at)
	if err != nil {
		t.Fatal(err)
	}
	statuses, err := generation.DiscoverFiles(res.Manifest.Files, generation.DiscoverOptions{ConfigDir: configDir, StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	p, err := plan.BuildGenerationFilePlanWithHashes(statuses, config.FileReplaceError, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Actions) != 1 || !p.Actions[0].Untracked || !p.Actions[0].Backup {
		t.Fatalf("plan = %+v, want untracked backup", p.Actions)
	}
	if !strings.Contains(plan.RenderText(p), "(existing file will be backed up)") {
		t.Fatalf("render = %q", plan.RenderText(p))
	}
	var backups []exec.FileBackup
	if _, err := exec.ApplyFileLinks(context.Background(), p, exec.FileApplyOptions{
		ConfigDir: configDir, StateDir: stateDir, GenerationID: res.Manifest.ID,
		Now: func() time.Time { return at }, OnBackup: func(b exec.FileBackup) { backups = append(backups, b) },
	}, nil); err != nil {
		t.Fatal(err)
	}
	if len(backups) != 1 {
		t.Fatalf("backups = %+v", backups)
	}
	if got, err := os.ReadFile(backups[0].Path); err != nil || string(got) != "pre-existing\n" {
		t.Fatalf("backup = %q err=%v", got, err)
	}
	if got, _ := os.ReadFile(target); string(got) != "declared\n" {
		t.Fatalf("target = %q", got)
	}
}
