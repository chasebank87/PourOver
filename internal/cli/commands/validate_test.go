package commands

import (
	"bytes"
	"encoding/json"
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
	if err == nil || !strings.Contains(err.Error(), "--strict") {
		t.Fatalf("strict err = %v\n%s", err, out)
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
