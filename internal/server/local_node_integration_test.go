package server_test

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"path/filepath"
	"probex/internal/files"
	"probex/internal/protocol"
	"probex/internal/server"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestBuiltInNodeWorkspace(t *testing.T) {
	f := newFixture(t, false)
	var remote struct{ Node protocol.Node }
	f.rpc("nodes.add", "", "", map[string]string{"name": "AAA"}, 200, &remote)
	f.rpc("nodes.add", "", "", map[string]string{"name": "Probexd-Local"}, 409, nil)
	restart := func(enabled bool) {
		f.app.Close()
		f.http.Close()
		app, err := server.New(f.store, server.Config{Password: f.admin, LocalNode: enabled})
		if err != nil {
			t.Fatal(err)
		}
		f.app = app
		f.http = startEndpoint(t, app, "127.0.0.1:0", nil)
	}
	restart(true)
	var nodes []protocol.Node
	f.rpc("nodes.list", "", "", nil, 200, &nodes)
	if len(nodes) != 2 || nodes[0].ID != protocol.LocalNodeID || nodes[0].Name != "Probexd-Local" ||
		nodes[0].JoinMode != "local" || !nodes[0].Online || nodes[0].Info.OS == "" || nodes[0].LastSeen.IsZero() ||
		nodes[0].Info.AgentVersion != protocol.Version || nodes[0].Info.UpdateTarget != "" ||
		nodes[1].Name != "AAA" || nodes[1].Info.AgentVersion != "" {
		t.Fatal(nodes)
	}
	full := protocol.AgentCapabilities{Terminal: true, Command: true, FileManager: true, Forward: true}
	if caps := nodes[0].Info.Capabilities; caps == nil || *caps != full {
		t.Fatalf("built-in node capabilities: %+v", caps)
	}
	for path, status := range map[string]int{"/agent": 404, "/agent/data": 404, "/registration": 404, "/api/nodes/0": 404} {
		req, err := http.NewRequest("GET", f.http.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Probex-ID", protocol.LocalNodeID)
		req.Header.Set("Authorization", "Bearer "+protocol.RandomID())
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("%s returned %d, want %d", path, res.StatusCode, status)
		}
	}
	f.rpc("nodes.remove", protocol.LocalNodeID, "", nil, 403, nil)
	f.rpc("nodes.remove", "00", "", nil, 404, nil)
	f.rpc("nodes.enroll", "00", "", nil, 404, nil)
	f.rpc("nodes.enroll", protocol.LocalNodeID, "", nil, 403, nil)
	for _, change := range []struct{ id, name string }{
		{protocol.LocalNodeID, "AAA"},
		{remote.Node.ID, "Probexd-Local"},
	} {
		var failure map[string]string
		f.rpc("nodes.rename", change.id, "", map[string]string{"name": change.name}, 409, &failure)
		if failure["code"] != "name_exists" {
			t.Fatal(failure)
		}
	}
	f.rpc("nodes.rename", protocol.LocalNodeID, "", map[string]string{"name": "Z-Renamed"}, 200, nil)
	f.rpc("nodes.add", "", "", map[string]string{"name": "Z-Renamed"}, 409, nil)
	f.rpc("nodes.rename", remote.Node.ID, "", map[string]string{"name": "Z-Renamed"}, 409, nil)
	f.rpc("nodes.rename", remote.Node.ID, "", map[string]string{"name": "Probexd-Local"}, 409, nil)

	t.Run("terminal", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		conn, _, err := websocket.Dial(ctx, strings.Replace(f.http.URL, "http://", "ws://", 1)+"/ws/terminal/"+protocol.LocalNodeID,
			&websocket.DialOptions{HTTPHeader: f.browserHeaders(t)})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		for _, message := range []protocol.Message{
			{Type: "resize", Cols: 100, Rows: 40},
			{Type: "input", Data: []byte("printf '%s%s\\n' LOCAL- PTY; stty size; exit 7\n")},
		} {
			if err := writeTerminal(ctx, conn, message); err != nil {
				t.Fatal(err)
			}
		}
		var output strings.Builder
		for {
			var message protocol.Message
			if err := readTerminal(ctx, conn, &message); err != nil {
				t.Fatal(err, output.String())
			}
			output.Write(message.Data)
			if message.Type == "term_exit" {
				if message.ExitCode == nil || *message.ExitCode != 7 || !strings.Contains(output.String(), "LOCAL-PTY") {
					t.Fatal(message, output.String())
				}
				break
			}
		}
	})
	t.Run("files", func(t *testing.T) {
		b := newFileBrowser(t, f, protocol.LocalNodeID)
		dir := t.TempDir()
		path := filepath.Join(dir, "local.txt")
		payload := bytes.Repeat([]byte("local file\n"), 32768)
		u := b.upload(t, files.Request{Op: "upload.begin", Upload: &files.UploadRequest{Path: path, Size: int64(len(payload))}}, "", 200)
		b.upload(t, files.Request{Op: "upload.write", ID: u.ID}, string(payload), 200)
		u = b.upload(t, files.Request{Op: "upload.commit", ID: u.ID}, "", 200)
		if u.State != "completed" {
			t.Fatal(u)
		}
		_, entries := b.list(t, dir, false)
		if len(entries) != 1 || entries["local.txt"].Name != "local.txt" {
			t.Fatal(entries)
		}
		grant := newDownload(t, b.ownerConnection, b.node, path)
		var got bytes.Buffer
		blobDownload(t, f, b.ownerConnection, b.node, grant.ID, &got, 200)
		if !bytes.Equal(got.Bytes(), payload) {
			t.Fatal("invalid download", got.Len())
		}
	})

	address := freeForwardAddress(t)
	body := forwardBody(protocol.LocalNodeID, address, dualEchoTarget(t))
	body["protocol"] = "tcp+udp"
	var forward server.Forward
	f.rpc("forwards.create", "", "", body, 200, &forward)
	if forward.NodeID != protocol.LocalNodeID || forward.Status != "ready" {
		t.Fatal(forward)
	}
	tcpEchoMessage(t, tcpEchoConnection(t, address), "local TCP")
	got, err := udpExchange(udpClient(t, address), []byte("local UDP"))
	if err != nil || string(got) != "local UDP" {
		t.Fatal(string(got), err)
	}

	restart(false)
	f.rpc("nodes.list", "", "", nil, 200, &nodes)
	if len(nodes) != 1 || nodes[0].ID == protocol.LocalNodeID {
		t.Fatal(nodes)
	}
	f.rpc("nodes.get", protocol.LocalNodeID, "", nil, 404, nil)
	f.rpc("nodes.add", "", "", map[string]string{"name": "Z-Renamed"}, 409, nil)
	f.rpc("forwards.create", "", "", body, 404, nil)
	f.rpc("forwards.update", "", forward.ID, body, 404, nil)
	var mappings []server.Forward
	f.rpc("forwards.list", "", "", nil, 200, &mappings)
	if len(mappings) != 0 {
		t.Fatal(mappings)
	}
	bindTCP, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal("disabled built-in node still listens on TCP", err)
	}
	bindTCP.Close()
	bindUDP, err := net.ListenPacket("udp", address)
	if err != nil {
		t.Fatal("disabled built-in node still listens on UDP", err)
	}
	bindUDP.Close()
	f.startAgent()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.rpc("nodes.list", "", "", nil, 200, &nodes)
		if slices.ContainsFunc(nodes, func(n protocol.Node) bool { return n.Name == "test-node" && n.Online }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("remote agent unavailable while built-in node is disabled", nodes)
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.stopAgent()

	restart(true)
	f.rpc("nodes.list", "", "", nil, 200, &nodes)
	if len(nodes) != 3 || nodes[0].ID != protocol.LocalNodeID || nodes[0].Name != "Z-Renamed" || !nodes[0].Online {
		t.Fatal(nodes)
	}
	f.rpc("forwards.list", "0", "", nil, 200, &mappings)
	if len(mappings) != 1 || mappings[0].ID != forward.ID || mappings[0].Status != "ready" || mappings[0].NodeName != "Z-Renamed" {
		t.Fatal(mappings)
	}
	tcpEchoMessage(t, tcpEchoConnection(t, address), "local TCP after restart")
}
