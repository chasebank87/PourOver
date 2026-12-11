package selfupdate

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestIsHomebrewPath(t *testing.T) {
	home := "/Users/someone"
	cases := []struct {
		path string
		want bool
	}{
		// Homebrew kegs on Apple silicon and Intel prefixes.
		{"/opt/homebrew/Cellar/pourover/0.3.0/bin/pourover", true},
		{"/usr/local/Cellar/pourover/0.3.0/bin/pourover", true},
		{"/opt/homebrew/Cellar/pourover/0.3.0_1/bin/pour", true},
		// Custom prefix and unclean input still match.
		{"/home/linuxbrew/.linuxbrew/Cellar/pourover/1.0.0/bin/pourover", true},
		{"/opt/homebrew/Cellar/pourover/0.3.0/bin/../bin/pourover", true},

		// install.sh copies.
		{"/opt/homebrew/bin/pourover", false},
		{"/usr/local/bin/pourover", false},
		{home + "/.local/bin/pourover", false},
		// Unresolved Homebrew symlink paths (caller must resolve first).
		{"/opt/homebrew/opt/pourover/bin/pourover", false},

		// Look-alikes.
		{"/tmp/Cellar-pourover/0.3.0/bin/pourover", false},
		{"/tmp/Cellar/pourover-old/0.3.0/bin/pourover", false},
		{"/opt/homebrew/Cellar/other/1.0/bin/pourover", false},
		{"/opt/homebrew/Cellar/other/1.0/libexec/Cellar/pourover", false},
		{"/opt/homebrew/Cellar/pourover/0.3.0/libexec/pourover", false},
		{"/opt/homebrew/Cellar/pourover/0.3.0/bin", false},
		{"/opt/homebrew/Cellar/pourover/bin/pourover", false},
		{"/opt/homebrew/cellar/pourover/0.3.0/bin/pourover", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsHomebrewPath(tc.path); got != tc.want {
			t.Errorf("IsHomebrewPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

// fakeKeg lays out <root>/Cellar/pourover/0.3.0/bin/pourover and links
// <root>/bin/pourover and <root>/bin/pour to it, like `brew link`.
func fakeKeg(t *testing.T) (root, kegExe string) {
	t.Helper()
	root = t.TempDir()
	kegBin := filepath.Join(root, "Cellar", "pourover", "0.3.0", "bin")
	if err := os.MkdirAll(kegBin, 0o755); err != nil {
		t.Fatal(err)
	}
	kegExe = filepath.Join(kegBin, "pourover")
	if err := os.WriteFile(kegExe, []byte("brew-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("pourover", filepath.Join(kegBin, "pour")); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pourover", "pour"} {
		if err := os.Symlink(filepath.Join("..", "Cellar", "pourover", "0.3.0", "bin", name), filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	return root, kegExe
}

func stubExecutable(t *testing.T, path string, err error) {
	t.Helper()
	prev := executablePath
	executablePath = func() (string, error) { return path, err }
	t.Cleanup(func() { executablePath = prev })
}

func TestHomebrewManaged_ResolvesSymlinks(t *testing.T) {
	root, kegExe := fakeKeg(t)
	for _, exe := range []string{
		kegExe,
		filepath.Join(root, "bin", "pourover"),
		filepath.Join(root, "bin", "pour"),
	} {
		stubExecutable(t, exe, nil)
		if !HomebrewManaged() {
			t.Errorf("HomebrewManaged() = false for %s", exe)
		}
	}
}

func TestHomebrewManaged_ScriptInstall(t *testing.T) {
	_, exe := writeExe(t)
	stubExecutable(t, exe, nil)
	if HomebrewManaged() {
		t.Fatalf("HomebrewManaged() = true for %s", exe)
	}
}

func TestHomebrewManaged_ErrorsReportFalse(t *testing.T) {
	stubExecutable(t, "", errors.New("no executable"))
	if HomebrewManaged() {
		t.Fatal("HomebrewManaged() = true when os.Executable fails")
	}
	stubExecutable(t, filepath.Join(t.TempDir(), "missing"), nil)
	if HomebrewManaged() {
		t.Fatal("HomebrewManaged() = true for a missing file")
	}
}

func TestCheckAndApply_RefusesHomebrewKeg(t *testing.T) {
	clearTokens(t)
	root, kegExe := fakeKeg(t)
	for _, exe := range []string{kegExe, filepath.Join(root, "bin", "pourover")} {
		for _, force := range []bool{false, true} {
			client := newFakeRelease(t, []byte("new-binary"))
			res, err := CheckAndApply(Options{Current: "0.1.0", Executable: exe, Client: client, Force: force})
			if !errors.Is(err, ErrHomebrewManaged) {
				t.Fatalf("exe=%s force=%v: err = %v, want ErrHomebrewManaged", exe, force, err)
			}
			if res.Updated {
				t.Fatal("must not report Updated for a Homebrew keg")
			}
			if len(client.apiAuth) != 0 {
				t.Fatal("must not contact GitHub for a Homebrew keg")
			}
			got, err := os.ReadFile(kegExe)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != "brew-binary" {
				t.Fatalf("keg binary changed: %q", got)
			}
		}
	}
}
