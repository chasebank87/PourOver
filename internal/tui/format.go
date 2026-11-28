package tui

import (
	"fmt"
	"os"
	"strings"
)

// plural renders a count with its noun, as the CLI does: "1 file", "2 files".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// tildeHome replaces each $HOME path in free text (e.g. a doctor detail)
// with ~: "/Users/me/x" becomes "~/x". Only whole path prefixes are
// replaced: the home path must start the text or follow a character that
// cannot be part of a path, and end it or be followed by a separator or a
// non-path character.
func tildeHome(s string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || home == "/" {
		return s
	}
	home = strings.TrimRight(home, "/")
	var b strings.Builder
	for {
		i := strings.Index(s, home)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		end := i + len(home)
		before := i == 0 || !isPathByte(s[i-1])
		after := end == len(s) || s[end] == '/' || !isPathByte(s[end])
		b.WriteString(s[:i])
		if before && after {
			b.WriteString("~")
		} else {
			b.WriteString(home)
		}
		s = s[end:]
	}
}

// isPathByte reports whether c may appear inside a path name token.
func isPathByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return strings.IndexByte("/._-~+@", c) >= 0 || c >= 0x80
}
