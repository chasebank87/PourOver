package exec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
	tmpl "github.com/chasebank87/PourOver/internal/template"
)

// FileApplyOptions configures file copy apply with optional backup-on-replace.
type FileApplyOptions struct {
	ConfigDir    string
	StateDir     string // receives backups; without it no implicit backup is possible
	GenerationID string // when set, link/managed/template payloads come from generation blobs
	FileReplace  config.FileReplaceMode
	Now          func() time.Time
	// OnBackup, when set, receives every backup made during the phase (file
	// replace, directory moved aside, legacy link materialized, prune), after
	// the "backed up <target> -> <backup>" progress line.
	OnBackup func(FileBackup)
}

// FileBackup records one target copied or moved into the file backups dir.
type FileBackup struct {
	Target string `json:"target"` // absolute path that was backed up
	Path   string `json:"path"`   // backup location under BackupDir(stateDir)
}

// BackupProgressPrefix starts the progress line reported for each backup:
// "backed up <target> -> <backup path>".
const BackupProgressPrefix = "backed up "

// reportBackup sends the backup progress line and the OnBackup callback.
func (o FileApplyOptions) reportBackup(progress Progress, target, dest string) {
	if progress != nil {
		progress(fmt.Sprintf("%s%s -> %s", BackupProgressPrefix, target, dest))
	}
	if o.OnBackup != nil {
		o.OnBackup(FileBackup{Target: target, Path: dest})
	}
}

// ctxErr is ctx.Err() that tolerates a nil ctx.
func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func (o FileApplyOptions) clock() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// writeOptions builds the per-action write options for a.
func (o FileApplyOptions) writeOptions(a plan.Action, progress Progress) ManagedCopyOptions {
	return ManagedCopyOptions{
		ConfigDir:   o.ConfigDir,
		StateDir:    o.StateDir,
		BackupFirst: actionBackupFirst(a, o.FileReplace),
		ModeOnly:    a.ModeOnly,
		AppliedHash: a.AppliedHash,
		Now:         o.clock(),
		OnBackup: func(target, dest string) {
			o.reportBackup(progress, target, dest)
		},
	}
}

// actionBackupFirst reports whether the existing target must be backed up
// before a's write: file_replace=backup, link_replace, a planned backup, or
// local edits to a managed file (always backed up, whatever the policy).
func actionBackupFirst(a plan.Action, replace config.FileReplaceMode) bool {
	return replace == config.FileReplaceBackup ||
		a.Type == plan.ActionLinkReplace ||
		a.Backup ||
		a.LocalEdits ||
		a.Kind == "backup" // plans saved before Action.Backup existed
}

// ApplyFileLinks runs link_create, link_update, and link_replace actions.
// When GenerationID is set, writes regular files from generation blobs (Value = hash).
// Otherwise copies from ConfigDir sources. Never creates symlinks.
// Existing symlinks at the target are replaced with regular files.
// link_replace / backup mode backs unexpected targets up first.
// Returns absolute paths successfully written. Cancelling ctx stops before the
// next action; the error then wraps ctx.Err().
func ApplyFileLinks(ctx context.Context, p plan.Plan, opts FileApplyOptions, progress Progress) ([]string, error) {
	var written []string
	var errs []error
	for _, a := range p.Actions {
		switch a.Type {
		case plan.ActionLinkCreate, plan.ActionLinkUpdate, plan.ActionLinkReplace:
		default:
			continue
		}
		if err := ctxErr(ctx); err != nil {
			errs = append(errs, err)
			break
		}

		report(progress, a)

		targetPath, err := resolveLinkTarget(a.Name)
		if err != nil {
			reportFailure(progress, err)
			errs = append(errs, err)
			continue
		}

		payload, mode, err := loadFilePayload(a, opts)
		if err != nil {
			reportFailure(progress, err)
			errs = append(errs, err)
			continue
		}

		err = writeManagedPayload(targetPath, payload, mode, opts.writeOptions(a, progress), "link activate")
		payload.close()
		if err != nil {
			reportFailure(progress, err)
			errs = append(errs, err)
			continue
		}
		written = append(written, targetPath)
	}
	return written, errors.Join(errs...)
}

// filePayload is the content one file action writes: either bytes in memory
// or an open generation blob that is streamed into the target's temp file
// (never buffered whole, so blobs of any size apply).
type filePayload struct {
	data []byte
	blob *os.File // when set, streamed and verified against hash
	hash string   // SHA-256 of the content
}

func bytesPayload(data []byte) filePayload {
	return filePayload{data: data, hash: generation.HashBytes(data)}
}

// writeTo writes the content to w. A blob is hashed while copying; a
// mismatch with the expected hash is an error.
func (p filePayload) writeTo(w io.Writer) error {
	if p.blob != nil {
		_, err := generation.CopyVerified(w, p.blob, p.hash)
		return err
	}
	_, err := w.Write(p.data)
	return err
}

func (p filePayload) close() {
	if p.blob != nil {
		_ = p.blob.Close()
	}
}

// loadFilePayload returns a's content and mode. A generation blob is opened
// (and checked to be a regular file) here, before any filesystem change, but
// read only when written; the caller must close the payload.
func loadFilePayload(a plan.Action, opts FileApplyOptions) (filePayload, os.FileMode, error) {
	mode := parseFileMode(a.Kind)
	if opts.GenerationID != "" && a.Value != "" {
		f, err := generation.OpenBlob(opts.StateDir, opts.GenerationID, a.Value)
		if err != nil {
			return filePayload{}, 0, err
		}
		return filePayload{blob: f, hash: a.Value}, mode, nil
	}
	configDir, err := filepath.Abs(opts.ConfigDir)
	if err != nil {
		return filePayload{}, 0, fmt.Errorf("config directory: %w", err)
	}
	sourcePath, err := resolveLinkSource(a.Source, configDir)
	if err != nil {
		return filePayload{}, 0, err
	}
	data, err := os.ReadFile(sourcePath)
	if err != nil {
		return filePayload{}, 0, fmt.Errorf("read source %s: %w", a.Source, err)
	}
	if info, err := os.Stat(sourcePath); err == nil {
		mode = info.Mode().Perm()
	}
	return bytesPayload(data), mode, nil
}

func parseFileMode(kind string) os.FileMode {
	if kind == "" || kind == "backup" {
		return 0o644
	}
	var m uint32
	if _, err := fmt.Sscanf(kind, "%o", &m); err != nil {
		return 0o644
	}
	return os.FileMode(m).Perm()
}

// backupStampLayout names a backup slot: UTC time with nanoseconds, so runs in
// the same second get distinct slots.
const backupStampLayout = "20060102T150405.000000000Z"

// maxBackupSlots bounds the numeric-suffix search for a free backup slot.
const maxBackupSlots = 1000

// BackupDir returns stateDir/backups/files, the root of file backups.
func BackupDir(stateDir string) string {
	return filepath.Join(stateDir, "backups", "files")
}

// BackupAside moves path into a new backup slot and returns the backup path.
// The layout is stateDir/backups/files/<stamp>/<absolute path without the
// leading slash>, so /a_b and /a/b never collide. An existing backup is never
// overwritten: a taken slot gets a numeric suffix (<stamp>-1, <stamp>-2, ...).
// When the state dir is on another filesystem the tree is copied, then removed.
func BackupAside(stateDir, path string, at time.Time) (string, error) {
	dest, err := backupDest(stateDir, path, at)
	if err != nil {
		return "", err
	}
	err = os.Rename(path, dest)
	if err == nil {
		return dest, nil
	}
	if !errors.Is(err, syscall.EXDEV) {
		return "", fmt.Errorf("backup move %s -> %s: %w", path, dest, err)
	}
	if err := copyTree(path, dest); err != nil {
		_ = os.RemoveAll(dest)
		return "", fmt.Errorf("backup copy %s -> %s: %w", path, dest, err)
	}
	if err := os.RemoveAll(path); err != nil {
		return dest, fmt.Errorf("backup remove %s after copy: %w", path, err)
	}
	return dest, nil
}

// BackupCopy copies path into a new backup slot (same layout as BackupAside)
// and leaves path in place, so the caller can replace it with a single rename
// and the target never goes missing. Regular files are always copied, never
// hard-linked, so the backup and the live file never share an inode (an
// in-place write to one cannot change the other); symlinks are recreated,
// not followed.
func BackupCopy(stateDir, path string, at time.Time) (string, error) {
	if _, err := os.Lstat(path); err != nil {
		return "", fmt.Errorf("backup %s: %w", path, err)
	}
	dest, err := backupDest(stateDir, path, at)
	if err != nil {
		return "", err
	}
	if err := copyTree(path, dest); err != nil {
		_ = os.RemoveAll(dest)
		return "", fmt.Errorf("backup copy %s -> %s: %w", path, dest, err)
	}
	return dest, nil
}

// backupDest returns a free backup path for path, creating its parent dirs.
func backupDest(stateDir, path string, at time.Time) (string, error) {
	if strings.TrimSpace(stateDir) == "" {
		return "", fmt.Errorf("backup: state directory required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("backup: %w", err)
	}
	rel := strings.TrimLeft(filepath.Clean(abs), string(filepath.Separator))
	if rel == "" {
		rel = "_root"
	}
	base := BackupDir(stateDir)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", fmt.Errorf("backup: create dir: %w", err)
	}
	stamp := at.UTC().Format(backupStampLayout)
	for n := 0; n < maxBackupSlots; n++ {
		slot := stamp
		if n > 0 {
			slot = fmt.Sprintf("%s-%d", stamp, n)
		}
		ok, err := ensureRealDirs(base, filepath.Join(slot, filepath.Dir(rel)))
		if err != nil {
			return "", fmt.Errorf("backup: create dir: %w", err)
		}
		if !ok {
			continue
		}
		dest := filepath.Join(base, slot, rel)
		if _, err := os.Lstat(dest); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("backup: %w", err)
		}
		return dest, nil
	}
	return "", fmt.Errorf("backup: no free backup slot for %s", path)
}

// ensureRealDirs creates base/rel one component at a time without following
// symlinks (an earlier backup in the same slot may itself be a symlink, which
// must never be written through). ok is false when an existing component is
// not a real directory.
func ensureRealDirs(base, rel string) (bool, error) {
	cur := base
	for _, part := range strings.Split(filepath.Clean(rel), string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err == nil {
			if !info.IsDir() {
				return false, nil
			}
			continue
		}
		if !os.IsNotExist(err) {
			return false, err
		}
		if err := os.Mkdir(cur, 0o700); err != nil && !os.IsExist(err) {
			return false, err
		}
	}
	return true, nil
}

// copyTree copies src to dst (which must not exist), preserving the exact
// mode, modification time and extended attributes of every entry (see
// finishCopy). Symlinks and FIFOs are recreated, not followed or read.
// Sockets and devices are not supported (see CopyTreeSupported).
func copyTree(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		link, err := os.Readlink(src)
		if err != nil {
			return err
		}
		if err := os.Symlink(link, dst); err != nil {
			return err
		}
		return finishCopy(src, dst, info)
	case info.IsDir():
		if err := os.Mkdir(dst, 0o700); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := copyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		// After the entries: writing them changes dst's mtime.
		return finishCopy(src, dst, info)
	case info.Mode().IsRegular():
		return copyRegularFile(src, dst, info)
	case info.Mode()&os.ModeNamedPipe != 0:
		// A FIFO holds no data: recreate it (mode, times and xattrs follow).
		if err := syscall.Mkfifo(dst, 0o600); err != nil {
			return err
		}
		return finishCopy(src, dst, info)
	default:
		return unsupportedTypeError(src, info)
	}
}

func copyRegularFile(src, dst string, info os.FileInfo) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return finishCopy(src, dst, info)
}

func resolveLinkSource(source, configDir string) (string, error) {
	expanded, err := expandHomePath(source)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(expanded) {
		return filepath.Clean(expanded), nil
	}
	return filepath.Clean(filepath.Join(configDir, expanded)), nil
}

func resolveLinkTarget(target string) (string, error) {
	expanded, err := expandHomePath(target)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(expanded) {
		return "", fmt.Errorf("target %q must be absolute or start with ~", target)
	}
	return filepath.Clean(expanded), nil
}

func expandHomePath(path string) (string, error) {
	if path == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return home, nil
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, path[2:]), nil
	}
	return path, nil
}

// ApplyManagedCopies runs managed_copy actions with atomic writes.
// When GenerationID is set, payloads come from generation blobs (Value = hash).
// Otherwise sources are resolved relative to configDir. Targets expand ~.
// When FileReplace is backup, unexpected target types (e.g. directories) are moved aside first.
// Per-file failures are collected so later copies still run.
// Returns absolute paths successfully written. Cancelling ctx stops before the
// next action; the error then wraps ctx.Err().
func ApplyManagedCopies(ctx context.Context, p plan.Plan, opts FileApplyOptions, progress Progress) ([]string, error) {
	var written []string
	var errs []error
	for _, a := range p.Actions {
		if a.Type != plan.ActionManagedCopy {
			continue
		}
		if err := ctxErr(ctx); err != nil {
			errs = append(errs, err)
			break
		}
		report(progress, a)

		targetPath, err := resolveLinkTarget(a.Name)
		if err != nil {
			reportFailure(progress, err)
			errs = append(errs, err)
			continue
		}

		payload, mode, err := loadFilePayload(a, opts)
		if err != nil {
			reportFailure(progress, err)
			errs = append(errs, err)
			continue
		}

		err = writeManagedPayload(targetPath, payload, mode, opts.writeOptions(a, progress), "managed copy")
		payload.close()
		if err != nil {
			reportFailure(progress, err)
			errs = append(errs, err)
			continue
		}
		written = append(written, targetPath)
	}
	return written, errors.Join(errs...)
}

// ManagedCopyOptions controls backup-before-write for unexpected targets.
type ManagedCopyOptions struct {
	// ConfigDir and StateDir locate PourOver's own trees: only symlinked
	// ancestor dirs pointing into them (legacy PourOver links) are replaced by
	// real directories. StateDir also receives backups.
	ConfigDir   string
	StateDir    string
	BackupFirst bool
	// ModeOnly fixes permissions in place when the target already holds the
	// exact bytes; otherwise the write proceeds normally.
	ModeOnly bool
	// AppliedHash is the SHA-256 PourOver last wrote to the target ("" when
	// none is recorded). Right before replacing a live regular file, the file
	// is backed up (when StateDir is set) unless it already holds the new
	// bytes or matches AppliedHash, whatever BackupFirst says.
	AppliedHash string
	Now         time.Time
	// OnBackup, when set, is called with each target and its backup path.
	OnBackup func(target, backup string)
}

func (o ManagedCopyOptions) backedUp(target, dest string) {
	if o.OnBackup != nil {
		o.OnBackup(target, dest)
	}
}

func (o ManagedCopyOptions) roots() []string {
	return generation.PourOverRoots(o.ConfigDir, o.StateDir)
}

// ManagedCopy copies sourcePath to targetPath atomically (temp file + rename).
// Creates parent directories when missing. A symlink at the target is replaced
// by a regular file. Refuses directory targets unless BackupFirst is set
// (moves the directory aside under StateDir, then writes).
func ManagedCopy(sourcePath, targetPath string, opts ...ManagedCopyOptions) error {
	var o ManagedCopyOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}

	data, err := os.ReadFile(sourcePath)
	if err != nil {
		return fmt.Errorf("managed copy %s: read source: %w", targetPath, err)
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(sourcePath); err == nil {
		mode = info.Mode().Perm()
	}
	return writeManagedBytes(targetPath, data, mode, o, "managed copy")
}

// ApplyTemplateWrites runs template_write actions.
// When GenerationID is set, writes the pre-rendered generation blob (Value = hash).
// Otherwise re-renders from ConfigDir sources at apply time; the target then
// inherits the template source's permission bits.
// Soft-fails per file.
// Returns absolute paths successfully written. Cancelling ctx stops before the
// next action; the error then wraps ctx.Err().
func ApplyTemplateWrites(ctx context.Context, p plan.Plan, opts FileApplyOptions, progress Progress) ([]string, error) {
	var written []string
	var errs []error
	for _, a := range p.Actions {
		if a.Type != plan.ActionTemplateWrite {
			continue
		}
		if err := ctxErr(ctx); err != nil {
			errs = append(errs, err)
			break
		}
		report(progress, a)

		targetPath, err := resolveLinkTarget(a.Name)
		if err != nil {
			reportFailure(progress, err)
			errs = append(errs, err)
			continue
		}

		var payload filePayload
		var mode os.FileMode = 0o644
		if opts.GenerationID != "" && a.Value != "" {
			payload, mode, err = loadFilePayload(a, opts)
			if err != nil {
				reportFailure(progress, err)
				errs = append(errs, err)
				continue
			}
		} else {
			configDir, err := filepath.Abs(opts.ConfigDir)
			if err != nil {
				reportFailure(progress, err)
				errs = append(errs, err)
				continue
			}
			sourcePath, err := resolveLinkSource(a.Source, configDir)
			if err != nil {
				reportFailure(progress, err)
				errs = append(errs, err)
				continue
			}
			tctx, err := tmpl.DefaultContext()
			if err != nil {
				reportFailure(progress, err)
				errs = append(errs, err)
				continue
			}
			src, err := os.ReadFile(sourcePath)
			if err != nil {
				err = fmt.Errorf("template write %s: read source: %w", targetPath, err)
				reportFailure(progress, err)
				errs = append(errs, err)
				continue
			}
			if info, err := os.Stat(sourcePath); err == nil {
				mode = info.Mode().Perm()
			}
			rendered, err := tmpl.Render(string(src), tctx)
			if err != nil {
				err = fmt.Errorf("template write %s: %w", targetPath, err)
				reportFailure(progress, err)
				errs = append(errs, err)
				continue
			}
			payload = bytesPayload([]byte(rendered))
		}

		err = writeManagedPayload(targetPath, payload, mode, opts.writeOptions(a, progress), "template write")
		payload.close()
		if err != nil {
			reportFailure(progress, err)
			errs = append(errs, err)
			continue
		}
		written = append(written, targetPath)
	}
	return written, errors.Join(errs...)
}

// writeManagedBytes writes data to targetPath without a window where the
// target is missing:
//
//  1. legacy PourOver directory links on the path are replaced by real dirs;
//  2. the new content is staged in a temp file in the target's directory
//     (same filesystem, so the final rename is atomic and never EXDEV);
//  3. when BackupFirst is set, the current target is backed up: regular files
//     and symlinks are copied (they stay in place), directories are moved
//     aside because a rename cannot replace a directory with a file. A live
//     regular file is re-checked at this point too: when it holds neither the
//     new bytes nor what PourOver last wrote (o.AppliedHash), it is backed up
//     even without BackupFirst, so edits made after planning are kept;
//  4. the temp file is renamed over the target.
//
// op is used in error messages (e.g. "managed copy" or "template write").
func writeManagedBytes(targetPath string, data []byte, mode os.FileMode, o ManagedCopyOptions, op string) error {
	return writeManagedPayload(targetPath, bytesPayload(data), mode, o, op)
}

// writeManagedPayload is writeManagedBytes for any payload; a generation
// blob is streamed into the temp file and verified before the rename.
func writeManagedPayload(targetPath string, payload filePayload, mode os.FileMode, o ManagedCopyOptions, op string) error {
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	if mode == 0 {
		mode = 0o644
	}
	disp := paths.DisplayHome(targetPath) // error messages show $HOME as ~

	if o.ModeOnly {
		done, err := chmodIfSameHash(targetPath, payload.hash, mode, o)
		if err != nil {
			return fmt.Errorf("%s %s: %w", op, disp, err)
		}
		if done {
			return nil
		}
	}

	// Replace legacy directory-symlink ancestors with real dirs before MkdirAll,
	// otherwise writes would follow ~/.config/nvim -> ~/.pourover/config/nvim
	// (still live). A user's own symlinked dirs are followed and left intact.
	if err := materializeSymlinkAncestors(targetPath, o, op); err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return fmt.Errorf("%s %s: parent dir: %w", op, disp, err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(targetPath), ".pourover-managed-*")
	if err != nil {
		return fmt.Errorf("%s %s: create temp: %w", op, disp, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("%s %s: chmod temp: %w", op, disp, err)
	}
	if err := payload.writeTo(tmp); err != nil {
		_ = tmp.Close()
		if payload.blob != nil && errors.Is(err, generation.ErrHashMismatch) {
			// generation.CopyVerified: the stored blob no longer matches its
			// hash. Name the fix instead of printing two raw hashes.
			return fmt.Errorf("%s: frozen content for %s is damaged (hash mismatch); pick another generation or run pourover build", op, disp)
		}
		return fmt.Errorf("%s %s: write temp: %w", op, disp, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("%s %s: close temp: %w", op, disp, err)
	}

	if info, err := os.Lstat(targetPath); err == nil {
		if err := prepareTarget(targetPath, info, payload.hash, o); err != nil {
			return fmt.Errorf("%s %s: %w", op, disp, err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("%s %s: %w", op, disp, err)
	}

	if err := os.Rename(tmpName, targetPath); err != nil {
		return fmt.Errorf("%s %s: rename: %w", op, disp, err)
	}
	cleanup = false
	return nil
}

// prepareTarget backs up (or refuses) the existing target before the temp file
// is renamed over it. newHash is the SHA-256 of the content about to be written.
func prepareTarget(targetPath string, info os.FileInfo, newHash string, o ManagedCopyOptions) error {
	var (
		dest string
		err  error
	)
	switch {
	case info.IsDir():
		if !o.BackupFirst {
			return errors.New("target is a directory")
		}
		dest, err = BackupAside(o.StateDir, targetPath, o.Now)
	case info.Mode().IsRegular():
		backup := o.BackupFirst
		if !backup && o.StateDir != "" {
			if backup, err = liveNeedsBackup(targetPath, newHash, o.AppliedHash); err != nil {
				return err
			}
		}
		if !backup {
			return nil
		}
		// rename(2) replaces a file (not its destination) in one step.
		dest, err = BackupCopy(o.StateDir, targetPath, o.Now)
	case info.Mode()&os.ModeSymlink != 0:
		if !o.BackupFirst {
			return nil
		}
		dest, err = BackupCopy(o.StateDir, targetPath, o.Now)
	default:
		if !o.BackupFirst {
			return nil
		}
		dest, err = BackupAside(o.StateDir, targetPath, o.Now)
	}
	if err != nil {
		return err
	}
	o.backedUp(targetPath, dest)
	return nil
}

// liveNeedsBackup reports whether the live regular file at path holds content
// PourOver did not write: it differs from newHash and from appliedHash (or no
// applied hash is recorded).
func liveNeedsBackup(path, newHash, appliedHash string) (bool, error) {
	live, err := generation.HashFile(path)
	if err != nil {
		return false, fmt.Errorf("hash live file: %w", err)
	}
	if live == newHash {
		return false, nil
	}
	return appliedHash == "" || live != appliedHash, nil
}

// chmodIfSameHash sets mode on targetPath when it is a regular file whose
// content has SHA-256 hash and is not reached through a legacy PourOver
// directory link. done is false when a full write is needed instead.
func chmodIfSameHash(targetPath, hash string, mode os.FileMode, o ManagedCopyOptions) (bool, error) {
	info, err := os.Lstat(targetPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	links, err := generation.LegacySymlinkAncestors(targetPath, o.roots())
	if err != nil {
		return false, err
	}
	if len(links) > 0 {
		return false, nil
	}
	got, err := generation.HashFile(targetPath)
	if err != nil {
		return false, err
	}
	if got != hash {
		return false, nil
	}
	if err := os.Chmod(targetPath, mode); err != nil {
		return false, fmt.Errorf("chmod: %w", err)
	}
	return true, nil
}

// materializeSymlinkAncestors replaces legacy PourOver directory links on the
// path to target (symlinks resolving into the config dir or state/generation
// dirs, see generation.LegacySymlinkAncestors) with real directories so writes
// do not follow into the config tree. Other symlinked ancestors are the
// user's own layout: they are left intact and writes go through them. The
// leaf itself is handled by the caller.
func materializeSymlinkAncestors(targetPath string, o ManagedCopyOptions, op string) error {
	links, err := generation.LegacySymlinkAncestors(targetPath, o.roots())
	if err != nil {
		return fmt.Errorf("%s %s: %w", op, targetPath, err)
	}
	// Root-most first so we replace ~/.config/nvim before nested lookups.
	for _, link := range links {
		// A nested legacy link lived inside an outer one that is now a fresh
		// empty directory; it is gone and needs nothing.
		if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		if o.BackupFirst {
			dest, err := BackupAside(o.StateDir, link, o.Now)
			if err != nil {
				return fmt.Errorf("%s %s: materialize %s: %w", op, targetPath, link, err)
			}
			o.backedUp(link, dest)
		} else if err := os.Remove(link); err != nil {
			return fmt.Errorf("%s %s: remove symlink ancestor %s: %w", op, targetPath, link, err)
		}
		if err := os.MkdirAll(link, 0o755); err != nil {
			return fmt.Errorf("%s %s: mkdir %s: %w", op, targetPath, link, err)
		}
	}
	return nil
}

// ApplyFileUnlinks runs file_unlink actions with apply-time safety checks.
// Paths expand ~. Symlinks and regular files are removed; directories are refused.
// Per-path failures are collected so later unlinks still run.
// Returns absolute paths successfully unlinked. Cancelling ctx stops before
// the next action; the error then wraps ctx.Err().
func ApplyFileUnlinks(ctx context.Context, p plan.Plan, progress Progress) ([]string, error) {
	var removed []string
	var errs []error
	for _, a := range p.Actions {
		if a.Type != plan.ActionFileUnlink {
			continue
		}
		if err := ctxErr(ctx); err != nil {
			errs = append(errs, err)
			break
		}
		report(progress, a)

		targetPath, err := resolveLinkTarget(a.Name)
		if err != nil {
			reportFailure(progress, err)
			errs = append(errs, err)
			continue
		}
		if err := SafeUnlink(targetPath); err != nil {
			reportFailure(progress, err)
			errs = append(errs, err)
			continue
		}
		removed = append(removed, targetPath)
	}
	return removed, errors.Join(errs...)
}

// SafeUnlink removes a symlink or regular file at path. Refuses directories.
// Missing paths are a no-op success (already gone).
func SafeUnlink(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("unlink %s: %w", path, err)
	}
	if info.IsDir() {
		return fmt.Errorf("unlink %s: path is a directory (refusing unlink)", path)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("unlink %s: %w", path, err)
	}
	return nil
}

// ConfirmPrunes asks whether to proceed with removing PourOver-owned undeclared files.
// paths are target paths only (no action type prefix).
type ConfirmPrunes func(paths []string) bool

// ApplyFilePrunes runs file_prune actions according to files_mode.
//
//   - non_destructive: skip all prunes (no prompt); plan should normally be empty
//   - strict: prune without prompting
//   - safe: prompt once via confirm; if declined, skip all prunes
//
// confirm may be nil when mode is not safe (or when there are no prunes).
// Returns absolute paths successfully removed. Per-path failures are collected
// so later prunes still run; failed paths are omitted from the returned list.
// When opts.StateDir is set, a pruned regular file is moved into the file
// backups dir (see BackupAside) instead of being deleted, so local edits are
// never lost; each backup is reported like other file backups. Only StateDir,
// Now and OnBackup of opts are used. Cancelling ctx stops before the next
// prune; the error then wraps ctx.Err().
func ApplyFilePrunes(ctx context.Context, p plan.Plan, mode config.FilesMode, confirm ConfirmPrunes, progress Progress, opts FileApplyOptions) ([]string, error) {
	var prunes []plan.Action
	for _, a := range p.Actions {
		if a.Type == plan.ActionFilePrune {
			prunes = append(prunes, a)
		}
	}
	if len(prunes) == 0 {
		return nil, nil
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}

	switch mode {
	case config.FilesModeNonDestructive:
		return nil, nil
	case config.FilesModeSafe, "":
		paths := make([]string, len(prunes))
		for i, a := range prunes {
			paths[i] = a.Name
		}
		if confirm == nil || !confirm(paths) {
			return nil, nil
		}
	case config.FilesModeStrict:
		// no prompt
	default:
		paths := make([]string, len(prunes))
		for i, a := range prunes {
			paths[i] = a.Name
		}
		if confirm == nil || !confirm(paths) {
			return nil, nil
		}
	}

	var removed []string
	var errs []error
	for _, a := range prunes {
		if err := ctxErr(ctx); err != nil {
			errs = append(errs, err)
			break
		}
		report(progress, a)

		targetPath, err := resolveLinkTarget(a.Name)
		if err != nil {
			reportFailure(progress, err)
			errs = append(errs, err)
			continue
		}
		if err := pruneTarget(opts, progress, targetPath); err != nil {
			reportFailure(progress, err)
			errs = append(errs, err)
			continue
		}
		removed = append(removed, targetPath)
	}
	return removed, errors.Join(errs...)
}

// pruneTarget removes a pruned target. Regular files are moved to a backup
// slot when opts.StateDir is set; symlinks and missing paths are unlinked as before.
func pruneTarget(opts FileApplyOptions, progress Progress, path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("prune %s: %w", path, err)
	}
	if opts.StateDir != "" && info.Mode().IsRegular() {
		dest, err := BackupAside(opts.StateDir, path, opts.clock())
		if err != nil {
			return fmt.Errorf("prune %s: %w", path, err)
		}
		opts.reportBackup(progress, path, dest)
		return nil
	}
	return SafeUnlink(path)
}
