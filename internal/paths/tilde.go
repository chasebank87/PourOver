package paths

import (
	"os"
	"strings"
)

// shellPathHint opens the doctor's PATH fix, export PATH="dir:$PATH". A ~
// inside the double quotes would not expand, so TildeText keeps it verbatim.
const shellPathHint = `export PATH="`

// TildeText replaces each $HOME path in free text (an error message, a
// doctor detail, a history record) with ~ for text output: "/Users/me/x"
// becomes "~/x". Only whole path prefixes are replaced: the home path must
// start the text or follow a character that cannot be part of a path, and
// end it or be followed by a separator or a non-path character. An
// export PATH="..." hint is kept as is, so it can be pasted into a shell.
func TildeText(s string) string {
	i := strings.Index(s, shellPathHint)
	if i < 0 {
		return tildeWords(s)
	}
	start := i + len(shellPathHint)
	end := len(s)
	if j := strings.IndexByte(s[start:], '"'); j >= 0 {
		end = start + j + 1
	}
	return tildeWords(s[:i]) + s[i:end] + TildeText(s[end:])
}

// tildeWords is TildeText without the export PATH exception.
func tildeWords(s string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return s
	}
	home = strings.TrimRight(home, "/")
	if home == "" {
		return s
	}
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
