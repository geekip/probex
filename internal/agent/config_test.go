package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"probex/internal/protocol"
)

func putAgentConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAgentConfigDefaultsAndExplicitFalse(t *testing.T) {
	token := protocol.RandomID()
	for _, tc := range []struct {
		extra      string
		disabled   bool
		skipVerify bool
	}{
		{"", false, true},
		{`,"verify_tls":true`, false, false},
		{`,"verify_tls":false,"auto_update":false,"enable_terminal":false,"enable_command":false,"enable_file_manager":false,"enable_forward":false`, true, true},
	} {
		path := putAgentConfig(t, `{"server":"wss://node.test:443","token":"`+token+`"`+tc.extra+`}`)
		c, err := (Config{ConfigPath: path}).prepare()
		if err != nil || c.Token != token || c.registrationID != "" || c.TerminalDisabled != tc.disabled || c.FileManagerDisabled != tc.disabled || c.CommandDisabled != tc.disabled || c.ForwardDisabled != tc.disabled || c.UpdateDisabled != tc.disabled || c.skipTLSVerify != tc.skipVerify {
			t.Fatal("unexpected config", err)
		}
	}
}

func assertUnchangedConfig(t *testing.T, path, original string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != original {
		t.Fatal("Agent configuration changed", err)
	}
}

func TestRegistrationPreservesConfiguredOptions(t *testing.T) {
	for name, raw := range map[string]string{
		"minimal":      `{ "server" : "ws://node:123" }`,
		"explicit":     `{"server":"ws://node:123","token":"","verify_tls":true,"auto_update":false,"enable_terminal":true,"enable_command":false,"enable_file_manager":true,"enable_forward":false,"ca_file":"","registration_id":""}`,
		"preset proof": `{"server":"ws://node:123","registration_id":"` + protocol.RandomID() + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := putAgentConfig(t, raw)
			var want map[string]any
			if err := json.Unmarshal([]byte(raw), &want); err != nil {
				t.Fatal(err)
			}
			request, err := (Config{ConfigPath: path}).prepare()
			if err != nil || !validToken(request.registrationID) {
				t.Fatal("registration not prepared", err)
			}
			assertUnchangedConfig(t, path, raw)
			restart, err := (Config{ConfigPath: path}).prepare()
			if err != nil || !validToken(restart.registrationID) {
				t.Fatal("registration not prepared on restart", err)
			}
			if preset, _ := want["registration_id"].(string); preset != "" {
				if request.registrationID != preset || restart.registrationID != preset {
					t.Fatal("user-provided registration ID was ignored")
				}
			} else if restart.registrationID == request.registrationID {
				t.Fatal("independent starts reused an unsaved registration ID")
			}
			token := protocol.RandomID()
			if err := request.saveToken(token); err != nil {
				t.Fatal(err)
			}
			want["token"] = token
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(data, &got); err != nil || !maps.Equal(got, want) {
				t.Fatal("approval must change only the token field", err)
			}
			ready, err := (Config{ConfigPath: path}).prepare()
			if err != nil || ready.registrationID != "" || ready.Token != token {
				t.Fatal("saved credentials not recovered", err)
			}
			assertUnchangedConfig(t, path, string(data))
			if ready.skipTLSVerify != (want["verify_tls"] != true) {
				t.Fatal("TLS peer verification must be opt-in")
			}
			for key, disabled := range map[string]bool{
				"auto_update":     ready.UpdateDisabled,
				"enable_terminal": ready.TerminalDisabled, "enable_command": ready.CommandDisabled,
				"enable_file_manager": ready.FileManagerDisabled, "enable_forward": ready.ForwardDisabled,
			} {
				if disabled != (want[key] == false) {
					t.Errorf("unexpected effective setting for %s", key)
				}
			}
		})
	}
}

func TestProgrammaticAgentCreatesOnlyApprovedToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	start := Config{ConfigPath: path, Server: "ws://node:123", Token: protocol.RandomID(), TerminalDisabled: true}
	ready, err := start.prepare()
	if err != nil || ready.Token != start.Token || ready.registrationID != "" {
		t.Fatal("direct token not usable without file", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preconfigured Agent created a config file", err)
	}
	start.Token = ""
	request, err := start.prepare()
	if err != nil || !validToken(request.registrationID) {
		t.Fatal("programmatic registration not prepared", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("registration created config before approval", err)
	}
	token := protocol.RandomID()
	if err := request.saveToken(token); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	if err := json.Unmarshal(data, &saved); err != nil || len(saved) != 1 || saved["token"] != token {
		t.Fatal("new file must contain only the approved token", err)
	}
	restarted, err := start.prepare()
	if err != nil || restarted.Server != start.Server || restarted.Token != token || restarted.registrationID != "" {
		t.Fatal("programmatic caller could not reuse saved token with its server address", err)
	}
	assertUnchangedConfig(t, path, string(data))
}

func TestAgentConfigRejectsInvalidInputAndExposedCredentials(t *testing.T) {
	for _, raw := range []string{
		`{"server":"wss://node:443","ca":"ca.pem"}`,
		`{"server":"wss://node:443","verify_tls":"false"}`,
		`{"password":"server config"}`,
		`{"server":"ws://node:123","tokne":""}`,
		`{"server":"ws://node:123","token":"short"}`,
		`{"server":"node:123"}`,
		`{"server":"tcp://node"}`,
		`{"server":"tls://node:123/ws/agent"}`,
		`{"server":"ws://node:123"}{}`,
		`null`,
		`[]`,
		`{"server":"ws://node:123","token":"","key":"old"}`,
		`{"server":"ws://node:123","identity":{}}`,
		`{"server":"ws://node:123","key-file":"token.txt"}`,
		`{"server":"ws://node:123","auto-update":false}`,
		`{"server":"ws://node:123","registration_id":"","name":"old"}`,
	} {
		path := putAgentConfig(t, raw)
		if _, err := (Config{ConfigPath: path}).prepare(); err == nil {
			t.Fatal("invalid input accepted", raw)
		}
		b, err := os.ReadFile(path)
		if err != nil || string(b) != raw {
			t.Fatal("invalid config rewritten", err)
		}
	}
	path := filepath.Join(t.TempDir(), "missing.json")
	if _, err := (Config{ConfigPath: path}).prepare(); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing configuration", err)
	}
	if runtime.GOOS != "windows" {
		path = putAgentConfig(t, `{"server":"ws://node:123","token":"`+protocol.RandomID()+`"}`)
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := (Config{ConfigPath: path}).prepare(); err == nil || !strings.Contains(err.Error(), "chmod 600") {
			t.Fatal("accepted public token", err)
		}
	}
}

func TestRegistrationRetryAndDenialPreserveConfig(t *testing.T) {
	raw := `{ "server" : "ws://local:123", "token":"" }`
	path := putAgentConfig(t, raw)
	request, err := (Config{ConfigPath: path}).prepare()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	dial := func(_ context.Context, hello protocol.NativeHello) (net.Conn, error) {
		ids = append(ids, hello.RegistrationID)
		if len(ids) == 1 {
			return nil, io.EOF
		}
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			if err := protocol.WriteFrameJSON(server, protocol.Message{Type: "registration", Admission: "rejected"}); err != nil {
				t.Error(err)
			}
		}()
		return client, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := run(ctx, request, "", dial); err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatal("missing registration denial", err)
	}
	if len(ids) != 2 || !validToken(ids[0]) || ids[0] != ids[1] {
		t.Fatal("registration retry lost pending request")
	}
	assertUnchangedConfig(t, path, raw)
}
