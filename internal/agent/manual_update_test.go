package agent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"probex/internal/protocol"
	"probex/internal/release"
)

func TestManualUpdateRequiresEnrolledToken(t *testing.T) {
	for _, token := range []string{"", "invalid-token"} {
		raw := fmt.Sprintf(`{"server":"ws://localhost","token":%q}`, token)
		cfg := putAgentConfig(t, raw)
		err := manualUpdate(t.Context(), cfg, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "enrolled node token") {
			t.Fatal(err)
		}
		after, err := os.ReadFile(cfg)
		if err != nil || string(after) != raw {
			t.Fatalf("modified enrollment configuration: %q (%v)", after, err)
		}
	}
}

func signedAgentOffer(t *testing.T) release.Offer {
	t.Helper()
	key, signer, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	prev := release.PublicKey
	release.PublicKey = base64.StdEncoding.EncodeToString(key)
	t.Cleanup(func() { release.PublicKey = prev })
	offer := release.Offer{Product: "agent", Version: "99.9.9", Target: updateTarget(), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("good")))}
	offer.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(signer, offer.SigningPayload()))
	return offer
}

func TestManualAgentUpdateReplies(t *testing.T) {
	offer := signedAgentOffer(t)
	unsigned := offer
	unsigned.Signature = ""
	report := protocol.Message{Type: "release_offer", Release: &offer, Size: 4}
	for _, tc := range []struct {
		name  string
		reply protocol.Message
		body  string
		want  string
	}{
		{"latest", protocol.Message{Type: "release_current", AgentVersion: protocol.Version}, "", ""},
		{"bad latest", protocol.Message{Type: "release_current"}, "", "invalid published"},
		{"rejected token", protocol.Message{Type: "error", Error: "invalid agent credentials"}, "", "invalid agent credentials"},
		{"unsupported reply", protocol.Message{Type: "welcome"}, "", "unexpected"},
		{"oversize", protocol.Message{Type: "release_offer", Release: &offer, Size: release.MaxBinarySize + 1}, "", "metadata or size"},
		{"unsigned", protocol.Message{Type: "release_offer", Release: &unsigned, Size: 4}, "", "invalid release signature"},
		{"truncated", report, "go", "length mismatch"},
		{"trailing", report, "goodx", "length mismatch"},
		{"digest mismatch", report, "oops", "SHA-256 mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			token := protocol.RandomID()
			raw := fmt.Sprintf(`{"server":"tcp://%s","token":%q,"auto_update":false}`, ln.Addr(), token)
			path := putAgentConfig(t, raw)
			done := make(chan error, 1)
			go func() {
				c, err := ln.Accept()
				if err != nil {
					done <- err
					return
				}
				defer c.Close()
				h, err := protocol.ReadNativeHello(c)
				if err == nil && (h.Purpose != "agent.update" || h.Token != token || h.Info == nil || h.Info.UpdateTarget != offer.Target || h.Info.AgentVersion != protocol.Version) {
					err = fmt.Errorf("unexpected manual update hello: %v", h.Purpose)
				}
				if err == nil {
					err = protocol.WriteFrameJSON(c, tc.reply)
				}
				if err == nil && tc.body != "" {
					_, err = io.WriteString(c, tc.body)
				}
				done <- err
			}()
			var out bytes.Buffer
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			err = manualUpdate(ctx, path, &out)
			if tc.want == "" {
				if err != nil || !strings.Contains(out.String(), "up to date") {
					t.Fatal(out.String(), err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %s, got %v", tc.want, err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			after, err := os.ReadFile(path)
			if err != nil || string(after) != raw {
				t.Fatal("update changed credentials", err)
			}
		})
	}
}
