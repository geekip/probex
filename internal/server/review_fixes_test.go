package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"probex/internal/protocol"
	"strings"
	"testing"
	"time"
)

func TestAttachmentResponseHeadersAreScoped(t *testing.T) {
	w := httptest.NewRecorder()
	fileAttachment(w, "/tmp/file.txt")
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatal(w.Header())
	}
}

func TestCommandSummaryBackfillAndUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	node := nodeRow{Node: protocol.Node{Name: "history", Admission: "approved"}}
	if err := s.insertNode(&node); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("DROP TRIGGER command_summary_insert; DROP TRIGGER command_summary_update; DROP TABLE command_summaries"); err != nil {
		t.Fatal(err)
	}
	older := protocol.Command{ID: "1", NodeID: node.ID, Status: "finished", CreatedAt: time.Unix(100, 0).UTC(), Stdout: []byte{0, 128, 255}}
	newer := protocol.Command{ID: "2", NodeID: node.ID, Status: "running", CreatedAt: time.Unix(101, 0).UTC(), Stderr: []byte("stderr")}
	for _, command := range []protocol.Command{older, newer} {
		if err := s.insertCommand(command); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.updateCommand(older.ID, func(c *protocol.Command) { c.Truncated = true }); err != nil {
		t.Fatal(err)
	}
	all, err := s.history(node.ID, 0)
	if err != nil || len(all) != 2 || all[0].ID != newer.ID || all[0].Status != "unknown" || all[0].Stderr != nil ||
		all[1].ID != older.ID || all[1].Stdout != nil || !all[1].Truncated {
		t.Fatalf("unexpected summaries: %+v %v", all, err)
	}
	detail, err := s.command(older.ID)
	if err != nil || string(detail.Stdout) != string(older.Stdout) {
		t.Fatalf("legacy output unavailable: %v %v", detail.Stdout, err)
	}
	if err := s.clearHistory(node.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM command_summaries").Scan(&count); err != nil || count != 0 {
		t.Fatalf("orphaned summaries: %d (%v)", count, err)
	}
}

func TestCopyDirectoryNameUsesResolvedSource(t *testing.T) {
	work := filepath.Join(t.TempDir(), "source")
	if err := os.MkdirAll(filepath.Join(work, "child"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(work, "child"))
	local := copyClient{}
	c := copyClient{node: protocol.Node{ID: "1", Info: protocol.Info{OS: "linux"}}}
	source, exists, err := local.stat("..")
	if err != nil || !exists || source.Name != "source" || source.Path != work {
		t.Fatalf("failed to resolve source: %+v, %v, %v", source, exists, err)
	}
	got, err := c.join("/backup", source.Name)
	if err != nil || got != "/backup/source" {
		t.Fatal(got, err)
	}
	for _, name := range []string{"", ".", "..", "dir/child"} {
		for _, endpoint := range []*copyClient{&local, &c} {
			if _, err := endpoint.join("/backup", name); err == nil {
				t.Fatalf("invalid segment %q accepted", name)
			}
		}
	}
	c.node.Info.OS = "windows"
	if _, err := c.join(`C:\backup`, `dir\child`); err == nil {
		t.Fatal("Windows path separator accepted in a basename")
	}
}

func TestCLINoReplaceKeepsConcurrentDownload(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "saved.txt")
	c := copyClient{ctx: context.Background(), node: protocol.Node{ID: "1"}}
	start := make(chan struct{})
	type copyResult struct {
		path string
		err  error
	}
	done := make(chan copyResult, 2)
	for _, path := range []string{"/first", "/second"} {
		go func() {
			<-start
			done <- copyResult{path, c.saveDownload(path, dest, false, int64(len(path)), strings.NewReader(path))}
		}()
	}
	close(start)
	a, b := <-done, <-done
	if a.err != nil {
		a, b = b, a
	}
	data, err := os.ReadFile(dest)
	if a.err != nil || b.err == nil || err != nil || string(data) != a.path {
		t.Fatalf("concurrent downloads: %+v %+v, saved %q (%v)", a, b, data, err)
	}
}

func TestManagementPortSurvivesConflictingSavedForward(t *testing.T) {
	const childConfig = "PROBEX_TEST_MANAGEMENT_CONFIG"
	if path := os.Getenv(childConfig); path != "" {
		if err := Main([]string{"--config", path}); err != nil {
			t.Fatal(err)
		}
		return
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	db := filepath.Join(t.TempDir(), "forwards.db")
	store, err := OpenStore(db)
	if err != nil {
		t.Fatal(err)
	}
	node := nodeRow{Node: protocol.Node{Name: "test-node", Admission: "approved"}}
	if err := store.insertNode(&node); err != nil {
		t.Fatal(err)
	}
	if err := store.insertForward(&Forward{NodeID: node.ID, Protocol: "tcp", ListenAddr: address, TargetHost: "127.0.0.1", TargetPort: 22}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestManagementPortSurvivesConflictingSavedForward$")
	path := filepath.Join(filepath.Dir(db), "config.json")
	config := defaultDiskConfig()
	config.Listen, config.DB, config.Security.Password, config.Update.Enable = address, db, "test", false
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	cmd.Env = append(os.Environ(), childConfig+"="+path)
	output := make(chan string, 1)
	go func() { data, _ := cmd.CombinedOutput(); output <- string(data) }()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case data := <-output:
			t.Fatalf("server exited before binding management: %s", data)
		case <-ctx.Done():
			t.Fatal("management server did not respond")
		case <-ticker.C:
			client, err := dialAdmin(ctx, "tcp://"+address, "test", "")
			if err != nil {
				continue
			}
			var list []Forward
			err = client.call(ctx, "forwards.list", "", "", nil, &list)
			client.conn.Close()
			if err != nil || len(list) != 1 || list[0].Status != "listen_error" {
				t.Fatalf("saved forward: %+v, %v", list, err)
			}
			cancel()
			if data := <-output; !strings.Contains(data, address+": listen port unavailable:") {
				t.Fatalf("startup did not log unavailable forwarding port: %s", data)
			}
			return
		}
	}
}
