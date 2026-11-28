package engine

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
)

func TestAutoPushConfig_DisabledIsNoop(t *testing.T) {
	t.Parallel()
	var m config.Manifest
	m.Backup.Git.Enabled = true // auto_push off
	res := AutoPushConfig(filepath.Join(t.TempDir(), "pourover.lua"), m, time.Now())
	if res.Attempted || res.Pushed || res.Warning != "" {
		t.Fatalf("res = %+v, want zero", res)
	}
}

func TestAutoPushConfig_NotARepoWarns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var m config.Manifest
	m.Backup.Git.Enabled = true
	m.Backup.Git.AutoPush = true
	res := AutoPushConfig(filepath.Join(dir, "pourover.lua"), m, time.Now())
	if !res.Attempted || res.Pushed {
		t.Fatalf("res = %+v, want attempted, not pushed", res)
	}
	if !strings.Contains(res.Warning, "is not a git repo") || !strings.Contains(res.Warning, dir) {
		t.Fatalf("Warning = %q", res.Warning)
	}
}
