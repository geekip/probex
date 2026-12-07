package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const DefaultRepo = "geekip/probex"
const manifestLimit = 1 << 20
const binaryTimeout = 5 * time.Minute

func DefaultGitHubProxies() []string {
	return []string{
		"https://gh-proxy.org",
		"https://ghfast.top",
		"https://githubproxy.cc",
		"https://github.akams.cn",
	}
}

// Source locates the release manifest and its assets using the server configuration.
type Source struct {
	kind    string
	root    string
	proxies []string
}

var repositoryName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_.-]+$`)

func NewSource(kind, uri string, proxies []string, configDir string) (*Source, error) {
	s := &Source{kind: kind, root: uri}
	switch kind {
	case "github":
		if !repositoryName.MatchString(uri) || path.Base(uri) == "." || path.Base(uri) == ".." {
			return nil, errors.New("auto_update.release_uri must be a GitHub owner/repo")
		}
		for _, proxy := range proxies {
			base, err := httpBase(proxy)
			if err != nil {
				return nil, fmt.Errorf("auto_update.github_proxies: %w", err)
			}
			s.proxies = append(s.proxies, base)
		}
	case "url":
		base, err := httpBase(uri)
		if err != nil {
			return nil, fmt.Errorf("auto_update.release_uri: %w", err)
		}
		s.root = base
	case "local":
		if uri == "" || strings.Contains(uri, "://") {
			return nil, errors.New("auto_update.release_uri must be a local directory")
		}
		if !filepath.IsAbs(uri) {
			s.root = filepath.Join(configDir, uri)
		}
	default:
		return nil, errors.New("auto_update.release_type must be github, url or local")
	}
	return s, nil
}

func httpBase(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return "", errors.New("expected an HTTP(S) base URL without credentials, query or fragment")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func (s *Source) assetLocation(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || raw == "" || u.User != nil || strings.Contains(raw, "#") {
		return "", errors.New("invalid release asset location")
	}
	if s.kind == "github" {
		asset, repoMatch := strings.CutPrefix(strings.ToLower(u.Path), "/"+strings.ToLower(s.root)+"/releases/download/")
		if u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") || u.RawQuery != "" || u.ForceQuery ||
			!repoMatch || !strings.Contains(asset, "/") ||
			path.Clean(u.Path) != u.Path || strings.Contains(u.Path, "\\") {
			return "", errors.New("expected a public GitHub release asset URL in the configured repository")
		}
		return raw, nil
	}
	if s.kind == "url" && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" {
		return raw, nil
	}
	relative := strings.TrimPrefix(u.Path, "./")
	local, err := filepath.Localize(relative)
	if err != nil || relative == "." || u.IsAbs() || u.Host != "" || strings.ContainsAny(relative, "\\:") || u.ForceQuery || u.RawQuery != "" {
		return "", errors.New("expected a relative release asset path")
	}
	if s.kind == "local" {
		return local, nil
	}
	return s.root + "/" + (&url.URL{Path: relative}).EscapedPath(), nil
}

func (s *Source) Fetch(ctx context.Context) (Manifest, error) {
	location := "release.json"
	switch s.kind {
	case "github":
		api := "https://api.github.com/repos/" + s.root + "/releases/latest"
		_, err := s.read(ctx, api, nil, func(data []byte) error {
			var latest struct {
				Assets []struct {
					Name string `json:"name"`
					URL  string `json:"browser_download_url"`
				} `json:"assets"`
			}
			if err := json.Unmarshal(data, &latest); err != nil {
				return err
			}
			for _, asset := range latest.Assets {
				if asset.Name == "release.json" {
					var err error
					location, err = s.assetLocation(asset.URL)
					return err
				}
			}
			return errors.New("latest GitHub release has no release.json attachment")
		}, "")
		if err != nil {
			return Manifest{}, fmt.Errorf("latest GitHub release: %w", err)
		}
	case "url":
		location = s.root + "/release.json"
	}
	var manifest Manifest
	_, err := s.read(ctx, location, nil, func(data []byte) error {
		var err error
		manifest, err = s.parseManifest(data)
		return err
	}, "")
	if err != nil {
		return Manifest{}, fmt.Errorf("release manifest: %w", err)
	}
	return manifest, nil
}

func (s *Source) Download(ctx context.Context, location string, offer Offer) ([]byte, error) {
	address, err := s.assetLocation(location)
	if err != nil {
		return nil, err
	}
	if s.kind == "local" {
		return s.read(ctx, address, &offer, nil, "")
	}
	return s.cachedDownload(ctx, address, offer)
}

// For release documents decode checks the JSON before accepting a mirror;
// for binaries offer supplies the digest already authenticated by the caller.
func (s *Source) read(ctx context.Context, address string, offer *Offer, decode func([]byte) error, cachePath string) ([]byte, error) {
	limit, timeout := int64(manifestLimit), 15*time.Second
	if offer != nil {
		limit, timeout = MaxBinarySize, binaryTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.kind == "local" {
		data, err := readLocal(ctx, s.root, address, limit)
		if err == nil {
			if offer != nil {
				err = offer.checkBinary(data)
			} else {
				err = decode(data)
			}
		}
		if err != nil {
			return nil, err
		}
		return data, nil
	}

	// Each object starts at its public origin. Share one deadline across attempts
	// so a hung origin leaves time for the configured mirrors.
	candidates := []string{address}
	for _, proxy := range s.proxies {
		candidates = append(candidates, proxy+"/"+address)
	}
	deadline, _ := ctx.Deadline()
	var failures []error
	for i, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		attempt, done := context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(candidates)-i))
		data, err := readHTTP(attempt, candidate, limit, offer, cachePath)
		done()
		if err == nil && decode != nil {
			err = decode(data)
		}
		if err == nil {
			return data, nil
		}
		var diskError *os.PathError
		if errors.As(err, &diskError) {
			return nil, err // Changing the upstream cannot repair a local staging error.
		}
		// Do not log asset URLs: a self-hosted URL can contain private query parameters.
		host, _ := url.Parse(candidate)
		failures = append(failures, fmt.Errorf("%s: %w", host.Host, err))
	}
	return nil, errors.Join(failures...)
}

func readLocal(ctx context.Context, dir, name string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Stat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular release file", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	stop := context.AfterFunc(ctx, func() { f.Close() })
	defer stop()
	return readLimited(f, info.Size(), limit)
}

func readHTTP(ctx context.Context, address string, limit int64, offer *Offer, cachePath string) (data []byte, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if e, ok := err.(*url.Error); ok {
			return nil, e.Err
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	if resp.ContentLength > limit {
		return nil, errors.New("release file exceeds size limit")
	}
	// Metadata is short-lived. Binary partials live next to their final
	// cache slot under its inter-process lock, so publication is atomic.
	var f *os.File
	if cachePath == "" {
		f, err = os.CreateTemp("", "probex-release-*")
	} else {
		f, err = os.OpenFile(cachePath+".part", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	}
	if err != nil {
		return nil, fmt.Errorf("stage release download: %w", err)
	}
	defer func() {
		finalize := f.Close()
		if finalize == nil && err == nil && cachePath != "" {
			finalize = os.Rename(f.Name(), cachePath)
			if finalize == nil {
				return
			}
		}
		if cleanup := errors.Join(finalize, os.Remove(f.Name())); cleanup != nil {
			data, err = nil, errors.Join(err, cleanup)
		}
	}()
	size, err := io.Copy(f, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if size > limit {
		return nil, errors.New("release file exceeds size limit")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data = make([]byte, size)
	if _, err := f.ReadAt(data, 0); err != nil {
		return nil, err
	}
	if offer != nil {
		// Verify the bytes actually read back from disk before replacing an
		// older cached artifact and returning these bytes for transmission.
		if err := offer.checkBinary(data); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return data, nil
}

func readLimited(r io.Reader, size, limit int64) ([]byte, error) {
	if size > limit {
		return nil, errors.New("release file exceeds size limit")
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.New("release file exceeds size limit")
	}
	return data, err
}
