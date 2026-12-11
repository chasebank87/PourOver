package selfupdate

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/chasebank87/PourOver/internal/ui"
)

const (
	defaultRepo = "chasebank87/PourOver"
	// checksumsAsset matches the GoReleaser checksum name_template.
	checksumsAsset = "checksums.txt"
	// maxChecksumsSize bounds the checksums.txt download.
	maxChecksumsSize = 1 << 20
)

// ErrDevBuild is returned when the current version is not a release (for
// example "dev" or empty) and Options.Force is unset. Replacing a development
// build with a release is a deliberate choice, so it must be forced.
var ErrDevBuild = errors.New("not a release build")

// Release is a subset of the GitHub releases API payload.
type Release struct {
	TagName string  `json:"tag_name"`
	Assets  []Asset `json:"assets"`
}

// Asset is a downloadable release file.
type Asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// HTTPDoer abstracts http.Client for tests.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// Options controls a self-update check/apply.
type Options struct {
	Repo       string // owner/name
	Current    string // current version (e.g. "0.1.0" or "dev")
	Executable string // path to replace; empty = os.Executable()
	Client     HTTPDoer
	Stdout     io.Writer
	// Force allows replacing a non-release (development) build with the
	// latest release. Without it, CheckAndApply returns ErrDevBuild.
	Force bool
}

// Result describes what a self-update attempt did.
type Result struct {
	Updated     bool
	CurrentTag  string
	LatestTag   string
	DownloadURL string
}

// CheckAndApply fetches the latest GitHub release and replaces the binary when
// newer. The downloaded archive is verified against the release's
// checksums.txt; a missing or mismatched checksum aborts the update.
func CheckAndApply(opts Options) (Result, error) {
	if opts.Repo == "" {
		opts.Repo = defaultRepo
	}
	if opts.Client == nil {
		opts.Client = &http.Client{Timeout: 60 * time.Second}
	}
	if opts.Stdout == nil {
		opts.Stdout = io.Discard
	}
	current := strings.TrimPrefix(opts.Current, "v")
	// Never replace a binary Homebrew owns, even with Force. Check before the
	// dev-build gate so a keg with a non-release version gets the brew advice,
	// not a suggestion to force the update.
	if homebrewOwns(opts.Executable) {
		return Result{CurrentTag: current}, ErrHomebrewManaged
	}
	devBuild := !IsReleaseVersion(current)
	if devBuild && !opts.Force {
		label := current
		if label == "" {
			label = "unknown"
		}
		return Result{CurrentTag: current}, fmt.Errorf("pourover version %q is %w; force the update to replace it with the latest release", label, ErrDevBuild)
	}

	exe := opts.Executable
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil {
			return Result{}, fmt.Errorf("resolve executable: %w", err)
		}
		exe, err = filepath.EvalSymlinks(exe)
		if err != nil {
			return Result{}, fmt.Errorf("resolve executable: %w", err)
		}
	}
	release, err := fetchLatest(opts.Client, opts.Repo)
	if err != nil {
		return Result{}, err
	}
	latest := strings.TrimPrefix(release.TagName, "v")
	res := Result{CurrentTag: current, LatestTag: latest}

	if !devBuild && !isNewer(latest, current) {
		ui.Successf(opts.Stdout, "☕ PourOver is up to date (%s).", current)
		return res, nil
	}

	archive, err := findArchive(release, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return res, err
	}
	res.DownloadURL = archive.BrowserDownloadURL
	sum, err := expectedChecksum(opts.Client, release, archive.Name)
	if err != nil {
		return res, err
	}
	ui.Mutedf(opts.Stdout, "Updating PourOver %s -> %s...", current, latest)

	if err := replaceFromArchive(opts.Client, archive.BrowserDownloadURL, sum, exe); err != nil {
		return res, err
	}
	res.Updated = true
	ui.Successf(opts.Stdout, "☕ Updated PourOver to %s.", latest)
	return res, nil
}

// githubToken returns GH_TOKEN or GITHUB_TOKEN when set. The value is only
// sent as an Authorization header to api.github.com and never logged.
func githubToken() string {
	for _, k := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func fetchLatest(client HTTPDoer, repo string) (Release, error) {
	token := githubToken()
	resp, err := getLatest(client, repo, token)
	if err != nil {
		return Release{}, err
	}
	if resp.StatusCode == http.StatusUnauthorized && token != "" {
		// A stale or invalid token should not block public release lookups.
		resp.Body.Close()
		resp, err = getLatest(client, repo, "")
		if err != nil {
			return Release{}, err
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return Release{}, fmt.Errorf("fetch release: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var rel Release
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return Release{}, fmt.Errorf("decode release: %w", err)
	}
	if rel.TagName == "" {
		return Release{}, fmt.Errorf("release missing tag_name")
	}
	return rel, nil
}

func getLatest(client HTTPDoer, repo, token string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, "https://api.github.com/repos/"+repo+"/releases/latest", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "pourover-selfupdate")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch release: %w", err)
	}
	return resp, nil
}

func findArchive(rel Release, goos, goarch string) (Asset, error) {
	// Matches goreleaser name_template: pourover_{version}_darwin_{arch}.tar.gz
	needle := fmt.Sprintf("_%s_%s.tar.gz", goos, goarch)
	for _, a := range rel.Assets {
		if strings.HasSuffix(a.Name, needle) && strings.HasPrefix(a.Name, "pourover_") {
			return a, nil
		}
	}
	return Asset{}, fmt.Errorf("no %s/%s archive in release %s", goos, goarch, rel.TagName)
}

// expectedChecksum downloads the release's checksums.txt and returns the
// lowercase hex SHA-256 recorded for archiveName.
func expectedChecksum(client HTTPDoer, rel Release, archiveName string) (string, error) {
	var url string
	for _, a := range rel.Assets {
		if a.Name == checksumsAsset {
			url = a.BrowserDownloadURL
			break
		}
	}
	if url == "" {
		return "", fmt.Errorf("release %s has no %s; refusing to install an unverified binary", rel.TagName, checksumsAsset)
	}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "pourover-selfupdate")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", checksumsAsset, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: HTTP %d", checksumsAsset, resp.StatusCode)
	}
	sum, err := parseChecksum(io.LimitReader(resp.Body, maxChecksumsSize), archiveName)
	if err != nil {
		return "", fmt.Errorf("release %s: %w", rel.TagName, err)
	}
	return sum, nil
}

// parseChecksum finds name in sha256sum-format text ("<hex>  <file>").
func parseChecksum(r io.Reader, name string) (string, error) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) != 2 {
			continue
		}
		file := strings.TrimPrefix(fields[1], "*")
		if file != name {
			continue
		}
		sum := strings.ToLower(fields[0])
		if b, err := hex.DecodeString(sum); err != nil || len(b) != sha256.Size {
			return "", fmt.Errorf("%s has a malformed checksum for %s", checksumsAsset, name)
		}
		return sum, nil
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("read %s: %w", checksumsAsset, err)
	}
	return "", fmt.Errorf("%s has no entry for %s; refusing to install an unverified binary", checksumsAsset, name)
}

func replaceFromArchive(client HTTPDoer, url, wantSHA256, exePath string) error {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "pourover-selfupdate")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download: HTTP %d", resp.StatusCode)
	}

	tmpDir, err := os.MkdirTemp("", "pourover-update-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	archive, err := os.Create(filepath.Join(tmpDir, "archive.tar.gz"))
	if err != nil {
		return err
	}
	defer archive.Close()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(archive, h), resp.Body); err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != wantSHA256 {
		return fmt.Errorf("checksum mismatch for downloaded archive: got sha256 %s, want %s", got, wantSHA256)
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}

	binPath, err := extractBinary(archive, tmpDir, "pourover")
	if err != nil {
		return err
	}

	info, err := os.Stat(exePath)
	if err != nil {
		return err
	}
	tmpExe := exePath + ".new"
	data, err := os.ReadFile(binPath)
	if err != nil {
		return err
	}
	if err := os.WriteFile(tmpExe, data, info.Mode()); err != nil {
		_ = os.Remove(tmpExe)
		return fmt.Errorf("write temp binary: %w", err)
	}
	if err := os.Rename(tmpExe, exePath); err != nil {
		_ = os.Remove(tmpExe)
		return fmt.Errorf("replace binary: %w", err)
	}
	_ = ensurePourAlias(exePath)
	return nil
}

// ensurePourAlias creates or refreshes a "pour" symlink beside the pourover binary.
func ensurePourAlias(exePath string) error {
	dir := filepath.Dir(exePath)
	alias := filepath.Join(dir, "pour")
	target := filepath.Base(exePath)
	if info, err := os.Lstat(alias); err == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			return nil // do not replace a real file named pour
		}
		if err := os.Remove(alias); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.Symlink(target, alias)
}

func extractBinary(r io.Reader, destDir, name string) (string, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return "", fmt.Errorf("gzip: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		base := filepath.Base(hdr.Name)
		if base != name || hdr.Typeflag != tar.TypeReg {
			continue
		}
		out := filepath.Join(destDir, name)
		f, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return "", err
		}
		if _, err := io.Copy(f, tr); err != nil {
			_ = f.Close()
			return "", err
		}
		if err := f.Close(); err != nil {
			return "", err
		}
		return out, nil
	}
	return "", fmt.Errorf("archive missing %s binary", name)
}
