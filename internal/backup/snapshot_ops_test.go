package backup

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/state"
)

func TestSnapshotAndMirror_WhenEnabled(t *testing.T) {
	stateDir := t.TempDir()
	iCloud := t.TempDir()
	if err := os.WriteFile(filepath.Join(stateDir, "lock.json"), []byte(`{"manifest_hash":"x"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "last-plan.json"), []byte(`{"actions":[]}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := config.Manifest{Backup: config.Backup{ICloud: config.ICloudBackup{
		Enabled: true,
		Path:    iCloud,
	}}}
	at := time.Date(2026, 5, 18, 15, 0, 0, 0, time.UTC)

	result, err := SnapshotAndMirror(stateDir, m, at)
	if err != nil {
		t.Fatalf("SnapshotAndMirror: %v", err)
	}
	if result.LocalSnapshot == "" || result.MirroredTo == "" {
		t.Fatalf("result = %#v", result)
	}
	if _, err := os.Stat(filepath.Join(result.LocalSnapshot, "lock.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(result.MirroredTo, "lock.json")); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotAndMirror_DisabledSkipsMirror(t *testing.T) {
	stateDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(stateDir, "lock.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := config.Manifest{Backup: config.Backup{ICloud: config.ICloudBackup{Enabled: false}}}
	at := time.Date(2026, 5, 18, 15, 0, 0, 0, time.UTC)
	result, err := SnapshotAndMirror(stateDir, m, at)
	if err != nil {
		t.Fatal(err)
	}
	if result.LocalSnapshot == "" {
		t.Fatal("expected local snapshot")
	}
	if result.MirroredTo != "" {
		t.Fatalf("unexpected mirror: %q", result.MirroredTo)
	}
}

func TestRestoreSnapshot_CopiesIntoStateDir(t *testing.T) {
	stateDir := t.TempDir()
	snap := filepath.Join(t.TempDir(), "snapshots", "2026-05-18T15-00-00Z")
	if err := os.MkdirAll(snap, 0o755); err != nil {
		t.Fatal(err)
	}
	lock := state.Lock{ManifestHash: "restored", AppliedAt: "2026-05-18T15:00:00Z"}
	data, _ := json.Marshal(lock)
	if err := os.WriteFile(filepath.Join(snap, "lock.json"), append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(snap, "last-plan.json"), []byte(`{"actions":[]}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := RestoreSnapshot(snap, stateDir); err != nil {
		t.Fatalf("RestoreSnapshot: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(stateDir, "lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	var unlocked state.Lock
	if err := json.Unmarshal(got, &unlocked); err != nil {
		t.Fatal(err)
	}
	if unlocked.ManifestHash != "restored" {
		t.Fatalf("lock = %#v", unlocked)
	}
}

func TestLatestSnapshot_PicksNewest(t *testing.T) {
	stateDir := t.TempDir()
	snaps := filepath.Join(stateDir, "snapshots")
	for _, name := range []string{"2026-05-18T10-00-00Z", "2026-05-18T12-00-00Z", "2026-05-18T11-00-00Z"} {
		writeSnapFile(t, filepath.Join(snaps, name), "lock.json", "{}\n")
	}
	got, err := LatestSnapshot(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(got) != "2026-05-18T12-00-00Z" {
		t.Fatalf("got %q", got)
	}
}

func writeSnapFile(t *testing.T, dir, base, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, base), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreSnapshot_RefusesEmptySnapshot(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	snap := filepath.Join(t.TempDir(), "snapshots", "2026-05-18T15-00-00Z")
	if err := os.MkdirAll(snap, 0o755); err != nil {
		t.Fatal(err)
	}
	err := RestoreSnapshot(snap, stateDir)
	if !errors.Is(err, ErrEmptySnapshot) {
		t.Fatalf("err = %v, want ErrEmptySnapshot", err)
	}
	if _, statErr := os.Stat(stateDir); !os.IsNotExist(statErr) {
		t.Fatalf("state dir should not be created on refused restore: %v", statErr)
	}
}

func TestRestoreSnapshotReport_PartialListsMissing(t *testing.T) {
	stateDir := t.TempDir()
	// Existing last-plan.json must survive a restore from a lock-only snapshot.
	if err := os.WriteFile(filepath.Join(stateDir, "last-plan.json"), []byte("old-plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "snapshots", "2026-05-18T15-00-00Z")
	writeSnapFile(t, snap, "lock.json", `{"manifest_hash":"restored"}`+"\n")

	report, err := RestoreSnapshotReport(snap, stateDir)
	if err != nil {
		t.Fatalf("RestoreSnapshotReport: %v", err)
	}
	if !report.Partial() {
		t.Fatalf("expected partial report: %#v", report)
	}
	if len(report.Restored) != 1 || report.Restored[0] != "lock.json" {
		t.Fatalf("Restored = %v", report.Restored)
	}
	if len(report.Missing) != 1 || report.Missing[0] != "last-plan.json" {
		t.Fatalf("Missing = %v", report.Missing)
	}
	if w := report.Warning(); !strings.Contains(w, "last-plan.json") {
		t.Fatalf("Warning() = %q, want it to name last-plan.json", w)
	}
	got, _ := os.ReadFile(filepath.Join(stateDir, "lock.json"))
	if !strings.Contains(string(got), "restored") {
		t.Fatalf("lock.json = %q", got)
	}
	plan, _ := os.ReadFile(filepath.Join(stateDir, "last-plan.json"))
	if string(plan) != "old-plan\n" {
		t.Fatalf("last-plan.json changed: %q", plan)
	}
}

func TestRestoreSnapshotReport_CompleteHasNoWarning(t *testing.T) {
	snap := filepath.Join(t.TempDir(), "snap")
	writeSnapFile(t, snap, "lock.json", "{}\n")
	writeSnapFile(t, snap, "last-plan.json", "{}\n")
	report, err := RestoreSnapshotReport(snap, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if report.Partial() || report.Warning() != "" || len(report.Restored) != 2 {
		t.Fatalf("report = %#v", report)
	}
}

func TestLatestSnapshot_SkipsEmptySnapshots(t *testing.T) {
	stateDir := t.TempDir()
	snaps := filepath.Join(stateDir, "snapshots")
	writeSnapFile(t, filepath.Join(snaps, "2026-05-18T10-00-00Z"), "last-plan.json", "{}\n")
	if err := os.MkdirAll(filepath.Join(snaps, "2026-05-18T12-00-00Z"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := LatestSnapshot(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(got) != "2026-05-18T10-00-00Z" {
		t.Fatalf("got %q, want the newest non-empty snapshot", got)
	}
}

func TestLatestSnapshot_AllEmptyErrors(t *testing.T) {
	stateDir := t.TempDir()
	for _, name := range []string{"2026-05-18T10-00-00Z", "2026-05-18T12-00-00Z"} {
		if err := os.MkdirAll(filepath.Join(stateDir, "snapshots", name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_, err := LatestSnapshot(stateDir)
	if err == nil || !strings.Contains(err.Error(), "no usable snapshots") {
		t.Fatalf("err = %v, want no usable snapshots", err)
	}
}
