package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestInterruptedErr_SaysInterruptedOnce(t *testing.T) {
	engineErr := errors.Join(errors.New("brew install git: signal: killed"), fmt.Errorf("apply interrupted before pam: %w", context.Canceled))
	if got := interruptedErr(engineErr).Error(); strings.Count(got, "interrupted") != 1 {
		t.Fatalf("got %q, want one interrupted", got)
	}
	got := interruptedErr(context.Canceled)
	if got.Error() != "interrupted: context canceled" || !errors.Is(got, context.Canceled) {
		t.Fatalf("got %v", got)
	}
}
