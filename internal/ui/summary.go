package ui

import (
	"fmt"
	"io"
)

// WriteSummary prints apply/upgrade outcome lines using the same wording as
// Session.Finish. When fancy is true, lines get the ☕ prefix and semantic colors.
func WriteSummary(w io.Writer, sum Summary, fancy bool) {
	if sum.Failures == 0 && sum.Taps == 0 && sum.AutoUpdate == 0 && sum.Formulae == 0 && sum.Casks == 0 && sum.Mas == 0 && sum.PAM == 0 && sum.Removed == 0 &&
		sum.Upgraded == 0 && sum.Defaults == 0 && sum.Linked == 0 && sum.Managed == 0 && sum.Templates == 0 &&
		sum.Unlinked == 0 && sum.Pruned == 0 && sum.Skipped == 0 && sum.Renames == 0 {
		writeSummaryLine(w, fancy, kindMuted, "No changes.")
		return
	}

	if sum.Taps > 0 {
		writeSummaryLine(w, fancy, kindOK, fmt.Sprintf("Added %s.", plural(sum.Taps, "tap", "taps")))
	}
	if sum.AutoUpdate > 0 {
		writeSummaryLine(w, fancy, kindOK, fmt.Sprintf("Updated brew autoupdate (%s).", plural(sum.AutoUpdate, "action", "actions")))
	}
	if sum.Formulae > 0 {
		writeSummaryLine(w, fancy, kindOK, fmt.Sprintf("Installed %s.", plural(sum.Formulae, "formula", "formulae")))
	}
	if sum.Casks > 0 {
		writeSummaryLine(w, fancy, kindOK, fmt.Sprintf("Installed %s.", plural(sum.Casks, "cask", "casks")))
	}
	if sum.Mas > 0 {
		writeSummaryLine(w, fancy, kindOK, fmt.Sprintf("Installed %s.", plural(sum.Mas, "Mac App Store app", "Mac App Store apps")))
	}
	if sum.PAM > 0 {
		writeSummaryLine(w, fancy, kindOK, fmt.Sprintf("Updated sudo PAM config (%s).", plural(sum.PAM, "action", "actions")))
	}
	if sum.Upgraded > 0 {
		writeSummaryLine(w, fancy, kindOK, fmt.Sprintf("Upgraded %s.", plural(sum.Upgraded, "package", "packages")))
	}
	if sum.Removed > 0 {
		writeSummaryLine(w, fancy, kindOK, fmt.Sprintf("Removed %s.", plural(sum.Removed, "package", "packages")))
	}
	if sum.Defaults > 0 {
		writeSummaryLine(w, fancy, kindOK, fmt.Sprintf("Updated %s.", plural(sum.Defaults, "macOS default", "macOS defaults")))
	}
	if sum.Linked > 0 {
		writeSummaryLine(w, fancy, kindOK, fmt.Sprintf("Updated %s.", plural(sum.Linked, "file", "files")))
	}
	if sum.Managed > 0 {
		writeSummaryLine(w, fancy, kindOK, fmt.Sprintf("Copied %s.", plural(sum.Managed, "managed file", "managed files")))
	}
	if sum.Templates > 0 {
		writeSummaryLine(w, fancy, kindOK, fmt.Sprintf("Wrote %s.", plural(sum.Templates, "template file", "template files")))
	}
	if sum.Unlinked > 0 {
		writeSummaryLine(w, fancy, kindOK, fmt.Sprintf("Unlinked %s.", plural(sum.Unlinked, "file", "files")))
	}
	if sum.Pruned > 0 {
		writeSummaryLine(w, fancy, kindOK, fmt.Sprintf("Pruned %s.", plural(sum.Pruned, "owned file", "owned files")))
	}
	if sum.Skipped > 0 {
		writeSummaryLine(w, fancy, kindWarn, fmt.Sprintf("Skipped %s.", plural(sum.Skipped, "unsupported action", "unsupported actions")))
	}
	if sum.Failures > 0 {
		writeSummaryLine(w, fancy, kindFail, fmt.Sprintf("%s failed.", plural(sum.Failures, "action", "actions")))
	}
}

// plural formats a count with the matching noun form, e.g. "1 file" or
// "2 files".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

type summaryKind int

const (
	kindOK summaryKind = iota
	kindWarn
	kindFail
	kindMuted
)

func writeSummaryLine(w io.Writer, fancy bool, kind summaryKind, msg string) {
	line := msg
	if fancy {
		line = "☕ " + msg
		switch kind {
		case kindOK:
			line = Success().Render(line)
		case kindWarn:
			line = Warning().Render(line)
		case kindFail:
			line = Fail().Render(line)
		case kindMuted:
			line = Muted().Render(line)
		}
	}
	fmt.Fprintln(w, line)
}
