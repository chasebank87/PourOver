package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/generation"
	"github.com/chasebank87/PourOver/internal/plan"
)

// A blob damaged after planning (while the plan waits for confirmation)
// stops Apply before any package action runs.
func TestApply_DamagedBlobStopsBeforePackages(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	configPath, _ := managedFixture(t, root, "body\n")
	b, _, err := BuildGeneration(configPath, stateDir, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	f := b.Manifest.Files[0]
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionFormulaInstall, Name: "fzf"},
		{Type: plan.ActionManagedCopy, Name: f.Target, Value: f.Hash},
	}}
	if err := os.WriteFile(generation.BlobPath(stateDir, b.Manifest.ID, f.Hash), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	runner := &recordingApplyRunner{}
	_, err = Apply(context.Background(), runner, p, ApplyOptions{
		ConfigPath: configPath, StateDir: stateDir, GenerationID: b.Manifest.ID,
		Mode: config.UninstallModeSafe, AutoYes: true, Quiet: true,
	})
	want := "generation " + b.Manifest.ID + " is damaged: frozen content for ~/.config/foo.conf does not match its hash (pick another generation or run pourover build)"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if len(runner.installs) != 0 {
		t.Fatalf("brew installs ran before the blob check: %v", runner.installs)
	}
}
