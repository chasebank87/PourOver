package generation

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// FileStatusKind describes a generation file entry vs the live path.
type FileStatusKind string

const (
	FileStatusMissing FileStatusKind = "missing"
	FileStatusSame    FileStatusKind = "same"
	FileStatusDiffer  FileStatusKind = "differ"
	FileStatusBlocked FileStatusKind = "blocked" // unexpected target type (e.g. directory)
	// FileStatusModeDrift means the live bytes match the blob but the
	// permission bits differ from the entry mode.
	FileStatusModeDrift FileStatusKind = "mode_drift"
)

// FileStatus is the discovered state of one generation file entry.
type FileStatus struct {
	Entry      FileEntry
	TargetPath string
	Kind       FileStatusKind
	// LiveHash is the SHA-256 of the live regular file, when one was read.
	LiveHash string
	// LiveMode is the permission bits of the live regular file, when one exists.
	LiveMode os.FileMode
}

// DiscoverOptions locates the PourOver config and state directories so legacy
// symlinks into them can be told apart from a user's own symlinked dirs.
type DiscoverOptions struct {
	ConfigDir string
	StateDir  string
}

// DiscoverFiles compares each generation file blob hash to the live target.
// A symlink at the target itself is Differ so apply replaces it with a regular
// file. A symlinked ancestor directory is Differ only when it is a legacy
// PourOver link (it resolves into the config dir or state/generation dirs,
// see PourOverRoots); other symlinked ancestors are followed and the file
// behind them is compared normally. Same bytes with different permission bits
// is ModeDrift.
//
// opts is optional; without it only the default config/state dirs count as
// PourOver roots.
func DiscoverFiles(entries []FileEntry, opts ...DiscoverOptions) ([]FileStatus, error) {
	var o DiscoverOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	roots := PourOverRoots(o.ConfigDir, o.StateDir)
	out := make([]FileStatus, 0, len(entries))
	for i, e := range entries {
		st, err := inspectFile(e, roots)
		if err != nil {
			return nil, fmt.Errorf("generation files[%d] %s: %w", i+1, e.Target, err)
		}
		out = append(out, st)
	}
	return out, nil
}

func inspectFile(e FileEntry, roots []string) (FileStatus, error) {
	targetPath := filepath.Clean(e.Target)
	st := FileStatus{Entry: e, TargetPath: targetPath}

	legacyAncestor := func() (bool, error) {
		links, err := LegacySymlinkAncestors(targetPath, roots)
		return len(links) > 0, err
	}

	info, err := os.Lstat(targetPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return FileStatus{}, err
		}
		// A legacy directory link may hide the path; apply still has to
		// materialize the real directory.
		through, err := legacyAncestor()
		if err != nil {
			return FileStatus{}, err
		}
		st.Kind = FileStatusMissing
		if through {
			st.Kind = FileStatusDiffer
		}
		return st, nil
	}
	if info.IsDir() {
		st.Kind = FileStatusBlocked
		return st, nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		st.Kind = FileStatusDiffer
		return st, nil
	}
	if !info.Mode().IsRegular() {
		// FIFO, socket or device: never read it (a FIFO would block), and
		// treat it like a directory: replaced only under file_replace=backup.
		st.Kind = FileStatusBlocked
		return st, nil
	}
	// Nested path under a legacy directory symlink (e.g. ~/.config/nvim ->
	// ~/.pourover/config/nvim): the bytes match the blob, but the path is
	// still the live config tree.
	if through, err := legacyAncestor(); err != nil {
		return FileStatus{}, err
	} else if through {
		st.Kind = FileStatusDiffer
		return st, nil
	}
	gotHash, err := HashFile(targetPath)
	if err != nil {
		return FileStatus{}, err
	}
	st.LiveHash = gotHash
	st.LiveMode = info.Mode().Perm()
	if gotHash != e.Hash {
		st.Kind = FileStatusDiffer
		return st, nil
	}
	if want, ok := ParseMode(e.Mode); ok && want != st.LiveMode {
		st.Kind = FileStatusModeDrift
		return st, nil
	}
	st.Kind = FileStatusSame
	return st, nil
}

// ParseMode parses an octal entry mode such as "0644". ok is false for empty
// or malformed values.
func ParseMode(s string) (os.FileMode, bool) {
	if s == "" {
		return 0, false
	}
	m, err := strconv.ParseUint(s, 8, 32)
	if err != nil {
		return 0, false
	}
	return os.FileMode(m).Perm(), true
}
