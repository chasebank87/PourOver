package exec

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/chasebank87/PourOver/internal/paths"
	"golang.org/x/sys/unix"
)

// CopyTree copies src to dst (which must not exist) the way backups are
// made: regular files byte for byte, directories recursively, symlinks and
// FIFOs recreated (not followed or read), each with its exact mode
// (permission, setuid, setgid and sticky bits), modification time and
// extended attributes. Extended attributes that cannot be copied (for
// example when dst's filesystem does not support them) are skipped, not
// reported. Sockets and devices are an error (see CopyTreeSupported).
func CopyTree(src, dst string) error {
	return copyTree(src, dst)
}

// CopyTreeSupported reports, without copying anything, whether CopyTree can
// copy src: nil when every entry in it is a regular file, directory, symlink
// or FIFO, otherwise an error naming the first entry that is not (a socket
// or device). A backup that fails this check cannot be restored by
// pourover backups restore.
func CopyTreeSupported(src string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !copyableType(info.Mode()) {
			return unsupportedTypeError(p, info)
		}
		return nil
	})
}

func copyableType(m os.FileMode) bool {
	return m.IsRegular() || m.IsDir() || m&(os.ModeSymlink|os.ModeNamedPipe) != 0
}

func unsupportedTypeError(p string, info os.FileInfo) error {
	return fmt.Errorf("%s: unsupported file type %s (only regular files, directories, symlinks and FIFOs can be copied)", paths.DisplayHome(p), info.Mode().Type())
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

// ignoredXattrs are set by the system, not by the file's owner, so they
// cannot be restored and are left out of SameXattrs.
var ignoredXattrs = map[string]bool{"com.apple.provenance": true}

// SameXattrs reports whether a and b (not followed when symlinks) carry the
// same extended attributes with the same values. Attributes that cannot be
// listed or read count as absent, as in CopyTree.
func SameXattrs(a, b string) bool {
	xa, xb := readXattrs(a), readXattrs(b)
	if len(xa) != len(xb) {
		return false
	}
	for name, va := range xa {
		vb, ok := xb[name]
		if !ok || !bytes.Equal(va, vb) {
			return false
		}
	}
	return true
}

// readXattrs returns p's extended attributes (best effort, see copyXattrs),
// leaving out ignoredXattrs.
func readXattrs(p string) map[string][]byte {
	out := map[string][]byte{}
	size, err := unix.Llistxattr(p, nil)
	if err != nil || size <= 0 {
		return out
	}
	buf := make([]byte, size)
	size, err = unix.Llistxattr(p, buf)
	if err != nil || size <= 0 {
		return out
	}
	for _, name := range bytes.Split(buf[:size], []byte{0}) {
		attr := string(name)
		if attr == "" || ignoredXattrs[attr] {
			continue
		}
		n, err := unix.Lgetxattr(p, attr, nil)
		if err != nil || n < 0 {
			continue
		}
		val := make([]byte, n)
		if n > 0 {
			n, err = unix.Lgetxattr(p, attr, val)
			if err != nil || n < 0 {
				continue
			}
			val = val[:n]
		}
		out[attr] = val
	}
	return out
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
