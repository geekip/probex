package server_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"probex/internal/protocol"
	"probex/internal/server"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestIndependentCommandAndTerminal(t *testing.T) {
	for _, commandFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("command-first=%t", commandFirst), func(t *testing.T) {
			f := newFixture(t, false)
			f.startAgent()
			node := f.node()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			endpoint := strings.Replace(f.http.URL, "http://", "ws://", 1) + "/ws/terminal/" + node.ID
			dial := func(status int) *websocket.Conn {
				t.Helper()
				conn, resp, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPHeader: f.browserHeaders(t)})
				if resp == nil || resp.StatusCode != status || (status == 101 && err != nil) {
					t.Fatalf("terminal dial: status=%v err=%v", resp, err)
				}
				if conn != nil {
					t.Cleanup(func() { conn.CloseNow() })
				}
				return conn
			}
			write := func(conn *websocket.Conn, m protocol.Message) {
				t.Helper()
				if err := writeTerminal(ctx, conn, m); err != nil {
					t.Fatal(err)
				}
			}
			readUntil := func(conn *websocket.Conn, marker string) {
				t.Helper()
				var output strings.Builder
				for !strings.Contains(output.String(), marker) {
					var m protocol.Message
					if err := readTerminal(ctx, conn, &m); err != nil {
						t.Fatal(err)
					}
					if m.Type == "term_exit" {
						t.Fatalf("terminal exited while command running: %+v", m)
					}
					output.Write(m.Data)
				}
				if strings.Contains(output.String(), "COMMAND_STDOUT") || strings.Contains(output.String(), "COMMAND_STDERR") {
					t.Fatal("command output leaked into terminal")
				}
			}
			closeTerminal := func(conn *websocket.Conn) {
				t.Helper()
				write(conn, protocol.Message{Type: "close"})
				for {
					var m protocol.Message
					if err := readTerminal(ctx, conn, &m); err != nil {
						t.Fatal(err)
					}
					if m.Type == "term_exit" {
						return
					}
				}
			}
			flag := filepath.Join(t.TempDir(), "release-command")
			text := fmt.Sprintf("printf COMMAND_STDOUT; printf COMMAND_STDERR >&2; while [ ! -e %q ]; do sleep 0.02; done; exit 7", flag)
			var command protocol.Command
			if commandFirst {
				command = f.command(node.ID, text, 10)
			}
			conn := dial(101)
			write(conn, protocol.Message{Type: "input", Data: []byte("printf '\\137TERMINAL_READY\\137\\n'\n")})
			readUntil(conn, "_TERMINAL_READY_")
			if !commandFirst {
				command = f.command(node.ID, text, 10)
			}
			f.rpc("commands.start", node.ID, "", map[string]any{"command": "echo duplicate"}, 409, nil)
			closeTerminal(dial(101))
			closeTerminal(conn)
			f.rpc("commands.start", node.ID, "", map[string]any{"command": "echo still-busy"}, 409, nil)
			conn = dial(101)
			write(conn, protocol.Message{Type: "input", Data: []byte("printf '\\137RELOADED\\137\\n'\n")})
			readUntil(conn, "_RELOADED_")
			if err := os.WriteFile(flag, nil, 0600); err != nil {
				t.Fatal(err)
			}
			command = f.wait(command)
			if command.Status != "failed" || command.ExitCode == nil || *command.ExitCode != 7 || string(command.Stdout) != "COMMAND_STDOUT" || string(command.Stderr) != "COMMAND_STDERR" || command.StartedAt == nil {
				t.Fatalf("independent command result: %+v", command)
			}
			closeTerminal(dial(101))
			for range 5 {
				c := f.wait(f.command(node.ID, "printf next-command", 3))
				if c.Status != "succeeded" || string(c.Stdout) != "next-command" {
					t.Fatalf("command slot not independently reusable: %+v", c)
				}
			}
			c := f.wait(f.command(node.ID, "sleep 30", 1))
			if c.Status != "timed_out" {
				t.Fatalf("command timeout: %+v", c)
			}
			write(conn, protocol.Message{Type: "input", Data: []byte("printf '\\137STILL_ALIVE\\137\\n'\n")})
			readUntil(conn, "_STILL_ALIVE_")
			closeTerminal(conn)
			var history []protocol.Command
			f.rpc("commands.history", node.ID, "", nil, 200, &history)
			for _, item := range history {
				if !protocol.Terminal(item.Status) || item.StartedAt == nil {
					t.Fatalf("unfinished history after independent cleanup: %+v", item)
				}
			}
		})
	}
}

func TestDisconnectPersistsOnlyCommandUnknown(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	node := f.node()
	command := f.command(node.ID, "sleep 30", 60)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, strings.Replace(f.http.URL, "http://", "ws://", 1)+"/ws/terminal/"+node.ID, &websocket.DialOptions{HTTPHeader: f.browserHeaders(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	f.app.Close()
	f.stopAgent()
	f.http.Close()
	f.app, err = server.New(f.store, server.Config{Password: f.admin})
	if err != nil {
		t.Fatal(err)
	}
	f.http = startEndpoint(t, f.app, "127.0.0.1:0", nil)
	command = f.wait(command)
	var history []protocol.Command
	f.rpc("commands.history", node.ID, "", nil, 200, &history)
	if len(history) != 1 || history[0].ID != command.ID || history[0].Status != "unknown" {
		t.Fatalf("only command must be persisted after disconnect: %+v", history)
	}
}

func TestLegacyProtocolCannotEnroll(t *testing.T) {
	f := newFixture(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var created struct {
		Key string `json:"key"`
	}
	f.rpc("nodes.add", "", "", map[string]string{"name": "old-client"}, 200, &created)
	join, err := protocol.DecodeEnrollment(created.Key)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("tcp", f.http.Listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, protocol.NativePreface); err != nil {
		t.Fatal(err)
	}
	if err := protocol.WriteFrameJSON(conn, protocol.NativeHello{Version: 1, Purpose: "agent", NodeID: join.NodeID, Key: protocol.RandomID(), EnrollmentToken: join.Token, Name: "old-client", Info: &protocol.Info{}}); err != nil {
		t.Fatal(err)
	}
	var message protocol.Message
	if err := protocol.NewNativeSession(conn).ReadJSON(ctx, &message); err != nil || message.Type != "error" || !strings.Contains(message.Error, "upgrade server and client together") {
		t.Fatalf("old protocol accepted or missing version error: %+v, %v", message, err)
	}
	var nodes []protocol.Node
	f.rpc("nodes.list", "", "", nil, 200, &nodes)
	if len(nodes) != 1 || nodes[0].Admission != "invited" {
		t.Fatal("incompatible client was enrolled")
	}
}
