package tui

import (
	"context"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chasebank87/PourOver/internal/engine"
)

var _ engine.Confirmer = (*AsyncConfirmer)(nil)

// AsyncConfirmer bridges engine.Confirmer (sync) to Bubble Tea (async).
// Confirm blocks the apply goroutine until Answer is called from Update, or
// answers no once the run's context is cancelled.
type AsyncConfirmer struct {
	ask chan string
	ans chan bool
	ctx context.Context
	// beforeAsk runs on the engine goroutine before a prompt is shown (the
	// run view uses it to take the terminal back after a sudo handoff).
	beforeAsk func()
}

// NewAsyncConfirmer creates a channel-backed confirmer for TUI apply runs.
func NewAsyncConfirmer() *AsyncConfirmer {
	return &AsyncConfirmer{
		ask: make(chan string),
		ans: make(chan bool),
	}
}

func (c *AsyncConfirmer) done() <-chan struct{} {
	if c.ctx == nil {
		return nil
	}
	return c.ctx.Done()
}

// Confirm implements engine.Confirmer.
func (c *AsyncConfirmer) Confirm(prompt string) bool {
	if c.beforeAsk != nil {
		c.beforeAsk()
	}
	select {
	case c.ask <- prompt:
	case <-c.done():
		return false
	}
	select {
	case yes := <-c.ans:
		return yes
	case <-c.done():
		return false
	}
}

// Answer unblocks a waiting Confirm call. After cancellation it never blocks.
func (c *AsyncConfirmer) Answer(yes bool) {
	select {
	case c.ans <- yes:
	case <-c.done():
	}
}

// Close ends the prompt stream so a pending waitConfirmCmd returns. Call it
// from the engine goroutine once no more Confirm calls can happen.
func (c *AsyncConfirmer) Close() {
	close(c.ask)
}

type confirmNeededMsg struct {
	Prompt string
}

func waitConfirmCmd(c *AsyncConfirmer) tea.Cmd {
	if c == nil {
		return nil
	}
	return func() tea.Msg {
		prompt, ok := <-c.ask
		if !ok {
			return nil
		}
		return confirmNeededMsg{Prompt: prompt}
	}
}

// ConfirmModel is a y/n modal for destructive prompts (e.g. uninstalls).
type ConfirmModel struct {
	Prompt string
	Active bool
}

// Update handles y/n while Active. answered is non-nil when the user answered.
func (m ConfirmModel) Update(msg tea.Msg) (ConfirmModel, *bool) {
	if !m.Active {
		return m, nil
	}
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch key.String() {
	case "y", "Y":
		yes := true
		m.Active = false
		return m, &yes
	case "n", "N":
		yes := false
		m.Active = false
		return m, &yes
	}
	return m, nil
}

// View renders the confirm prompt.
func (m ConfirmModel) View() string {
	if !m.Active {
		return ""
	}
	var b strings.Builder
	b.WriteString(styleSummary.Render("Confirm"))
	b.WriteString("\n")
	b.WriteString(m.Prompt)
	b.WriteString("\n")
	b.WriteString(styleMuted.Render("y yes · n no"))
	b.WriteString("\n")
	return b.String()
}
