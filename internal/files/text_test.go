package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"probex/internal/protocol"
)

func TestTextFirstChunkPrecedesEOF(t *testing.T) {
	// Keep the tail inaccessible until a complete first line has arrived.
	for _, tc := range []struct{ enc, first string }{{"auto", "first line\r"}, {"auto", "中\r"}, {"utf-8", "first line\r"}, {"gbk", "first line\r"}} {
		t.Run(tc.enc+"/"+tc.first, func(t *testing.T) {
			l, r := io.Pipe()
			defer l.Close()
			defer r.Close()
			seen := make(chan struct{}, 1)
			done := make(chan error, 1)
			first, last := []byte(tc.first), []byte("\nsecond line")
			raw := append(append([]byte{}, first...), last...)
			meta := TextMeta{Size: int64(len(raw)), Encoding: tc.enc}
			var text bytes.Buffer
			go func() {
				done <- decodeTextStream(t.Context(), l, &meta, func(b []byte) error {
					if text.Len() == 0 {
						seen <- struct{}{}
					}
					_, err := text.Write(b)
					return err
				})
			}()
			if _, err := r.Write(first); err != nil {
				t.Fatal(err)
			}
			select {
			case <-seen:
			case <-time.After(2 * time.Second):
				t.Fatal("first line waited for EOF")
			}
			if _, err := r.Write(last); err != nil {
				t.Fatal(err)
			}
			r.Close()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(text.Bytes(), raw) || meta.Version != fmt.Sprintf("\"%x\"", sha256.Sum256(raw)) {
				t.Fatal(text.String(), meta)
			}
		})
	}
}

func TestTextFramesAndConflict(t *testing.T) {
	s := newService(t)
	path := filepath.Join(t.TempDir(), "你好.txt")
	raw := bytes.Repeat([]byte("Hello\r\n测试\nMixed\r"), 6000)
	if err := os.WriteFile(path, raw, 0640); err != nil {
		t.Fatal(err)
	}
	c, a := net.Pipe()
	defer c.Close()
	go func() {
		defer a.Close()
		if err := s.Serve(t.Context(), a); err != nil {
			t.Error(err)
		}
	}()
	if err := protocol.WriteFrameJSON(c, Request{Op: "text.read", Path: path}); err != nil {
		t.Fatal(err)
	}
	var start, end Reply
	if err := protocol.ReadFrameJSON(c, &start); err != nil || start.Text == nil || start.Text.Version != "" {
		t.Fatal(start, err)
	}
	var decoded bytes.Buffer
	chunks := 0
	for {
		b, err := ReadTextChunk(c)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		chunks++
		decoded.Write(b)
	}
	if err := protocol.ReadFrameJSON(c, &end); err != nil || end.Text == nil || end.Text.Version != fmt.Sprintf("\"%x\"", sha256.Sum256(raw)) {
		t.Fatal(end, err)
	}
	if chunks < 2 || !bytes.Equal(decoded.Bytes(), raw) {
		t.Fatal("incomplete text stream", chunks)
	}
	text := []byte("€ 中文\r\n")
	q := Request{Op: "text.save", Path: path, Length: int64(len(text)), Text: &TextOptions{Encoding: "gbk", Version: end.Text.Version}}
	var reply Reply
	for i := 0; i < 2; i++ {
		left, right := net.Pipe()
		go func() {
			defer right.Close()
			if err := s.Serve(t.Context(), right); err != nil {
				t.Error(err)
			}
		}()
		if err := protocol.WriteFrameJSON(left, q); err != nil {
			t.Fatal(err)
		}
		if _, err := left.Write(text); err != nil {
			t.Fatal(err)
		}
		reply = Reply{}
		if err := protocol.ReadFrameJSON(left, &reply); err != nil {
			t.Fatal(err)
		}
		left.Close()
		if i == 0 {
			got, err := os.ReadFile(path)
			want := []byte{0x80, 0x20, 0xd6, 0xd0, 0xce, 0xc4, 13, 10}
			if err != nil || !bytes.Equal(got, want) || reply.Text == nil || reply.Text.Version != fmt.Sprintf("\"%x\"", sha256.Sum256(want)) {
				t.Fatal(reply, err)
			}
		} else if reply.Failure == nil || reply.Failure.Code != "version_conflict" {
			t.Fatal("lost stale save conflict", reply)
		}
	}
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".probex-upload-*"))
	if len(matches) != 0 {
		t.Fatal(matches)
	}
}

func TestTextLongLineAndCancellation(t *testing.T) {
	input := strings.Repeat("x", TextWriteLimit+1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	count := 0
	meta := TextMeta{Size: int64(len(input)), Encoding: "auto"}
	err := decodeTextStream(ctx, strings.NewReader(input), &meta, func(chunk []byte) error { count += len(chunk); cancel(); return nil })
	if err != context.Canceled || count == 0 || count > textChunk || meta.Version != "" {
		t.Fatal(count, meta, err)
	}
}
