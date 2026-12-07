package agent

import (
	"os"
	"testing"

	"probex/internal/protocol"
)

func TestApprovalPreservesConcurrentSettingsAndCredentialChanges(t *testing.T) {
	path := putAgentConfig(t, `{"server":"ws://node:123","ca_file":"pki/root.pem","enable_terminal":false,"enable_command":false}`)
	request, err := (Config{ConfigPath: path}).prepare()
	if err != nil {
		t.Fatal(err)
	}
	edited := `{"server":"ws://node:123","ca_file":"pki/root.pem","enable_terminal":false,"enable_command":false,"enable_file_manager":false,"enable_forward":false,"verify_tls":false}`
	if err := os.WriteFile(path, []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	approved := protocol.RandomID()
	if err := request.saveToken(approved); err != nil {
		t.Fatal(err)
	}
	firstSave, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := request.saveToken(approved); err != nil {
		t.Fatal("duplicate reply", err)
	}
	assertUnchangedConfig(t, path, string(firstSave))
	saved, err := (Config{ConfigPath: path}).prepare()
	if err != nil || approved != saved.Token || saved.registrationID != "" || !saved.TerminalDisabled || !saved.CommandDisabled || !saved.FileManagerDisabled || !saved.ForwardDisabled || !saved.skipTLSVerify {
		t.Fatal("settings lost", err)
	}
	cfg, _, err := readConfig(path)
	if err != nil || cfg.CAFile != "pki/root.pem" {
		t.Fatal("CA file lost after token write", err)
	}

	replacement := `{ "server": "ws://node:123", "token": "` + protocol.RandomID() + `" }`
	if err := os.WriteFile(path, []byte(replacement), 0600); err != nil {
		t.Fatal(err)
	}
	if err := request.saveToken(approved); err == nil {
		t.Fatal("stale acknowledgement overwrote operator's new token")
	}
	assertUnchangedConfig(t, path, replacement)
}
