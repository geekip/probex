package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"probex/internal/release"
)

func TestListenConfigFromFile(t *testing.T) {
	programDir, configDir := t.TempDir(), t.TempDir()
	path := filepath.Join(configDir, "server.json")
	input := `{
		"listen":"127.0.0.1:18700", "db_file":"configured.db",
		"tls":{"enable":true,"cert":"tls/server.crt","key":"tls/server.key"},
		"agent":{"enable_tcp":true,"enable_registration":true,"auto_approve":true,"join_ttl":"12h","report_interval":45},
		"internal_agent":{"enable":false,"enable_terminal":false,"enable_forward":false,"enable_file_manager":false},
		"server":{"enable_web":false,"command_timeout":45,"command_history_days":9,"session_hours":18,"trusted_proxies":["192.0.2.10","2001:db8:42::/48"]},
		"auto_update":{"enable":true,"release_type":"local","release_uri":"./updates/","github_proxies":[],"check_interval":"24h"},
		"security":{"password":"stored-password"}
	}`
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROBEX_PASSWORD", "cli-environment-password")
	config, store, err := listenConfig([]string{"--config", path}, programDir)
	if err != nil {
		t.Fatal(err)
	}
	if config.Listen != "127.0.0.1:18700" || config.DB != filepath.Join(configDir, "configured.db") || config.Security.Password != "stored-password" ||
		!config.TLS.Enable || config.TLS.Cert != filepath.Join(configDir, "tls/server.crt") || config.TLS.Key != filepath.Join(configDir, "tls/server.key") ||
		config.Server.EnableWeb || config.InternalAgent.Enable || !config.Agent.EnableTCP || !config.Agent.AllowRegistration || !config.Agent.AutoApprove ||
		config.Update.ReleaseType != "local" || config.Update.ReleaseURI != "./updates/" || !reflect.DeepEqual(config.Update.GitHubProxies, []string{}) || config.Agent.ReportInterval != 45 || config.Server.HistoryDays != 9 {
		t.Fatal("file settings were not applied")
	}
	if config.InternalAgent != (internalAgentConfig{EnableCommand: true}) {
		t.Fatal("internal Agent permissions were not applied", config.InternalAgent)
	}
	if !reflect.DeepEqual(config.Server.TrustedProxies, []string{"192.0.2.10", "2001:db8:42::/48"}) {
		t.Fatal("configured trusted proxies were not loaded", config.Server.TrustedProxies)
	}
	if got, err := config.enrollmentTTL(); err != nil || got != 12*time.Hour {
		t.Fatal(got, err)
	}
	if err := os.Mkdir(filepath.Join(configDir, "updates"), 0700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"agent":{"version":"1.2.0","assets":{"linux-amd64":{"url":"probex-agent-linux-amd64"}}},
		"server":{"version":"1.0.0","assets":{"linux-amd64":{"url":"probex-server-linux-amd64"}}}}`
	if err := os.WriteFile(filepath.Join(configDir, "updates", "release.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	source, interval, err := config.releaseSettings(filepath.Dir(store.path))
	if err != nil || interval != 24*time.Hour {
		t.Fatal(interval, err)
	}
	if m, err := source.Fetch(t.Context()); err != nil || m.Agent.Version != "1.2.0" || m.Server.Version != "1.0.0" {
		t.Fatal("local release root must resolve from the selected configuration file", err)
	}
	if before, err := os.ReadFile(path); err != nil || string(before) != input {
		t.Fatal("startup changed an existing valid config", err)
	}
	if _, err := store.update(json.RawMessage(`{"server":{"session_hours":2}}`)); err != nil {
		t.Fatal(err)
	}
	if err := store.saveCredentials("new-password", totpConfig{}); err != nil {
		t.Fatal(err)
	}
	after, _, err := listenConfig([]string{"--config", path}, programDir)
	config.Security.Password = "new-password"
	config.Server.SessionHours = 2
	if err != nil || !reflect.DeepEqual(after, config) {
		t.Fatal("saving credentials or Web settings changed startup options", err)
	}
}

func TestListenConfigDefaultsAndRemovedFlags(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if _, _, err := listenConfig(nil, dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing configuration: %v", err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	config, _, err := listenConfig(nil, dir)
	if err != nil || config.Security.Password == "" || config.DB != filepath.Join(dir, "probex.db") || config.Listen != "127.0.0.1:17892" ||
		!config.Server.EnableWeb || !config.InternalAgent.Enable || config.Agent.EnableTCP || config.Agent.AllowRegistration || config.Agent.AutoApprove || config.TLS.Enable ||
		config.Agent.JoinTTL != "24h" || !config.Update.Enable || config.Update.ReleaseType != "github" || config.Update.ReleaseURI != release.DefaultRepo ||
		!reflect.DeepEqual(config.Update.GitHubProxies, release.DefaultGitHubProxies()) || config.Update.CheckInterval != "6h" {
		t.Fatal("incorrect defaults", err)
	}
	if !config.InternalAgent.EnableTerminal || !config.InternalAgent.EnableCommand || !config.InternalAgent.EnableForward || !config.InternalAgent.EnableFileManager {
		t.Fatal("internal Agent permissions should be enabled by default", config.InternalAgent)
	}
	if saved, err := os.ReadFile(path); err != nil || bytes.Contains(saved, []byte(`"trusted_proxies"`)) {
		t.Fatal("default trusted proxies must be omitted from the saved configuration", err)
	}
	for _, args := range [][]string{{"--config", ""}, {"127.0.0.1:17892"}, {"--listen=:17892"}, {"--db=x"}, {"--password=x"}, {"--auto-update=false"}, {"--release-url=x"}, {"--enable-web=false"}, {"--tls-cert=x"}} {
		if _, _, err := listenConfig(args, dir); err == nil {
			t.Fatalf("accepted removed startup option %q", args)
		}
	}
	for _, cmd := range []string{"create-ca", "create-tls", "listen"} {
		if err := Main([]string{cmd}); err == nil {
			t.Fatalf("accepted removed command %q", cmd)
		}
	}
}

func TestParseTrustedProxies(t *testing.T) {
	for entry, want := range map[string]string{
		"192.0.2.10":             "192.0.2.10/32",
		"192.0.2.3/24":           "192.0.2.0/24",
		"2001:db8::1":            "2001:db8::1/128",
		"2001:db8::1/64":         "2001:db8::/64",
		"::ffff:192.0.2.1":       "192.0.2.1/32",
		"::ffff:192.0.2.129/120": "192.0.2.0/24",
	} {
		got, err := parseTrustedProxies([]string{entry})
		if err != nil || len(got) != 1 || got[0] != netip.MustParsePrefix(want) {
			t.Errorf("proxy %q: got %v, %v; want %s", entry, got, err, want)
		}
	}
	for _, entry := range []string{"", "example.test", "192.0.2.1/33", "::ffff:192.0.2.1/80", "fe80::1%eth0"} {
		if _, err := parseTrustedProxies([]string{"127.0.0.1", entry}); err == nil || !strings.Contains(err.Error(), "server.trusted_proxies[1]") {
			t.Errorf("invalid proxy %q: got %v", entry, err)
		}
	}
}

func TestListenConfigRejectsInvalidFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	for _, input := range []string{
		"", "  ", "null", "[]", "{} {}",
		`{"tls":{"enable":true}}`, `{"tls":{"enable":true,"cert":"a"}}`,
		`{"auto_update":{"release_url":"https://origin.example/release.json"}}`, `{"adminToken":"old"}`, `{"security":{"password":"old","typo":1}}`,
		`{"server":"tcp://agent:17892"}`, `{"internal_agent":{"typo":true}}`,
		`{"enable-agent":false}`, `{"server":{"enable_agent":false}}`,
		`{"internal_agent":{"enable":true},"server":{"enable_agent":false}}`,
		`{"password":"old","settings":{}}`,
	} {
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := listenConfig(nil, dir); err == nil {
			t.Fatalf("accepted invalid config %q", input)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != input {
			t.Fatalf("invalid config %q changed on disk: %q, %v", input, got, err)
		}
	}
}
