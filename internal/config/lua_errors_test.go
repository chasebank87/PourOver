package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad_SyntaxErrorIsOneCleanLine(t *testing.T) {
	path := writeConfig(t, "return {\n  policy = { uninstall_mode = \"safe\" \n  x = 1,\n}\n")
	_, err := Load(path, LoadOptions{})
	if err == nil {
		t.Fatal("expected error")
	}
	var le *LuaError
	if !errors.As(err, &le) {
		t.Fatalf("err %T, want *LuaError", err)
	}
	if got, want := err.Error(), "pourover.lua:3: syntax error near 'x' (column 3)"; got != want {
		t.Errorf("err = %q, want %q", got, want)
	}
}

func TestLoad_RuntimeErrorDropsTraceback(t *testing.T) {
	path := writeConfig(t, "local x = nil\nreturn { a = x.y }\n")
	_, err := Load(path, LoadOptions{})
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, "pourover.lua:2: attempt to index") {
		t.Errorf("err = %q", msg)
	}
	if strings.Contains(msg, "traceback") || strings.Contains(msg, "\n") || strings.Contains(msg, filepath.Dir(path)) {
		t.Errorf("err not cleaned: %q", msg)
	}
}

func TestLoad_ModuleSyntaxErrorAndEOF(t *testing.T) {
	path := writeConfig(t, "local m = require(\"mod\")\nreturn {}\n")
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "mod.lua"), []byte("return { = }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path, LoadOptions{})
	if err == nil || err.Error() != "pourover.lua:1: mod.lua:1: syntax error near '=' (column 10)" {
		t.Errorf("err = %v", err)
	}

	eof := writeConfig(t, "return {\n")
	_, err = Load(eof, LoadOptions{})
	if err == nil || err.Error() != "pourover.lua: syntax error at end of file" {
		t.Errorf("eof err = %v", err)
	}
}

func TestLoad_DebugEnvKeepsRawError(t *testing.T) {
	t.Setenv(DebugEnv, "1")
	path := writeConfig(t, "error(\"boom\")\n")
	_, err := Load(path, LoadOptions{})
	if err == nil || !strings.Contains(err.Error(), "stack traceback") || !strings.Contains(err.Error(), path) {
		t.Errorf("err = %v", err)
	}
}
