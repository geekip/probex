package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"probex/internal/files"
	"probex/internal/protocol"
	"probex/internal/release"
	"probex/internal/tunnel"
)

func TestReleaseAfterStreamClose(t *testing.T) {
	offer := signedAgentOffer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	client, server := net.Pipe()
	defer server.Close()
	defer client.Close()
	initial, releaseDial, draining, finish := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer close(finish)
	done := make(chan error, 1)
	go func() {
		_, err := connect(ctx, Config{Server: "ws://server"}, protocol.Info{}, "", func(setup context.Context, h protocol.NativeHello) (net.Conn, error) {
			switch h.Purpose {
			case "agent":
				return client, nil
			case "data":
				if h.StreamPurpose == "file" {
					close(initial)
					<-setup.Done()
					close(draining)
					select {
					case <-finish:
					case <-ctx.Done():
					}
					return nil, setup.Err()
				}
				close(releaseDial)
			}
			return nil, errors.New("data dial finished")
		})
		done <- err
	}()
	peer := protocol.NewNativeSession(server)
	send := func(m protocol.Message) {
		t.Helper()
		if err := peer.WriteJSON(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(event <-chan struct{}) {
		t.Helper()
		select {
		case <-event:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	send(protocol.Message{Type: "welcome", Version: protocol.NativeWireVersion, ID: "7"})
	send(protocol.Message{Type: "stream_open", Purpose: "file", ID: "file", Ticket: "ticket"})
	wait(initial)
	update := protocol.Message{Type: "stream_open", Purpose: "release", Release: &offer, ID: "update", Ticket: "ticket"}
	send(update)
	var denied protocol.Message
	if err := peer.ReadJSON(ctx, &denied); err != nil || denied.Type != "stream_error" || denied.Error != "agent busy" {
		t.Fatalf("offered update during a live file stream: %+v, %v", denied, err)
	}
	send(protocol.Message{Type: "stream_close", ID: "file"})
	wait(draining)
	send(update)
	var reply protocol.Message
	if err := peer.ReadJSON(ctx, &reply); err != nil || reply.Error != "data dial finished" {
		t.Fatalf("update did not reach the data connection while the closed stream drained: %+v, %v", reply, err)
	}
	wait(releaseDial)
	cancel()
	if err := <-done; err == nil {
		t.Fatal("expected canceled connection")
	}
}

func TestReleaseInstallWaitsForStreamCleanup(t *testing.T) {
	offer := signedAgentOffer(t)
	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		peer := tunnel.New(t.Context(), server)
		defer peer.Close()
		s := session{updateTarget: offer.Target}
		s.streamWorkers.Add(1)
		go s.receiveRelease(t.Context(), tunnel.New(t.Context(), client), offer)
		if _, err := io.WriteString(peer, "wrong digest"); err != nil {
			t.Fatal(err)
		}
		if err := peer.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		var reply protocol.Message
		result := make(chan error, 1)
		go func() { result <- protocol.ReadFrameJSON(peer, &reply) }()
		synctest.Wait()
		select {
		case <-result:
			t.Fatal("installer ran before the closed stream finished")
		default:
		}
		s.streamWorkers.Done()
		if err := <-result; err != nil || reply.Type != "error" || !strings.Contains(reply.Error, "SHA-256 mismatch") {
			t.Fatalf("expected digest check after stream cleanup: %+v, %v", reply, err)
		}
	})
}

func TestRefuseIneligibleReleaseBeforeDataConnection(t *testing.T) {
	signed := signedAgentOffer(t)
	for _, tc := range []struct {
		name, target string
		offer        *release.Offer
		commandBusy  bool
	}{
		{"disabled or built-in", "", &signed, false},
		{"missing metadata", "linux-amd64", nil, false},
		{"unsigned offer", "linux-amd64", &release.Offer{Product: "agent", Version: "1.0.0", Target: "linux-amd64"}, false},
		{"active command", signed.Target, &signed, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			client, control := net.Pipe()
			defer client.Close()
			defer control.Close()
			s := session{ctx: ctx, conn: protocol.NewNativeSession(client), updateTarget: tc.target}
			if tc.commandBusy {
				s.commandBusy = make(chan struct{}, 1)
				s.commandBusy <- struct{}{}
			}
			done := make(chan error, 1)
			go func() {
				done <- s.startStream(protocol.Message{ID: "offer", Purpose: "release", Ticket: "issued-ticket", Release: tc.offer})
			}()
			var reply protocol.Message
			if err := protocol.NewNativeSession(control).ReadJSON(ctx, &reply); err != nil {
				t.Fatal(err)
			}
			if reply.Type != "stream_error" || reply.ID != "offer" || reply.Error == "" {
				t.Fatalf("unexpected rejection: %+v", reply)
			}
			if err := <-done; err != nil || s.updating || len(s.streams) != 0 {
				t.Fatal("rejected offer changed session", err)
			}
		})
	}
}

func TestReleaseProtectsUploadBetweenChunks(t *testing.T) {
	offer := signedAgentOffer(t)
	path := filepath.Join(t.TempDir(), "document")
	synctest.Test(t, func(t *testing.T) {
		s := session{fileService: files.New(), updateTarget: offer.Target}
		defer s.fileService.Close()
		file := func(req files.Request, body string) {
			t.Helper()
			req.Owner = "editor"
			var exchange bytes.Buffer
			if err := protocol.WriteFrameJSON(&exchange, req); err != nil {
				t.Fatal(err)
			}
			exchange.WriteString(body)
			if err := s.fileService.Serve(t.Context(), &exchange); err != nil {
				t.Fatal(err)
			}
			var reply files.Reply
			if err := protocol.ReadFrameJSON(&exchange, &reply); err != nil || reply.Failure != nil {
				t.Fatalf("%s: %+v, %v", req.Op, reply.Failure, err)
			}
		}
		client, server := net.Pipe()
		peer := tunnel.New(t.Context(), server)
		defer peer.Close()
		// The last file request received stream_close but is still creating an upload.
		s.streamWorkers.Add(1)
		go s.receiveRelease(t.Context(), tunnel.New(t.Context(), client), offer)
		if _, err := io.WriteString(peer, "wrong digest"); err != nil {
			t.Fatal(err)
		}
		if err := peer.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		file(files.Request{Op: "upload.begin", Upload: &files.UploadRequest{ID: "doc", Path: path, Size: 4}}, "")
		file(files.Request{Op: "upload.write", ID: "doc", Length: 2}, "ab")
		s.streamWorkers.Done()
		var reply protocol.Message
		if err := protocol.ReadFrameJSON(peer, &reply); err != nil || reply.Type != "error" || reply.Error != "agent busy" {
			t.Fatalf("install ran with uncommitted data: %+v, %v", reply, err)
		}
		if !s.busyForRelease() {
			t.Fatal("an update offer between chunks would start a binary transfer")
		}
		file(files.Request{Op: "upload.write", ID: "doc", Offset: 2, Length: 2}, "cd")
		file(files.Request{Op: "upload.commit", ID: "doc"}, "")
		if data, err := os.ReadFile(path); err != nil || string(data) != "abcd" || s.busyForRelease() {
			t.Fatalf("commit did not preserve the file and release the update guard: %q, %v", data, err)
		}
	})
}
