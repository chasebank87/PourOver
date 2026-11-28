package exec

import (
	"bytes"
	"os"

	"golang.org/x/sys/unix"
)

// CopyTree copies src to dst (which must not exist) the way backups are
// made: regular files byte for byte, directories recursively, symlinks
// recreated (not followed), each with its exact mode (permission, setuid,
// setgid and sticky bits), modification time and extended attributes.
// Extended attributes that cannot be copied (for example when dst's
// filesystem does not support them) are skipped, not reported.
func CopyTree(src, dst string) error {
	return copyTree(src, dst)
}

// exactMode is the part of an os.FileMode that os.Chmod can set.
func exactMode(m os.FileMode) os.FileMode {
	return m & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
}

// copyXattrs copies src's extended attributes to dst without following a
// symlink at either path. It is best effort: any attribute that cannot be
// listed, read or written is skipped.
func copyXattrs(src, dst string) {
	size, err := unix.Llistxattr(src, nil)
	if err != nil || size <= 0 {
		return
	}
	buf := make([]byte, size)
	size, err = unix.Llistxattr(src, buf)
	if err != nil || size <= 0 {
		return
	}
	for _, name := range bytes.Split(buf[:size], []byte{0}) {
		if len(name) == 0 {
			continue
		}
		attr := string(name)
		n, err := unix.Lgetxattr(src, attr, nil)
		if err != nil || n < 0 {
			continue
		}
		val := make([]byte, n)
		if n > 0 {
			n, err = unix.Lgetxattr(src, attr, val)
			if err != nil || n < 0 {
				continue
			}
			val = val[:n]
		}
		_ = unix.Lsetxattr(dst, attr, val, 0)
	}
}

// copyTimes sets dst's access and modification times to src's without
// following a symlink at either path.
func copyTimes(src, dst string) error {
	var st unix.Stat_t
	if err := unix.Lstat(src, &st); err != nil {
		return err
	}
	return unix.UtimesNanoAt(unix.AT_FDCWD, dst, []unix.Timespec{st.Atim, st.Mtim}, unix.AT_SYMLINK_NOFOLLOW)
}

// finishCopy gives dst src's extended attributes, mode and times, in an
// order that works for read-only results: attributes while dst is still
// writable, then the mode, then the times (a later chmod does not touch
// them). A symlink keeps its own mode.
func finishCopy(src, dst string, info os.FileInfo) error {
	copyXattrs(src, dst)
	if info.Mode()&os.ModeSymlink != 0 {
		_ = copyTimes(src, dst) // not every filesystem sets symlink times
		return nil
	}
	if err := os.Chmod(dst, exactMode(info.Mode())); err != nil {
		return err
	}
	return copyTimes(src, dst)
}
