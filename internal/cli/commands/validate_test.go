package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func runValidateCmd(t *testing.T, body string, args ...string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "pourover.lua")
	if err := os.WriteFile(configPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	rootCmd := &cobra.Command{Use: "pourover", SilenceErrors: true}
	rootCmd.PersistentFlags().String("config", "", "")
	rootCmd.PersistentFlags().Bool("json", false, "")
	cfg := &cobra.Command{Use: "config"}
	cfg.AddCommand(newConfigValidateCmd())
	rootCmd.AddCommand(cfg)
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	rootCmd.SetArgs(append([]string{"--config", configPath, "config", "validate"}, args...))
	err := rootCmd.Execute()
	return out.String(), err
}

func TestConfigValidate_ValidWithWarnings(t *testing.T) {
	body := `return { policy = { uninstal_mode = "safe" } }`
	out, err := runValidateCmd(t, body)
	if err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if !strings.Contains(out, `policy.uninstal_mode: unknown key (did you mean "uninstall_mode"?)`) || !strings.Contains(out, "is valid (1 warning)") {
		t.Fatalf("output:\n%s", out)
	}

	out, err = runValidateCmd(t, body, "--strict")
	var codeErr *ExitCodeError
	if !errors.As(err, &codeErr) || codeErr.Code != 1 {
		t.Fatalf("strict err = %v, want silent exit 1\n%s", err, out)
	}
	if !strings.Contains(out, `error: policy.uninstal_mode: unknown key (did you mean "uninstall_mode"?) (--strict)`) || strings.Contains(out, "warning:") {
		t.Fatalf("strict output:\n%s", out)
	}
}

func TestConfigValidate_JSON(t *testing.T) {
	out, err := runValidateCmd(t, `return { polcy = {}, policy = { uninstall_mode = "bogus" } }`, "--json")
	if err == nil {
		t.Fatal("expected non-nil error for invalid config")
	}
	var rep struct {
		Valid    bool     `json:"valid"`
		Errors   []string `json:"errors"`
		Warnings []struct {
			Path       string `json:"path"`
			Suggestion string `json:"suggestion"`
		} `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if rep.Valid || len(rep.Errors) != 1 || !strings.Contains(rep.Errors[0], "policy.uninstall_mode") {
		t.Fatalf("report = %+v", rep)
	}
	if len(rep.Warnings) != 1 || rep.Warnings[0].Path != "polcy" || rep.Warnings[0].Suggestion != "policy" {
		t.Fatalf("warnings = %+v", rep.Warnings)
	}

	out, err = runValidateCmd(t, `return {}`, "--json")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(out, `"valid": true`) || !strings.Contains(out, `"errors": []`) || !strings.Contains(out, `"warnings": []`) {
		t.Fatalf("output:\n%s", out)
	}
}

func TestConfigValidate_SyntaxError(t *testing.T) {
	out, err := runValidateCmd(t, "return {\n  x = = 1,\n}\n")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(out, "error: pourover.lua:2: syntax error") || strings.Contains(out, "traceback") {
		t.Fatalf("output:\n%s", out)
	}
}

func TestConfigValidate_OneLinePerErrorNoSummary(t *testing.T) {
	out, err := runValidateCmd(t, `return { polcy = {}, policy = { uninstall_mode = "bogus" } }`)
	var codeErr *ExitCodeError
	if !errors.As(err, &codeErr) || codeErr.Code != 1 {
		t.Fatalf("err = %v, want silent exit 1", err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("want one error and one warning line, got:\n%s", out)
	}
	if !strings.HasPrefix(lines[0], "error: ") || !strings.Contains(lines[0], "policy.uninstall_mode") {
		t.Fatalf("error line = %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "warning: ") || !strings.Contains(lines[1], "polcy") {
		t.Fatalf("warning line = %q", lines[1])
	}
	if strings.Contains(out, "validation failed") {
		t.Fatalf("summary line duplicated:\n%s", out)
	}
}
