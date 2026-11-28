package state

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriteLocalSnapshot_CopiesLockAndPlan(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lock.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "last-plan.json"), []byte(`{"actions":[]}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 5, 18, 12, 0, 0, 0, time.UTC)
	snap, err := WriteLocalSnapshot(dir, at)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "snapshots", "2026-05-18T12-00-00Z")
	if snap != want {
		t.Fatalf("snap = %q, want %q", snap, want)
	}
	for _, base := range []string{"lock.json", "last-plan.json"} {
		if _, err := os.Stat(filepath.Join(snap, base)); err != nil {
			t.Fatalf("%s: %v", base, err)
		}
	}
}

func TestWriteLocalSnapshot_NothingToBackUp(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 5, 18, 12, 0, 0, 0, time.UTC)
	snap, err := WriteLocalSnapshot(dir, at)
	if !errors.Is(err, ErrNothingToSnapshot) {
		t.Fatalf("err = %v, want ErrNothingToSnapshot", err)
	}
	if snap != "" {
		t.Fatalf("snap = %q, want empty", snap)
	}
	if _, err := os.Stat(filepath.Join(dir, "snapshots")); !os.IsNotExist(err) {
		t.Fatalf("snapshots dir should not be created, stat err = %v", err)
	}
}

func TestWriteLocalSnapshot_LockOnly(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lock.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := WriteLocalSnapshot(dir, time.Date(2026, 5, 18, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(snap, "lock.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(snap, "last-plan.json")); !os.IsNotExist(err) {
		t.Fatalf("last-plan.json should be absent, stat err = %v", err)
	}
}
