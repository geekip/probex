package release

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

type releaseTransport func(*http.Request) (*http.Response, error)

func (f releaseTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func overrideDownloadHTTP(t *testing.T, f releaseTransport) {
	t.Helper()
	original := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: f}
	t.Cleanup(func() { http.DefaultClient = original })
}

func TestGitHubSource(t *testing.T) {
	isolateReleaseCache(t)
	const repo = "geekip/probex"
	const api = "https://api.github.com/repos/" + repo + "/releases/latest"
	const manifestURL = "https://github.com/" + repo + "/releases/download/v42/release.json"
	const binaryURL = "https://github.com/" + repo + "/releases/download/v42/probex-server-linux-amd64"
	const mirror1 = "https://p1.test"
	const mirror2 = "https://p2.test"
	const build = "signed release binary"
	offer := signedOffer(t, []byte(build))
	badManifest := "not JSON"
	goodManifest := fmt.Sprintf(`{"server":{"version":"1.1.0","assets":{"linux-amd64":{"url":%q,"sha256":%q}}},"agent":{"version":"1.2.0","assets":{"linux-amd64":{"url":"https://github.com/geekip/probex/releases/download/v42/probex-agent-linux-amd64"}}}}`, binaryURL, offer.SHA256)
	releaseJSON := fmt.Sprintf(`{"tag_name":"v42","assets":[{"name":"release.json.sig","browser_download_url":"https://other.test/irrelevant"},{"name":"release.json","browser_download_url":%q}]}`, manifestURL)
	var requested []string
	overrideDownloadHTTP(t, func(r *http.Request) (*http.Response, error) {
		address := r.URL.String()
		requested = append(requested, address)
		code, body := http.StatusOK, ""
		switch address {
		case api:
			code = http.StatusForbidden
		case mirror1 + "/" + api:
			body = releaseJSON
		case manifestURL:
			body = badManifest
		case mirror1 + "/" + manifestURL:
			code = http.StatusNotFound
		case mirror2 + "/" + manifestURL:
			body = goodManifest
		case binaryURL:
			body = "damaged"
		case mirror1 + "/" + binaryURL:
			body = build
		default:
			t.Fatalf("unexpected URL %s", address)
		}
		return &http.Response{StatusCode: code, Status: http.StatusText(code), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	s, err := NewSource("github", repo, []string{mirror1 + "/", mirror2}, "")
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.Fetch(t.Context())
	if err != nil || m.Server.Version != "1.1.0" || m.Agent.Version != "1.2.0" {
		t.Fatalf("manifest: %+v %v", m, err)
	}
	data, err := s.Download(t.Context(), m.Server.Assets["linux-amd64"].URL, offer)
	if err != nil || string(data) != build {
		t.Fatalf("asset: %q %v", data, err)
	}
	expected := []string{api, mirror1 + "/" + api, manifestURL, mirror1 + "/" + manifestURL, mirror2 + "/" + manifestURL, binaryURL, mirror1 + "/" + binaryURL}
	if !reflect.DeepEqual(requested, expected) {
		t.Fatalf("requests: %q", requested)
	}
}

func TestGitHubLatestMissingManifest(t *testing.T) {
	source, err := NewSource("github", "owner/repo", []string{}, "")
	if err != nil {
		t.Fatal(err)
	}
	requests := 0
	overrideDownloadHTTP(t, func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.String() != "https://api.github.com/repos/owner/repo/releases/latest" {
			t.Fatalf("unexpected request to %s", r.URL)
		}
		body := `{"assets":[{"name":"release.json.sig","browser_download_url":"https://github.com/owner/repo/releases/download/v2/release.json.sig"}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	if _, err := source.Fetch(t.Context()); err == nil || !strings.Contains(err.Error(), "no release.json attachment") || requests != 1 {
		t.Fatalf("got %v after %d requests", err, requests)
	}
}

func TestReleaseSourceRejectsUnsafeLocations(t *testing.T) {
	for _, value := range []string{"https://github.com/owner/repo", "../repo", "owner/..", "owner/repo/path", "owner/repo?token=x", "owner"} {
		if _, err := NewSource("github", value, nil, ""); err == nil {
			t.Errorf("accepted repository %q", value)
		}
	}
	s, err := NewSource("github", "owner/repo", []string{"https://proxy.test"}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{
		"https://foreign.test/owner/repo/releases/download/v1/object",
		"https://github.com/other/repo/releases/download/v1/object",
		"https://github.com/owner/repo/releases/download/v1/object?token=x",
		"https://token@github.com/owner/repo/releases/download/v1/object",
		"https://github.com/owner/repo/releases/download/v1/%2e%2e/%2e%2e/object",
	} {
		if _, err := s.assetLocation(value); err == nil {
			t.Errorf("accepted asset %q", value)
		}
	}
}

func TestLocalReleaseSource(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "releases")
	if err := os.MkdirAll(filepath.Join(dir, "v1.1.0"), 0700); err != nil {
		t.Fatal(err)
	}
	data := []byte("local signed payload")
	o := signedOffer(t, data)
	if err := os.WriteFile(filepath.Join(dir, "v1.1.0", "agent"), data, 0600); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`{"agent":{"version":%q,"assets":{"linux-amd64":{"url":"v1.1.0/agent","sha256":%q,"signature":%q}}},"server":{"version":"1.0.0","assets":{"linux-amd64":{"url":"v1.0.0/server"}}}}`, o.Version, o.SHA256, o.Signature)
	if err := os.WriteFile(filepath.Join(dir, "release.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	overrideDownloadHTTP(t, func(r *http.Request) (*http.Response, error) {
		t.Fatalf("local source made an HTTP request: %s", r.URL)
		return nil, nil
	})
	s, err := NewSource("local", "./releases/", []string{"unused"}, base)
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.Fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Agent.Offer("agent", "linux-amd64").Verify("agent", "1.0.0", "linux-amd64"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Download(t.Context(), m.Agent.Assets[o.Target].URL, o)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("local download: %q %v", got, err)
	}
	for _, name := range []string{"../../private", "/etc/private", "http://mirror.test/file", "file:///root/file", "\\\\server\\share", "v1.1.0"} {
		if _, err := s.Download(t.Context(), name, o); err == nil {
			t.Errorf("accepted local asset %q", name)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "outside"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "outside"), filepath.Join(dir, "link")); err == nil {
		if _, err := s.Download(t.Context(), "link", o); err == nil {
			t.Fatal("followed symlink out of release root")
		}
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Fetch(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestManifestRequiresBothComponents(t *testing.T) {
	s, err := NewSource("url", "https://updates.example/archives/", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []string{`{}`, `null`, `{"agent":null}`, `{"agent":{}}`, `{"agent":{"version":"2.0.0","assets":{"linux-amd64":{"url":"a"}}}}`, `{"server":{"version":"2.0.0","assets":{"linux-amd64":{"url":"b"}}}}`, `{"agent":{"version":"2.0.0","assets":{"linux-amd64":{"url":"a"}}},"server":null}`} {
		if _, err := s.parseManifest([]byte(tt)); err == nil {
			t.Fatalf("accepted %s", tt)
		}
	}
	for _, source := range []string{"url", "local"} {
		local := t.TempDir()
		uri := local
		if source == "url" {
			uri = "http://localhost/files/"
		}
		dataSource, err := NewSource(source, uri, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{"bad/../x", "/x", "//elsewhere/x", "file:x"} {
			if _, err := dataSource.assetLocation(p); err == nil {
				t.Errorf("%s accepted %q", source, p)
			}
		}
	}
}

type bodyRead func([]byte) (int, error)

func (f bodyRead) Read(p []byte) (int, error) { return f(p) }

func TestRemoteReleaseStaging(t *testing.T) {
	for _, result := range []string{"success", "corrupt", "canceled", "interrupted", "too large"} {
		t.Run(result, func(t *testing.T) {
			dir := t.TempDir()
			for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
				t.Setenv(key, dir)
			}
			const content = "release payload"
			o := signedOffer(t, []byte(content))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			readDuringDownload := false
			overrideDownloadHTTP(t, func(r *http.Request) (*http.Response, error) {
				end := bodyRead(func(p []byte) (int, error) {
					entries, err := os.ReadDir(dir)
					if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "probex-release-") {
						t.Fatalf("staging files: %v, %v", entries, err)
					}
					info, err := entries[0].Info()
					if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
						t.Fatalf("staging file permissions: %v, %v", info, err)
					}
					data, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
					if err != nil || string(data) != content {
						t.Fatalf("staged %q, %v", data, err)
					}
					readDuringDownload = true
					switch result {
					case "interrupted":
						return 0, io.ErrUnexpectedEOF
					case "canceled":
						cancel()
					}
					return 0, io.EOF
				})
				body := io.MultiReader(strings.NewReader(content), end)
				return &http.Response{StatusCode: http.StatusOK, ContentLength: -1, Body: io.NopCloser(body)}, nil
			})
			limit := int64(len(content))
			if result == "corrupt" {
				o.SHA256 = strings.Repeat("0", 64)
			}
			if result == "too large" {
				limit--
			}
			data, err := readHTTP(ctx, "http://mirror.test/binary", limit, &o, "")
			if (err == nil) != (result == "success") || (result == "success" && string(data) != content) || (err != nil && data != nil) {
				t.Fatalf("unexpected download: %q, %v", data, err)
			}
			if !readDuringDownload && result != "too large" {
				t.Fatal("did not observe staging")
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatalf("staging file left behind: %v, %v", entries, err)
			}
		})
	}
}

func TestLocalReleaseRootOutsideConfigDirectory(t *testing.T) {
	dir, configDir := t.TempDir(), t.TempDir()
	const content = "offline release"
	if err := os.WriteFile(filepath.Join(dir, "binary"), []byte(content), 0400); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, filepath.Join(configDir, "unused-temp-dir"))
	}
	source, err := NewSource("local", dir, nil, configDir)
	if err != nil {
		t.Fatal(err)
	}
	data, err := source.Download(t.Context(), "binary", signedOffer(t, []byte(content)))
	if err != nil || string(data) != content {
		t.Fatalf("absolute local root: %q, %v", data, err)
	}
}
