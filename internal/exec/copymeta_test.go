package exec

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/paths"
	"golang.org/x/sys/unix"
)

// setTestXattr sets a user xattr on p, skipping the test when the temp
// filesystem does not support them.
func setTestXattr(t *testing.T, p, name, value string) {
	t.Helper()
	if err := unix.Lsetxattr(p, name, []byte(value), 0); err != nil {
		if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.EOPNOTSUPP) {
			t.Skipf("xattrs unsupported on temp filesystem: %v", err)
		}
		t.Fatal(err)
	}
}

func getTestXattr(t *testing.T, p, name string) string {
	t.Helper()
	buf := make([]byte, 256)
	n, err := unix.Lgetxattr(p, name, buf)
	if err != nil {
		t.Fatalf("getxattr %s %s: %v", p, name, err)
	}
	return string(buf[:n])
}

func TestCopyTree_PreservesModeMtimeAndXattrs(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	file := filepath.Join(src, "ro", "file")
	writeFileMode(t, file, "data\n", 0o644)
	setTestXattr(t, file, "user.pourover.test", "file-value")
	setTestXattr(t, src, "user.pourover.test", "dir-value")
	mtime := time.Date(2020, 3, 4, 5, 6, 7, 0, time.UTC)
	if err := os.Chmod(file, 0o440); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{file, filepath.Join(src, "ro"), src} {
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(src, "ro"), 0o550); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(src, 0o751); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(filepath.Join(src, "ro"), 0o755)
		_ = os.Chmod(filepath.Join(root, "dst", "ro"), 0o755)
	})

	dst := filepath.Join(root, "dst")
	if err := CopyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]os.FileMode{".": 0o751, "ro": 0o550, "ro/file": 0o440} {
		info, err := os.Lstat(filepath.Join(dst, rel))
		if err != nil {
			t.Fatal(err)
		}
		if got := exactMode(info.Mode()); got != want {
			t.Errorf("%s mode = %v, want %v", rel, got, want)
		}
		if !info.ModTime().Equal(mtime) {
			t.Errorf("%s mtime = %v, want %v", rel, info.ModTime(), mtime)
		}
	}
	if got := getTestXattr(t, filepath.Join(dst, "ro", "file"), "user.pourover.test"); got != "file-value" {
		t.Errorf("file xattr = %q", got)
	}
	if got := getTestXattr(t, dst, "user.pourover.test"); got != "dir-value" {
		t.Errorf("dir xattr = %q", got)
	}
}

func TestBackupCopy_PreservesMtime(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "home", ".zshrc")
	writeFileMode(t, target, "x\n", 0o600)
	mtime := time.Date(2021, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(target, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	dest, err := BackupCopy(stateDir, target, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(dest)
	if err != nil || !info.ModTime().Equal(mtime) || info.Mode().Perm() != 0o600 {
		t.Fatalf("backup = %v (%v), want mtime %v mode 0600", info, err, mtime)
	}
}

func TestCopyTree_RecreatesFIFOWithMode(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	if err := os.Mkdir(src, 0o755); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(src, "pipe")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	if err := os.Chmod(fifo, 0o640); err != nil {
		t.Fatal(err)
	}
	mtime := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(fifo, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	if err := CopyTreeSupported(src); err != nil {
		t.Fatalf("CopyTreeSupported(fifo dir) = %v", err)
	}
	dst := filepath.Join(root, "dst")
	if err := CopyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(filepath.Join(dst, "pipe"))
	if err != nil || info.Mode().Type() != os.ModeNamedPipe || info.Mode().Perm() != 0o640 || !info.ModTime().Equal(mtime) {
		t.Fatalf("copied fifo = %v (%v)", info, err)
	}
}

func TestCopyTreeSupported_RejectsSocket(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir) // bind by a short relative name (sun_path is small)
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Skipf("socket: %v", err)
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrUnix{Name: "sock"}); err != nil {
		t.Skipf("bind: %v", err)
	}
	err = CopyTreeSupported(dir)
	if err == nil || !strings.Contains(err.Error(), paths.DisplayHome(filepath.Join(dir, "sock"))) || !strings.Contains(err.Error(), "unsupported file type") {
		t.Fatalf("CopyTreeSupported(socket dir) = %v", err)
	}
	if err := CopyTree(filepath.Join(dir, "sock"), filepath.Join(dir, "copy")); err == nil {
		t.Fatal("CopyTree copied a socket")
	}
}

func TestSameXattrs(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	writeFileMode(t, a, "x", 0o644)
	writeFileMode(t, b, "x", 0o644)
	if !SameXattrs(a, b) {
		t.Fatal("no xattrs: want same")
	}
	setTestXattr(t, a, "user.pourover.test", "1")
	if SameXattrs(a, b) {
		t.Fatal("xattr only on a: want different")
	}
	setTestXattr(t, b, "user.pourover.test", "2")
	if SameXattrs(a, b) {
		t.Fatal("different values: want different")
	}
	setTestXattr(t, b, "user.pourover.test", "1")
	if !SameXattrs(a, b) {
		t.Fatal("same xattrs: want same")
	}
}

func TestCopyTreeSupported_ShowsHomeAsTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "d")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Skipf("socket: %v", err)
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrUnix{Name: "sock"}); err != nil {
		t.Skipf("bind: %v", err)
	}
	err = CopyTreeSupported(dir)
	if err == nil || !strings.HasPrefix(err.Error(), "~/d/sock: unsupported file type") {
		t.Fatalf("CopyTreeSupported = %v, want it to start with ~/d/sock", err)
	}
}
