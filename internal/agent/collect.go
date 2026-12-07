package agent

import (
	"context"
	"os"
	"probex/internal/protocol"
	"probex/internal/release"
	"runtime"
	"runtime/debug"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
	psnet "github.com/shirou/gopsutil/v4/net"
)

func updateTarget() string {
	target := runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOARCH == "mipsle" {
		if build, ok := debug.ReadBuildInfo(); ok {
			for _, setting := range build.Settings {
				if setting.Key == "GOMIPS" {
					return target + "-" + setting.Value
				}
			}
		}
	}
	return target
}

func (c Config) helloInfo(ctx context.Context, hostInfo protocol.Info) protocol.Info {
	i := hostInfo.WithMetrics(collectMetrics(ctx))
	i.AgentVersion = protocol.Version
	// The built-in node runs inside the server and has no separate agent binary.
	if c.Server != "" {
		i.UpdateTarget = updateTarget()
		i.UpdateDisabled = c.UpdateDisabled
		i.InstallUpdates = !i.UpdateDisabled && release.PublicKey != ""
	}
	return i
}

func (c Config) collectHostInfo(parent context.Context) protocol.Info {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	i := protocol.Info{OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), Metrics: protocol.Metrics{Errors: map[string]string{}}}
	i.Capabilities = &protocol.AgentCapabilities{
		Terminal: !c.TerminalDisabled, Command: !c.CommandDisabled,
		FileManager: !c.FileManagerDisabled, Forward: !c.ForwardDisabled,
	}
	if name, err := os.Hostname(); err == nil {
		i.Hostname = name
	} else {
		i.Errors["hostname"] = err.Error()
	}
	if platform, _, version, err := host.PlatformInformationWithContext(ctx); err == nil {
		i.Platform = platform + " " + version
	} else {
		i.Errors["platform"] = err.Error()
	}
	if kernel, err := host.KernelVersionWithContext(ctx); err == nil {
		i.Kernel = kernel
	} else {
		i.Errors["kernel"] = err.Error()
	}
	if c, err := cpu.InfoWithContext(ctx); err == nil && len(c) > 0 {
		i.CPUModel = c[0].ModelName
	} else if err != nil {
		i.Errors["cpu"] = err.Error()
	}
	return i
}

func collectMetrics(parent context.Context) protocol.Metrics {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	i := protocol.Metrics{CollectedAt: time.Now().UTC(), Errors: map[string]string{}}
	if uptime, err := host.UptimeWithContext(ctx); err == nil {
		i.Uptime = uptime
	} else {
		i.Errors["uptime"] = err.Error()
	}
	if m, err := mem.VirtualMemoryWithContext(ctx); err == nil {
		i.MemoryTotal = &m.Total
		i.MemoryAvailable = &m.Available
	} else {
		i.Errors["memory"] = err.Error()
	}
	root := "/"
	if runtime.GOOS == "windows" {
		root = os.Getenv("SystemDrive") + "\\"
	}
	if d, err := disk.UsageWithContext(ctx, root); err == nil {
		i.DiskTotal = &d.Total
		i.DiskFree = &d.Free
	} else {
		i.Errors["disk"] = err.Error()
	}
	if n, err := psnet.IOCountersWithContext(ctx, false); err == nil && len(n) > 0 {
		i.BytesSent = &n[0].BytesSent
		i.BytesRecv = &n[0].BytesRecv
	} else if err != nil {
		i.Errors["network"] = err.Error()
	}
	if p, err := cpu.PercentWithContext(ctx, 0, false); err == nil && len(p) > 0 {
		i.CPUPercent = &p[0]
	} else if err != nil {
		i.Errors["cpu_percent"] = err.Error()
	}
	return i
}
