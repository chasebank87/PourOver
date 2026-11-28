package exec

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/plan"
)

type recordingDefaults struct {
	writes  [][]string
	killall []string
}

func (r *recordingDefaults) Defaults(ctx context.Context, args ...string) ([]byte, error) {
	r.writes = append(r.writes, append([]string{}, args...))
	return nil, nil
}

func (r *recordingDefaults) Killall(ctx context.Context, process string) error {
	r.killall = append(r.killall, process)
	return nil
}

func TestApplyDefaultsWrites(t *testing.T) {
	rec := &recordingDefaults{}
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionDefaultsWrite, Domain: config.DomainDock, Key: "autohide", Value: "true", Kind: "bool"},
		{Type: plan.ActionDefaultsWrite, Domain: config.DomainFinder, Key: "ShowPathbar", Value: "true", Kind: "bool"},
		{Type: plan.ActionFormulaInstall, Name: "git"},
	}}
	n, err := ApplyDefaultsWrites(context.Background(), rec, p, DefaultsApplyOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("n=%d", n)
	}
	if len(rec.writes) != 2 {
		t.Fatalf("writes=%v", rec.writes)
	}
	if got := strings.Join(rec.writes[0], " "); got != "write com.apple.dock autohide -bool true" {
		t.Fatalf("write0=%q", got)
	}
	joined := strings.Join(rec.killall, ",")
	if !strings.Contains(joined, "Dock") || !strings.Contains(joined, "Finder") {
		t.Fatalf("killall=%v", rec.killall)
	}
}

func TestDefaultsWriteArgs_StringExpand(t *testing.T) {
	args, err := defaultsWriteArgs(plan.Action{
		Domain: "com.apple.screencapture",
		Key:    "location",
		Value:  "~/Desktop",
		Kind:   "string",
	})
	if err != nil {
		t.Fatal(err)
	}
	if args[0] != "write" || args[3] != "-string" {
		t.Fatalf("args=%v", args)
	}
	if strings.HasPrefix(args[4], "~") {
		t.Fatalf("expected expanded home, got %q", args[4])
	}
}

func TestDefaultsWriteArgs_PersistentApps(t *testing.T) {
	args, err := defaultsWriteArgs(plan.Action{
		Domain: config.DomainDock,
		Key:    config.DockPersistentAppsKey,
		Value:  `["/Applications/Safari.app"]`,
		Kind:   "array",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != 4 || args[0] != "write" || args[1] != config.DomainDock || args[2] != config.DockPersistentAppsKey {
		t.Fatalf("args=%v", args)
	}
	if !strings.Contains(args[3], "<array>") || !strings.Contains(args[3], "/Applications/Safari.app") {
		t.Fatalf("plist=%q", args[3])
	}
}

func TestApplyDefaultsWrites_ScreencaptureKillall(t *testing.T) {
	rec := &recordingDefaults{}
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionDefaultsWrite, Domain: "com.apple.screencapture", Key: "type", Value: "png", Kind: "string"},
	}}
	if _, err := ApplyDefaultsWrites(context.Background(), rec, p, DefaultsApplyOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(rec.killall, ",")
	if !strings.Contains(joined, "SystemUIServer") {
		t.Fatalf("killall=%v", rec.killall)
	}
}

func TestApplyDefaultsWrites_UnsupportedKind(t *testing.T) {
	rec := &recordingDefaults{}
	_, err := ApplyDefaultsWrites(context.Background(), rec, plan.Plan{Actions: []plan.Action{{
		Type: plan.ActionDefaultsWrite, Domain: "x", Key: "y", Value: "z", Kind: "blob",
	}}}, DefaultsApplyOptions{}, nil)
	if err == nil || !strings.Contains(err.Error(), "unsupported kind") {
		t.Fatalf("err=%v", err)
	}
}

func TestApplyDefaultsWrites_SystemDomainUsesSudo(t *testing.T) {
	rec := &recordingDefaults{}
	var gotArgs []string
	authCalls := 0
	sudoCalls := 0
	origElev := elevatedDefaultsWrite
	elevatedDefaultsWrite = func(ctx context.Context, timeout time.Duration, args []string, beforeAuth func()) error {
		gotArgs = append([]string{}, args...)
		return nil
	}
	origSudo := ensureSudo
	ensureSudo = func(ctx context.Context, beforeAuth func()) error {
		sudoCalls++
		if beforeAuth != nil {
			beforeAuth()
		}
		return nil
	}
	t.Cleanup(func() {
		elevatedDefaultsWrite = origElev
		ensureSudo = origSudo
	})

	n, err := ApplyDefaultsWrites(context.Background(), rec, plan.Plan{Actions: []plan.Action{
		{
			Type:   plan.ActionDefaultsWrite,
			Domain: "/Library/Preferences/com.apple.loginwindow",
			Key:    "LoginwindowText",
			Value:  "hello",
			Kind:   "string",
		},
		{
			Type:   plan.ActionDefaultsWrite,
			Domain: "/Library/Preferences/com.apple.SoftwareUpdate",
			Key:    "AutomaticallyInstallMacOSUpdates",
			Value:  "true",
			Kind:   "bool",
		},
	}}, DefaultsApplyOptions{BeforeAuth: func() { authCalls++ }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("n=%d", n)
	}
	if len(rec.writes) != 0 {
		t.Fatalf("user defaults applier should not run for system domain; writes=%v", rec.writes)
	}
	if sudoCalls != 1 {
		t.Fatalf("EnsureSudo calls=%d, want 1 for batch", sudoCalls)
	}
	if authCalls != 1 {
		t.Fatalf("BeforeAuth calls=%d, want 1", authCalls)
	}
	_ = gotArgs
}

func TestApplyDefaultsWrites_SystemDomainElevatedError(t *testing.T) {
	origElev := elevatedDefaultsWrite
	elevatedDefaultsWrite = func(ctx context.Context, timeout time.Duration, args []string, beforeAuth func()) error {
		return fmt.Errorf("sudo denied")
	}
	origSudo := ensureSudo
	ensureSudo = func(ctx context.Context, beforeAuth func()) error { return nil }
	t.Cleanup(func() {
		elevatedDefaultsWrite = origElev
		ensureSudo = origSudo
	})

	_, err := ApplyDefaultsWrites(context.Background(), &recordingDefaults{}, plan.Plan{Actions: []plan.Action{{
		Type:   plan.ActionDefaultsWrite,
		Domain: "/Library/Preferences/com.apple.loginwindow",
		Key:    "GuestEnabled",
		Value:  "false",
		Kind:   "bool",
	}}}, DefaultsApplyOptions{}, nil)
	if err == nil || !strings.Contains(err.Error(), "writing system preference") || !strings.Contains(err.Error(), "sudo denied") {
		t.Fatalf("err=%v", err)
	}
}

type failingDefaults struct {
	recordingDefaults
	failKey string
}

func (f *failingDefaults) Defaults(ctx context.Context, args ...string) ([]byte, error) {
	if len(args) > 2 && args[2] == f.failKey {
		return nil, fmt.Errorf("defaults write %s: boom", f.failKey)
	}
	return f.recordingDefaults.Defaults(ctx, args...)
}

func TestApplyDefaultsWrites_ContinuesPastFailureAndKillsWrittenDomains(t *testing.T) {
	rec := &failingDefaults{failKey: "autohide"}
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionDefaultsWrite, Domain: config.DomainDock, Key: "autohide", Value: "true", Kind: "bool"},
		{Type: plan.ActionDefaultsWrite, Domain: config.DomainFinder, Key: "ShowPathbar", Value: "true", Kind: "bool"},
	}}
	var failed []string
	progress := func(line string) {
		if strings.HasPrefix(line, "failed:") {
			failed = append(failed, line)
		}
	}
	n, err := ApplyDefaultsWrites(context.Background(), rec, p, DefaultsApplyOptions{}, progress)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v, want the failed write", err)
	}
	if n != 1 || len(rec.writes) != 1 {
		t.Fatalf("n=%d writes=%v, want the Finder write to still run", n, rec.writes)
	}
	if len(failed) != 1 {
		t.Fatalf("failed lines = %v, want 1", failed)
	}
	if strings.Join(rec.killall, ",") != "Finder" {
		t.Fatalf("killall = %v, want Finder only", rec.killall)
	}
}

func TestApplyDefaultsWrites_SudoFailureSkipsSystemOnly(t *testing.T) {
	orig := ensureSudo
	ensureSudo = func(ctx context.Context, beforeAuth func()) error { return fmt.Errorf("sudo denied") }
	t.Cleanup(func() { ensureSudo = orig })
	origElev := elevatedDefaultsWrite
	elevated := 0
	elevatedDefaultsWrite = func(ctx context.Context, timeout time.Duration, args []string, beforeAuth func()) error {
		elevated++
		return nil
	}
	t.Cleanup(func() { elevatedDefaultsWrite = origElev })

	rec := &recordingDefaults{}
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionDefaultsWrite, Domain: "/Library/Preferences/com.apple.loginwindow", Key: "a", Value: "true", Kind: "bool"},
		{Type: plan.ActionDefaultsWrite, Domain: "/Library/Preferences/com.apple.loginwindow", Key: "b", Value: "true", Kind: "bool"},
		{Type: plan.ActionDefaultsWrite, Domain: config.DomainDock, Key: "autohide", Value: "true", Kind: "bool"},
	}}
	failures := 0
	n, err := ApplyDefaultsWrites(context.Background(), rec, p, DefaultsApplyOptions{}, func(line string) {
		if strings.HasPrefix(line, "failed:") {
			failures++
		}
	})
	if err == nil || !strings.Contains(err.Error(), "sudo denied") {
		t.Fatalf("err = %v", err)
	}
	if n != 1 || elevated != 0 || failures != 1 {
		t.Fatalf("n=%d elevated=%d failures=%d, want 1/0/1", n, elevated, failures)
	}
}

func TestApplyDefaultsWrites_StopsWhenCancelled(t *testing.T) {
	rec := &recordingDefaults{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := plan.Plan{Actions: []plan.Action{
		{Type: plan.ActionDefaultsWrite, Domain: config.DomainDock, Key: "autohide", Value: "true", Kind: "bool"},
	}}
	n, err := ApplyDefaultsWrites(ctx, rec, p, DefaultsApplyOptions{}, nil)
	if n != 0 || len(rec.writes) != 0 || err == nil {
		t.Fatalf("n=%d writes=%v err=%v, want nothing written and ctx error", n, rec.writes, err)
	}
}
