package config

import (
	"fmt"
	"golang.org/x/text/unicode/norm"
	"os"
	"path/filepath"
	"strings"
)

// ValidationError lists every semantic problem Validate found.
type ValidationError struct {
	Errs []error
}

func (e *ValidationError) Error() string {
	msgs := make([]string, len(e.Errs))
	for i, err := range e.Errs {
		msgs[i] = err.Error()
	}
	return "invalid config: " + strings.Join(msgs, "; ")
}

// Unwrap exposes the individual validation errors.
func (e *ValidationError) Unwrap() []error { return e.Errs }

// Validate checks a decoded manifest for semantic errors. A non-nil result is
// a *ValidationError.
func Validate(m *Manifest) error {
	var errs []error

	errs = append(errs, validatePolicy(m.Policy)...)

	for i, tap := range m.Packages.Taps {
		if err := validatePackageName(tap.Name, fmt.Sprintf("packages.taps[%d]", i+1)); err != nil {
			errs = append(errs, err)
		}
	}
	for i, name := range m.Packages.Formulae {
		if err := validatePackageName(name, fmt.Sprintf("packages.formulae[%d]", i+1)); err != nil {
			errs = append(errs, err)
		}
	}
	for i, name := range m.Packages.Casks {
		if err := validatePackageName(name, fmt.Sprintf("packages.casks[%d]", i+1)); err != nil {
			errs = append(errs, err)
		}
	}
	errs = append(errs, validateMasApps(m.Packages.Mas)...)
	errs = append(errs, validateAutoUpdate(m.Packages.AutoUpdate)...)

	for i, link := range m.Files.Links {
		prefix := fmt.Sprintf("files.links[%d]", i+1)
		if err := validatePathField(link.Source, prefix+".source"); err != nil {
			errs = append(errs, err)
		}
		if err := validatePathField(link.Target, prefix+".target"); err != nil {
			errs = append(errs, err)
		}
		if err := validateTargetFormat(link.Target, prefix+".target"); err != nil {
			errs = append(errs, err)
		}
	}
	for i, file := range m.Files.Managed {
		prefix := fmt.Sprintf("files.managed[%d]", i+1)
		if err := validatePathField(file.Source, prefix+".source"); err != nil {
			errs = append(errs, err)
		}
		if err := validatePathField(file.Target, prefix+".target"); err != nil {
			errs = append(errs, err)
		}
		if err := validateTargetFormat(file.Target, prefix+".target"); err != nil {
			errs = append(errs, err)
		}
	}
	for i, file := range m.Files.Templates {
		prefix := fmt.Sprintf("files.templates[%d]", i+1)
		if err := validatePathField(file.Source, prefix+".source"); err != nil {
			errs = append(errs, err)
		}
		if err := validatePathField(file.Target, prefix+".target"); err != nil {
			errs = append(errs, err)
		}
		if err := validateTargetFormat(file.Target, prefix+".target"); err != nil {
			errs = append(errs, err)
		}
	}
	for i, path := range m.Files.Unlink {
		field := fmt.Sprintf("files.unlink[%d]", i+1)
		if err := validatePathField(path, field); err != nil {
			errs = append(errs, err)
		}
		if err := validateTargetFormat(path, field); err != nil {
			errs = append(errs, err)
		}
	}
	errs = append(errs, validateFileTargetOverlaps(m.Files)...)

	errs = append(errs, validateMacOS(m.MacOS)...)

	if len(errs) == 0 {
		return nil
	}
	return &ValidationError{Errs: errs}
}

func validatePolicy(p Policy) []error {
	var errs []error
	if p.UninstallMode != "" && !isValidUninstallMode(p.UninstallMode) {
		errs = append(errs, fmt.Errorf("policy.uninstall_mode: unknown value %q (want safe, strict, or non_destructive)", p.UninstallMode))
	}
	if p.FileReplace != "" && !isValidFileReplaceMode(p.FileReplace) {
		errs = append(errs, fmt.Errorf("policy.file_replace: unknown value %q (want error, backup, or force)", p.FileReplace))
	}
	if p.FilesMode != "" && !isValidFilesMode(p.FilesMode) {
		errs = append(errs, fmt.Errorf("policy.files_mode: unknown value %q (want safe, strict, or non_destructive)", p.FilesMode))
	}
	return errs
}

func isValidUninstallMode(m UninstallMode) bool {
	switch m {
	case UninstallModeSafe, UninstallModeStrict, UninstallModeNonDestructive:
		return true
	default:
		return false
	}
}

func isValidFileReplaceMode(m FileReplaceMode) bool {
	switch m {
	case FileReplaceError, FileReplaceBackup, FileReplaceMode("force"):
		return true
	default:
		return false
	}
}

func isValidFilesMode(m FilesMode) bool {
	switch m {
	case FilesModeSafe, FilesModeStrict, FilesModeNonDestructive:
		return true
	default:
		return false
	}
}

func validatePackageName(name, field string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return fmt.Errorf("%s: must not be empty", field)
	}
	if trimmed != name {
		return fmt.Errorf("%s: must not have leading/trailing whitespace (got %q)", field, name)
	}
	for _, r := range name {
		if r >= 'A' && r <= 'Z' {
			return fmt.Errorf("%s: %q must be a lowercase Homebrew token (use %q)", field, name, strings.ToLower(name))
		}
	}
	return nil
}

func validateMasApps(apps []MasApp) []error {
	var errs []error
	seenIDs := make(map[int64]string, len(apps))
	seenNames := make(map[string]int64, len(apps))
	for i, app := range apps {
		field := fmt.Sprintf("packages.mas[%d]", i+1)
		name := strings.TrimSpace(app.Name)
		if name == "" {
			errs = append(errs, fmt.Errorf("%s: name must not be empty", field))
		} else if name != app.Name {
			errs = append(errs, fmt.Errorf("%s: name must not have leading/trailing whitespace (got %q)", field, app.Name))
		}
		if app.ID <= 0 {
			errs = append(errs, fmt.Errorf("%s: id must be a positive integer (got %d)", field, app.ID))
		}
		if prev, ok := seenIDs[app.ID]; ok {
			errs = append(errs, fmt.Errorf("%s: duplicate id %d (also used by %q)", field, app.ID, prev))
		} else if app.ID > 0 {
			seenIDs[app.ID] = app.Name
		}
		if app.Name != "" {
			if prevID, ok := seenNames[app.Name]; ok {
				errs = append(errs, fmt.Errorf("%s: duplicate name %q (also id %d)", field, app.Name, prevID))
			} else {
				seenNames[app.Name] = app.ID
			}
		}
	}
	return errs
}

func validateAutoUpdate(cfg AutoUpdate) []error {
	if !cfg.Configured {
		return nil
	}
	var errs []error
	if _, err := ParseAutoUpdateInterval(cfg.Interval); err != nil {
		errs = append(errs, fmt.Errorf("packages.auto_update.interval: %w", err))
	}
	if cfg.Greedy && !cfg.Upgrade {
		errs = append(errs, fmt.Errorf("packages.auto_update.greedy: requires upgrade = true"))
	}
	return errs
}

func validatePathField(value, field string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s: must not be empty", field)
	}
	return nil
}

func validateMacOS(m MacOS) []error {
	var errs []error
	d := m.Defaults
	for section, keys := range d.Sections {
		errs = append(errs, validateCuratedSettings("macos.defaults."+section, section, keys)...)
	}
	for domain, keys := range d.Custom {
		if strings.TrimSpace(domain) == "" {
			errs = append(errs, fmt.Errorf("macos.defaults.custom: domain must not be empty"))
			continue
		}
		for key, val := range keys {
			prefix := fmt.Sprintf("macos.defaults.custom[%s].%s", domain, key)
			if strings.TrimSpace(key) == "" {
				errs = append(errs, fmt.Errorf("%s: key must not be empty", prefix))
			}
			if err := validateSettingValue(val, prefix); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errs
}

func validateCuratedSettings(prefix, section string, keys map[string]SettingValue) []error {
	var errs []error
	for key, val := range keys {
		field := prefix + "." + key
		if strings.TrimSpace(key) == "" {
			errs = append(errs, fmt.Errorf("%s: key must not be empty", prefix))
			continue
		}
		if !IsCuratedKey(section, key) {
			errs = append(errs, fmt.Errorf("%s: unknown curated key %q%s (see docs/macos-defaults.md; use macos.defaults.custom for arbitrary domains)", field, key, didYouMean(key, curatedKeyNames(section))))
			continue
		}
		if err := validateSettingValue(val, field); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

func validateSettingValue(v SettingValue, field string) error {
	switch v.Kind {
	case SettingBool, SettingInt, SettingFloat, SettingString:
		return nil
	case SettingArray:
		for i, p := range v.Array {
			if strings.TrimSpace(p) == "" {
				return fmt.Errorf("%s[%d]: path must not be empty", field, i+1)
			}
		}
		return nil
	case "":
		return fmt.Errorf("%s: missing value kind", field)
	default:
		return fmt.Errorf("%s: unsupported value kind %q", field, v.Kind)
	}
}

// validateTargetFormat rejects a non-empty target that generation would
// refuse: after expanding a leading "~" or "~/" it must be absolute. "rel/a"
// and "$HOME/.x" (no shell expansion happens) fail here, at load and
// `config validate`, instead of at build. Empty targets are reported by
// validatePathField.
func validateTargetFormat(target, field string) error {
	if strings.TrimSpace(target) == "" || isAbsOrTildeTarget(target) {
		return nil
	}
	return fmt.Errorf("%s: target %q must be absolute or start with ~", field, target)
}

// isAbsOrTildeTarget mirrors generation.resolveTarget's expansion: only "~"
// and a "~/" prefix are expanded; anything else must already be absolute.
func isAbsOrTildeTarget(target string) bool {
	return target == "~" || strings.HasPrefix(target, "~/") || filepath.IsAbs(target)
}

// declaredTarget is one files.links / files.managed / files.templates target.
type declaredTarget struct {
	raw      string // as written
	norm     string // see normalizeTarget
	resolved string // norm with symlinked parent directories resolved; see resolveTargetParent
	dirLink  string // when the target itself is a symlink to a directory, where it points (writes go beneath it)
	field    string // e.g. "links[2]"
}

// validateFileTargetOverlaps rejects two file declarations whose targets are
// the same path or where one contains the other (a directory link holding a
// managed file, say): both would write the same file and the result would
// depend on apply order. files.unlink entries are not checked here.
//
// macOS volumes are case-insensitive by default, so targets are compared
// case-insensitively (~/Foo and ~/foo are one file). A target whose parent
// directory is a symlink is also compared by where that parent points, so
// ~/link/x collides with ~/real/x when ~/link -> ~/real. The target's own last
// component is not resolved: apply replaces a symlink there with a file.
func validateFileTargetOverlaps(f Files) []error {
	home, _ := os.UserHomeDir()
	var targets []declaredTarget
	add := func(section string, i int, target string) {
		if strings.TrimSpace(target) == "" || !isAbsOrTildeTarget(target) {
			return // reported as empty or malformed already
		}
		norm := normalizeTarget(target, home)
		targets = append(targets, declaredTarget{
			raw:      target,
			norm:     norm,
			resolved: resolveTargetParent(norm),
			dirLink:  resolveDirLink(norm),
			field:    fmt.Sprintf("%s[%d]", section, i+1),
		})
	}
	for i, l := range f.Links {
		add("links", i, l.Target)
	}
	for i, mf := range f.Managed {
		add("managed", i, mf.Target)
	}
	for i, tf := range f.Templates {
		add("templates", i, tf.Target)
	}

	var errs []error
	for i := 0; i < len(targets); i++ {
		for j := i + 1; j < len(targets); j++ {
			a, b := targets[i], targets[j]
			rel := targetRelation(a.norm, b.norm)
			if rel == "" {
				rel = targetRelation(a.resolved, b.resolved)
			}
			// A directory declared at a symlink writes beneath where the link
			// points, so compare that location too.
			for _, pa := range []string{a.resolved, a.dirLink} {
				for _, pb := range []string{b.resolved, b.dirLink} {
					if rel == "" && pa != "" && pb != "" {
						rel = targetRelation(pa, pb)
					}
				}
			}
			switch rel {
			case "":
				continue
			case "inside":
				a, b, rel = b, a, "contains"
			}
			errs = append(errs, fmt.Errorf("file targets overlap: %s (%s) %s %s (%s)", a.raw, a.field, rel, b.raw, b.field))
		}
	}
	return errs
}

// normalizeTarget expands a leading "~" or "~/" to home (as generation does)
// and cleans the path, so "~/.x" and "/Users/me/.x/" compare equal. Without a
// home directory "~" maps to one shared placeholder. Callers pass only targets
// accepted by isAbsOrTildeTarget.
func normalizeTarget(target, home string) string {
	if home == "" {
		home = "/\x00home"
	}
	if target == "~" {
		return filepath.Clean(home)
	}
	if strings.HasPrefix(target, "~/") {
		return filepath.Join(home, target[2:])
	}
	return filepath.Clean(target)
}

// resolveTargetParent returns the clean absolute target with symlinks in its
// existing parent directories resolved: the deepest existing ancestor of the
// parent goes through filepath.EvalSymlinks and the remaining components are
// appended unchanged. The last component is never resolved. On any error it
// returns target unchanged.
func resolveTargetParent(target string) string {
	if !filepath.IsAbs(target) {
		return target
	}
	dir, base := filepath.Split(target)
	dir = filepath.Clean(dir)
	var rest []string
	for {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			parts := append([]string{real}, rest...)
			return filepath.Join(append(parts, base)...)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return target
		}
		rest = append([]string{filepath.Base(dir)}, rest...)
		dir = parent
	}
}

// resolveDirLink returns where target points when target itself is an
// existing symlink to a directory (a directory declaration there writes into
// that directory), else "".
func resolveDirLink(target string) string {
	if !filepath.IsAbs(target) {
		return ""
	}
	info, err := os.Lstat(target)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return ""
	}
	if st, err := os.Stat(target); err != nil || !st.IsDir() {
		return ""
	}
	real, err := filepath.EvalSymlinks(target)
	if err != nil {
		return ""
	}
	return real
}

// targetRelation compares two clean absolute targets case-insensitively (as
// configimport.pathRelation does) and returns "and" when they are the same
// path, "contains" when a is a strict ancestor of b, "inside" when b is a
// strict ancestor of a, and "" otherwise.
func targetRelation(a, b string) string {
	// APFS treats Unicode-equivalent names (NFC vs NFD) as one file, so
	// normalize before comparing.
	la, lb := strings.ToLower(norm.NFC.String(a)), strings.ToLower(norm.NFC.String(b))
	switch {
	case la == lb:
		return "and"
	case pathContains(la, lb):
		return "contains"
	case pathContains(lb, la):
		return "inside"
	}
	return ""
}

// pathContains reports whether dir is a strict ancestor of path (both clean).
func pathContains(dir, path string) bool {
	if dir == path {
		return false
	}
	if dir == string(filepath.Separator) {
		return strings.HasPrefix(path, dir)
	}
	return strings.HasPrefix(path, dir+string(filepath.Separator))
}
