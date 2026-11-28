package configimport

import (
	"fmt"
	"io"
	"os"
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

// NormalizeTargetDecl maps absolute home paths to ~/… form for stable matching.
func NormalizeTargetDecl(t string) string {
	t = filepath.ToSlash(strings.TrimSpace(t))
	if strings.HasPrefix(t, "~/") || t == "~" {
		return t
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return t
	}
	home = filepath.Clean(home)
	clean := filepath.Clean(t)
	if clean == home {
		return "~"
	}
	if strings.HasPrefix(clean, home+string(os.PathSeparator)) {
		return "~/" + filepath.ToSlash(strings.TrimPrefix(clean, home+string(os.PathSeparator)))
	}
	return t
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

// ImportFile copies the candidate into cfgDir at c.RelSource and returns the
// FileLink declaration for pourover.lua. Junk entries (.git, .DS_Store, ...)
// are skipped in the copy. The live path at c.TargetPath is only read, never
// modified or removed: apply reconciles it later.
//
// The copy is staged in a temp directory beside the destination and renamed
// into place, so a failed copy leaves any previous config copy untouched.
func ImportFile(cfgDir string, c FileCandidate) (config.FileLink, error) {
	srcAbs := filepath.Join(cfgDir, filepath.FromSlash(c.RelSource))
	parent := filepath.Dir(srcAbs)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return config.FileLink{}, err
	}

	info, err := os.Lstat(c.TargetPath)
	if err != nil {
		return config.FileLink{}, err
	}

	copyFrom := c.TargetPath
	if info.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(c.TargetPath)
		if err != nil {
			return config.FileLink{}, fmt.Errorf("resolve %s: %w", c.TargetPath, err)
		}
		copyFrom = resolved
	}

	// Stage the copy first. The live target may already be a symlink into
	// srcAbs from a previous import, so srcAbs must stay intact until the new
	// copy is complete.
	stage, err := os.MkdirTemp(parent, "."+filepath.Base(srcAbs)+".pourover-import-")
	if err != nil {
		return config.FileLink{}, err
	}
	keepStage := false
	defer func() {
		if !keepStage {
			_ = os.RemoveAll(stage)
		}
	}()

	staged := filepath.Join(stage, "new")
	if err := copyPath(copyFrom, staged); err != nil {
		return config.FileLink{}, err
	}
	restored, err := swapIntoPlace(staged, srcAbs, filepath.Join(stage, "old"))
	if err != nil {
		// Keep the stage dir when the previous copy could not be moved back,
		// since it is the only place that copy still exists.
		keepStage = !restored
		return config.FileLink{}, err
	}
	return config.FileLink{Source: c.RelSource, Target: c.TargetDecl}, nil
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

func copyPath(src, dst string) error {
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
		return copyDir(src, dst)
	}
	return copyFile(src, dst)
}

func copyDir(src, dst string) error {
	if err := ensureDir(dst); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if paths.SkipWalkDir(e.Name()) || paths.SkipFileName(e.Name()) {
			continue
		}
		s := filepath.Join(src, e.Name())
		d := filepath.Join(dst, e.Name())
		if err := copyPath(s, d); err != nil {
			return fmt.Errorf("%s: %w", e.Name(), err)
		}
	}
	return nil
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

func copyFile(src, dst string) error {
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
	// with O_TRUNC; directory/symlink-to-dir must be removed first).
	if li, err := os.Lstat(dst); err == nil && li.IsDir() {
		if err := os.RemoveAll(dst); err != nil {
			return err
		}
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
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
