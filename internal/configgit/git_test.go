package configgit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInitStatusCommit(t *testing.T) {
	dir := t.TempDir()
	if err := Init(dir); err != nil {
		t.Fatal(err)
	}
	if !IsRepo(dir) {
		t.Fatal("expected repo")
	}
	if err := run(dir, "config", "user.email", "test@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := run(dir, "config", "user.name", "Test"); err != nil {
		t.Fatal(err)
	}
	if err := EnsureGitignore(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pourover.lua"), []byte("return {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirty, err := StatusDirty(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !dirty {
		t.Fatal("expected dirty")
	}
	if err := AddAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := Commit(dir, SyncCommitMessage(time.Now())); err != nil {
		t.Fatal(err)
	}
	dirty, err = StatusDirty(dir)
	if err != nil {
		t.Fatal(err)
	}
	if dirty {
		t.Fatal("expected clean after commit")
	}
}

func TestDirEmpty(t *testing.T) {
	dir := t.TempDir()
	empty, err := DirEmpty(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !empty {
		t.Fatal("temp dir should be empty")
	}
	if err := os.WriteFile(filepath.Join(dir, "x"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	empty, err = DirEmpty(dir)
	if err != nil {
		t.Fatal(err)
	}
	if empty {
		t.Fatal("expected non-empty")
	}
	missing := filepath.Join(dir, "nope")
	empty, err = DirEmpty(missing)
	if err != nil {
		t.Fatal(err)
	}
	if !empty {
		t.Fatal("missing dir is empty")
	}
}

func TestHasStagedChangesAndNothingToCommit(t *testing.T) {
	dir := t.TempDir()
	if err := Init(dir); err != nil {
		t.Fatal(err)
	}
	if err := run(dir, "config", "user.email", "test@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := run(dir, "config", "user.name", "Test"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pourover.lua"), []byte("return {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AddAll(dir); err != nil {
		t.Fatal(err)
	}
	staged, err := HasStagedChanges(dir)
	if err != nil || !staged {
		t.Fatalf("staged=%v err=%v, want true", staged, err)
	}
	if err := Commit(dir, "initial"); err != nil {
		t.Fatal(err)
	}
	staged, err = HasStagedChanges(dir)
	if err != nil || staged {
		t.Fatalf("staged=%v err=%v, want false", staged, err)
	}
	// Empty commit should soft-succeed via isNothingToCommit path after add of nothing new.
	if err := Commit(dir, "empty"); err != nil {
		t.Fatalf("Commit with nothing staged: %v", err)
	}
}

func TestIsNonFastForward(t *testing.T) {
	err := fmt.Errorf("git push: ! [rejected] main -> main (fetch first)\nerror: failed to push")
	if !isNonFastForward(err) {
		t.Fatal("expected non-fast-forward detection")
	}
	if isNonFastForward(fmt.Errorf("git push: permission denied")) {
		t.Fatal("permission denied should not match")
	}
}

func TestIsNothingToCommit(t *testing.T) {
	err := fmt.Errorf("git commit: On branch main\nnothing to commit, working tree clean")
	if !isNothingToCommit(err) {
		t.Fatal("expected nothing-to-commit detection")
	}
}

func TestCommitAndPushIfDirty_SkipsCommitWhenNothingStaged(t *testing.T) {
	dir := t.TempDir()
	if err := Init(dir); err != nil {
		t.Fatal(err)
	}
	if err := run(dir, "config", "user.email", "test@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := run(dir, "config", "user.name", "Test"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pourover.lua"), []byte("return {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(dir, "nested")
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Init(nested); err != nil {
		t.Fatal(err)
	}
	if err := run(nested, "config", "user.email", "test@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := run(nested, "config", "user.name", "Test"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "x"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AddAll(nested); err != nil {
		t.Fatal(err)
	}
	if err := Commit(nested, "nested"); err != nil {
		t.Fatal(err)
	}
	if err := AddAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := Commit(dir, "initial"); err != nil {
		t.Fatal(err)
	}
	// Dirty nested worktree — parent porcelain shows modified submodule content.
	if err := os.WriteFile(filepath.Join(nested, "x"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirty, err := StatusDirty(dir)
	if err != nil || !dirty {
		t.Fatalf("dirty=%v err=%v, want true", dirty, err)
	}
	pushed, err := CommitAndPushIfDirty(dir, "main", time.Now())
	if err != nil {
		t.Fatalf("CommitAndPushIfDirty: %v", err)
	}
	if pushed {
		t.Fatal("expected no push without remote / not ahead")
	}
}

func TestEnsureRemote(t *testing.T) {
	dir := t.TempDir()
	if err := Init(dir); err != nil {
		t.Fatal(err)
	}
	url := "git@github.com:example/pourover-config.git"
	if err := EnsureRemote(dir, url); err != nil {
		t.Fatal(err)
	}
	got, err := RemoteURL(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != url {
		t.Fatalf("remote=%q", got)
	}
	url2 := "https://github.com/example/pourover-config.git"
	if err := EnsureRemote(dir, url2); err != nil {
		t.Fatal(err)
	}
	got, err = RemoteURL(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != url2 {
		t.Fatalf("remote=%q", got)
	}
}

func gitTestRepo(t *testing.T, dir string) {
	t.Helper()
	for _, kv := range [][2]string{{"user.email", "test@example.com"}, {"user.name", "Test"}, {"commit.gpgsign", "false"}} {
		if err := run(dir, "config", kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
	}
}

// divergedRepos returns local repo a whose main has a commit that conflicts
// with a commit already pushed to origin/main from another clone.
func divergedRepos(t *testing.T) (a, file string) {
	t.Helper()
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	if err := os.Mkdir(remote, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := run(remote, "init", "--bare"); err != nil {
		t.Fatal(err)
	}

	a = filepath.Join(root, "a")
	if err := os.Mkdir(a, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Init(a); err != nil {
		t.Fatal(err)
	}
	gitTestRepo(t, a)
	if err := EnsureBranch(a, "main"); err != nil {
		t.Fatal(err)
	}
	if err := EnsureRemote(a, remote); err != nil {
		t.Fatal(err)
	}
	file = "pourover.lua"
	if err := os.WriteFile(filepath.Join(a, file), []byte("return { v = 0 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AddAll(a); err != nil {
		t.Fatal(err)
	}
	if err := Commit(a, "base"); err != nil {
		t.Fatal(err)
	}
	if err := Push(a, "main"); err != nil {
		t.Fatal(err)
	}

	b := filepath.Join(root, "b")
	if err := Clone(remote, b, "main"); err != nil {
		t.Fatal(err)
	}
	gitTestRepo(t, b)
	if err := os.WriteFile(filepath.Join(b, file), []byte("return { v = 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AddAll(b); err != nil {
		t.Fatal(err)
	}
	if err := Commit(b, "remote change"); err != nil {
		t.Fatal(err)
	}
	if err := Push(b, "main"); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(a, file), []byte("return { v = 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AddAll(a); err != nil {
		t.Fatal(err)
	}
	if err := Commit(a, "local change"); err != nil {
		t.Fatal(err)
	}
	return a, file
}

func TestPushReconcile_ConflictAbortsRebase(t *testing.T) {
	a, file := divergedRepos(t)
	headBefore, err := output(a, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	err = PushReconcile(a, "main")
	if err == nil {
		t.Fatal("expected conflict error")
	}
	if !strings.Contains(err.Error(), "aborted") || !strings.Contains(err.Error(), "git rebase --continue") {
		t.Fatalf("error message = %v", err)
	}
	if rebaseInProgress(a) {
		t.Fatal("repo left mid-rebase")
	}
	headAfter, err := output(a, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if headAfter != headBefore {
		t.Fatalf("HEAD moved: %s -> %s", headBefore, headAfter)
	}
	data, err := os.ReadFile(filepath.Join(a, file))
	if err != nil || string(data) != "return { v = 1 }\n" {
		t.Fatalf("local file = %q err=%v", data, err)
	}
}

// userMidRebase puts a into a manual `git pull --rebase` stopped on conflicts,
// with the user's resolution written but not yet continued.
func userMidRebase(t *testing.T) (a, file, head string) {
	t.Helper()
	a, file = divergedRepos(t)
	if err := run(a, "pull", "--rebase", remoteName, "main"); err == nil {
		t.Fatal("expected manual pull --rebase to stop on conflicts")
	}
	if !rebaseInProgress(a) {
		t.Fatal("expected rebase in progress")
	}
	if err := os.WriteFile(filepath.Join(a, file), []byte("RESOLVED\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	head, err := output(a, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return a, file, head
}

func assertUserRebaseIntact(t *testing.T, a, file, head string, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected refusal while mid-rebase")
	}
	if !strings.Contains(err.Error(), "middle of a rebase") || strings.Contains(err.Error(), "aborted") {
		t.Fatalf("error message = %v", err)
	}
	if !rebaseInProgress(a) {
		t.Fatal("user's rebase was aborted")
	}
	got, herr := output(a, "rev-parse", "HEAD")
	if herr != nil {
		t.Fatal(herr)
	}
	if got != head {
		t.Fatalf("HEAD moved during user's rebase: %s -> %s", head, got)
	}
	data, rerr := os.ReadFile(filepath.Join(a, file))
	if rerr != nil || string(data) != "RESOLVED\n" {
		t.Fatalf("conflict resolution lost: %q err=%v", data, rerr)
	}
}

func TestPushReconcile_RefusesWhenUserMidRebase(t *testing.T) {
	a, file, head := userMidRebase(t)
	err := PushReconcile(a, "main")
	assertUserRebaseIntact(t, a, file, head, err)
}

func TestCommitAndPushIfDirty_RefusesWhenUserMidRebase(t *testing.T) {
	a, file, head := userMidRebase(t)
	pushed, err := CommitAndPushIfDirty(a, "main", time.Unix(0, 0))
	if pushed {
		t.Fatal("pushed during user's rebase")
	}
	assertUserRebaseIntact(t, a, file, head, err)
}
