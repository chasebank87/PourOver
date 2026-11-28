package plan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderText_Golden(t *testing.T) {
	p := Plan{Actions: []Action{
		{Type: ActionFormulaInstall, Name: "fzf"},
		{Type: ActionFormulaInstall, Name: "git"},
		{Type: ActionCaskInstall, Name: "raycast"},
		{Type: ActionFormulaRemove, Name: "wget"},
	}}

	got := RenderText(p)
	want := readGolden(t, "plan-text.golden")
	if got != want {
		t.Errorf("RenderText() diff:\n--- got\n+++ want\n%s", diffLines(got, want))
	}
}

func TestRenderText_NoChanges(t *testing.T) {
	got := RenderText(Plan{})
	if got != "No changes.\n" {
		t.Errorf("RenderText(empty) = %q", got)
	}
}

func TestRenderText_FileActions(t *testing.T) {
	got := RenderText(Plan{Actions: []Action{
		{Type: ActionLinkCreate, Name: "~/.config/nvim", Source: "config/nvim"},
		{Type: ActionLinkUpdate, Name: "~/.zshrc", Source: "config/home/zshrc"},
		{Type: ActionLinkReplace, Name: "~/.gitconfig", Source: "config/home/gitconfig"},
	}})
	want := "create file ~/.config/nvim <- config/nvim\nupdate file ~/.zshrc <- config/home/zshrc\nreplace file ~/.gitconfig <- config/home/gitconfig (backup)\n"
	if got != want {
		t.Fatalf("RenderText() = %q, want %q", got, want)
	}
}

func TestRenderText_TemplateWrite(t *testing.T) {
	got := RenderText(Plan{Actions: []Action{
		{Type: ActionTemplateWrite, Name: "~/.config/foo", Source: "config/foo.tmpl"},
		{Type: ActionTemplateWrite, Name: "~/.blocked", Source: "config/x.tmpl", Kind: "backup"},
	}})
	want := "template write ~/.config/foo <- config/foo.tmpl\ntemplate write ~/.blocked <- config/x.tmpl (backup)\n"
	if got != want {
		t.Fatalf("RenderText() = %q, want %q", got, want)
	}
}

func TestRenderText_AutoUpdate(t *testing.T) {
	got := RenderText(Plan{Actions: []Action{
		{Type: ActionBrewAutoupdateDelete, Name: "com.github.domt4.homebrew-autoupdate"},
		{Type: ActionBrewAutoupdateStart, Name: "12h", Value: "--upgrade --cleanup"},
	}})
	want := "brew autoupdate delete\nbrew autoupdate start 12h --upgrade --cleanup\n"
	if got != want {
		t.Fatalf("RenderText() = %q, want %q", got, want)
	}
}

func TestRenderJSON_StableShape(t *testing.T) {
	p := Plan{Actions: []Action{
		{Type: ActionFormulaInstall, Name: "git"},
	}}

	data, err := RenderJSON(p)
	if err != nil {
		t.Fatalf("RenderJSON: %v", err)
	}

	const want = `{
  "actions": [
    {
      "type": "formula_install",
      "name": "git"
    }
  ]
}
`
	if string(data) != want {
		t.Errorf("RenderJSON() = %s, want %s", string(data), want)
	}
}

func readGolden(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join("testdata", name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	return string(data)
}

func diffLines(got, want string) string {
	return "got:\n" + got + "\nwant:\n" + want
}

func TestRenderText_AbbreviatesHomeJSONKeepsAbsolute(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	p := Plan{Actions: []Action{
		{Type: ActionLinkCreate, Name: filepath.Join(home, ".config", "nvim"), Source: filepath.Join(home, ".pourover", "config", "nvim")},
		{Type: ActionManagedCopy, Name: filepath.Join(home, ".zshrc"), Source: "config/zshrc"},
		{Type: ActionFileUnlink, Name: filepath.Join(home, ".old")},
		{Type: ActionFilePrune, Name: "/etc/other"},
	}}
	want := "create file ~/.config/nvim <- ~/.pourover/config/nvim\n" +
		"managed copy ~/.zshrc <- config/zshrc\n" +
		"unlink ~/.old\n" +
		"prune file /etc/other\n"
	if got := RenderText(p); got != want {
		t.Fatalf("RenderText() = %q, want %q", got, want)
	}
	data, err := RenderJSON(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), filepath.Join(home, ".zshrc")) || strings.Contains(string(data), "~/") {
		t.Fatalf("JSON must keep absolute paths:\n%s", data)
	}
}
