package commands

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/spf13/cobra"
)

func importTestCmd(t *testing.T, configPath string) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	root := &cobra.Command{Use: "pourover"}
	root.PersistentFlags().String("config", "", "")
	root.PersistentFlags().Bool("verbose", false, "")
	if err := root.PersistentFlags().Set("config", configPath); err != nil {
		t.Fatal(err)
	}
	cmd := NewImportCmd()
	root.AddCommand(cmd)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	return cmd, &out
}

// A fresh import that is refused must not leave a scaffolded config dir
// behind its "nothing was changed" message.
func TestRunImport_RefusedFreshImportDoesNotScaffold(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("z\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".config", "home"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".config", "home", "settings"), []byte("s\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgDir := filepath.Join(home, ".pourover")
	configPath := filepath.Join(cfgDir, "pourover.lua")

	cmd, _ := importTestCmd(t, configPath)
	err := runImport(cmd, importFlags{files: true, targets: []string{"~/.zshrc", "~/.config/home"}})
	if err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("err = %v, want refusal", err)
	}
	if _, err := os.Lstat(cfgDir); !os.IsNotExist(err) {
		t.Fatalf("refused import scaffolded %s: %v", cfgDir, err)
	}
	entries, _ := os.ReadDir(home)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".pourover-import-") {
			t.Fatalf("leftover stage dir %s", e.Name())
		}
	}

	// A passing fresh import still scaffolds and declares the link.
	cmd, out := importTestCmd(t, configPath)
	if err := runImport(cmd, importFlags{files: true, targets: []string{"~/.zshrc"}}); err != nil {
		t.Fatal(err)
	}
	m, err := config.LoadManifest(configPath)
	if err != nil {
		t.Fatalf("load scaffolded config: %v\n%s", err, out)
	}
	if len(m.Files.Links) != 1 || m.Files.Links[0] != (config.FileLink{Source: "config/home/zshrc", Target: "~/.zshrc"}) {
		t.Fatalf("links = %+v", m.Files.Links)
	}
	if got := readFileString(t, filepath.Join(cfgDir, "config", "home", "zshrc")); got != "z\n" {
		t.Fatalf("zshrc copy = %q", got)
	}
}

func readFileString(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPrintImportResult_PluralizesPackageCounts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	r := importResultFixture(home)
	r.Taps, r.AddedTaps = []string{"a/b"}, []string{"a/b"}
	r.Formulae, r.AddedFormulae = []string{"git", "fzf"}, []string{"fzf"}
	r.Casks = []string{"iterm2"}
	var out bytes.Buffer
	printImportResult(&out, io.Discard, false, r)
	if got := out.String(); !strings.Contains(got, "packages: +1 tap, +1 formula, +0 casks, +0 mas apps (total 1 tap, 2 formulae, 1 cask, 0 mas apps)") {
		t.Fatalf("merge output:\n%s", got)
	}

	r.ForceReplace = true
	out.Reset()
	printImportResult(&out, io.Discard, false, r)
	if got := out.String(); !strings.Contains(got, "packages: replace with 1 tap, 2 formulae, 1 cask, 0 mas apps ->") {
		t.Fatalf("force output:\n%s", got)
	}
}
