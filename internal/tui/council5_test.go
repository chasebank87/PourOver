package tui

import (
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/plan"
	"github.com/chasebank87/PourOver/internal/state"
)

// A plan with only held-back removes, after a saved CLI "no"
// (RemovalsDeclined), still opens the review so p can include them; it
// must not take the empty-plan fast path.
func TestApplyFlow_HeldBackOnlyAfterSavedDeclineOpensReview(t *testing.T) {
	stateDir := t.TempDir()
	res := engine.PlanResult{
		GenerationID:     "gen-held",
		DeferredRemoves:  []plan.Action{{Type: plan.ActionFormulaRemove, Name: "wget"}},
		RemovalsDeclined: true,
	}
	var applied []engine.PlanResult
	stubApplyFlow(t, res, &applied)
	m := NewRunModel(RunApply, "/tmp/pourover.lua", newTestHome())
	go runApplyFlow(newRunEnv(m), stateDir)
	rm := waitReview(t, m)
	if !rm.review.canOptIn || !strings.Contains(rm.View(), "p include removals") {
		t.Fatalf("review does not offer p:\n%s", rm.View())
	}
	next, _ := rm.Update(keyRune('p'))
	_, _ = next.(RunModel).Update(keyRune('y'))
	_, done := drainUntilDone(t, m.events)
	if done.err != nil {
		t.Fatalf("done err = %v", done.err)
	}
	if len(applied) != 1 || len(applied[0].Plan.Actions) != 1 || applied[0].Plan.Actions[0].Name != "wget" {
		t.Fatalf("applied = %+v", applied)
	}
	lk, err := state.LoadLock(stateDir)
	if err != nil || !lk.RemovalsConfirmed || lk.RemovalsDeclinedSet != "" {
		t.Fatalf("lock = %+v err=%v, want the opt-in saved and the decline cleared", lk, err)
	}
}

// The doctor's export PATH="..." hint keeps the absolute home path (~ does
// not expand inside double quotes); other home paths are still shortened.
func TestDoctorView_KeepsExportPathHintAbsolute(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hint := `export PATH="` + home + `/bin:$PATH"`
	d := DoctorModel{report: engine.DoctorReport{Checks: []engine.DoctorCheck{{
		Name: "pourover", OK: true, Warn: true,
		Detail: "pourover not found on PATH; running from " + home + "/bin/pourover; add its directory to PATH: " + hint,
	}}}}
	lines := strings.Join(d.bodyLines(), "\n")
	if !strings.Contains(lines, hint) {
		t.Fatalf("export hint rewritten:\n%s", lines)
	}
	if !strings.Contains(lines, "running from ~/bin/pourover") {
		t.Fatalf("home path outside the hint not shortened:\n%s", lines)
	}
	if got := tildeHome(hint + " then " + home + "/x"); got != hint+" then ~/x" {
		t.Fatalf("tildeHome after hint = %q", got)
	}
}

// The drift strip points at the TUI opt-in when the review offers p, and
// not on the first apply, where p is not offered.
func TestFormatDriftLine_HeldBackHint(t *testing.T) {
	if got := formatDriftLine(0, 2, true); got != "drift: in sync · 2 removals held back (press Apply, then p to include them)" {
		t.Fatalf("drift = %q", got)
	}
	if got := formatDriftLine(1, 1, false); strings.Contains(got, "press Apply") || !strings.Contains(got, "first apply") {
		t.Fatalf("first-apply drift = %q", got)
	}
}
