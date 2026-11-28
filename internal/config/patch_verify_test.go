package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTempConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pourover.lua")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func loadPatched(t *testing.T, out string) Manifest {
	t.Helper()
	m, err := LoadManifest(writeTempConfig(t, out))
	if err != nil {
		t.Fatalf("load: %v\n%s", err, out)
	}
	return m
}

func TestPatchICloud_InsertAfterFieldWithoutTrailingComma(t *testing.T) {
	src := `return {
  backup = { icloud = { enabled = false } }
}
`
	out, err := PatchICloud(src, true, "/tmp/icloud", true)
	if err != nil {
		t.Fatal(err)
	}
	m := loadPatched(t, out)
	if !m.Backup.ICloud.Enabled || m.Backup.ICloud.Path != "/tmp/icloud" {
		t.Fatalf("icloud = %+v\n%s", m.Backup.ICloud, out)
	}
}

func TestPatchGit_InsertIntoRootWithoutTrailingComma(t *testing.T) {
	src := `return {
  policy = { uninstall_mode = "safe" } -- last field, no comma
}
`
	out, err := PatchGit(src, GitBackup{Enabled: true, AutoPush: false, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `policy = { uninstall_mode = "safe" }, -- last field, no comma`) {
		t.Fatalf("separator not added after the last field:\n%s", out)
	}
	m := loadPatched(t, out)
	if !m.Backup.Git.Enabled || m.Backup.Git.AutoPush || m.Policy.UninstallMode != UninstallModeSafe {
		t.Fatalf("manifest = %+v\n%s", m, out)
	}
}

func TestPatchFilesLinks_InsertIntoRootWithoutTrailingSeparator(t *testing.T) {
	src := `return {
  policy = { uninstall_mode = "safe" }; backup = { icloud = { enabled = false } }
}
`
	out, err := PatchFilesLinks(src, []FileLink{{Source: "config/nvim", Target: "~/.config/nvim"}})
	if err != nil {
		t.Fatal(err)
	}
	m := loadPatched(t, out)
	if len(m.Files.Links) != 1 || m.Files.Links[0].Target != "~/.config/nvim" {
		t.Fatalf("links = %+v\n%s", m.Files.Links, out)
	}
}

func TestPatchInsert_AfterTrailingSemicolonAddsNoComma(t *testing.T) {
	src := "return {\n  policy = { uninstall_mode = \"safe\" };\n}\n"
	out, err := PatchGit(src, GitBackup{Enabled: true, AutoPush: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, ";,") {
		t.Fatalf("extra separator:\n%s", out)
	}
	loadPatched(t, out)
}

func TestFindReturnTable_SkipsReturnInsideHelperFunction(t *testing.T) {
	src := `local function defaults()
  return {
    backup = { icloud = { enabled = true } },
  }
end

local function pick(x)
  if x then
    for i = 1, 2 do
      while false do end
    end
    return { 0xbeef }
  end
  repeat local y = 1 until true
  return nil
end

local d = defaults()

return {
  policy = { uninstall_mode = "safe" },
  backup = { icloud = { enabled = d.backup.icloud.enabled } },
}
`
	out, err := PatchICloud(src, false, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "  return {\n    backup = { icloud = { enabled = true } },\n  }\nend") {
		t.Fatalf("helper function's table was patched:\n%s", out)
	}
	m := loadPatched(t, out)
	if m.Backup.ICloud.Enabled {
		t.Fatalf("icloud still enabled:\n%s", out)
	}

	path := writeTempConfig(t, src)
	if err := PatchICloudFile(path, false, "", false); err != nil {
		t.Fatal(err)
	}
	m, err = LoadManifest(path)
	if err != nil || m.Backup.ICloud.Enabled {
		t.Fatalf("PatchICloudFile: enabled=%v err=%v", m.Backup.ICloud.Enabled, err)
	}
}

func TestPatchICloudFile_RefusesWhenSettingDoesNotTakeEffect(t *testing.T) {
	body := `local cfg = {
  backup = { icloud = { enabled = true } },
}
cfg.backup.icloud.enabled = true
return cfg
`
	path := writeTempConfig(t, body)
	err := PatchICloudFile(path, false, "", false)
	if err == nil || !strings.Contains(err.Error(), "did not take effect") {
		t.Fatalf("err = %v, want did-not-take-effect refusal", err)
	}
	got, rerr := os.ReadFile(path)
	if rerr != nil || string(got) != body {
		t.Fatalf("config changed despite refusal:\n%s", got)
	}
}

func TestPatchGitFile_RefusesWhenSettingDoesNotTakeEffect(t *testing.T) {
	body := `local cfg = { backup = { git = { enabled = false } } }
cfg.backup.git.enabled = false
return cfg
`
	path := writeTempConfig(t, body)
	err := PatchGitFile(path, GitBackup{Enabled: true, AutoPush: true})
	if err == nil || !strings.Contains(err.Error(), "did not take effect") {
		t.Fatalf("err = %v, want did-not-take-effect refusal", err)
	}
	if got, _ := os.ReadFile(path); string(got) != body {
		t.Fatalf("config changed despite refusal:\n%s", got)
	}
}

func TestPatchFilesLinksFile_RefusesWhenLinkMissingAfterPatch(t *testing.T) {
	body := `local cfg = { files = { links = {} } }
cfg.files.links = { { source = "config/old", target = "~/.old" } }
return cfg
`
	path := writeTempConfig(t, body)
	err := PatchFilesLinksFile(path, []FileLink{{Source: "config/nvim", Target: "~/.config/nvim"}})
	if err == nil || !strings.Contains(err.Error(), "did not take effect") {
		t.Fatalf("err = %v, want did-not-take-effect refusal", err)
	}
	if got, _ := os.ReadFile(path); string(got) != body {
		t.Fatalf("config changed despite refusal:\n%s", got)
	}
}

func TestPatchFilesLinksFile_VerifiesNewLink(t *testing.T) {
	path := writeTempConfig(t, "return {\n  files = { links = {} }\n}\n")
	want := []FileLink{{Source: "config/nvim", Target: "~/.config/nvim"}}
	if err := PatchFilesLinksFile(path, want); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyLinks(m.Files.Links, want); err != nil {
		t.Fatal(err)
	}
}
