package release

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func signedOffer(t *testing.T, data []byte) Offer {
	t.Helper()
	return signedOfferFor(t, data, "linux-amd64")
}

func signedOfferFor(t *testing.T, data []byte, target string) Offer {
	t.Helper()
	key, signer, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	before := PublicKey
	PublicKey = base64.StdEncoding.EncodeToString(key)
	t.Cleanup(func() { PublicKey = before })
	sum := sha256.Sum256(data)
	o := Offer{Product: "agent", Version: "1.1.0", Target: target, SHA256: hex.EncodeToString(sum[:])}
	o.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(signer, o.SigningPayload()))
	return o
}

func TestSignedOfferBindings(t *testing.T) {
	o := signedOffer(t, []byte("artifact"))
	const current = "1.0.0"
	check := func(o Offer, product, current, target string, valid bool) {
		t.Helper()
		if err := o.Verify(product, current, target); (err == nil) != valid {
			t.Fatalf("verify product %s version %s target %s: %v", product, current, target, err)
		}
	}
	check(o, o.Product, current, o.Target, true)
	check(o, "server", current, o.Target, false)
	check(o, o.Product, current, "windows-amd64", false)
	check(o, o.Product, o.Version, o.Target, false)
	check(o, o.Product, "2.0.0", o.Target, false)
	for _, change := range []func(*Offer){
		func(o *Offer) { o.Product = "server" },
		func(o *Offer) { o.Version = "1.1.1" },
		func(o *Offer) { o.Target = "darwin-arm64" },
		func(o *Offer) { o.SHA256 = strings.Repeat("f", 64) },
		func(o *Offer) { o.Signature = "" },
	} {
		altered := o
		change(&altered)
		check(altered, altered.Product, current, altered.Target, false)
	}
	o.SHA256 = strings.ToUpper(o.SHA256)
	check(o, o.Product, current, o.Target, true)
	PublicKey = ""
	check(o, o.Product, current, o.Target, false)
}

func TestDownloadVerifiesBeforeReturning(t *testing.T) {
	isolateReleaseCache(t)
	o := signedOffer(t, []byte("complete"))
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			fmt.Fprint(w, "complete")
		case "/tampered":
			fmt.Fprint(w, "different")
		case "/large":
			w.Header().Set("Content-Length", fmt.Sprint(MaxBinarySize+1))
		default:
			http.NotFound(w, r)
		}
	}))
	defer host.Close()
	source, err := NewSource("url", host.URL, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/tampered", "/large", "/missing", "/ok"} {
		got, err := source.Download(context.Background(), host.URL+path, o)
		if path == "/ok" {
			if err != nil || string(got) != "complete" {
				t.Fatalf("valid download: %q, %v", got, err)
			}
		} else if err == nil || got != nil {
			t.Fatalf("%s: returned %q, %v", path, got, err)
		}
	}
}
