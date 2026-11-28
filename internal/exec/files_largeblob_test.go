package exec

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/plan"
)

// largeBlobSize is one byte over the old 64 MiB blob read cap.
const largeBlobSize = 64<<20 + 1

// buildManagedGeneration builds a generation holding one managed file and
// returns its id and entry.
func buildManagedGeneration(t *testing.T, stateDir, configDir, target string, at time.Time) (string, generation.FileEntry) {
	t.Helper()
	m := config.Manifest{Files: config.Files{Managed: []config.ManagedFile{{Source: "payload", Target: target}}}}
	res, err := generation.Build(stateDir, configDir, m, at)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Manifest.Files) != 1 {
		t.Fatalf("files = %+v", res.Manifest.Files)
	}
	return res.Manifest.ID, res.Manifest.Files[0]
}

func applyGenerationEntry(t *testing.T, stateDir, genID string, e generation.FileEntry) error {
	t.Helper()
	p := plan.Plan{Actions: []plan.Action{{Type: plan.ActionManagedCopy, Name: e.Target, Value: e.Hash, Kind: e.Mode}}}
	_, err := ApplyManagedCopies(context.Background(), p, FileApplyOptions{StateDir: stateDir, GenerationID: genID}, nil)
	return err
}

// A generation blob over 64 MiB applies, and rolling back to that generation
// after a smaller one was applied writes it again.
func TestApplyManagedCopies_LargeGenerationBlobAndRollback(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	configDir := filepath.Join(root, "cfg")
	target := filepath.Join(root, "home", "big.bin")
	src := filepath.Join(configDir, "payload")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(largeBlobSize); err != nil { // sparse, fast to create
		t.Fatal(err)
	}
	_ = f.Close()

	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	bigID, bigEntry := buildManagedGeneration(t, stateDir, configDir, target, at)
	if err := applyGenerationEntry(t, stateDir, bigID, bigEntry); err != nil {
		t.Fatalf("apply large blob: %v", err)
	}
	assertTargetHash(t, target, bigEntry.Hash, largeBlobSize)

	if err := os.WriteFile(src, []byte("small\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	smallID, smallEntry := buildManagedGeneration(t, stateDir, configDir, target, at.Add(time.Hour))
	if err := applyGenerationEntry(t, stateDir, smallID, smallEntry); err != nil {
		t.Fatal(err)
	}
	assertTargetHash(t, target, smallEntry.Hash, 6)

	// Rollback re-applies the large generation's blob.
	if err := applyGenerationEntry(t, stateDir, bigID, bigEntry); err != nil {
		t.Fatalf("rollback to large blob: %v", err)
	}
	assertTargetHash(t, target, bigEntry.Hash, largeBlobSize)
}

// A blob whose bytes do not match its hash fails the write and leaves the
// target untouched, with no temp file left behind.
func TestApplyManagedCopies_CorruptBlobLeavesTarget(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	hash := generation.HashBytes([]byte("expected\n"))
	writeFileMode(t, generation.BlobPath(stateDir, "g1", hash), "corrupt\n", 0o644)
	target := filepath.Join(root, "home", ".rc")
	writeFileMode(t, target, "old\n", 0o644)

	err := applyGenerationEntry(t, stateDir, "g1", generation.FileEntry{Target: target, Hash: hash, Mode: "0644"})
	if err == nil || !strings.Contains(err.Error(), "hash mismatch") {
		t.Fatalf("err = %v, want a hash mismatch", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "old\n" {
		t.Fatalf("target = %q, want it untouched", got)
	}
	entries, _ := os.ReadDir(filepath.Dir(target))
	if len(entries) != 1 {
		t.Fatalf("dir entries = %v, want only the target", entries)
	}
}

func assertTargetHash(t *testing.T, path, hash string, size int64) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Size() != size {
		t.Fatalf("target mode=%v size=%d, want regular file of %d bytes", info.Mode(), info.Size(), size)
	}
	got, err := generation.HashFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != hash {
		t.Fatalf("target hash = %s, want %s", got, hash)
	}
}
