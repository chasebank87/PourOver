package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/exec"
	"github.com/chasebank87/PourOver/internal/paths"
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
	// Messages show $HOME as ~ (TMPDIR may sit under $HOME).
	if err == nil || old == "" || !strings.Contains(err.Error(), paths.DisplayHome(old)) {
		t.Fatalf("err = %v, want it to name %s", err, paths.DisplayHome(old))
	}
	if got, err := os.ReadFile(filepath.Join(old, "b")); err != nil || string(got) != "live" {
		t.Fatalf("previous copy at %s: %q (%v)", old, got, err)
	}
}

// backupCount is how many backups are stored in all.
func storedBackupCount(t *testing.T, stateDir string) int {
	t.Helper()
	groups, err := ListFileBackups(stateDir, "")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, g := range groups {
		n += len(g.Backups)
	}
	return n
}

func assertNoRestoreStage(t *testing.T, dir string) {
	t.Helper()
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.Contains(e.Name(), "pourover-restore") {
			t.Fatalf("leftover stage dir %s in %s", e.Name(), dir)
		}
	}
}

func TestRestoreFileBackup_StagingFailureLeavesLiveAndBackupsUntouched(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads unreadable files")
	}
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", ".config", "app")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dir := makeDirBackup(t, stateDir, at.Format(testSlotLayout), target, at)
	unreadable := filepath.Join(dir, "secret")
	writeTestFile(t, unreadable, "backup")
	if err := os.Chmod(unreadable, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o644) })
	writeTestFile(t, filepath.Join(target, "b"), "live")

	b, err := ResolveFileBackup(stateDir, target)
	if err != nil {
		t.Fatal(err)
	}
	res, err := RestoreFileBackup(stateDir, b, at.Add(time.Hour))
	if err == nil {
		t.Fatal("restore of an uncopyable backup succeeded")
	}
	if res.LiveBackup != "" || storedBackupCount(t, stateDir) != 1 {
		t.Fatalf("live was backed up before staging succeeded: %+v (%d backups)", res, storedBackupCount(t, stateDir))
	}
	if got, _ := os.ReadFile(filepath.Join(target, "b")); string(got) != "live" {
		t.Fatalf("live b = %q", got)
	}
	assertNoRestoreStage(t, filepath.Dir(target))
}

func TestRestoreFileBackup_FIFO(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", "pipe")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	bpath := filepath.Join(exec.BackupDir(stateDir), at.Format(testSlotLayout), strings.TrimPrefix(target, "/"))
	if err := os.MkdirAll(filepath.Dir(bpath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(bpath, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	if err := os.Chmod(bpath, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := RecordFileBackup(stateDir, exec.FileBackup{Target: target, Path: bpath}, at); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, target, "live")

	b, err := ResolveFileBackup(stateDir, target)
	if err != nil {
		t.Fatal(err)
	}
	res, err := RestoreFileBackup(stateDir, b, at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(target)
	if err != nil || info.Mode().Type() != os.ModeNamedPipe || info.Mode().Perm() != 0o640 {
		t.Fatalf("restored %v (%v), want a 0640 FIFO", info, err)
	}
	if got, _ := os.ReadFile(res.LiveBackup); string(got) != "live" {
		t.Fatalf("live backup = %q", got)
	}
	if res, err := RestoreFileBackup(stateDir, b, at.Add(2*time.Hour)); err != nil || !res.Unchanged {
		t.Fatalf("second restore = %+v (%v), want unchanged", res, err)
	}
}

func TestRestoreFileBackup_SocketFailsBeforeTouchingAnything(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", ".app")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dir := makeDirBackup(t, stateDir, at.Format(testSlotLayout), target, at)
	// Bind by a relative name: the full path is too long for sun_path.
	t.Chdir(dir)
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Skipf("socket: %v", err)
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrUnix{Name: "sock"}); err != nil {
		t.Skipf("bind: %v", err)
	}
	writeTestFile(t, filepath.Join(target, "b"), "live")

	b, err := ResolveFileBackup(stateDir, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PreviewFileRestore(b); err == nil || !strings.Contains(err.Error(), "unsupported file type") {
		t.Fatalf("preview err = %v, want unsupported file type", err)
	}
	if _, err := RestoreFileBackup(stateDir, b, at.Add(time.Hour)); err == nil || !strings.Contains(err.Error(), "unsupported file type") {
		t.Fatalf("restore err = %v, want unsupported file type", err)
	}
	if got, _ := os.ReadFile(filepath.Join(target, "b")); string(got) != "live" {
		t.Fatalf("live b = %q", got)
	}
	if n := storedBackupCount(t, stateDir); n != 1 {
		t.Fatalf("%d backups, want 1 (no backup of the live dir)", n)
	}
	assertNoRestoreStage(t, filepath.Dir(target))
}

func TestRestoreFileBackup_RefusesNestedEntryThroughParentNowSymlink(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(home, "dir")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dir := makeDirBackup(t, stateDir, at.Format(testSlotLayout), target, at)
	if err := os.Symlink("somewhere", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	// ~/dir is now a symlink to ~/other, which has a regular file "link".
	other := filepath.Join(home, "other")
	writeTestFile(t, filepath.Join(other, "link"), "keep")
	if err := os.Symlink(other, target); err != nil {
		t.Fatal(err)
	}

	b, err := ResolveFileBackup(stateDir, filepath.Join(dir, "link"))
	if err != nil || b.Target != filepath.Join(target, "link") {
		t.Fatalf("resolve = %+v (%v)", b, err)
	}
	if _, err := PreviewFileRestore(b); err == nil || !strings.Contains(err.Error(), "~/dir is now a symlink") {
		t.Fatalf("preview err = %v, want ~/dir is now a symlink", err)
	}
	if _, err := RestoreFileBackup(stateDir, b, at.Add(time.Hour)); err == nil || !strings.Contains(err.Error(), "restore manually or move it aside") {
		t.Fatalf("restore err = %v, want refusal", err)
	}
	info, err := os.Lstat(filepath.Join(other, "link"))
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("other/link = %v (%v), want the regular file", info, err)
	}
	if got, _ := os.ReadFile(filepath.Join(other, "link")); string(got) != "keep" {
		t.Fatalf("other/link = %q", got)
	}
	if ents, _ := os.ReadDir(other); len(ents) != 1 {
		t.Fatalf("other dir gained entries: %v", ents)
	}
	if n := storedBackupCount(t, stateDir); n != 1 {
		t.Fatalf("%d backups, want 1", n)
	}
}

func TestRestoreFileBackup_RefusesWhenRecordedRealParentIsNowSymlink(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(home, ".config", "app", "rc")
	writeTestFile(t, target, "live at backup time")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	makeBackup(t, stateDir, target, "backup", at, true) // records ~/.config, ~/.config/app

	// ~/.config is replaced by a symlink to a tree with the same layout.
	elsewhere := filepath.Join(root, "elsewhere")
	writeTestFile(t, filepath.Join(elsewhere, "app", "rc"), "keep")
	if err := os.RemoveAll(filepath.Join(home, ".config")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(home, ".config")); err != nil {
		t.Fatal(err)
	}
	b, err := ResolveFileBackup(stateDir, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreFileBackup(stateDir, b, at.Add(time.Hour)); err == nil || !strings.Contains(err.Error(), "~/.config is now a symlink") {
		t.Fatalf("restore err = %v, want ~/.config is now a symlink", err)
	}
	if got, _ := os.ReadFile(filepath.Join(elsewhere, "app", "rc")); string(got) != "keep" {
		t.Fatalf("elsewhere rc = %q", got)
	}
	if n := storedBackupCount(t, stateDir); n != 1 {
		t.Fatalf("%d backups, want 1", n)
	}
}

func TestPreviewFileRestore_MetadataOnlyDifferencesNeedRestore(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", ".rc")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	bpath := makeBackup(t, stateDir, target, "same", at, true)
	mtime := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(bpath, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	b, err := ResolveFileBackup(stateDir, target)
	if err != nil {
		t.Fatal(err)
	}
	differs := func() bool {
		t.Helper()
		pv, err := PreviewFileRestore(b)
		if err != nil || !pv.LiveExists {
			t.Fatalf("preview = %+v (%v)", pv, err)
		}
		return pv.LiveDiffers
	}
	reset := func() { // live = exact copy of the backup
		t.Helper()
		_ = os.Remove(target)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := exec.CopyTree(bpath, target); err != nil {
			t.Fatal(err)
		}
	}

	reset()
	if differs() {
		t.Fatal("exact copy differs")
	}
	// mtime only: restore puts the backup's mtime back.
	if err := os.Chtimes(target, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if !differs() {
		t.Fatal("mtime-only difference reported as matching")
	}
	if res, err := RestoreFileBackup(stateDir, b, at.Add(time.Hour)); err != nil || res.Unchanged {
		t.Fatalf("restore = %+v (%v)", res, err)
	}
	if info, _ := os.Lstat(target); !info.ModTime().Equal(mtime) || differs() {
		t.Fatalf("after restore mtime %v, want %v", info.ModTime(), mtime)
	}
	// mode only.
	reset()
	if err := os.Chmod(target, 0o600); err != nil {
		t.Fatal(err)
	}
	if !differs() {
		t.Fatal("mode-only difference reported as matching")
	}
	// xattrs only.
	reset()
	if err := unix.Lsetxattr(target, "user.pourover.test", []byte("x"), 0); err != nil {
		if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EPERM) {
			t.Skipf("xattrs unsupported on temp filesystem: %v", err)
		}
		t.Fatal(err)
	}
	if !differs() {
		t.Fatal("xattr-only difference reported as matching")
	}
	if _, err := RestoreFileBackup(stateDir, b, at.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if differs() {
		t.Fatal("xattr difference survived restore")
	}
}

// dropResolvedParents rewrites the backups index the way older versions
// wrote it: without resolved_parent (and, when realParents is false, without
// real_parents).
func dropResolvedParents(t *testing.T, stateDir string, realParents bool) {
	t.Helper()
	index, err := readFileBackupIndex(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	var entries []fileBackupIndexEntry
	for _, e := range index {
		e.ResolvedParent = ""
		if !realParents {
			e.RealParents = nil
		}
		entries = append(entries, e)
	}
	if err := writeFileBackupIndex(stateDir, entries); err != nil {
		t.Fatal(err)
	}
}

// redirectParentOutsideHome backs up root/abs/dir/rc (outside $HOME, which
// is root/home), then replaces root/abs/dir with a symlink to root/redirect
// holding its own rc. It returns the target and the redirected directory.
func redirectParentOutsideHome(t *testing.T, root, stateDir string, at time.Time) (string, string) {
	t.Helper()
	t.Setenv("HOME", filepath.Join(root, "home"))
	target := filepath.Join(root, "abs", "dir", "rc")
	writeTestFile(t, target, "live at backup time")
	makeBackup(t, stateDir, target, "backup", at, true)
	redirect := filepath.Join(root, "redirect")
	writeTestFile(t, filepath.Join(redirect, "rc"), "keep")
	if err := os.RemoveAll(filepath.Dir(target)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(redirect, filepath.Dir(target)); err != nil {
		t.Fatal(err)
	}
	return target, redirect
}

func assertRedirectUntouched(t *testing.T, stateDir, redirect string) {
	t.Helper()
	if got, _ := os.ReadFile(filepath.Join(redirect, "rc")); string(got) != "keep" {
		t.Fatalf("redirected rc = %q, restore wrote through the symlink", got)
	}
	if ents, _ := os.ReadDir(redirect); len(ents) != 1 {
		t.Fatalf("redirected dir gained entries: %v", ents)
	}
	if n := storedBackupCount(t, stateDir); n != 1 {
		t.Fatalf("%d backups, want 1", n)
	}
}

func TestRestoreFileBackup_RefusesParentNowSymlinkOutsideHome(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	target, redirect := redirectParentOutsideHome(t, root, stateDir, at)

	b, err := ResolveFileBackup(stateDir, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PreviewFileRestore(b); err == nil || !strings.Contains(err.Error(), "now resolves to") {
		t.Fatalf("preview err = %v, want now resolves to", err)
	}
	_, err = RestoreFileBackup(stateDir, b, at.Add(time.Hour))
	if err == nil || !strings.Contains(err.Error(), filepath.Dir(target)+" now resolves to") || !strings.Contains(err.Error(), "restore manually") {
		t.Fatalf("restore err = %v, want refusal naming %s", err, filepath.Dir(target))
	}
	assertRedirectUntouched(t, stateDir, redirect)
}

func TestRestoreFileBackup_LegacyIndexRefusesParentNowSymlinkOutsideHome(t *testing.T) {
	for _, realParents := range []bool{true, false} {
		root := t.TempDir()
		stateDir := filepath.Join(root, "state")
		at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		target, redirect := redirectParentOutsideHome(t, root, stateDir, at)
		dropResolvedParents(t, stateDir, realParents)

		b, err := ResolveFileBackup(stateDir, target)
		if err != nil {
			t.Fatal(err)
		}
		_, err = RestoreFileBackup(stateDir, b, at.Add(time.Hour))
		if err == nil || !strings.Contains(err.Error(), filepath.Dir(target)+" is a symlink to") {
			t.Fatalf("restore err = %v, want refusal naming %s", err, filepath.Dir(target))
		}
		assertRedirectUntouched(t, stateDir, redirect)
	}
}

// t.TempDir is under /var (a symlink to /private/var) on macOS: a legacy
// backup outside $HOME must still restore through it.
func TestRestoreFileBackup_LegacyIndexOutsideHomeAllowsSystemSymlinks(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "abs", "dir", "rc")
	writeTestFile(t, target, "live")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	makeBackup(t, stateDir, target, "backup", at, true)
	dropResolvedParents(t, stateDir, false)
	writeTestFile(t, target, "changed")

	b, err := ResolveFileBackup(stateDir, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreFileBackup(stateDir, b, at.Add(time.Hour)); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "backup" {
		t.Fatalf("restored = %q", got)
	}
	if got := systemLocation("/tmp/x"); got != "/private/tmp/x" {
		t.Fatalf("systemLocation(/tmp/x) = %q", got)
	}
}

func TestRestoreFileBackup_NestedEntryRefusesRedirectedAncestorOutsideHome(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "abs", "app")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dir := makeDirBackup(t, stateDir, at.Format(testSlotLayout), target, at)
	writeTestFile(t, filepath.Join(dir, "sub", "f"), "backup")
	// root/abs becomes a symlink to a tree with the same layout.
	redirect := filepath.Join(root, "redirect")
	writeTestFile(t, filepath.Join(redirect, "app", "sub", "f"), "keep")
	if err := os.RemoveAll(filepath.Join(root, "abs")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(redirect, filepath.Join(root, "abs")); err != nil {
		t.Fatal(err)
	}

	b, err := ResolveFileBackup(stateDir, filepath.Join(dir, "sub", "f"))
	if err != nil || b.Target != filepath.Join(target, "sub", "f") {
		t.Fatalf("resolve = %+v (%v)", b, err)
	}
	if _, err := RestoreFileBackup(stateDir, b, at.Add(time.Hour)); err == nil || !strings.Contains(err.Error(), "now resolves to") {
		t.Fatalf("restore err = %v, want refusal", err)
	}
	if got, _ := os.ReadFile(filepath.Join(redirect, "app", "sub", "f")); string(got) != "keep" {
		t.Fatalf("redirected f = %q", got)
	}
}

// Parent directories removed since the backup are recreated: they resolve
// through their nearest existing ancestor, which has not moved.
func TestRestoreFileBackup_RecreatesMissingParentsOutsideHome(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "abs", "a", "b", "rc")
	writeTestFile(t, target, "live")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	makeBackup(t, stateDir, target, "backup", at, true)
	if err := os.RemoveAll(filepath.Join(root, "abs", "a")); err != nil {
		t.Fatal(err)
	}
	b, err := ResolveFileBackup(stateDir, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreFileBackup(stateDir, b, at.Add(time.Hour)); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "backup" {
		t.Fatalf("restored = %q", got)
	}
}

func TestRestoreFileBackup_SwapFailureNamesRecoveryBackup(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(home, ".config", "app")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dir := makeDirBackup(t, stateDir, at.Format(testSlotLayout), target, at)
	writeTestFile(t, filepath.Join(dir, "a"), "backup")
	writeTestFile(t, filepath.Join(target, "b"), "live")

	orig := swapRename
	t.Cleanup(func() { swapRename = orig })
	swapRename = func(from, to string) error {
		if filepath.Base(from) == "item" {
			return errors.New("injected install failure")
		}
		return orig(from, to)
	}
	b, err := ResolveFileBackup(stateDir, target)
	if err != nil {
		t.Fatal(err)
	}
	res, err := RestoreFileBackup(stateDir, b, at.Add(time.Hour))
	if err == nil || res.LiveBackup == "" {
		t.Fatalf("restore = %+v (%v), want a failure after the live backup", res, err)
	}
	want := "~/.config/app was backed up to " + paths.DisplayHome(res.LiveBackup) + " first"
	if !strings.HasPrefix(err.Error(), "restore ~/.config/app: ") || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to contain %q", err, want)
	}
	if got, _ := os.ReadFile(filepath.Join(res.LiveBackup, "b")); string(got) != "live" {
		t.Fatalf("recovery backup b = %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(target, "b")); string(got) != "live" {
		t.Fatalf("live b = %q", got)
	}
}
