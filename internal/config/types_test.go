package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestManifest_JSONTags(t *testing.T) {
	in := Manifest{
		Packages: Packages{
			Formulae: []string{"git", "fzf"},
			Casks:    []string{"raycast"},
		},
		Files: Files{
			Links: []FileLink{
				{Source: "config/nvim", Target: "~/.config/nvim"},
			},
		},
		Policy: Policy{UninstallMode: UninstallModeSafe},
		Backup: Backup{
			ICloud: ICloudBackup{Enabled: true, Path: "/custom/icloud"},
		},
	}

	data, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	var out Manifest
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	if len(out.Packages.Formulae) != 2 || out.Packages.Formulae[0] != "git" {
		t.Errorf("formulae: %#v", out.Packages.Formulae)
	}
	if out.Policy.UninstallMode != UninstallModeSafe {
		t.Errorf("uninstall_mode: %q", out.Policy.UninstallMode)
	}
	if !out.Backup.ICloud.Enabled || out.Backup.ICloud.Path != "/custom/icloud" {
		t.Errorf("icloud: %#v", out.Backup.ICloud)
	}
}

func TestManifest_JSONRoundTripsConfiguredFlags(t *testing.T) {
	in := Manifest{Packages: Packages{
		MasConfigured: true,
		AutoUpdate:    AutoUpdate{Configured: true, Enable: false},
	}}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out Manifest
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if !out.Packages.MasConfigured {
		t.Errorf("mas_configured lost: %s", data)
	}
	if !out.Packages.AutoUpdate.Configured || out.Packages.AutoUpdate.Enable {
		t.Errorf("auto_update lost: %#v (%s)", out.Packages.AutoUpdate, data)
	}

	// Unconfigured stays omitted, so older generation manifests read the same.
	data, err = json.Marshal(Manifest{})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(data); strings.Contains(s, "mas_configured") || strings.Contains(s, `"configured"`) {
		t.Errorf("unexpected configured keys: %s", s)
	}
}
