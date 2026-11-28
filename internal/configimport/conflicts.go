package configimport

import (
	"fmt"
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
// home), case-insensitively since macOS volumes usually are.
func CheckSourceConflicts(cfgDir, home string, imports []ImportOutcome, existing []DeclaredSource) error {
	type entry struct {
		abs    string
		source string
		target string
		copies bool
	}
	var ins []entry
	for _, o := range imports {
		if !o.Declared() {
			continue
		}
		ins = append(ins, entry{
			abs:    resolveDeclSource(cfgDir, home, o.Link.Source),
			source: o.Link.Source,
			target: o.Link.Target,
			copies: o.Copies(),
		})
	}

	var conflicts []string
	for i := range ins {
		for j := i + 1; j < len(ins); j++ {
			a, b := ins[i], ins[j]
			if !a.copies && !b.copies {
				continue
			}
			if rel := pathRelation(a.abs, b.abs); rel != "" {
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
			if rel := pathRelation(a.abs, resolveDeclSource(cfgDir, home, e.Source)); rel != "" {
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
