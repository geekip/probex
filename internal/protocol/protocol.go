package protocol

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"maps"
	"probex/internal/release"
	"strconv"
	"time"
)

// Version is the running binary's component version, set at link time.
var Version = "0.4.0"

const MaxMessage = 64 << 10
const MaxOutput = 256 << 10
const ChunkSize = 8 << 10
const MaxTerminals = 8

type AgentCapabilities struct {
	Terminal    bool `json:"terminal"`
	Command     bool `json:"command"`
	FileManager bool `json:"file_manager"`
	Forward     bool `json:"forward"`
}

// Allows checks the Agent's advertised capability for a native operation.
// Older Agents omit capabilities and accept all four operations.
func (c *AgentCapabilities) Allows(purpose string) bool {
	if c == nil {
		return true
	}
	switch purpose {
	case "terminal":
		return c.Terminal
	case "exec":
		return c.Command
	case "file":
		return c.FileManager
	case "tcp", "udp":
		return c.Forward
	default:
		return true
	}
}

// Info carries host telemetry. Agents include release fields only during connection setup.
type Info struct {
	Metrics
	Capabilities   *AgentCapabilities `json:"capabilities,omitempty"`
	InstallUpdates bool               `json:"install_updates,omitempty"`
	AgentVersion   string             `json:"agent_version,omitempty"`
	UpdateTarget   string             `json:"update_target,omitempty"`
	UpdateDisabled bool               `json:"update_disabled,omitempty"`
	Hostname       string             `json:"hostname"`
	OS             string             `json:"os"`
	Platform       string             `json:"platform"`
	Kernel         string             `json:"kernel"`
	Arch           string             `json:"arch"`
	CPUs           int                `json:"cpus"`
	CPUModel       string             `json:"cpu_model"`
}

// Metrics is a complete dynamic sample; a nil reading means collection failed.
type Metrics struct {
	CPUPercent      *float64          `json:"cpu_percent"`
	Uptime          uint64            `json:"uptime_seconds"`
	MemoryTotal     *uint64           `json:"memory_total"`
	MemoryAvailable *uint64           `json:"memory_available"`
	DiskTotal       *uint64           `json:"disk_total"`
	DiskFree        *uint64           `json:"disk_free"`
	BytesSent       *uint64           `json:"bytes_sent"`
	BytesRecv       *uint64           `json:"bytes_recv"`
	Errors          map[string]string `json:"errors,omitempty"`
	CollectedAt     time.Time         `json:"collected_at"`
}

// WithMetrics replaces all sampled values while retaining the inventory and its startup errors.
func (i Info) WithMetrics(sample Metrics) Info {
	if len(i.Errors) != 0 {
		errs := make(map[string]string, len(i.Errors)+len(sample.Errors))
		maps.Copy(errs, sample.Errors)
		for _, name := range []string{"hostname", "platform", "kernel", "cpu"} {
			if reason, ok := i.Errors[name]; ok {
				errs[name] = reason
			}
		}
		sample.Errors = errs
	}
	i.Metrics = sample
	return i
}

const MaxCommandTimeout = 86400

type Message struct {
	Size           int64          `json:"size,omitempty"`
	AgentVersion   string         `json:"agent_version,omitempty"`
	Token          string         `json:"token,omitempty"`
	Release        *release.Offer `json:"release,omitempty"`
	ReportInterval int            `json:"report_interval,omitempty"`
	MetricsOnly    bool           `json:"metrics_only,omitempty"`
	Metrics        *Metrics       `json:"metrics,omitempty"`
	Code           string         `json:"code,omitempty"`
	Admission      string         `json:"admission,omitempty"`
	CWD            string         `json:"cwd,omitempty"`
	Purpose        string         `json:"purpose,omitempty"`
	Ticket         string         `json:"ticket,omitempty"`
	Target         string         `json:"target,omitempty"`
	Cols           int            `json:"cols,omitempty"`
	Rows           int            `json:"rows,omitempty"`
	Type           string         `json:"type"`
	Version        int            `json:"version,omitempty"`
	ID             string         `json:"id,omitempty"`
	Name           string         `json:"name,omitempty"`
	Info           *Info          `json:"info,omitempty"`
	Command        string         `json:"command,omitempty"`
	TimeoutSeconds int            `json:"timeout_seconds,omitempty"`
	Stream         string         `json:"stream,omitempty"`
	Data           []byte         `json:"data,omitempty"`
	ExitCode       *int           `json:"exit_code,omitempty"`
	Error          string         `json:"error,omitempty"`
	TimedOut       bool           `json:"timed_out,omitempty"`
	Truncated      bool           `json:"truncated,omitempty"`
}

type Node struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	JoinMode     string     `json:"join_mode"`
	Admission    string     `json:"admission"`
	Status       string     `json:"status"`
	Online       bool       `json:"online"`
	KeyExpiresAt *time.Time `json:"key_expires_at,omitempty"`
	JoinedAt     *time.Time `json:"joined_at,omitempty"`
	Info         Info       `json:"info"`
	CreatedAt    time.Time  `json:"created_at"`
	LastSeen     time.Time  `json:"last_seen"`
}

func (n *Node) SetStatus(connected bool) {
	n.Online = n.Admission == "approved" && connected
	switch n.Admission {
	case "approved":
		n.Status = "offline"
		if n.Online {
			n.Status = "online"
		}
	case "invited":
		n.Status = "pending"
	case "review":
		n.Status = "review"
	case "rejected":
		n.Status = "rejected"
	case "expired":
		n.Status = "expired"
	case "deleted":
		n.Status = "deleted"
	}
}

type Command struct {
	ID             string     `json:"id"`
	NodeID         string     `json:"node_id"`
	Command        string     `json:"command"`
	TimeoutSeconds int        `json:"timeout_seconds"`
	Status         string     `json:"status"`
	Stdout         []byte     `json:"stdout"`
	Stderr         []byte     `json:"stderr"`
	ExitCode       *int       `json:"exit_code"`
	Error          string     `json:"error"`
	Truncated      bool       `json:"truncated"`
	CreatedAt      time.Time  `json:"created_at"`
	StartedAt      *time.Time `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at"`
}

func RandomID() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("remote command exited with code %d", e.Code) }

func Terminal(status string) bool {
	return status == "succeeded" || status == "failed" || status == "timed_out" || status == "unknown"
}

const LocalNodeID = "0"

func ValidNodeID(id string) bool {
	value, err := strconv.ParseInt(id, 10, 64)
	return err == nil && value > 0 && strconv.FormatInt(value, 10) == id
}
