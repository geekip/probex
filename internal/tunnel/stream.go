// Package tunnel carries bounded binary streams over independent native connections.
package tunnel

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
)

const BlockSize = 32 << 10
const MaxFrame = 1 + 65535 + 8 // Also accommodates a complete UDP datagram and flow ID.
const (
	Data byte = iota
	FIN
)

// Stream has one reader and serialized writers. FIN closes only the write half.
type Stream struct {
	conn     net.Conn
	stop     func() bool
	mu       sync.Mutex
	writeEOF bool
	readEOF  bool
	rest     []byte
	writeBuf []byte
	once     sync.Once
	done     chan struct{}
}

func New(ctx context.Context, conn net.Conn) *Stream {
	s := &Stream{conn: conn, done: make(chan struct{})}
	s.stop = context.AfterFunc(ctx, func() { conn.Close() })
	return s
}
func (s *Stream) Done() <-chan struct{} { return s.done }
func (s *Stream) Close() error {
	s.once.Do(func() { s.stop(); close(s.done); s.conn.Close() })
	return nil
}
func (s *Stream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(s.rest) == 0 {
		if s.readEOF {
			return 0, io.EOF
		}
		b, err := s.readFrame()
		if err != nil {
			s.Close()
			return 0, err
		}
		switch b[0] {
		case Data:
			s.rest = b[1:]
		case FIN:
			if len(b) != 1 {
				s.Close()
				return 0, errors.New("invalid tunnel FIN")
			}
			s.readEOF = true
		default:
			s.Close()
			return 0, errors.New("unknown tunnel frame")
		}
	}
	n := copy(p, s.rest)
	s.rest = s.rest[n:]
	return n, nil
}
func (s *Stream) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writeEOF {
		return 0, io.ErrClosedPipe
	}
	n := 0
	for len(p) > 0 {
		size := min(len(p), BlockSize)
		if err := s.writeFrame(Data, p[:size]); err != nil {
			s.Close()
			return n, err
		}
		p = p[size:]
		n += size
	}
	return n, nil
}
func (s *Stream) CloseWrite() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writeEOF {
		return nil
	}
	s.writeEOF = true
	err := s.writeFrame(FIN, nil)
	if err != nil {
		s.Close()
	}
	return err
}

// The length includes the one-byte kind and excludes the length itself.
func (s *Stream) readFrame() ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(s.conn, header[:]); err != nil {
		// Only a FIN record is a clean end of stream. A disconnected peer
		// may have sent complete records followed by a truncated transfer.
		if err == io.EOF {
			return nil, io.ErrUnexpectedEOF
		}
		return nil, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > MaxFrame {
		return nil, errors.New("invalid tunnel frame length")
	}
	b := make([]byte, size)
	_, err := io.ReadFull(s.conn, b)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return b, err
}

func (s *Stream) writeFrame(kind byte, payload []byte) error {
	size := 5 + len(payload)
	if cap(s.writeBuf) < size {
		s.writeBuf = make([]byte, size)
	}
	b := s.writeBuf[:size]
	binary.BigEndian.PutUint32(b[:4], uint32(1+len(payload)))
	b[4] = kind
	copy(b[5:], payload)
	_, err := s.conn.Write(b)
	return err
}

// Bridge preserves request EOF so the target can finish its response.
func Bridge(ctx context.Context, stream *Stream, target *net.TCPConn) error {
	stop := context.AfterFunc(ctx, func() { stream.Close(); target.Close() })
	defer stop()
	defer stream.Close()
	defer target.Close()
	results := make(chan error, 2)
	go func() {
		_, err := io.Copy(target, stream)
		if err == nil {
			err = target.CloseWrite()
		}
		if err != nil {
			target.Close()
			stream.Close()
		}
		results <- err
	}()
	go func() {
		_, err := io.Copy(stream, target)
		if err == nil {
			err = stream.CloseWrite()
		}
		if err != nil {
			target.Close()
			stream.Close()
		}
		results <- err
	}()
	a, b := <-results, <-results
	return errors.Join(a, b)
}
