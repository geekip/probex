package files

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"probex/internal/protocol"
)

func TestReceiveDirectoryRejectsUnsafePathAndCleansUpOnDisconnect(t *testing.T) {
	for _, child := range []string{"../outside", "nested.txt"} {
		t.Run(filepath.Base(child), func(t *testing.T) {
			parent := t.TempDir()
			reader, writer := net.Pipe()
			defer writer.Close()
			stopped := make(chan error, 1)
			go func() {
				defer reader.Close()
				_, err := receiveDirectory(context.Background(), filepath.Join(parent, "tree"), true, reader)
				stopped <- err
			}()
			var ready Reply
			if err := protocol.ReadFrameJSON(writer, &ready); err != nil || ready.Path == "" {
				t.Fatal("staging directory not ready", err)
			}
			if err := protocol.WriteFrameJSON(writer, Request{Op: "file", Path: child, Length: 100}); err != nil {
				t.Fatal(err)
			}
			if child == "nested.txt" {
				if _, err := writer.Write([]byte("partial")); err != nil {
					t.Fatal(err)
				}
			}
			writer.Close()
			if err := <-stopped; err == nil {
				t.Fatal("incomplete or unsafe copy succeeded")
			}
			if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
				t.Fatalf("failed copy left entries %+v, %v", entries, err)
			}
		})
	}
}
