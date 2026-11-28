package commands

import (
	"bytes"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/engine"
)

// Every $HOME path in a doctor detail is shown with ~ (not only the config
// and state paths), except inside the pasteable export PATH="..." hint.
func TestDoctorLine_TildesAllHomePathsButPathHint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hint := `export PATH="` + home + `/go/bin:$PATH"`
	got := doctorLine(engine.DoctorCheck{
		Name: "pourover", OK: true, Warn: true,
		Detail: "pourover not found on PATH; running from " + home + "/go/bin/pourover; add its directory to PATH: " + hint,
	})
	want := "[WARN] pourover: pourover not found on PATH; running from ~/go/bin/pourover; add its directory to PATH: " + hint
	if got != want {
		t.Fatalf("doctorLine =\n%q\nwant\n%q", got, want)
	}

	got = doctorLine(engine.DoctorCheck{Name: "icloud", OK: false, Detail: "icloud path parent: stat " + home + "/Library/Mobile Documents: permission denied"})
	want = "[FAIL] icloud: icloud path parent: stat ~/Library/Mobile Documents: permission denied"
	if got != want {
		t.Fatalf("doctorLine icloud =\n%q\nwant\n%q", got, want)
	}
}

// The generations list legend spells out what each marker means.
func TestPrintGenerations_LegendText(t *testing.T) {
	var out bytes.Buffer
	gens := []engine.GenerationInfo{{ID: "g1", CreatedAt: "t1", Current: true, Activated: true}, {ID: "g0", CreatedAt: "t0"}}
	if err := printGenerations(&out, gens, false); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), "\n(* = current, - = never applied)\n") {
		t.Fatalf("generations text = %q", out.String())
	}
}
