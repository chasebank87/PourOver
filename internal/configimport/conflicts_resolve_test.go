package configimport

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/config"
)

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// ~/.zprofile's source "alias" is a symlink (inside the config dir) to
// config/home/zshrc: a forced re-import of ~/.zshrc would replace the bytes
// both declarations read, so it is refused even though ~/.zshrc's own
// declaration may replace its source.
func TestCheckSourceConflicts_SymlinkAliasToDestination(t *testing.T) {
	cfg, home := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(cfg, "config", "home", "zshrc"), "shared\n", 0o644)
	mustSymlink(t, "config/home/zshrc", filepath.Join(cfg, "alias"))

	for name, links := range map[string][]config.FileLink{
		"zshrc declared":   {{Source: "config/home/zshrc", Target: "~/.zshrc"}, {Source: "alias", Target: "~/.zprofile"}},
		"zshrc undeclared": {{Source: "alias", Target: "~/.zprofile"}},
	} {
		existing := ExistingSources(config.Files{Links: links})
		err := CheckSourceConflicts(cfg, home, []ImportOutcome{copyOutcome("config/home/zshrc", "~/.zshrc")}, existing)
		if err == nil || !strings.Contains(err.Error(), "config/home/zshrc (for ~/.zshrc) resolves to the same path as alias (source of link ~/.zprofile)") {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
}

func TestCheckSourceConflicts_ResolvedNesting(t *testing.T) {
	cfg, home := t.TempDir(), t.TempDir()

	// An existing source that is a symlink to a directory containing the
	// destination.
	mustWrite(t, filepath.Join(cfg, "config", "home", "zshrc"), "x\n", 0o644)
	mustSymlink(t, "config/home", filepath.Join(cfg, "homedir"))
	existing := ExistingSources(config.Files{Managed: []config.ManagedFile{{Source: "homedir", Target: "~/.home"}}})
	err := CheckSourceConflicts(cfg, home, []ImportOutcome{copyOutcome("config/home/zshrc", "~/.zshrc")}, existing)
	if err == nil || !strings.Contains(err.Error(), "config/home/zshrc (for ~/.zshrc) resolves to a path inside homedir (source of managed ~/.home)") {
		t.Fatalf("dir alias: err = %v", err)
	}

	// The destination's parent is a symlink into another declaration's tree.
	cfg2 := t.TempDir()
	mustWrite(t, filepath.Join(cfg2, "shared", "zshrc"), "x\n", 0o644)
	mustSymlink(t, "../shared", filepath.Join(cfg2, "config", "home"))
	existing = ExistingSources(config.Files{Links: []config.FileLink{{Source: "shared/zshrc", Target: "~/.zshenv"}}})
	if err := CheckSourceConflicts(cfg2, home, []ImportOutcome{copyOutcome("config/home/zshrc", "~/.zshrc")}, existing); err == nil {
		t.Fatal("symlinked destination parent: want conflict")
	}

	// A dangling alias to a destination that does not exist yet.
	cfg3 := t.TempDir()
	mustSymlink(t, "config/home/zshrc", filepath.Join(cfg3, "alias"))
	existing = ExistingSources(config.Files{Links: []config.FileLink{{Source: "alias", Target: "~/.zprofile"}}})
	if err := CheckSourceConflicts(cfg3, home, []ImportOutcome{copyOutcome("config/home/zshrc", "~/.zshrc")}, existing); err == nil {
		t.Fatal("dangling alias: want conflict")
	}
}

// Installing a copy renames over a symlink at the destination instead of
// writing through it, so the symlink's target is not a conflict.
func TestCheckSourceConflicts_DestinationSymlinkIsReplacedNotFollowed(t *testing.T) {
	cfg, home := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(cfg, "other", "bashrc"), "x\n", 0o644)
	mustSymlink(t, "../../other/bashrc", filepath.Join(cfg, "config", "home", "bashrc"))
	existing := ExistingSources(config.Files{Links: []config.FileLink{{Source: "other/bashrc", Target: "~/.bash_profile"}}})
	if err := CheckSourceConflicts(cfg, home, []ImportOutcome{copyOutcome("config/home/bashrc", "~/.bashrc")}, existing); err != nil {
		t.Fatal(err)
	}
}

func TestCheckTargetOverlaps(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	existing := ExistingSources(config.Files{
		Links:   []config.FileLink{{Source: "config/app/a.conf", Target: "~/.config/app/a.conf"}, {Source: "config/home/zshrc", Target: "~/.zshrc"}},
		Managed: []config.ManagedFile{{Source: "config/gitconfig", Target: filepath.Join(home, ".gitconfig")}},
	})

	err := CheckTargetOverlaps(home, []ImportOutcome{copyOutcome("config/app", "~/.config/app")}, existing)
	if err == nil || !strings.Contains(err.Error(), "~/.config/app (this import) contains ~/.config/app/a.conf (declared link target)") ||
		!strings.Contains(err.Error(), "pourover files unmanage ~/.config/app/a.conf") ||
		!strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("ancestor: err = %v", err)
	}

	// A declared but uncopied outcome still adds a declaration.
	err = CheckTargetOverlaps(home, []ImportOutcome{{Link: config.FileLink{Source: "config/home/gitconfig", Target: "~/.gitconfig"}, Skipped: true}}, existing)
	if err == nil || !strings.Contains(err.Error(), "is the same path as "+filepath.Join(home, ".gitconfig")+" (declared managed target)") ||
		!strings.Contains(err.Error(), "files.managed/files.templates") {
		t.Fatalf("managed same target: err = %v", err)
	}

	for name, o := range map[string]ImportOutcome{
		"same link (--force)": copyOutcome("config/home/zshrc", "~/.zshrc"),
		"sibling prefix":      copyOutcome("config/app2", "~/.config/app2"),
		"undeclared":          {Skipped: true, Note: "skipped"},
	} {
		if err := CheckTargetOverlaps(home, []ImportOutcome{o}, existing); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
