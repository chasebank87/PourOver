package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
)

func TestManifestHash_ChangesWhenConfigChanges(t *testing.T) {
	a := config.Manifest{
		Packages: config.Packages{Formulae: []string{"git"}},
		Policy:   config.Policy{UninstallMode: config.UninstallModeSafe},
	}
	b := a
	b.Packages.Formulae = []string{"git", "fzf"}

	ha, err := ManifestHash(a)
	if err != nil {
		t.Fatal(err)
	}
	hb, err := ManifestHash(b)
	if err != nil {
		t.Fatal(err)
	}
	if ha == hb {
		t.Fatal("expected different hashes for different manifests")
	}
	if ha == "" || len(ha) != 64 {
		t.Fatalf("hash = %q, want 64 hex chars", ha)
	}
}

func TestPersistApplyState_WritesLockAndLastPlan(t *testing.T) {
	dir := t.TempDir()
	manifest := config.Manifest{
		Packages: config.Packages{Formulae: []string{"git"}},
		Policy:   config.Policy{UninstallMode: config.UninstallModeSafe},
	}
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionFormulaInstall, Name: "fzf"},
	}}
	appliedAt := time.Date(2026, 5, 18, 12, 0, 0, 0, time.UTC)

	if err := PersistApplyState(dir, manifest, p, appliedAt, nil, ""); err != nil {
		t.Fatalf("PersistApplyState: %v", err)
	}

	lockPath := paths.LockFile(dir)
	data, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	var lock Lock
	if err := json.Unmarshal(data, &lock); err != nil {
		t.Fatal(err)
	}
	wantHash, err := ManifestHash(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if lock.ManifestHash != wantHash {
		t.Fatalf("manifest_hash = %q, want %q", lock.ManifestHash, wantHash)
	}
	if lock.AppliedAt != appliedAt.UTC().Format(time.RFC3339) {
		t.Fatalf("applied_at = %q", lock.AppliedAt)
	}
	if lock.OwnedFiles != nil {
		t.Fatalf("owned_files = %#v, want nil when empty", lock.OwnedFiles)
	}

	planPath := paths.LastPlanFile(dir)
	planData, err := os.ReadFile(planPath)
	if err != nil {
		t.Fatal(err)
	}
	var got plan.Plan
	if err := json.Unmarshal(planData, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Actions) != 1 || got.Actions[0].Name != "fzf" {
		t.Fatalf("last-plan = %#v", got)
	}

	if filepath.Base(lockPath) != "lock.json" || filepath.Base(planPath) != "last-plan.json" {
		t.Fatal("unexpected artifact basenames")
	}
}

func TestLoadLock_MissingFileReturnsEmpty(t *testing.T) {
	dir := t.TempDir()
	lock, err := LoadLock(dir)
	if err != nil {
		t.Fatalf("LoadLock: %v", err)
	}
	if lock.ManifestHash != "" || lock.AppliedAt != "" || lock.OwnedFiles != nil {
		t.Fatalf("lock = %#v, want empty with nil OwnedFiles", lock)
	}
}

func TestLoadLock_CorruptJSONReturnsError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(paths.LockFile(dir), []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadLock(dir)
	if err == nil {
		t.Fatal("expected error for corrupt lock.json")
	}
}

func TestLoadLock_OldLockWithoutOwnedFiles(t *testing.T) {
	dir := t.TempDir()
	old := `{"manifest_hash":"abc","applied_at":"2026-05-18T12:00:00Z"}` + "\n"
	if err := os.WriteFile(paths.LockFile(dir), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	lock, err := LoadLock(dir)
	if err != nil {
		t.Fatalf("LoadLock: %v", err)
	}
	if lock.ManifestHash != "abc" {
		t.Fatalf("manifest_hash = %q", lock.ManifestHash)
	}
	if lock.OwnedFiles != nil {
		t.Fatalf("OwnedFiles = %#v, want nil for old locks", lock.OwnedFiles)
	}
}

func TestPersistApplyState_OwnedFilesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	manifest := config.Manifest{
		Packages: config.Packages{Formulae: []string{"git"}},
		Policy:   config.Policy{UninstallMode: config.UninstallModeSafe},
	}
	p := plan.Plan{}
	appliedAt := time.Date(2026, 8, 15, 1, 0, 0, 0, time.UTC)
	owned := []string{"/tmp/pourover-a", "/tmp/pourover-b"}

	if err := PersistApplyState(dir, manifest, p, appliedAt, owned, ""); err != nil {
		t.Fatalf("PersistApplyState: %v", err)
	}

	lock, err := LoadLock(dir)
	if err != nil {
		t.Fatalf("LoadLock: %v", err)
	}
	if !reflect.DeepEqual(lock.OwnedFiles, owned) {
		t.Fatalf("OwnedFiles = %#v, want %#v", lock.OwnedFiles, owned)
	}
}

func TestComputeOwnedFiles_AddsCreatesRemovesUnlinks(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	prev := []string{
		filepath.Join(home, ".keep"),
		filepath.Join(home, ".gone"),
		filepath.Join(home, ".pruned"),
	}
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionLinkCreate, Name: "~/.newlink", Source: "config/new"},
		{Type: plan.ActionLinkUpdate, Name: "~/.keep", Source: "config/keep"},
		{Type: plan.ActionManagedCopy, Name: "~/.managed", Source: "config/managed"},
		{Type: plan.ActionTemplateWrite, Name: "~/.templated", Source: "config/templated.tmpl"},
		{Type: plan.ActionLinkReplace, Name: "~/.replaced", Source: "config/replaced"},
		{Type: plan.ActionFileUnlink, Name: "~/.gone"},
		{Type: plan.ActionFilePrune, Name: "~/.pruned"}, // plan-only; does not drop ownership
		{Type: plan.ActionFormulaInstall, Name: "git"},
	}}

	got, err := ComputeOwnedFiles(prev, p, "/cfg")
	if err != nil {
		t.Fatalf("ComputeOwnedFiles: %v", err)
	}
	want := []string{
		filepath.Join(home, ".keep"),
		filepath.Join(home, ".managed"),
		filepath.Join(home, ".newlink"),
		filepath.Join(home, ".pruned"),
		filepath.Join(home, ".replaced"),
		filepath.Join(home, ".templated"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("owned = %#v, want %#v", got, want)
	}
}

func TestRemoveOwnedPaths(t *testing.T) {
	owned := []string{"/a", "/b", "/c"}
	got := RemoveOwnedPaths(owned, []string{"/b", "/missing"})
	want := []string{"/a", "/c"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("RemoveOwnedPaths = %#v, want %#v", got, want)
	}
}

func TestComputeOwnedFiles_RejectsRelativeTarget(t *testing.T) {
	_, err := ComputeOwnedFiles(nil, plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionLinkCreate, Name: "relative/path", Source: "src"},
	}}, "/cfg")
	if err == nil {
		t.Fatal("expected error for relative target")
	}
}

func TestLoadLock_OldLockWithoutAppliedHashes(t *testing.T) {
	dir := t.TempDir()
	old := `{"manifest_hash":"abc","applied_at":"2026-05-18T12:00:00Z","owned_files":["/x"]}` + "\n"
	if err := os.WriteFile(paths.LockFile(dir), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	lock, err := LoadLock(dir)
	if err != nil {
		t.Fatalf("LoadLock: %v", err)
	}
	if lock.AppliedHashes != nil {
		t.Fatalf("AppliedHashes = %#v, want nil for old locks", lock.AppliedHashes)
	}
}

func TestRecordAppliedHashes(t *testing.T) {
	dir := t.TempDir()
	written := filepath.Join(dir, "written")
	kept := filepath.Join(dir, "kept")
	gone := filepath.Join(dir, "gone")
	if err := os.WriteFile(written, []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := map[string]string{
		written:          "stale",
		kept:             "kept-hash",
		gone:             "gone-hash",
		"/not/owned/any": "x",
	}
	got := RecordAppliedHashes(prev, []string{written, gone}, []string{written, kept, gone})
	want := map[string]string{
		written: generation.HashBytes([]byte("new\n")),
		kept:    "kept-hash",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("hashes = %#v, want %#v", got, want)
	}
	if prev[written] != "stale" {
		t.Fatal("RecordAppliedHashes must not mutate prev")
	}
	if RecordAppliedHashes(nil, nil, nil) != nil {
		t.Fatal("empty result should be nil")
	}
}

func TestPersistApplyState_RecordsAppliedHashes(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	target := filepath.Join(home, "zshrc")
	other := filepath.Join(home, "other")
	// Edited after the write, before finalize: the payload hash is recorded.
	if err := os.WriteFile(target, []byte("edited during the run\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := Lock{OwnedFiles: []string{other}, AppliedHashes: map[string]string{other: "other-hash"}}
	if err := WriteJSONAtomic(paths.LockFile(dir), prev); err != nil {
		t.Fatal(err)
	}
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionManagedCopy, Name: target, Value: generation.HashBytes([]byte("applied\n"))},
		{Type: plan.ActionFormulaInstall, Name: "git"},
	}}
	owned := []string{other, target}
	if err := PersistApplyState(dir, config.Manifest{}, p, time.Now(), owned, "g1"); err != nil {
		t.Fatal(err)
	}
	lock, err := LoadLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		target: generation.HashBytes([]byte("applied\n")),
		other:  "other-hash",
	}
	if !reflect.DeepEqual(lock.AppliedHashes, want) {
		t.Fatalf("AppliedHashes = %#v, want %#v", lock.AppliedHashes, want)
	}
	data, err := os.ReadFile(paths.LockFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["applied_hashes"]; !ok {
		t.Fatalf("lock.json missing applied_hashes: %s", data)
	}
}

func TestRecordInSyncHashes(t *testing.T) {
	owned := "/home/u/.zshrc"
	notOwned := "/home/u/.vimrc"
	drift := "/home/u/.netrc"
	differ := "/home/u/.gitconfig"
	st := func(path string, kind generation.FileStatusKind, entry, live string) generation.FileStatus {
		return generation.FileStatus{
			Entry:      generation.FileEntry{Target: path, Hash: entry},
			TargetPath: path,
			Kind:       kind,
			LiveHash:   live,
		}
	}
	prev := map[string]string{differ: "old"}
	lock := Lock{OwnedFiles: []string{owned, drift, differ}, AppliedHashes: prev}
	got := RecordInSyncHashes(lock, []generation.FileStatus{
		st(owned, generation.FileStatusSame, "h1", "h1"),
		st(notOwned, generation.FileStatusSame, "h2", "h2"),
		st(drift, generation.FileStatusModeDrift, "h3", "h3"),
		st(differ, generation.FileStatusDiffer, "new", "edited"),
	})
	want := map[string]string{owned: "h1", drift: "h3", differ: "old"}
	if !reflect.DeepEqual(got.AppliedHashes, want) {
		t.Fatalf("AppliedHashes = %v, want %v", got.AppliedHashes, want)
	}
	if len(prev) != 1 {
		t.Fatalf("prev mutated: %v", prev)
	}
	if RecordInSyncHashes(Lock{}, nil).AppliedHashes != nil {
		t.Fatal("empty lock should keep nil AppliedHashes")
	}
}

func TestPersistApplyState_RecordsInSyncTargets(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	configDir := filepath.Join(root, "cfg")
	target := filepath.Join(root, "home", ".zshrc")
	for path, body := range map[string]string{
		filepath.Join(configDir, "zshrc"): "in sync\n",
		target:                            "in sync\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := config.Manifest{Files: config.Files{Managed: []config.ManagedFile{{Source: "zshrc", Target: target}}}}
	res, err := generation.Build(stateDir, configDir, m, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// Owned from an old lock without applied_hashes; nothing was written.
	if err := PersistApplyState(stateDir, m, plan.Plan{}, time.Now(), []string{target}, res.Manifest.ID); err != nil {
		t.Fatal(err)
	}
	lock, err := LoadLock(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if want := generation.HashBytes([]byte("in sync\n")); lock.AppliedHashes[target] != want {
		t.Fatalf("AppliedHashes = %v, want %s for in-sync target", lock.AppliedHashes, want)
	}
}

func TestAddOwnedPaths_NewSpellingReplacesCaseVariant(t *testing.T) {
	got := AddOwnedPaths([]string{"/Users/me/Foo", "/Users/me/bar"}, []string{"/Users/me/foo"})
	want := []string{"/Users/me/bar", "/Users/me/foo"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("owned = %v, want %v", got, want)
	}
	hashes := RecordWrittenHashes(map[string]string{"/Users/me/Foo": "v1"}, map[string]string{"/Users/me/foo": "v2"}, got)
	if len(hashes) != 1 || hashes["/Users/me/foo"] != "v2" {
		t.Fatalf("hashes = %v, want only the new spelling", hashes)
	}
}
