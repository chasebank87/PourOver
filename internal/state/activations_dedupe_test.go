package state

import (
	"fmt"
	"testing"
	"time"
)

// A no-op re-apply of the newest generation updates its record instead of
// adding one, so earlier generations are not aged out.
func TestAppendActivations_SameGenerationUpdatesNewest(t *testing.T) {
	dir := t.TempDir()
	if err := AppendActivations(dir, ActivationRecord{GenerationID: "a", At: ActivationStamp(time.Unix(1, 0))}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxActivations+10; i++ {
		if err := AppendActivations(dir, ActivationRecord{GenerationID: "b", At: ActivationStamp(time.Unix(int64(10+i), 0)), Kind: HistoryKindApply}); err != nil {
			t.Fatal(err)
		}
	}
	recs, _, err := LoadActivations(dir)
	if err != nil || len(recs) != 2 || recs[0].GenerationID != "a" || recs[1].GenerationID != "b" {
		t.Fatalf("records = %+v (%v), want a then b", recs, err)
	}
	if recs[1].At != ActivationStamp(time.Unix(int64(10+MaxActivations+9), 0)) {
		t.Fatalf("b at = %s, want the latest", recs[1].At)
	}
}

// The cap counts distinct generations: alternating between two generations
// never drops either, and only generations beyond the newest MaxActivations
// distinct ones are dropped.
func TestAppendActivations_CapsByDistinctGenerations(t *testing.T) {
	dir := t.TempDir()
	n := 0
	add := func(id string) {
		t.Helper()
		n++
		if err := AppendActivations(dir, ActivationRecord{GenerationID: id, At: ActivationStamp(time.Unix(int64(n), 0))}); err != nil {
			t.Fatal(err)
		}
	}
	add("old")
	for i := 0; i < MaxActivations; i++ {
		add("x")
		add("y")
	}
	recs, _, _ := LoadActivations(dir)
	if len(recs) != 2*MaxActivations+1 || recs[0].GenerationID != "old" {
		t.Fatalf("got %d records starting %+v, want all %d kept", len(recs), recs[0], 2*MaxActivations+1)
	}
	for i := 0; i < MaxActivations-1; i++ {
		add(fmt.Sprintf("g%03d", i))
	}
	recs, _, _ = LoadActivations(dir)
	distinct := map[string]bool{}
	for _, r := range recs {
		distinct[r.GenerationID] = true
	}
	if len(distinct) != MaxActivations || distinct["old"] || distinct["x"] || !distinct["y"] {
		t.Fatalf("distinct = %d (old %v, x %v, y %v), want %d without old and x", len(distinct), distinct["old"], distinct["x"], distinct["y"], MaxActivations)
	}
}
