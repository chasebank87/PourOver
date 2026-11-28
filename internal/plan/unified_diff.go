package plan

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/chasebank87/PourOver/internal/generation"
	tmpl "github.com/chasebank87/PourOver/internal/template"
)

// DefaultDiffMaxBytes is the size cap for FileDiffs: a live or new file
// larger than this is not diffed.
const DefaultDiffMaxBytes = 256 << 10

// DefaultDiffContext is the number of unchanged lines shown around changes.
const DefaultDiffContext = 3

// Notes FileDiffs uses in place of a diff body.
const (
	DiffNoteSkipped     = "(binary or large file; diff skipped)"
	DiffNoteUnchanged   = "(content unchanged)"
	DiffNoteDirectory   = "(target is a directory; diff skipped)"
	DiffNoteUnavailable = "(new content unavailable; diff skipped)"
	DiffNoteNotRegular  = "(not a regular file; diff skipped)"
	// DiffNoteFrozenUnavailable: the plan is for a stored generation whose
	// blob is missing or unreadable. The current config source is not used
	// instead, since it may differ from what the generation froze.
	DiffNoteFrozenUnavailable = "(frozen content unavailable; diff skipped)"
	// DiffNoteFrozenDamaged: the stored generation's blob does not hash to
	// the frozen content's hash, so it is not shown as the intended result.
	DiffNoteFrozenDamaged = "(frozen content damaged; diff skipped)"
)

// Header label suffixes: the live side is what is on disk now, the pourover
// side is what apply would write.
const (
	diffLabelLive     = " (live)"
	diffLabelPourOver = " (pourover)"
)

// FileDiffOptions says where FileDiffs finds the new content of each action.
// Sources are tried in order: Content, then the generation blob (StateDir +
// GenerationID, Value = blob hash). Only without a GenerationID (a preview
// built from the current config) is the declared source under ConfigDir read
// (templates are rendered, like apply without a generation); a stored
// generation whose blob is missing gets DiffNoteFrozenUnavailable instead,
// and one whose blob does not match its hash gets DiffNoteFrozenDamaged.
type FileDiffOptions struct {
	StateDir     string
	GenerationID string
	ConfigDir    string
	// Content, when set, returns the new bytes for a file write action.
	// Returning an error falls through to the other sources.
	Content func(a Action) ([]byte, error)
	// MaxBytes caps the live and new size (default DefaultDiffMaxBytes).
	MaxBytes int
	// Context is the number of context lines (default DefaultDiffContext;
	// negative means none).
	Context int
}

// FileDiff is the unified diff for one file write action.
type FileDiff struct {
	Target string     `json:"target"`
	Type   ActionType `json:"type"`
	// Diff is a unified diff (live -> new) starting with ---/+++ header
	// lines. When Note is set it holds the header plus the note instead.
	Diff string `json:"diff"`
	// Note explains why no hunks are shown (binary or large file, mode-only
	// change, unchanged bytes, unavailable content); empty for a real diff.
	Note string `json:"note,omitempty"`
}

// FileDiffs returns a unified diff (live content vs new content) for each
// file write action in p (link_create, link_update, link_replace,
// managed_copy, template_write), in plan order. Template actions diff the
// rendered output. Binary files and files larger than MaxBytes get
// DiffNoteSkipped instead of hunks; mode-only actions get a mode note. It
// only reads files and never changes the plan's default text output.
func FileDiffs(p Plan, opts FileDiffOptions) []FileDiff {
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = DefaultDiffMaxBytes
	}
	if opts.Context == 0 {
		opts.Context = DefaultDiffContext
	} else if opts.Context < 0 {
		opts.Context = 0
	}
	var out []FileDiff
	for _, a := range p.Actions {
		if !isFileWrite(a.Type) {
			continue
		}
		out = append(out, fileDiff(a, opts))
	}
	return out
}

func isFileWrite(t ActionType) bool {
	switch t {
	case ActionLinkCreate, ActionLinkUpdate, ActionLinkReplace, ActionManagedCopy, ActionTemplateWrite:
		return true
	}
	return false
}

func fileDiff(a Action, opts FileDiffOptions) FileDiff {
	d := FileDiff{Target: a.Name, Type: a.Type}
	shown := displayPath(a.Name)
	newLabel := shown + diffLabelPourOver
	liveLabel := shown + diffLabelLive
	note := func(oldLabel, n string) FileDiff {
		d.Note = n
		d.Diff = diffHeader(oldLabel, newLabel) + n + "\n"
		return d
	}
	if a.ModeOnly {
		return note(liveLabel, fmt.Sprintf("(mode only -> %s; content unchanged)", a.Kind))
	}

	target, err := normalizeFilePath(a.Name)
	if err != nil || target == "" {
		return note(liveLabel, fmt.Sprintf("(target unavailable: %v; diff skipped)", err))
	}
	oldLabel := liveLabel
	var live []byte
	switch info, err := os.Stat(target); {
	case err == nil && info.IsDir():
		return note(liveLabel, DiffNoteDirectory)
	case err == nil && !info.Mode().IsRegular():
		return note(liveLabel, DiffNoteNotRegular)
	case err == nil && info.Size() > int64(opts.MaxBytes):
		return note(liveLabel, DiffNoteSkipped)
	case err == nil:
		data, rerr := readRegularFile(target, opts.MaxBytes)
		switch {
		case errors.Is(rerr, errNotRegular):
			return note(liveLabel, DiffNoteNotRegular)
		case rerr != nil:
			return note(liveLabel, fmt.Sprintf("(read live file: %v; diff skipped)", rerr))
		case len(data) > opts.MaxBytes:
			return note(liveLabel, DiffNoteSkipped)
		}
		live = data
	case errors.Is(err, os.ErrNotExist):
		oldLabel = "/dev/null"
	default:
		return note(liveLabel, fmt.Sprintf("(read live file: %v; diff skipped)", err))
	}

	next, err := newFileContent(a, opts)
	if errors.Is(err, errFrozenDamaged) {
		return note(oldLabel, DiffNoteFrozenDamaged)
	}
	if err != nil {
		if opts.GenerationID != "" {
			return note(oldLabel, DiffNoteFrozenUnavailable)
		}
		return note(oldLabel, DiffNoteUnavailable)
	}
	if len(next) > opts.MaxBytes || isBinary(live) || isBinary(next) {
		return note(oldLabel, DiffNoteSkipped)
	}
	if oldLabel != "/dev/null" && bytes.Equal(live, next) {
		return note(oldLabel, DiffNoteUnchanged)
	}
	d.Diff = UnifiedDiff(oldLabel, newLabel, live, next, opts.Context)
	return d
}

// errNotRegular is returned by readRegularFile for FIFOs, sockets, devices
// and other non-regular files.
var errNotRegular = errors.New("not a regular file")

// readRegularFile reads at most limit+1 bytes of path, so callers can tell an
// over-limit file by len > limit. It opens with O_NONBLOCK so a FIFO (or a
// file swapped for one after a Stat) cannot block the open, and refuses
// anything that is not a regular file before reading.
func readRegularFile(path string, limit int) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	return io.ReadAll(io.LimitReader(f, int64(limit)+1))
}

// errNoContent means no source supplied the new bytes; errFrozenDamaged
// means the generation blob exists but does not match its hash.
var (
	errNoContent     = errors.New("new content unavailable")
	errFrozenDamaged = errors.New("frozen content damaged")
)

// newFileContent returns the bytes apply would write for a. With a
// GenerationID only the frozen blob counts: falling back to the current
// config source would show a payload the generation never froze (e.g. a
// rollback to an older generation). A blob that does not hash to a.Value
// returns errFrozenDamaged, so a damaged payload is never shown as the
// intended result.
func newFileContent(a Action, opts FileDiffOptions) ([]byte, error) {
	if opts.Content != nil {
		if data, err := opts.Content(a); err == nil {
			return data, nil
		}
	}
	if opts.GenerationID != "" {
		if opts.StateDir == "" || a.Value == "" {
			return nil, errNoContent
		}
		// Bounded and non-blocking like the live read: a FIFO or huge
		// file in the state dir must not hang or bloat the diff.
		path := generation.BlobPath(opts.StateDir, opts.GenerationID, a.Value)
		data, err := readRegularFile(path, opts.MaxBytes)
		if err != nil {
			return nil, errNoContent
		}
		sum := generation.HashBytes(data)
		if len(data) > opts.MaxBytes {
			// Over the cap: the caller skips it, but a damaged blob still
			// says so. Hash the whole file, streamed.
			if sum, err = generation.HashFile(path); err != nil {
				return nil, errNoContent
			}
		}
		if sum != a.Value {
			return nil, errFrozenDamaged
		}
		return data, nil
	}
	if opts.ConfigDir == "" || a.Source == "" {
		return nil, errNoContent
	}
	src, err := expandHomePath(a.Source)
	if err != nil {
		return nil, errNoContent
	}
	if !filepath.IsAbs(src) {
		src = filepath.Join(opts.ConfigDir, src)
	}
	src = filepath.Clean(src)
	if info, err := os.Stat(src); err != nil || !info.Mode().IsRegular() {
		return nil, errNoContent
	}
	data, err := readRegularFile(src, opts.MaxBytes)
	if err != nil {
		return nil, errNoContent
	}
	// Over the cap (len > MaxBytes): returned as is, so the caller skips it.
	if a.Type != ActionTemplateWrite || len(data) > opts.MaxBytes {
		return data, nil
	}
	ctx, err := tmpl.DefaultContext()
	if err != nil {
		return nil, errNoContent
	}
	rendered, err := tmpl.Render(string(data), ctx)
	if err != nil {
		return nil, errNoContent
	}
	return []byte(rendered), nil
}

// isBinary reports whether data looks like a binary file: a NUL byte in the
// first 8000 bytes (as git checks) or invalid UTF-8.
func isBinary(data []byte) bool {
	head := data
	if len(head) > 8000 {
		head = head[:8000]
	}
	return bytes.IndexByte(head, 0) >= 0 || !utf8.Valid(data)
}

func diffHeader(oldLabel, newLabel string) string {
	return "--- " + oldLabel + "\n+++ " + newLabel + "\n"
}

// UnifiedDiff returns a unified diff of oldData -> newData with context lines of
// context around each change, labelled oldName / newName. It returns "" when
// the contents are equal. A last line without a trailing newline is marked
// "\ No newline at end of file".
func UnifiedDiff(oldName, newName string, oldData, newData []byte, context int) string {
	a, b := splitLines(oldData), splitLines(newData)
	ops := lineEdits(a, b)
	if context < 0 {
		context = 0
	}
	hunks := buildHunks(ops, context)
	if len(hunks) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(diffHeader(oldName, newName))
	// oldPos[i] / newPos[i]: lines of a / b consumed before ops[i].
	oldPos := make([]int, len(ops)+1)
	newPos := make([]int, len(ops)+1)
	for i, op := range ops {
		oldPos[i+1], newPos[i+1] = oldPos[i], newPos[i]
		if op.kind != opInsert {
			oldPos[i+1]++
		}
		if op.kind != opDelete {
			newPos[i+1]++
		}
	}
	for _, h := range hunks {
		oc, nc := oldPos[h.end]-oldPos[h.start], newPos[h.end]-newPos[h.start]
		fmt.Fprintf(&sb, "@@ -%s +%s @@\n", hunkRange(oldPos[h.start], oc), hunkRange(newPos[h.start], nc))
		for _, op := range ops[h.start:h.end] {
			var line string
			switch op.kind {
			case opEqual:
				sb.WriteByte(' ')
				line = a[op.a]
			case opDelete:
				sb.WriteByte('-')
				line = a[op.a]
			case opInsert:
				sb.WriteByte('+')
				line = b[op.b]
			}
			sb.WriteString(line)
			if !strings.HasSuffix(line, "\n") {
				sb.WriteString("\n\\ No newline at end of file\n")
			}
		}
	}
	return sb.String()
}

// hunkRange formats a hunk side: start is the number of lines before the
// hunk; an empty side names the line before it (GNU diff convention).
func hunkRange(start, count int) string {
	switch count {
	case 0:
		return fmt.Sprintf("%d,0", start)
	case 1:
		return fmt.Sprintf("%d", start+1)
	default:
		return fmt.Sprintf("%d,%d", start+1, count)
	}
}

// splitLines splits data into lines that keep their "\n"; a final line
// without one is kept as is.
func splitLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	s := string(data)
	var out []string
	for len(s) > 0 {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			out = append(out, s)
			break
		}
		out = append(out, s[:i+1])
		s = s[i+1:]
	}
	return out
}

type opKind byte

const (
	opEqual opKind = iota
	opDelete
	opInsert
)

// diffOp is one edit-script step: a / b index the old / new line.
type diffOp struct {
	kind opKind
	a, b int
}

// maxMyersEdits bounds the Myers search (memory grows with the square of the
// edit count). Inputs needing more edits after trimming the common prefix and
// suffix are shown as one block of deletes followed by inserts.
const maxMyersEdits = 1000

// lineEdits returns a shortest edit script from a to b (Myers' O(ND)
// algorithm) after trimming their common prefix and suffix.
func lineEdits(a, b []string) []diffOp {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var ops []diffOp
	for i := 0; i < pre; i++ {
		ops = append(ops, diffOp{opEqual, i, i})
	}
	am, bm := a[pre:len(a)-suf], b[pre:len(b)-suf]
	mid, ok := myers(am, bm, maxMyersEdits)
	if !ok {
		mid = mid[:0]
		for i := range am {
			mid = append(mid, diffOp{opDelete, i, 0})
		}
		for j := range bm {
			mid = append(mid, diffOp{opInsert, 0, j})
		}
	}
	for _, op := range mid {
		op.a += pre
		op.b += pre
		ops = append(ops, op)
	}
	for i := 0; i < suf; i++ {
		ops = append(ops, diffOp{opEqual, len(a) - suf + i, len(b) - suf + i})
	}
	return ops
}

// myers finds a shortest edit script with at most limit edits; ok is false
// when more are needed.
func myers(a, b []string, limit int) ([]diffOp, bool) {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil, true
	}
	maxD := n + m
	if maxD > limit {
		maxD = limit
	}
	off := maxD + 1
	v := make([]int, 2*maxD+3)
	// trace[d] holds v[-d..d] as it was before step d (index k+d).
	var trace [][]int
	for d := 0; d <= maxD; d++ {
		snap := make([]int, 2*d+1)
		copy(snap, v[off-d:off+d+1])
		trace = append(trace, snap)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1] // down: insert
			} else {
				x = v[off+k-1] + 1 // right: delete
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[off+k] = x
			if x >= n && y >= m {
				return backtrack(trace, n, m), true
			}
		}
	}
	return nil, false
}

func backtrack(trace [][]int, n, m int) []diffOp {
	var ops []diffOp
	x, y := n, m
	for d := len(trace) - 1; d > 0; d-- {
		prev := trace[d]
		k := x - y
		var pk int
		if k == -d || (k != d && prev[k-1+d] < prev[k+1+d]) {
			pk = k + 1
		} else {
			pk = k - 1
		}
		px := prev[pk+d]
		py := px - pk
		for x > px && y > py {
			x--
			y--
			ops = append(ops, diffOp{opEqual, x, y})
		}
		if x == px {
			y--
			ops = append(ops, diffOp{opInsert, x, y})
		} else {
			x--
			ops = append(ops, diffOp{opDelete, x, y})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		ops = append(ops, diffOp{opEqual, x, y})
	}
	for i, j := 0, len(ops)-1; i < j; i, j = i+1, j-1 {
		ops[i], ops[j] = ops[j], ops[i]
	}
	return ops
}

// hunk is a half-open range of ops.
type hunk struct{ start, end int }

// buildHunks groups changes whose gap of equal lines is at most 2*context.
func buildHunks(ops []diffOp, context int) []hunk {
	var hunks []hunk
	for i := 0; i < len(ops); i++ {
		if ops[i].kind == opEqual {
			continue
		}
		start := max(0, i-context)
		last := i
		for j := i + 1; j < len(ops); j++ {
			if ops[j].kind == opEqual {
				continue
			}
			if j-last-1 > 2*context {
				break
			}
			last = j
		}
		end := min(len(ops), last+context+1)
		if n := len(hunks); n > 0 && start <= hunks[n-1].end {
			hunks[n-1].end = end
		} else {
			hunks = append(hunks, hunk{start, end})
		}
		i = last
	}
	return hunks
}

// ANSI styles for RenderFileDiffs.
const (
	ansiReset = "\x1b[0m"
	ansiBold  = "\x1b[1m"
	ansiDim   = "\x1b[2m"
	ansiRed   = "\x1b[31m"
	ansiGreen = "\x1b[32m"
	ansiCyan  = "\x1b[36m"
)

// RenderFileDiffs joins diffs for display, separated by blank lines. With
// color, headers are bold, hunk ranges cyan, removed lines red, added lines
// green and notes dim (ANSI escapes; callers decide whether the terminal
// supports them). Returns "" for no diffs.
func RenderFileDiffs(diffs []FileDiff, color bool) string {
	var sb strings.Builder
	for i, d := range diffs {
		if i > 0 {
			sb.WriteByte('\n')
		}
		body := d.Diff
		if body != "" && !strings.HasSuffix(body, "\n") {
			body += "\n"
		}
		if !color {
			sb.WriteString(body)
			continue
		}
		lines := strings.SplitAfter(body, "\n")
		for n, line := range lines {
			if line == "" {
				continue
			}
			text := strings.TrimSuffix(line, "\n")
			style := ""
			switch {
			case n < 2: // ---/+++ header
				style = ansiBold
			case d.Note != "":
				style = ansiDim
			case strings.HasPrefix(text, "@@"):
				style = ansiCyan
			case strings.HasPrefix(text, "-"):
				style = ansiRed
			case strings.HasPrefix(text, "+"):
				style = ansiGreen
			case strings.HasPrefix(text, "\\"):
				style = ansiDim
			}
			if style == "" {
				sb.WriteString(line)
				continue
			}
			sb.WriteString(style + text + ansiReset)
			if strings.HasSuffix(line, "\n") {
				sb.WriteByte('\n')
			}
		}
	}
	return sb.String()
}
