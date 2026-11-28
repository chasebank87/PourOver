package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/plan"
)

func TestApply_CancelSaysContextCanceledOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner := &anyBrewRunner{onCall: func(args []string) {
		if len(args) == 2 && args[0] == "install" && args[1] == "first" {
			cancel()
		}
	}}
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionFormulaInstall, Name: "first"},
		{Type: plan.ActionFormulaInstall, Name: "second"},
	}}
	_, err := Apply(ctx, runner, p, ApplyOptions{Quiet: true})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	msg := err.Error()
	if n := strings.Count(msg, "context canceled"); n != 1 || !strings.Contains(msg, "apply interrupted before") {
		t.Fatalf("err = %q, want one \"apply interrupted before ...: context canceled\" line", msg)
	}
}

func TestDropCtxErrs_KeepsRealFailures(t *testing.T) {
	failure := errors.New("brew install git: signal: killed")
	got := dropCtxErrs([]error{errors.Join(failure, context.Canceled), context.Canceled}, context.Canceled)
	if len(got) != 1 || got[0] != failure {
		t.Fatalf("got %v, want only %v", got, failure)
	}
}

func TestDoctorReport_SummaryCountsWarnings(t *testing.T) {
	r := DoctorReport{Checks: []DoctorCheck{{Name: "a", OK: true}}}
	if got := r.Summary(); got != "All checks passed." {
		t.Fatalf("got %q", got)
	}
	r.Checks = append(r.Checks, DoctorCheck{Name: "b", OK: true, Warn: true})
	if got := r.Summary(); got != "All checks passed (1 warning)." {
		t.Fatalf("got %q", got)
	}
	r.Checks = append(r.Checks, DoctorCheck{Name: "c", OK: true, Warn: true})
	if got := r.Summary(); got != "All checks passed (2 warnings)." {
		t.Fatalf("got %q", got)
	}
	if got := countNoun(1, "unknown key", "unknown keys"); got != "1 unknown key" {
		t.Fatalf("countNoun(1) = %q", got)
	}
	if got := countNoun(3, "app", "apps"); got != "3 apps" {
		t.Fatalf("countNoun(3) = %q", got)
	}
}
