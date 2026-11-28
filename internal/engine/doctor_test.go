package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctor_DoesNotCreateStateDir(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "pourover.lua")
	if err := os.WriteFile(configPath, []byte(`return { packages = { formulae = {} } }`), 0o644); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "state")
	report, err := Doctor(DoctorInputs{ConfigPath: configPath, StateDir: stateDir, BrewOK: true, PouroverOK: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
		t.Fatalf("doctor created the state dir (stat err = %v)", err)
	}
	var state *DoctorCheck
	for i := range report.Checks {
		if report.Checks[i].Name == "state" {
			state = &report.Checks[i]
		}
	}
	if state == nil || !state.OK || !state.Warn || !strings.Contains(state.Detail, "does not exist yet") {
		t.Fatalf("state check = %+v, want a warning (fresh machine) that still offers the fix", state)
	}
}

func TestDoctor_UsesOwnParseAndReportsUnknownKeys(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "pourover.lua")
	if err := os.WriteFile(configPath, []byte(`return { packages = { formulae = { "git" } }, policy = { uninstal_mode = "safe" } }`), 0o644); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "state")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// No Manifest passed: doctor parses the config itself, once.
	report, err := Doctor(DoctorInputs{ConfigPath: configPath, StateDir: stateDir, BrewOK: true, PouroverOK: true})
	if err != nil {
		t.Fatal(err)
	}
	if !report.OK() {
		t.Fatalf("report not OK: %+v", report.Checks)
	}
	found := false
	for _, c := range report.Checks {
		if c.Name == "config-keys" {
			found = true
			if !c.Warn || !strings.Contains(c.Detail, "uninstal_mode") {
				t.Fatalf("config-keys = %+v", c)
			}
		}
		if c.Name == "packages" && !strings.Contains(c.Detail, "1 brew package") {
			t.Fatalf("packages = %+v", c)
		}
	}
	if !found {
		t.Fatalf("no config-keys warning in %+v", report.Checks)
	}
}

func TestDoctor_PouroverNotOnPathIsWarning(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(binDir, "pourover")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := doctorExecutable
	doctorExecutable = func() (string, error) { return exe, nil }
	t.Cleanup(func() { doctorExecutable = orig })

	configPath := filepath.Join(root, "pourover.lua")
	if err := os.WriteFile(configPath, []byte(`return { packages = { formulae = {} } }`), 0o644); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "state")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	report, err := Doctor(DoctorInputs{
		ConfigPath:  configPath,
		StateDir:    stateDir,
		BrewOK:      true,
		PouroverErr: "pourover not found on PATH",
	})
	if err != nil {
		t.Fatal(err)
	}
	var c *DoctorCheck
	for i := range report.Checks {
		if report.Checks[i].Name == "pourover" {
			c = &report.Checks[i]
		}
	}
	if c == nil || !c.OK || !c.Warn {
		t.Fatalf("pourover check = %+v, want OK warning", c)
	}
	resolvedDir, _ := filepath.EvalSymlinks(binDir)
	if !strings.Contains(c.Detail, "not found on PATH") || !strings.Contains(c.Detail, resolvedDir) || !strings.Contains(c.Detail, "PATH") {
		t.Fatalf("detail = %q, want PATH hint with %s", c.Detail, resolvedDir)
	}
	if !report.OK() {
		t.Fatalf("report.OK() = false; a missing PATH entry must not fail doctor: %+v", report.Checks)
	}
}
