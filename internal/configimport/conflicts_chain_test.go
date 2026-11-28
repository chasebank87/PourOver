package configimport

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/config"
)

// Sol's scenario: managed source alias -> config/home/zshrc -> vault/zshrc.
// The import destination config/home/zshrc is an intermediate hop of alias's
// chain, not its final target, but replacing it changes what alias reads.
func TestCheckSourceConflicts_IntermediateSymlinkHop(t *testing.T) {
	cfg, home := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(cfg, "vault", "zshrc"), "old\n", 0o644)
	mustSymlink(t, "../../vault/zshrc", filepath.Join(cfg, "config", "home", "zshrc"))
	mustSymlink(t, "config/home/zshrc", filepath.Join(cfg, "alias"))

	existing := ExistingSources(config.Files{
		Links:   []config.FileLink{{Source: "config/home/zshrc", Target: "~/.zshrc"}},
		Managed: []config.ManagedFile{{Source: "alias", Target: "~/.zsh-alias"}},
	})
	err := CheckSourceConflicts(cfg, home, []ImportOutcome{copyOutcome("config/home/zshrc", "~/.zshrc")}, existing)
	if err == nil || !strings.Contains(err.Error(), "config/home/zshrc (for ~/.zshrc) is a symlink in the chain of alias (source of managed ~/.zsh-alias)") {
		t.Fatalf("err = %v", err)
	}

	// Replacing a directory that holds an intermediate hop conflicts too.
	err = CheckSourceConflicts(cfg, home, []ImportOutcome{copyOutcome("config/home", "~/.config/home")}, existing)
	if err == nil || !strings.Contains(err.Error(), "config/home (for ~/.config/home) contains config/home/zshrc (source of link ~/.zshrc)") ||
		!strings.Contains(err.Error(), "contains a symlink in the chain of alias") {
		t.Fatalf("dir: err = %v", err)
	}
}

// A hop through a symlinked directory inside a link target is recorded too.
func TestCheckSourceConflicts_HopThroughDirSymlink(t *testing.T) {
	cfg, home := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(cfg, "vault", "zshrc"), "old\n", 0o644)
	mustSymlink(t, "../../vault/zshrc", filepath.Join(cfg, "config", "home", "zshrc"))
	mustSymlink(t, "config/home", filepath.Join(cfg, "d"))
	mustSymlink(t, "d/zshrc", filepath.Join(cfg, "alias"))
	existing := ExistingSources(config.Files{Managed: []config.ManagedFile{{Source: "alias", Target: "~/.zsh-alias"}}})
	if err := CheckSourceConflicts(cfg, home, []ImportOutcome{copyOutcome("config/home/zshrc", "~/.zshrc")}, existing); err == nil {
		t.Fatal("want conflict for a hop reached through a dir symlink")
	}
	// Writing beside the hop, through the directory symlink, is not.
	if err := CheckSourceConflicts(cfg, home, []ImportOutcome{copyOutcome("d/bashrc", "~/.bashrc")}, existing); err != nil {
		t.Fatal(err)
	}
}

func TestSourceChain_BoundedLoop(t *testing.T) {
	cfg := t.TempDir()
	mustSymlink(t, "b", filepath.Join(cfg, "a"))
	mustSymlink(t, "a", filepath.Join(cfg, "b"))
	c := sourceChain(filepath.Join(cfg, "a"))
	if len(c.links) != maxSymlinkHops {
		t.Fatalf("links = %d, want %d", len(c.links), maxSymlinkHops)
	}
}

// An uncopied outcome whose source leaf is a symlink keeps reading through
// it, so another copy in the same import must not replace its target.
func TestCheckSourceConflicts_SkippedSymlinkLeafInSameImport(t *testing.T) {
	cfg, home := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(cfg, "config", "home", "zshrc"), "old\n", 0o644)
	mustSymlink(t, "zshrc", filepath.Join(cfg, "config", "home", "zprofile"))
	skipped := ImportOutcome{Link: config.FileLink{Source: "config/home/zprofile", Target: "~/.zprofile"}, Skipped: true, Note: "already in config dir; skipped"}

	for _, imports := range [][]ImportOutcome{
		{skipped, copyOutcome("config/home/zshrc", "~/.zshrc")},
		{copyOutcome("config/home/zshrc", "~/.zshrc"), skipped},
	} {
		err := CheckSourceConflicts(cfg, home, imports, nil)
		if err == nil || !strings.Contains(err.Error(), "config/home/zshrc (for ~/.zshrc) resolves to the same path as config/home/zprofile (for ~/.zprofile), both in this import") {
			t.Fatalf("err = %v", err)
		}
	}

	// Both copied: the symlink at zprofile is replaced, so no conflict.
	if err := CheckSourceConflicts(cfg, home, []ImportOutcome{
		copyOutcome("config/home/zprofile", "~/.zprofile"), copyOutcome("config/home/zshrc", "~/.zshrc"),
	}, nil); err != nil {
		t.Fatal(err)
	}
}
