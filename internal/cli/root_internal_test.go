package cli

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/chasebank87/PourOver/internal/cli/commands"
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
