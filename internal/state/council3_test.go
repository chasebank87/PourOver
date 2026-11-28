package state

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
)

func TestWrittenPayloadHashes(t *testing.T) {
	a := "/home/u/.zshrc"
	b := "/home/u/.vimrc"
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionManagedCopy, Name: a, Value: "ha"},
		{Type: plan.ActionLinkUpdate, Name: b}, // no payload hash
		{Type: plan.ActionFormulaInstall, Name: "git", Value: "x"},
	}}
	got := WrittenPayloadHashes(p, "g1", []string{a, b})
	if want := map[string]string{a: "ha", b: ""}; !reflect.DeepEqual(got, want) {
		t.Fatalf("hashes = %v, want %v", got, want)
	}
	// Without a generation the payload is not a blob: unknown.
	if got := WrittenPayloadHashes(p, "", []string{a}); got[a] != "" {
		t.Fatalf("no generation: %v", got)
	}
}

func TestRecordWrittenHashes(t *testing.T) {
	prev := map[string]string{"/a": "old", "/b": "keep", "/c": "unknown-now", "/gone": "x"}
	got := RecordWrittenHashes(prev, map[string]string{"/a": "new", "/c": ""}, []string{"/a", "/b", "/c"})
	if want := map[string]string{"/a": "new", "/b": "keep"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("hashes = %v, want %v", got, want)
	}
	if prev["/a"] != "old" {
		t.Fatal("prev mutated")
	}
	if RecordWrittenHashes(nil, nil, nil) != nil {
		t.Fatal("empty result should be nil")
	}
}

func TestPersistApplyState_LastPlanFailureKeepsLock(t *testing.T) {
	dir := t.TempDir()
	prev := Lock{ManifestHash: "old", AppliedAt: "2026-01-01T00:00:00Z", GenerationID: "g0", RemovalsDeclinedSet: "k"}
	if err := WriteJSONAtomic(paths.LockFile(dir), prev); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(paths.LastPlanFile(dir), "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := PersistApplyState(dir, config.Manifest{}, plan.Plan{}, time.Now(), nil, "g1"); err == nil {
		t.Fatal("want last-plan.json error")
	}
	got, err := LoadLock(dir)
	if err != nil || !reflect.DeepEqual(got, prev) {
		t.Fatalf("lock = %+v (%v), want unchanged %+v", got, err, prev)
	}
	// A successful write keeps the saved removal answer.
	if err := os.RemoveAll(paths.LastPlanFile(dir)); err != nil {
		t.Fatal(err)
	}
	if err := PersistApplyState(dir, config.Manifest{}, plan.Plan{}, time.Now(), nil, "g1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := LoadLock(dir); got.RemovalsDeclinedSet != "k" || got.GenerationID != "g1" {
		t.Fatalf("lock = %+v", got)
	}
}

func TestAppendActivations_CapsAndKeepsOrder(t *testing.T) {
	dir := t.TempDir()
	if _, exists, err := LoadActivations(dir); exists || err != nil {
		t.Fatalf("missing file: exists=%v err=%v", exists, err)
	}
	for i := 0; i < MaxActivations+5; i++ {
		if err := AppendActivations(dir, ActivationRecord{GenerationID: fmt.Sprintf("g%03d", i), At: ActivationStamp(time.Unix(int64(i), 0))}); err != nil {
			t.Fatal(err)
		}
	}
	recs, exists, err := LoadActivations(dir)
	if err != nil || !exists || len(recs) != MaxActivations {
		t.Fatalf("len = %d exists=%v err=%v", len(recs), exists, err)
	}
	if recs[0].GenerationID != "g005" || recs[len(recs)-1].GenerationID != fmt.Sprintf("g%03d", MaxActivations+4) {
		t.Fatalf("kept %s..%s", recs[0].GenerationID, recs[len(recs)-1].GenerationID)
	}
	if err := os.WriteFile(ActivationsFile(dir), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AppendActivations(dir, ActivationRecord{GenerationID: "x"}); err == nil {
		t.Fatal("corrupt activations.json: want error, not overwrite")
	}
}
