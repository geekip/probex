package release

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/mod/semver"
)

// PublicKey is the base64-encoded Ed25519 release public key embedded at link time.
var PublicKey string

const MaxBinarySize = 64 << 20

type Offer struct {
	Product   string `json:"product"`
	Version   string `json:"version"`
	Target    string `json:"target"`
	SHA256    string `json:"sha256"`
	Signature string `json:"signature"`
}

func (c Component) Offer(product, target string) Offer {
	a := c.Assets[target]
	return Offer{Product: product, Version: c.Version, Target: target, SHA256: a.SHA256, Signature: a.Signature}
}

func (o Offer) SigningPayload() []byte {
	return []byte("probex-release-v1\n" + o.Product + "\n" + o.Version + "\n" + o.Target + "\n" + strings.ToLower(o.SHA256) + "\n")
}

func (o Offer) Verify(product, current, target string) error {
	if (product != "agent" && product != "server") || o.Product != product || o.Target != target || target == "" {
		return errors.New("release product or target does not match")
	}
	if !StableVersion(current) || !StableVersion(o.Version) || semver.Compare("v"+o.Version, "v"+current) <= 0 {
		return fmt.Errorf("release version %q must be newer than %q", o.Version, current)
	}
	if sum, err := hex.DecodeString(o.SHA256); err != nil || len(sum) != sha256.Size {
		return errors.New("release requires a SHA-256 digest")
	}
	key, err := base64.StdEncoding.DecodeString(PublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return errors.New("binary has no valid release public key")
	}
	sig, err := base64.StdEncoding.DecodeString(o.Signature)
	if err != nil || !ed25519.Verify(key, o.SigningPayload(), sig) {
		return errors.New("invalid release signature")
	}
	return nil
}

func (o Offer) checkBinary(data []byte) error {
	if len(data) == 0 || len(data) > MaxBinarySize {
		return fmt.Errorf("invalid release binary size %d", len(data))
	}
	sum := sha256.Sum256(data)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), o.SHA256) {
		return errors.New("release binary SHA-256 mismatch")
	}
	return nil
}
