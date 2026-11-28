package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pourover.lua")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func warningPaths(ws []Warning) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = w.Path
	}
	return out
}

func TestLoad_UnknownKeysAreWarnings(t *testing.T) {
	path := writeConfig(t, `return {
  packagess = {},
  policy = { uninstal_mode = "strict", files_mode = "safe" },
  packages = {
    formulae = { "git", extra = true },
    taps = { "a/b", { name = "c/d", trustd = false } },
    mas = { Xcode = 497799835 },
    auto_update = { enable = true, intervall = "12h" },
  },
  files = {
    links = { { source = "a", target = "~/a", targte = "x" } },
  },
  backup = { git = { enabled = false, autopush = true } },
  macos = {
    defaults = { custom = { ["com.example"] = { anything = 1 } } },
    security = { pam = { sudo_local = { touchid_auth = true } } },
  },
}
`)
	res, err := Load(path, LoadOptions{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := map[string]string{
		"backup.git.autopush":                        "auto_push",
		"files.links[1].targte":                      "target",
		"macos.security.pam.sudo_local.touchid_auth": "touch_id_auth",
		"packages.auto_update.intervall":             "interval",
		"packages.formulae.extra":                    "",
		"packages.taps[2].trustd":                    "trusted",
		"packagess":                                  "packages",
		"policy.uninstal_mode":                       "uninstall_mode",
	}
	if len(res.Warnings) != len(want) {
		t.Fatalf("warnings = %v, want paths %v", warningPaths(res.Warnings), want)
	}
	for _, w := range res.Warnings {
		sug, ok := want[w.Path]
		if !ok {
			t.Errorf("unexpected warning %s", w)
			continue
		}
		if w.Suggestion != sug {
			t.Errorf("%s: suggestion = %q, want %q", w.Path, w.Suggestion, sug)
		}
	}
	// Policy typo is ignored by the decoder, so the default stays.
	if res.Manifest.Policy.UninstallMode != UninstallModeSafe {
		t.Errorf("uninstall_mode = %q", res.Manifest.Policy.UninstallMode)
	}
	if got := res.Warnings[len(res.Warnings)-1].String(); got != `policy.uninstal_mode: unknown key (did you mean "uninstall_mode"?)` {
		t.Errorf("String() = %q", got)
	}
}

func TestLoad_StrictFailsOnUnknownKeys(t *testing.T) {
	path := writeConfig(t, `return { policy = { uninstal_mode = "safe" } }`)
	res, err := Load(path, LoadOptions{Strict: true})
	var uk *UnknownKeysError
	if !errors.As(err, &uk) {
		t.Fatalf("err = %v, want *UnknownKeysError", err)
	}
	if len(uk.Warnings) != 1 || len(res.Warnings) != 1 {
		t.Fatalf("warnings = %v / %v", uk.Warnings, res.Warnings)
	}
	if !strings.Contains(err.Error(), "policy.uninstal_mode") {
		t.Errorf("error = %v", err)
	}

	// LoadManifest stays lenient.
	if _, err := LoadManifest(path); err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
}

func TestLoad_CleanConfigHasNoWarnings(t *testing.T) {
	for _, name := range []string{"pourover.lua", "files_managed_unlink.lua"} {
		path := filepath.Join("..", "..", "test", "fixtures", "config", "valid", name)
		res, err := Load(path, LoadOptions{Strict: true})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(res.Warnings) != 0 {
			t.Errorf("%s: warnings %v", name, res.Warnings)
		}
	}
}

func TestLoad_WarningsSurviveDecodeErrors(t *testing.T) {
	path := writeConfig(t, `return { polcy = {}, packages = { formulae = "git" } }`)
	res, err := Load(path, LoadOptions{})
	if err == nil {
		t.Fatal("expected decode error")
	}
	if len(res.Warnings) != 1 || res.Warnings[0].Path != "polcy" || res.Warnings[0].Suggestion != "policy" {
		t.Fatalf("warnings = %v", res.Warnings)
	}
}

func TestMacOSUnknownSectionSuggests(t *testing.T) {
	path := writeConfig(t, `return { macos = { defaults = { dok = { autohide = true } } } }`)
	_, err := Load(path, LoadOptions{})
	if err == nil || !strings.Contains(err.Error(), `did you mean "dock"?`) {
		t.Fatalf("err = %v", err)
	}
}

func TestSuggestKey(t *testing.T) {
	cands := []string{"packages", "files", "policy", "backup", "macos"}
	cases := map[string]string{
		"pakages": "packages",
		"Policy":  "policy",
		"mcos":    "macos",
		"zzz":     "",
		"filez":   "files",
		"bkp":     "",
	}
	for in, want := range cases {
		if got := suggestKey(in, cands); got != want {
			t.Errorf("suggestKey(%q) = %q, want %q", in, got, want)
		}
	}
}
