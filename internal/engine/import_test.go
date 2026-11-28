package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/config"
)

// tapBrewRunner reports a fixed `brew tap` list and defers everything else to
// stubBrewRunner.
type tapBrewRunner struct {
	stubBrewRunner
	taps string
}

func (r *tapBrewRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	if len(args) == 1 && args[0] == "tap" {
		return []byte(r.taps), nil
	}
	return r.stubBrewRunner.Run(ctx, args...)
}

func writeImportConfig(t *testing.T, cfgDir, packagesLua string) string {
	t.Helper()
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "packages.lua"), []byte(packagesLua), 0o644); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(cfgDir, "pourover.lua")
	root := `local packages = require("packages")
return {
  packages = packages,
  files = { links = {} },
  policy = { uninstall_mode = "safe" },
}
`
	if err := os.WriteFile(configPath, []byte(root), 0o644); err != nil {
		t.Fatal(err)
	}
	return configPath
}

func TestImport_PackagesMergePreservesTapDeclarations(t *testing.T) {
	for _, force := range []bool{false, true} {
		cfgDir := t.TempDir()
		configPath := writeImportConfig(t, cfgDir, `return {
  taps = {
    { name = "acme/private", trusted = false, url = "git@example.com:acme/homebrew-private.git" },
    { name = "acme/mirror", url = "https://example.com/mirror.git" },
  },
  formulae = { "git" },
  casks = {},
}
`)
		runner := &tapBrewRunner{
			stubBrewRunner: stubBrewRunner{formulae: "git\n"},
			taps:           "homebrew/core\nacme/private\nacme/mirror\noven-sh/bun\n",
		}
		result, err := Import(context.Background(), runner, ImportOptions{
			ConfigDir:  cfgDir,
			ConfigPath: configPath,
			Packages:   true,
			Force:      force,
			MasRunner:  &stubMasRunner{err: &exec.Error{Name: "mas", Err: exec.ErrNotFound}},
		})
		if err != nil {
			t.Fatalf("force=%v: %v", force, err)
		}
		if !force && (len(result.AddedTaps) != 1 || result.AddedTaps[0] != "oven-sh/bun") {
			t.Fatalf("AddedTaps = %v", result.AddedTaps)
		}
		m, err := config.LoadManifest(configPath)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]config.TapSpec{}
		for _, tap := range m.Packages.Taps {
			got[tap.Name] = tap
		}
		want := []config.TapSpec{
			{Name: "acme/private", Trusted: false, URL: "git@example.com:acme/homebrew-private.git"},
			{Name: "acme/mirror", Trusted: true, URL: "https://example.com/mirror.git"},
			{Name: "oven-sh/bun", Trusted: true},
		}
		if len(got) != len(want) {
			t.Fatalf("force=%v taps = %#v", force, m.Packages.Taps)
		}
		for _, w := range want {
			if got[w.Name] != w {
				t.Fatalf("force=%v tap %q = %#v, want %#v", force, w.Name, got[w.Name], w)
			}
		}
	}
}

func TestImport_InvalidExistingConfigAborts(t *testing.T) {
	cases := map[string]string{
		"syntax":     "local packages = require(\"packages\")\nreturn {\n",
		"validation": "return { policy = { uninstall_mode = \"bogus\" } }\n",
	}
	for name, root := range cases {
		t.Run(name, func(t *testing.T) {
			cfgDir := t.TempDir()
			pkgBody := "return { formulae = { \"git\", \"neofetch\" }, casks = {} }\n"
			configPath := writeImportConfig(t, cfgDir, pkgBody)
			if err := os.WriteFile(configPath, []byte(root), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := config.LoadManifest(configPath); err == nil {
				t.Fatal("fixture must fail to load")
			}
			runner := &stubBrewRunner{formulae: "git\n"}
			_, err := Import(context.Background(), runner, ImportOptions{
				ConfigDir:  cfgDir,
				ConfigPath: configPath,
				Packages:   true,
				MasRunner:  &stubMasRunner{err: &exec.Error{Name: "mas", Err: exec.ErrNotFound}},
			})
			if err == nil || !strings.Contains(err.Error(), "load existing config") {
				t.Fatalf("err = %v, want load error", err)
			}
			data, rerr := os.ReadFile(filepath.Join(cfgDir, "packages.lua"))
			if rerr != nil || string(data) != pkgBody {
				t.Fatalf("packages.lua changed: %q err=%v", data, rerr)
			}
		})
	}
}

func TestImport_FilesLeaveLiveTreeUntouched(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".pourover")
	configPath := writeImportConfig(t, cfgDir, "return { formulae = {}, casks = {} }\n")
	nvim := filepath.Join(home, ".config", "nvim")
	if err := os.MkdirAll(filepath.Join(nvim, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nvim, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nvim, "init.lua"), []byte("-- nvim\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(nvim)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := Import(context.Background(), nil, ImportOptions{
		ConfigDir:   cfgDir,
		ConfigPath:  configPath,
		Files:       true,
		Home:        home,
		FileTargets: []string{"~/.config/nvim"},
	}); err != nil {
		t.Fatal(err)
	}

	after, err := os.Stat(nvim)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Fatal("live ~/.config/nvim was replaced")
	}
	if _, err := os.Stat(filepath.Join(nvim, ".git", "HEAD")); err != nil {
		t.Fatalf("live .git lost: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "config", "nvim", "init.lua")); err != nil {
		t.Fatalf("config copy missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "config", "nvim", ".git")); !os.IsNotExist(err) {
		t.Fatalf("config copy has .git, err=%v", err)
	}
}
