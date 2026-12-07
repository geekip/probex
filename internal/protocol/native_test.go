package protocol

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestNativeEndpoint(t *testing.T) {
	for _, raw := range []string{"tcp://example.org:17892", "tls://[::1]:443", "tls://[fe80::1%25eth0]:17893"} {
		if _, err := ParseNativeEndpoint(raw); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
	for _, raw := range []string{
		"example.org:81", "tls://host", "ws://host:80", "https://host:443", "tcp://:123", "tcp://host:0",
		"tcp://host:65536", "tls://user:pass@host:443", "tcp://host:2/agent", "tls://host:3?", "tls://host:3#",
	} {
		if _, err := ParseNativeEndpoint(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestBoundedControlFrames(t *testing.T) {
	var wire bytes.Buffer
	want := strings.Repeat("a", MaxMessage-2) // JSON quotes occupy two bytes.
	if err := WriteFrameJSON(&wire, want); err != nil {
		t.Fatal(err)
	}
	if err := WriteFrameJSON(&wire, "next"); err != nil {
		t.Fatal(err)
	}
	reader := iotest.OneByteReader(&wire)
	for _, expect := range []string{want, "next"} {
		var result string
		if err := ReadFrameJSON(reader, &result); err != nil || result != expect {
			t.Fatalf("frame of %d bytes: got %d, err %v", len(expect), len(result), err)
		}
	}
	if err := WriteFrameJSON(&wire, want+"a"); err == nil || wire.Len() != 0 {
		t.Fatal("oversized control frame was written")
	}
	for _, size := range []uint32{0, MaxMessage + 1, 0xffffffff} {
		header := binary.BigEndian.AppendUint32(nil, size)
		if err := ReadFrameJSON(bytes.NewReader(header), new(Message)); err == nil || errors.Is(err, io.EOF) {
			t.Errorf("did not reject length %d before payload read: %v", size, err)
		}
	}
	for _, incomplete := range [][]byte{{0}, {0, 0, 0, 3, '{'}} {
		if err := ReadFrameJSON(bytes.NewReader(incomplete), new(Message)); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("incomplete frame: %v", err)
		}
	}
}

func TestNativeHello(t *testing.T) {
	for _, purpose := range []string{"agent", "register", "data", "admin"} {
		var wire bytes.Buffer
		want := NativeHello{Purpose: purpose, NodeID: "15", Key: "credential", Name: "workstation"}
		if err := WriteNativeHello(&wire, want); err != nil {
			t.Fatal(err)
		}
		got, err := ReadNativeHello(iotest.OneByteReader(&wire))
		want.Version = NativeWireVersion
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, err %v", got, err)
		}
	}
	for _, invalid := range []NativeHello{{Version: 5, Purpose: "agent"}, {Version: NativeWireVersion, Purpose: "unknown"}} {
		wire := bytes.NewBufferString(NativePreface)
		if err := WriteFrameJSON(wire, invalid); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadNativeHello(wire); err == nil {
			t.Fatal("accepted invalid hello", invalid)
		}
	}
	if _, err := ReadNativeHello(strings.NewReader("GET /")); err == nil {
		t.Fatal("accepted HTTP preface")
	}
}

func TestDialNativeTLS(t *testing.T) {
	hellos := make(chan NativeHello, 1)
	s := httptest.NewUnstartedServer(nil)
	s.TLS = &tls.Config{NextProtos: []string{NativeALPN}}
	s.Config.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){
		NativeALPN: func(_ *http.Server, conn *tls.Conn, _ http.Handler) {
			hello, err := ReadNativeHello(conn)
			if err != nil {
				t.Error(err)
			}
			hellos <- hello
		},
	}
	s.StartTLS()
	defer s.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	raw := "tls://" + s.Listener.Addr().String()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	hello := NativeHello{Purpose: "admin", Key: "test-key"}
	conn, err := DialNative(ctx, raw, ca, hello)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	select {
	case got := <-hellos:
		if got != (NativeHello{Version: NativeWireVersion, Purpose: hello.Purpose, Key: hello.Key}) {
			t.Fatal(got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := DialNative(ctx, raw, nil, hello); err == nil {
		t.Fatal("untrusted certificate accepted")
	}
	if _, err := DialNative(ctx, raw, []byte("not PEM"), hello); err == nil {
		t.Fatal("unreadable CA accepted")
	}
	host, port, err := net.SplitHostPort(s.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if host == "127.0.0.1" {
		_, err := DialNative(ctx, "tls://localhost:"+port, ca, hello)
		var mismatch x509.HostnameError
		if !errors.As(err, &mismatch) {
			t.Fatalf("incorrect DNS name was not rejected by certificate verification: %v", err)
		}
	}
}

func TestDialNativeRequiresALPN(t *testing.T) {
	s := httptest.NewTLSServer(http.NotFoundHandler())
	defer s.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	if _, err := DialNative(t.Context(), "tls://"+s.Listener.Addr().String(), ca, NativeHello{Purpose: "admin"}); err == nil {
		t.Fatal("connected to HTTP-only server")
	}
	dial, err := NewAgentDialer("tls://"+s.Listener.Addr().String(), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dial(t.Context(), NativeHello{Purpose: "agent"}); err == nil {
		t.Fatal("verification disabled also bypassed native Agent ALPN")
	}
}

func TestDialNativeCancelTLSHandshake(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := DialNative(ctx, "tls://"+ln.Addr().String(), nil, NativeHello{Purpose: "agent"})
		result <- err
	}()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled TLS handshake: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled TLS handshake still running")
	}
}

func TestNativeSessionConcurrentWrites(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	session := NewNativeSession(left)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	const count = 20
	errs := make(chan error, count)
	for i := range count {
		go func() { errs <- session.WriteJSON(ctx, fmt.Sprint(i)) }()
	}
	var seen = map[string]bool{}
	reader := NewNativeSession(right)
	for range count {
		var got string
		if err := reader.ReadJSON(ctx, &got); err != nil {
			t.Fatal(err)
		}
		seen[got] = true
	}
	for range count {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != count {
		t.Fatalf("received %d distinct frames", len(seen))
	}
}

func TestNativeSessionCancelPartialFrame(t *testing.T) {
	for _, writing := range []bool{false, true} {
		l, r := net.Pipe()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		s := NewNativeSession(l)
		if writing {
			go func() { done <- s.WriteJSON(ctx, "abc") }()
			_, _ = io.ReadFull(r, make([]byte, 1))
		} else {
			go func() { done <- s.ReadJSON(ctx, new(string)) }()
			_, _ = r.Write([]byte{0})
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("canceled frame still running")
		}
		l.Close()
		r.Close()
	}
}

func TestNativeSessionAlreadyCanceled(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	session := NewNativeSession(client)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var payload string
	if err := session.ReadJSON(ctx, &payload); err != context.Canceled {
		t.Fatalf("read returned %v", err)
	}
	if err := session.WriteJSON(ctx, "cancelled write"); err != context.Canceled {
		t.Fatalf("write returned %v", err)
	}

	seen := make(chan error, 1)
	go func() { seen <- ReadFrameJSON(peer, &payload) }()
	if err := session.WriteJSON(t.Context(), "live write"); err != nil {
		t.Fatal("subsequent operation failed", err)
	}
	if err := <-seen; err != nil || payload != "live write" {
		t.Fatal("unexpected frame", payload, err)
	}
}
