package agent

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"probex/internal/protocol"

	"github.com/shirou/gopsutil/v4/common"
)

func TestReconnectReusesInventoryAndRefreshesMetrics(t *testing.T) {
	proc := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(proc, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	memory := func(kb int) { write("meminfo", fmt.Sprintf("MemTotal: %d kB\nMemAvailable: %d kB\n", kb, kb/2)) }
	write("cpuinfo", "processor: 0\nmodel name: startup CPU\n")
	memory(1024)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.WithValue(t.Context(), common.EnvKey, common.EnvMap{common.HostProcEnvKey: proc}))
		defer cancel()
		type connection struct {
			server net.Conn
			info   *protocol.Info
		}
		accepted := make(chan connection)
		go run(ctx, Config{}, "", func(setup context.Context, hello protocol.NativeHello) (net.Conn, error) {
			client, server := net.Pipe()
			select {
			case accepted <- connection{server, hello.Info}:
				return client, nil
			case <-setup.Done():
				server.Close()
				client.Close()
				return nil, setup.Err()
			}
		})
		first := <-accepted
		first.server.Close()
		if first.info.CPUModel != "startup CPU" || first.info.MemoryTotal == nil || *first.info.MemoryTotal != 1024*1024 {
			t.Fatalf("unexpected initial inventory: %+v", first.info)
		}

		write("cpuinfo", "processor: 0\nmodel name: replacement CPU\n")
		memory(2048)
		next := <-accepted
		defer next.server.Close()
		if next.info.CPUModel != first.info.CPUModel || next.info.MemoryTotal == nil || *next.info.MemoryTotal != 2048*1024 {
			t.Fatalf("unexpected inventory after reconnect: %+v", next.info)
		}
		memory(4096)
		if err := protocol.WriteFrameJSON(next.server, protocol.Message{Type: "welcome", Version: protocol.NativeWireVersion, ID: "42", ReportInterval: 5, MetricsOnly: true}); err != nil {
			t.Fatal(err)
		}
		var report protocol.Message
		if err := protocol.ReadFrameJSON(next.server, &report); err != nil {
			t.Fatal(err)
		}
		m := report.Metrics
		if report.Type != "metrics" || report.Info != nil || m == nil || m.MemoryTotal == nil || *m.MemoryTotal != 4096*1024 || m.MemoryAvailable == nil || *m.MemoryAvailable != 2048*1024 || !m.CollectedAt.After(next.info.CollectedAt) {
			t.Fatalf("unexpected periodic report: %+v, metrics %+v", report, m)
		}
	})
}
