package release

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"golang.org/x/mod/semver"
)

type Asset struct {
	URL       string `json:"url"`
	SHA256    string `json:"sha256,omitempty"`
	Signature string `json:"signature,omitempty"`
}

type Component struct {
	Version string           `json:"version"`
	Assets  map[string]Asset `json:"assets"`
}

type Manifest struct {
	Agent  Component `json:"agent"`
	Server Component `json:"server"`
}

// StableVersion reports whether a version uses the stable X.Y.Z form.
func StableVersion(version string) bool {
	v := "v" + version
	return semver.Canonical(v) == v && semver.Prerelease(v) == ""
}

func (c Component) Available(current, target string) bool {
	_, exists := c.Assets[target]
	return exists && StableVersion(current) && StableVersion(c.Version) && semver.Compare("v"+c.Version, "v"+current) > 0
}

func (c Component) validate(s *Source) error {
	if !StableVersion(c.Version) || len(c.Assets) == 0 {
		return fmt.Errorf("expected a stable X.Y.Z version and at least one asset")
	}
	for target, asset := range c.Assets {
		if target == "" {
			return fmt.Errorf("empty release target")
		}
		if _, err := s.assetLocation(asset.URL); err != nil {
			return fmt.Errorf("asset %q: %w", target, err)
		}
		if asset.SHA256 != "" {
			sum, err := hex.DecodeString(asset.SHA256)
			if err != nil || len(sum) != sha256.Size {
				return fmt.Errorf("invalid sha256 for %q", target)
			}
		}
	}
	return nil
}

func (s *Source) parseManifest(data []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, err
	}
	if err := m.Agent.validate(s); err != nil {
		return Manifest{}, fmt.Errorf("agent: %w", err)
	}
	if err := m.Server.validate(s); err != nil {
		return Manifest{}, fmt.Errorf("server: %w", err)
	}
	return m, nil
}
