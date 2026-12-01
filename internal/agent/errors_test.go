package agent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"probex/internal/protocol"
	"strings"
	"testing"
	"time"
)

func TestConnectionDiagnostics(t *testing.T) {
	for _, test := range []struct {
		err  error
		ca   bool
		want string
	}{
		{x509.UnknownAuthorityError{}, false, "requires --ca"},
		{x509.UnknownAuthorityError{}, true, "supplied CA does not trust"},
		{x509.HostnameError{Certificate: &x509.Certificate{}, Host: "wrong"}, true, "SANs"},
		{x509.CertificateInvalidError{Cert: &x509.Certificate{}, Reason: x509.Expired}, true, "device time"},
		{&net.DNSError{Err: "no such host", Name: "example.invalid"}, false, "DNS lookup failed"},
		{&net.OpError{Op: "dial", Err: errors.New("connection refused")}, false, "server connection failed"},
	} {
		err := connectionError(fmt.Errorf("dial: %w", test.err), test.ca)
		if !strings.Contains(err.Error(), test.want) || !errors.Is(err, test.err) {
			t.Fatal(test.want, err)
		}
	}
}

func TestRegistrationDiagnostics(t *testing.T) {
	for _, test := range []struct{ message, want string }{
		{"registration disabled", "does not allow self-registration"},
		{"node name already exists", "different --name"},
		{"invalid node name", "1–64 bytes"},
		{"node not found", "--rejoin"},
	} {
		t.Run(test.message, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				if _, err := protocol.ReadNativeHello(conn); err != nil {
					t.Error(err)
					return
				}
				err = protocol.WriteFrameJSON(conn, protocol.Message{Type: "error", Code: "denied", Error: test.message})
				if err != nil {
					t.Error(err)
				}
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			err = Run(ctx, Config{Server: "tcp://" + ln.Addr().String(), Name: "node", State: filepath.Join(t.TempDir(), "state.json")})
			var permanent *permanentError
			if !errors.As(err, &permanent) || !strings.Contains(err.Error(), test.want) {
				t.Fatal("not actionable or did not stop", err)
			}
		})
	}
}

func TestTLSProtocolMismatchStops(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer server.Close()
	err := Run(context.Background(), Config{Server: "tls://" + server.Listener.Addr().String(), Name: "node", State: filepath.Join(t.TempDir(), "state.json")})
	if err == nil || !strings.Contains(err.Error(), "does not provide TLS") {
		t.Fatal("TLS mismatch did not stop with actionable error", err)
	}
}

func TestTLSMissingAndValidCADiagnostics(t *testing.T) {
	server := httptest.NewUnstartedServer(nil)
	server.TLS = &tls.Config{NextProtos: []string{protocol.NativeALPN}}
	server.Config.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){
		protocol.NativeALPN: func(_ *http.Server, conn *tls.Conn, _ http.Handler) {
			if _, err := protocol.ReadNativeHello(conn); err == nil {
				_ = protocol.WriteFrameJSON(conn, protocol.Message{Type: "error", Code: "denied", Error: "registration disabled"})
			}
		},
	}
	server.StartTLS()
	defer server.Close()
	config := Config{Server: "tls://" + server.Listener.Addr().String(), Name: "node", State: filepath.Join(t.TempDir(), "state.json")}
	err := Run(context.Background(), config)
	var verification *tls.CertificateVerificationError
	if !errors.As(err, &verification) || !strings.Contains(err.Error(), "requires --ca") {
		t.Fatal("missing CA diagnostic", err)
	}
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0644); err != nil {
		t.Fatal(err)
	}
	config.CA = ca
	err = Run(context.Background(), config)
	if err == nil || !strings.Contains(err.Error(), "does not allow self-registration") {
		t.Fatal("valid CA did not reach registration", err)
	}
}
