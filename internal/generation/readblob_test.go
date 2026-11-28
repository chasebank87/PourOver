package generation_test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/chasebank87/PourOver/internal/generation"
)

func TestReadBlob_FIFOIsAnErrorNotAHang(t *testing.T) {
	stateDir := t.TempDir()
	path := generation.BlobPath(stateDir, "g1", "deadbeef")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	withTimeout(t, func() {
		_, err := generation.ReadBlob(stateDir, "g1", "deadbeef")
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("err = %v, want a not-a-regular-file error", err)
		}
	})
}

func TestReadBlob_RegularAndTooLarge(t *testing.T) {
	stateDir := t.TempDir()
	path := generation.BlobPath(stateDir, "g1", "small")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if data, err := generation.ReadBlob(stateDir, "g1", "small"); err != nil || string(data) != "hello" {
		t.Fatalf("ReadBlob = %q, %v", data, err)
	}
	big := generation.BlobPath(stateDir, "g1", "big")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	// Sparse file one byte over the cap.
	if err := f.Truncate(generation.MaxBlobSize + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if _, err := generation.ReadBlob(stateDir, "g1", "big"); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("err = %v, want a size error", err)
	}
}

func TestSetCurrent_FailureLeavesMarker(t *testing.T) {
	stateDir := t.TempDir()
	if err := generation.SetCurrent(stateDir, "a"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(generation.CurrentPath(stateDir)+".tmp", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := generation.SetCurrent(stateDir, "b"); err == nil {
		t.Fatal("SetCurrent succeeded with current.tmp blocked")
	}
	if cur, _ := generation.Current(stateDir); cur != "a" {
		t.Fatalf("current = %q, want a", cur)
	}
}

func TestPrune_ActivationOrderKeepsMostRecentlyActivated(t *testing.T) {
	stateDir := t.TempDir()
	var ids []string
	for _, id := range []string{
		"20260301T000000.000000000Z-a", "20260301T010000.000000000Z-b", "20260301T020000.000000000Z-c",
		"20260301T030000.000000000Z-d", "20260301T040000.000000000Z-e",
	} {
		if err := os.MkdirAll(generation.Dir(stateDir, id), 0o755); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := generation.SetCurrent(stateDir, ids[4]); err != nil {
		t.Fatal(err)
	}
	activated := map[string]struct{}{}
	for _, id := range ids {
		activated[id] = struct{}{}
	}
	// Activated newest-first: e (current), a, d, a, c, b. Keep 2 → a and d.
	order := []string{ids[4], ids[0], ids[3], ids[0], ids[2], ids[1]}
	if err := generation.Prune(stateDir, generation.PruneOptions{Activated: activated, ActivationOrder: order, KeepActivated: 2}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false, false, true, true} {
		_, err := os.Stat(generation.Dir(stateDir, ids[i]))
		if (err == nil) != want {
			t.Fatalf("%s kept = %v, want %v", ids[i], err == nil, want)
		}
	}
}
