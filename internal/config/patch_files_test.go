package config

import (
	"os"
	"strings"
	"testing"
)

func TestPatchFilesLinks_PreservesOtherSections(t *testing.T) {
	src := `local packages = require("packages")
local macos = require("macos")

return {
  packages = packages,
  macos = macos,
  files = {
    links = {
      { source = "config/old", target = "~/.config/old" },
    },
    managed = {
      { source = "config/foo.conf", target = "~/.config/foo.conf" },
    },
    templates = {
      { source = "config/gitconfig.tmpl", target = "~/.gitconfig" },
    },
  },
  policy = {
    uninstall_mode = "safe",
    files_mode = "safe",
  },
}
`
	out, err := PatchFilesLinks(src, []FileLink{
		{Source: "config/nvim", Target: "~/.config/nvim"},
		{Source: "config/home/zshrc", Target: "~/.zshrc"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		`macos = macos`,
		`source = "config/nvim"`,
		`target = "~/.zshrc"`,
		`managed = {`,
		`templates = {`,
		`files_mode = "safe"`,
		`config/foo.conf`,
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("missing %q in:\n%s", frag, out)
		}
	}
	if strings.Contains(out, "config/old") {
		t.Fatalf("old link should be replaced:\n%s", out)
	}
}

func TestPatchFilesLinks_InsertsMissing(t *testing.T) {
	src := `local packages = require("packages")
return {
  packages = packages,
  policy = { uninstall_mode = "safe" },
}
`
	out, err := PatchFilesLinks(src, []FileLink{
		{Source: "config/nvim", Target: "~/.config/nvim"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `source = "config/nvim"`) {
		t.Fatalf("missing link:\n%s", out)
	}
	if !strings.Contains(out, "files = {") || !strings.Contains(out, "links = {") {
		t.Fatalf("missing files.links:\n%s", out)
	}
}

func TestPatchFilesLinks_EmptyClears(t *testing.T) {
	src := `return {
  files = {
    links = {
      { source = "config/nvim", target = "~/.config/nvim" },
    },
  },
}
`
	out, err := PatchFilesLinks(src, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "config/nvim") {
		t.Fatalf("expected empty links:\n%s", out)
	}
}

func TestPatchFilesLinks_NonInlineTableFailsClearly(t *testing.T) {
	cases := map[string]struct{ src, want string }{
		"required files": {
			src: `local packages = require("packages")
return {
  packages = packages,
  files = require("files"),
}
`,
			want: "files is not an inline table in pourover.lua; edit it by hand",
		},
		"local links": {
			src: `local links = { { source = "config/a", target = "~/a" } }
return {
  files = { links = links },
}
`,
			want: "files.links is not an inline table in pourover.lua; edit it by hand",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := PatchFilesLinks(tc.src, []FileLink{{Source: "config/nvim", Target: "~/.config/nvim"}})
			if err == nil || err.Error() != tc.want {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestPatchFilesLinksFile_NonInlineTableLeavesFileUnchanged(t *testing.T) {
	body := "return {\n  files = require(\"files\"),\n}\n"
	path := writeTempConfig(t, body)
	err := PatchFilesLinksFile(path, []FileLink{{Source: "config/nvim", Target: "~/.config/nvim"}})
	if err == nil || !strings.Contains(err.Error(), "files is not an inline table") {
		t.Fatalf("err = %v, want not-inline-table error", err)
	}
	if got, _ := os.ReadFile(path); string(got) != body {
		t.Fatalf("config changed despite error:\n%s", got)
	}
}

func TestPrepareFilesLinksPatch_DoesNotWrite(t *testing.T) {
	body := "return {\n  files = { links = {} },\n}\n"
	path := writeTempConfig(t, body)
	want := []FileLink{{Source: "config/nvim", Target: "~/.config/nvim"}}
	out, err := PrepareFilesLinksPatch(path, want)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != body {
		t.Fatalf("prepare wrote the config:\n%s", got)
	}
	if err := verifyLinks(loadPatched(t, string(out)).Files.Links, want); err != nil {
		t.Fatal(err)
	}
}
