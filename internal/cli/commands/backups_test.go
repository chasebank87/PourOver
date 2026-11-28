package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/exec"
)

func TestParseAge_RejectsNaNInfNegativeAndOverflow(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"90d":     90 * 24 * time.Hour,
		"2w":      14 * 24 * time.Hour,
		"0.5d":    12 * time.Hour,
		"1h30m":   90 * time.Minute,
		"0d":      0,
		"-0d":     0,
		"106000d": 106000 * 24 * time.Hour, // near the max (~106751d)
	} {
		if got, err := parseAge(in); err != nil || got != want {
			t.Errorf("parseAge(%q) = %v (%v), want %v", in, got, err, want)
		}
	}
	for in, msg := range map[string]string{
		"NaNd":           "invalid duration",
		"nand":           "invalid duration",
		"Infd":           "invalid duration",
		"+Infw":          "invalid duration",
		"-Infd":          "invalid duration",
		"-1d":            "must not be negative",
		"-2w":            "must not be negative",
		"-1h":            "must not be negative",
		"200000d":        "too large",
		"1e300d":         "too large",
		"1e400w":         "too large",
		"9999999999999h": "too large",
		"d":              "invalid duration",
		"soon":           "invalid duration",
	} {
		_, err := parseAge(in)
		if err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("parseAge(%q) err = %v, want %q", in, err, msg)
		}
	}
}

func TestBackupsPruneOptions_BadOlderThanIsUsageError(t *testing.T) {
	for _, in := range []string{"NaNd", "Infd", "-3d", "300000d"} {
		_, err := backupsPruneOptions(false, 1, in)
		var u *UsageError
		if !errors.As(err, &u) {
			t.Errorf("--older-than %s: err = %v, want a usage error (exit 2)", in, err)
		}
	}
}

func TestParseAge_NonNumericLeadingMinusIsInvalidNotNegative(t *testing.T) {
	for _, in := range []string{"-Inf", "-inf", "-NaN", "-", "-x", "-1x", "--1h", "-Infd"} {
		_, err := parseAge(in)
		if err == nil || !strings.Contains(err.Error(), "(use e.g. 90d, 2w, 12h)") || strings.Contains(err.Error(), "negative") {
			t.Errorf("parseAge(%q) err = %v, want the generic invalid-duration message", in, err)
		}
	}
	for _, in := range []string{"-1h", "-1.5h", "-1h30m", "-0", "-3d"} {
		if _, err := parseAge(in); err == nil || !strings.Contains(err.Error(), "must not be negative") {
			t.Errorf("parseAge(%q) err = %v, want must not be negative", in, err)
		}
	}
}

func TestBackupsCommands_ShowHomePathsWithTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	stateDir := filepath.Join(home, "state")
	target := filepath.Join(home, ".zshrc")
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	writeBackupFixture(t, stateDir, target, "old", t0)
	newest := writeBackupFixture(t, stateDir, target, "new", t0.Add(time.Hour))
	if err := os.WriteFile(target, []byte("live"), 0o644); err != nil {
		t.Fatal(err)
	}
	tilde := func(p string) string { return "~/" + strings.TrimPrefix(p, home+"/") }
	// A path printed in full starts at a word boundary (inside a slot the
	// original absolute path follows "<stamp>/", which is fine).
	absHome := regexp.MustCompile(`(^|[\s(])` + regexp.QuoteMeta(home))
	noAbsHome := func(what, s string) {
		t.Helper()
		if absHome.MatchString(s) {
			t.Errorf("%s prints an absolute $HOME path:\n%s", what, s)
		}
	}

	groups, err := engine.ListFileBackups(stateDir, "")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := printFileBackups(&out, groups, false); err != nil {
		t.Fatal(err)
	}
	noAbsHome("list", out.String())
	if !strings.Contains(out.String(), tilde(newest)) {
		t.Errorf("list = %q, want %s", out.String(), tilde(newest))
	}
	// JSON keeps absolute paths.
	out.Reset()
	if err := printFileBackups(&out, groups, true); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Targets []engine.FileBackupGroup `json:"targets"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || doc.Targets[0].Backups[0].Path != newest || doc.Targets[0].Target != target {
		t.Fatalf("json = %s (%v)", out.String(), err)
	}

	cmd, stdout, errOut := bufferedCmd("y\n")
	if err := backupsRestoreIn(cmd, stateDir, "~/.zshrc", false, t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	noAbsHome("restore stdout", stdout.String())
	noAbsHome("restore stderr", errOut.String())
	if !strings.Contains(stdout.String(), "from "+tilde(newest)) || !strings.Contains(errOut.String(), "Backup: "+tilde(newest)) {
		t.Errorf("restore stdout=%q stderr=%q", stdout.String(), errOut.String())
	}
	if !strings.Contains(stdout.String(), exec.BackupProgressPrefix+"~/.zshrc -> ~/state/") {
		t.Errorf("restore live-backup line = %q", stdout.String())
	}

	res, err := engine.PruneFileBackups(stateDir, engine.FileBackupPruneOptions{Keep: 1, Now: t0.Add(3 * time.Hour), DryRun: true})
	if err != nil || len(res.Removed) == 0 {
		t.Fatalf("prune = %+v (%v)", res, err)
	}
	out.Reset()
	printBackupsPrune(&out, res, true)
	noAbsHome("prune", out.String())
	if !strings.Contains(out.String(), "would remove ~/state/") {
		t.Errorf("prune = %q", out.String())
	}
}
