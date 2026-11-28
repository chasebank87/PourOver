package config

import (
	"fmt"
	"os"
	"path/filepath"
)

// writePatchedConfig evaluates patched Lua source as if it were the file at
// path, checks with verify (when non-nil) that the decoded manifest holds the
// intended setting, then atomically replaces path with it. On any failure the
// original file is left untouched.
func writePatchedConfig(path string, patched []byte, verify func(Manifest) error) error {
	if err := checkPatchedConfig(path, patched, verify); err != nil {
		return err
	}
	return writeFileAtomic(path, patched)
}

// checkPatchedConfig evaluates patched Lua source as if it were the file at
// path and checks with verify (when non-nil) that the decoded manifest holds
// the intended setting. It never writes.
func checkPatchedConfig(path string, patched []byte, verify func(Manifest) error) error {
	res, err := loadSource(path, patched, LoadOptions{})
	if err != nil {
		return fmt.Errorf("patched config invalid (left %s unchanged): %w", filepath.Base(path), err)
	}
	if verify != nil {
		if err := verify(res.Manifest); err != nil {
			return fmt.Errorf("patch did not take effect (left %s unchanged; edit it by hand): %w", filepath.Base(path), err)
		}
	}
	return nil
}

// WriteFileAtomic writes data to a temp file in path's directory, fsyncs it,
// and renames it over path. An existing file keeps its mode, and a symlinked
// path is resolved first so the link itself survives.
func WriteFileAtomic(path string, data []byte) error {
	return writeFileAtomic(path, data)
}

// writeFileAtomic writes data to a temp file beside path and renames it over
// path, keeping the existing file mode when there is one. A symlinked path is
// resolved first so the link itself survives.
func writeFileAtomic(path string, data []byte) error {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}
	return nil
}
