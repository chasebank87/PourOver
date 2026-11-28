package commands

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/configgit"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/spf13/cobra"
)

func TestConfigICloudEnableDisable(t *testing.T) {
	root := t.TempDir()
	cfgDir := filepath.Join(root, ".pourover")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(cfgDir, "pourover.lua")
	body := `return {
  policy = { uninstall_mode = "safe" },
  backup = { icloud = { enabled = false } },
}
`
	if err := os.WriteFile(configPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	rootCmd := &cobra.Command{Use: "pourover"}
	rootCmd.PersistentFlags().String("config", "", "")
	_ = rootCmd.PersistentFlags().Set("config", configPath)
	rootCmd.AddCommand(NewConfigCmd())

	rootCmd.SetArgs([]string{"config", "icloud", "enable"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	m, err := config.LoadManifest(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Backup.ICloud.Enabled {
		t.Fatal("expected icloud enabled")
	}

	rootCmd.SetArgs([]string{"config", "icloud", "disable"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	m, err = config.LoadManifest(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if m.Backup.ICloud.Enabled {
		t.Fatal("expected icloud disabled")
	}
}

func TestConfigGitRestoreRequiresForce(t *testing.T) {
	root := t.TempDir()
	cfgDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(cfgDir, "pourover.lua")
	if err := os.WriteFile(configPath, []byte(`return { policy = { uninstall_mode = "safe" } }`), 0o644); err != nil {
		t.Fatal(err)
	}

	rootCmd := &cobra.Command{Use: "pourover"}
	rootCmd.PersistentFlags().String("config", "", "")
	_ = rootCmd.PersistentFlags().Set("config", configPath)
	rootCmd.AddCommand(NewConfigCmd())
	rootCmd.SetArgs([]string{"config", "git", "restore", "git@github.com:example/x.git"})
	err := rootCmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("err = %v, want not empty", err)
	}
}

func TestMaybeAutoPushConfig_SoftFail(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "pourover.lua")
	body := `return {
  policy = { uninstall_mode = "safe" },
  backup = {
    git = {
      enabled = true,
      auto_push = true,
      remote = "git@github.com:example/does-not-exist-pourover.git",
      branch = "main",
    },
  },
}
`
	if err := os.WriteFile(configPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := configgit.Init(dir); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "-C", dir, "config", "user.email", "test@example.com").Run(); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "-C", dir, "config", "user.name", "Test").Run(); err != nil {
		t.Fatal(err)
	}
	if err := configgit.EnsureRemote(dir, "git@github.com:example/does-not-exist-pourover.git"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "extra.lua"), []byte("-- x\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := &cobra.Command{}
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	m, err := config.LoadManifest(configPath)
	if err != nil {
		t.Fatal(err)
	}
	maybeAutoPushConfig(cmd, configPath, m)
	if !strings.Contains(stderr.String(), "warning: config git auto-push failed") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestDoctorGitDisabled(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "pourover.lua")
	if err := os.WriteFile(configPath, []byte(`return { policy = { uninstall_mode = "safe" } }`), 0o644); err != nil {
		t.Fatal(err)
	}
	report, err := engine.Doctor(engine.DoctorInputs{
		ConfigPath: configPath,
		StateDir:   filepath.Join(root, "state"),
		Manifest:   mustLoadDoctor(t, configPath),
		BrewOK:     true,
		PouroverOK: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var git *engine.DoctorCheck
	for i := range report.Checks {
		if report.Checks[i].Name == "git" {
			git = &report.Checks[i]
			break
		}
	}
	if git == nil || !git.OK || git.Detail != "disabled" {
		t.Fatalf("%+v", report.Checks)
	}
}

// makeConfigRemote creates a bare git repo whose main branch holds a valid
// pourover.lua with the given marker comment.
func makeConfigRemote(t *testing.T, root, marker string) string {
	t.Helper()
	gitRun := func(dir string, args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	remote := filepath.Join(root, "remote.git")
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(remote, "init", "--bare")
	work := filepath.Join(root, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(work, "init")
	gitRun(work, "config", "user.email", "test@example.com")
	gitRun(work, "config", "user.name", "Test")
	gitRun(work, "config", "commit.gpgsign", "false")
	body := "-- " + marker + "\nreturn { policy = { uninstall_mode = \"safe\" } }\n"
	if err := os.WriteFile(filepath.Join(work, "pourover.lua"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(work, "add", "-A")
	gitRun(work, "commit", "-m", "init")
	gitRun(work, "push", remote, "HEAD:refs/heads/main")
	return remote
}

func TestConfigGitRestoreForce_BacksUpExistingDir(t *testing.T) {
	root := t.TempDir()
	remote := makeConfigRemote(t, root, "from-remote")
	cfgDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(cfgDir, "pourover.lua")
	if err := os.WriteFile(configPath, []byte("-- old local\nreturn {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "keep.txt"), []byte("precious\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rootCmd := &cobra.Command{Use: "pourover"}
	rootCmd.PersistentFlags().String("config", "", "")
	_ = rootCmd.PersistentFlags().Set("config", configPath)
	rootCmd.AddCommand(NewConfigCmd())
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetArgs([]string{"config", "git", "restore", "--force", remote})
	if err := rootCmd.Execute(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(configPath)
	if err != nil || !strings.Contains(string(data), "from-remote") {
		t.Fatalf("restored pourover.lua = %q err=%v", data, err)
	}
	matches, err := filepath.Glob(cfgDir + ".bak-*")
	if err != nil || len(matches) != 1 {
		t.Fatalf("backups = %v err=%v", matches, err)
	}
	kept, err := os.ReadFile(filepath.Join(matches[0], "keep.txt"))
	if err != nil || string(kept) != "precious\n" {
		t.Fatalf("backup keep.txt = %q err=%v", kept, err)
	}
	if !strings.Contains(out.String(), matches[0]) {
		t.Fatalf("output should name the backup %s:\n%s", matches[0], out.String())
	}
	leftovers, _ := filepath.Glob(filepath.Join(root, ".cfg.restore-*"))
	if len(leftovers) != 0 {
		t.Fatalf("temp clone dirs left behind: %v", leftovers)
	}
}

func TestConfigGitRestoreForce_CloneFailureKeepsExistingDir(t *testing.T) {
	root := t.TempDir()
	cfgDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(cfgDir, "pourover.lua")
	if err := os.WriteFile(configPath, []byte("return {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rootCmd := &cobra.Command{Use: "pourover"}
	rootCmd.PersistentFlags().String("config", "", "")
	_ = rootCmd.PersistentFlags().Set("config", configPath)
	rootCmd.AddCommand(NewConfigCmd())
	rootCmd.SetOut(&bytes.Buffer{})
	rootCmd.SetErr(&bytes.Buffer{})
	rootCmd.SetArgs([]string{"config", "git", "restore", "--force", filepath.Join(root, "missing.git")})
	if err := rootCmd.Execute(); err == nil {
		t.Fatal("expected clone failure")
	}
	if data, err := os.ReadFile(configPath); err != nil || string(data) != "return {}\n" {
		t.Fatalf("existing config changed: %q err=%v", data, err)
	}
	if matches, _ := filepath.Glob(cfgDir + ".bak-*"); len(matches) != 0 {
		t.Fatalf("unexpected backup on failure: %v", matches)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(root, ".cfg.restore-*")); len(leftovers) != 0 {
		t.Fatalf("temp clone dirs left behind: %v", leftovers)
	}
}

func TestConfigGitRestoreForce_InvalidCloneKeepsExistingDir(t *testing.T) {
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	work := filepath.Join(root, "work")
	for _, d := range []string{remote, work} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, step := range []struct {
		dir  string
		args []string
	}{
		{remote, []string{"init", "--bare"}},
		{work, []string{"init"}},
		{work, []string{"config", "user.email", "test@example.com"}},
		{work, []string{"config", "user.name", "Test"}},
		{work, []string{"config", "commit.gpgsign", "false"}},
	} {
		c := exec.Command("git", step.args...)
		c.Dir = step.dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", step.args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(work, "pourover.lua"), []byte("return {\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-m", "bad"}, {"push", remote, "HEAD:refs/heads/main"}} {
		c := exec.Command("git", args...)
		c.Dir = work
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	cfgDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(cfgDir, "pourover.lua")
	if err := os.WriteFile(configPath, []byte("return {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rootCmd := &cobra.Command{Use: "pourover"}
	rootCmd.PersistentFlags().String("config", "", "")
	_ = rootCmd.PersistentFlags().Set("config", configPath)
	rootCmd.AddCommand(NewConfigCmd())
	rootCmd.SetOut(&bytes.Buffer{})
	rootCmd.SetErr(&bytes.Buffer{})
	rootCmd.SetArgs([]string{"config", "git", "restore", "--force", remote})
	err := rootCmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("err = %v, want invalid config", err)
	}
	if data, err := os.ReadFile(configPath); err != nil || string(data) != "return {}\n" {
		t.Fatalf("existing config changed: %q err=%v", data, err)
	}
}

func TestMaybeAutoPushConfig_NotARepoWarnsOnce(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "pourover.lua")
	m := config.Manifest{}
	m.Backup.Git.Enabled = true
	m.Backup.Git.AutoPush = true
	cmd := &cobra.Command{}
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	maybeAutoPushConfig(cmd, configPath, m)
	want := "warning: backup.git.enabled but " + dir + " is not a git repo\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
}
