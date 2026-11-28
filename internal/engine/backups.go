package engine

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chasebank87/PourOver/internal/exec"
	"github.com/chasebank87/PourOver/internal/paths"
)

// File backups live under exec.BackupDir(stateDir) as
// <slot>/<absolute target path without the leading slash>, where <slot> is
// the backup's UTC time (plus "-N" when the slot was taken). An index of
// (target, backup path) pairs in backups/files-index.jsonl says which path in
// a slot is the backup itself; slots written before the index (or by code
// that does not record into it) are read by treating every file and symlink
// in them as its own backup.

// FileBackupRecord is one stored backup of a live path.
type FileBackupRecord struct {
	Target    string    `json:"target"`     // original absolute path
	Path      string    `json:"path"`       // backup location
	CreatedAt time.Time `json:"created_at"` // when the backup was made
	Size      int64     `json:"size"`       // bytes (total of regular files for a directory)
	Dir       bool      `json:"dir,omitempty"`

	// slotSeq is the slot's "-N" suffix (0 for none): it orders backups
	// taken in the same instant.
	slotSeq int
	// realDirs are parent directories of Target, outermost first, that were
	// real directories (not symlinks) when the backup was made. Restore
	// refuses to write through any of them that is now a symlink.
	realDirs []string
	// resolvedParent is filepath.EvalSymlinks(filepath.Dir(Target)) when the
	// backup was made ("" for backups recorded before it was kept, or when
	// the parent could not be resolved). Restore refuses when the parent now
	// resolves somewhere else.
	resolvedParent string
}

// FileBackupGroup is every backup of one target, newest first.
type FileBackupGroup struct {
	Target  string             `json:"target"`
	Backups []FileBackupRecord `json:"backups"`
}

// fileBackupIndexEntry is one line of the backups index.
type fileBackupIndexEntry struct {
	Target    string    `json:"target"`
	Path      string    `json:"path"` // relative to exec.BackupDir
	CreatedAt time.Time `json:"created_at"`
	// RealParents are the parent directories of Target below $HOME,
	// outermost first, that were real directories when the backup was
	// recorded (it stops at the first that was not). Absent in older lines.
	RealParents []string `json:"real_parents,omitempty"`
	// ResolvedParent is the target's parent directory with every symlink
	// resolved, when the backup was recorded. Absent in older lines.
	ResolvedParent string `json:"resolved_parent,omitempty"`
}

// fileBackupIndexPath is stateDir/backups/files-index.jsonl.
func fileBackupIndexPath(stateDir string) string {
	return filepath.Join(filepath.Dir(exec.BackupDir(stateDir)), "files-index.jsonl")
}

// backupSlotLayouts are the slot directory name formats (UTC).
var backupSlotLayouts = []string{"20060102T150405.000000000Z", "20060102T150405Z"}

// parseBackupSlot parses a slot name: a stamp in one of backupSlotLayouts,
// optionally followed by "-N" (N >= 1) when an earlier slot with the same
// stamp was taken. seq is N, or 0 without a suffix.
func parseBackupSlot(name string) (at time.Time, seq int, ok bool) {
	stamp := name
	if i := strings.LastIndex(name, "-"); i > 0 {
		if n, err := strconv.Atoi(name[i+1:]); err == nil && n > 0 && name[i+1] != '+' {
			stamp, seq = name[:i], n
		}
	}
	for _, layout := range backupSlotLayouts {
		if t, err := time.Parse(layout, stamp); err == nil {
			return t, seq, true
		}
	}
	return time.Time{}, 0, false
}

// RecordFileBackup adds b to the backups index so ListFileBackups knows the
// exact backed-up path (a directory backup is one entry, not one per file).
func RecordFileBackup(stateDir string, b exec.FileBackup, at time.Time) error {
	if stateDir == "" || b.Path == "" {
		return nil
	}
	rel, err := filepath.Rel(exec.BackupDir(stateDir), b.Path)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("backup %s is outside %s", paths.DisplayHome(b.Path), paths.DisplayHome(exec.BackupDir(stateDir)))
	}
	entry := fileBackupIndexEntry{Target: b.Target, Path: rel, CreatedAt: at.UTC(), RealParents: realParentDirs(b.Target)}
	if r, err := filepath.EvalSymlinks(filepath.Dir(filepath.Clean(b.Target))); err == nil {
		entry.ResolvedParent = r
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	idx := fileBackupIndexPath(stateDir)
	if err := os.MkdirAll(filepath.Dir(idx), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(idx, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(line, '\n'))
	return errors.Join(werr, f.Close())
}

// realParentDirs lists target's parent directories strictly below $HOME,
// outermost first, while they are real directories: it stops at the first
// one that is a symlink, missing or not a directory. Targets outside $HOME
// get none.
func realParentDirs(target string) []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	home = filepath.Clean(home)
	parent := filepath.Dir(filepath.Clean(target))
	if !within(parent, home) {
		return nil
	}
	rel, err := filepath.Rel(home, parent)
	if err != nil {
		return nil
	}
	var out []string
	cur := home
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil || !info.IsDir() {
			break
		}
		out = append(out, cur)
	}
	return out
}

func readFileBackupIndex(stateDir string) (map[string]fileBackupIndexEntry, error) {
	f, err := os.Open(fileBackupIndexPath(stateDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	out := map[string]fileBackupIndexEntry{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var e fileBackupIndexEntry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil || e.Path == "" || e.Target == "" {
			continue // skip torn or corrupt lines
		}
		out[filepath.Clean(e.Path)] = e
	}
	return out, sc.Err()
}

func writeFileBackupIndex(stateDir string, entries []fileBackupIndexEntry) error {
	var buf bytes.Buffer
	for _, e := range entries {
		line, err := json.Marshal(e)
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	idx := fileBackupIndexPath(stateDir)
	if buf.Len() == 0 {
		if err := os.Remove(idx); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(idx), ".files-index-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), idx)
}

// listFileBackupRecords returns every stored backup (unsorted).
func listFileBackupRecords(stateDir string) ([]FileBackupRecord, error) {
	root := exec.BackupDir(stateDir)
	index, err := readFileBackupIndex(stateDir)
	if err != nil {
		return nil, fmt.Errorf("read backups index: %w", err)
	}
	slots, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("list backups: %w", err)
	}
	var out []FileBackupRecord
	for _, slot := range slots {
		if !slot.IsDir() {
			continue
		}
		slotTime, slotSeq, slotOK := parseBackupSlot(slot.Name())
		slotDir := filepath.Join(root, slot.Name())
		err := filepath.WalkDir(slotDir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable entry: skip it
			}
			if p == slotDir {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			entry, indexed := index[rel]
			if !indexed && d.IsDir() {
				return nil // intermediate dir of some backup
			}
			rec := FileBackupRecord{Path: p, Dir: d.IsDir(), slotSeq: slotSeq}
			if indexed {
				rec.Target = entry.Target
				rec.CreatedAt = entry.CreatedAt
				rec.realDirs = entry.RealParents
				rec.resolvedParent = entry.ResolvedParent
			} else {
				inSlot, _ := filepath.Rel(slotDir, p)
				rec.Target = targetFromSlotPath(inSlot)
			}
			if slotOK {
				rec.CreatedAt = slotTime
			} else if rec.CreatedAt.IsZero() {
				if info, err := d.Info(); err == nil {
					rec.CreatedAt = info.ModTime().UTC()
				}
			}
			rec.Size = treeSize(p)
			out = append(out, rec)
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// targetFromSlotPath maps a path inside a slot back to the original target.
func targetFromSlotPath(inSlot string) string {
	if inSlot == "_root" {
		return string(filepath.Separator)
	}
	return string(filepath.Separator) + inSlot
}

func treeSize(p string) int64 {
	info, err := os.Lstat(p)
	if err != nil {
		return 0
	}
	if !info.IsDir() {
		return info.Size()
	}
	var n int64
	_ = filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// ListFileBackups returns stored file backups grouped by original target.
// Each group is newest first, and groups are ordered by their newest backup
// (most recent first). A non-empty target limits the result to that path and
// paths under it ("~/" is expanded).
func ListFileBackups(stateDir, target string) ([]FileBackupGroup, error) {
	recs, err := listFileBackupRecords(stateDir)
	if err != nil {
		return nil, err
	}
	filter := ""
	if target != "" {
		filter, err = cleanTargetPath(target)
		if err != nil {
			return nil, err
		}
	}
	byTarget := map[string][]FileBackupRecord{}
	for _, r := range recs {
		if filter != "" && r.Target != filter && !strings.HasPrefix(r.Target, strings.TrimSuffix(filter, "/")+"/") {
			continue
		}
		byTarget[r.Target] = append(byTarget[r.Target], r)
	}
	groups := make([]FileBackupGroup, 0, len(byTarget))
	for t, rs := range byTarget {
		sortBackupsNewestFirst(rs)
		groups = append(groups, FileBackupGroup{Target: t, Backups: rs})
	}
	sort.Slice(groups, func(i, j int) bool {
		a, b := groups[i].Backups[0].CreatedAt, groups[j].Backups[0].CreatedAt
		if !a.Equal(b) {
			return a.After(b)
		}
		return groups[i].Target < groups[j].Target
	})
	return groups, nil
}

// sortBackupsNewestFirst orders backups by time, then by slot suffix (a
// "-10" slot was taken after a "-2" slot with the same stamp), then by path
// so the order is stable. Listing, prune and restore by target all use it.
func sortBackupsNewestFirst(rs []FileBackupRecord) {
	sort.SliceStable(rs, func(i, j int) bool {
		if !rs[i].CreatedAt.Equal(rs[j].CreatedAt) {
			return rs[i].CreatedAt.After(rs[j].CreatedAt)
		}
		if rs[i].slotSeq != rs[j].slotSeq {
			return rs[i].slotSeq > rs[j].slotSeq
		}
		return rs[i].Path > rs[j].Path
	})
}

// cleanTargetPath expands "~", makes p absolute and cleans it.
func cleanTargetPath(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		exp, err := expandUnmanageTarget(p)
		if err != nil {
			return "", err
		}
		p = exp
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

// ResolveFileBackup picks the backup named by selector: a backup path (or a
// path inside a directory backup), or an original target, which selects that
// target's newest backup.
func ResolveFileBackup(stateDir, selector string) (FileBackupRecord, error) {
	if strings.TrimSpace(selector) == "" {
		return FileBackupRecord{}, fmt.Errorf("backup path or target required")
	}
	p, err := cleanTargetPath(selector)
	if err != nil {
		return FileBackupRecord{}, err
	}
	recs, err := listFileBackupRecords(stateDir)
	if err != nil {
		return FileBackupRecord{}, err
	}
	root := exec.BackupDir(stateDir)
	// The selected entry itself is never followed: it may be a symlink that
	// was backed up as a symlink. Only its parent directories are resolved.
	resolved := evalParent(p)
	if within(p, root) || within(resolved, evalOrSelf(root)) {
		for _, r := range recs {
			if samePath(r.Path, p) {
				return r, nil
			}
		}
		for _, r := range recs {
			if !r.Dir {
				continue
			}
			dir := evalOrSelf(r.Path)
			if !within(resolved, dir) {
				continue
			}
			rel, err := filepath.Rel(dir, resolved)
			if err != nil {
				continue
			}
			// rel has no symlinks before its last element (its parents are
			// resolved), so it is both where the entry sits in the backup
			// and where it goes under the target.
			entry := filepath.Join(r.Path, rel)
			info, err := os.Lstat(entry)
			if err != nil {
				continue
			}
			// r.Target and every directory between it and the entry were
			// real directories when the backup was made (a directory
			// backup holds them as directories).
			realDirs := append(append([]string(nil), r.realDirs...), r.Target)
			cur := r.Target
			relDir := filepath.Dir(rel)
			if relDir != "." {
				for _, part := range strings.Split(relDir, string(filepath.Separator)) {
					cur = filepath.Join(cur, part)
					realDirs = append(realDirs, cur)
				}
			}
			// The same real directories sat under the recorded resolved
			// parent of r.Target.
			resolvedParent := ""
			if r.resolvedParent != "" {
				resolvedParent = filepath.Join(r.resolvedParent, filepath.Base(r.Target), relDir)
			}
			return FileBackupRecord{
				Target:         filepath.Join(r.Target, rel),
				Path:           entry,
				CreatedAt:      r.CreatedAt,
				Size:           treeSize(entry),
				Dir:            info.IsDir(),
				slotSeq:        r.slotSeq,
				realDirs:       realDirs,
				resolvedParent: resolvedParent,
			}, nil
		}
		return FileBackupRecord{}, fmt.Errorf("%s is not a stored backup (see pourover backups list)", selector)
	}
	var match []FileBackupRecord
	for _, r := range recs {
		if r.Target == p {
			match = append(match, r)
		}
	}
	if len(match) == 0 {
		return FileBackupRecord{}, fmt.Errorf("no backups of %s (see pourover backups list)", paths.DisplayHome(p))
	}
	sortBackupsNewestFirst(match)
	return match[0], nil
}

func within(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../")
}

// samePath compares a and b with their parent dirs resolved; the last
// element is not followed (a backup may itself be a symlink).
func samePath(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b) || evalParent(a) == evalParent(b)
}

func evalParent(p string) string {
	if r, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		return filepath.Join(r, filepath.Base(p))
	}
	return filepath.Clean(p)
}

func evalOrSelf(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	// Resolve the parent when p itself is missing or a symlink.
	if r, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		return filepath.Join(r, filepath.Base(p))
	}
	return filepath.Clean(p)
}

// FileRestorePreview describes what restoring a backup would do.
type FileRestorePreview struct {
	Backup FileBackupRecord
	// LiveExists is true when something is at Backup.Target now.
	LiveExists bool
	// LiveDiffers is true when the live path exists and is not identical to
	// the backup: restore backs it up first.
	LiveDiffers bool
}

// PreviewFileRestore compares b with its live target. It fails, so nothing
// is restored, when b holds a file type restore cannot recreate (a socket or
// device) or when a parent directory of the target that was a real directory
// at backup time is now a symlink (restoring would write through it).
func PreviewFileRestore(b FileBackupRecord) (FileRestorePreview, error) {
	pv := FileRestorePreview{Backup: b}
	if _, err := os.Lstat(b.Path); err != nil {
		return pv, fmt.Errorf("backup %s: %w", paths.DisplayHome(b.Path), err)
	}
	if err := exec.CopyTreeSupported(b.Path); err != nil {
		return pv, fmt.Errorf("cannot restore %s: %w; restore it manually", paths.DisplayHome(b.Target), err)
	}
	if err := checkRestoreParents(b); err != nil {
		return pv, err
	}
	if _, err := os.Lstat(b.Target); err != nil {
		if os.IsNotExist(err) {
			return pv, nil
		}
		return pv, err
	}
	pv.LiveExists = true
	same, err := sameTree(b.Target, b.Path)
	if err != nil {
		return pv, err
	}
	pv.LiveDiffers = !same
	return pv, nil
}

// checkRestoreParents fails when restoring b would write through a parent
// directory that leads somewhere other than it did at backup time:
//   - one of b.realDirs (outermost first) is now a symlink (a missing one
//     ends this part: nothing below it exists, and restore creates it as a
//     real directory);
//   - b.Target's parent now resolves to a different directory than the one
//     recorded at backup time;
//   - for backups recorded without the resolved parent, a target outside
//     $HOME has a parent component that is a symlink to anywhere but its
//     standard macOS location (/tmp, /var and /etc lead to /private/...).
func checkRestoreParents(b FileBackupRecord) error {
	for _, d := range b.realDirs {
		info, err := os.Lstat(d)
		if os.IsNotExist(err) {
			break
		}
		if err != nil {
			return fmt.Errorf("restore %s: %w", paths.DisplayHome(b.Target), err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("restore %s: %s is now a symlink; restore manually or move it aside", paths.DisplayHome(b.Target), paths.DisplayHome(d))
		}
	}
	if b.resolvedParent != "" {
		return checkResolvedParent(b)
	}
	return checkLegacyParentSymlinks(b)
}

// checkResolvedParent compares where b.Target's parent resolves now with
// b.resolvedParent. Missing trailing directories (restore creates them) are
// resolved through their nearest existing ancestor.
func checkResolvedParent(b FileBackupRecord) error {
	parent := filepath.Dir(filepath.Clean(b.Target))
	dir, tail := parent, ""
	for {
		_, err := os.Lstat(dir)
		if err == nil {
			break
		}
		if !os.IsNotExist(err) || dir == filepath.Dir(dir) {
			return fmt.Errorf("restore %s: %w", paths.DisplayHome(b.Target), err)
		}
		tail = filepath.Join(filepath.Base(dir), tail)
		dir = filepath.Dir(dir)
	}
	r, err := filepath.EvalSymlinks(dir)
	if err != nil {
		// It exists but does not resolve (a dangling or looping symlink).
		return fmt.Errorf("restore %s: %s does not resolve (%v); restore manually", paths.DisplayHome(b.Target), paths.DisplayHome(dir), err)
	}
	if now := filepath.Join(r, tail); now != filepath.Clean(b.resolvedParent) {
		return fmt.Errorf("restore %s: %s now resolves to %s (was %s); restore manually", paths.DisplayHome(b.Target), paths.DisplayHome(parent), paths.DisplayHome(now), paths.DisplayHome(b.resolvedParent))
	}
	return nil
}

// systemSymlinks are the standard macOS top-level symlinks and where they
// lead.
var systemSymlinks = map[string]string{"/tmp": "/private/tmp", "/var": "/private/var", "/etc": "/private/etc"}

// systemLocation is where p is expected to resolve when only the standard
// macOS symlinks (systemSymlinks) are followed.
func systemLocation(p string) string {
	for link, dest := range systemSymlinks {
		if p == link {
			return dest
		}
		if rest, ok := strings.CutPrefix(p, link+"/"); ok {
			return filepath.Join(dest, rest)
		}
	}
	return p
}

// checkLegacyParentSymlinks is the parent check for backups recorded without
// a resolved parent. Below $HOME, b.realDirs (from the index) decide; a
// target outside $HOME fails when one of its existing parent components is
// a symlink that resolves anywhere but its systemLocation. Resolved paths
// are compared, so /tmp, /var and /etc never trip it.
func checkLegacyParentSymlinks(b FileBackupRecord) error {
	target := filepath.Clean(b.Target)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if h := filepath.Clean(home); target == h || within(target, h) {
			return nil
		}
	}
	parent := filepath.Dir(target)
	cur := string(filepath.Separator)
	for _, part := range strings.Split(strings.TrimPrefix(parent, cur), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if os.IsNotExist(err) {
			return nil // restore creates the rest as real directories
		}
		if err != nil {
			return fmt.Errorf("restore %s: %w", paths.DisplayHome(b.Target), err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		r, err := filepath.EvalSymlinks(cur)
		if err != nil {
			return fmt.Errorf("restore %s: %s does not resolve (%v); restore manually", paths.DisplayHome(b.Target), paths.DisplayHome(cur), err)
		}
		if want := systemLocation(cur); r != want {
			return fmt.Errorf("restore %s: %s is a symlink to %s; restore manually or move it aside", paths.DisplayHome(b.Target), paths.DisplayHome(cur), paths.DisplayHome(r))
		}
	}
	return nil
}

// FileRestoreResult reports a backup restore.
type FileRestoreResult struct {
	Backup FileBackupRecord
	// Unchanged is true when the live path already matched the backup.
	Unchanged bool
	// LiveBackup is where the replaced live path was backed up ("" when
	// there was nothing to back up).
	LiveBackup string
}

// RestoreFileBackup copies backup b back to its original location. The copy
// is staged next to the target first; only then is a live path that differs
// from b backed up (and recorded like any other backup) and replaced, so
// nothing is overwritten without a copy and a backup that cannot be copied
// leaves the live path and the backups untouched. b itself is kept, so it can
// be restored again. Callers hold the run lock.
func RestoreFileBackup(stateDir string, b FileBackupRecord, now time.Time) (FileRestoreResult, error) {
	res := FileRestoreResult{Backup: b}
	if stateDir == "" {
		return res, fmt.Errorf("restore backup: state directory required")
	}
	pv, err := PreviewFileRestore(b)
	if err != nil {
		return res, err
	}
	if pv.LiveExists && !pv.LiveDiffers {
		res.Unchanged = true
		return res, nil
	}
	shown := paths.DisplayHome(b.Target)
	// fail wraps a restore error; once the live path has been backed up the
	// message says where that copy is, since the backup list now has it.
	fail := func(format string, args ...any) error {
		err := fmt.Errorf("restore %s: "+format, append([]any{shown}, args...)...)
		if res.LiveBackup != "" {
			err = fmt.Errorf("%w (the previous %s was backed up to %s first)", err, shown, paths.DisplayHome(res.LiveBackup))
		}
		return err
	}
	parent := filepath.Dir(b.Target)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return res, fail("%w", err)
	}
	stage, err := os.MkdirTemp(parent, "."+filepath.Base(b.Target)+".pourover-restore-")
	if err != nil {
		return res, fail("%w", err)
	}
	keepStage := false
	defer func() {
		if !keepStage {
			_ = removeTree(stage)
		}
	}()
	item := filepath.Join(stage, "item")
	if err := exec.CopyTree(b.Path, item); err != nil {
		return res, fail("copy backup: %w", err)
	}
	// Moving a directory to another parent needs write permission on it
	// (its ".." entry changes), so a read-only directory is made writable
	// for the rename and gets its exact mode and times back afterwards.
	itemInfo, err := os.Lstat(item)
	if err != nil {
		return res, fail("%w", err)
	}
	readOnlyDir := itemInfo.IsDir() && itemInfo.Mode().Perm()&0o700 != 0o700
	if readOnlyDir {
		if err := os.Chmod(item, itemInfo.Mode().Perm()|0o700); err != nil {
			return res, fail("%w", err)
		}
	}
	// The backup copy is ready: only now is the live path backed up.
	if pv.LiveExists {
		dest, err := exec.BackupCopy(stateDir, b.Target, now)
		if err != nil {
			return res, fmt.Errorf("back up current %s: %w", shown, err)
		}
		res.LiveBackup = dest
		if err := RecordFileBackup(stateDir, exec.FileBackup{Target: b.Target, Path: dest}, now); err != nil {
			return res, fail("record backup: %w", err)
		}
	}
	restored, err := swapIntoPlace(item, b.Target, filepath.Join(stage, "old"))
	if err != nil {
		// When the live copy could not be moved back, the stage dir holds
		// the only copy of it that the error message points at.
		keepStage = !restored
		return res, fail("%w", err)
	}
	if itemInfo.IsDir() {
		// The exact mode, and the mtime in case the rename touched it.
		if err := os.Chmod(b.Target, itemInfo.Mode()&(os.ModePerm|os.ModeSetuid|os.ModeSetgid|os.ModeSticky)); err != nil {
			return res, fail("set mode: %w", err)
		}
		if err := os.Chtimes(b.Target, time.Time{}, itemInfo.ModTime()); err != nil {
			return res, fail("set times: %w", err)
		}
	}
	return res, nil
}

// swapIntoPlace renames item onto target. A file or symlink replaces a file
// or symlink in one rename; when either side is a directory the live path is
// first moved to old (and moved back if the second rename fails). restored
// is false only when the live path was moved to old and could not be moved
// back, so old must be kept.
func swapIntoPlace(item, target, old string) (restored bool, err error) {
	itemInfo, err := os.Lstat(item)
	if err != nil {
		return true, err
	}
	liveInfo, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return true, swapRename(item, target)
	}
	if err != nil {
		return true, err
	}
	if !itemInfo.IsDir() && !liveInfo.IsDir() {
		return true, swapRename(item, target)
	}
	// A read-only live directory needs owner write to be moved to another
	// parent; its mode is put back if it stays.
	liveMode := liveInfo.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
	unlocked := liveInfo.IsDir() && liveMode&0o700 != 0o700
	if unlocked {
		if err := os.Chmod(target, liveMode|0o700); err != nil {
			return true, err
		}
	}
	if err := swapRename(target, old); err != nil {
		if unlocked {
			_ = os.Chmod(target, liveMode)
		}
		return true, err
	}
	if err := swapRename(item, target); err != nil {
		if rerr := swapRename(old, target); rerr != nil {
			return false, fmt.Errorf("%w (the previous copy is at %s: %v)", err, paths.DisplayHome(old), rerr)
		}
		if unlocked {
			_ = os.Chmod(target, liveMode)
		}
		return true, err
	}
	// The restore is in place; the old copy lives in the caller's stage dir,
	// which is removed anyway, so a failed cleanup is not a failed restore.
	_ = removeTree(old)
	return true, nil
}

// swapRename is os.Rename; a variable so tests can make it fail.
var swapRename = os.Rename

// removeTree is os.RemoveAll that also removes read-only directories inside
// p (backups keep exact modes, so a backed-up tree can have them): when the
// first attempt fails, directories under p are made writable and it is tried
// again. Symlinks are not followed.
func removeTree(p string) error {
	err := os.RemoveAll(p)
	if err == nil {
		return nil
	}
	_ = filepath.WalkDir(p, func(path string, d fs.DirEntry, werr error) error {
		if werr == nil && d.IsDir() {
			if info, ierr := d.Info(); ierr == nil && info.Mode().Perm()&0o700 != 0o700 {
				_ = os.Chmod(path, info.Mode().Perm()|0o700)
			}
		}
		return nil
	})
	return os.RemoveAll(p)
}

// sameTree reports whether a and b hold the same tree: same types, file
// bytes, symlink targets and directory entries, and for every entry the same
// extended attributes and (except symlinks, whose own mode and time restore
// cannot always set) the same exact mode and modification time.
func sameTree(a, b string) (bool, error) {
	ia, err := os.Lstat(a)
	if err != nil {
		return false, err
	}
	ib, err := os.Lstat(b)
	if err != nil {
		return false, err
	}
	if ia.Mode().Type() != ib.Mode().Type() {
		return false, nil
	}
	if ia.Mode()&os.ModeSymlink == 0 {
		const exact = os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky
		if ia.Mode()&exact != ib.Mode()&exact || !ia.ModTime().Equal(ib.ModTime()) {
			return false, nil
		}
	}
	if !exec.SameXattrs(a, b) {
		return false, nil
	}
	switch {
	case ia.Mode()&os.ModeSymlink != 0:
		la, err := os.Readlink(a)
		if err != nil {
			return false, err
		}
		lb, err := os.Readlink(b)
		if err != nil {
			return false, err
		}
		return la == lb, nil
	case ia.IsDir():
		ea, err := os.ReadDir(a)
		if err != nil {
			return false, err
		}
		eb, err := os.ReadDir(b)
		if err != nil {
			return false, err
		}
		if len(ea) != len(eb) {
			return false, nil
		}
		for i := range ea {
			if ea[i].Name() != eb[i].Name() {
				return false, nil
			}
			same, err := sameTree(filepath.Join(a, ea[i].Name()), filepath.Join(b, eb[i].Name()))
			if err != nil || !same {
				return same, err
			}
		}
		return true, nil
	case ia.Mode().IsRegular():
		if ia.Size() != ib.Size() {
			return false, nil
		}
		da, err := os.ReadFile(a)
		if err != nil {
			return false, err
		}
		db, err := os.ReadFile(b)
		if err != nil {
			return false, err
		}
		return bytes.Equal(da, db), nil
	case ia.Mode()&os.ModeNamedPipe != 0:
		return true, nil // a FIFO holds no data
	default:
		return false, nil
	}
}

// FileBackupPruneOptions selects backups for PruneFileBackups. A backup is
// removed when it is not among its target's Keep newest and (when OlderThan
// is set) is older than OlderThan.
type FileBackupPruneOptions struct {
	// Keep is how many of each target's newest backups are always kept
	// (values below 1 mean 1: the newest backup of a target is never pruned).
	Keep int
	// OlderThan limits removal to backups older than this; 0 removes any
	// backup beyond Keep.
	OlderThan time.Duration
	Now       time.Time // zero → time.Now
	DryRun    bool      // report what would be removed, remove nothing
}

// FileBackupPruneResult lists the removed (or, for a dry run, removable) backups.
type FileBackupPruneResult struct {
	Removed []FileBackupRecord
	Bytes   int64 // total size of Removed
}

// PruneFileBackups removes old file backups (see FileBackupPruneOptions),
// then drops empty slot directories and stale index lines. Callers hold the
// run lock unless DryRun.
func PruneFileBackups(stateDir string, opts FileBackupPruneOptions) (FileBackupPruneResult, error) {
	var res FileBackupPruneResult
	keep := opts.Keep
	if keep < 1 {
		keep = 1
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	groups, err := ListFileBackups(stateDir, "")
	if err != nil {
		return res, err
	}
	var victims []FileBackupRecord
	for _, g := range groups {
		for i, b := range g.Backups {
			if i < keep {
				continue
			}
			if opts.OlderThan > 0 && now.Sub(b.CreatedAt) <= opts.OlderThan {
				continue
			}
			victims = append(victims, b)
		}
	}
	if opts.DryRun {
		for _, v := range victims {
			res.Bytes += v.Size
		}
		res.Removed = victims
		return res, nil
	}
	root := exec.BackupDir(stateDir)
	var errs []error
	for _, v := range victims {
		if err := removeTree(v.Path); err != nil {
			errs = append(errs, fmt.Errorf("remove backup %s: %w", paths.DisplayHome(v.Path), err))
			continue
		}
		removeEmptyParents(filepath.Dir(v.Path), root)
		res.Removed = append(res.Removed, v)
		res.Bytes += v.Size
	}
	if len(res.Removed) > 0 {
		if err := compactFileBackupIndex(stateDir); err != nil {
			errs = append(errs, fmt.Errorf("update backups index: %w", err))
		}
	}
	return res, errors.Join(errs...)
}

// removeEmptyParents removes dir and its parents while they are empty,
// stopping at (and keeping) root.
func removeEmptyParents(dir, root string) {
	for within(dir, root) {
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// compactFileBackupIndex drops index lines whose backup no longer exists.
func compactFileBackupIndex(stateDir string) error {
	index, err := readFileBackupIndex(stateDir)
	if err != nil || index == nil {
		return err
	}
	root := exec.BackupDir(stateDir)
	kept := make([]fileBackupIndexEntry, 0, len(index))
	for rel, e := range index {
		if _, err := os.Lstat(filepath.Join(root, rel)); err == nil {
			kept = append(kept, e)
		}
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].Path < kept[j].Path })
	return writeFileBackupIndex(stateDir, kept)
}
