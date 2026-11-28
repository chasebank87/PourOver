package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/configimport"
	"github.com/chasebank87/PourOver/internal/discovery"
)

// ImportOptions configures importing brew packages and/or file links into config.
type ImportOptions struct {
	ConfigDir  string
	ConfigPath string
	Packages   bool
	Files      bool
	DryRun     bool
	Force      bool
	Home       string              // optional; defaults to os.UserHomeDir
	MasRunner  discovery.MasRunner // nil → NewExecMasRunner for package import

	// FileTargets limits file import to these TargetDecls (or absolute paths).
	// When set, interactive FileSelect and FilesAll are ignored for filtering.
	FileTargets []string
	// FilesAll imports every existing candidate (CI / --files-all).
	FilesAll bool
	// FileSelect optionally filters candidates after discovery (interactive picker).
	// Receives candidates not already skipped as managed (unless Force).
	FileSelect func(candidates []configimport.FileCandidate) ([]configimport.FileCandidate, error)
	// BeforeWrite, when set, runs once every check has passed and right
	// before the config is read for patching and written (never in a dry
	// run). The CLI scaffolds a missing config dir here, so a refused import
	// leaves nothing behind.
	BeforeWrite func() error
}

// ImportFileLine is one discovered file candidate considered for import.
type ImportFileLine struct {
	TargetDecl string
	RelSource  string
	// Note is set when the copy was skipped (e.g. "already in config dir;
	// skipped"); frontends should show it beside the line.
	Note string
}

// SkippedTarget is a requested file target that matched no import
// candidate, with why (e.g. "inside ~/.config/x", "path does not exist").
type SkippedTarget struct {
	Target string
	Reason string
}

// ImportResult is a structured summary for frontends to print.
type ImportResult struct {
	DryRun     bool
	ConfigDir  string
	ConfigPath string

	PackagesDone  bool
	ForceReplace  bool
	PackagesPath  string
	Taps          []string
	Formulae      []string
	Casks         []string
	Mas           []config.MasApp
	AddedTaps     []string
	AddedFormulae []string
	AddedCasks    []string
	AddedMas      []config.MasApp

	FilesDone    bool
	FileLines    []ImportFileLine
	SkippedLinks []string // target decls skipped because already declared (merge mode)
	// SkippedTargets are requested FileTargets that matched no candidate.
	SkippedTargets []SkippedTarget
	Links          []config.FileLink
	AddedLinks     []config.FileLink
	// ImportedLinks are the links this import declared (new or updated).
	ImportedLinks []config.FileLink
	// ReplacedLinks is set when the whole link set was replaced by the
	// imported one (--force --files-all); otherwise links were merged.
	ReplacedLinks bool
	WroteRoot     bool
}

// Import discovers brew packages and/or home config files and writes PourOver config.
// Callers must scaffold a missing config directory before Import when not
// dry-running, either beforehand or from opts.BeforeWrite.
func Import(ctx context.Context, runner discovery.Runner, opts ImportOptions) (ImportResult, error) {
	if !opts.Packages && !opts.Files {
		return ImportResult{}, fmt.Errorf("nothing to import: enable packages and/or files")
	}
	if opts.ConfigDir == "" || opts.ConfigPath == "" {
		return ImportResult{}, fmt.Errorf("config dir and path are required")
	}

	result := ImportResult{
		DryRun:       opts.DryRun,
		ConfigDir:    opts.ConfigDir,
		ConfigPath:   opts.ConfigPath,
		ForceReplace: opts.Force,
	}

	existingLinks := []config.FileLink{}
	var existingSources []configimport.DeclaredSource
	var existingTaps []config.TapSpec
	var existingFormulae, existingCasks []string
	var existingMas []config.MasApp
	masConfigured := false
	var existingAuto config.AutoUpdate
	if _, err := os.Stat(opts.ConfigPath); err == nil {
		// An existing config that fails to load must abort the import: treating
		// it as empty would overwrite packages.lua and drop declarations.
		m, loadErr := config.LoadManifest(opts.ConfigPath)
		if loadErr != nil {
			return ImportResult{}, fmt.Errorf("load existing config %s: %w", opts.ConfigPath, loadErr)
		}
		existingLinks = append([]config.FileLink(nil), m.Files.Links...)
		existingSources = configimport.ExistingSources(m.Files)
		existingTaps = append([]config.TapSpec(nil), m.Packages.Taps...)
		existingFormulae = append([]string(nil), m.Packages.Formulae...)
		existingCasks = append([]string(nil), m.Packages.Casks...)
		existingMas = append([]config.MasApp(nil), m.Packages.Mas...)
		masConfigured = m.Packages.MasConfigured
		existingAuto = m.Packages.AutoUpdate
	} else if !os.IsNotExist(err) {
		return ImportResult{}, fmt.Errorf("stat config %s: %w", opts.ConfigPath, err)
	}

	links := existingLinks
	filesChanged := false
	// Nothing is written until every file copy is staged and the patched
	// pourover.lua has been verified; see commitImport.
	var packagesBody []byte
	var staged []*configimport.StagedFile
	defer func() {
		for _, st := range staged {
			st.Cleanup()
		}
	}()

	if opts.Packages {
		if runner == nil {
			return ImportResult{}, fmt.Errorf("brew runner is required for package import")
		}
		state, err := discovery.DiscoverBrew(ctx, runner)
		if err != nil {
			return ImportResult{}, fmt.Errorf("discover brew: %w", err)
		}
		discoveredTaps := discovery.DeclarableTaps(state.Taps)
		var taps []config.TapSpec
		var formulae, casks []string
		var addedT, addedF, addedC []string
		if opts.Force {
			taps = configimport.ReplaceTapSpecs(existingTaps, discoveredTaps)
			formulae = append([]string(nil), state.FormulaeRequested...)
			casks = append([]string(nil), state.Casks...)
		} else {
			taps, addedT = configimport.MergeTapSpecs(existingTaps, discoveredTaps)
			formulae, addedF = configimport.MergePackageLists(existingFormulae, state.FormulaeRequested)
			casks, addedC = configimport.MergePackageLists(existingCasks, state.Casks)
		}

		mas, addedMas, writeMas, err := importMasApps(ctx, opts, existingMas, masConfigured)
		if err != nil {
			return ImportResult{}, err
		}
		var masForFormat []config.MasApp // nil omits mas key
		if writeMas {
			masForFormat = mas
			if masForFormat == nil {
				masForFormat = []config.MasApp{}
			}
		}

		pkgPath := filepath.Join(opts.ConfigDir, "packages.lua")
		packagesBody = []byte(configimport.FormatPackagesLuaFullWithAutoUpdate(taps, formulae, casks, masForFormat, existingAuto))
		result.PackagesDone = true
		result.PackagesPath = pkgPath
		result.Taps = configimport.TapSpecNames(taps)
		result.Formulae = formulae
		result.Casks = casks
		result.Mas = mas
		result.AddedTaps = addedT
		result.AddedFormulae = addedF
		result.AddedCasks = addedC
		result.AddedMas = addedMas
	}

	if opts.Files {
		home := opts.Home
		if home == "" {
			var err error
			home, err = os.UserHomeDir()
			if err != nil {
				return ImportResult{}, err
			}
		}
		candidates, err := configimport.ExistingImportable(configimport.DefaultHomeCandidates(home))
		if err != nil {
			return ImportResult{}, err
		}
		declared := configimport.LinkTargets(existingLinks)
		skippedTargets := explainUnmatchedTargets(home, opts.FileTargets, candidates)

		var selectable []configimport.FileCandidate
		var skipped []string
		for _, c := range candidates {
			if !opts.Force {
				if _, ok := declared[configimport.NormalizeTargetDecl(c.TargetDecl)]; ok {
					skipped = append(skipped, c.TargetDecl)
					continue
				}
			}
			selectable = append(selectable, c)
		}

		var imported []config.FileLink
		var outcomes []configimport.ImportOutcome
		var lines []ImportFileLine
		var declaredTargets []configimport.FileCandidate
		if len(opts.FileTargets) > 0 && !opts.Force && len(configimport.FilterCandidatesByTargets(selectable, opts.FileTargets)) == 0 {
			// Every requested target is already declared: report it instead of
			// failing with "no matching file targets".
			declaredTargets = configimport.FilterCandidatesByTargets(candidates, opts.FileTargets)
		}
		var chosen []configimport.FileCandidate
		if len(declaredTargets) > 0 {
			for _, c := range declaredTargets {
				lines = append(lines, ImportFileLine{TargetDecl: c.TargetDecl, RelSource: c.RelSource, Note: "already declared; skipped"})
			}
		} else {
			chosen, err = selectFileCandidates(opts, selectable)
			if err != nil {
				if len(opts.FileTargets) > 0 && len(skippedTargets) > 0 {
					reasons := make([]string, 0, len(skippedTargets))
					for _, st := range skippedTargets {
						reasons = append(reasons, st.Target+": "+st.Reason)
					}
					return ImportResult{}, fmt.Errorf("%w (%s)", err, strings.Join(reasons, "; "))
				}
				return ImportResult{}, err
			}
		}

		for _, c := range chosen {
			line := ImportFileLine{TargetDecl: c.TargetDecl, RelSource: c.RelSource}
			var outcome configimport.ImportOutcome
			if opts.DryRun {
				outcome, err = configimport.PreviewImportFile(opts.ConfigDir, c, opts.Force)
			} else {
				var st *configimport.StagedFile
				st, err = configimport.StageImportFile(opts.ConfigDir, c, opts.Force)
				if st != nil {
					staged = append(staged, st)
					outcome = st.Outcome
				}
			}
			if err != nil {
				return ImportResult{}, fmt.Errorf("import %s: %w", c.TargetPath, err)
			}
			line.Note = outcome.Note
			lines = append(lines, line)
			outcomes = append(outcomes, outcome)
			if outcome.Declared() {
				imported = append(imported, outcome.Link)
			}
		}
		replaceAll := opts.Force && opts.FilesAll && len(opts.FileTargets) == 0 && opts.FileSelect == nil
		// Refuse before anything is written when an imported target would
		// overlap one another declaration manages (links are all replaced
		// under replaceAll, so only managed files and templates remain), or
		// when a copy would replace a source another declaration (or another
		// target in this import) uses.
		overlapWith := existingSources
		if replaceAll {
			overlapWith = nil
			for _, e := range existingSources {
				if e.Kind != "link" {
					overlapWith = append(overlapWith, e)
				}
			}
		}
		if err := configimport.CheckTargetOverlaps(home, outcomes, overlapWith); err != nil {
			return ImportResult{}, err
		}
		if err := configimport.CheckSourceConflicts(opts.ConfigDir, home, outcomes, existingSources); err != nil {
			return ImportResult{}, err
		}
		var added []config.FileLink
		if opts.Force {
			// Force replaces the full link set with newly imported plus any
			// previously managed targets that were not re-selected only when
			// FilesAll/explicit selection covers the intended set. Callers that
			// pass FileTargets or FileSelect under --force update only those
			// targets and keep other existing links.
			if replaceAll {
				links = imported
			} else {
				links, added = mergeForceSelectedLinks(existingLinks, imported)
			}
		} else {
			links, added = configimport.MergeFileLinks(existingLinks, imported)
		}
		result.FilesDone = true
		result.FileLines = lines
		result.SkippedLinks = skipped
		result.SkippedTargets = skippedTargets
		result.Links = links
		result.AddedLinks = added
		result.ImportedLinks = imported
		result.ReplacedLinks = replaceAll
		filesChanged = len(imported) > 0 || replaceAll
	}

	if !opts.DryRun && opts.BeforeWrite != nil {
		if err := opts.BeforeWrite(); err != nil {
			return ImportResult{}, err
		}
	}

	var rootBody []byte
	if filesChanged {
		result.WroteRoot = true
		// A dry run validates the patched config too (target overlaps and
		// format), so it refuses exactly what the real import would refuse.
		// A fresh import has no pourover.lua yet; the real run scaffolds it.
		_, statErr := os.Stat(opts.ConfigPath)
		if !opts.DryRun || statErr == nil {
			var err error
			rootBody, err = config.PrepareFilesLinksPatch(opts.ConfigPath, links)
			if err != nil {
				return ImportResult{}, err
			}
		}
	}

	if !opts.DryRun {
		if err := commitImport(opts, packagesBody, staged, rootBody); err != nil {
			return ImportResult{}, err
		}
	}
	return result, nil
}

// commitImport writes packages.lua (when packagesBody is non-nil), moves the
// staged file copies into the config dir, and writes the verified root config
// (when rootBody is non-nil). If any step fails, the steps already done are
// undone so the config dir is left as it was.
func commitImport(opts ImportOptions, packagesBody []byte, staged []*configimport.StagedFile, rootBody []byte) (err error) {
	var undo []func() error
	defer func() {
		if err == nil {
			return
		}
		for i := len(undo) - 1; i >= 0; i-- {
			if uerr := undo[i](); uerr != nil {
				err = fmt.Errorf("%w; rollback: %v", err, uerr)
			}
		}
	}()

	if packagesBody != nil {
		pkgPath := filepath.Join(opts.ConfigDir, "packages.lua")
		prev, readErr := os.ReadFile(pkgPath)
		hadPrev := readErr == nil
		if readErr != nil && !os.IsNotExist(readErr) {
			return fmt.Errorf("read %s: %w", pkgPath, readErr)
		}
		if err := config.WriteFileAtomic(pkgPath, packagesBody); err != nil {
			return fmt.Errorf("write %s: %w", pkgPath, err)
		}
		undo = append(undo, func() error {
			if hadPrev {
				return config.WriteFileAtomic(pkgPath, prev)
			}
			return os.Remove(pkgPath)
		})
	}
	for _, st := range staged {
		if err := st.Install(); err != nil {
			return fmt.Errorf("import %s: %w", st.Outcome.Link.Source, err)
		}
		undo = append(undo, st.Revert)
	}
	if rootBody != nil {
		if err := config.WriteFileAtomic(opts.ConfigPath, rootBody); err != nil {
			return fmt.Errorf("write %s: %w", opts.ConfigPath, err)
		}
	}
	return nil
}

func selectFileCandidates(opts ImportOptions, selectable []configimport.FileCandidate) ([]configimport.FileCandidate, error) {
	if len(opts.FileTargets) > 0 {
		chosen := configimport.FilterCandidatesByTargets(selectable, opts.FileTargets)
		if len(chosen) == 0 {
			return nil, fmt.Errorf("no matching file targets among %s", countNoun(len(selectable), "candidate", "candidates"))
		}
		return chosen, nil
	}
	if opts.FileSelect != nil {
		return opts.FileSelect(selectable)
	}
	if opts.FilesAll {
		return selectable, nil
	}
	// No selection strategy: import nothing rather than silently owning ~/.config.
	if len(selectable) == 0 {
		return nil, nil
	}
	return nil, fmt.Errorf("file import requires --target, --files-all, or an interactive selection")
}

// explainUnmatchedTargets says why each requested target that matches no
// existing candidate was left out: it lies inside another requested target,
// the path does not exist, or it is not an import candidate (only home
// dotfiles and ~/.config/<app> entries are).
func explainUnmatchedTargets(home string, targets []string, candidates []configimport.FileCandidate) []SkippedTarget {
	if len(targets) == 0 {
		return nil
	}
	matched := configimport.FilterCandidatesByTargets(candidates, targets)
	seen := map[string]bool{}
	var out []SkippedTarget
	for _, t := range targets {
		t = strings.TrimSpace(t)
		norm := configimport.NormalizeTargetDecl(t)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		if len(configimport.FilterCandidatesByTargets(candidates, []string{t})) > 0 {
			continue
		}
		reason := ""
		for _, c := range matched {
			if outer := configimport.NormalizeTargetDecl(c.TargetDecl); strings.HasPrefix(norm, outer+"/") {
				reason = "inside " + c.TargetDecl
				break
			}
		}
		if reason == "" {
			reason = "not an import candidate"
			abs := filepath.FromSlash(norm)
			if norm == "~" || strings.HasPrefix(norm, "~/") {
				abs = filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(norm, "~")))
			}
			if filepath.IsAbs(abs) {
				if _, err := os.Lstat(abs); os.IsNotExist(err) {
					reason = "path does not exist"
				}
			}
		}
		out = append(out, SkippedTarget{Target: norm, Reason: reason})
	}
	return out
}

// mergeForceSelectedLinks updates or inserts imported links while keeping other
// existing declarations (used when --force applies to a subset).
// Targets are compared after NormalizeTargetDecl.
func mergeForceSelectedLinks(existing, imported []config.FileLink) (all, added []config.FileLink) {
	byTarget := make(map[string]config.FileLink, len(existing))
	order := make([]string, 0, len(existing)+len(imported))
	for _, l := range existing {
		key := configimport.NormalizeTargetDecl(l.Target)
		if _, ok := byTarget[key]; !ok {
			order = append(order, key)
		}
		byTarget[key] = l
	}
	for _, l := range imported {
		key := configimport.NormalizeTargetDecl(l.Target)
		if _, ok := byTarget[key]; !ok {
			order = append(order, key)
			added = append(added, l)
		}
		byTarget[key] = l
	}
	all = make([]config.FileLink, 0, len(order))
	for _, t := range order {
		all = append(all, byTarget[t])
	}
	return all, added
}

// importMasApps discovers installed Mac App Store apps and merges or replaces
// them per Force. When mas is missing from PATH, MAS is soft-skipped: brew
// packages still import, and any existing configured mas list is preserved.
func importMasApps(ctx context.Context, opts ImportOptions, existing []config.MasApp, configured bool) (mas, added []config.MasApp, writeMas bool, err error) {
	masRunner := opts.MasRunner
	if masRunner == nil {
		masRunner = discovery.NewExecMasRunner()
	}
	state, err := discovery.DiscoverMas(ctx, masRunner)
	if err != nil {
		if discovery.IsMasNotFound(err) {
			if configured {
				return existing, nil, true, nil
			}
			return nil, nil, false, nil
		}
		return nil, nil, false, fmt.Errorf("discover mas: %w", err)
	}

	discovered := make([]config.MasApp, 0, len(state.Apps))
	for _, app := range state.Apps {
		discovered = append(discovered, config.MasApp{Name: app.Name, ID: app.ID})
	}

	if opts.Force {
		mas = append([]config.MasApp(nil), discovered...)
		writeMas = configured || len(mas) > 0
		return mas, nil, writeMas, nil
	}

	mas, added = configimport.MergeMasApps(existing, discovered)
	writeMas = configured || len(mas) > 0
	return mas, added, writeMas, nil
}

// UnmanageFilesOptions configures dropping file links without deleting live paths.
type UnmanageFilesOptions struct {
	ConfigPath string
	StateDir   string
	Targets    []string // TargetDecl or absolute paths
}

// UnmanageFilesResult summarizes what was removed from config/ownership.
type UnmanageFilesResult struct {
	RemovedLinks []config.FileLink
	ClearedOwned []string
}

// UnmanageFiles removes files.links entries for the given targets, clears matching
// owned_files entries (including paths under a directory link), and leaves live
// disk and ~/.pourover source copies untouched.
func UnmanageFiles(opts UnmanageFilesOptions) (UnmanageFilesResult, error) {
	var out UnmanageFilesResult
	if opts.ConfigPath == "" {
		return out, fmt.Errorf("config path is required")
	}
	if len(opts.Targets) == 0 {
		return out, fmt.Errorf("at least one target is required")
	}
	m, err := config.LoadManifest(opts.ConfigPath)
	if err != nil {
		return out, err
	}

	want := make(map[string]struct{}, len(opts.Targets))
	for _, t := range opts.Targets {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		want[configimport.NormalizeTargetDecl(t)] = struct{}{}
	}

	var kept []config.FileLink
	var removed []config.FileLink
	for _, link := range m.Files.Links {
		decl := configimport.NormalizeTargetDecl(link.Target)
		if _, ok := want[decl]; ok {
			removed = append(removed, link)
			continue
		}
		kept = append(kept, link)
	}
	if len(removed) == 0 {
		return out, fmt.Errorf("no managed files.links matched the given targets")
	}
	if err := config.PatchFilesLinksFile(opts.ConfigPath, kept); err != nil {
		return out, err
	}
	out.RemovedLinks = removed

	if opts.StateDir == "" {
		return out, nil
	}
	cleared, err := clearOwnedForRemovedLinks(opts.StateDir, removed)
	if err != nil {
		return out, err
	}
	out.ClearedOwned = cleared
	return out, nil
}
