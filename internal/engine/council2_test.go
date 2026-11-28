package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/exec"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/state"
)

// cancelConfirmer cancels the run (as Ctrl-C at the prompt does) and answers no.
type cancelConfirmer struct{ cancel context.CancelFunc }

func (c cancelConfirmer) Confirm(string) bool {
	c.cancel()
	return false
}

func TestApply_CancelAtPrunePromptIsInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := plan.Plan{Actions: []plan.Action{{Type: plan.ActionFilePrune, Name: filepath.Join(t.TempDir(), "gone")}}}
	_, err := Apply(ctx, &anyBrewRunner{}, p, ApplyOptions{
		FilesMode: config.FilesModeSafe,
		Confirm:   cancelConfirmer{cancel: cancel},
		Quiet:     true,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestFinalizeApply_CancelledContextIsNotSuccess(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	id := buildGen(t, stateDir, filepath.Join(root, "cfg"), []string{"git"}, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: id, Context: ctx, SkipRetention: true}, plan.Plan{}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if cur, _ := generation.Current(stateDir); cur != "" {
		t.Fatalf("cancelled apply marked %s current", cur)
	}
	lock, err := state.LoadLock(stateDir)
	if err != nil || lock.AppliedAt != "" {
		t.Fatalf("cancelled apply wrote applied_at: %+v (%v)", lock, err)
	}
	recs, err := ListHistory(stateDir)
	if err != nil || len(recs) != 1 || recs[0].Entry.Success || !strings.Contains(recs[0].Entry.Error, "interrupted") {
		t.Fatalf("history = %+v (%v), want one interrupted record", recs, err)
	}
}

func TestFinalizeApply_RecordsKindAndGeneration(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	id := buildGen(t, stateDir, filepath.Join(root, "cfg"), []string{"git"}, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	if err := FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: id, Kind: state.HistoryKindRollback, SkipRetention: true}, plan.Plan{}, nil); err != nil && !IsWarning(err) {
		t.Fatal(err)
	}
	if err := FinalizeApply(FinalizeOptions{StateDir: stateDir, GenerationID: id, SkipRetention: true}, plan.Plan{}, nil); err != nil && !IsWarning(err) {
		t.Fatal(err)
	}
	recs, err := ListHistory(stateDir)
	if err != nil || len(recs) != 2 {
		t.Fatalf("history = %+v (%v)", recs, err)
	}
	if recs[0].Entry.Kind != state.HistoryKindApply || recs[1].Entry.Kind != state.HistoryKindRollback {
		t.Fatalf("kinds = %s, %s", recs[0].Entry.Kind, recs[1].Entry.Kind)
	}
	if recs[0].Entry.GenerationID != id {
		t.Fatalf("generation id = %q, want %s", recs[0].Entry.GenerationID, id)
	}
	acts, err := ListActivations(stateDir)
	if err != nil || len(acts) != 2 || acts[1].Kind != state.HistoryKindRollback {
		t.Fatalf("activations = %+v (%v)", acts, err)
	}
}

func TestApply_ReportsAndIndexesFileBackups(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "zshrc"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(target, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	configPath := writeConfig(t, cfgDir, `return { files = { links = { { source = "zshrc", target = "~/.zshrc" } } } }`)
	stateDir := filepath.Join(root, "state")
	res, err := BuildPlanResult(context.Background(), configPath, &stubBrewRunner{}, nil, nil, stateDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	out, err := Apply(context.Background(), &stubBrewRunner{}, res.Plan, ApplyOptions{
		ConfigPath:   configPath,
		StateDir:     stateDir,
		GenerationID: res.GenerationID,
		Progress:     func(l string) { lines = append(lines, l) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Backups) != 1 || out.Backups[0].Target != target {
		t.Fatalf("backups = %+v", out.Backups)
	}
	found := false
	for _, l := range lines {
		if strings.HasPrefix(l, exec.BackupProgressPrefix) && strings.Contains(l, target) {
			found = true
		}
	}
	if !found {
		t.Fatalf("no backup progress line in %v", lines)
	}
	groups, err := ListFileBackups(stateDir, "~/.zshrc")
	if err != nil || len(groups) != 1 || groups[0].Target != target || len(groups[0].Backups) != 1 {
		t.Fatalf("groups = %+v (%v)", groups, err)
	}
	if b := groups[0].Backups[0]; b.Path != out.Backups[0].Path || b.Size != int64(len("mine\n")) {
		t.Fatalf("backup record = %+v", b)
	}
}

// makeBackup writes content at the slot path for target, like exec.BackupCopy.
func makeBackup(t *testing.T, stateDir, target, content string, at time.Time, index bool) string {
	t.Helper()
	dest := filepath.Join(exec.BackupDir(stateDir), at.UTC().Format("20060102T150405.000000000Z"), strings.TrimPrefix(target, "/"))
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if index {
		if err := RecordFileBackup(stateDir, exec.FileBackup{Target: target, Path: dest}, at); err != nil {
			t.Fatal(err)
		}
	}
	return dest
}

func TestListFileBackups_IndexDirsAndLegacySlots(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rc := filepath.Join(root, "home", ".zshrc")
	makeBackup(t, stateDir, rc, "old", t0, false) // legacy (not indexed)
	newest := makeBackup(t, stateDir, rc, "newer", t0.Add(time.Hour), true)

	// An indexed directory backup is one record, not one per file.
	nvim := filepath.Join(root, "home", ".config", "nvim")
	at := t0.Add(2 * time.Hour)
	dirBackup := filepath.Join(exec.BackupDir(stateDir), at.Format("20060102T150405.000000000Z"), strings.TrimPrefix(nvim, "/"))
	for _, f := range []string{"init.lua", "lua/a.lua"} {
		p := filepath.Join(dirBackup, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := RecordFileBackup(stateDir, exec.FileBackup{Target: nvim, Path: dirBackup}, at); err != nil {
		t.Fatal(err)
	}

	groups, err := ListFileBackups(stateDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 || groups[0].Target != nvim || groups[1].Target != rc {
		t.Fatalf("groups = %+v", groups)
	}
	if d := groups[0].Backups; len(d) != 1 || !d[0].Dir || d[0].Size != 2 {
		t.Fatalf("dir backup = %+v", d)
	}
	if r := groups[1].Backups; len(r) != 2 || r[0].Path != newest || !r[0].CreatedAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("rc backups = %+v", r)
	}

	// A path inside a directory backup restores just that file.
	b, err := ResolveFileBackup(stateDir, filepath.Join(dirBackup, "init.lua"))
	if err != nil || b.Target != filepath.Join(nvim, "init.lua") {
		t.Fatalf("sub-path resolve = %+v (%v)", b, err)
	}
	if _, err := ResolveFileBackup(stateDir, filepath.Join(root, "nope")); err == nil {
		t.Fatal("unknown target: want error")
	}
}

func TestRestoreFileBackup_BacksUpDifferingLiveFile(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", ".zshrc")
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	makeBackup(t, stateDir, target, "first", t0, true)
	makeBackup(t, stateDir, target, "second", t0.Add(time.Hour), true)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("live edits"), 0o600); err != nil {
		t.Fatal(err)
	}

	b, err := ResolveFileBackup(stateDir, target)
	if err != nil {
		t.Fatal(err)
	}
	pv, err := PreviewFileRestore(b)
	if err != nil || !pv.LiveExists || !pv.LiveDiffers {
		t.Fatalf("preview = %+v (%v)", pv, err)
	}
	now := t0.Add(2 * time.Hour)
	res, err := RestoreFileBackup(stateDir, b, now)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "second" {
		t.Fatalf("target = %q, want newest backup", got)
	}
	if res.LiveBackup == "" {
		t.Fatal("live file was not backed up")
	}
	if got, _ := os.ReadFile(res.LiveBackup); string(got) != "live edits" {
		t.Fatalf("live backup = %q", got)
	}
	if _, err := os.Stat(b.Path); err != nil {
		t.Fatalf("restored backup was removed: %v", err)
	}
	// Restoring the target again restores the newest backup: the live edits.
	b2, err := ResolveFileBackup(stateDir, target)
	if err != nil || b2.Path != res.LiveBackup {
		t.Fatalf("newest after restore = %+v (%v), want %s", b2, err, res.LiveBackup)
	}
	if _, err := RestoreFileBackup(stateDir, b2, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "live edits" {
		t.Fatalf("undo restore = %q", got)
	}
	// Unchanged: nothing to do and no new backup.
	before, _ := ListFileBackups(stateDir, target)
	res, err = RestoreFileBackup(stateDir, b2, now.Add(2*time.Second))
	if err != nil || !res.Unchanged || res.LiveBackup != "" {
		t.Fatalf("unchanged restore = %+v (%v)", res, err)
	}
	after, _ := ListFileBackups(stateDir, target)
	if len(after[0].Backups) != len(before[0].Backups) {
		t.Fatal("unchanged restore made a backup")
	}
}

func TestRestoreFileBackup_DirectoryOverLiveDirectory(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", ".config", "app")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	bdir := filepath.Join(exec.BackupDir(stateDir), at.Format("20060102T150405.000000000Z"), strings.TrimPrefix(target, "/"))
	if err := os.MkdirAll(bdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bdir, "a"), []byte("backup"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RecordFileBackup(stateDir, exec.FileBackup{Target: target, Path: bdir}, at); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "b"), []byte("live"), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := ResolveFileBackup(stateDir, target)
	if err != nil {
		t.Fatal(err)
	}
	res, err := RestoreFileBackup(stateDir, b, at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(target, "a")); string(got) != "backup" {
		t.Fatalf("restored a = %q", got)
	}
	if _, err := os.Stat(filepath.Join(target, "b")); !os.IsNotExist(err) {
		t.Fatalf("live-only file b survived: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(res.LiveBackup, "b")); string(got) != "live" {
		t.Fatalf("live dir backup b = %q", got)
	}
	ents, _ := os.ReadDir(filepath.Dir(target))
	for _, e := range ents {
		if strings.Contains(e.Name(), "pourover-restore") {
			t.Fatalf("leftover stage dir %s", e.Name())
		}
	}
}

func TestPruneFileBackups_KeepsNewestPerTarget(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	a := filepath.Join(root, "home", "a")
	b := filepath.Join(root, "home", "b")
	aOld := makeBackup(t, stateDir, a, "1", now.Add(-200*24*time.Hour), true)
	aMid := makeBackup(t, stateDir, a, "2", now.Add(-100*24*time.Hour), true)
	aNew := makeBackup(t, stateDir, a, "3", now.Add(-time.Hour), true)
	bOld := makeBackup(t, stateDir, b, "only", now.Add(-365*24*time.Hour), true)

	dry, err := PruneFileBackups(stateDir, FileBackupPruneOptions{OlderThan: RetainFileBackupAge, Now: now, DryRun: true})
	if err != nil || len(dry.Removed) != 2 {
		t.Fatalf("dry run = %+v (%v)", dry.Removed, err)
	}
	if _, err := os.Stat(aOld); err != nil {
		t.Fatal("dry run removed a backup")
	}

	res, err := ApplyRetention(stateDir, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.FileBackups) != 2 {
		t.Fatalf("retention removed %+v", res.FileBackups)
	}
	for _, p := range []string{aOld, aMid} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("%s not removed (%v)", p, err)
		}
	}
	for _, p := range []string{aNew, bOld} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s removed: %v (newest per target is kept)", p, err)
		}
	}
	// Empty slot dirs are gone; the index only names existing backups.
	slots, _ := os.ReadDir(exec.BackupDir(stateDir))
	if len(slots) != 2 {
		t.Fatalf("slots left = %d, want 2", len(slots))
	}
	idx, _ := os.ReadFile(fileBackupIndexPath(stateDir))
	if n := strings.Count(string(idx), "\n"); n != 2 {
		t.Fatalf("index lines = %d, want 2:\n%s", n, idx)
	}

	// --keep 1 with no age limit removes everything but the newest.
	makeBackup(t, stateDir, b, "newer", now, true)
	res2, err := PruneFileBackups(stateDir, FileBackupPruneOptions{Keep: 1, Now: now})
	if err != nil || len(res2.Removed) != 1 || res2.Removed[0].Path != bOld {
		t.Fatalf("keep 1 = %+v (%v)", res2.Removed, err)
	}
}

func TestApplyRetention_SnapshotsAndHistory(t *testing.T) {
	stateDir := t.TempDir()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < RetainSnapshots+3; i++ {
		d := filepath.Join(paths.SnapshotsDir(stateDir), t0.Add(time.Duration(i)*time.Minute).Format("2006-01-02T15-04-05Z"))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	keepMe := filepath.Join(paths.SnapshotsDir(stateDir), "my-notes")
	if err := os.MkdirAll(keepMe, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < RetainHistory+4; i++ {
		at := t0.Add(time.Duration(i) * time.Second)
		if _, err := state.AppendHistory(stateDir, state.NewHistoryEntry(plan.Plan{}, "", at, nil), at); err != nil {
			t.Fatal(err)
		}
	}
	res, err := ApplyRetention(stateDir, t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Snapshots) != 3 || len(res.History) != 4 {
		t.Fatalf("removed %d snapshots, %d history; want 3, 4", len(res.Snapshots), len(res.History))
	}
	if _, err := os.Stat(keepMe); err != nil {
		t.Fatal("non-snapshot dir removed")
	}
	// The oldest go first.
	if !strings.Contains(res.Snapshots[0]+res.Snapshots[1]+res.Snapshots[2], t0.Format("2006-01-02T15-04-05Z")) {
		t.Fatalf("removed snapshots %v do not include the oldest", res.Snapshots)
	}
	recs, err := ListHistory(stateDir)
	if err != nil || len(recs) != RetainHistory {
		t.Fatalf("history left = %d (%v)", len(recs), err)
	}
	if want := t0.Add(time.Duration(RetainHistory+3) * time.Second).Format(time.RFC3339); recs[0].Entry.Timestamp != want {
		t.Fatalf("newest history = %s, want %s", recs[0].Entry.Timestamp, want)
	}
}

func TestUpgradePackages_CaskUpgradePassesBeforeAuth(t *testing.T) {
	var got func()
	calls := 0
	restore := exec.StubSudoForTesting(func(ctx context.Context, beforeAuth func()) error {
		calls++
		got = beforeAuth
		return nil
	})
	defer restore()
	parked := 0
	p := plan.Plan{Actions: []plan.Action{{Type: plan.ActionCaskUpgrade, Name: "raycast"}}}
	res, err := UpgradePackages(context.Background(), &anyBrewRunner{}, p, UpgradeOptions{Quiet: true, BeforeAuth: func() { parked++ }})
	if err != nil || res.Upgraded != 1 {
		t.Fatalf("res = %+v (%v)", res, err)
	}
	if calls != 1 || got == nil {
		t.Fatalf("sudo calls = %d, beforeAuth passed = %v", calls, got != nil)
	}
	got()
	if parked != 1 {
		t.Fatal("BeforeAuth is not the one passed in")
	}
}

func TestPlanFileDiffs_PreviewReadsConfigSources(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "rc"), []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".rc"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	configPath := writeConfig(t, cfgDir, `return { files = { links = { { source = "rc", target = "~/.rc" } } } }`)
	stateDir := filepath.Join(root, "state")
	for _, persist := range []bool{false, true} {
		res, err := PlanFor(context.Background(), PlanOptions{ConfigPath: configPath, Runner: &stubBrewRunner{}, StateDir: stateDir, Persist: persist})
		if err != nil {
			t.Fatal(err)
		}
		diffs := PlanFileDiffs(res, stateDir, cfgDir)
		if len(diffs) != 1 || !strings.Contains(diffs[0].Diff, "+b") {
			t.Fatalf("persist=%v diffs = %+v", persist, diffs)
		}
	}
}

func TestRollbackLimitsNoteMentionsVersionsAndDefaults(t *testing.T) {
	for _, want := range []string{"current versions", "defaults not declared there keep their current values"} {
		if !strings.Contains(RollbackLimitsNote, want) {
			t.Fatalf("note missing %q: %s", want, RollbackLimitsNote)
		}
	}
}
