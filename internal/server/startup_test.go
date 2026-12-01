package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestListenConfigMergesFlagsAndPreservesConfig(t *testing.T) {
	programDir, configDir := t.TempDir(), t.TempDir()
	path := filepath.Join(configDir, "server.json")
	input := `{
		"listen":"127.0.0.1:18700", "db":"configured.db", "password":"stored-password",
		"tls-cert":"tls/server.crt", "tls-key":"tls/server.key",
		"allow-registration":false, "auto-approve":false, "join-ttl":"12h",
		"enable-agent":false, "enable-web":false
	}`
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROBEX_PASSWORD", "cli-environment-password")
	config, store, err := listenConfig([]string{"--config", path}, programDir)
	if err != nil {
		t.Fatal(err)
	}
	want := startupConfig{
		Listen: "127.0.0.1:18700", DB: filepath.Join(configDir, "configured.db"), Password: "stored-password",
		TLSCert: filepath.Join(configDir, "tls", "server.crt"), TLSKey: filepath.Join(configDir, "tls", "server.key"),
		JoinTTL: "12h",
	}
	if config != want {
		t.Fatal("file configuration was not applied")
	}
	if ttl, err := config.enrollmentTTL(); ttl != 12*time.Hour || err != nil {
		t.Fatal(ttl, err)
	}

	options := []string{"127.0.0.1:18701", "--config", path, "--listen", "127.0.0.1:18702",
		"--db", "override.db", "--password", "override-password", "--tls-cert=", "--tls-key=",
		"--allow-registration", "true", "--auto-approve", "--join-ttl", "30m", "--enable-agent", "--enable-web=true"}
	override, _, err := listenConfig(options, programDir)
	if err != nil {
		t.Fatal(err)
	}
	want = startupConfig{
		Listen: "127.0.0.1:18702", DB: "override.db", Password: "override-password", JoinTTL: "30m",
		AllowRegistration: true, AutoApprove: true, EnableAgent: true, EnableWeb: true, passwordOverride: true,
	}
	if override != want {
		t.Fatal("explicit startup arguments did not override the file")
	}
	positional, _, err := listenConfig(options[:3], programDir)
	if err != nil || positional.Listen != "127.0.0.1:18701" {
		t.Fatal("positional listen address did not override the file", err)
	}
	before, err := os.ReadFile(path)
	if err != nil || string(before) != input {
		t.Fatal("startup overrides changed the configuration file", err)
	}
	if _, err := store.update(json.RawMessage(`{"server":{"sessionHours":2}}`)); err != nil {
		t.Fatal(err)
	}
	if err := store.saveCredentials("new-password", totpConfig{}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.reset(); err != nil {
		t.Fatal(err)
	}
	after, _, err := listenConfig([]string{"--config", path}, programDir)
	config.Password = "new-password"
	if err != nil || after != config {
		t.Fatal("saving credentials or Web settings changed startup options", err)
	}
}

func TestListenConfigDefaultsAndRemovedPasswordOptions(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "probexd.token"), []byte("old-password"), 0600); err != nil {
		t.Fatal(err)
	}
	config, _, err := listenConfig(nil, dir)
	if err != nil || config.Password == "" || config.Password == "old-password" ||
		config.DB != filepath.Join(dir, "probex.db") || config.Listen != "127.0.0.1:17892" || !config.EnableWeb {
		t.Fatal("default startup did not generate a config password and enable Web", err)
	}
	for _, name := range []string{"password-file", "admin-token", "admin-token-file"} {
		if _, _, err := listenConfig([]string{"--" + name + "=unused"}, dir); err == nil {
			t.Fatalf("accepted removed startup option %s", name)
		}
	}
	configPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(configPath, []byte(`{"adminToken":"old-password"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := listenConfig(nil, dir); err == nil {
		t.Fatal("accepted the removed adminToken field")
	}
}
