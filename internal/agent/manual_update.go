package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"probex/internal/protocol"
	"probex/internal/release"
)

// A one-shot update uses an existing node token and never opens a control session.
func manualUpdate(ctx context.Context, path string, out io.Writer) error {
	cfg, _, err := readConfig(path)
	if err != nil {
		return err
	}
	if !validToken(cfg.Token) {
		return errors.New("Agent update requires an enrolled node token; start the Agent and complete enrollment first")
	}
	c := Config{ConfigPath: path}
	if err := c.loadConnection(cfg); err != nil {
		return err
	}
	dial, err := protocol.NewAgentDialer(c.Server, c.caPEM, c.skipTLSVerify)
	if err != nil {
		return fmt.Errorf("configure Agent connection: %w", err)
	}
	target := updateTarget()
	// The server may need to fetch both the manifest and the binary before
	// it begins sending the release. The connection setup has its own deadline.
	ctx, stop := context.WithTimeout(ctx, 11*time.Minute)
	defer stop()
	setup, cancel := context.WithTimeout(ctx, 10*time.Second)
	conn, err := dial(setup, protocol.NativeHello{Purpose: "agent.update", Token: c.Token,
		Info: &protocol.Info{AgentVersion: protocol.Version, UpdateTarget: target}})
	cancel()
	if err != nil {
		return connectionError(err)
	}
	defer conn.Close()
	interrupt := context.AfterFunc(ctx, func() { conn.Close() })
	defer interrupt()

	var reply protocol.Message
	if err := protocol.ReadFrameJSON(conn, &reply); err != nil {
		return fmt.Errorf("read Agent update reply: %w", err)
	}
	switch reply.Type {
	case "error":
		return fmt.Errorf("Agent update: %s", reply.Error)
	case "release_current":
		if !release.StableVersion(reply.AgentVersion) {
			return errors.New("invalid published Agent version")
		}
		_, err = fmt.Fprintf(out, "probex-agent %s is up to date (published %s).\n", protocol.Version, reply.AgentVersion)
		return err
	case "release_offer":
		if reply.Release == nil || reply.Size <= 0 || reply.Size > release.MaxBinarySize {
			return errors.New("invalid Agent update metadata or size")
		}
	default:
		return fmt.Errorf("unexpected Agent update reply %q", reply.Type)
	}
	offer := *reply.Release
	if err := offer.Verify("agent", protocol.Version, target); err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(conn, reply.Size+1))
	if err != nil {
		return fmt.Errorf("read Agent update: %w", err)
	}
	if int64(len(data)) != reply.Size {
		return fmt.Errorf("Agent update length mismatch: received %d bytes, expected %d", len(data), reply.Size)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := release.Install(offer, "agent", protocol.Version, target, data); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Installed probex-agent %s -> %s. Restart any running Agent using its existing launch method.\n", protocol.Version, offer.Version)
	return err
}
