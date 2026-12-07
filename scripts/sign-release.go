//go:build ignore

// Run with go run scripts/sign-release.go to derive the build key or sign release assets.
package main

import (
	"bufio"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"

	"golang.org/x/mod/semver"

	"probex/internal/release"
)

type signedDigest struct {
	SHA256    string `json:"sha256"`
	Signature string `json:"signature"`
}

func main() {
	log.SetFlags(0)
	seed, err := base64.StdEncoding.DecodeString(os.Getenv("PROBEX_RELEASE_SIGNING_KEY"))
	if err != nil || len(seed) != ed25519.SeedSize {
		log.Fatal("PROBEX_RELEASE_SIGNING_KEY must be a base64-encoded 32-byte Ed25519 seed")
	}
	key := ed25519.NewKeyFromSeed(seed)
	if len(os.Args) == 2 && os.Args[1] == "public-key" {
		fmt.Println(base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)))
		return
	}
	if len(os.Args) != 3 || os.Args[1] != "sign" {
		log.Fatal("usage: sign-release.go public-key | sign SHA256SUMS")
	}
	raw, err := os.ReadFile("release-versions.json")
	if err != nil {
		log.Fatal(err)
	}
	var versions map[string]string
	if err := json.Unmarshal(raw, &versions); err != nil {
		log.Fatal(err)
	}
	for _, product := range []string{"agent", "server"} {
		v := "v" + versions[product]
		if semver.Canonical(v) != v || semver.Prerelease(v) != "" {
			log.Fatalf("invalid %s version in release-versions.json", product)
		}
	}
	f, err := os.Open(os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	signed := make(map[string]signedDigest)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 2 {
			log.Fatal("invalid SHA256SUMS entry")
		}
		name := fields[1]
		if name == "README.md" || name == "THIRD_PARTY_NOTICES" {
			continue
		}
		target, server := strings.CutPrefix(name, "probex-server-")
		product := "server"
		if !server {
			var ok bool
			target, ok = strings.CutPrefix(name, "probex-agent-")
			if !ok {
				log.Fatalf("unexpected release asset %q", name)
			}
			product = "agent"
		}
		digest, err := hex.DecodeString(fields[0])
		if err != nil || len(digest) != 32 {
			log.Fatalf("invalid digest for %s", name)
		}
		o := release.Offer{Product: product, Version: versions[product], Target: strings.TrimSuffix(target, ".exe"), SHA256: hex.EncodeToString(digest)}
		signature := ed25519.Sign(key, o.SigningPayload())
		signed[name] = signedDigest{o.SHA256, base64.StdEncoding.EncodeToString(signature)}
	}
	if err := scanner.Err(); err != nil {
		log.Fatal(err)
	}
	if len(signed) == 0 {
		log.Fatal("no release binaries in SHA256SUMS")
	}
	if err := json.NewEncoder(os.Stdout).Encode(signed); err != nil {
		log.Fatal(err)
	}
}
