package tui

import (
	"fmt"

	"github.com/chasebank87/PourOver/internal/paths"
)

// plural renders a count with its noun, as the CLI does: "1 file", "2 files".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// tildeHome replaces each $HOME path in free text (e.g. a doctor detail)
// with ~, keeping an export PATH="..." hint pasteable (see paths.TildeText,
// which the CLI doctor uses too).
func tildeHome(s string) string {
	return paths.TildeText(s)
}
