package commands

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/ui"
	"github.com/spf13/cobra"
)

// configValidateReport is the --json output of `pourover config validate`.
type configValidateReport struct {
	Config   string           `json:"config"`
	Valid    bool             `json:"valid"`
	Strict   bool             `json:"strict"`
	Errors   []string         `json:"errors"`
	Warnings []config.Warning `json:"warnings"`
}

func newConfigValidateCmd() *cobra.Command {
	var strict bool
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Check pourover.lua for errors and unknown keys",
		Long: `Load and validate pourover.lua (and the modules it requires) without
running Homebrew discovery or writing any state.

Errors (Lua syntax, wrong types, invalid values) make the command exit
non-zero. Unknown keys, which are usually typos, are reported as warnings;
with --strict they fail validation too. Use the global --json flag for
machine-readable output: {config, valid, strict, errors[], warnings[]}.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runConfigValidate(cmd, strict)
		},
	}
	cmd.Flags().BoolVar(&strict, "strict", false, "treat unknown-key warnings as errors")
	return cmd
}

func runConfigValidate(cmd *cobra.Command, strict bool) error {
	configPath, _, err := resolveConfigPath(cmd)
	if err != nil {
		return err
	}
	asJSON, _ := cmd.Flags().GetBool("json") // inherited root flag; false if absent
	cmd.SilenceUsage = true

	report := validateConfigFile(configPath, strict)
	if asJSON {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), string(data))
	} else {
		printValidateReport(cmd, report)
	}

	if report.Valid {
		return nil
	}
	// Every problem is already printed (one line each, or in the JSON
	// document), so exit 1 without a second summary error line.
	return &ExitCodeError{Code: 1}
}

// printValidateReport prints one "error: " line per problem and one
// "warning: " line per unknown key on stderr, then the success line on
// stdout. With --strict, unknown keys fail validation and print as errors.
func printValidateReport(cmd *cobra.Command, report configValidateReport) {
	errOut := cmd.ErrOrStderr()
	for _, e := range report.Errors {
		ui.Failf(errOut, "error: %s", tildeHomeText(e))
	}
	for _, w := range report.Warnings {
		if report.Strict {
			ui.Failf(errOut, "error: %s (--strict)", w)
		} else {
			ui.Warnf(errOut, "warning: %s", w)
		}
	}
	if report.Valid {
		ui.Successf(cmd.OutOrStdout(), "☕ %s is valid%s", paths.DisplayHome(report.Config), warningSuffix(len(report.Warnings)))
	}
}

func validateConfigFile(configPath string, strict bool) configValidateReport {
	report := configValidateReport{
		Config:   configPath,
		Strict:   strict,
		Errors:   []string{},
		Warnings: []config.Warning{},
	}
	res, err := config.Load(configPath, config.LoadOptions{Strict: strict})
	if res.Warnings != nil {
		report.Warnings = res.Warnings
	}
	var (
		validationErr *config.ValidationError
		unknownErr    *config.UnknownKeysError
	)
	switch {
	case err == nil:
	case errors.As(err, &validationErr):
		for _, e := range validationErr.Errs {
			report.Errors = append(report.Errors, e.Error())
		}
	case errors.As(err, &unknownErr):
		// Strict mode: the warnings already list each key.
	default:
		report.Errors = append(report.Errors, err.Error())
	}
	report.Valid = err == nil
	return report
}

func warningSuffix(n int) string {
	if n == 0 {
		return ""
	}
	return " (" + plural(n, "warning", "warnings") + ")"
}
