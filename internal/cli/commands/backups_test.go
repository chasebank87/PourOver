package commands

import (
	"errors"
	"strings"
	"testing"
	"time"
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
