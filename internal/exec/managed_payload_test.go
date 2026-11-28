package exec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasebank87/PourOver/internal/generation"
)

// A damaged frozen blob names the target with ~ and the fix, not two raw
// 64-character hashes, and leaves the target untouched.
func TestWriteManagedPayload_DamagedBlobMessage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	blobPath := filepath.Join(t.TempDir(), "blob")
	if err := os.WriteFile(blobPath, []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	blob, err := os.Open(blobPath)
	if err != nil {
		t.Fatal(err)
	}
	defer blob.Close()
	want := generation.HashBytes([]byte("original"))
	got := generation.HashBytes([]byte("tampered"))
	target := filepath.Join(home, ".zshrc")

	err = writeManagedPayload(target, filePayload{blob: blob, hash: want}, 0o644, ManagedCopyOptions{}, "link activate")
	const msg = "link activate: frozen content for ~/.zshrc is damaged (hash mismatch); pick another generation or run pourover build"
	if err == nil || err.Error() != msg {
		t.Fatalf("err = %v\nwant %s", err, msg)
	}
	if strings.Contains(err.Error(), want) || strings.Contains(err.Error(), got) {
		t.Fatalf("err shows raw hashes: %v", err)
	}
	if _, statErr := os.Lstat(target); !os.IsNotExist(statErr) {
		t.Fatalf("target written despite damaged blob: %v", statErr)
	}
}

// Other write failures also show the target with ~.
func TestWriteManagedPayload_ErrorShowsTildeTarget(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "file", "child") // parent is a regular file
	err := writeManagedPayload(target, bytesPayload([]byte("y")), 0o644, ManagedCopyOptions{}, "managed copy")
	if err == nil || !strings.HasPrefix(err.Error(), "managed copy ~/file/child: ") {
		t.Fatalf("err = %v, want it to start with managed copy ~/file/child: ", err)
	}
}
