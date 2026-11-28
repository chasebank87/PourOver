package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/ui"
	"github.com/spf13/cobra"
)

// NewDoctorCmd returns the doctor subcommand.
func NewDoctorCmd() *cobra.Command {
	return markJSON(&cobra.Command{
		Use:   "doctor",
		Short: "Check prerequisites and environment health",
		Long: `Verify Homebrew is available, config is readable, package names are valid
lowercase Homebrew tokens, the state directory is writable, and (when enabled)
iCloud / git sync status. Doctor does not create anything; a missing state
directory is reported (apply creates it).

With --json it prints {checks:[{name,status,detail}], ok} where status is
pass, warn, or fail.`,
		Args: cobra.NoArgs,
		RunE: runDoctor,
	})
}

// doctorJSON is the doctor --json document.
type doctorJSON struct {
	Checks []doctorCheckJSON `json:"checks"`
	OK     bool              `json:"ok"`
}

type doctorCheckJSON struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

func doctorStatus(c engine.DoctorCheck) string {
	switch {
	case !c.OK:
		return "fail"
	case c.Warn:
		return "warn"
	default:
		return "pass"
	}
}

func runDoctor(cmd *cobra.Command, args []string) error {
	configPath, verbose, asJSON, err := planDisplayOptions(cmd)
	if err != nil {
		return err
	}
	stateDir, err := paths.DefaultStateDir()
	if err != nil {
		return err
	}

	brewOK := true
	brewErr := ""
	if _, err := exec.LookPath("brew"); err != nil {
		brewOK = false
		brewErr = "brew not found on PATH"
	} else if out, err := exec.CommandContext(cmd.Context(), "brew", "--version").CombinedOutput(); err != nil {
		brewOK = false
		brewErr = fmt.Sprintf("brew --version failed: %v (%s)", err, stringsTrim(out))
	}

	pouroverOK := true
	pouroverErr := ""
	if _, err := exec.LookPath("pourover"); err != nil {
		pouroverOK = false
		pouroverErr = "pourover not found on PATH"
	}

	// engine.Doctor parses the config once and uses that for every check.
	report, err := engine.Doctor(engine.DoctorInputs{
		ConfigPath:  configPath,
		StateDir:    stateDir,
		BrewOK:      brewOK,
		BrewErr:     brewErr,
		PouroverOK:  pouroverOK,
		PouroverErr: pouroverErr,
	})
	if err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	if asJSON {
		doc := doctorJSON{Checks: make([]doctorCheckJSON, 0, len(report.Checks)), OK: report.OK()}
		for _, c := range report.Checks {
			doc.Checks = append(doc.Checks, doctorCheckJSON{Name: c.Name, Status: doctorStatus(c), Detail: c.Detail})
		}
		data, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(data))
		if !report.OK() {
			return fmt.Errorf("doctor found problems")
		}
		return nil
	}

	fancy := ui.Enabled(out, false)
	if fancy {
		ui.Header(out, "doctor")
	}
	homePaths := []string{stateDir, configPath, filepath.Dir(configPath)}
	for _, c := range report.Checks {
		detail := withHomeTilde(c.Detail, append(homePaths, doctorCheckPath(c))...)
		line := fmt.Sprintf("[%s] %s: %s", strings.ToUpper(doctorStatus(c)), c.Name, detail)
		if fancy {
			switch {
			case !c.OK:
				line = ui.Fail().Render(line)
			case c.Warn:
				line = ui.Warning().Render(line)
			default:
				line = ui.Success().Render(line)
			}
		}
		fmt.Fprintln(out, line)
	}
	if verbose {
		ui.Mutedf(cmd.ErrOrStderr(), "config=%s state=%s", paths.DisplayHome(configPath), paths.DisplayHome(stateDir))
	}
	if !report.OK() {
		return fmt.Errorf("doctor found problems")
	}
	if fancy {
		ui.Successf(out, "☕ %s", report.Summary())
	} else {
		fmt.Fprintln(out, report.Summary())
	}
	return nil
}

// withHomeTilde rewrites each of the given absolute paths inside s with ~ for
// $HOME (text output only; doctor --json keeps absolute paths). Longer paths
// are replaced first so a path is never cut by a shorter prefix of it. Other
// paths are left alone, e.g. the export PATH="..." hint, where ~ inside
// quotes would not expand.
func withHomeTilde(s string, abs ...string) string {
	sorted := slices.Clone(abs)
	slices.SortFunc(sorted, func(a, b string) int { return len(b) - len(a) })
	for _, p := range sorted {
		if p == "" || p == "." {
			continue
		}
		if d := paths.DisplayHome(p); d != p {
			s = strings.ReplaceAll(s, p, d)
		}
	}
	return s
}

// doctorCheckPath is the path a passing check reports as its whole detail
// (the resolved iCloud backup directory), or "" for other checks.
func doctorCheckPath(c engine.DoctorCheck) string {
	if c.Name == "icloud" && c.OK && filepath.IsAbs(c.Detail) {
		return c.Detail
	}
	return ""
}

// tildeHomeText replaces each $HOME path in free text (an error message, a
// history record) with ~ for text output: "/Users/me/x" becomes "~/x". Only
// whole path prefixes are replaced: the home path must start the text or
// follow a character that cannot be part of a path, and end it or be
// followed by a separator or a non-path character. An export PATH="..."
// hint is kept as is, since ~ inside the double quotes would not expand.
func tildeHomeText(s string) string {
	const hint = `export PATH="`
	if i := strings.Index(s, hint); i >= 0 {
		start := i + len(hint)
		end := len(s)
		if j := strings.IndexByte(s[start:], '"'); j >= 0 {
			end = start + j + 1
		}
		return tildeHomeText(s[:i]) + s[i:end] + tildeHomeText(s[end:])
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" || home == "/" {
		return s
	}
	home = strings.TrimRight(home, "/")
	var b strings.Builder
	for {
		i := strings.Index(s, home)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		end := i + len(home)
		before := i == 0 || !isHomePathByte(s[i-1])
		after := end == len(s) || s[end] == '/' || !isHomePathByte(s[end])
		b.WriteString(s[:i])
		if before && after {
			b.WriteString("~")
		} else {
			b.WriteString(home)
		}
		s = s[end:]
	}
}

// isHomePathByte reports whether c may appear inside a path name token.
func isHomePathByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return strings.IndexByte("/._-~+@", c) >= 0 || c >= 0x80
}

func stringsTrim(b []byte) string {
	s := string(b)
	if len(s) > 120 {
		return s[:120] + "..."
	}
	return s
}
