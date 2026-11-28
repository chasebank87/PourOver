package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/chasebank87/PourOver/internal/cli/commands"
	"github.com/chasebank87/PourOver/internal/tui"
	"github.com/chasebank87/PourOver/internal/ui"
	"github.com/chasebank87/PourOver/internal/version"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// Exit codes (D6).
const (
	ExitOK           = 0
	ExitFailure      = 1
	ExitInvalidUsage = 2
	// ExitInterrupted is returned after SIGINT/SIGTERM (128 + SIGINT).
	ExitInterrupted = 130
)

// Execute runs the root command and exits with a documented status code.
func Execute() {
	os.Exit(Run(os.Args[1:]))
}

// Run executes the CLI with the given args (without program name) and returns an exit code.
func Run(args []string) int {
	if tui.ShouldAutoLaunch(tui.LaunchEnv{
		Interactive: isInteractive(),
		Args:        args,
		CI:          isCI(),
	}) {
		if err := tui.Run(); err != nil {
			ui.Errorf(os.Stderr, err)
			return ExitFailure
		}
		return ExitOK
	}

	// SIGINT/SIGTERM cancel ctx: running brew/mas subprocesses are killed and
	// apply/upgrade stop between actions, record what completed, and exit 130.
	// After the first signal the default handler is restored, so a second
	// Ctrl-C terminates immediately.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		stop()
	}()

	root := NewRootCommand()
	setupCompletionCmd(root)
	root.SetArgs(args)
	return exitCode(ctx, root.ExecuteContext(ctx))
}

// exitCode prints err (when it has a message to print) and maps it to an exit code.
func exitCode(ctx context.Context, err error) int {
	if err == nil {
		return ExitOK
	}
	var codeErr *commands.ExitCodeError
	if errors.As(err, &codeErr) {
		return codeErr.Code
	}
	if ctx.Err() != nil {
		ui.Errorf(os.Stderr, interruptedErr(err))
		return ExitInterrupted
	}
	ui.Errorf(os.Stderr, err)
	if isUsageError(err) {
		return ExitInvalidUsage
	}
	return ExitFailure
}

// interruptedErr labels err as an interruption unless it already says so
// (engine errors read "apply interrupted before <phase>: ...").
func interruptedErr(err error) error {
	if strings.Contains(err.Error(), "interrupted") {
		return err
	}
	return fmt.Errorf("interrupted: %w", err)
}

func isInteractive() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

func isCI() bool {
	return isCIEnv(os.Getenv)
}

func isCIEnv(getenv func(string) string) bool {
	switch strings.ToLower(strings.TrimSpace(getenv("CI"))) {
	case "true", "1":
		return true
	}
	return strings.EqualFold(strings.TrimSpace(getenv("GITHUB_ACTIONS")), "true")
}

// cobraUsagePrefixes are the starts of usage errors cobra returns directly
// (not through FlagErrorFunc or an Args validator): an unknown root command
// and missing required flags. Matching the prefix, not a substring, keeps
// runtime errors that merely mention these words out.
var cobraUsagePrefixes = []string{
	"unknown command ",
	"required flag(s) ",
}

func isUsageError(err error) bool {
	if err == nil {
		return false
	}
	var u *commands.UsageError
	if errors.As(err, &u) {
		return true
	}
	msg := err.Error()
	for _, p := range cobraUsagePrefixes {
		if strings.HasPrefix(msg, p) {
			return true
		}
	}
	return false
}

// NewRootCommand returns the pourover root cobra command.
func NewRootCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pourover",
		Short: "Declarative macOS environment manager",
		Long: `PourOver is a declarative macOS environment manager.

It reconciles Homebrew packages, Mac App Store apps, defaults, and
dotfiles from ~/.pourover via an activation generation: pourover apply.`,
		Version:       version.String(),
		SilenceErrors: true,
		// Runtime errors are not usage mistakes: do not print usage for them.
		SilenceUsage: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if global.JSON && !commands.SupportsJSON(cmd) {
				return commands.NewUsageError(fmt.Errorf("--json is not supported by %q", cmd.CommandPath()))
			}
			return nil
		},
		// Only global flags and no subcommand (e.g. pourover --config PATH):
		// open the TUI on that config in an interactive terminal, else help.
		RunE: runRootNoSubcommand,
	}
	// Keep cobra's completion command reachable (pourover completion zsh).
	cmd.CompletionOptions.DisableDefaultCmd = false
	registerPersistentFlags(cmd)
	cmd.AddCommand(
		commands.NewInitCmd(),
		commands.NewImportCmd(),
		commands.NewFilesCmd(),
		commands.NewConfigCmd(),
		commands.NewBuildCmd(),
		commands.NewPlanCmd(),
		commands.NewApplyCmd(),
		commands.NewUpgradeCmd(),
		commands.NewSelfUpdateCmd(),
		commands.NewDoctorCmd(),
		commands.NewBackupCmd(),
		commands.NewBackupsCmd(),
		commands.NewRestoreCmd(),
		commands.NewHistoryCmd(),
		commands.NewGenerationsCmd(),
		commands.NewRollbackCmd(),
		commands.NewTUICmd(),
	)
	markUsageErrors(cmd)
	return cmd
}

// setupCompletionCmd adds cobra's completion command now (cobra otherwise
// adds it lazily inside Execute) so an unknown shell (pourover completion
// foo) is a usage error (exit 2) like other group commands. Only Run calls
// it: cobra's shell commands write to the root's output as set when they are
// added, so roots that tests redirect with SetOut keep the lazy command.
func setupCompletionCmd(root *cobra.Command) {
	root.InitDefaultCompletionCmd()
	for _, c := range root.Commands() {
		if c.Name() != "completion" {
			continue
		}
		c.Args = cobra.ArbitraryArgs
		c.RunE = func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return commands.NewUsageError(fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath()))
			}
			return cmd.Help()
		}
		markUsageErrors(c)
	}
}

// launchTUI starts the TUI; tests replace it.
var launchTUI = tui.RunWith

// autoLaunchTUI reports whether a bare invocation should open the TUI; tests
// replace it.
var autoLaunchTUI = func() bool { return isInteractive() && !isCI() }

// runRootNoSubcommand handles the root command run with flags but no
// subcommand. Run auto-launches the TUI only for zero args, so this covers
// global flags such as --config PATH, which the TUI must receive.
func runRootNoSubcommand(cmd *cobra.Command, args []string) error {
	if !autoLaunchTUI() {
		return cmd.Help()
	}
	configPath, err := commands.ExpandHome(global.ConfigPath)
	if err != nil {
		return err
	}
	return launchTUI(tui.Options{ConfigPath: configPath})
}

// markUsageErrors makes flag-parse and positional-argument errors on every
// command *commands.UsageError values (exit 2).
func markUsageErrors(cmd *cobra.Command) {
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return commands.NewUsageError(err)
	})
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if orig := c.Args; orig != nil {
			c.Args = func(cmd *cobra.Command, args []string) error {
				return commands.NewUsageError(orig(cmd, args))
			}
		}
		for _, child := range c.Commands() {
			walk(child)
		}
	}
	walk(cmd)
}
