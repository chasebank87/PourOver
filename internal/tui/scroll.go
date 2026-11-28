package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Scrolling helpers shared by list and log views. A rows value <= 0 means
// "unlimited" (no WindowSizeMsg yet, e.g. in tests), so everything renders.

const minBodyRows = 3

// countLines reports how many terminal rows s occupies (ignoring wrapping).
func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

// bodyRows is the number of rows left for a scrollable body once the fixed
// parts (header, footer, prompts) are drawn in a terminal total rows tall.
func bodyRows(total int, fixed ...string) int {
	if total <= 0 {
		return 0
	}
	used := 0
	for _, s := range fixed {
		used += countLines(s)
	}
	rows := total - used
	if rows < minBodyRows {
		rows = minBodyRows
	}
	return rows
}

// windowRows is how many of n items fit in rows. One row is kept for the
// position indicator when the items overflow.
func windowRows(n, rows int) int {
	if rows <= 0 || n <= rows {
		return n
	}
	if rows > 1 {
		return rows - 1
	}
	return 1
}

func clampTop(top, n, rows int) int {
	maxTop := n - windowRows(n, rows)
	if maxTop < 0 {
		maxTop = 0
	}
	if top > maxTop {
		top = maxTop
	}
	if top < 0 {
		top = 0
	}
	return top
}

// maxTop is the offset that shows the last page.
func maxTop(n, rows int) int {
	return clampTop(n, n, rows)
}

// ensureVisible scrolls top the least amount needed to show cursor.
func ensureVisible(top, cursor, n, rows int) int {
	vis := windowRows(n, rows)
	if cursor < top {
		top = cursor
	}
	if vis > 0 && cursor >= top+vis {
		top = cursor - vis + 1
	}
	return clampTop(top, n, rows)
}

func pageSize(n, rows int) int {
	p := windowRows(n, rows)
	if p < 1 {
		p = 1
	}
	return p
}

// moveCursor applies a navigation key to a list cursor over n items:
// up/k, down/j, pgup, pgdown, g/home, G/end. handled is false for other keys.
func moveCursor(key string, cursor, n, rows int) (next int, handled bool) {
	switch key {
	case "up", "k":
		cursor--
	case "down", "j":
		cursor++
	case "pgup":
		cursor -= pageSize(n, rows)
	case "pgdown":
		cursor += pageSize(n, rows)
	case "g", "home":
		cursor = 0
	case "G", "end":
		cursor = n - 1
	default:
		return cursor, false
	}
	if cursor > n-1 {
		cursor = n - 1
	}
	if cursor < 0 {
		cursor = 0
	}
	return cursor, true
}

// scrollKey applies a navigation key to a cursor-less view's top offset.
func scrollKey(key string, top, n, rows int) (next int, handled bool) {
	switch key {
	case "up", "k":
		top--
	case "down", "j":
		top++
	case "pgup":
		top -= pageSize(n, rows)
	case "pgdown":
		top += pageSize(n, rows)
	case "g", "home":
		top = 0
	case "G", "end":
		top = maxTop(n, rows)
	default:
		return top, false
	}
	return clampTop(top, n, rows), true
}

// renderWindow renders the slice of lines starting at top that fits in rows,
// plus a position indicator when lines overflow. Lines longer than width
// (when width > 0) are truncated so wrapping does not break the layout.
func renderWindow(lines []string, top, rows, width int) string {
	n := len(lines)
	vis := windowRows(n, rows)
	top = clampTop(top, n, rows)
	var b strings.Builder
	for _, l := range lines[top : top+vis] {
		if width > 0 {
			l = ansi.Truncate(l, width, "…")
		}
		b.WriteString(l)
		b.WriteString("\n")
	}
	if vis < n {
		b.WriteString(styleMuted.Render(fmt.Sprintf("── %d–%d of %d · ↑/↓ pgup/pgdn g/G ──", top+1, top+vis, n)))
		b.WriteString("\n")
	}
	return b.String()
}
