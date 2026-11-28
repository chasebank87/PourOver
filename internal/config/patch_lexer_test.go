package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPatchICloud_SkipsCommentsAndLongStrings(t *testing.T) {
	src := `-- My team's config: don't edit the { below by hand
--[[
return {
  backup = { icloud = { enabled = true } },
}
]]
local note = [[ a } brace and a 'quote ]]
local other = [==[ ]] still } inside ]==]
return {
  -- it's a comment with an apostrophe and a brace }
  policy = { uninstall_mode = "safe" }, -- trailing, with comma {
  backup = {
    --[[ block { comment ]] icloud = {
      enabled = false, -- don't touch this comment
    },
  },
}
`
	out, err := PatchICloud(src, true, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "enabled = true, -- don't touch this comment") {
		t.Fatalf("enabled not replaced in place:\n%s", out)
	}
	// The commented-out return table must be left alone.
	if !strings.Contains(out, "--[[\nreturn {\n  backup = { icloud = { enabled = true } },\n}\n]]") {
		t.Fatalf("commented block changed:\n%s", out)
	}
	path := filepath.Join(t.TempDir(), "pourover.lua")
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest(path)
	if err != nil {
		t.Fatalf("load: %v\n%s", err, out)
	}
	if !m.Backup.ICloud.Enabled {
		t.Fatalf("icloud not enabled:\n%s", out)
	}
}

func TestPatchGit_InsertsIntoRealReturnNotCommentedOne(t *testing.T) {
	src := `-- return { backup = {} }
local s = "return {"
return {
  policy = { uninstall_mode = "safe" },
}
`
	out, err := PatchGit(src, GitBackup{Enabled: true, Remote: "git@example.com:x.git", AutoPush: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "-- return { backup = {} }\nlocal s = \"return {\"\nreturn {") {
		t.Fatalf("prefix changed:\n%s", out)
	}
	path := filepath.Join(t.TempDir(), "pourover.lua")
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest(path)
	if err != nil {
		t.Fatalf("load: %v\n%s", err, out)
	}
	if !m.Backup.Git.Enabled || m.Backup.Git.Branch != "main" {
		t.Fatalf("git = %#v\n%s", m.Backup.Git, out)
	}
}

func TestFindReturnTable_WordBoundary(t *testing.T) {
	src := "local myreturn = { a = 1 }\nreturn { b = 2 }\n"
	start, end, err := findReturnTable(src)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(src[start:end]); got != "b = 2" {
		t.Fatalf("body = %q", got)
	}
}

func TestMatchingBrace_SkipsNonCode(t *testing.T) {
	src := `{ a = "}", b = '}', c = [[}]], d = [=[ ]] } ]=], -- }
  --[==[ } ]==] e = { } }`
	end, ok := matchingBrace(src, 0)
	if !ok || end != len(src)-1 {
		t.Fatalf("matchingBrace = %d, %v (len %d)", end, ok, len(src))
	}
}

func TestPatchFile_InvalidResultLeavesOriginal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pourover.lua")
	// Already semantically invalid: the patched result cannot validate.
	body := "return {\n  policy = { uninstall_mode = \"bogus\" },\n}\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, patch := range map[string]func() error{
		"icloud": func() error { return PatchICloudFile(path, true, "", false) },
		"git":    func() error { return PatchGitFile(path, GitBackup{Enabled: true, AutoPush: true}) },
		"links":  func() error { return PatchFilesLinksFile(path, []FileLink{{Source: "a", Target: "~/a"}}) },
	} {
		err := patch()
		if err == nil || !strings.Contains(err.Error(), "unchanged") {
			t.Fatalf("%s: err = %v", name, err)
		}
		got, rerr := os.ReadFile(path)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if string(got) != body {
			t.Fatalf("%s: original modified:\n%s", name, got)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("leftover files: %v", entries)
	}
}

func TestPatchFile_AtomicKeepsModeAndSymlink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.lua")
	body := "return {\n  backup = { icloud = { enabled = false } },\n}\n"
	if err := os.WriteFile(real, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "pourover.lua")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := PatchICloudFile(link, true, "", false); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink replaced by a regular file")
	}
	rfi, err := os.Stat(real)
	if err != nil {
		t.Fatal(err)
	}
	if rfi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", rfi.Mode().Perm())
	}
	m, err := LoadManifest(link)
	if err != nil || !m.Backup.ICloud.Enabled {
		t.Fatalf("m = %#v, err = %v", m.Backup, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("leftover files: %v", entries)
	}
}
