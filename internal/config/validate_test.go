package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadManifest_InvalidPolicy(t *testing.T) {
	path := filepath.Join("..", "..", "test", "fixtures", "config", "invalid", "invalid_policy.lua")
	_, err := LoadManifest(path)
	assertLoadErrorContains(t, err, "policy.uninstall_mode")
}

func TestLoadManifest_EmptyFormula(t *testing.T) {
	path := filepath.Join("..", "..", "test", "fixtures", "config", "invalid", "empty_formula.lua")
	_, err := LoadManifest(path)
	assertLoadErrorContains(t, err, "packages.formulae[2]")
}

func TestLoadManifest_EmptyLinkTarget(t *testing.T) {
	path := filepath.Join("..", "..", "test", "fixtures", "config", "invalid", "empty_link_target.lua")
	_, err := LoadManifest(path)
	assertLoadErrorContains(t, err, "files.links[1].target")
}

func TestLoadManifest_EmptyTemplateSource(t *testing.T) {
	path := filepath.Join("..", "..", "test", "fixtures", "config", "invalid", "empty_template_source.lua")
	_, err := LoadManifest(path)
	assertLoadErrorContains(t, err, "files.templates[1].source")
}

func TestLoadManifest_EmptyUnlinkPath(t *testing.T) {
	path := filepath.Join("..", "..", "test", "fixtures", "config", "invalid", "empty_unlink.lua")
	_, err := LoadManifest(path)
	assertLoadErrorContains(t, err, "files.unlink[1]")
}

func TestValidate_UnknownUninstallMode(t *testing.T) {
	err := Validate(&Manifest{
		Policy: Policy{UninstallMode: UninstallMode("bogus")},
	})
	if err == nil || !strings.Contains(err.Error(), "policy.uninstall_mode") {
		t.Fatalf("Validate() = %v, want uninstall_mode error", err)
	}
}

func TestValidate_UnknownFileReplace(t *testing.T) {
	err := Validate(&Manifest{
		Policy: Policy{UninstallMode: UninstallModeSafe, FileReplace: FileReplaceMode("wipe")},
	})
	if err == nil || !strings.Contains(err.Error(), "policy.file_replace") {
		t.Fatalf("Validate() = %v, want file_replace error", err)
	}
}

func TestValidate_UnknownFilesMode(t *testing.T) {
	err := Validate(&Manifest{
		Policy: Policy{UninstallMode: UninstallModeSafe, FilesMode: FilesMode("wipe")},
	})
	if err == nil || !strings.Contains(err.Error(), "policy.files_mode") {
		t.Fatalf("Validate() = %v, want files_mode error", err)
	}
}

func TestValidate_FileReplaceForceAlias(t *testing.T) {
	err := Validate(&Manifest{
		Policy: Policy{UninstallMode: UninstallModeSafe, FileReplace: FileReplaceMode("force")},
	})
	if err != nil {
		t.Fatalf("Validate() = %v, want nil for force alias", err)
	}
}

func TestValidate_CapitalizedPackageName(t *testing.T) {
	err := Validate(&Manifest{
		Policy:   Policy{UninstallMode: UninstallModeSafe},
		Packages: Packages{Casks: []string{"Raycast"}},
	})
	if err == nil || !strings.Contains(err.Error(), "lowercase Homebrew token") || !strings.Contains(err.Error(), "raycast") {
		t.Fatalf("Validate() = %v", err)
	}
}

func TestValidate_EmptyTap(t *testing.T) {
	err := Validate(&Manifest{
		Policy:   Policy{UninstallMode: UninstallModeSafe},
		Packages: Packages{Taps: []TapSpec{{Name: "homebrew/cask-fonts"}, {Name: ""}}},
	})
	if err == nil || !strings.Contains(err.Error(), "packages.taps[2]") {
		t.Fatalf("Validate() = %v", err)
	}
}

func TestValidate_EmptyUnlinkPath(t *testing.T) {
	err := Validate(&Manifest{
		Policy: Policy{UninstallMode: UninstallModeSafe},
		Files:  Files{Unlink: []string{"~/.keep", "  "}},
	})
	if err == nil || !strings.Contains(err.Error(), "files.unlink[2]") {
		t.Fatalf("Validate() = %v, want files.unlink[2] empty error", err)
	}
}

func TestValidate_EmptyTemplateFields(t *testing.T) {
	err := Validate(&Manifest{
		Policy: Policy{UninstallMode: UninstallModeSafe},
		Files: Files{
			Templates: []TemplateFile{
				{Source: "config/ok.tmpl", Target: "~/.ok"},
				{Source: "  ", Target: "   "},
			},
		},
	})
	if err == nil {
		t.Fatal("Validate() = nil, want empty template field errors")
	}
	msg := err.Error()
	if !strings.Contains(msg, "files.templates[2].source") || !strings.Contains(msg, "files.templates[2].target") {
		t.Fatalf("Validate() = %v, want templates[2] source and target empty errors", err)
	}
}

func TestValidate_CapitalizedTap(t *testing.T) {
	err := Validate(&Manifest{
		Policy:   Policy{UninstallMode: UninstallModeSafe},
		Packages: Packages{Taps: []TapSpec{{Name: "Homebrew/Cask-Fonts"}}},
	})
	if err == nil || !strings.Contains(err.Error(), "lowercase Homebrew token") {
		t.Fatalf("Validate() = %v", err)
	}
}

func assertLoadErrorContains(t *testing.T, err error, substr string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), substr) {
		t.Fatalf("error = %q, want substring %q", err.Error(), substr)
	}
}

func TestValidate_FileTargetsOverlap(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cases := []struct {
		name  string
		files Files
		want  []string // substrings of the error; nil means valid
	}{
		{
			name: "link and managed same target",
			files: Files{
				Links:   []FileLink{{Source: "a", Target: "~/.a"}, {Source: "x", Target: "~/.x"}},
				Managed: []ManagedFile{{Source: "y", Target: "$HOME/.x/"}},
			},
			want: []string{"file targets overlap: ~/.x (links[2]) and $HOME/.x/ (managed[1])"},
		},
		{
			name: "directory link contains another link target",
			files: Files{Links: []FileLink{
				{Source: "nvim/init.lua", Target: "~/.config/nvim/init.lua"},
				{Source: "nvim", Target: "~/.config/nvim"},
			}},
			want: []string{"file targets overlap: ~/.config/nvim (links[2]) contains ~/.config/nvim/init.lua (links[1])"},
		},
		{
			name: "template under a managed directory, absolute home path",
			files: Files{
				Managed:   []ManagedFile{{Source: "d", Target: "${HOME}/dir"}},
				Templates: []TemplateFile{{Source: "t", Target: filepath.Join(os.Getenv("HOME"), "dir", "sub", "f")}},
			},
			want: []string{"(managed[1]) contains", "(templates[1])"},
		},
		{
			name: "siblings and unlink entries do not overlap",
			files: Files{
				Links:   []FileLink{{Source: "nvim", Target: "~/.config/nvim"}},
				Managed: []ManagedFile{{Source: "n2", Target: "~/.config/nvim2"}},
				Unlink:  []string{"~/.config/nvim", "~/.config/nvim/old.lua"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(&Manifest{Files: tc.files})
			if tc.want == nil {
				if err != nil {
					t.Fatalf("Validate = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatal("Validate = nil, want an overlap error")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Fatalf("Validate = %v, want it to contain %q", err, w)
				}
			}
		})
	}
}

func TestLoadManifest_OverlappingFileTargets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pourover.lua")
	src := `return {
  files = {
    links = { { source = "zshrc", target = "~/.zshrc" } },
    managed = { { source = "zshrc2", target = "~/.zshrc" } },
  },
}`
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadManifest(path)
	assertLoadErrorContains(t, err, "file targets overlap: ~/.zshrc (links[1]) and ~/.zshrc (managed[1])")
}
