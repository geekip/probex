package tunnel

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

func streamPair(t *testing.T) (*Stream, net.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	a, b := net.Pipe()
	stream := New(ctx, a)
	t.Cleanup(func() { cancel(); stream.Close(); b.Close() })
	return stream, b
}
func writeTestFrame(c net.Conn, payload []byte) {
	frame := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(payload)))
	copy(frame[4:], payload)
	c.Write(frame)
}
func TestBinaryStreamChunkingFIN(t *testing.T) {
	s, c := streamPair(t)
	payload := bytes.Repeat([]byte{0, 255, 17}, BlockSize)
	done := make(chan error, 1)
	go func() {
		_, err := s.Write(payload)
		if err == nil {
			err = s.CloseWrite()
		}
		done <- err
	}()
	peer := New(t.Context(), c)
	got, err := io.ReadAll(peer)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("binary payload length=%d error=%v", len(got), err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := s.Write([]byte("after FIN")); err != io.ErrClosedPipe {
		t.Fatal(err)
	}
	// Receiving FIN still permits writing a response.
	go func() {
		_, err := peer.Write([]byte("reply"))
		if err == nil {
			err = peer.CloseWrite()
		}
		done <- err
	}()
	got, err = io.ReadAll(s)
	if err != nil || string(got) != "reply" {
		t.Fatal(string(got), err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
func TestInvalidFramesCloseStream(t *testing.T) {
	cases := []struct {
		name  string
		frame []byte
	}{
		{"empty", nil},
		{"unknown", []byte{9}},
		{"fin-payload", []byte{FIN, 1}},
		{"oversize", make([]byte, MaxFrame+1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, c := streamPair(t)
			go writeTestFrame(c, tc.frame)
			if _, err := s.Read(make([]byte, 1)); err == nil {
				t.Fatal("invalid frame accepted")
			}
			select {
			case <-s.Done():
			default:
				t.Fatal("invalid stream left open")
			}
		})
	}
}

func TestDisconnectBeforeFINIsTruncated(t *testing.T) {
	for _, tail := range [][]byte{nil, {0, 0, 0, 5}} {
		s, peer := streamPair(t)
		go func() {
			writeTestFrame(peer, []byte{Data, 'x'})
			if len(tail) != 0 {
				peer.Write(tail)
			}
			peer.Close()
		}()
		data, err := io.ReadAll(s)
		if string(data) != "x" || err != io.ErrUnexpectedEOF {
			t.Fatalf("received %q, %v", data, err)
		}
	}
}
