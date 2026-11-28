package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/exec"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/state"
	"github.com/chasebank87/PourOver/internal/ui"
	"github.com/spf13/cobra"
)

// NewBackupsCmd returns the backups parent command (file backups made by apply).
func NewBackupsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "backups",
		Short: "List, restore and prune file backups made by apply",
		Long: `Apply backs up a file before it replaces or removes it. These commands
list those backups, put one back, and remove old ones.

Old backups are also cleaned up after every successful apply: backups older
than 90 days go, but the newest backup of each file is always kept.
(pourover backup writes state snapshots; that is a different command.)`,
		Args: cobra.ArbitraryArgs,
		RunE: groupRunE,
	}
	cmd.AddCommand(newBackupsListCmd(), newBackupsRestoreCmd(), newBackupsPruneCmd())
	return cmd
}

func newBackupsListCmd() *cobra.Command {
	var target string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List file backups by original path, newest first",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			stateDir, err := paths.DefaultStateDir()
			if err != nil {
				return err
			}
			groups, err := engine.ListFileBackups(stateDir, target)
			if err != nil {
				return err
			}
			return printFileBackups(cmd.OutOrStdout(), groups, jsonFlag(cmd))
		},
	}
	cmd.Flags().StringVar(&target, "target", "", "only backups of this path (and paths under it)")
	return markJSON(cmd)
}

func printFileBackups(out io.Writer, groups []engine.FileBackupGroup, asJSON bool) error {
	if asJSON {
		doc := struct {
			Targets []engine.FileBackupGroup `json:"targets"`
		}{Targets: groups}
		if doc.Targets == nil {
			doc.Targets = []engine.FileBackupGroup{}
		}
		data, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(data))
		return nil
	}
	if len(groups) == 0 {
		fmt.Fprintln(out, "No file backups.")
		return nil
	}
	for i, g := range groups {
		if i > 0 {
			fmt.Fprintln(out)
		}
		fmt.Fprintln(out, paths.DisplayHome(g.Target))
		for _, b := range g.Backups {
			kind := ""
			if b.Dir {
				kind = " (dir)"
			}
			fmt.Fprintf(out, "  %s  %8s%s  %s\n", b.CreatedAt.Local().Format("2006-01-02 15:04:05"), humanBytes(b.Size), kind, paths.DisplayHome(b.Path))
		}
	}
	return nil
}

func newBackupsRestoreCmd() *cobra.Command {
	var autoYes bool
	cmd := &cobra.Command{
		Use:   "restore <backup-path-or-target>",
		Short: "Put a file backup back at its original path",
		Long: `Restore copies a backup back to the path it came from. Pass a backup path
(from pourover backups list) or the original path (e.g. ~/.zshrc), which
restores its newest backup.

If something is at the original path and it differs from the backup, it is
backed up first, so running restore again on the same path undoes this one.
The backup itself is kept. Asks before restoring unless --yes.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runBackupsRestore(cmd, args[0], autoYes)
		},
	}
	cmd.Flags().BoolVar(&autoYes, "yes", false, "restore without asking")
	return cmd
}

func runBackupsRestore(cmd *cobra.Command, selector string, autoYes bool) error {
	stateDir, err := paths.DefaultStateDir()
	if err != nil {
		return err
	}
	lk, err := engine.AcquireRunLock(stateDir)
	if err != nil {
		return err
	}
	defer lk.Release()
	return backupsRestoreIn(cmd, stateDir, selector, autoYes, time.Now())
}

func backupsRestoreIn(cmd *cobra.Command, stateDir, selector string, autoYes bool, now time.Time) error {
	b, err := engine.ResolveFileBackup(stateDir, selector)
	if err != nil {
		return err
	}
	pv, err := engine.PreviewFileRestore(b)
	if err != nil {
		return err
	}
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	target := paths.DisplayHome(b.Target)
	if pv.LiveExists && !pv.LiveDiffers {
		ui.Mutedf(out, "☕ %s already matches the backup from %s; nothing to restore.", target, b.CreatedAt.Local().Format("2006-01-02 15:04:05"))
		return nil
	}
	if !autoYes {
		ui.Mutedf(errOut, "Backup: %s (%s)", paths.DisplayHome(b.Path), b.CreatedAt.Local().Format("2006-01-02 15:04:05"))
		if pv.LiveExists {
			ui.Mutedf(errOut, "The current %s differs; it will be backed up first.", target)
		}
		if !exec.ConfirmYesContext(cmd.Context(), exec.SharedReader(cmd.InOrStdin()), errOut, fmt.Sprintf("Restore %s from this backup?", target)) {
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			return fmt.Errorf("restore cancelled")
		}
	}
	res, err := engine.RestoreFileBackup(stateDir, b, now)
	if res.LiveBackup != "" {
		ui.Mutedf(out, "%s%s -> %s", exec.BackupProgressPrefix, target, paths.DisplayHome(res.LiveBackup))
	}
	if err != nil {
		return err
	}
	ui.Successf(out, "☕ Restored %s from %s", target, paths.DisplayHome(b.Path))
	if lock, err := state.LoadLock(stateDir); err == nil && ownsPath(lock.OwnedFiles, b.Target) {
		ui.Warnf(errOut, "PourOver manages %s: the next apply backs it up and writes the config version again. Update the config source (or pourover files unmanage) to keep this one.", target)
	}
	return nil
}

func ownsPath(owned []string, target string) bool {
	for _, p := range owned {
		if p == target || strings.HasPrefix(target, strings.TrimSuffix(p, "/")+"/") {
			return true
		}
	}
	return false
}

func newBackupsPruneCmd() *cobra.Command {
	var keep int
	var olderThan string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "prune",
		Short: "Remove old file backups (the newest per path is always kept)",
		Long: `Prune removes file backups. With no flags it applies the automatic rule:
remove backups older than 90 days, keeping the newest backup of each path.

--keep N keeps the newest N backups of each path (at least 1) and, alone,
removes the rest whatever their age. --older-than DUR (e.g. 30d, 2w, 12h)
removes only backups older than DUR. Given both, a backup is removed when it
is beyond the newest N and older than DUR. --dry-run lists what would go.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := backupsPruneOptions(cmd.Flags().Changed("keep"), keep, olderThan)
			if err != nil {
				return err
			}
			opts.DryRun = dryRun
			stateDir, err := paths.DefaultStateDir()
			if err != nil {
				return err
			}
			if !dryRun {
				lk, err := engine.AcquireRunLock(stateDir)
				if err != nil {
					return err
				}
				defer lk.Release()
			}
			res, err := engine.PruneFileBackups(stateDir, opts)
			printBackupsPrune(cmd.OutOrStdout(), res, dryRun)
			return err
		},
	}
	cmd.Flags().IntVar(&keep, "keep", engine.RetainFileBackupsPerTarget, "keep the newest N backups of each path")
	cmd.Flags().StringVar(&olderThan, "older-than", "", "only remove backups older than this (e.g. 90d, 2w, 12h)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "list what would be removed without removing anything")
	return cmd
}

// backupsPruneOptions turns the prune flags into engine options (see the
// prune help for the rules).
func backupsPruneOptions(keepSet bool, keep int, olderThan string) (engine.FileBackupPruneOptions, error) {
	opts := engine.FileBackupPruneOptions{Keep: engine.RetainFileBackupsPerTarget}
	if keepSet {
		if keep < 1 {
			return opts, usageErrorf("--keep must be at least 1 (the newest backup of each path is always kept)")
		}
		opts.Keep = keep
	}
	if olderThan != "" {
		d, err := parseAge(olderThan)
		if err != nil {
			return opts, usageErrorf("--older-than: %v", err)
		}
		opts.OlderThan = d
	} else if !keepSet {
		opts.OlderThan = engine.RetainFileBackupAge
	}
	return opts, nil
}

// durationSyntax matches what time.ParseDuration accepts (unsigned).
var durationSyntax = regexp.MustCompile(`^(([0-9]+(\.[0-9]*)?|\.[0-9]+)(ns|us|µs|μs|ms|s|m|h))+$`)

// parseAge parses a duration with optional d (days) and w (weeks) units:
// "90d", "2w", "36h", "1h30m". NaN, infinite, negative and out-of-range
// values are rejected.
func parseAge(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	for suffix, unit := range map[string]time.Duration{"d": 24 * time.Hour, "w": 7 * 24 * time.Hour} {
		if n, ok := strings.CutSuffix(s, suffix); ok {
			v, err := strconv.ParseFloat(n, 64)
			switch {
			case err != nil && !errors.Is(err, strconv.ErrRange), math.IsNaN(v), err == nil && math.IsInf(v, 0):
				// Not a number, or a literal NaN/Inf.
				return 0, fmt.Errorf("invalid duration %q (use e.g. 90d, 2w, 12h)", s)
			case v < 0:
				return 0, fmt.Errorf("invalid duration %q: must not be negative", s)
			case err != nil, v*float64(unit) >= math.MaxInt64: // ErrRange is ±Inf
				// float64(math.MaxInt64) rounds up to 2^63, one past the
				// largest Duration, so >= rejects every overflow.
				return 0, fmt.Errorf("invalid duration %q: too large (max %dd)", s, int64(math.MaxInt64)/int64(24*time.Hour))
			}
			return time.Duration(v * float64(unit)), nil
		}
	}
	if rest, ok := strings.CutPrefix(s, "-"); ok {
		// Only a real number is "negative"; "-Inf", "-x", "-" are not numbers.
		if durationSyntax.MatchString(rest) || rest == "0" {
			return 0, fmt.Errorf("invalid duration %q: must not be negative", s)
		}
		return 0, fmt.Errorf("invalid duration %q (use e.g. 90d, 2w, 12h)", s)
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		if durationSyntax.MatchString(s) {
			// Well formed, so time.ParseDuration failed on overflow.
			return 0, fmt.Errorf("invalid duration %q: too large (max %dd)", s, int64(math.MaxInt64)/int64(24*time.Hour))
		}
		return 0, fmt.Errorf("invalid duration %q (use e.g. 90d, 2w, 12h)", s)
	}
	if d < 0 {
		return 0, fmt.Errorf("invalid duration %q: must not be negative", s)
	}
	return d, nil
}

func printBackupsPrune(out io.Writer, res engine.FileBackupPruneResult, dryRun bool) {
	verb := "removed"
	if dryRun {
		verb = "would remove"
	}
	for _, b := range res.Removed {
		fmt.Fprintf(out, "%s %s (%s, %s)\n", verb, paths.DisplayHome(b.Path), paths.DisplayHome(b.Target), b.CreatedAt.Local().Format("2006-01-02 15:04:05"))
	}
	if len(res.Removed) == 0 {
		fmt.Fprintln(out, "No backups to remove.")
		return
	}
	if dryRun {
		fmt.Fprintf(out, "Would remove %s, %s.\n", plural(len(res.Removed), "backup", "backups"), humanBytes(res.Bytes))
		return
	}
	fmt.Fprintf(out, "Removed %s, %s.\n", plural(len(res.Removed), "backup", "backups"), humanBytes(res.Bytes))
}

// humanBytes formats n like "512 B", "1.2 KB", "3.4 MB".
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
