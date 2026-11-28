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

// Alternating between two generations keeps one record each (the latest),
// so the file does not grow; the cap drops only generations beyond the
// newest MaxActivations distinct ones.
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
	if len(recs) != 3 || recs[0].GenerationID != "old" || recs[1].GenerationID != "x" || recs[2].GenerationID != "y" {
		t.Fatalf("records = %+v, want old, x, y", recs)
	}
	if recs[2].At != ActivationStamp(time.Unix(int64(n), 0)) || recs[1].At != ActivationStamp(time.Unix(int64(n-1), 0)) {
		t.Fatalf("records = %+v, want the latest time of x and y", recs)
	}
	// Re-activating x moves it to the end (most recent).
	add("x")
	recs, _, _ = LoadActivations(dir)
	if len(recs) != 3 || recs[1].GenerationID != "y" || recs[2].GenerationID != "x" {
		t.Fatalf("records = %+v, want old, y, x", recs)
	}
	for i := 0; i < MaxActivations-2; i++ {
		add(fmt.Sprintf("g%03d", i))
	}
	recs, _, _ = LoadActivations(dir)
	distinct := map[string]bool{}
	for _, r := range recs {
		distinct[r.GenerationID] = true
	}
	if len(recs) != MaxActivations || len(distinct) != MaxActivations || distinct["old"] || !distinct["x"] || !distinct["y"] {
		t.Fatalf("got %d records, %d distinct (old %v, x %v, y %v), want %d without old", len(recs), len(distinct), distinct["old"], distinct["x"], distinct["y"], MaxActivations)
	}
	if recs[0].GenerationID != "y" || recs[1].GenerationID != "x" {
		t.Fatalf("oldest records = %+v, want y then x", recs[:2])
	}
}

// Records appended in one call (a rebuild seed plus the new activation) are
// deduplicated the same way.
func TestAppendActivations_DedupesWithinOneCall(t *testing.T) {
	dir := t.TempDir()
	at := func(s int64) string { return ActivationStamp(time.Unix(s, 0)) }
	if err := AppendActivations(dir,
		ActivationRecord{GenerationID: "a", At: at(1)},
		ActivationRecord{GenerationID: "b", At: at(2)},
		ActivationRecord{GenerationID: "a", At: at(3)},
		ActivationRecord{GenerationID: "b", At: at(4)},
	); err != nil {
		t.Fatal(err)
	}
	recs, _, _ := LoadActivations(dir)
	if len(recs) != 2 || recs[0].GenerationID != "a" || recs[0].At != at(3) || recs[1].GenerationID != "b" || recs[1].At != at(4) {
		t.Fatalf("records = %+v, want a@3 then b@4", recs)
	}
}
