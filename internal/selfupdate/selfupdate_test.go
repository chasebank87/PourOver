package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestIsNewer(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"0.2.0", "0.1.0", true},
		{"0.1.0", "0.1.0", false},
		{"0.1.0", "0.2.0", false},
		{"0.1.1", "0.1.0", true},
		{"v0.1.1", "0.1.0", true},
		{"0.10.0", "0.9.0", true},
		{"0.9.0", "0.10.0", false},
		{"1.0.0", "0.99.99", true},
		// Prereleases sort before the release.
		{"1.0.0", "1.0.0-rc1", true},
		{"1.0.0-rc1", "1.0.0", false},
		{"1.0.0-rc.2", "1.0.0-rc.1", true},
		{"1.0.0-rc.10", "1.0.0-rc.2", true},
		{"1.0.0-rc.1", "1.0.0-beta", true},
		{"1.0.0-alpha.1", "1.0.0-alpha", true},
		{"1.0.0-alpha", "1.0.0-1", true},
		{"1.0.1-rc1", "1.0.0", true},
		// Build metadata is ignored.
		{"1.0.0+abc", "1.0.0", false},
		// Non-semver on either side is never "newer".
		{"1.0.0", "dev", false},
		{"1.0.0", "", false},
		{"latest", "1.0.0", false},
		{"1.0.0", "1.0.x", false},
	}
	for _, tc := range cases {
		if got := isNewer(tc.latest, tc.current); got != tc.want {
			t.Errorf("isNewer(%q,%q)=%v want %v", tc.latest, tc.current, got, tc.want)
		}
	}
}

func TestIsReleaseVersion(t *testing.T) {
	for v, want := range map[string]bool{
		"0.1.0":         true,
		"v1.2.3":        true,
		"1.0.0-rc1":     true,
		"1.2":           true,
		"dev":           false,
		"":              false,
		"1.2.3.4":       false,
		"1.0.0-":        false,
		"1.0.0-rc..1":   false,
		"none":          false,
		"0.1.0+dirty":   true,
		"1.0.0-rc1+sha": true,
	} {
		if got := IsReleaseVersion(v); got != want {
			t.Errorf("IsReleaseVersion(%q)=%v want %v", v, got, want)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

// fakeRelease serves a v0.2.0 release with archives for the host platform.
type fakeRelease struct {
	t         *testing.T
	archive   []byte
	checksums string // body of checksums.txt; "" omits the asset
	apiAuth   []string
	assetAuth []string
	apiStatus func(auth string) int
}

func newFakeRelease(t *testing.T, payload []byte) *fakeRelease {
	archive := buildTestArchive(t, payload)
	sum := sha256.Sum256(archive)
	return &fakeRelease{
		t:         t,
		archive:   archive,
		checksums: fmt.Sprintf("%x  %s\n%x  pourover_0.2.0_other_arch.tar.gz\n", sum, hostArchiveName(), sha256.Sum256([]byte("x"))),
	}
}

func hostArchiveName() string {
	return fmt.Sprintf("pourover_0.2.0_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
}

func (f *fakeRelease) Do(req *http.Request) (*http.Response, error) {
	resp := func(code int, body []byte) (*http.Response, error) {
		return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
	}
	switch {
	case strings.Contains(req.URL.Path, "/releases/latest"):
		auth := req.Header.Get("Authorization")
		f.apiAuth = append(f.apiAuth, auth)
		if f.apiStatus != nil {
			if code := f.apiStatus(auth); code != http.StatusOK {
				return resp(code, []byte(`{"message":"Bad credentials"}`))
			}
		}
		assets := fmt.Sprintf(`{"name": %q, "browser_download_url": "https://example.com/%s"}`, hostArchiveName(), hostArchiveName())
		if f.checksums != "" {
			assets += `, {"name": "checksums.txt", "browser_download_url": "https://example.com/checksums.txt"}`
		}
		return resp(200, []byte(`{"tag_name": "v0.2.0", "assets": [`+assets+`]}`))
	case strings.HasSuffix(req.URL.Path, "/checksums.txt"):
		f.assetAuth = append(f.assetAuth, req.Header.Get("Authorization"))
		return resp(200, []byte(f.checksums))
	case strings.HasSuffix(req.URL.Path, ".tar.gz"):
		f.assetAuth = append(f.assetAuth, req.Header.Get("Authorization"))
		return resp(200, f.archive)
	default:
		f.t.Fatalf("unexpected URL %s", req.URL)
		return nil, nil
	}
}

func writeExe(t *testing.T) (dir, exe string) {
	t.Helper()
	dir = t.TempDir()
	exe = filepath.Join(dir, "pourover")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, exe
}

func clearTokens(t *testing.T) {
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
}

func TestCheckAndApply_UpdatesBinary(t *testing.T) {
	clearTokens(t)
	dir, exe := writeExe(t)
	client := newFakeRelease(t, []byte("new-binary"))

	var out strings.Builder
	res, err := CheckAndApply(Options{
		Repo:       "chasebank87/PourOver",
		Current:    "0.1.0",
		Executable: exe,
		Client:     client,
		Stdout:     &out,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Updated || res.LatestTag != "0.2.0" {
		t.Fatalf("result = %+v", res)
	}
	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new-binary" {
		t.Fatalf("binary = %q", got)
	}
	alias := filepath.Join(dir, "pour")
	target, err := os.Readlink(alias)
	if err != nil {
		t.Fatalf("pour alias: %v", err)
	}
	if target != "pourover" {
		t.Fatalf("pour -> %q, want pourover", target)
	}
}

func TestCheckAndApply_ChecksumMismatchFailsClosed(t *testing.T) {
	clearTokens(t)
	_, exe := writeExe(t)
	client := newFakeRelease(t, []byte("new-binary"))
	client.checksums = fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte("tampered")), hostArchiveName())

	res, err := CheckAndApply(Options{Current: "0.1.0", Executable: exe, Client: client})
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("err = %v, want checksum mismatch", err)
	}
	if res.Updated {
		t.Fatal("must not report Updated on mismatch")
	}
	assertExeUnchanged(t, exe)
}

func TestCheckAndApply_MissingChecksumsFailsClosed(t *testing.T) {
	clearTokens(t)
	_, exe := writeExe(t)
	client := newFakeRelease(t, []byte("new-binary"))
	client.checksums = ""

	_, err := CheckAndApply(Options{Current: "0.1.0", Executable: exe, Client: client})
	if err == nil || !strings.Contains(err.Error(), "no checksums.txt") {
		t.Fatalf("err = %v, want missing checksums.txt", err)
	}
	assertExeUnchanged(t, exe)
}

func TestCheckAndApply_MissingChecksumEntryFailsClosed(t *testing.T) {
	clearTokens(t)
	_, exe := writeExe(t)
	client := newFakeRelease(t, []byte("new-binary"))
	client.checksums = fmt.Sprintf("%x  pourover_0.2.0_other_arch.tar.gz\n", sha256.Sum256([]byte("x")))

	_, err := CheckAndApply(Options{Current: "0.1.0", Executable: exe, Client: client})
	if err == nil || !strings.Contains(err.Error(), "no entry for "+hostArchiveName()) {
		t.Fatalf("err = %v, want missing entry", err)
	}
	assertExeUnchanged(t, exe)
}

func assertExeUnchanged(t *testing.T, exe string) {
	t.Helper()
	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old-binary" {
		t.Fatalf("binary replaced despite failed verification: %q", got)
	}
	if _, err := os.Stat(exe + ".new"); !os.IsNotExist(err) {
		t.Fatalf("leftover temp binary: %v", err)
	}
}

func TestParseChecksum(t *testing.T) {
	good := strings.Repeat("ab", 32)
	body := "# comment\n" + good + "  other.tar.gz\n" + strings.ToUpper(good) + " *want.tar.gz\n"
	got, err := parseChecksum(strings.NewReader(body), "want.tar.gz")
	if err != nil || got != good {
		t.Fatalf("got %q err=%v", got, err)
	}
	if _, err := parseChecksum(strings.NewReader("zz  want.tar.gz\n"), "want.tar.gz"); err == nil {
		t.Fatal("expected malformed checksum error")
	}
	if _, err := parseChecksum(strings.NewReader(good+"  want.tar.gz.sig\n"), "want.tar.gz"); err == nil {
		t.Fatal("expected missing entry error for near-miss name")
	}
}

func TestCheckAndApply_DevBuildRequiresForce(t *testing.T) {
	clearTokens(t)
	for _, current := range []string{"dev", "", "abc123"} {
		_, exe := writeExe(t)
		client := newFakeRelease(t, []byte("new-binary"))
		_, err := CheckAndApply(Options{Current: current, Executable: exe, Client: client})
		if !errors.Is(err, ErrDevBuild) {
			t.Fatalf("current %q: err = %v, want ErrDevBuild", current, err)
		}
		if len(client.apiAuth) != 0 {
			t.Fatalf("current %q: dev guard should not hit the network", current)
		}
		assertExeUnchanged(t, exe)
	}
}

func TestCheckAndApply_DevBuildForceUpdates(t *testing.T) {
	clearTokens(t)
	_, exe := writeExe(t)
	client := newFakeRelease(t, []byte("new-binary"))
	res, err := CheckAndApply(Options{Current: "dev", Executable: exe, Client: client, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Updated {
		t.Fatalf("result = %+v, want Updated", res)
	}
}

func TestCheckAndApply_PrereleaseUpdatesToRelease(t *testing.T) {
	clearTokens(t)
	_, exe := writeExe(t)
	client := newFakeRelease(t, []byte("new-binary"))
	res, err := CheckAndApply(Options{Current: "0.2.0-rc1", Executable: exe, Client: client})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Updated {
		t.Fatalf("0.2.0-rc1 -> 0.2.0 should update; result = %+v", res)
	}
}

func TestFetchLatest_SendsTokenOnlyToAPI(t *testing.T) {
	clearTokens(t)
	t.Setenv("GITHUB_TOKEN", "secret-token")
	_, exe := writeExe(t)
	client := newFakeRelease(t, []byte("new-binary"))
	if _, err := CheckAndApply(Options{Current: "0.1.0", Executable: exe, Client: client}); err != nil {
		t.Fatal(err)
	}
	if len(client.apiAuth) != 1 || client.apiAuth[0] != "Bearer secret-token" {
		t.Fatalf("api auth = %q", client.apiAuth)
	}
	for _, a := range client.assetAuth {
		if a != "" {
			t.Fatalf("token leaked to asset download: %q", a)
		}
	}
}

func TestFetchLatest_GHTokenPreferred(t *testing.T) {
	t.Setenv("GH_TOKEN", "gh")
	t.Setenv("GITHUB_TOKEN", "github")
	if got := githubToken(); got != "gh" {
		t.Fatalf("githubToken() = %q, want gh", got)
	}
}

func TestFetchLatest_RetriesAnonymouslyOnBadToken(t *testing.T) {
	clearTokens(t)
	t.Setenv("GH_TOKEN", "stale-token")
	client := newFakeRelease(t, []byte("new-binary"))
	client.apiStatus = func(auth string) int {
		if auth != "" {
			return http.StatusUnauthorized
		}
		return http.StatusOK
	}
	rel, err := fetchLatest(client, defaultRepo)
	if err != nil {
		t.Fatal(err)
	}
	if rel.TagName != "v0.2.0" {
		t.Fatalf("tag = %q", rel.TagName)
	}
	if len(client.apiAuth) != 2 || client.apiAuth[1] != "" {
		t.Fatalf("api auth sequence = %q", client.apiAuth)
	}
}

func TestFetchLatest_ErrorDoesNotIncludeToken(t *testing.T) {
	clearTokens(t)
	t.Setenv("GH_TOKEN", "super-secret")
	client := newFakeRelease(t, nil)
	client.apiStatus = func(string) int { return http.StatusForbidden }
	_, err := fetchLatest(client, defaultRepo)
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "super-secret") {
		t.Fatalf("error leaks token: %v", err)
	}
}

func TestEnsurePourAlias_SkipsRegularFile(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "pourover")
	if err := os.WriteFile(exe, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "pour")
	if err := os.WriteFile(alias, []byte("other"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ensurePourAlias(exe); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(alias)
	if err != nil || string(data) != "other" {
		t.Fatalf("clobbered pour file: %q err=%v", data, err)
	}
}

func TestCheckAndApply_AlreadyCurrent(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "pourover")
	if err := os.WriteFile(exe, []byte("same"), 0o755); err != nil {
		t.Fatal(err)
	}
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body := `{"tag_name":"v0.1.0","assets":[{"name":"pourover_0.1.0_darwin_arm64.tar.gz","browser_download_url":"https://example.com/a.tar.gz"},{"name":"pourover_0.1.0_darwin_amd64.tar.gz","browser_download_url":"https://example.com/b.tar.gz"}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})
	res, err := CheckAndApply(Options{
		Current:    "0.1.0",
		Executable: exe,
		Client:     client,
		Stdout:     io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Updated {
		t.Fatal("should not update when already current")
	}
}

func buildTestArchive(t *testing.T, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{Name: "pourover", Mode: 0o755, Size: int64(len(payload))}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
