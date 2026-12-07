package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"probex/internal/protocol"
)

func TestLoopbackProxyListenerScope(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "::1", "0.0.0.0", "::", "192.0.2.1"} {
		addr := &net.TCPAddr{IP: net.ParseIP(ip)}
		ctx := withLocalProxyAddresses(t.Context(), addr)
		_, enabled := ctx.Value(localProxyAddressesKey{}).(map[netip.Addr]struct{})
		if enabled != addr.IP.IsLoopback() {
			t.Errorf("local proxy detection for listener %s: %t", ip, enabled)
		}
	}
}

func TestIngressSharedPort(t *testing.T) {
	ts := httptest.NewTLSServer(nil)
	ts.Close()
	pair := ts.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(ts.Certificate())
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			var tlsConfig *tls.Config
			nativeScheme := "tcp"
			if scheme == "https" {
				tlsConfig = &tls.Config{Certificates: []tls.Certificate{pair}}
				nativeScheme = "tls"
			}
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /web", func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, "%s %t", r.Proto, r.TLS != nil)
			})
			mux.HandleFunc("GET /ws", func(w http.ResponseWriter, r *http.Request) {
				c, err := websocket.Accept(w, r, nil)
				if err == nil {
					defer c.CloseNow()
					c.Write(r.Context(), websocket.MessageText, []byte("connected"))
				}
			})
			native := func(ctx context.Context, conn net.Conn) {
				hello, err := protocol.ReadNativeHello(conn)
				if err == nil {
					protocol.WriteFrameJSON(conn, hello.Purpose)
					// The ingress owns the socket until this handler exits.
					io.Copy(io.Discard, conn)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			result := make(chan error, 1)
			go func() { result <- serveIngress(ctx, ln, tlsConfig, mux, native) }()
			var sockets []net.Conn
			t.Cleanup(func() {
				cancel()
				select {
				case err := <-result:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(2 * time.Second):
					t.Error("ingress did not stop while sockets were open")
				}
				for _, socket := range sockets {
					socket.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
					if _, err := socket.Read(make([]byte, 1)); err == nil {
						t.Error("socket still readable after shutdown")
					} else if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
						t.Error("socket still open after shutdown")
					}
					socket.Close()
				}
			})
			address := ln.Addr().String()
			base := scheme + "://" + address
			// Leave an idle, unclassified socket throughout all other requests.
			idle, err := net.Dial("tcp", address)
			if err != nil {
				t.Fatal(err)
			}
			sockets = append(sockets, idle)

			tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
			defer tr.CloseIdleConnections()
			client := &http.Client{Transport: tr, Timeout: 2 * time.Second}
			checkHTTP := func(target, want string, client *http.Client) {
				t.Helper()
				resp, err := client.Get(target + "/web")
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				b, err := io.ReadAll(resp.Body)
				if err != nil || string(b) != want {
					t.Fatalf("%s: got %q, want %q, err %v", target, b, want, err)
				}
			}
			http1 := fmt.Sprintf("HTTP/1.1 %t", tlsConfig != nil)
			checkHTTP(base, http1, client) // Custom Transport without ALPN.
			if tlsConfig != nil {
				h2 := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, ForceAttemptHTTP2: true}
				defer h2.CloseIdleConnections()
				checkHTTP(base, "HTTP/2.0 true", &http.Client{Transport: h2, Timeout: 2 * time.Second})
			}
			target, err := url.Parse(base)
			if err != nil {
				t.Fatal(err)
			}
			proxy := httputil.NewSingleHostReverseProxy(target)
			proxy.Transport = tr
			front := httptest.NewServer(proxy)
			defer front.Close()
			checkHTTP(front.URL, http1, client)
			for _, endpoint := range []string{base, front.URL} {
				ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(endpoint, "http")+"/ws", &websocket.DialOptions{HTTPClient: client})
				if err != nil {
					t.Fatal(err)
				}
				_, data, err := ws.Read(ctx)
				ws.CloseNow()
				if err != nil || string(data) != "connected" {
					t.Fatalf("WebSocket: %q, %v", data, err)
				}
			}

			conn, err := protocol.DialNative(ctx, nativeScheme+"://"+address, ca, protocol.NativeHello{Purpose: "admin"})
			if err != nil {
				t.Fatal(err)
			}
			sockets = append(sockets, conn)
			var got string
			if err := protocol.ReadFrameJSON(conn, &got); err != nil || got != "admin" {
				t.Fatalf("native: %q %v", got, err)
			}
		})
	}
}
