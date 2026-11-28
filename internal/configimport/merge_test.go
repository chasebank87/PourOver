package configimport

import (
	"reflect"
	"testing"

	"github.com/chasebank87/PourOver/internal/config"
)

func TestMergePackageLists(t *testing.T) {
	merged, added := MergePackageLists([]string{"git", "fzf"}, []string{"fzf", "wget", "curl"})
	wantMerged := []string{"curl", "fzf", "git", "wget"}
	wantAdded := []string{"curl", "wget"}
	if !reflect.DeepEqual(merged, wantMerged) {
		t.Fatalf("merged = %v, want %v", merged, wantMerged)
	}
	if !reflect.DeepEqual(added, wantAdded) {
		t.Fatalf("added = %v, want %v", added, wantAdded)
	}
}

func TestMergePackageLists_EmptyExisting(t *testing.T) {
	merged, added := MergePackageLists(nil, []string{"git"})
	if !reflect.DeepEqual(merged, []string{"git"}) || !reflect.DeepEqual(added, []string{"git"}) {
		t.Fatalf("merged=%v added=%v", merged, added)
	}
}

func TestMergeMasApps(t *testing.T) {
	existing := []config.MasApp{
		{Name: "Xcode (config)", ID: 497799835},
	}
	discovered := []config.MasApp{
		{Name: "Xcode", ID: 497799835},
		{Name: "1Password for Safari", ID: 1569813296},
	}
	merged, added := MergeMasApps(existing, discovered)
	wantMerged := []config.MasApp{
		{Name: "Xcode (config)", ID: 497799835},
		{Name: "1Password for Safari", ID: 1569813296},
	}
	wantAdded := []config.MasApp{
		{Name: "1Password for Safari", ID: 1569813296},
	}
	if !reflect.DeepEqual(merged, wantMerged) {
		t.Fatalf("merged = %#v, want %#v", merged, wantMerged)
	}
	if !reflect.DeepEqual(added, wantAdded) {
		t.Fatalf("added = %#v, want %#v", added, wantAdded)
	}
}

func TestMergeMasApps_EmptyExisting(t *testing.T) {
	discovered := []config.MasApp{{Name: "Xcode", ID: 497799835}}
	merged, added := MergeMasApps(nil, discovered)
	if !reflect.DeepEqual(merged, discovered) || !reflect.DeepEqual(added, discovered) {
		t.Fatalf("merged=%#v added=%#v", merged, added)
	}
}

func TestMergeFileLinks(t *testing.T) {
	existing := []config.FileLink{
		{Source: "config/home/zshrc", Target: "~/.zshrc"},
		{Source: "config/nvim", Target: "~/.config/nvim"},
	}
	imported := []config.FileLink{
		{Source: "config/nvim", Target: "~/.config/nvim"}, // duplicate target
		{Source: "config/ghostty", Target: "~/.config/ghostty"},
		{Source: "config/home/gitconfig", Target: "~/.gitconfig"},
	}
	merged, added := MergeFileLinks(existing, imported)
	if len(merged) != 4 {
		t.Fatalf("merged len = %d, want 4: %+v", len(merged), merged)
	}
	if merged[0].Target != "~/.zshrc" || merged[1].Target != "~/.config/nvim" {
		t.Fatalf("existing order broken: %+v", merged)
	}
	// New targets appended sorted by Target: ~/.config/ghostty then ~/.gitconfig
	if merged[2].Target != "~/.config/ghostty" || merged[3].Target != "~/.gitconfig" {
		t.Fatalf("added order = %+v", merged[2:])
	}
	if len(added) != 2 || added[0].Target != "~/.config/ghostty" || added[1].Target != "~/.gitconfig" {
		t.Fatalf("added = %+v", added)
	}
}

func TestLinkTargets(t *testing.T) {
	got := LinkTargets([]config.FileLink{
		{Target: "~/.zshrc"},
		{Target: "~/.config/nvim"},
		{Target: ""},
	})
	if _, ok := got["~/.zshrc"]; !ok {
		t.Fatal("missing zshrc")
	}
	if len(got) != 2 {
		t.Fatalf("len = %d", len(got))
	}
}

func TestMergeTapSpecs_PreservesExistingDeclarations(t *testing.T) {
	existing := []config.TapSpec{
		{Name: "acme/private", Trusted: false, URL: "git@example.com:acme/homebrew-private.git"},
		{Name: "hashicorp/tap", Trusted: true},
	}
	merged, added := MergeTapSpecs(existing, []string{"hashicorp/tap", "ACME/private", "oven-sh/bun"})
	want := []config.TapSpec{
		{Name: "acme/private", Trusted: false, URL: "git@example.com:acme/homebrew-private.git"},
		{Name: "hashicorp/tap", Trusted: true},
		{Name: "oven-sh/bun", Trusted: true},
	}
	if !reflect.DeepEqual(merged, want) {
		t.Fatalf("merged = %#v", merged)
	}
	if !reflect.DeepEqual(added, []string{"oven-sh/bun"}) {
		t.Fatalf("added = %#v", added)
	}
}

func TestReplaceTapSpecs_KeepsFieldsForStillDiscovered(t *testing.T) {
	existing := []config.TapSpec{
		{Name: "acme/private", Trusted: false, URL: "https://example.com/acme.git"},
		{Name: "gone/tap", Trusted: true},
	}
	got := ReplaceTapSpecs(existing, []string{"oven-sh/bun", "acme/private"})
	want := []config.TapSpec{
		{Name: "acme/private", Trusted: false, URL: "https://example.com/acme.git"},
		{Name: "oven-sh/bun", Trusted: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got = %#v", got)
	}
}
