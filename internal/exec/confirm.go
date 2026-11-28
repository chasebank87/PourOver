package exec

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"

	"github.com/chasebank87/PourOver/internal/paths"
)

const maxConfirmList = 20

// ConfirmYes prints prompt to out and returns true if the user answers yes/y.
// Empty input, EOF, and any other answer are treated as no.
//
// Answers are read through one shared buffered reader per input (see
// SharedReader), so a second prompt in the same run does not lose lines a
// previous prompt's buffer already read ahead.
func ConfirmYes(in io.Reader, out io.Writer, prompt string) bool {
	fmt.Fprintf(out, "%s [y/N] ", prompt)
	line, err := SharedReader(in).ReadString('\n')
	if err != nil && line == "" {
		return false
	}
	answer := strings.TrimSpace(strings.ToLower(line))
	return answer == "y" || answer == "yes"
}

// ConfirmYesContext is ConfirmYes that gives up (answering no) when ctx is
// cancelled, e.g. Ctrl-C at the prompt: the CLI catches SIGINT, so a plain
// blocking read would otherwise wait for Enter.
func ConfirmYesContext(ctx context.Context, in io.Reader, out io.Writer, prompt string) bool {
	if ctx == nil {
		return ConfirmYes(in, out, prompt)
	}
	if ctx.Err() != nil {
		return false
	}
	answer := make(chan bool, 1)
	go func() { answer <- ConfirmYes(in, out, prompt) }()
	select {
	case ok := <-answer:
		return ok
	case <-ctx.Done():
		fmt.Fprintln(out)
		return false
	}
}

var (
	sharedMu     sync.Mutex
	sharedSource io.Reader
	sharedBuf    *bufio.Reader
)

// SharedReader returns the buffered reader used for prompts on in. A
// *bufio.Reader is used as is. Otherwise the same *bufio.Reader is returned
// for repeated calls with the same reader (e.g. os.Stdin), so buffered input
// carries over between prompts.
func SharedReader(in io.Reader) *bufio.Reader {
	if br, ok := in.(*bufio.Reader); ok {
		return br
	}
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if sharedBuf != nil && sameReader(sharedSource, in) {
		return sharedBuf
	}
	sharedSource = in
	sharedBuf = bufio.NewReader(in)
	return sharedBuf
}

func sameReader(a, b io.Reader) bool {
	if a == nil || b == nil {
		return false
	}
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	if ta != tb || !ta.Comparable() {
		return false
	}
	return a == b
}

// FormatListPrompt builds a multi-line y/n prompt: title, one item per line, then "Proceed?".
// Paths under $HOME are shown with ~. Long lists are truncated.
func FormatListPrompt(title string, items []string) string {
	var b strings.Builder
	label := "item"
	if len(items) != 1 {
		label = "items"
	}
	fmt.Fprintf(&b, "%s (%d %s):\n", title, len(items), label)
	n := len(items)
	extra := 0
	if n > maxConfirmList {
		extra = n - maxConfirmList
		n = maxConfirmList
	}
	for _, item := range items[:n] {
		fmt.Fprintf(&b, "  %s\n", paths.DisplayHome(item))
	}
	if extra > 0 {
		fmt.Fprintf(&b, "  … and %d more\n", extra)
	}
	b.WriteString("Proceed?")
	return b.String()
}
