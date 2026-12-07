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
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"probex/internal/protocol"
)

func TestConnectionDiagnostics(t *testing.T) {
	for _, test := range []struct {
		err  error
		want string
	}{
		{x509.UnknownAuthorityError{}, "system trust store"},
		{x509.HostnameError{Certificate: &x509.Certificate{}, Host: "wrong"}, "SANs"},
		{x509.CertificateInvalidError{Cert: &x509.Certificate{}, Reason: x509.Expired}, "device time"},
		{&net.DNSError{Err: "no such host", Name: "example.invalid"}, "DNS lookup failed"},
		{&net.OpError{Op: "dial", Err: errors.New("connection refused")}, "server connection failed"},
	} {
		err := connectionError(fmt.Errorf("dial: %w", test.err))
		if !strings.Contains(err.Error(), test.want) || !errors.Is(err, test.err) {
			t.Fatal(test.want, err)
		}
	}
}

func agentTestHandler(t *testing.T, serve func(net.Conn)) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+protocol.AgentWebSocketPath, func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		conn := websocket.NetConn(r.Context(), ws, websocket.MessageBinary)
		defer conn.Close()
		serve(conn)
	})
	return mux
}

func registrationDenied(t *testing.T, message string) http.Handler {
	return agentTestHandler(t, func(conn net.Conn) {
		if _, err := protocol.ReadNativeHello(conn); err != nil {
			t.Error(err)
			return
		}
		if err := protocol.WriteFrameJSON(conn, protocol.Message{Type: "error", Code: "denied", Error: message}); err != nil {
			t.Error(err)
		}
	})
}

func TestRegistrationDiagnostics(t *testing.T) {
	for _, test := range []struct{ message, want string }{
		{"registration disabled", "does not allow self-registration"},
		{"node name already exists", "node token"},
		{"invalid node name", "1–64 bytes"},
		{"node not found", "new token"},
	} {
		t.Run(test.message, func(t *testing.T) {
			server := httptest.NewServer(registrationDenied(t, test.message))
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			err := Run(ctx, Config{Server: "ws://" + server.Listener.Addr().String(), ConfigPath: filepath.Join(t.TempDir(), "state.json")})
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
	err := Run(context.Background(), Config{Server: "wss://" + server.Listener.Addr().String(), ConfigPath: filepath.Join(t.TempDir(), "state.json")})
	if err == nil || !strings.Contains(err.Error(), "does not provide TLS") {
		t.Fatal("TLS mismatch did not stop with actionable error", err)
	}
}

func TestTLSUsesSystemTrust(t *testing.T) {
	if endpoint := os.Getenv("PROBEX_TEST_TLS_ENDPOINT"); endpoint != "" {
		path := putAgentConfig(t, fmt.Sprintf(`{"server":%q,"verify_tls":true}`, endpoint))
		err := Run(t.Context(), Config{ConfigPath: path})
		if err == nil || !strings.Contains(err.Error(), "registration disabled") {
			t.Fatal("system-trusted TLS did not reach registration", err)
		}
		return
	}
	server := httptest.NewUnstartedServer(registrationDenied(t, "registration disabled"))
	server.TLS = &tls.Config{NextProtos: []string{"h2", "http/1.1", protocol.NativeALPN}}
	server.EnableHTTP2 = true
	server.Config.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){
		protocol.NativeALPN: func(_ *http.Server, conn *tls.Conn, _ http.Handler) {
			if _, err := protocol.ReadNativeHello(conn); err != nil {
				t.Error(err)
				return
			}
			if err := protocol.WriteFrameJSON(conn, protocol.Message{Type: "error", Code: "denied", Error: "registration disabled"}); err != nil {
				t.Error(err)
			}
		},
	}
	server.StartTLS()
	defer server.Close()
	dir := t.TempDir()
	ca := filepath.Join(dir, "root.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"empty.pem": "", "invalid.pem": "invalid"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, scheme := range []string{"wss", "tls"} {
		t.Run(scheme, func(t *testing.T) {
			endpoint := scheme + "://" + server.Listener.Addr().String()
			config := Config{ConfigPath: putAgentConfig(t, fmt.Sprintf(`{"server":%q,"verify_tls":true}`, endpoint))}
			err := Run(context.Background(), config)
			var verification *tls.CertificateVerificationError
			if !errors.As(err, &verification) || !strings.Contains(err.Error(), "system trust store") {
				t.Fatal("missing CA diagnostic", err)
			}
			mismatched := fmt.Sprintf("%s://localhost:%d", scheme, server.Listener.Addr().(*net.TCPAddr).Port)
			for _, tc := range []struct{ name, endpoint, fields, want string }{
				{"private CA", endpoint, `"verify_tls":true,"ca_file":"root.pem"`, "registration disabled"},
				{"mismatched SAN", mismatched, `"verify_tls":true,"ca_file":"root.pem"`, "SANs"},
				{"default verification", mismatched, `"ca_file":"missing.pem"`, "registration disabled"},
				{"verification disabled", mismatched, `"verify_tls":false,"ca_file":"missing.pem"`, "registration disabled"},
				{"missing CA", endpoint, `"verify_tls":true,"ca_file":"missing.pem"`, "read ca_file"},
				{"empty CA", endpoint, `"verify_tls":true,"ca_file":"empty.pem"`, "is empty"},
				{"invalid CA", endpoint, `"verify_tls":true,"ca_file":"invalid.pem"`, "contains no certificates"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					path := filepath.Join(dir, "config.json")
					if err := os.WriteFile(path, fmt.Appendf(nil, `{"server":%q,%s}`, tc.endpoint, tc.fields), 0600); err != nil {
						t.Fatal(err)
					}
					ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
					defer cancel()
					if err := Run(ctx, Config{ConfigPath: path}); err == nil || !strings.Contains(err.Error(), tc.want) {
						t.Fatalf("expected %q, got %v", tc.want, err)
					}
				})
			}
			// x509 loads the system roots once, so give a fresh process a test trust store.
			if runtime.GOOS == "linux" {
				cmd := exec.Command(os.Args[0], "-test.run=^TestTLSUsesSystemTrust$")
				cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+ca, "SSL_CERT_DIR="+t.TempDir(), "PROBEX_TEST_TLS_ENDPOINT="+endpoint)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
			}
		})
	}
}
