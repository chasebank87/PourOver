package commands

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/spf13/cobra"
)

// UsageError marks a command-line usage mistake (unknown command or flag,
// wrong argument count, unsupported flag combination). The CLI exits 2.
type UsageError struct {
	Err error
}

func (e *UsageError) Error() string { return e.Err.Error() }

func (e *UsageError) Unwrap() error { return e.Err }

// NewUsageError wraps err as a *UsageError (nil stays nil).
func NewUsageError(err error) error {
	if err == nil {
		return nil
	}
	var u *UsageError
	if errors.As(err, &u) {
		return err
	}
	return &UsageError{Err: err}
}

func usageErrorf(format string, args ...any) error {
	return &UsageError{Err: fmt.Errorf(format, args...)}
}

// ExitCodeError ends the run with Code and prints nothing (e.g. plan
// --exit-code returning 2 when changes are pending).
type ExitCodeError struct {
	Code int
}

func (e *ExitCodeError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// groupRunE is the RunE for parent commands with subcommands only: no args
// prints help, an unknown subcommand is a usage error (exit 2).
func groupRunE(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return usageErrorf("unknown command %q for %q", args[0], cmd.CommandPath())
	}
	return cmd.Help()
}

// annotationJSON marks commands that honor the global --json flag.
const annotationJSON = "pourover.json"

// markJSON records that cmd supports --json.
func markJSON(cmd *cobra.Command) *cobra.Command {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[annotationJSON] = "true"
	return cmd
}

// SupportsJSON reports whether cmd honors the global --json flag.
func SupportsJSON(cmd *cobra.Command) bool {
	return cmd.Annotations[annotationJSON] == "true"
}

// configFlagPath returns the global --config value with a leading ~ expanded.
func configFlagPath(cmd *cobra.Command) (string, error) {
	v, err := cmd.Root().PersistentFlags().GetString("config")
	if err != nil {
		return "", err
	}
	return ExpandHome(v)
}

// ExpandHome expands a leading "~" or "~/" to the home directory.
func ExpandHome(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("home directory: %w", err)
	}
	if p == "~" {
		return home, nil
	}
	return filepath.Join(home, p[2:]), nil
}

// jsonFlag reports the global --json flag (false when absent).
func jsonFlag(cmd *cobra.Command) bool {
	v, err := cmd.Root().PersistentFlags().GetBool("json")
	return err == nil && v
}

// acquireDefaultRunLock takes the run lock in the default state dir.
func acquireDefaultRunLock() (release func(), err error) {
	stateDir, err := paths.DefaultStateDir()
	if err != nil {
		return nil, err
	}
	lk, err := engine.AcquireRunLock(stateDir)
	if err != nil {
		return nil, err
	}
	return func() { _ = lk.Release() }, nil
}

// plural formats a count with the matching noun form, e.g.
// plural(1, "file", "files") = "1 file" and plural(2, ...) = "2 files".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
