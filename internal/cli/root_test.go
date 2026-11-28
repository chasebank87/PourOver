package cli_test

import (
	"slices"
	"testing"

	"github.com/chasebank87/PourOver/internal/cli"
	"github.com/spf13/cobra"
)

func TestRootCommand_HasCoreSubcommands(t *testing.T) {
	names := subcommandNames(cli.NewRootCommand())

	required := []string{"init", "import", "config", "plan", "apply", "upgrade", "self-update", "doctor", "backup", "restore", "history", "generations", "rollback", "tui"}
	for _, name := range required {
		if !slices.Contains(names, name) {
			t.Errorf("missing subcommand %q; registered: %v", name, names)
		}
	}
}

func TestRun_ExitCodes(t *testing.T) {
	if code := cli.Run([]string{"--help"}); code != cli.ExitOK {
		t.Fatalf("--help exit = %d, want %d", code, cli.ExitOK)
	}
	if code := cli.Run([]string{"not-a-command"}); code != cli.ExitInvalidUsage {
		t.Fatalf("unknown command exit = %d, want %d", code, cli.ExitInvalidUsage)
	}
}

func TestRun_UsageErrorsExit2(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cases := [][]string{
		{"config", "bogus"},              // unknown subcommand of a group
		{"files", "bogus"},               // unknown subcommand of a group
		{"generations", "bogus"},         // unknown subcommand of a group
		{"plan", "extra"},                // NoArgs
		{"rollback", "a", "b"},           // MaximumNArgs(1)
		{"config", "git", "setup"},       // ExactArgs(1)
		{"apply", "--bogus"},             // unknown flag
		{"plan", "--config"},             // flag needs an argument
		{"backup", "--json"},             // --json not supported
		{"apply", "--json"},              // --json only with --dry-run
		{"history", "--limit", "nope"},   // invalid flag value
		{"generations", "list", "extra"}, // NoArgs on a nested command
		{"completion", "bogus"},          // unknown shell
		{"completion", "zsh", "extra"},   // NoArgs on a shell command
	}
	for _, args := range cases {
		if code := cli.Run(args); code != cli.ExitInvalidUsage {
			t.Errorf("pourover %v exit = %d, want %d", args, code, cli.ExitInvalidUsage)
		}
	}
}

func TestRun_GroupWithoutSubcommandShowsHelp(t *testing.T) {
	if code := cli.Run([]string{"files"}); code != cli.ExitOK {
		t.Fatalf("files exit = %d, want 0", code)
	}
}

func TestRun_RuntimeErrorExit1(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// Missing config is a runtime error, not a usage error.
	if code := cli.Run([]string{"plan", "--config", home + "/missing/pourover.lua"}); code != cli.ExitFailure {
		t.Fatalf("missing config exit = %d, want %d", code, cli.ExitFailure)
	}
}

func subcommandNames(cmd *cobra.Command) []string {
	children := cmd.Commands()
	names := make([]string, 0, len(children))
	for _, c := range children {
		names = append(names, c.Name())
	}
	return names
}
