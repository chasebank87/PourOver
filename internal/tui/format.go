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

// shellPathHint opens the doctor's PATH fix, export PATH="dir:$PATH". A ~
// inside the double quotes would not expand, so tildeHome keeps it verbatim.
const shellPathHint = `export PATH="`

// tildeHome replaces each $HOME path in free text (e.g. a doctor detail)
// with ~: "/Users/me/x" becomes "~/x". Only whole path prefixes are
// replaced: the home path must start the text or follow a character that
// cannot be part of a path, and end it or be followed by a separator or a
// non-path character. An export PATH="..." hint is left as is, so it can
// be pasted into a shell (as the CLI doctor prints it).
func tildeHome(s string) string {
	i := strings.Index(s, shellPathHint)
	if i < 0 {
		return tildeHomeWords(s)
	}
	end := len(s)
	start := i + len(shellPathHint)
	if j := strings.IndexByte(s[start:], '"'); j >= 0 {
		end = start + j + 1
	}
	return tildeHomeWords(s[:i]) + s[i:end] + tildeHome(s[end:])
}

// tildeHomeWords is tildeHome without the export PATH exception.
func tildeHomeWords(s string) string {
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
