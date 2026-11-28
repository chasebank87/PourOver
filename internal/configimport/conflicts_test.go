package configimport

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
)

func copyOutcome(source, target string) ImportOutcome {
	return ImportOutcome{Link: config.FileLink{Source: source, Target: target}}
}

func TestCheckSourceConflicts_NestedInSameImport(t *testing.T) {
	cfg, home := "/cfg", "/home"
	err := CheckSourceConflicts(cfg, home, []ImportOutcome{
		copyOutcome("config/home/zshrc", "~/.zshrc"),
		copyOutcome("config/home", "~/.config/home"),
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "config/home/zshrc (for ~/.zshrc) is inside config/home (for ~/.config/home)") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckSourceConflicts_ExistingOtherDeclaration(t *testing.T) {
	cfg, home := "/cfg", "/home"
	existing := ExistingSources(config.Files{Links: []config.FileLink{{Source: "config/home/zshrc", Target: "~/.zshrc"}}})
	err := CheckSourceConflicts(cfg, home, []ImportOutcome{copyOutcome("config/home", "~/.config/home")}, existing)
	if err == nil || !strings.Contains(err.Error(), "config/home (for ~/.config/home) contains config/home/zshrc (source of link ~/.zshrc)") {
		t.Fatalf("err = %v", err)
	}

	// An existing source under the config dir written as an absolute or ~ path
	// is the same file.
	for _, src := range []string{"/cfg/config/home/zshrc", "~/../cfg/config/home/zshrc"} {
		existing := ExistingSources(config.Files{Managed: []config.ManagedFile{{Source: src, Target: "~/.zshrc"}}})
		if err := CheckSourceConflicts(cfg, home, []ImportOutcome{copyOutcome("config/home", "~/.config/home")}, existing); err == nil {
			t.Fatalf("source %q: want conflict", src)
		}
	}
}

func TestCheckSourceConflicts_Allowed(t *testing.T) {
	cfg, home := "/cfg", "/home"
	t.Setenv("HOME", home) // NormalizeTargetDecl maps /home/.zshrc to ~/.zshrc
	existing := ExistingSources(config.Files{Links: []config.FileLink{
		{Source: "config/home/zshrc", Target: "/home/.zshrc"},
		{Source: "config/nvim", Target: "~/.config/nvim"},
	}})
	cases := map[string][]ImportOutcome{
		// --force re-import of the same declaration replaces its own source.
		"same declaration": {copyOutcome("config/home/zshrc", "~/.zshrc")},
		// Sibling paths sharing a name prefix do not nest.
		"sibling prefix": {copyOutcome("config/nvim-old", "~/.config/nvim-old"), copyOutcome("config/home/zshrc2", "~/.zshrc2")},
		// Nothing is copied, so nothing is replaced.
		"no copy": {
			{Link: config.FileLink{Source: "config/home", Target: "~/.config/home"}, Skipped: true, Note: "config copy already up to date"},
			{Link: config.FileLink{Source: "config/home/bashrc", Target: "~/.bashrc"}, Skipped: true},
		},
		"undeclared": {{Skipped: true, Note: "skipped"}},
	}
	for name, imports := range cases {
		if err := CheckSourceConflicts(cfg, home, imports, existing); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// matchesCopy must not open a FIFO (it would block until a writer appears).
func TestMatchesCopy_FIFONotOpened(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, "live")
	if err := syscall.Mkfifo(live, 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	cfg := filepath.Join(dir, "cfg")
	mustWrite(t, cfg, "", 0o644)

	type res struct {
		same bool
		err  error
	}
	done := make(chan res, 1)
	go func() {
		same, err := matchesCopy(live, cfg)
		done <- res{same, err}
	}()
	select {
	case r := <-done:
		if r.err != nil || r.same {
			t.Fatalf("matchesCopy(fifo) = %v, %v; want false, nil", r.same, r.err)
		}
	case <-time.After(3 * time.Second):
		// Unblock the reader so the goroutine can exit.
		if f, err := os.OpenFile(live, os.O_WRONLY, 0); err == nil {
			f.Close()
		}
		t.Fatal("matchesCopy blocked opening a FIFO")
	}

	// copyFile refuses it too instead of blocking.
	done2 := make(chan error, 1)
	go func() { done2 <- copyFile(live, filepath.Join(dir, "out")) }()
	select {
	case err := <-done2:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("copyFile(fifo) err = %v", err)
		}
	case <-time.After(3 * time.Second):
		if f, err := os.OpenFile(live, os.O_WRONLY, 0); err == nil {
			f.Close()
		}
		t.Fatal("copyFile blocked opening a FIFO")
	}
}
