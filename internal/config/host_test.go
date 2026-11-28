package config

import (
	"strings"
	"testing"
)

func TestLoad_HostFactsExposedToLua(t *testing.T) {
	path := writeConfig(t, `
local h = pourover.host
local casks = { "raycast" }
if h.short_hostname == "work-mbp" then
  table.insert(casks, "slack")
end
return {
  packages = {
    casks = casks,
    formulae = { h.hostname, h.arch, h.macos_version, h.user, require("pourover").host.short_hostname },
  },
}
`)
	host := &HostFacts{Hostname: "work-mbp.local", Arch: "arm64", MacOSVersion: "15.1", User: "me"}
	res, err := Load(path, LoadOptions{Host: host})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := strings.Join(res.Manifest.Packages.Casks, ","); got != "raycast,slack" {
		t.Errorf("casks = %s", got)
	}
	if got := strings.Join(res.Manifest.Packages.Formulae, ","); got != "work-mbp.local,arm64,15.1,me,work-mbp" {
		t.Errorf("formulae = %s", got)
	}

	host.Hostname = "home.local"
	res, err = Load(path, LoadOptions{Host: host})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := strings.Join(res.Manifest.Packages.Casks, ","); got != "raycast" {
		t.Errorf("casks on other host = %s", got)
	}
}

func TestLoad_HostFactsReadOnly(t *testing.T) {
	for _, src := range []string{
		`pourover.host.user = "x"; return {}`,
		`pourover.host = {}; return {}`,
		`pourover.host.new_field = 1; return {}`,
	} {
		path := writeConfig(t, src)
		_, err := Load(path, LoadOptions{Host: &HostFacts{User: "me"}})
		if err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Errorf("%s: err = %v, want read-only error", src, err)
		}
	}
}

func TestDetectHostFacts(t *testing.T) {
	h := DetectHostFacts()
	if h.Arch == "" {
		t.Error("arch empty")
	}
	if h.Hostname != "" && strings.Contains(h.ShortHostname, ".") {
		t.Errorf("short hostname %q contains a dot", h.ShortHostname)
	}
}

func TestShortHostname(t *testing.T) {
	cases := map[string]string{"work-mbp.local": "work-mbp", "plain": "plain", "": "", "a.b.c": "a"}
	for in, want := range cases {
		if got := shortHostname(in); got != want {
			t.Errorf("shortHostname(%q) = %q", in, got)
		}
	}
}
