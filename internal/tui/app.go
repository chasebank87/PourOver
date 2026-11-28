package tui

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
)

// Options configures a TUI session.
type Options struct {
	// ConfigPath is the manifest every view uses (`pourover tui --config`).
	// Empty means the default config file.
	ConfigPath string
}

// Run starts the PourOver TUI with the default config.
func Run() error {
	return RunWith(Options{})
}

// RunWith starts the PourOver TUI with the home model as root.
func RunWith(opts Options) error {
	term := newTerminal(nil)
	home := NewHomeModel(opts.ConfigPath)
	home.term = term
	p := tea.NewProgram(home, tea.WithAltScreen())
	term.setController(p)
	if _, err := p.Run(); err != nil {
		return fmt.Errorf("tui: %w", err)
	}
	return nil
}
