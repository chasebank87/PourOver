package generation_test

import (
	"io"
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

func TestReadBlob_RegularAndHashMismatch(t *testing.T) {
	stateDir := t.TempDir()
	hash := generation.HashBytes([]byte("hello"))
	path := generation.BlobPath(stateDir, "g1", hash)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if data, err := generation.ReadBlob(stateDir, "g1", hash); err != nil || string(data) != "hello" {
		t.Fatalf("ReadBlob = %q, %v", data, err)
	}
	// A blob whose bytes do not match its name is corrupt.
	if err := os.WriteFile(path, []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := generation.ReadBlob(stateDir, "g1", hash); err == nil || !strings.Contains(err.Error(), "hash mismatch") {
		t.Fatalf("err = %v, want a hash mismatch", err)
	}
}

// Blobs over the old 64 MiB read cap stream through CopyBlob.
func TestCopyBlob_LargerThan64MiB(t *testing.T) {
	stateDir := t.TempDir()
	const size = 64<<20 + 1
	f, err := os.CreateTemp(t.TempDir(), "big")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil { // sparse: all zero bytes
		t.Fatal(err)
	}
	_ = f.Close()
	hash, err := generation.HashFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	path := generation.BlobPath(stateDir, "g1", hash)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.Name(), path); err != nil {
		t.Fatal(err)
	}
	n, err := generation.CopyBlob(io.Discard, stateDir, "g1", hash)
	if err != nil || n != size {
		t.Fatalf("CopyBlob = %d, %v; want %d bytes", n, err, size)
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
