package configimport

import (
	"sort"
	"strings"

	"github.com/chasebank87/PourOver/internal/config"
)

// MergePackageLists returns the sorted unique union of existing and discovered
// package names, plus the names that were newly added from discovered.
func MergePackageLists(existing, discovered []string) (merged, added []string) {
	seen := make(map[string]struct{}, len(existing)+len(discovered))
	for _, name := range existing {
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		merged = append(merged, name)
	}
	for _, name := range discovered {
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		merged = append(merged, name)
		added = append(added, name)
	}
	sort.Strings(merged)
	sort.Strings(added)
	return merged, added
}

// MergeTapSpecs keeps every existing tap declaration exactly as declared
// (including trusted = false and custom url) and appends discovered tap names
// that are not already declared, using the default declaration (trusted, no
// url). Names match case-insensitively, as Homebrew tap names do. Merged is
// sorted by Name; added lists the newly declared names, sorted.
func MergeTapSpecs(existing []config.TapSpec, discovered []string) (merged []config.TapSpec, added []string) {
	seen := make(map[string]struct{}, len(existing)+len(discovered))
	for _, tap := range existing {
		key := strings.ToLower(strings.TrimSpace(tap.Name))
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		merged = append(merged, tap)
	}
	for _, name := range discovered {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		merged = append(merged, config.TapSpec{Name: name, Trusted: true})
		added = append(added, name)
	}
	sortTapSpecs(merged)
	sort.Strings(added)
	return merged, added
}

// ReplaceTapSpecs returns the discovered taps as declarations (the --force
// set), reusing an existing declaration's trusted/url fields when that tap is
// still discovered.
func ReplaceTapSpecs(existing []config.TapSpec, discovered []string) []config.TapSpec {
	byName := make(map[string]config.TapSpec, len(existing))
	for _, tap := range existing {
		key := strings.ToLower(strings.TrimSpace(tap.Name))
		if _, ok := byName[key]; !ok && key != "" {
			byName[key] = tap
		}
	}
	seen := make(map[string]struct{}, len(discovered))
	var out []config.TapSpec
	for _, name := range discovered {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		if tap, ok := byName[key]; ok {
			out = append(out, tap)
			continue
		}
		out = append(out, config.TapSpec{Name: name, Trusted: true})
	}
	sortTapSpecs(out)
	return out
}

// TapSpecNames returns the Name of each tap declaration in order.
func TapSpecNames(taps []config.TapSpec) []string {
	if taps == nil {
		return nil
	}
	out := make([]string, len(taps))
	for i, tap := range taps {
		out[i] = tap.Name
	}
	return out
}

func sortTapSpecs(taps []config.TapSpec) {
	sort.SliceStable(taps, func(i, j int) bool { return taps[i].Name < taps[j].Name })
}

// MergeMasApps returns the union of existing and discovered MAS apps keyed by ID.
// When an ID is already present, the existing Name is kept. Added lists only
// newly discovered IDs. Both slices are sorted by ID.
func MergeMasApps(existing, discovered []config.MasApp) (merged, added []config.MasApp) {
	seen := make(map[int64]struct{}, len(existing)+len(discovered))
	for _, app := range existing {
		if app.ID == 0 {
			continue
		}
		if _, ok := seen[app.ID]; ok {
			continue
		}
		seen[app.ID] = struct{}{}
		merged = append(merged, app)
	}
	for _, app := range discovered {
		if app.ID == 0 {
			continue
		}
		if _, ok := seen[app.ID]; ok {
			continue
		}
		seen[app.ID] = struct{}{}
		merged = append(merged, app)
		added = append(added, app)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].ID < merged[j].ID })
	sort.Slice(added, func(i, j int) bool { return added[i].ID < added[j].ID })
	return merged, added
}

// MergeFileLinks keeps existing links in order, then appends imported links
// whose Target is not already declared (new targets sorted by Target).
// Targets are compared after NormalizeTargetDecl, so "/Users/me/.zshrc" and
// "~/.zshrc" are the same target.
func MergeFileLinks(existing, imported []config.FileLink) (merged, added []config.FileLink) {
	seen := make(map[string]struct{}, len(existing)+len(imported))
	for _, link := range existing {
		key := NormalizeTargetDecl(link.Target)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		merged = append(merged, link)
	}
	var newOnes []config.FileLink
	for _, link := range imported {
		key := NormalizeTargetDecl(link.Target)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		newOnes = append(newOnes, link)
	}
	sort.Slice(newOnes, func(i, j int) bool {
		return newOnes[i].Target < newOnes[j].Target
	})
	added = newOnes
	merged = append(merged, newOnes...)
	return merged, added
}

// LinkTargets returns the set of link targets for quick membership checks,
// keyed by NormalizeTargetDecl (look candidates up the same way).
func LinkTargets(links []config.FileLink) map[string]struct{} {
	out := make(map[string]struct{}, len(links))
	for _, link := range links {
		if key := NormalizeTargetDecl(link.Target); key != "" {
			out[key] = struct{}{}
		}
	}
	return out
}
