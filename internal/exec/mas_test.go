package exec

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/plan"
)

type recordingMasRunner struct {
	calls       []string
	failIDs     map[string]bool
	failGet     map[string]bool
	noGet       bool
	failUnins   map[string]bool
	failUpgrade map[string]bool
}

func (r *recordingMasRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	key := strings.Join(args, " ")
	r.calls = append(r.calls, key)
	if len(args) == 2 && args[0] == "install" && r.failIDs[args[1]] {
		return nil, fmt.Errorf("Error: This redownload is not available for this Apple Account")
	}
	if len(args) == 2 && args[0] == "get" && r.failGet[args[1]] {
		return nil, fmt.Errorf("mas get failed")
	}
	if len(args) == 2 && args[0] == "get" && r.noGet {
		return nil, fmt.Errorf("error: Unknown command 'get'")
	}
	if len(args) == 2 && args[0] == "uninstall" && r.failUnins[args[1]] {
		return nil, fmt.Errorf("mas uninstall failed")
	}
	if len(args) == 2 && args[0] == "upgrade" && r.failUpgrade[args[1]] {
		return nil, fmt.Errorf("mas upgrade failed")
	}
	return nil, nil
}

func TestInstallMas_RunsMasInstall(t *testing.T) {
	runner := &recordingMasRunner{}
	if err := InstallMas(context.Background(), runner, "497799835"); err != nil {
		t.Fatalf("InstallMas: %v", err)
	}
	if got := strings.Join(runner.calls, ","); got != "install 497799835" {
		t.Fatalf("calls = %q, want install 497799835", got)
	}
}

func TestInstallMas_SkipsGetWhenInstallSucceeds(t *testing.T) {
	runner := &recordingMasRunner{}
	if err := InstallMas(context.Background(), runner, "1518423503"); err != nil {
		t.Fatalf("InstallMas: %v", err)
	}
	if got := strings.Join(runner.calls, ","); got != "install 1518423503" {
		t.Fatalf("calls = %q, want only install", got)
	}
}

func TestInstallMas_FallsBackToGet(t *testing.T) {
	runner := &recordingMasRunner{failIDs: map[string]bool{"1518423503": true}}
	if err := InstallMas(context.Background(), runner, "1518423503"); err != nil {
		t.Fatalf("InstallMas: %v", err)
	}
	if got := strings.Join(runner.calls, ","); got != "install 1518423503,get 1518423503" {
		t.Fatalf("calls = %q", got)
	}
}

func TestInstallMas_BothFail_SignInGuidance(t *testing.T) {
	runner := &recordingMasRunner{
		failIDs: map[string]bool{"1518423503": true},
		failGet: map[string]bool{"1518423503": true},
	}
	err := InstallMas(context.Background(), runner, "1518423503")
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "App Store") || !strings.Contains(msg, "sign") {
		t.Fatalf("error = %q, want App Store sign-in guidance", msg)
	}
	if !strings.Contains(msg, "1518423503") {
		t.Fatalf("error = %q, want app id", msg)
	}
}

func TestInstallMas_GetUnknown_KeepsInstallError(t *testing.T) {
	runner := &recordingMasRunner{
		failIDs: map[string]bool{"1": true},
		noGet:   true,
	}
	err := InstallMas(context.Background(), runner, "1")
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "redownload") && !strings.Contains(msg, "install") {
		t.Fatalf("error = %q, want original install failure", err)
	}
	if !strings.Contains(msg, "App Store") && !strings.Contains(msg, "redownload") {
		t.Fatalf("error = %q, want install failure or App Store guidance", msg)
	}
	if strings.HasPrefix(msg, "mas get") || (strings.Contains(msg, "Unknown command") && !strings.Contains(msg, "redownload")) {
		t.Fatalf("error = %q, want install error as primary story, not unknown get", msg)
	}
}

func TestRemoveMas_RunsMasUninstall(t *testing.T) {
	runner := &recordingMasRunner{}
	if err := RemoveMas(context.Background(), runner, "310633997"); err != nil {
		t.Fatalf("RemoveMas: %v", err)
	}
	if got := strings.Join(runner.calls, ","); got != "uninstall 310633997" {
		t.Fatalf("calls = %q, want uninstall 310633997", got)
	}
}

func TestApplyMasInstalls_OnlyMas(t *testing.T) {
	runner := &recordingMasRunner{}
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionFormulaInstall, Name: "fzf"},
		{Type: plan.ActionMasInstall, Name: "Xcode", Value: "497799835"},
		{Type: plan.ActionCaskInstall, Name: "raycast"},
		{Type: plan.ActionMasInstall, Name: "Keynote", Value: "409183694"},
	}}

	n, err := ApplyMasInstalls(context.Background(), runner, p, nil)
	if err != nil {
		t.Fatalf("ApplyMasInstalls: %v", err)
	}
	if n != 2 {
		t.Fatalf("count = %d, want 2", n)
	}
	if got := strings.Join(runner.calls, ","); got != "install 497799835,install 409183694" {
		t.Fatalf("calls = %q", got)
	}
}

func TestApplyMasInstalls_ContinuesAfterFailure(t *testing.T) {
	runner := &recordingMasRunner{
		failIDs: map[string]bool{"1": true},
		failGet: map[string]bool{"1": true},
	}
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionMasInstall, Name: "Bad", Value: "1"},
		{Type: plan.ActionMasInstall, Name: "Good", Value: "2"},
	}}

	n, err := ApplyMasInstalls(context.Background(), runner, p, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if n != 1 {
		t.Fatalf("count = %d, want 1", n)
	}
	if got := strings.Join(runner.calls, ","); got != "install 1,get 1,install 2" {
		t.Fatalf("calls = %q", got)
	}
}

// execStyleMasRunner fails like discovery.ExecMasRunner: errors already start
// with "mas <args>: ".
type execStyleMasRunner struct{ noGet bool }

func (r execStyleMasRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	cmd := "mas " + strings.Join(args, " ")
	if args[0] == "get" && r.noGet {
		return nil, fmt.Errorf("%s: exit status 1: error: Unknown command 'get'", cmd)
	}
	return nil, fmt.Errorf("%s: exit status 1: boom-%s", cmd, args[0])
}

func TestInstallMas_CommandPrefixAppearsOnce(t *testing.T) {
	err := InstallMas(context.Background(), execStyleMasRunner{}, "42")
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, "mas get 42: exit status 1: boom-get (after mas install 42 failed: exit status 1: boom-install); sign in") {
		t.Fatalf("error = %q", msg)
	}
	if n := strings.Count(msg, "mas get 42"); n != 1 {
		t.Fatalf("error names mas get %d times: %q", n, msg)
	}
	if n := strings.Count(msg, "mas install 42"); n != 1 {
		t.Fatalf("error names mas install %d times: %q", n, msg)
	}

	err = InstallMas(context.Background(), execStyleMasRunner{noGet: true}, "42")
	if err == nil {
		t.Fatal("expected error")
	}
	msg = err.Error()
	if !strings.HasPrefix(msg, "mas install 42: exit status 1: boom-install; sign in") || strings.Count(msg, "mas install 42") != 1 {
		t.Fatalf("unknown-get error = %q", msg)
	}

	// Bare runner errors still get the command prefix.
	err = InstallMas(context.Background(), &recordingMasRunner{failIDs: map[string]bool{"7": true}, failGet: map[string]bool{"7": true}}, "7")
	if err == nil || !strings.HasPrefix(err.Error(), "mas get 7: mas get failed (after mas install 7 failed: ") {
		t.Fatalf("bare error = %v", err)
	}
}
