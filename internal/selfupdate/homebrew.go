package selfupdate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// HomebrewFormula is the Homebrew formula name PourOver is published as.
const HomebrewFormula = "pourover"

// HomebrewTap is the tap the pourover formula is published in.
const HomebrewTap = "chasebank87/tap"

// HomebrewUpgradeHint is the command that updates a Homebrew-managed pourover.
const HomebrewUpgradeHint = "brew upgrade " + HomebrewFormula

// HomebrewUpgradedNote is printed after upgrade has upgraded a
// Homebrew-managed pourover with brew.
const HomebrewUpgradedNote = "Homebrew upgraded pourover; the new version takes effect on the next run."

// ErrHomebrewManaged is returned by CheckAndApply when the binary lives in a
// Homebrew keg. Homebrew owns that file: replacing it in place would leave
// Homebrew's record of the installed version wrong.
var ErrHomebrewManaged = errors.New("pourover is managed by Homebrew; update it with: " + HomebrewUpgradeHint)

// IsHomebrewPath reports whether path, already resolved through symlinks,
// is a file in the bin directory of a pourover Homebrew keg:
// <prefix>/Cellar/pourover/<version>/bin/<file>. It matches whole path
// segments, so look-alikes such as /tmp/Cellar-pourover/... or another
// formula's keg do not count.
func IsHomebrewPath(path string) bool {
	if path == "" {
		return false
	}
	parts := strings.Split(filepath.Clean(path), string(filepath.Separator))
	// Need Cellar, formula, version, bin, and at least one file segment.
	for i := 0; i+4 < len(parts); i++ {
		if parts[i] == "Cellar" && parts[i+1] == HomebrewFormula && parts[i+2] != "" && parts[i+3] == "bin" {
			return true
		}
	}
	return false
}

// isHomebrewExecutable checks exe and, when it resolves, its symlink target.
func isHomebrewExecutable(exe string) bool {
	if IsHomebrewPath(exe) {
		return true
	}
	resolved, err := filepath.EvalSymlinks(exe)
	return err == nil && IsHomebrewPath(resolved)
}

// executablePath is os.Executable; tests replace it.
var executablePath = os.Executable

// HomebrewManaged reports whether the running pourover binary was installed
// by Homebrew. It resolves os.Executable through symlinks (Homebrew links
// <prefix>/bin/pourover into the Cellar) and checks the result with
// IsHomebrewPath. Any error resolving the path reports false.
func HomebrewManaged() bool {
	exe, err := executablePath()
	if err != nil {
		return false
	}
	return isHomebrewExecutable(exe)
}

// homebrewOwns reports whether exe (or the running binary, when exe is empty)
// lives in a pourover Homebrew keg.
func homebrewOwns(exe string) bool {
	if exe == "" {
		return HomebrewManaged()
	}
	return isHomebrewExecutable(exe)
}
