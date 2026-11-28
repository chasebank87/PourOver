package configimport

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/paths"
)

// FileCandidate is a path on the machine that can be imported as a file link.
type FileCandidate struct {
	TargetPath string // absolute path of the existing file/symlink
	TargetDecl string // declaration form for Lua (e.g. ~/.config/nvim)
	RelSource  string // relative source under config dir (e.g. config/nvim)
}

// DefaultHomeCandidates returns common home/config paths to consider for import.
func DefaultHomeCandidates(home string) []FileCandidate {
	var out []FileCandidate
	dotfiles := []string{".zshrc", ".zprofile", ".bashrc", ".bash_profile", ".gitconfig", ".vimrc", ".tmux.conf"}
	for _, name := range dotfiles {
		out = append(out, FileCandidate{
			TargetPath: filepath.Join(home, name),
			TargetDecl: "~/" + name,
			RelSource:  filepath.ToSlash(filepath.Join("config", "home", strings.TrimPrefix(name, "."))),
		})
	}

	configRoot := filepath.Join(home, ".config")
	entries, err := os.ReadDir(configRoot)
	if err == nil {
		for _, e := range entries {
			name := e.Name()
			if SkipImportName(name) {
				continue
			}
			out = append(out, FileCandidate{
				TargetPath: filepath.Join(configRoot, name),
				TargetDecl: "~/.config/" + name,
				RelSource:  filepath.ToSlash(filepath.Join("config", name)),
			})
		}
	}
	return out
}

// SkipImportName reports whether a ~/.config entry name should not be imported
// (Finder metadata, accidental "~" dirs, etc.).
func SkipImportName(name string) bool {
	return name == "~" || paths.SkipFileName(name) || paths.SkipWalkDir(name)
}

// DefaultFileCandidateSelected reports whether a candidate should be pre-checked
// in interactive import: home dotfiles and already-managed targets yes;
// ~/.config/* opt-in (off) unless already managed.
func DefaultFileCandidateSelected(c FileCandidate, alreadyManaged bool) bool {
	if alreadyManaged {
		return true
	}
	return !strings.HasPrefix(c.TargetDecl, "~/.config/")
}

// FilterCandidatesByTargets keeps candidates whose TargetDecl is in targets.
// Targets may use ~/… or absolute forms; matching is on TargetDecl primarily,
// with a fallback basename compare for absolute paths under home.
func FilterCandidatesByTargets(candidates []FileCandidate, targets []string) []FileCandidate {
	if len(targets) == 0 {
		return nil
	}
	want := make(map[string]struct{}, len(targets))
	for _, t := range targets {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		want[NormalizeTargetDecl(t)] = struct{}{}
	}
	var out []FileCandidate
	for _, c := range candidates {
		if _, ok := want[NormalizeTargetDecl(c.TargetDecl)]; ok {
			out = append(out, c)
			continue
		}
		if _, ok := want[c.TargetPath]; ok {
			out = append(out, c)
		}
	}
	return out
}

// NormalizeTargetDecl maps a link target to a stable key for matching:
// absolute paths under $HOME become ~/… form, and the path is cleaned (so
// "~/.config/nvim/" and "~/.config//nvim" match "~/.config/nvim").
func NormalizeTargetDecl(t string) string {
	t = filepath.ToSlash(strings.TrimSpace(t))
	if t == "" {
		return ""
	}
	if t == "~" || strings.HasPrefix(t, "~/") {
		rest := path.Clean(strings.TrimLeft(strings.TrimPrefix(t, "~"), "/"))
		if rest == "." {
			return "~"
		}
		return "~/" + rest
	}
	clean := filepath.Clean(filepath.FromSlash(t))
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.ToSlash(clean)
	}
	home = filepath.Clean(home)
	if clean == home {
		return "~"
	}
	if strings.HasPrefix(clean, home+string(os.PathSeparator)) {
		return "~/" + filepath.ToSlash(strings.TrimPrefix(clean, home+string(os.PathSeparator)))
	}
	return filepath.ToSlash(clean)
}

// ExistingImportable filters candidates to those that currently exist on disk.
func ExistingImportable(candidates []FileCandidate) ([]FileCandidate, error) {
	var out []FileCandidate
	for _, c := range candidates {
		if _, err := os.Lstat(c.TargetPath); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// ImportOutcome is the result of ImportFile for one candidate.
type ImportOutcome struct {
	// Link is the declaration for pourover.lua. It is the zero FileLink when
	// the candidate must not be declared (see Note).
	Link config.FileLink
	// Skipped is set when no copy was made because the live path and the
	// config copy are the same object or overlap; Note says why.
	Skipped bool
	Note    string
}

// Declared reports whether the outcome carries a link to declare.
func (o ImportOutcome) Declared() bool { return o.Link.Target != "" }

// ImportFile copies the candidate into cfgDir at c.RelSource and returns the
// FileLink declaration for pourover.lua. Junk entries (.git, .DS_Store, ...)
// are skipped in the copy. The live path at c.TargetPath is only read, never
// modified or removed: apply reconciles it later.
//
// The copy is staged in a temp directory beside the destination and renamed
// into place, so a failed copy leaves any previous config copy untouched.
//
// When the live path (after resolving symlinks) is the config copy itself,
// lies inside it, or contains it, nothing is copied: a stage-and-swap would
// replace the very tree being read (dropping files the copy skips, such as
// .git) or copy the config dir into itself. The same object is still
// declared ("already in config dir"); the overlapping cases are not.
func ImportFile(cfgDir string, c FileCandidate) (ImportOutcome, error) {
	srcAbs := filepath.Join(cfgDir, filepath.FromSlash(c.RelSource))
	parent := filepath.Dir(srcAbs)
	link := config.FileLink{Source: c.RelSource, Target: c.TargetDecl}

	if _, err := os.Lstat(c.TargetPath); err != nil {
		return ImportOutcome{}, err
	}
	copyFrom, err := filepath.EvalSymlinks(c.TargetPath)
	if err != nil {
		return ImportOutcome{}, fmt.Errorf("resolve %s: %w", c.TargetPath, err)
	}

	if err := os.MkdirAll(parent, 0o755); err != nil {
		return ImportOutcome{}, err
	}
	switch overlap, err := pathOverlap(copyFrom, srcAbs); {
	case err != nil:
		return ImportOutcome{}, err
	case overlap == overlapSame:
		return ImportOutcome{Link: link, Skipped: true, Note: "already in config dir; skipped"}, nil
	case overlap == overlapInside:
		return ImportOutcome{Skipped: true, Note: fmt.Sprintf("resolves inside config copy %s; skipped", c.RelSource)}, nil
	case overlap == overlapContains:
		return ImportOutcome{Skipped: true, Note: fmt.Sprintf("contains config copy %s; skipped", c.RelSource)}, nil
	}

	// Stage the copy first so srcAbs stays intact until the new copy is
	// complete.
	stage, err := os.MkdirTemp(parent, "."+filepath.Base(srcAbs)+".pourover-import-")
	if err != nil {
		return ImportOutcome{}, err
	}
	keepStage := false
	defer func() {
		if !keepStage {
			_ = os.RemoveAll(stage)
		}
	}()

	staged := filepath.Join(stage, "new")
	if err := copyPath(copyFrom, staged); err != nil {
		return ImportOutcome{}, err
	}
	restored, err := swapIntoPlace(staged, srcAbs, filepath.Join(stage, "old"))
	if err != nil {
		// Keep the stage dir when the previous copy could not be moved back,
		// since it is the only place that copy still exists.
		keepStage = !restored
		return ImportOutcome{}, err
	}
	return ImportOutcome{Link: link}, nil
}

type overlapKind int

const (
	overlapNone     overlapKind = iota
	overlapSame                 // src and dst are the same file object
	overlapInside               // src lies inside dst
	overlapContains             // dst lies inside src
)

// pathOverlap compares the resolved live path src with the config copy dst
// (which may not exist yet; its parent must). Comparison is by file identity
// (os.SameFile) on each ancestor, so case-insensitive volumes, symlinked
// ancestors, and hard links are all handled.
func pathOverlap(src, dst string) (overlapKind, error) {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return overlapNone, err
	}
	dstInfo, err := os.Stat(dst)
	switch {
	case err == nil:
		if os.SameFile(srcInfo, dstInfo) {
			return overlapSame, nil
		}
		if dstInfo.IsDir() && hasAncestor(src, dstInfo) {
			return overlapInside, nil
		}
	case !os.IsNotExist(err):
		return overlapNone, err
	}
	if srcInfo.IsDir() {
		resolvedParent, err := filepath.EvalSymlinks(filepath.Dir(dst))
		if err != nil {
			return overlapNone, err
		}
		parentInfo, err := os.Stat(resolvedParent)
		if err != nil {
			return overlapNone, err
		}
		if os.SameFile(srcInfo, parentInfo) || hasAncestor(resolvedParent, srcInfo) {
			return overlapContains, nil
		}
	}
	return overlapNone, nil
}

// hasAncestor reports whether a proper ancestor directory of the resolved
// path p is the directory described by dir.
func hasAncestor(p string, dir os.FileInfo) bool {
	for cur := filepath.Dir(p); ; cur = filepath.Dir(cur) {
		if info, err := os.Stat(cur); err == nil && os.SameFile(info, dir) {
			return true
		}
		if next := filepath.Dir(cur); next == cur {
			return false
		}
	}
}

// swapIntoPlace renames staged to dst. An existing dst is first moved to
// backup (same directory tree, so renames stay on one filesystem) and moved
// back if the final rename fails. restored is false only when the previous
// copy was moved to backup and could not be moved back.
func swapIntoPlace(staged, dst, backup string) (restored bool, err error) {
	hadOld := false
	if _, err := os.Lstat(dst); err == nil {
		if err := os.Rename(dst, backup); err != nil {
			return true, fmt.Errorf("move aside %s: %w", dst, err)
		}
		hadOld = true
	} else if !os.IsNotExist(err) {
		return true, err
	}
	if err := os.Rename(staged, dst); err != nil {
		if hadOld {
			if rerr := os.Rename(backup, dst); rerr != nil {
				return false, fmt.Errorf("install %s: %w (previous copy left at %s: %v)", dst, err, backup, rerr)
			}
		}
		return true, fmt.Errorf("install %s: %w", dst, err)
	}
	return true, nil
}

// copyPath copies src to dst, following symlinks so the config copy is
// self-contained. A directory symlink that resolves to a directory already
// being copied higher up (a cycle) is recreated as a relative symlink to that
// directory's copy instead of being followed forever.
func copyPath(src, dst string) error {
	return (&treeCopier{}).copyPath(src, dst)
}

type copiedDir struct {
	info os.FileInfo
	dst  string
}

type treeCopier struct {
	stack []copiedDir // directories on the current recursion path
}

func (tc *treeCopier) copyPath(src, dst string) error {
	// Follow symlinks when deciding file vs directory. DirEntry.IsDir() is false for
	// symlinks-to-directories (common with nix / nested configs), which previously
	// made import try to copy those paths as files and fail with "is a directory".
	info, err := os.Stat(src)
	if err != nil {
		li, lerr := os.Lstat(src)
		if lerr == nil && li.Mode()&os.ModeSymlink != 0 {
			target, rerr := os.Readlink(src)
			if rerr != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			return os.Symlink(target, dst)
		}
		return err
	}
	if info.IsDir() {
		for _, anc := range tc.stack {
			if os.SameFile(anc.info, info) {
				return copyCycleLink(anc.dst, dst)
			}
		}
		return tc.copyDir(src, dst, info)
	}
	return copyFile(src, dst)
}

// copyCycleLink makes dst a relative symlink to ancestorDst, the copy of the
// directory a looping symlink pointed back to.
func copyCycleLink(ancestorDst, dst string) error {
	rel, err := filepath.Rel(filepath.Dir(dst), ancestorDst)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if li, err := os.Lstat(dst); err == nil {
		if li.IsDir() {
			if err := os.RemoveAll(dst); err != nil {
				return err
			}
		} else if err := os.Remove(dst); err != nil {
			return err
		}
	}
	return os.Symlink(rel, dst)
}

func (tc *treeCopier) copyDir(src, dst string, info os.FileInfo) error {
	if err := ensureDir(dst); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	tc.stack = append(tc.stack, copiedDir{info: info, dst: dst})
	defer func() { tc.stack = tc.stack[:len(tc.stack)-1] }()
	for _, e := range entries {
		if paths.SkipWalkDir(e.Name()) || paths.SkipFileName(e.Name()) {
			continue
		}
		s := filepath.Join(src, e.Name())
		d := filepath.Join(dst, e.Name())
		if err := tc.copyPath(s, d); err != nil {
			return fmt.Errorf("%s: %w", e.Name(), err)
		}
	}
	// Keep the source dir's mode, but always owner rwx: the copy must stay
	// writable so later imports can swap it out and clean up stage dirs.
	return os.Chmod(dst, info.Mode().Perm()|0o700)
}

func ensureDir(path string) error {
	info, err := os.Lstat(path)
	if err == nil {
		if info.IsDir() {
			return nil
		}
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.MkdirAll(path, 0o755)
}

// copyFile copies a regular file, keeping its permission bits (umask does
// not apply) and reporting write and close errors.
func copyFile(src, dst string) (err error) {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("cannot copy directory %s as a file", src)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	// Replace a leftover wrong-type destination (file where we need a file is fine
	// with O_TRUNC; directory/symlink must be removed first).
	if li, err := os.Lstat(dst); err == nil && (li.IsDir() || li.Mode()&os.ModeSymlink != 0) {
		if err := os.RemoveAll(dst); err != nil {
			return err
		}
	}
	perm := info.Mode().Perm()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm|0o200)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Chmod(perm)
}

// FormatRootLua writes pourover.lua with packages require, links, and preserved policy/backup.
func FormatRootLua(links []config.FileLink, policy config.Policy, backup config.Backup) string {
	mode := policy.UninstallMode
	if mode == "" {
		mode = config.UninstallModeSafe
	}
	var b strings.Builder
	b.WriteString("-- Root PourOver config (links may be generated by pourover import).\n")
	b.WriteString("local packages = require(\"packages\")\n\n")
	b.WriteString("return {\n")
	b.WriteString("  packages = packages,\n")
	b.WriteString("  files = {\n")
	b.WriteString("    links = {\n")
	for _, link := range links {
		fmt.Fprintf(&b, "      { source = %q, target = %q },\n", link.Source, link.Target)
	}
	b.WriteString("    },\n")
	b.WriteString("  },\n")
	fmt.Fprintf(&b, "  policy = {\n    uninstall_mode = %q,\n  },\n", mode)
	b.WriteString("  backup = {\n    icloud = {\n")
	fmt.Fprintf(&b, "      enabled = %v,\n", backup.ICloud.Enabled)
	if backup.ICloud.Path != "" {
		fmt.Fprintf(&b, "      path = %q,\n", backup.ICloud.Path)
	}
	b.WriteString("    },\n")
	b.WriteString("    git = {\n")
	fmt.Fprintf(&b, "      enabled = %v,\n", backup.Git.Enabled)
	fmt.Fprintf(&b, "      auto_push = %v,\n", backup.Git.AutoPush)
	if backup.Git.Remote != "" {
		fmt.Fprintf(&b, "      remote = %q,\n", backup.Git.Remote)
	}
	branch := backup.Git.Branch
	if branch == "" {
		branch = "main"
	}
	fmt.Fprintf(&b, "      branch = %q,\n", branch)
	b.WriteString("    },\n  },\n")
	b.WriteString("}\n")
	return b.String()
}
