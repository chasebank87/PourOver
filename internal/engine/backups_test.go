package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/exec"
	"golang.org/x/sys/unix"
)

const testSlotLayout = "20060102T150405.000000000Z"

// makeDirBackup creates an indexed directory backup of target in slot and
// returns its path.
func makeDirBackup(t *testing.T, stateDir, slot, target string, at time.Time) string {
	t.Helper()
	dir := filepath.Join(exec.BackupDir(stateDir), slot, strings.TrimPrefix(target, "/"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RecordFileBackup(stateDir, exec.FileBackup{Target: target, Path: dir}, at); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeTestFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveFileBackup_SymlinkInsideDirBackupIsNotFollowed(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", ".config", "app")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dir := makeDirBackup(t, stateDir, at.Format(testSlotLayout), target, at)
	writeTestFile(t, filepath.Join(dir, "real"), "real backup")
	if err := os.Symlink("real", filepath.Join(dir, "ln")); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside")
	writeTestFile(t, filepath.Join(outside, "x"), "not a backup")
	if err := os.Symlink(outside, filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}

	b, err := ResolveFileBackup(stateDir, filepath.Join(dir, "ln"))
	if err != nil {
		t.Fatal(err)
	}
	if b.Target != filepath.Join(target, "ln") || b.Path != filepath.Join(dir, "ln") || b.Dir {
		t.Fatalf("resolved = %+v, want the symlink itself", b)
	}
	// Live: "real" holds edits that restoring ln must not touch.
	writeTestFile(t, filepath.Join(target, "real"), "live edits")
	if _, err := RestoreFileBackup(stateDir, b, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(filepath.Join(target, "ln")); err != nil || got != "real" {
		t.Fatalf("restored ln = %q (%v), want symlink to real", got, err)
	}
	if got, _ := os.ReadFile(filepath.Join(target, "real")); string(got) != "live edits" {
		t.Fatalf("live real = %q, restore wrote through the symlink", got)
	}

	// A symlinked directory inside the backup leads outside it: refused.
	if b, err := ResolveFileBackup(stateDir, filepath.Join(dir, "out", "x")); err == nil {
		t.Fatalf("path through a symlink out of the backup resolved to %+v", b)
	}
	// The symlink itself is still a backup entry.
	if b, err := ResolveFileBackup(stateDir, filepath.Join(dir, "out")); err != nil || b.Target != filepath.Join(target, "out") {
		t.Fatalf("out = %+v (%v)", b, err)
	}
}

func TestParseBackupSlot(t *testing.T) {
	base := time.Date(2026, 1, 2, 3, 4, 5, 600, time.UTC)
	stamp := base.Format(testSlotLayout)
	for name, want := range map[string]struct {
		at  time.Time
		seq int
		ok  bool
	}{
		stamp:                      {base, 0, true},
		stamp + "-1":               {base, 1, true},
		stamp + "-10":              {base, 10, true},
		"20260102T030405Z":         {base.Truncate(time.Second), 0, true},
		"20260102T030405Z-3":       {base.Truncate(time.Second), 3, true},
		stamp + "-x":               {time.Time{}, 0, false},
		stamp + "-+2":              {time.Time{}, 0, false},
		"not-a-slot":               {time.Time{}, 0, false},
		"20260102T030405Z-0":       {time.Time{}, 0, false},
		"20260102T030405Z-":        {time.Time{}, 0, false},
		"20260102T030405.000000Z-": {time.Time{}, 0, false},
	} {
		at, seq, ok := parseBackupSlot(name)
		if ok != want.ok || seq != want.seq || !at.Equal(want.at) {
			t.Errorf("parseBackupSlot(%q) = %v %d %v, want %v %d %v", name, at, seq, ok, want.at, want.seq, want.ok)
		}
	}
}

func TestFileBackups_OrderBySlotSuffixAndTime(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", ".zshrc")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	stamp := at.Format(testSlotLayout)
	// Slots written out of order; -10 is the newest, then -2, -1, none.
	for _, suffix := range []string{"-2", "", "-10", "-1"} {
		p := filepath.Join(exec.BackupDir(stateDir), stamp+suffix, strings.TrimPrefix(target, "/"))
		writeTestFile(t, p, "slot"+suffix)
	}
	groups, err := ListFileBackups(stateDir, target)
	if err != nil || len(groups) != 1 {
		t.Fatalf("groups = %+v (%v)", groups, err)
	}
	var got []string
	for _, b := range groups[0].Backups {
		rel, _ := filepath.Rel(exec.BackupDir(stateDir), b.Path)
		got = append(got, strings.SplitN(rel, string(filepath.Separator), 2)[0])
	}
	want := []string{stamp + "-10", stamp + "-2", stamp + "-1", stamp}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", got, want)
	}
	b, err := ResolveFileBackup(stateDir, target)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(b.Path); string(data) != "slot-10" {
		t.Fatalf("restore by target picked %s (%q), want the -10 slot", b.Path, data)
	}
	res, err := PruneFileBackups(stateDir, FileBackupPruneOptions{Keep: 2, Now: at.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	var removed []string
	for _, r := range res.Removed {
		rel, _ := filepath.Rel(exec.BackupDir(stateDir), r.Path)
		removed = append(removed, strings.SplitN(rel, string(filepath.Separator), 2)[0])
	}
	if strings.Join(removed, ",") != stamp+"-1,"+stamp {
		t.Fatalf("pruned %v, want the -1 and unsuffixed slots", removed)
	}
}

func TestFileBackups_MixedStampFormatsSortChronologically(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", ".zshrc")
	// By name "...000000Z" sorts after "...000000.5..." but is older.
	slots := []string{"20251231T235959.900000000Z", "20260101T000000Z", "20260101T000000.500000000Z", "20260101T000000Z-1"}
	for _, slot := range slots {
		writeTestFile(t, filepath.Join(exec.BackupDir(stateDir), slot, strings.TrimPrefix(target, "/")), slot)
	}
	groups, err := ListFileBackups(stateDir, target)
	if err != nil || len(groups) != 1 {
		t.Fatalf("groups = %+v (%v)", groups, err)
	}
	var got []string
	for _, b := range groups[0].Backups {
		data, _ := os.ReadFile(b.Path)
		got = append(got, string(data))
	}
	want := []string{"20260101T000000.500000000Z", "20260101T000000Z-1", "20260101T000000Z", "20251231T235959.900000000Z"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func TestRestoreFileBackup_PreservesModeMtimeAndXattrs(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", ".netrc")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	bpath := makeBackup(t, stateDir, target, "machine x", at, true)
	if err := unix.Lsetxattr(bpath, "user.pourover.test", []byte("v1"), 0); err != nil {
		if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EPERM) {
			t.Skipf("xattrs unsupported on temp filesystem: %v", err)
		}
		t.Fatal(err)
	}
	mtime := time.Date(2019, 5, 6, 7, 8, 9, 0, time.UTC)
	if err := os.Chmod(bpath, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(bpath, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	b, err := ResolveFileBackup(stateDir, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreFileBackup(stateDir, b, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode() != 0o640 || !info.ModTime().Equal(mtime) {
		t.Fatalf("restored mode %v mtime %v, want 0640 %v", info.Mode(), info.ModTime(), mtime)
	}
	buf := make([]byte, 16)
	n, err := unix.Lgetxattr(target, "user.pourover.test", buf)
	if err != nil || string(buf[:n]) != "v1" {
		t.Fatalf("restored xattr = %q (%v)", buf[:n], err)
	}
}

func TestRestoreFileBackup_ReadOnlyDirectoryKeepsExactMode(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", ".config", "ro")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dir := makeDirBackup(t, stateDir, at.Format(testSlotLayout), target, at)
	writeTestFile(t, filepath.Join(dir, "sub", "f"), "v1")
	mtime := time.Date(2018, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, p := range []string{filepath.Join(dir, "sub"), dir} {
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o500); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { // let t.TempDir clean up
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o755)
			}
			return nil
		})
	})
	writeTestFile(t, filepath.Join(target, "live"), "live")

	b, err := ResolveFileBackup(stateDir, target)
	if err != nil {
		t.Fatal(err)
	}
	res, err := RestoreFileBackup(stateDir, b, at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{target, filepath.Join(target, "sub")} {
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o500 || !info.ModTime().Equal(mtime) {
			t.Fatalf("%s mode %v mtime %v, want 0500 %v", p, info.Mode().Perm(), info.ModTime(), mtime)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(target, "sub", "f")); string(got) != "v1" {
		t.Fatalf("restored f = %q", got)
	}
	// Restoring the live backup replaces the read-only tree and cleans up.
	b2, err := ResolveFileBackup(stateDir, res.LiveBackup)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreFileBackup(stateDir, b2, at.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(target, "live")); string(got) != "live" {
		t.Fatalf("second restore live = %q", got)
	}
	ents, _ := os.ReadDir(filepath.Dir(target))
	for _, e := range ents {
		if strings.Contains(e.Name(), "pourover-restore") {
			t.Fatalf("leftover stage dir %s", e.Name())
		}
	}
	// Prune can remove the read-only backups too.
	if _, err := PruneFileBackups(stateDir, FileBackupPruneOptions{Keep: 1, Now: at.Add(3 * time.Hour)}); err != nil {
		t.Fatalf("prune read-only backup: %v", err)
	}
}

func TestRestoreFileBackup_DoubleFailureKeepsPreviousCopy(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", ".config", "app")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dir := makeDirBackup(t, stateDir, at.Format(testSlotLayout), target, at)
	writeTestFile(t, filepath.Join(dir, "a"), "backup")
	writeTestFile(t, filepath.Join(target, "b"), "live")

	orig := swapRename
	t.Cleanup(func() { swapRename = orig })
	var old string
	swapRename = func(from, to string) error {
		switch {
		case filepath.Base(from) == "item":
			return errors.New("injected install failure")
		case filepath.Base(from) == "old":
			return errors.New("injected move-back failure")
		}
		if filepath.Base(to) == "old" {
			old = to
		}
		return orig(from, to)
	}
	b, err := ResolveFileBackup(stateDir, target)
	if err != nil {
		t.Fatal(err)
	}
	_, err = RestoreFileBackup(stateDir, b, at.Add(time.Hour))
	if err == nil || old == "" || !strings.Contains(err.Error(), old) {
		t.Fatalf("err = %v, want it to name %s", err, old)
	}
	if got, err := os.ReadFile(filepath.Join(old, "b")); err != nil || string(got) != "live" {
		t.Fatalf("previous copy at %s: %q (%v)", old, got, err)
	}
}
