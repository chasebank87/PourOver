package engine

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/configgit"
)

// AutoPushResult reports what AutoPushConfig did.
type AutoPushResult struct {
	// Attempted is true when backup.git.enabled and backup.git.auto_push are set.
	Attempted bool
	// Pushed is true when changes were committed and pushed.
	Pushed bool
	// Warning is a user-facing, non-fatal problem ("" when none). Auto-push
	// never fails an apply.
	Warning string
}

// AutoPushConfig commits and pushes the config dir after a successful apply
// when backup.git.enabled and backup.git.auto_push are on. Problems come back
// as AutoPushResult.Warning, never as an error, so callers (CLI apply/upgrade
// and the TUI) only print them. Callers skip it after a cancelled or failed
// apply, and for rollback.
func AutoPushConfig(configPath string, manifest config.Manifest, at time.Time) AutoPushResult {
	if !manifest.Backup.Git.Enabled || !manifest.Backup.Git.AutoPush {
		return AutoPushResult{}
	}
	res := AutoPushResult{Attempted: true}
	cfgDir := filepath.Dir(configPath)
	if !configgit.IsRepo(cfgDir) {
		res.Warning = fmt.Sprintf("warning: backup.git.enabled but %s is not a git repo", cfgDir)
		return res
	}
	branch := manifest.Backup.Git.Branch
	if branch == "" {
		branch = "main"
	}
	if at.IsZero() {
		at = time.Now()
	}
	pushed, err := configgit.CommitAndPushIfDirty(cfgDir, branch, at)
	if err != nil {
		res.Warning = fmt.Sprintf("warning: config git auto-push failed: %v", err)
		return res
	}
	res.Pushed = pushed
	return res
}
