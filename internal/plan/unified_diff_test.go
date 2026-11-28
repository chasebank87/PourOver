package plan

import (
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/generation"
)

func TestUnifiedDiff_Golden(t *testing.T) {
	// Matches /usr/bin/diff -u: a gap of 7 equal lines splits the hunks.
	old := "a\nb\nc\nd\ne\nf\ng\nh\ni\nj\nk\n"
	new := "a\nb\nc\nD\ne\nf\ng\nh\ni\nj\nk\nl\n"
	got := UnifiedDiff("~/.zshrc", "~/.zshrc", []byte(old), []byte(new), 3)
	want := `--- ~/.zshrc
+++ ~/.zshrc
@@ -1,7 +1,7 @@
 a
 b
 c
-d
+D
 e
 f
 g
@@ -9,3 +9,4 @@
 i
 j
 k
+l
`
	if got != want {
		t.Fatalf("diff =\n%s\nwant\n%s", got, want)
	}
	// A gap of exactly 2*context equal lines merges into one hunk.
	got = UnifiedDiff("f", "f", []byte("a\nb\nc\nd\ne\nf\ng\nh\ni\nj\n"), []byte("a\nb\nc\nD\ne\nf\ng\nh\ni\nj\nk\n"), 3)
	if !strings.Contains(got, "@@ -1,10 +1,11 @@\n") || strings.Count(got, "@@ -") != 1 {
		t.Fatalf("merged diff = %q", got)
	}
}

func TestUnifiedDiff_MergesCloseHunksAndEdges(t *testing.T) {
	got := UnifiedDiff("x", "x", []byte("1\n2\n3\n"), []byte("0\n1\n2\n3\n4\n"), 1)
	want := "--- x\n+++ x\n@@ -1 +1,2 @@\n+0\n 1\n@@ -3 +4,2 @@\n 3\n+4\n"
	if got != want {
		t.Fatalf("diff = %q, want %q", got, want)
	}
	got = UnifiedDiff("x", "x", []byte("1\n2\n3\n"), []byte("0\n1\n2\n3\n4\n"), 3)
	want = "--- x\n+++ x\n@@ -1,3 +1,5 @@\n+0\n 1\n 2\n 3\n+4\n"
	if got != want {
		t.Fatalf("diff = %q, want %q", got, want)
	}
}

func TestUnifiedDiff_CreateDeleteAndNoNewline(t *testing.T) {
	got := UnifiedDiff("/dev/null", "f", nil, []byte("one\ntwo"), 3)
	want := "--- /dev/null\n+++ f\n@@ -0,0 +1,2 @@\n+one\n+two\n\\ No newline at end of file\n"
	if got != want {
		t.Fatalf("create = %q, want %q", got, want)
	}
	got = UnifiedDiff("f", "f", []byte("one\ntwo"), []byte("one\ntwo\n"), 3)
	want = "--- f\n+++ f\n@@ -1,2 +1,2 @@\n one\n-two\n\\ No newline at end of file\n+two\n"
	if got != want {
		t.Fatalf("newline = %q, want %q", got, want)
	}
	if UnifiedDiff("f", "f", []byte("same\n"), []byte("same\n"), 3) != "" {
		t.Fatal("equal content should give empty diff")
	}
}

// lcsLen is the textbook DP longest common subsequence length.
func lcsLen(a, b []string) int {
	dp := make([][]int, len(a)+1)
	for i := range dp {
		dp[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}
	return dp[0][0]
}

func TestLineEdits_ReconstructsAndIsMinimal(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	gen := func() []string {
		n := rng.Intn(12)
		out := make([]string, n)
		for i := range out {
			out[i] = string(rune('a'+rng.Intn(4))) + "\n"
		}
		return out
	}
	for iter := 0; iter < 2000; iter++ {
		a, b := gen(), gen()
		ops := lineEdits(a, b)
		var ra, rb []string
		edits := 0
		for _, op := range ops {
			switch op.kind {
			case opEqual:
				if a[op.a] != b[op.b] {
					t.Fatalf("equal op mismatch %v %v %+v", a, b, op)
				}
				ra = append(ra, a[op.a])
				rb = append(rb, b[op.b])
			case opDelete:
				ra = append(ra, a[op.a])
				edits++
			case opInsert:
				rb = append(rb, b[op.b])
				edits++
			}
		}
		if strings.Join(ra, "") != strings.Join(a, "") || strings.Join(rb, "") != strings.Join(b, "") {
			t.Fatalf("script does not rebuild inputs: a=%q b=%q ops=%+v", a, b, ops)
		}
		if want := len(a) + len(b) - 2*lcsLen(a, b); edits != want {
			t.Fatalf("edits = %d, want minimal %d for a=%q b=%q", edits, want, a, b)
		}
	}
}

func TestLineEdits_FallbackBeyondLimit(t *testing.T) {
	var a, b []string
	for i := 0; i < maxMyersEdits; i++ {
		a = append(a, "a\n")
		b = append(b, "b\n")
	}
	ops := lineEdits(a, b)
	if len(ops) != 2*maxMyersEdits {
		t.Fatalf("ops = %d, want %d", len(ops), 2*maxMyersEdits)
	}
	if ops[0].kind != opDelete || ops[len(ops)-1].kind != opInsert {
		t.Fatal("fallback should delete all then insert all")
	}
}

func TestFileDiffs(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	configDir := filepath.Join(root, "cfg")
	home := filepath.Join(root, "home")
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	blob := func(body string) string {
		h := generation.HashBytes([]byte(body))
		write(generation.BlobPath(stateDir, "g1", h), body)
		return h
	}

	update := filepath.Join(home, ".zshrc")
	write(update, "export A=1\n")
	created := filepath.Join(home, ".new")
	tmplTarget := filepath.Join(home, ".tmpl")
	write(filepath.Join(configDir, "t.tmpl"), "home={{.Home}}\n")
	binTarget := filepath.Join(home, ".bin")
	write(binTarget, "a\x00b")
	bigTarget := filepath.Join(home, ".big")
	write(bigTarget, strings.Repeat("x\n", 200))
	same := filepath.Join(home, ".same")
	write(same, "same\n")

	p := Plan{Actions: []Action{
		{Type: ActionFormulaInstall, Name: "git"},
		{Type: ActionLinkUpdate, Name: update, Value: blob("export A=2\n")},
		{Type: ActionManagedCopy, Name: created, Value: blob("new\n")},
		{Type: ActionTemplateWrite, Name: tmplTarget, Source: "t.tmpl"},
		{Type: ActionLinkUpdate, Name: binTarget, Value: blob("text\n")},
		{Type: ActionLinkUpdate, Name: bigTarget, Value: blob("small\n")},
		{Type: ActionLinkUpdate, Name: same, Value: blob("same\n"), ModeOnly: true, Kind: "0600"},
		{Type: ActionLinkUpdate, Name: same, Value: blob("same\n")},
		{Type: ActionFileUnlink, Name: same},
	}}
	diffs := FileDiffs(p, FileDiffOptions{StateDir: stateDir, GenerationID: "g1", ConfigDir: configDir, MaxBytes: 100})
	if len(diffs) != 7 {
		t.Fatalf("diffs = %d, want 7 file write diffs: %+v", len(diffs), diffs)
	}
	want := []struct {
		note    string
		contain string
	}{
		{"", "-export A=1\n+export A=2\n"},
		{"", "--- /dev/null\n+++ " + created + " (pourover)\n@@ -0,0 +1 @@\n+new\n"},
		{"", "+home="},
		{DiffNoteSkipped, DiffNoteSkipped},
		{DiffNoteSkipped, DiffNoteSkipped},
		{"(mode only -> 0600; content unchanged)", "mode only"},
		{DiffNoteUnchanged, DiffNoteUnchanged},
	}
	for i, w := range want {
		d := diffs[i]
		if d.Note != w.note || !strings.Contains(d.Diff, w.contain) {
			t.Fatalf("diff %d (%s) note=%q diff=%q, want note %q containing %q", i, d.Target, d.Note, d.Diff, w.note, w.contain)
		}
		if !strings.HasPrefix(d.Diff, "--- ") {
			t.Fatalf("diff %d lacks header: %q", i, d.Diff)
		}
	}
	if diffs[0].Target != update || diffs[0].Type != ActionLinkUpdate {
		t.Fatalf("diff 0 = %+v", diffs[0])
	}
	home2, _ := os.UserHomeDir()
	if !strings.Contains(diffs[2].Diff, "+home="+home2+"\n") {
		t.Fatalf("template diff not rendered: %q", diffs[2].Diff)
	}

	// Without any content source the diff is skipped, not guessed.
	none := FileDiffs(Plan{Actions: []Action{{Type: ActionLinkUpdate, Name: update, Value: "nope"}}}, FileDiffOptions{})
	if len(none) != 1 || none[0].Note != DiffNoteUnavailable {
		t.Fatalf("no source = %+v", none)
	}
	// Content hook wins.
	hook := FileDiffs(Plan{Actions: []Action{{Type: ActionLinkUpdate, Name: update}}}, FileDiffOptions{
		Content: func(Action) ([]byte, error) { return []byte("hooked\n"), nil },
	})
	if len(hook) != 1 || !strings.Contains(hook[0].Diff, "+hooked\n") {
		t.Fatalf("hook = %+v", hook)
	}
}

func TestRenderFileDiffs(t *testing.T) {
	diffs := []FileDiff{
		{Target: "f", Diff: UnifiedDiff("f", "f", []byte("a\n"), []byte("b\n"), 3)},
		{Target: "g", Diff: "--- g\n+++ g\n" + DiffNoteSkipped + "\n", Note: DiffNoteSkipped},
	}
	plain := RenderFileDiffs(diffs, false)
	if want := diffs[0].Diff + "\n" + diffs[1].Diff; plain != want {
		t.Fatalf("plain = %q, want %q", plain, want)
	}
	if strings.Contains(plain, "\x1b[") {
		t.Fatal("plain output has ANSI escapes")
	}
	colored := RenderFileDiffs(diffs, true)
	for _, want := range []string{
		ansiBold + "--- f" + ansiReset + "\n",
		ansiCyan + "@@ -1 +1 @@" + ansiReset + "\n",
		ansiRed + "-a" + ansiReset + "\n",
		ansiGreen + "+b" + ansiReset + "\n",
		ansiDim + DiffNoteSkipped + ansiReset + "\n",
	} {
		if !strings.Contains(colored, want) {
			t.Fatalf("colored output lacks %q:\n%q", want, colored)
		}
	}
	if RenderFileDiffs(nil, true) != "" {
		t.Fatal("no diffs should render empty")
	}
}

func TestFileDiffs_HeaderLabelsAbbreviateHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	target := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(target, []byte("export A=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	content := func(body string) func(Action) ([]byte, error) {
		return func(Action) ([]byte, error) { return []byte(body), nil }
	}
	diffs := FileDiffs(Plan{Actions: []Action{{Type: ActionLinkUpdate, Name: target}}}, FileDiffOptions{Content: content("export A=2\n")})
	want := "--- ~/.zshrc (live)\n+++ ~/.zshrc (pourover)\n@@ -1 +1 @@\n-export A=1\n+export A=2\n"
	if len(diffs) != 1 || diffs[0].Diff != want {
		t.Fatalf("diff = %+v, want %q", diffs, want)
	}
	if diffs[0].Target != target {
		t.Fatalf("Target = %q, want absolute %q", diffs[0].Target, target)
	}
	// Missing target: /dev/null on the live side.
	created := filepath.Join(home, ".config", "new")
	diffs = FileDiffs(Plan{Actions: []Action{{Type: ActionManagedCopy, Name: created}}}, FileDiffOptions{Content: content("x\n")})
	if len(diffs) != 1 || !strings.HasPrefix(diffs[0].Diff, "--- /dev/null\n+++ ~/.config/new (pourover)\n") {
		t.Fatalf("create diff = %+v", diffs)
	}
	// Notes carry the same labels.
	diffs = FileDiffs(Plan{Actions: []Action{{Type: ActionLinkUpdate, Name: target, ModeOnly: true, Kind: "0600"}}}, FileDiffOptions{})
	if len(diffs) != 1 || !strings.HasPrefix(diffs[0].Diff, "--- ~/.zshrc (live)\n+++ ~/.zshrc (pourover)\n(mode only") {
		t.Fatalf("note diff = %+v", diffs)
	}
	// Paths outside $HOME stay absolute.
	outside := filepath.Join(t.TempDir(), "f")
	diffs = FileDiffs(Plan{Actions: []Action{{Type: ActionManagedCopy, Name: outside}}}, FileDiffOptions{Content: content("x\n")})
	if len(diffs) != 1 || !strings.Contains(diffs[0].Diff, "+++ "+outside+" (pourover)\n") {
		t.Fatalf("outside diff = %+v", diffs)
	}
}

// fileDiffsWithin runs FileDiffs and fails if it does not return in time
// (a blocking read of a FIFO would hang forever).
func fileDiffsWithin(t *testing.T, p Plan, opts FileDiffOptions) []FileDiff {
	t.Helper()
	done := make(chan []FileDiff, 1)
	go func() { done <- FileDiffs(p, opts) }()
	select {
	case d := <-done:
		return d
	case <-time.After(5 * time.Second):
		t.Fatal("FileDiffs blocked on a non-regular file")
		return nil
	}
}

func TestFileDiffs_FIFOTargetAndSourceDoNotBlock(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	// FIFO at the target.
	diffs := fileDiffsWithin(t, Plan{Actions: []Action{{Type: ActionLinkUpdate, Name: fifo}}}, FileDiffOptions{
		Content: func(Action) ([]byte, error) { return []byte("x\n"), nil },
	})
	if len(diffs) != 1 || diffs[0].Note != DiffNoteNotRegular || !strings.Contains(diffs[0].Diff, DiffNoteNotRegular) {
		t.Fatalf("fifo target = %+v", diffs)
	}
	// FIFO as the declared source (template and plain copy): no content.
	target := filepath.Join(dir, "out")
	for _, typ := range []ActionType{ActionTemplateWrite, ActionManagedCopy} {
		diffs = fileDiffsWithin(t, Plan{Actions: []Action{{Type: typ, Name: target, Source: "pipe"}}}, FileDiffOptions{ConfigDir: dir})
		if len(diffs) != 1 || diffs[0].Note != DiffNoteUnavailable {
			t.Fatalf("%s fifo source = %+v", typ, diffs)
		}
	}
}

func TestReadRegularFile_BoundedAndRefusesNonRegular(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 100)), 0o644); err != nil {
		t.Fatal(err)
	}
	data, err := readRegularFile(path, 10)
	if err != nil || len(data) != 11 {
		t.Fatalf("readRegularFile = %d bytes, %v; want 11 (limit+1)", len(data), err)
	}
	data, err = readRegularFile(path, 200)
	if err != nil || len(data) != 100 {
		t.Fatalf("readRegularFile = %d bytes, %v; want 100", len(data), err)
	}
	if _, err := readRegularFile(dir, 10); err != errNotRegular {
		t.Fatalf("directory err = %v, want errNotRegular", err)
	}
	fifo := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	if _, err := readRegularFile(fifo, 10); err != errNotRegular {
		t.Fatalf("fifo err = %v, want errNotRegular", err)
	}
}

func TestFileDiffs_OversizedSourceSkipped(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "big.tmpl"), []byte(strings.Repeat("y\n", 100)), 0o644); err != nil {
		t.Fatal(err)
	}
	diffs := FileDiffs(Plan{Actions: []Action{{Type: ActionTemplateWrite, Name: filepath.Join(dir, "out"), Source: "big.tmpl"}}}, FileDiffOptions{ConfigDir: dir, MaxBytes: 50})
	if len(diffs) != 1 || diffs[0].Note != DiffNoteSkipped {
		t.Fatalf("oversized source = %+v", diffs)
	}
}
