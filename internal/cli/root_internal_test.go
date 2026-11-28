package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/cli/commands"
	"github.com/chasebank87/PourOver/internal/tui"
)

func TestIsUsageError(t *testing.T) {
	usage := []error{
		commands.NewUsageError(errors.New("unknown flag: --x")),
		fmt.Errorf("wrapped: %w", commands.NewUsageError(errors.New("accepts 0 arg(s), received 1"))),
		errors.New(`unknown command "x" for "pourover"`),
		errors.New(`required flag(s) "url" not set`),
	}
	for _, err := range usage {
		if !isUsageError(err) {
			t.Errorf("isUsageError(%q) = false, want true", err)
		}
	}
	runtime := []error{
		nil,
		errors.New(`defaults write: invalid argument "x"`),
		errors.New("load config: pourover.lua:3: accepts only strings"),
		errors.New("brew install foo: unknown command \"foo\""),
	}
	for _, err := range runtime {
		if isUsageError(err) {
			t.Errorf("isUsageError(%v) = true, want false", err)
		}
	}
}

func TestIsCIEnv(t *testing.T) {
	cases := []struct {
		env  map[string]string
		want bool
	}{
		{map[string]string{"CI": "true"}, true},
		{map[string]string{"CI": "1"}, true},
		{map[string]string{"CI": "TRUE"}, true},
		{map[string]string{"GITHUB_ACTIONS": "true"}, true},
		{map[string]string{"CI": "0"}, false},
		{map[string]string{}, false},
	}
	for _, c := range cases {
		got := isCIEnv(func(k string) string { return c.env[k] })
		if got != c.want {
			t.Errorf("isCIEnv(%v) = %v, want %v", c.env, got, c.want)
		}
	}
}

func TestExitCode(t *testing.T) {
	bg := context.Background()
	if got := exitCode(bg, nil); got != ExitOK {
		t.Fatalf("nil = %d", got)
	}
	if got := exitCode(bg, &commands.ExitCodeError{Code: 2}); got != 2 {
		t.Fatalf("ExitCodeError = %d", got)
	}
	if got := exitCode(bg, errors.New("boom")); got != ExitFailure {
		t.Fatalf("runtime = %d", got)
	}
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if got := exitCode(ctx, fmt.Errorf("apply: %w", context.Canceled)); got != ExitInterrupted {
		t.Fatalf("interrupted = %d, want %d", got, ExitInterrupted)
	}
}

func stubRootTUI(t *testing.T, interactive bool) *[]tui.Options {
	t.Helper()
	var got []tui.Options
	origLaunch, origAuto := launchTUI, autoLaunchTUI
	launchTUI = func(o tui.Options) error { got = append(got, o); return nil }
	autoLaunchTUI = func() bool { return interactive }
	t.Cleanup(func() { launchTUI, autoLaunchTUI = origLaunch, origAuto })
	return &got
}

func TestRootConfigFlagOnlyLaunchesTUIWithConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	got := stubRootTUI(t, true)
	root := NewRootCommand()
	root.SetArgs([]string{"--config", "~/alt/pourover.lua"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, "alt", "pourover.lua")
	if len(*got) != 1 || (*got)[0].ConfigPath != want {
		t.Fatalf("TUI launches = %+v, want one with ConfigPath %q", *got, want)
	}
}

func TestRootConfigFlagOnlyNonInteractiveShowsHelp(t *testing.T) {
	got := stubRootTUI(t, false)
	root := NewRootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"--config", "/tmp/x.lua"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 0 || !strings.Contains(out.String(), "Usage:") {
		t.Fatalf("launches=%+v out=%q, want help and no TUI", *got, out.String())
	}
}

func TestRootUnknownCommandStillUsageError(t *testing.T) {
	got := stubRootTUI(t, true)
	if code := Run([]string{"--config", "/tmp/x.lua", "bogus"}); code != ExitInvalidUsage {
		t.Fatalf("exit = %d, want %d", code, ExitInvalidUsage)
	}
	if len(*got) != 0 {
		t.Fatalf("TUI launched for an unknown command: %+v", *got)
	}
}

func TestCompletionCommandAvailable(t *testing.T) {
	root := NewRootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"completion", "zsh"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "compdef") {
		t.Fatalf("completion zsh output = %q", out.String())
	}
}
