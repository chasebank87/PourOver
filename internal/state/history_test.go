package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
)

func TestAppendHistory_WritesTimestampedFile(t *testing.T) {
	dir := t.TempDir()
	ts := time.Date(2026, 5, 18, 12, 30, 45, 0, time.UTC)
	entry := HistoryEntry{
		Timestamp:    ts.UTC().Format(time.RFC3339),
		Success:      true,
		ActionCount:  1,
		Actions:      []plan.Action{{Type: plan.ActionFormulaInstall, Name: "fzf"}},
		ManifestHash: "abc",
	}

	path, err := AppendHistory(dir, entry, ts)
	if err != nil {
		t.Fatalf("AppendHistory: %v", err)
	}
	if filepath.Base(path) != "2026-05-18T12-30-45.000000000Z.json" {
		t.Fatalf("filename = %q, want ISO-like prefix", filepath.Base(path))
	}
	if filepath.Dir(path) != paths.HistoryDir(dir) {
		t.Fatalf("dir = %q", filepath.Dir(path))
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got HistoryEntry
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Success || got.ActionCount != 1 || got.Actions[0].Name != "fzf" {
		t.Fatalf("got %#v", got)
	}
}

func TestAppendHistory_FailureEntry(t *testing.T) {
	dir := t.TempDir()
	ts := time.Date(2026, 5, 18, 13, 0, 0, 0, time.UTC)
	entry := HistoryEntry{
		Timestamp:   ts.UTC().Format(time.RFC3339),
		Success:     false,
		Error:       "brew install fzf: exit 1",
		ActionCount: 2,
		Actions: []plan.Action{
			{Type: plan.ActionFormulaInstall, Name: "fzf"},
			{Type: plan.ActionCaskInstall, Name: "raycast"},
		},
	}
	path, err := AppendHistory(dir, entry, ts)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got HistoryEntry
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Success || got.Error == "" {
		t.Fatalf("got %#v", got)
	}
}

func TestAppendHistory_SameInstantNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 11, 28, 18, 33, 53, 123456789, time.UTC)
	var got []string
	for i := 0; i < 3; i++ {
		path, err := AppendHistory(dir, HistoryEntry{ActionCount: i}, at)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, filepath.Base(path))
	}
	want := []string{
		"2026-11-28T18-33-53.123456789Z.json",
		"2026-11-28T18-33-53.123456789Z_001.json",
		"2026-11-28T18-33-53.123456789Z_002.json",
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("names = %v, want %v", got, want)
		}
		data, err := os.ReadFile(filepath.Join(paths.HistoryDir(dir), got[i]))
		if err != nil {
			t.Fatal(err)
		}
		var e HistoryEntry
		if err := json.Unmarshal(data, &e); err != nil || e.ActionCount != i {
			t.Fatalf("%s = %+v err=%v, want action_count %d", got[i], e, err, i)
		}
	}
	// Name order is write order.
	sorted := append([]string(nil), got...)
	SortHistoryFiles(sorted)
	if sorted[0] != got[2] || sorted[2] != got[0] {
		t.Fatalf("SortHistoryFiles = %v, want newest first", sorted)
	}
}

func TestAppendHistory_SameSecondDistinctNames(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 11, 28, 18, 33, 53, 0, time.UTC)
	p1, err := AppendHistory(dir, HistoryEntry{}, base.Add(100*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	p2, err := AppendHistory(dir, HistoryEntry{}, base.Add(200*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if p1 == p2 {
		t.Fatalf("same-second writes share %s", p1)
	}
	if !HistoryFileLess(filepath.Base(p1), filepath.Base(p2)) || filepath.Base(p1) >= filepath.Base(p2) {
		t.Fatalf("%s should sort before %s", p1, p2)
	}
}

func TestParseHistoryFileName_OldAndNew(t *testing.T) {
	cases := []struct {
		name string
		want time.Time
		seq  int
	}{
		{"2026-05-18T12-30-45Z.json", time.Date(2026, 5, 18, 12, 30, 45, 0, time.UTC), 0},
		{"2026-05-18T12-30-45.000000007Z.json", time.Date(2026, 5, 18, 12, 30, 45, 7, time.UTC), 0},
		{"2026-05-18T12-30-45.000000007Z_012.json", time.Date(2026, 5, 18, 12, 30, 45, 7, time.UTC), 12},
	}
	for _, tc := range cases {
		got, seq, ok := ParseHistoryFileName(tc.name)
		if !ok || !got.Equal(tc.want) || seq != tc.seq {
			t.Fatalf("%s: got %v seq=%d ok=%v", tc.name, got, seq, ok)
		}
	}
	if _, _, ok := ParseHistoryFileName("notes.json"); ok {
		t.Fatal("notes.json parsed")
	}
	names := []string{
		"2026-05-18T12-30-46Z.json",
		"2026-05-18T12-30-45.500000000Z.json",
		"2026-05-18T12-30-45Z.json",
		"2026-05-19T00-00-00.000000000Z.json",
	}
	SortHistoryFiles(names)
	want := []string{
		"2026-05-19T00-00-00.000000000Z.json",
		"2026-05-18T12-30-46Z.json",
		"2026-05-18T12-30-45.500000000Z.json",
		"2026-05-18T12-30-45Z.json",
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("sorted = %v, want %v", names, want)
		}
	}
}

func TestHistoryEntry_Kind(t *testing.T) {
	e := NewHistoryEntry(plan.Plan{}, "", time.Now(), nil)
	data, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"kind"`) {
		t.Fatalf("empty kind serialized: %s", data)
	}
	data, err = json.Marshal(e.WithKind(HistoryKindRollback))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"kind":"rollback"`) {
		t.Fatalf("kind missing: %s", data)
	}
	if e.Kind != "" {
		t.Fatal("WithKind mutated the receiver")
	}
}
