package plan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/generation"
)

func TestMergePlans_BrewThenFiles(t *testing.T) {
	merged := MergePlans(
		Plan{Actions: []Action{{Type: ActionFormulaInstall, Name: "git"}}},
		Plan{Actions: []Action{{Type: ActionLinkCreate, Name: "~/.config/nvim", Source: "config/nvim"}}},
	)
	got := ActionTypes(merged)
	want := []ActionType{ActionFormulaInstall, ActionLinkCreate}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestBuildUnlinkPlan_RemoveOnly(t *testing.T) {
	p, err := BuildUnlinkPlan([]discovery.UnlinkStatus{
		{Path: "~/.gone", TargetPath: "/home/user/.gone", Kind: discovery.UnlinkStatusMissing},
		{Path: "~/.old", TargetPath: "/home/user/.old", Kind: discovery.UnlinkStatusRemove},
	})
	if err != nil {
		t.Fatal(err)
	}
	types := ActionTypes(p)
	if len(types) != 1 || types[0] != ActionFileUnlink {
		t.Fatalf("types = %v, want [file_unlink]", types)
	}
	if p.Actions[0].Name != "~/.old" {
		t.Fatalf("name = %q", p.Actions[0].Name)
	}
}

func TestBuildFilePrunePlan_NonDestructiveEmpty(t *testing.T) {
	dir := t.TempDir()
	extra := filepath.Join(dir, "extra")
	if err := os.WriteFile(extra, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	declared := filepath.Join(dir, "keep")
	p := BuildFilePrunePlan([]string{extra}, []string{declared}, config.FilesModeNonDestructive)
	if len(p.Actions) != 0 {
		t.Fatalf("expected no prune actions, got %#v", p.Actions)
	}
}

func TestBuildFilePrunePlan_SafeAndStrictPruneOwnedExtras(t *testing.T) {
	dir := t.TempDir()
	keep := filepath.Join(dir, "keep")
	extra := filepath.Join(dir, "extra")
	missing := filepath.Join(dir, "missing")
	for _, path := range []string{keep, extra} {
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	owned := []string{keep, extra, missing}
	declared := []string{keep}

	for _, mode := range []config.FilesMode{config.FilesModeSafe, config.FilesModeStrict} {
		p := BuildFilePrunePlan(owned, declared, mode)
		names := ActionNames(p, ActionFilePrune)
		if len(names) != 1 || names[0] != extra {
			t.Fatalf("mode %s: prune names = %v, want [%s]", mode, names, extra)
		}
	}
}

func TestBuildFilePrunePlan_OwnedEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "orphan")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := BuildFilePrunePlan(nil, nil, config.FilesModeSafe)
	if len(p.Actions) != 0 {
		t.Fatalf("expected no prune when owned empty, got %#v", p.Actions)
	}
}

func TestBuildFilePrunePlan_OldLockEmptyOwned(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "orphan")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Old locks load with nil/empty OwnedFiles — never invent prune candidates.
	p := BuildFilePrunePlan([]string{}, []string{}, config.FilesModeStrict)
	if len(p.Actions) != 0 {
		t.Fatalf("expected no prune for empty owned, got %#v", p.Actions)
	}
}

func TestBuildFilePrunePlan_SkipsExplicitUnlinkTargets(t *testing.T) {
	dir := t.TempDir()
	unlinked := filepath.Join(dir, "unlinked")
	if err := os.WriteFile(unlinked, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Unlink paths are passed in declaredTargets so we do not also emit file_prune.
	p := BuildFilePrunePlan([]string{unlinked}, []string{unlinked}, config.FilesModeSafe)
	if len(p.Actions) != 0 {
		t.Fatalf("expected no prune for unlink target, got %#v", p.Actions)
	}
}

func TestRenderText_ManagedAndUnlink(t *testing.T) {
	got := RenderText(Plan{Actions: []Action{
		{Type: ActionManagedCopy, Name: "~/.config/foo", Source: "config/foo"},
		{Type: ActionFileUnlink, Name: "~/.old-dotfile"},
		{Type: ActionFilePrune, Name: "~/.config/old"},
		{Type: ActionLinkReplace, Name: "~/.zshrc", Source: "config/zshrc"},
	}})
	want := "managed copy ~/.config/foo <- config/foo\nunlink ~/.old-dotfile\nprune file ~/.config/old\nreplace file ~/.zshrc <- config/zshrc (backup)\n"
	if got != want {
		t.Fatalf("RenderText() = %q, want %q", got, want)
	}
}

func genStatus(kind generation.FileStatusKind, fileKind generation.FileKind, target, mode string) generation.FileStatus {
	return generation.FileStatus{
		Entry:      generation.FileEntry{Target: target, Mode: mode, Hash: "desired", Kind: fileKind, Source: "src"},
		TargetPath: target,
		Kind:       kind,
	}
}

func TestBuildGenerationFilePlan_BlockedBackupKeepsMode(t *testing.T) {
	for _, fk := range []generation.FileKind{generation.FileKindLink, generation.FileKindManaged, generation.FileKindTemplate} {
		st := genStatus(generation.FileStatusBlocked, fk, "/home/u/.ssh/config", "0600")
		p, err := BuildGenerationFilePlan([]generation.FileStatus{st}, config.FileReplaceBackup)
		if err != nil {
			t.Fatal(err)
		}
		a := p.Actions[0]
		if a.Kind != "0600" {
			t.Fatalf("%s: Kind = %q, want entry mode 0600", fk, a.Kind)
		}
		if !a.Backup {
			t.Fatalf("%s: Backup = false, want true", fk)
		}
		if !strings.HasSuffix(RenderText(p), "(backup)\n") {
			t.Fatalf("%s: render = %q, want (backup) note", fk, RenderText(p))
		}
	}
}

func TestBuildGenerationFilePlan_ModeDriftEmitsModeOnlyUpdate(t *testing.T) {
	st := genStatus(generation.FileStatusModeDrift, generation.FileKindLink, "/home/u/.netrc", "0600")
	st.LiveHash = "desired"
	st.LiveMode = 0o644
	p, err := BuildGenerationFilePlan([]generation.FileStatus{st}, config.FileReplaceError)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Actions) != 1 {
		t.Fatalf("actions = %+v", p.Actions)
	}
	a := p.Actions[0]
	if a.Type != ActionLinkUpdate || !a.ModeOnly || a.Kind != "0600" || a.Value != "desired" {
		t.Fatalf("action = %+v, want mode-only link_update to 0600", a)
	}
	if got, want := RenderText(p), "update file /home/u/.netrc <- src (mode -> 0600)\n"; got != want {
		t.Fatalf("render = %q, want %q", got, want)
	}
}

func TestBuildGenerationFilePlanWithHashes_LocalEdits(t *testing.T) {
	target := "/home/u/.zshrc"
	edited := genStatus(generation.FileStatusDiffer, generation.FileKindManaged, target, "0644")

	const (
		editsNote     = "(local edits will be backed up)"
		untrackedNote = "(existing file will be backed up)"
	)
	cases := []struct {
		name          string
		applied       map[string]string
		live          string
		wantEdits     bool
		wantUntracked bool
		note          string
	}{
		{"edited since last apply", map[string]string{target: "last-applied"}, "user-edit", true, false, editsNote},
		{"untouched since last apply", map[string]string{target: "user-edit"}, "user-edit", false, false, ""},
		{"no record (old lock / first apply)", nil, "user-edit", false, true, untrackedNote},
		{"no record for this target", map[string]string{"/other": "x"}, "user-edit", false, true, untrackedNote},
		{"symlink leaf has no live hash", map[string]string{target: "last-applied"}, "", false, false, ""},
		{"symlink leaf, no record", nil, "", false, false, ""},
	}
	for _, tc := range cases {
		st := edited
		st.LiveHash = tc.live
		p, err := BuildGenerationFilePlanWithHashes([]generation.FileStatus{st}, config.FileReplaceError, tc.applied)
		if err != nil {
			t.Fatal(err)
		}
		a := p.Actions[0]
		wantBackup := tc.wantEdits || tc.wantUntracked
		if a.LocalEdits != tc.wantEdits || a.Untracked != tc.wantUntracked || a.Backup != wantBackup {
			t.Fatalf("%s: LocalEdits=%v Untracked=%v Backup=%v, want %v/%v/%v",
				tc.name, a.LocalEdits, a.Untracked, a.Backup, tc.wantEdits, tc.wantUntracked, wantBackup)
		}
		if a.Kind != "0644" {
			t.Fatalf("%s: Kind = %q, want mode", tc.name, a.Kind)
		}
		if want := tc.applied[target]; a.AppliedHash != want {
			t.Fatalf("%s: AppliedHash = %q, want %q", tc.name, a.AppliedHash, want)
		}
		out := RenderText(p)
		for _, note := range []string{editsNote, untrackedNote} {
			if strings.Contains(out, note) != (note == tc.note) {
				t.Fatalf("%s: render = %q, want note %q", tc.name, out, tc.note)
			}
		}
	}
}

func TestBuildGenerationFilePlanWithHashes_CarriesAppliedHash(t *testing.T) {
	target := "/home/u/.netrc"
	applied := map[string]string{target: "desired"}
	for _, kind := range []generation.FileStatusKind{generation.FileStatusMissing, generation.FileStatusModeDrift} {
		st := genStatus(kind, generation.FileKindLink, target, "0600")
		if kind == generation.FileStatusModeDrift {
			st.LiveHash = "desired"
		}
		p, err := BuildGenerationFilePlanWithHashes([]generation.FileStatus{st}, config.FileReplaceError, applied)
		if err != nil {
			t.Fatal(err)
		}
		a := p.Actions[0]
		if a.AppliedHash != "desired" || a.Backup || a.Untracked || a.LocalEdits {
			t.Fatalf("%s: action = %+v, want AppliedHash only", kind, a)
		}
	}
}

func TestBuildGenerationFilePlan_BlockedErrorShowsTildeAndHint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	st := genStatus(generation.FileStatusBlocked, generation.FileKindLink, filepath.Join(home, ".config", "nvim"), "0644")
	_, err := BuildGenerationFilePlan([]generation.FileStatus{st}, config.FileReplaceError)
	if err == nil {
		t.Fatal("expected blocked-target error")
	}
	want := `target ~/.config/nvim exists and is not a replaceable file (source src) (set policy.file_replace = "backup" to move it aside)`
	if err.Error() != want {
		t.Fatalf("err = %q, want %q", err, want)
	}
}

// files_mode=strict, the only change is ~/Foo -> ~/foo: on a case-insensitive
// volume that is the same file, so it must not be pruned (and backed up away)
// as an undeclared owned path.
func TestBuildFilePrunePlan_CaseRespelledTargetNotPruned(t *testing.T) {
	dir := t.TempDir()
	owned := filepath.Join(dir, "Foo")
	if err := os.WriteFile(owned, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	declared := filepath.Join(dir, "foo")
	for _, mode := range []config.FilesMode{config.FilesModeSafe, config.FilesModeStrict} {
		p := BuildFilePrunePlan([]string{owned}, []string{declared}, mode)
		if names := ActionNames(p, ActionFilePrune); len(names) != 0 {
			t.Fatalf("mode %s: prune names = %v, want none (case-respelled declared target)", mode, names)
		}
	}
	// Nested directory respelled.
	nested := filepath.Join(dir, "App", "a")
	if err := os.MkdirAll(filepath.Dir(nested), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nested, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := BuildFilePrunePlan([]string{nested}, []string{filepath.Join(dir, "app", "a")}, config.FilesModeStrict)
	if names := ActionNames(p, ActionFilePrune); len(names) != 0 {
		t.Fatalf("prune names = %v, want none (nested case respelling)", names)
	}
}

// An owned path that is the same file as a declared target reached through a
// symlinked parent (~/real/x owned, ~/link/x declared, ~/link -> ~/real) must
// not be pruned; an unrelated owned file still is.
func TestBuildFilePrunePlan_SameFileViaSymlinkedParentNotPruned(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	ownedX := filepath.Join(real, "x")
	extra := filepath.Join(real, "extra")
	for _, path := range []string{ownedX, extra} {
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	p := BuildFilePrunePlan([]string{ownedX, extra}, []string{filepath.Join(link, "x")}, config.FilesModeStrict)
	if names := ActionNames(p, ActionFilePrune); len(names) != 1 || names[0] != extra {
		t.Fatalf("prune names = %v, want [%s]", names, extra)
	}

	// And the reverse: owned through the link, now declared at the real path.
	p = BuildFilePrunePlan([]string{filepath.Join(link, "x")}, []string{ownedX}, config.FilesModeStrict)
	if names := ActionNames(p, ActionFilePrune); len(names) != 0 {
		t.Fatalf("prune names = %v, want none (owned via symlinked parent)", names)
	}
}

// After ~/Foo is respelled ~/foo, the lock still records the hash under
// ~/Foo. A later content change must reuse that record: the live file is
// PourOver's own write, not an untracked file to back up.
func TestBuildGenerationFilePlanWithHashes_CaseRespelledTargetReusesHash(t *testing.T) {
	st := genStatus(generation.FileStatusDiffer, generation.FileKindLink, "/home/u/foo", "0644")
	st.LiveHash = "last-applied"

	p, err := BuildGenerationFilePlanWithHashes([]generation.FileStatus{st}, config.FileReplaceError,
		map[string]string{"/home/u/Foo": "last-applied"})
	if err != nil {
		t.Fatal(err)
	}
	a := p.Actions[0]
	if a.AppliedHash != "last-applied" || a.Backup || a.Untracked || a.LocalEdits {
		t.Fatalf("action = %+v, want AppliedHash from the case-insensitive record and no backup", a)
	}

	// An exact record wins over a case-folded one.
	p, err = BuildGenerationFilePlanWithHashes([]generation.FileStatus{st}, config.FileReplaceError,
		map[string]string{"/home/u/Foo": "old", "/home/u/foo": "last-applied"})
	if err != nil {
		t.Fatal(err)
	}
	if a := p.Actions[0]; a.AppliedHash != "last-applied" || a.Backup {
		t.Fatalf("action = %+v, want the exact record", a)
	}

	// Disagreeing case-folded records are ambiguous: treat as untracked.
	st.TargetPath, st.Entry.Target = "/home/u/fOO", "/home/u/fOO"
	p, err = BuildGenerationFilePlanWithHashes([]generation.FileStatus{st}, config.FileReplaceError,
		map[string]string{"/home/u/Foo": "old", "/home/u/foo": "last-applied"})
	if err != nil {
		t.Fatal(err)
	}
	if a := p.Actions[0]; a.AppliedHash != "" || !a.Untracked || !a.Backup {
		t.Fatalf("action = %+v, want untracked backup for an ambiguous record", a)
	}
}
