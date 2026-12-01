package protocol

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
)

const (
	NativeALPN        = "probex/1"
	NativePreface     = "\x00PBX\x01"
	NativeWireVersion = 6
)

var ErrNativeALPN = errors.New("server did not negotiate native protocol probex/1")

// NativeHello is the first frame on all native connections. The server
// authenticates the credentials for the specified purpose before dispatch.
type NativeHello struct {
	Version         int    `json:"version"`
	Purpose         string `json:"purpose"`
	NodeID          string `json:"node_id,omitempty"`
	Key             string `json:"key,omitempty"`
	EnrollmentToken string `json:"enrollment_token,omitempty"`
	Name            string `json:"name,omitempty"`
	Info            *Info  `json:"info,omitempty"`
	StreamID        string `json:"stream_id,omitempty"`
	StreamPurpose   string `json:"stream_purpose,omitempty"`
	Ticket          string `json:"ticket,omitempty"`
}

func ParseNativeEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("invalid native server URL")
	}
	if u.Scheme != "tcp" && u.Scheme != "tls" {
		return nil, errors.New("server URL must use tcp:// or tls://")
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil || host == "" || u.User != nil || u.Path != "" || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return nil, errors.New("server URL must contain only host and explicit port")
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return nil, errors.New("invalid server port")
	}
	return u, nil
}

func ReadFrameJSON(r io.Reader, value any) error {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > MaxMessage {
		return fmt.Errorf("invalid control frame length %d", size)
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func WriteFrameJSON(w io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) > MaxMessage {
		return fmt.Errorf("control frame exceeds %d bytes", MaxMessage)
	}
	frame := make([]byte, 4, 4+len(data))
	binary.BigEndian.PutUint32(frame, uint32(len(data)))
	_, err = w.Write(append(frame, data...))
	return err
}

func ReadNativeHello(r io.Reader) (NativeHello, error) {
	var hello NativeHello
	var preface [len(NativePreface)]byte
	if _, err := io.ReadFull(r, preface[:]); err != nil {
		return hello, err
	}
	if string(preface[:]) != NativePreface {
		return hello, errors.New("invalid native protocol preface")
	}
	if err := ReadFrameJSON(r, &hello); err != nil {
		return hello, err
	}
	if hello.Version != NativeWireVersion {
		return hello, fmt.Errorf("protocol version %d required; upgrade server and client together", NativeWireVersion)
	}
	switch hello.Purpose {
	case "agent", "register", "data", "admin", "admin.file":
		return hello, nil
	default:
		return hello, errors.New("unsupported connection purpose")
	}
}

func WriteNativeHello(w io.Writer, hello NativeHello) error {
	hello.Version = NativeWireVersion
	if _, err := io.WriteString(w, NativePreface); err != nil {
		return err
	}
	return WriteFrameJSON(w, hello)
}

func clientTLSConfig(pem []byte) (*tls.Config, error) {
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if len(pem) != 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("CA file contains no certificates")
		}
		config.RootCAs = pool
	}
	return config, nil
}

// DialNative sends the opening frame. Callers read their purpose-specific
// reply before treating the connection as authenticated.
func DialNative(ctx context.Context, rawURL string, caPEM []byte, hello NativeHello) (net.Conn, error) {
	dial, err := NewNativeDialer(rawURL, caPEM)
	if err != nil {
		return nil, err
	}
	return dial(ctx, hello)
}

// NewNativeDialer validates the configured endpoint and CA once, then reuses
// them for control and data connections.
func NewNativeDialer(rawURL string, caPEM []byte) (func(context.Context, NativeHello) (net.Conn, error), error) {
	u, err := ParseNativeEndpoint(rawURL)
	if err != nil {
		return nil, err
	}
	config, err := clientTLSConfig(caPEM)
	if err != nil {
		return nil, err
	}
	config.NextProtos = []string{NativeALPN}
	return func(ctx context.Context, hello NativeHello) (net.Conn, error) {
		var conn net.Conn
		var err error
		if u.Scheme == "tls" {
			dialer := tls.Dialer{Config: config}
			conn, err = dialer.DialContext(ctx, "tcp", u.Host)
			if err != nil {
				return nil, err
			}
			if conn.(*tls.Conn).ConnectionState().NegotiatedProtocol != NativeALPN {
				conn.Close()
				return nil, ErrNativeALPN
			}
		} else {
			conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", u.Host)
			if err != nil {
				return nil, err
			}
		}
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		err = WriteNativeHello(conn, hello)
		if !stop() {
			return nil, ctx.Err()
		}
		if err != nil {
			conn.Close()
			return nil, err
		}
		return conn, nil
	}, nil
}

// NativeSession has one reader and supports concurrent control-frame writers.
// Cancellation during an active read or write closes the socket because the
// underlying connection may contain a partial frame.
type NativeSession struct {
	net.Conn
	writing chan struct{}
}

func NewNativeSession(conn net.Conn) *NativeSession {
	return &NativeSession{Conn: conn, writing: make(chan struct{}, 1)}
}

func (s *NativeSession) ReadJSON(ctx context.Context, value any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { s.Close() })
	err := ReadFrameJSON(s.Conn, value)
	if !stop() {
		return ctx.Err()
	}
	return err
}

func (s *NativeSession) WriteJSON(ctx context.Context, value any) error {
	select {
	case s.writing <- struct{}{}:
		defer func() { <-s.writing }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { s.Close() })
	err := WriteFrameJSON(s.Conn, value)
	if !stop() {
		return ctx.Err()
	}
	return err
}
