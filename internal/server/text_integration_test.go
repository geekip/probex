package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"probex/internal/files"
)

type textDocument struct {
	files.TextMeta
	Text string
}

func (b *fileBrowser) read(t *testing.T, path, encoding string, want int) textDocument {
	t.Helper()
	reply, data, code := b.exchange(t, files.Request{Op: "text.read", Path: path, Text: &files.TextOptions{Encoding: encoding}}, "", want)
	if code != "" {
		return textDocument{}
	}
	if reply.Text == nil {
		t.Fatal("missing final text metadata")
	}
	return textDocument{*reply.Text, data}
}
func (b *fileBrowser) save(t *testing.T, path, data, encoding, version string, bom, overwrite bool, want int) (textDocument, string) {
	t.Helper()
	reply, _, code := b.exchange(t, files.Request{Op: "text.save", Path: path, Text: &files.TextOptions{Encoding: encoding, Version: version, BOM: bom, Overwrite: overwrite}}, data, want)
	if code != "" {
		return textDocument{}, code
	}
	if reply.Text == nil {
		t.Fatal("missing saved text metadata")
	}
	return textDocument{TextMeta: *reply.Text}, ""
}
func TestTextAgentEncodingsBOMNewlinesAndAtomicSave(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	node := f.node()
	browser := newFileBrowser(t, f, node.ID)
	for _, c := range []struct {
		name, encoding, text string
		data                 []byte
		bom                  bool
	}{
		{"UTF8", "utf-8", "中文\r\nline\nlast\rend\t", []byte("中文\r\nline\nlast\rend\t"), false},
		{"BOM", "utf-8", "中文\r\n", append([]byte{0xef, 0xbb, 0xbf}, []byte("中文\r\n")...), true},
		{"GBK", "gbk", "中文€\r\n", []byte{0xd6, 0xd0, 0xce, 0xc4, 0x80, 13, 10}, false},
		{"empty", "utf-8", "", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "中文.txt")
			if err := os.WriteFile(path, c.data, 0640); err != nil {
				t.Fatal(err)
			}
			var doc textDocument
			doc = browser.read(t, path, "auto", 200)
			if doc.Text != c.text || doc.Encoding != c.encoding || doc.BOM != c.bom || doc.Size != int64(len(c.data)) || doc.Readonly || doc.DownloadOnly {
				t.Fatal(doc)
			}
			expected, err := files.FileHash(path)
			if err != nil || doc.Version != expected {
				t.Fatal(doc.Version, expected, err)
			}
			var saved textDocument
			saved, _ = browser.save(t, path, doc.Text, doc.Encoding, doc.Version, doc.BOM, false, 200)
			data, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(data, c.data) {
				t.Fatal("changed bytes", data, err)
			}
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != 0640 {
				t.Fatal(info, err)
			}
			if saved.Version != expected || saved.Size != doc.Size {
				t.Fatal(saved)
			}
			noUploadTemps(t, filepath.Dir(path))
		})
	}
}
func TestTextAgentRawByteSizeBoundaries(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	node := f.node()
	browser := newFileBrowser(t, f, node.ID)
	const edit = 2 << 20
	const read = 10 << 20
	for _, size := range []int64{edit, edit + 1, read, read + 1, 5<<30 + 17} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "size.txt")
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			if size <= read {
				_, err = file.Write(bytes.Repeat([]byte("a"), int(size)))
			} else {
				err = file.Truncate(size)
			}
			if err != nil {
				t.Fatal(err)
			}
			file.Close()
			var doc textDocument
			doc = browser.read(t, path, "auto", 200)
			if doc.Size != size || doc.Readonly != (size > edit) || doc.DownloadOnly != (size > read) {
				t.Fatal(doc.Size, doc.Readonly, doc.DownloadOnly)
			}
			if size > read {
				if doc.Text != "" || doc.Version != "" {
					t.Fatal("oversized file content read")
				}
			} else if len(doc.Text) != int(size) {
				t.Fatal(len(doc.Text), size)
			}
			status := 413
			if size == edit {
				status = 200
			}
			browser.save(t, path, "changed", "utf-8", doc.Version, false, true, status)
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if status == 413 && info.Size() != size {
				t.Fatal("read-only source changed", info.Size())
			}
			noUploadTemps(t, filepath.Dir(path))
		})
	}
	// Limits apply to the encoded result, including the BOM, not Unicode character count.
	path := filepath.Join(t.TempDir(), "encoded.txt")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	browser.save(t, path, strings.Repeat("中", edit/2), "gbk", "", false, true, 200)
	info, err := os.Stat(path)
	if err != nil || info.Size() != edit {
		t.Fatal(info, err)
	}
	browser.save(t, path, strings.Repeat("中", edit/2), "utf-8", "", false, true, 413)
	browser.save(t, path, strings.Repeat("a", edit), "utf-8", "", true, true, 413)
	browser.save(t, path, strings.Repeat("a", edit-3), "utf-8", "", true, true, 200)
	data, err := os.ReadFile(path)
	if err != nil || len(data) != edit || !bytes.HasPrefix(data, []byte{0xef, 0xbb, 0xbf}) {
		t.Fatal(len(data), err)
	}
}
func TestTextAgentVersionConflictExplicitOverwriteAndRejections(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	node := f.node()
	browser := newFileBrowser(t, f, node.ID)
	path := filepath.Join(t.TempDir(), "edit.txt")
	if err := os.WriteFile(path, []byte("opened"), 0600); err != nil {
		t.Fatal(err)
	}
	var doc textDocument
	doc = browser.read(t, path, "auto", 200)
	if err := os.WriteFile(path, []byte("external change"), 0600); err != nil {
		t.Fatal(err)
	}

	_, code := browser.save(t, path, "buffer", "utf-8", doc.Version, false, false, 409)
	if code != "version_conflict" {
		t.Fatal(code)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "external change" {
		t.Fatal(string(data), err)
	}
	noUploadTemps(t, filepath.Dir(path))
	browser.save(t, path, "buffer", "utf-8", "", false, false, 400)
	doc, _ = browser.save(t, path, "buffer", "utf-8", doc.Version, false, true, 200)
	data, err = os.ReadFile(path)
	if err != nil || string(data) != "buffer" {
		t.Fatal(string(data), err)
	}
	browser.save(t, path, "😀", "gbk", doc.Version, false, false, 415)
	data, err = os.ReadFile(path)
	if err != nil || string(data) != "buffer" {
		t.Fatal(string(data), err)
	}
	browser.read(t, filepath.Dir(path), "auto", 415)
	browser.read(t, path, "latin1", 415)
	if err := os.WriteFile(path, []byte{0x81}, 0600); err != nil {
		t.Fatal(err)
	}
	browser.read(t, path, "auto", 415)
	if err := os.WriteFile(path, []byte("binary\x00data"), 0600); err != nil {
		t.Fatal(err)
	}
	browser.read(t, path, "auto", 415)
	noUploadTemps(t, filepath.Dir(path))
}
func TestTextBrowserIsolationAndRequestLimit(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	node := f.node()
	b := newFileBrowser(t, f, node.ID)
	other := newFileBrowser(t, f, node.ID)
	for _, tc := range []struct {
		key    string
		status int
	}{{"", 410}, {other.owner, 403}} {
		copy := *b
		copy.owner = tc.key
		c, r, err := copy.socket(t.Context())
		if c != nil {
			c.CloseNow()
		}
		if err == nil || r == nil || r.StatusCode != tc.status {
			t.Fatal("file owner isolation", r, err)
		}
	}
	path := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(path, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	q := files.Request{Op: "text.save", Path: path, Length: 3*files.TextWriteLimit + 1, Text: &files.TextOptions{Encoding: "utf-8", Overwrite: true}}
	c := b.open(t, q)
	defer c.CloseNow()
	var event fileStreamEvent
	if err := wsjson.Read(t.Context(), c, &event); err != nil || event.Type != "error" || event.Status != 413 {
		t.Fatal("oversized text accepted", event, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "private" {
		t.Fatal(string(data), err)
	}
	noUploadTemps(t, filepath.Dir(path))
}
func TestTextBrowserCancelBlockedStreams(t *testing.T) {
	for _, op := range []string{"text.read", "text.save"} {
		for _, cancelBy := range []string{"tab", "owner", "node"} {
			t.Run(op+"/"+cancelBy, func(t *testing.T) {
				f := newFixture(t, false)
				f.startAgent()
				b := newFileBrowser(t, f, f.node().ID)
				path := filepath.Join(t.TempDir(), "source")
				source := bytes.Repeat([]byte("a"), 300<<10)
				if err := os.WriteFile(path, source, 0640); err != nil {
					t.Fatal(err)
				}
				q := files.Request{Op: op, Path: path, Text: &files.TextOptions{Encoding: "utf-8", Overwrite: true}}
				if op == "text.save" {
					q.Length = 300 << 10
				}
				c := b.open(t, q)
				defer c.CloseNow()
				var event fileStreamEvent
				if op == "text.save" {
					if err := c.Write(t.Context(), websocket.MessageBinary, []byte("partial replacement")); err != nil {
						t.Fatal(err)
					}
					if err := wsjson.Read(t.Context(), c, &event); err != nil || event.Type != "ack" {
						t.Fatal(event, err)
					}
				} else {
					if err := wsjson.Read(t.Context(), c, &event); err != nil || event.Type != "start" {
						t.Fatal(event, err)
					}
					kind, data, err := c.Read(t.Context())
					if err != nil || kind != websocket.MessageBinary || len(data) == 0 {
						t.Fatal("missing first text chunk", err)
					}
				}
				switch cancelBy {
				case "tab":
					c.CloseNow()
				case "owner":
					b.conn.CloseNow()
				case "node":
					f.stopAgent()
				}
				ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
				defer stop()
				kind, data, err := c.Read(ctx)
				if err == nil {
					var rejected fileStreamEvent
					if kind != websocket.MessageText || json.Unmarshal(data, &rejected) != nil || rejected.Type != "error" {
						t.Fatal("canceled stream produced another result", string(data))
					}
					_, _, err = c.Read(ctx)
				}
				if err == nil || errors.Is(err, context.DeadlineExceeded) {
					t.Fatal("stalled file operation remained open", err)
				}
				got, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(source, got) {
					t.Fatal("cancellation changed source", err)
				}
				noUploadTemps(t, filepath.Dir(path))
			})
		}
	}
}
