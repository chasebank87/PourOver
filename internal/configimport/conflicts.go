package configimport

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chasebank87/PourOver/internal/config"
)

// DeclaredSource is a source path an existing declaration reads from.
type DeclaredSource struct {
	Kind   string // "link", "managed" or "template"
	Source string // as written in config (relative to the config dir, absolute, or ~/…)
	Target string
}

// ExistingSources lists every source path declared in files (links, managed
// files and templates).
func ExistingSources(f config.Files) []DeclaredSource {
	out := make([]DeclaredSource, 0, len(f.Links)+len(f.Managed)+len(f.Templates))
	for _, l := range f.Links {
		out = append(out, DeclaredSource{Kind: "link", Source: l.Source, Target: l.Target})
	}
	for _, m := range f.Managed {
		out = append(out, DeclaredSource{Kind: "managed", Source: m.Source, Target: m.Target})
	}
	for _, t := range f.Templates {
		out = append(out, DeclaredSource{Kind: "template", Source: t.Source, Target: t.Target})
	}
	return out
}

// CheckSourceConflicts refuses an import whose config copies would clobber a
// source another declaration uses. A conflict is:
//
//   - two declarations in this import whose sources are the same path or nest
//     (one contains the other) while at least one of them is copied, since
//     installing the outer copy replaces the inner one; or
//   - a copy in this import whose source equals, contains or lies inside the
//     source of an existing declaration with a different target. Replacing
//     the source of the same link target (--force) is allowed.
//
// Paths are compared lexically after resolving against cfgDir (and ~ against
// home), case-insensitively since macOS volumes usually are, and again along
// the full symlink chain of every source that is read rather than replaced:
// an existing source (or an uncopied source in this import) that reaches the
// copy's destination through any symlink hop shares those bytes, so it
// conflicts too. That covers the final target (equal, containing or inside)
// and every symlink followed on the way (equal or contained), since
// replacing an intermediate symlink changes what the source reads. The
// destination's own leaf is not followed, since installing a copy replaces a
// symlink there rather than writing through it.
func CheckSourceConflicts(cfgDir, home string, imports []ImportOutcome, existing []DeclaredSource) error {
	type entry struct {
		abs      string
		resolved string // abs with symlinked ancestors resolved (leaf kept)
		chain    readChain
		source   string
		target   string
		copies   bool
	}
	var ins []entry
	for _, o := range imports {
		if !o.Declared() {
			continue
		}
		abs := resolveDeclSource(cfgDir, home, o.Link.Source)
		e := entry{
			abs:      abs,
			resolved: resolveDestPath(abs),
			source:   o.Link.Source,
			target:   o.Link.Target,
			copies:   o.Copies(),
		}
		if !e.copies {
			// Declared without a copy: the source keeps being read as it
			// is, through any symlink at its leaf.
			e.chain = sourceChain(abs)
		}
		ins = append(ins, e)
	}

	var conflicts []string
	for i := range ins {
		for j := i + 1; j < len(ins); j++ {
			a, b := ins[i], ins[j]
			var rel string
			switch {
			case a.copies && b.copies:
				rel = overlapRelation(a.abs, b.abs, a.resolved, b.resolved)
			case a.copies:
				rel = chainRelation(a.abs, a.resolved, b.chain)
			case b.copies:
				a, b = b, a
				rel = chainRelation(a.abs, a.resolved, b.chain)
			}
			if rel != "" {
				conflicts = append(conflicts, fmt.Sprintf("%s (for %s) %s %s (for %s), both in this import",
					a.source, a.target, rel, b.source, b.target))
			}
		}
	}
	for _, a := range ins {
		if !a.copies {
			continue
		}
		key := NormalizeTargetDecl(a.target)
		for _, e := range existing {
			if e.Kind == "link" && NormalizeTargetDecl(e.Target) == key {
				continue // the same declaration: replacing its own source is allowed
			}
			eAbs := resolveDeclSource(cfgDir, home, e.Source)
			if rel := chainRelation(a.abs, a.resolved, sourceChain(eAbs)); rel != "" {
				conflicts = append(conflicts, fmt.Sprintf("%s (for %s) %s %s (source of %s %s)",
					a.source, a.target, rel, e.Source, e.Kind, e.Target))
			}
		}
	}
	if len(conflicts) == 0 {
		return nil
	}
	return fmt.Errorf("import refused, nothing was changed: config copies would overwrite a source another declaration uses:\n  %s\nimport overlapping targets one at a time, or unmanage the conflicting declaration first (pourover files unmanage)",
		strings.Join(conflicts, "\n  "))
}

// CheckTargetOverlaps refuses an import that declares a target equal to, or
// an ancestor or descendant of, a target an existing declaration (other than
// the same link) already manages: both would then own the same live path.
// Re-importing the same link target (--force) is allowed. Targets are
// compared after expanding ~ against home, case-insensitively.
func CheckTargetOverlaps(home string, imports []ImportOutcome, existing []DeclaredSource) error {
	var conflicts, links []string
	hasOther := false
	for _, o := range imports {
		if !o.Declared() {
			continue
		}
		key := NormalizeTargetDecl(o.Link.Target)
		abs := expandTarget(home, o.Link.Target)
		for _, e := range existing {
			eKey := NormalizeTargetDecl(e.Target)
			if e.Kind == "link" && eKey == key {
				continue // the same declaration
			}
			rel := pathRelation(abs, expandTarget(home, e.Target))
			if rel == "" {
				continue
			}
			conflicts = append(conflicts, fmt.Sprintf("%s (this import) %s %s (declared %s target)", o.Link.Target, rel, e.Target, e.Kind))
			if e.Kind == "link" {
				links = append(links, e.Target)
			} else {
				hasOther = true
			}
		}
	}
	if len(conflicts) == 0 {
		return nil
	}
	var hint []string
	if len(links) > 0 {
		hint = append(hint, "unmanage the existing link first (pourover files unmanage "+strings.Join(links, " ")+")")
	}
	if hasOther {
		hint = append(hint, "remove the existing files.managed/files.templates entry from your config first")
	}
	return fmt.Errorf("import refused, nothing was changed: targets overlap an existing declaration:\n  %s\n%s",
		strings.Join(conflicts, "\n  "), strings.Join(hint, "; or "))
}

// expandTarget makes a declared target absolute (~ against home) and clean.
func expandTarget(home, target string) string {
	t := filepath.FromSlash(strings.TrimSpace(target))
	switch {
	case t == "~":
		t = home
	case strings.HasPrefix(t, "~"+string(filepath.Separator)):
		t = filepath.Join(home, t[2:])
	}
	return filepath.Clean(t)
}

// resolveDeclSource resolves a declared source like generation does:
// ~/… against home, relative paths against cfgDir.
func resolveDeclSource(cfgDir, home, source string) string {
	s := filepath.FromSlash(source)
	switch {
	case source == "~":
		s = home
	case strings.HasPrefix(source, "~/"):
		s = filepath.Join(home, filepath.FromSlash(source[2:]))
	}
	if !filepath.IsAbs(s) {
		s = filepath.Join(cfgDir, s)
	}
	return filepath.Clean(s)
}

// overlapRelation compares two paths lexically and then by their symlink
// resolved forms, returning "" when neither overlaps.
func overlapRelation(a, b, aResolved, bResolved string) string {
	if rel := pathRelation(a, b); rel != "" {
		return rel
	}
	switch pathRelation(aResolved, bResolved) {
	case "is the same path as":
		return "resolves to the same path as"
	case "contains":
		return "resolves to a path containing"
	case "is inside":
		return "resolves to a path inside"
	}
	return ""
}

// resolveDestPath resolves the symlinks in p's parent directories, keeping
// the last element as is: installing a copy at p renames over p itself, so a
// symlink at p is replaced, not written through.
func resolveDestPath(p string) string {
	return filepath.Join(sourceChain(filepath.Dir(p)).final, filepath.Base(p))
}

// maxSymlinkHops bounds a symlink chain walk, like the kernel's ELOOP limit.
const maxSymlinkHops = 40

// readChain is every path reading a source goes through.
type readChain struct {
	lexical string   // the source as declared (absolute, cleaned)
	links   []string // each symlink followed, with its parent dirs resolved
	final   string   // where the bytes are read from
}

// sourceChain walks p one component at a time as reading it would, Lstat-ing
// and Readlink-ing each symlink (relative targets resolve against the link's
// directory) for at most maxSymlinkHops hops. Every symlink on the way is
// recorded, including ones in parent directories and in link targets. Missing
// trailing elements are kept as written, and a dangling symlink is followed to
// its (missing) target, so a source that will exist once something is written
// there still resolves to where those bytes would land.
func sourceChain(p string) readChain {
	p = filepath.Clean(p)
	c := readChain{lexical: p}
	if !filepath.IsAbs(p) {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
	}
	sep := string(filepath.Separator)
	dest := sep
	if !filepath.IsAbs(p) {
		dest = "."
	}
	rest := strings.Split(p, sep)
	hops := 0
	for len(rest) > 0 {
		name := rest[0]
		rest = rest[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			dest = filepath.Dir(dest)
			continue
		}
		next := filepath.Join(dest, name)
		fi, err := os.Lstat(next)
		if err != nil {
			// Missing (or unreadable): keep the rest as written.
			dest = filepath.Join(append([]string{next}, rest...)...)
			break
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			dest = next
			continue
		}
		target, err := os.Readlink(next)
		if err != nil || hops >= maxSymlinkHops {
			dest = filepath.Join(append([]string{next}, rest...)...)
			break
		}
		hops++
		c.links = append(c.links, next)
		if filepath.IsAbs(target) {
			dest = sep
		}
		rest = append(strings.Split(target, sep), rest...)
	}
	c.final = filepath.Clean(dest)
	return c
}

// chainRelation reports how a copy installed at abs (resolved: abs with its
// parent dirs resolved) overlaps a source read through chain, or "" when it
// does not. Being inside an intermediate symlink is not an overlap: a write
// there goes through the link, and where it lands is compared with the final
// target instead.
func chainRelation(abs, resolved string, chain readChain) string {
	if rel := pathRelation(abs, chain.lexical); rel != "" {
		return rel
	}
	for _, l := range chain.links {
		for _, d := range []string{abs, resolved} {
			switch pathRelation(d, l) {
			case "is the same path as":
				return "is a symlink in the chain of"
			case "contains":
				return "contains a symlink in the chain of"
			}
		}
	}
	switch pathRelation(resolved, chain.final) {
	case "is the same path as":
		return "resolves to the same path as"
	case "contains":
		return "resolves to a path containing"
	case "is inside":
		return "resolves to a path inside"
	}
	return ""
}

// pathRelation describes how a relates to b ("is the same path as",
// "contains", "is inside"), or returns "" when they do not overlap.
func pathRelation(a, b string) string {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	sep := string(filepath.Separator)
	switch {
	case la == lb:
		return "is the same path as"
	case strings.HasPrefix(lb, strings.TrimSuffix(la, sep)+sep):
		return "contains"
	case strings.HasPrefix(la, strings.TrimSuffix(lb, sep)+sep):
		return "is inside"
	}
	return ""
}
