package configimport

import (
	"bytes"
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
	// Skipped is set when no copy was made: the live path and the config copy
	// are the same object or overlap, the config copy already matches, or
	// (without replace) the config copy differs. Note says why.
	Skipped bool
	Note    string
}

// Declared reports whether the outcome carries a link to declare.
func (o ImportOutcome) Declared() bool { return o.Link.Target != "" }

// Copies reports whether the outcome installs a new config copy at
// Link.Source (replacing whatever is there).
func (o ImportOutcome) Copies() bool { return o.Declared() && !o.Skipped }

// ImportFile copies the candidate into cfgDir at c.RelSource and returns the
// FileLink declaration for pourover.lua, replacing any previous config copy.
// Junk entries (.git, .DS_Store, ...) are skipped in the copy. The live path
// at c.TargetPath is only read, never modified or removed: apply reconciles
// it later.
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
	st, err := StageImportFile(cfgDir, c, true)
	if err != nil {
		return ImportOutcome{}, err
	}
	defer st.Cleanup()
	if err := st.Install(); err != nil {
		return ImportOutcome{}, err
	}
	return st.Outcome, nil
}

// PreviewImportFile reports what StageImportFile would do for c without
// writing anything (dry run).
func PreviewImportFile(cfgDir string, c FileCandidate, replace bool) (ImportOutcome, error) {
	p, err := planImportFile(cfgDir, c, replace)
	if err != nil {
		return ImportOutcome{}, err
	}
	return p.outcome, nil
}

// StagedFile is a candidate copied aside but not yet moved into the config
// dir. Install moves it into place, Revert undoes Install, and Cleanup
// removes the stage (call it once, after Install/Revert, in every case).
type StagedFile struct {
	Outcome ImportOutcome

	srcAbs    string
	stageRoot string // temp dir holding the new copy and, after Install, the old one
	created   string // first ancestor of srcAbs that Install created, if any
	installed bool
	hadOld    bool
	keep      bool // stage holds the only copy of the previous source
}

// StageImportFile prepares c for import without touching c.RelSource. With
// replace false, an existing config copy whose content differs from the live
// path is left alone and the candidate is not declared (Note says so); an
// identical one is declared without copying. With replace true the existing
// copy is replaced on Install.
func StageImportFile(cfgDir string, c FileCandidate, replace bool) (*StagedFile, error) {
	p, err := planImportFile(cfgDir, c, replace)
	if err != nil {
		return nil, err
	}
	st := &StagedFile{Outcome: p.outcome, srcAbs: p.srcAbs}
	if !p.copy {
		return st, nil
	}
	// Stage under the nearest existing ancestor of the destination so the
	// final rename stays on one filesystem without creating directories yet.
	base, err := existingAncestor(filepath.Dir(p.srcAbs))
	if err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(base, "."+filepath.Base(p.srcAbs)+".pourover-import-")
	if err != nil {
		return nil, err
	}
	st.stageRoot = stage
	if err := copyPath(p.copyFrom, filepath.Join(stage, "new")); err != nil {
		_ = os.RemoveAll(stage)
		return nil, err
	}
	return st, nil
}

// Install moves the staged copy to its config path, keeping any previous copy
// in the stage until Cleanup so Revert can restore it.
func (s *StagedFile) Install() error {
	if s.stageRoot == "" || s.installed {
		return nil
	}
	parent := filepath.Dir(s.srcAbs)
	if _, err := os.Stat(parent); os.IsNotExist(err) {
		top := parent
		for {
			up := filepath.Dir(top)
			if up == top {
				break
			}
			if _, err := os.Stat(up); err == nil {
				break
			}
			top = up
		}
		s.created = top
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		s.removeCreated()
		return err
	}
	restored, hadOld, err := swapIntoPlace(filepath.Join(s.stageRoot, "new"), s.srcAbs, filepath.Join(s.stageRoot, "old"))
	if err != nil {
		// Keep the stage dir when the previous copy could not be moved back,
		// since it is the only place that copy still exists.
		s.keep = !restored
		if !hadOld {
			s.removeCreated()
		}
		return err
	}
	s.installed = true
	s.hadOld = hadOld
	return nil
}

// Revert undoes Install: the new copy is removed and the previous one (if
// any) moved back. It is a no-op when nothing was installed.
func (s *StagedFile) Revert() error {
	if !s.installed {
		return nil
	}
	if err := os.RemoveAll(s.srcAbs); err != nil {
		s.keep = s.hadOld
		return fmt.Errorf("revert %s: %w", s.srcAbs, err)
	}
	if s.hadOld {
		old := filepath.Join(s.stageRoot, "old")
		if err := os.Rename(old, s.srcAbs); err != nil {
			s.keep = true
			return fmt.Errorf("revert %s: %w (previous copy left at %s)", s.srcAbs, err, old)
		}
	} else {
		s.removeCreated()
	}
	s.installed = false
	return nil
}

// Cleanup removes the stage directory unless it holds the only copy of a
// previous source.
func (s *StagedFile) Cleanup() {
	if s.stageRoot == "" || s.keep {
		return
	}
	_ = os.RemoveAll(s.stageRoot)
	s.stageRoot = ""
}

// removeCreated removes the (empty) directories Install created for srcAbs.
func (s *StagedFile) removeCreated() {
	if s.created == "" {
		return
	}
	for dir := filepath.Dir(s.srcAbs); ; dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil || dir == s.created {
			break
		}
	}
	s.created = ""
}

type importPlan struct {
	outcome  ImportOutcome
	srcAbs   string
	copyFrom string
	copy     bool // a new copy must be staged and installed
}

func planImportFile(cfgDir string, c FileCandidate, replace bool) (importPlan, error) {
	srcAbs := filepath.Join(cfgDir, filepath.FromSlash(c.RelSource))
	link := config.FileLink{Source: c.RelSource, Target: c.TargetDecl}
	p := importPlan{srcAbs: srcAbs}

	if _, err := os.Lstat(c.TargetPath); err != nil {
		return p, err
	}
	copyFrom, err := filepath.EvalSymlinks(c.TargetPath)
	if err != nil {
		return p, fmt.Errorf("resolve %s: %w", c.TargetPath, err)
	}
	p.copyFrom = copyFrom

	switch overlap, err := pathOverlap(copyFrom, srcAbs); {
	case err != nil:
		return p, err
	case overlap == overlapSame:
		p.outcome = ImportOutcome{Link: link, Skipped: true, Note: "already in config dir; skipped"}
		return p, nil
	case overlap == overlapInside:
		p.outcome = ImportOutcome{Skipped: true, Note: fmt.Sprintf("resolves inside config copy %s; skipped", c.RelSource)}
		return p, nil
	case overlap == overlapContains:
		p.outcome = ImportOutcome{Skipped: true, Note: fmt.Sprintf("contains config copy %s; skipped", c.RelSource)}
		return p, nil
	}

	if !replace {
		if _, err := os.Lstat(srcAbs); err == nil {
			same, err := matchesCopy(copyFrom, srcAbs)
			if err != nil {
				return p, err
			}
			if same {
				p.outcome = ImportOutcome{Link: link, Skipped: true, Note: "config copy already up to date"}
			} else {
				p.outcome = ImportOutcome{Skipped: true, Note: fmt.Sprintf("%s already exists with different content; skipped, use --force to replace", c.RelSource)}
			}
			return p, nil
		} else if !os.IsNotExist(err) {
			return p, err
		}
	}
	p.outcome = ImportOutcome{Link: link}
	p.copy = true
	return p, nil
}

// existingAncestor returns dir or its nearest ancestor that exists.
func existingAncestor(dir string) (string, error) {
	for {
		if _, err := os.Stat(dir); err == nil {
			return dir, nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", fmt.Errorf("no existing ancestor of %s", dir)
		}
		dir = up
	}
}

// matchesCopy reports whether cfg already holds what copyPath(live, cfg)
// would write: same tree shape, file contents and dangling symlink targets,
// ignoring junk names and permission bits. A symlink cycle in live is
// reported as a mismatch (conservative: it is then not treated as identical).
func matchesCopy(live, cfg string) (bool, error) {
	return (&treeMatcher{}).match(live, cfg)
}

type treeMatcher struct {
	stack []os.FileInfo
}

func (tm *treeMatcher) match(live, cfg string) (bool, error) {
	li, err := os.Stat(live)
	if err != nil {
		ll, lerr := os.Lstat(live)
		if lerr != nil || ll.Mode()&os.ModeSymlink == 0 {
			return false, err
		}
		// Dangling symlink: copyPath recreates the link itself.
		ci, cerr := os.Lstat(cfg)
		if cerr != nil || ci.Mode()&os.ModeSymlink == 0 {
			return false, nil
		}
		a, aerr := os.Readlink(live)
		b, berr := os.Readlink(cfg)
		return aerr == nil && berr == nil && a == b, nil
	}
	ci, err := os.Lstat(cfg)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if !li.IsDir() {
		// Only regular files are compared: opening a FIFO or device could
		// block or have side effects, and copyPath refuses them anyway.
		if !li.Mode().IsRegular() || !ci.Mode().IsRegular() || ci.Size() != li.Size() {
			return false, nil
		}
		return sameFileContent(live, cfg)
	}
	if !ci.IsDir() {
		return false, nil
	}
	for _, anc := range tm.stack {
		if os.SameFile(anc, li) {
			return false, nil
		}
	}
	tm.stack = append(tm.stack, li)
	defer func() { tm.stack = tm.stack[:len(tm.stack)-1] }()

	liveNames, err := copiedNames(live)
	if err != nil {
		return false, err
	}
	cfgNames, err := copiedNames(cfg)
	if err != nil {
		return false, err
	}
	if len(liveNames) != len(cfgNames) {
		return false, nil
	}
	for i, name := range liveNames {
		if cfgNames[i] != name {
			return false, nil
		}
		same, err := tm.match(filepath.Join(live, name), filepath.Join(cfg, name))
		if err != nil || !same {
			return same, err
		}
	}
	return true, nil
}

// copiedNames lists the sorted entry names of dir that copyPath copies.
func copiedNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if paths.SkipWalkDir(e.Name()) || paths.SkipFileName(e.Name()) {
			continue
		}
		names = append(names, e.Name())
	}
	return names, nil
}

func sameFileContent(a, b string) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()
	bufA := make([]byte, 32*1024)
	bufB := make([]byte, 32*1024)
	for {
		na, errA := io.ReadFull(fa, bufA)
		nb, errB := io.ReadFull(fb, bufB)
		if na != nb || !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false, nil
		}
		doneA := errA == io.EOF || errA == io.ErrUnexpectedEOF
		doneB := errB == io.EOF || errB == io.ErrUnexpectedEOF
		if errA != nil && !doneA {
			return false, errA
		}
		if errB != nil && !doneB {
			return false, errB
		}
		if doneA || doneB {
			return doneA == doneB, nil
		}
	}
}

type overlapKind int

const (
	overlapNone     overlapKind = iota
	overlapSame                 // src and dst are the same file object
	overlapInside               // src lies inside dst
	overlapContains             // dst lies inside src
)

// pathOverlap compares the resolved live path src with the config copy dst
// (which may not exist yet, nor may its parent). Comparison is by file identity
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
		// The parent may not exist yet (dry run, or staged before Install);
		// its nearest existing ancestor decides containment the same way.
		parent, err := existingAncestor(filepath.Dir(dst))
		if err != nil {
			return overlapNone, err
		}
		resolvedParent, err := filepath.EvalSymlinks(parent)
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
// copy was moved to backup and could not be moved back; hadOld reports
// whether dst existed.
func swapIntoPlace(staged, dst, backup string) (restored, hadOld bool, err error) {
	if _, err := os.Lstat(dst); err == nil {
		if err := os.Rename(dst, backup); err != nil {
			return true, false, fmt.Errorf("move aside %s: %w", dst, err)
		}
		hadOld = true
	} else if !os.IsNotExist(err) {
		return true, false, err
	}
	if err := os.Rename(staged, dst); err != nil {
		if hadOld {
			if rerr := os.Rename(backup, dst); rerr != nil {
				return false, true, fmt.Errorf("install %s: %w (previous copy left at %s: %v)", dst, err, backup, rerr)
			}
		}
		return true, hadOld, fmt.Errorf("install %s: %w", dst, err)
	}
	return true, hadOld, nil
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
	if !info.Mode().IsRegular() {
		// Never open FIFOs, sockets or devices: a FIFO blocks until a writer
		// appears, and a device read can have side effects.
		return fmt.Errorf("cannot copy %s: not a regular file (%s)", src, info.Mode().Type())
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
