package generation

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chasebank87/PourOver/internal/paths"
)

// PourOverRoots returns the directories a legacy PourOver symlink can point
// into: configDir and stateDir (which holds generations and their blobs) when
// set, plus the default ~/.pourover config dir and default state dir.
//
// Roots that are "/", $HOME, or an ancestor of $HOME are dropped so a config
// file kept directly in $HOME does not make every symlink under $HOME look
// like a PourOver link.
func PourOverRoots(configDir, stateDir string) []string {
	var candidates []string
	for _, d := range []string{configDir, stateDir} {
		if strings.TrimSpace(d) != "" {
			candidates = append(candidates, d)
		}
	}
	if d, err := paths.DefaultConfigDir(); err == nil {
		candidates = append(candidates, d)
	}
	if d, err := paths.DefaultStateDir(); err == nil {
		candidates = append(candidates, d)
	}

	home, _ := os.UserHomeDir()
	var homeForms []string
	if home != "" {
		homeForms = pathForms(home)
	}

	seen := map[string]struct{}{}
	var out []string
	for _, c := range candidates {
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		for _, form := range pathForms(abs) {
			if form == string(filepath.Separator) || coversAny(form, homeForms) {
				continue
			}
			if _, ok := seen[form]; ok {
				continue
			}
			seen[form] = struct{}{}
			out = append(out, form)
		}
	}
	return out
}

// pathForms returns path cleaned plus its fully resolved form (when the
// resolution succeeds and differs), so /var/... and /private/var/... or a
// symlinked ~/.pourover both match.
func pathForms(path string) []string {
	clean := filepath.Clean(path)
	forms := []string{clean}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != clean {
		forms = append(forms, filepath.Clean(resolved))
	}
	return forms
}

// coversAny reports whether root equals or is an ancestor of any of paths.
func coversAny(root string, paths []string) bool {
	for _, p := range paths {
		if within(p, root) {
			return true
		}
	}
	return false
}

// within reports whether path is root or lies under root.
func within(path, root string) bool {
	if path == root {
		return true
	}
	if !strings.HasSuffix(root, string(filepath.Separator)) {
		root += string(filepath.Separator)
	}
	return strings.HasPrefix(path, root)
}

// IsLegacyPourOverLink reports whether the symlink at linkPath points into one
// of roots (see PourOverRoots). Both the literal link text and the fully
// resolved destination are checked, so dangling links into the config tree
// still count.
func IsLegacyPourOverLink(linkPath string, roots []string) (bool, error) {
	if len(roots) == 0 {
		return false, nil
	}
	dest, err := os.Readlink(linkPath)
	if err != nil {
		return false, err
	}
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(filepath.Dir(linkPath), dest)
	}
	targets := []string{filepath.Clean(dest)}
	if resolved, err := filepath.EvalSymlinks(linkPath); err == nil {
		targets = append(targets, filepath.Clean(resolved))
	}
	for _, t := range targets {
		for _, r := range roots {
			if within(t, r) {
				return true, nil
			}
		}
	}
	return false, nil
}

// LegacySymlinkAncestors returns the directory components of target (the leaf
// excluded) that are symlinks pointing into roots, ordered root-most first.
// Symlinked ancestors that point elsewhere (a user's own dotfiles layout) are
// not returned: writes follow them. Walks stop before OS volume aliases such
// as /var → /private/var.
func LegacySymlinkAncestors(target string, roots []string) ([]string, error) {
	target = filepath.Clean(target)
	var links []string
	p := filepath.Dir(target)
	for p != "" && p != "." && !stopAncestorWalk(p) {
		info, err := os.Lstat(p)
		switch {
		case err == nil:
			if info.Mode()&os.ModeSymlink != 0 {
				legacy, err := IsLegacyPourOverLink(p, roots)
				if err != nil {
					return nil, fmt.Errorf("inspect symlink %s: %w", p, err)
				}
				if legacy {
					links = append(links, p)
				}
			}
		case os.IsNotExist(err):
		default:
			return nil, err
		}
		parent := filepath.Dir(p)
		if parent == p {
			break
		}
		p = parent
	}
	for i, j := 0, len(links)-1; i < j; i, j = i+1, j-1 {
		links[i], links[j] = links[j], links[i]
	}
	return links, nil
}

// stopAncestorWalk reports paths we must not treat as materializable symlink
// ancestors (macOS firmlinks / volume aliases).
func stopAncestorWalk(path string) bool {
	switch filepath.Clean(path) {
	case "/", ".",
		"/var", "/tmp", "/etc", "/private", "/home", "/Volumes",
		"/System", "/Library", "/Applications", "/Users", "/opt", "/usr":
		return true
	default:
		return false
	}
}
