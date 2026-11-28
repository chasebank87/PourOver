// Package generation builds and loads PourOver activation generations:
// evaluated package/macos snapshots plus content-addressed file blobs.
package generation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/paths"
	tmpl "github.com/chasebank87/PourOver/internal/template"
)

const (
	generationsDirName = "generations"
	currentFileName    = "current"
	manifestFileName   = "manifest.json"
	filesDirName       = "files"
	// DefaultKeep is how many activated generations prune retains (the
	// current one is always kept as well).
	DefaultKeep = 5
	// DefaultKeepUnactivated is how many never-activated generations
	// (build-only, failed or declined applies) prune retains.
	DefaultKeepUnactivated = 3
)

// FileKind is the declaration kind that produced a generation file entry.
type FileKind string

const (
	FileKindLink     FileKind = "link"
	FileKindManaged  FileKind = "managed"
	FileKindTemplate FileKind = "template"
)

// FileEntry maps a live target path to a content-addressed blob.
type FileEntry struct {
	Target string   `json:"target"`
	Mode   string   `json:"mode"` // e.g. "0644"
	Hash   string   `json:"hash"`
	Kind   FileKind `json:"kind"`
	Source string   `json:"source"` // declaration source (display / debug)
}

// Manifest is the frozen activation artifact (packages + file map).
type Manifest struct {
	ID        string          `json:"id"`
	CreatedAt string          `json:"created_at"`
	Packages  config.Packages `json:"packages"`
	Policy    config.Policy   `json:"policy"`
	MacOS     config.MacOS    `json:"macos"`
	Files     []FileEntry     `json:"files"`
	Unlink    []string        `json:"unlink,omitempty"`
}

// BuildResult is a written generation on disk.
type BuildResult struct {
	Manifest Manifest
	Dir      string
}

// idStampLayout is the time part of a generation id: UTC with nanoseconds
// (fixed width, so ids of one format sort lexicographically in time order).
// legacyIDStampLayout is the second-precision form of older ids.
const (
	idStampLayout       = "20060102T150405.000000000Z"
	legacyIDStampLayout = "20060102T150405Z"
)

// NewID returns the generation id for content hash key created at at:
// "<UTC stamp with nanoseconds>-<key>", e.g. 20261128T183353.123456789Z-1a2b3c4d5e6f.
func NewID(at time.Time, key string) string {
	return at.UTC().Format(idStampLayout) + "-" + key
}

// ParseID splits a generation id into its creation time and content key.
// Both current ids and older second-precision ids (20261128T183353Z-<key>)
// parse. ok is false for anything else.
func ParseID(id string) (at time.Time, key string, ok bool) {
	i := strings.Index(id, "-")
	if i <= 0 || i == len(id)-1 {
		return time.Time{}, "", false
	}
	stamp, key := id[:i], id[i+1:]
	for _, layout := range []string{idStampLayout, legacyIDStampLayout} {
		if t, err := time.Parse(layout, stamp); err == nil {
			return t, key, true
		}
	}
	return time.Time{}, "", false
}

// ContentKey returns the content-hash part of a generation id. Two
// generations with the same key hold the same packages, policy, macOS
// settings and files. Ids that do not parse return the id itself.
func ContentKey(id string) string {
	if _, key, ok := ParseID(id); ok {
		return key
	}
	return id
}

// IDLess orders generation ids by creation time (oldest first), also across
// old second-precision and new nanosecond ids (an old id counts as the start
// of its second). Ties and ids that do not parse fall back to string order;
// unparsable ids sort first.
func IDLess(a, b string) bool {
	ta, _, oka := ParseID(a)
	tb, _, okb := ParseID(b)
	switch {
	case oka && okb && !ta.Equal(tb):
		return ta.Before(tb)
	case oka != okb:
		return okb
	default:
		return a < b
	}
}

// SortIDs sorts generation ids oldest first (see IDLess).
func SortIDs(ids []string) {
	sort.SliceStable(ids, func(i, j int) bool { return IDLess(ids[i], ids[j]) })
}

// ListIDs returns the ids of stored generations that hold a manifest, oldest
// first (see SortIDs). A missing generations dir is an empty list.
func ListIDs(stateDir string) ([]string, error) {
	ents, err := os.ReadDir(GenerationsDir(stateDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var ids []string
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(Dir(stateDir, e.Name()), manifestFileName)); err != nil {
			continue
		}
		ids = append(ids, e.Name())
	}
	SortIDs(ids)
	return ids, nil
}

// GenerationsDir returns stateDir/generations.
func GenerationsDir(stateDir string) string {
	return filepath.Join(stateDir, generationsDirName)
}

// Dir returns stateDir/generations/<id>.
func Dir(stateDir, id string) string {
	return filepath.Join(GenerationsDir(stateDir), id)
}

// CurrentPath returns stateDir/current.
func CurrentPath(stateDir string) string {
	return filepath.Join(stateDir, currentFileName)
}

// BlobPath returns the path to a content-addressed blob in a generation.
func BlobPath(stateDir, id, hash string) string {
	return filepath.Join(Dir(stateDir, id), filesDirName, hash)
}

// HashBytes returns the SHA-256 hex digest of data.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// HashFile hashes the contents of the regular file at path. It refuses any
// other kind of file; the open is non-blocking, so a FIFO swapped in after
// the caller's Lstat cannot hang it.
func HashFile(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("hash %s: not a regular file", path)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Build evaluates file payloads from the manifest into a new generation on disk.
func Build(stateDir, configDir string, m config.Manifest, at time.Time) (BuildResult, error) {
	if strings.TrimSpace(stateDir) == "" {
		return BuildResult{}, fmt.Errorf("generation build: state directory required")
	}
	configDir, err := filepath.Abs(configDir)
	if err != nil {
		return BuildResult{}, fmt.Errorf("generation build: config directory: %w", err)
	}

	entries, blobs, err := collectFiles(m, configDir)
	if err != nil {
		return BuildResult{}, err
	}

	id := NewID(at, shortHash(entries, m))
	man := Manifest{
		ID:        id,
		CreatedAt: at.UTC().Format(time.RFC3339),
		Packages:  m.Packages,
		Policy:    m.Policy,
		MacOS:     m.MacOS,
		Files:     entries,
		Unlink:    append([]string{}, m.Files.Unlink...),
	}

	genDir := Dir(stateDir, id)
	if err := os.MkdirAll(filepath.Join(genDir, filesDirName), 0o755); err != nil {
		return BuildResult{}, fmt.Errorf("generation mkdir: %w", err)
	}
	for hash, b := range blobs {
		path := filepath.Join(genDir, filesDirName, hash)
		if _, err := os.Stat(path); err != nil {
			if err := os.WriteFile(path, b.data, b.mode); err != nil {
				return BuildResult{}, fmt.Errorf("generation write blob %s: %w", hash, err)
			}
		}
		// Chmod explicitly: WriteFile is subject to umask and skips existing blobs.
		if err := os.Chmod(path, b.mode); err != nil {
			return BuildResult{}, fmt.Errorf("generation chmod blob %s: %w", hash, err)
		}
	}
	if err := writeJSONAtomic(filepath.Join(genDir, manifestFileName), man); err != nil {
		return BuildResult{}, fmt.Errorf("generation write manifest: %w", err)
	}
	return BuildResult{Manifest: man, Dir: genDir}, nil
}

func shortHash(entries []FileEntry, m config.Manifest) string {
	h := sha256.New()
	_ = json.NewEncoder(h).Encode(struct {
		Packages config.Packages
		Policy   config.Policy
		MacOS    config.MacOS
		Files    []FileEntry
		Unlink   []string
	}{m.Packages, m.Policy, m.MacOS, entries, m.Files.Unlink})
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// blob is one content-addressed payload plus the permission bits its blob
// file is stored with.
type blob struct {
	data []byte
	mode os.FileMode
}

// blobSet collects payloads by hash. Identical bytes declared with different
// source modes share one blob stored with the most restrictive common mode.
type blobSet map[string]blob

// add stores data under its hash and returns the hash. The blob file keeps the
// source permission bits (0600 stays 0600) with owner read/write always set.
func (s blobSet) add(data []byte, mode os.FileMode) string {
	hash := HashBytes(data)
	mode = mode.Perm() | 0o600
	if prev, ok := s[hash]; ok {
		mode = (prev.mode & mode) | 0o600
	}
	s[hash] = blob{data: data, mode: mode}
	return hash
}

func collectFiles(m config.Manifest, configDir string) ([]FileEntry, blobSet, error) {
	blobs := blobSet{}
	var entries []FileEntry

	for i, link := range m.Files.Links {
		got, err := collectLink(link, configDir, blobs)
		if err != nil {
			return nil, nil, fmt.Errorf("files.links[%d]: %w", i+1, err)
		}
		entries = append(entries, got...)
	}
	for i, mf := range m.Files.Managed {
		e, err := collectManaged(mf, configDir, blobs)
		if err != nil {
			return nil, nil, fmt.Errorf("files.managed[%d]: %w", i+1, err)
		}
		entries = append(entries, e)
	}
	if len(m.Files.Templates) > 0 {
		ctx, err := tmpl.DefaultContext()
		if err != nil {
			return nil, nil, fmt.Errorf("template context: %w", err)
		}
		for i, tf := range m.Files.Templates {
			e, err := collectTemplate(tf, configDir, ctx, blobs)
			if err != nil {
				return nil, nil, fmt.Errorf("files.templates[%d]: %w", i+1, err)
			}
			entries = append(entries, e)
		}
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].Target < entries[j].Target })
	return entries, blobs, nil
}

func collectLink(link config.FileLink, configDir string, blobs blobSet) ([]FileEntry, error) {
	sourcePath, err := resolveSource(link.Source, configDir)
	if err != nil {
		return nil, err
	}
	targetRoot, err := resolveTarget(link.Target)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(sourcePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("source %q does not exist", link.Source)
		}
		return nil, err
	}
	if !info.IsDir() {
		if paths.SkipFileName(filepath.Base(sourcePath)) {
			return nil, nil
		}
		e, err := addBlobFile(sourcePath, targetRoot, FileKindLink, link.Source, blobs)
		if err != nil {
			return nil, err
		}
		return []FileEntry{e}, nil
	}

	var out []FileEntry
	err = filepath.WalkDir(sourcePath, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != sourcePath && paths.SkipWalkDir(d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if paths.SkipFileName(d.Name()) {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(sourcePath, path)
		if err != nil {
			return err
		}
		target := filepath.Join(targetRoot, rel)
		e, err := addBlobFile(path, target, FileKindLink, filepath.Join(link.Source, rel), blobs)
		if err != nil {
			return err
		}
		out = append(out, e)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func collectManaged(mf config.ManagedFile, configDir string, blobs blobSet) (FileEntry, error) {
	sourcePath, err := resolveSource(mf.Source, configDir)
	if err != nil {
		return FileEntry{}, err
	}
	target, err := resolveTarget(mf.Target)
	if err != nil {
		return FileEntry{}, err
	}
	info, err := os.Stat(sourcePath)
	if err != nil {
		if os.IsNotExist(err) {
			return FileEntry{}, fmt.Errorf("source %q does not exist", mf.Source)
		}
		return FileEntry{}, err
	}
	if info.IsDir() {
		return FileEntry{}, fmt.Errorf("source %q is a directory (managed files must be regular files)", mf.Source)
	}
	return addBlobFile(sourcePath, target, FileKindManaged, mf.Source, blobs)
}

func collectTemplate(tf config.TemplateFile, configDir string, ctx tmpl.Context, blobs blobSet) (FileEntry, error) {
	sourcePath, err := resolveSource(tf.Source, configDir)
	if err != nil {
		return FileEntry{}, err
	}
	target, err := resolveTarget(tf.Target)
	if err != nil {
		return FileEntry{}, err
	}
	info, err := os.Stat(sourcePath)
	if err != nil {
		if os.IsNotExist(err) {
			return FileEntry{}, fmt.Errorf("source %q does not exist", tf.Source)
		}
		return FileEntry{}, err
	}
	src, _, err := readSourceFile(sourcePath, tf.Source)
	if err != nil {
		return FileEntry{}, err
	}
	rendered, err := tmpl.Render(string(src), ctx)
	if err != nil {
		return FileEntry{}, err
	}
	// Templates have no mode field: the rendered file inherits the template
	// source's permission bits (a 0600 template renders to a 0600 target).
	mode := info.Mode().Perm()
	hash := blobs.add([]byte(rendered), mode)
	return FileEntry{
		Target: target,
		Mode:   fmt.Sprintf("%04o", mode),
		Hash:   hash,
		Kind:   FileKindTemplate,
		Source: tf.Source,
	}, nil
}

func addBlobFile(sourcePath, target string, kind FileKind, sourceDecl string, blobs blobSet) (FileEntry, error) {
	data, mode, err := readSourceFile(sourcePath, sourceDecl)
	if err != nil {
		return FileEntry{}, err
	}
	hash := blobs.add(data, mode)
	return FileEntry{
		Target: target,
		Mode:   fmt.Sprintf("%04o", mode),
		Hash:   hash,
		Kind:   kind,
		Source: sourceDecl,
	}, nil
}

// readSourceFile reads a config source (following symlinks) and returns its
// bytes and permission bits. Only regular files are read: the open is
// non-blocking and anything else (a FIFO, socket or device) is an error, so
// a FIFO in the config dir cannot hang a build.
func readSourceFile(sourcePath, sourceDecl string) ([]byte, os.FileMode, error) {
	f, err := os.OpenFile(sourcePath, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("source %q is not a regular file", sourceDecl)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, 0, err
	}
	return data, info.Mode().Perm(), nil
}

func resolveSource(source, configDir string) (string, error) {
	expanded, err := expandHome(source)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(expanded) {
		return filepath.Clean(expanded), nil
	}
	return filepath.Clean(filepath.Join(configDir, expanded)), nil
}

func resolveTarget(target string) (string, error) {
	expanded, err := expandHome(target)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(expanded) {
		return "", fmt.Errorf("target %q must be absolute or start with ~", target)
	}
	return filepath.Clean(expanded), nil
}

func expandHome(path string) (string, error) {
	if path == "~" {
		return os.UserHomeDir()
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, path[2:]), nil
	}
	return path, nil
}

// Load reads generations/<id>/manifest.json.
func Load(stateDir, id string) (Manifest, error) {
	path := filepath.Join(Dir(stateDir, id), manifestFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("load generation %s: %w", id, err)
	}
	var man Manifest
	if err := json.Unmarshal(data, &man); err != nil {
		return Manifest{}, fmt.Errorf("parse generation %s: %w", id, err)
	}
	return man, nil
}

// OpenBlob opens the blob for hash in generation id for streaming. Only
// regular files are opened: the open is non-blocking, so a FIFO (or socket or
// device) in the blob store is an error instead of a hang. Blobs of any size
// are allowed; read them with CopyVerified so the content is checked.
func OpenBlob(stateDir, id, hash string) (*os.File, error) {
	f, err := openRegular(BlobPath(stateDir, id, hash))
	if err != nil {
		return nil, fmt.Errorf("read generation blob %s/%s: %w", id, hash, err)
	}
	return f, nil
}

func openRegular(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("not a regular file (%s)", info.Mode().Type())
	}
	return f, nil
}

// ErrHashMismatch is wrapped by CopyVerified (and so CopyBlob and ReadBlob)
// when the copied bytes do not match the expected hash.
var ErrHashMismatch = errors.New("blob content hash mismatch")

// CopyVerified streams r into w, hashing while copying, and returns the
// number of bytes copied. When the SHA-256 of the bytes is not hash it is an
// error wrapping ErrHashMismatch; w has then received the wrong bytes and
// must be discarded.
func CopyVerified(w io.Writer, r io.Reader, hash string) (int64, error) {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), r)
	if err != nil {
		return n, err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != hash {
		return n, fmt.Errorf("%w: want %s, got %s", ErrHashMismatch, hash, got)
	}
	return n, nil
}

// CopyBlob streams the blob for hash in generation id into w (see OpenBlob
// and CopyVerified) and returns the number of bytes copied.
func CopyBlob(w io.Writer, stateDir, id, hash string) (int64, error) {
	f, err := OpenBlob(stateDir, id, hash)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	n, err := CopyVerified(w, f, hash)
	if err != nil {
		return n, fmt.Errorf("read generation blob %s/%s: %w", id, hash, err)
	}
	return n, nil
}

// ReadBlob returns the blob bytes for hash in generation id, verified like
// CopyBlob. It buffers the whole blob; apply streams with CopyBlob instead.
func ReadBlob(stateDir, id, hash string) ([]byte, error) {
	var buf bytes.Buffer
	if _, err := CopyBlob(&buf, stateDir, id, hash); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// SetCurrent writes stateDir/current with the generation id.
func SetCurrent(stateDir, id string) error {
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	path := CurrentPath(stateDir)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(id+"\n"), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Current returns the active generation id, or "" if unset.
func Current(stateDir string) (string, error) {
	data, err := os.ReadFile(CurrentPath(stateDir))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// PruneOptions configures Prune.
type PruneOptions struct {
	// Activated holds the ids that a successful run activated. The
	// generation package does not read history; callers pass the set.
	Activated map[string]struct{}
	// KeepActivated is how many of the newest activated generations to keep
	// (< 1 → DefaultKeep).
	KeepActivated int
	// KeepUnactivated is how many of the newest never-activated generations
	// to keep (< 1 → DefaultKeepUnactivated).
	KeepUnactivated int
	// ActivationOrder optionally lists activated ids in keep priority
	// order, usually most recently activated first (duplicates allowed; the
	// engine lists confirmed activations before recovered ones). When set,
	// the activated generations kept are the first KeepActivated distinct
	// stored ones in this order (the ones rollback picks from), not the
	// newest by creation time; activated ids past those slots are deleted.
	// Ids not in Activated are ignored.
	ActivationOrder []string
}

// Prune deletes old generations. It never deletes the current generation or
// the newest opts.KeepActivated distinct activated generations (by
// activation recency when opts.ActivationOrder is set, else by creation
// time), so rollback targets survive any number of build-only generations.
// Never-activated generations (build-only, failed or declined applies) beyond
// the newest opts.KeepUnactivated are deleted. Errors removing a generation
// dir are joined.
func Prune(stateDir string, opts PruneOptions) error {
	keepActivated := opts.KeepActivated
	if keepActivated < 1 {
		keepActivated = DefaultKeep
	}
	keepUnactivated := opts.KeepUnactivated
	if keepUnactivated < 1 {
		keepUnactivated = DefaultKeepUnactivated
	}
	root := GenerationsDir(stateDir)
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() {
			ids = append(ids, e.Name())
		}
	}
	SortIDs(ids)
	current, err := Current(stateDir)
	if err != nil {
		return fmt.Errorf("read current generation: %w", err)
	}
	// keepAct holds the activated ids to keep when ordered by activation.
	var keepAct map[string]struct{}
	if len(opts.ActivationOrder) > 0 {
		stored := make(map[string]struct{}, len(ids))
		for _, id := range ids {
			stored[id] = struct{}{}
		}
		keepAct = make(map[string]struct{}, keepActivated)
		for _, id := range opts.ActivationOrder {
			if len(keepAct) == keepActivated {
				break
			}
			if _, ok := opts.Activated[id]; !ok || id == current {
				continue
			}
			if _, ok := stored[id]; ok {
				keepAct[id] = struct{}{}
			}
		}
	}
	var drop []string
	keptActivated, keptUnactivated := 0, 0
	for i := len(ids) - 1; i >= 0; i-- { // newest first
		id := ids[i]
		if id == current {
			continue
		}
		if _, ok := opts.Activated[id]; ok {
			if keepAct != nil {
				if _, keep := keepAct[id]; keep {
					continue
				}
			} else if keptActivated < keepActivated {
				keptActivated++
				continue
			}
		} else if keptUnactivated < keepUnactivated {
			keptUnactivated++
			continue
		}
		drop = append(drop, id)
	}
	var errs []error
	for _, id := range drop {
		if err := os.RemoveAll(Dir(stateDir, id)); err != nil {
			errs = append(errs, fmt.Errorf("remove generation %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// DeclaredTargets returns absolute targets from the generation file map + unlink.
func DeclaredTargets(man Manifest) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(t string) {
		if t == "" {
			return
		}
		if _, ok := seen[t]; ok {
			return
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	for _, f := range man.Files {
		add(f.Target)
	}
	for _, u := range man.Unlink {
		if abs, err := resolveTarget(u); err == nil {
			add(abs)
		} else {
			add(u)
		}
	}
	sort.Strings(out)
	return out
}

func writeJSONAtomic(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal json: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temp: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename temp to %s: %w", path, err)
	}
	return nil
}
