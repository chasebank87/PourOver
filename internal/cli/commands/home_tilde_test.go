package commands

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/state"
)

// doctor text output shows the resolved iCloud backup path with ~.
func TestDoctorText_ICloudPathWithTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	stubDoctorPath(t)
	if err := os.MkdirAll(filepath.Join(home, "Backups"), 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(home, ".pourover", "pourover.lua")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `return { packages = { formulae = {} }, backup = { icloud = { enabled = true, path = "~/Backups/po" } } }`
	if err := os.WriteFile(configPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	root, out, _ := testRoot(NewDoctorCmd(), "--config", configPath, "doctor")
	if err := root.Execute(); err != nil {
		t.Fatalf("doctor: %v\n%s", err, out.String())
	}
	if text := out.String(); !strings.Contains(text, "icloud: ~/Backups/po\n") || strings.Contains(text, home) {
		t.Fatalf("doctor text:\n%s", text)
	}
}

// config validate prints the config path, and paths in errors, with ~.
func TestConfigValidate_ConfigPathWithTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	configPath := filepath.Join(home, ".pourover", "pourover.lua")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(body string) string {
		t.Helper()
		if err := os.WriteFile(configPath, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		root, out, errOut := testRoot(NewConfigCmd(), "--config", configPath, "config", "validate")
		_ = root.Execute()
		return out.String() + errOut.String()
	}
	if got := run(`return { packages = { formulae = {} } }`); !strings.Contains(got, "~/.pourover/pourover.lua is valid") || strings.Contains(got, home) {
		t.Fatalf("valid output:\n%s", got)
	}
	if got := run(`return {`); !strings.Contains(got, "error: ") || strings.Contains(got, home) {
		t.Fatalf("syntax error output:\n%s", got)
	}
}

// history FAIL lines show home paths in the recorded error with ~.
func TestPrintHistory_FailErrorWithTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var out bytes.Buffer
	err := printHistory(&out, []engine.HistoryRecord{{Entry: state.HistoryEntry{
		Timestamp: "2026-11-28T10:00:00Z",
		Error:     "write " + home + "/.zshrc: permission denied",
	}}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "[FAIL]") || !strings.Contains(got, "write ~/.zshrc: permission denied") {
		t.Fatalf("history:\n%s", got)
	}
}

// tildeHomeText shortens whole home paths only and keeps an export PATH hint.
func TestTildeHomeText(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hint := `export PATH="` + home + `/bin:$PATH"`
	in := "from " + home + "/bin/pourover; " + hint + "; /a" + home + "/b " + home + "x " + home
	want := "from ~/bin/pourover; " + hint + "; /a" + home + "/b " + home + "x ~"
	if got := tildeHomeText(in); got != want {
		t.Fatalf("tildeHomeText =\n%q\nwant\n%q", got, want)
	}
}
