package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestConfigPersistsPasswordAndShortcutOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"security":{"password":"initial-password"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := openSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	configured, err := store.update(json.RawMessage(`{"browser":{"shortcuts":{"save_as":"F8","save":"Mod+S","search_editor":""}},"agent":{"report_interval":5},"server":{"command_timeout":25,"command_history_days":3,"session_hours":2}}`))
	if err != nil || configured.Browser.Shortcuts["save_as"] != "F8" || configured.Agent.ReportInterval != 5 {
		t.Fatalf("update %v: %v", configured, err)
	}
	body, err := json.Marshal(configured)
	if err != nil || strings.Contains(string(body), "initial-password") {
		t.Fatal("settings response must omit the password", err)
	}
	for _, key := range []string{"font_size", "cursor_blink", "directories_first", "save_as", "report_interval", "command_timeout", "command_history_days", "session_hours"} {
		if !strings.Contains(string(body), `"`+key+`":`) {
			t.Errorf("missing %s in settings response", key)
		}
	}
	if _, err := store.update(json.RawMessage(`{"agent":{"report_interval":0}}`)); err == nil {
		t.Fatal("invalid interval accepted")
	}
	reopened, err := openSettings(path)
	if err != nil || reopened.data.Security.Password != "initial-password" || !reflect.DeepEqual(reopened.current(), configured) {
		t.Fatal("settings and password were not persisted", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored struct {
		Security struct{ Password string }
		Browser  map[string]any
		Agent    struct {
			ReportInterval int `json:"report_interval"`
		}
		Server struct {
			SessionHours int `json:"session_hours"`
		}
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Security.Password != "initial-password" || stored.Agent.ReportInterval != 5 || stored.Server.SessionHours != 2 || configured.Server.CommandTimeout != 25 || configured.Server.HistoryDays != 3 {
		t.Fatal("server settings or password were not saved under canonical keys")
	}
	browser, err := json.Marshal(stored.Browser)
	if err != nil || string(browser) != `{"shortcuts":{"save_as":"F8","search_editor":""}}` {
		t.Fatalf("saved browser preferences = %s (%v)", browser, err)
	}
	reset, err := reopened.reset()
	if err != nil || !reflect.DeepEqual(reset, defaultSettings()) {
		t.Fatalf("reset %v: %v", reset, err)
	}
	data, err = os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "settings") || !strings.Contains(string(data), "initial-password") {
		t.Fatalf("reset left an unexpected config: %s (%v)", data, err)
	}
}

func TestConfigStartsFromEmptyObject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	store, err := openSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if store.data.Security.Password == "" || store.current().Agent.ReportInterval != 30 {
		t.Fatal("missing defaults or generated password")
	}
	if got := store.current().Browser.Editor.TabWidth; got != 2 {
		t.Fatalf("default editor Tab width = %d, want 2", got)
	}
	assertSavedConfig(t, path, map[string]any{"security": map[string]any{"password": store.data.Security.Password}})
}

func assertSavedConfig(t *testing.T, path string, want map[string]any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("saved config = %v, want %v", got, want)
	}
}

func TestSavingWebSettingsPreservesSparseConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	input := `{
		"db_file":"nodes.db",
		"auto_update":{"enable":false,"github_proxies":[],"release_type":"local","release_uri":"geekip/probex"},
		"agent":{"enable_registration":true,"enable_tcp":false},
		"server":{"session_hours":12},
		"security":{"password":"original"}
	}`
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := openSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	// The Web form submits its entire settings snapshot, including defaults.
	form := store.current()
	form.Browser.Title = "Control Room"
	body, err := json.Marshal(form)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.update(body); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"db_file":     "nodes.db",
		"auto_update": map[string]any{"enable": false, "github_proxies": []any{}, "release_type": "local", "release_uri": "geekip/probex"},
		"agent":       map[string]any{"enable_registration": true},
		"security":    map[string]any{"password": "original"},
		"browser":     map[string]any{"title": "Control Room"},
	}
	assertSavedConfig(t, path, want)

	if _, err := store.update(json.RawMessage(`{"agent":{"report_interval":10},"server":{"session_hours":6}}`)); err != nil {
		t.Fatal(err)
	}
	want["agent"] = map[string]any{"enable_registration": true, "report_interval": float64(10)}
	want["server"] = map[string]any{"session_hours": float64(6)}
	assertSavedConfig(t, path, want)

	if _, err := store.reset(); err != nil {
		t.Fatal(err)
	}
	delete(want, "browser")
	delete(want, "server")
	want["agent"] = map[string]any{"enable_registration": true}
	assertSavedConfig(t, path, want)

	if err := store.saveCredentials("updated", totpConfig{}); err != nil {
		t.Fatal(err)
	}
	want["security"] = map[string]any{"password": "updated"}
	assertSavedConfig(t, path, want)
}

func TestTerminalSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"browser":{"terminal":{"font_size":18}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := openSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	want := defaultSettings().Browser.Terminal
	want.FontSize = 18
	if got := store.current().Browser.Terminal; got != want {
		t.Fatalf("loaded terminal settings = %+v, want %+v", got, want)
	}
	if _, err := store.update(json.RawMessage(`{"browser":{"terminal":{"font_size":20}}}`)); err != nil {
		t.Fatal(err)
	}
	reopened, err := openSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	want.FontSize = 20
	if got := reopened.current().Browser.Terminal; got != want {
		t.Fatalf("persisted terminal settings = %+v, want %+v", got, want)
	}
}

func TestPageTitleSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"browser":{"title":"  监控中心  ","editor":{"font_size":14}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := openSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := store.current().Browser.Title; got != "监控中心" {
		t.Fatalf("configured page title = %q", got)
	}
	for _, tc := range []struct{ patch, want string }{
		{`{"browser":{"title":"  运维 & 监控  "}}`, "运维 & 监控"},
		{`{"browser":{"title":"  "}}`, "Probex"},
		{`{"browser":{"title":"节点管理"}}`, "节点管理"},
		{`{"browser":{"title":"Probex"}}`, "Probex"},
	} {
		updated, err := store.update(json.RawMessage(tc.patch))
		if err != nil || updated.Browser.Title != tc.want {
			t.Fatalf("updated page title = %q, want %q (%v)", updated.Browser.Title, tc.want, err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var saved struct{ Browser map[string]any }
		if err := json.Unmarshal(data, &saved); err != nil {
			t.Fatal(err)
		}
		wantBrowser := map[string]any{"editor": map[string]any{"font_size": float64(14)}}
		if tc.want != "Probex" {
			wantBrowser["title"] = tc.want
		}
		if !reflect.DeepEqual(saved.Browser, wantBrowser) {
			t.Fatalf("saved browser preferences = %v, want %v", saved.Browser, wantBrowser)
		}
		store, err = openSettings(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := store.current().Browser.Title; got != tc.want {
			t.Fatalf("reloaded page title = %q, want %q", got, tc.want)
		}
	}
}

func TestRejectUnknownSettingNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := openSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		`{"browser":{"editor":{"wordWrap":true}}}`,
		`{"browser":{"terminal":{"fontSize":12}}}`,
		`{"browser":{"files":{"directoriesFirst":true}}}`,
		`{"browser":{"shortcuts":{"saveAs":"F8"}}}`,
		`{"agent":{"reportInterval":5}}`,
		`{"server":{"historyDays":3}}`,
		`{"server":{"browser":{"title":"Probex"}}}`,
		`{"browser":{"terminal":{"restoreHistory":true}}}`,
		`{"browser":{"terminal":{"historyLines":40}}}`,
	} {
		if _, err := store.update(json.RawMessage(invalid)); err == nil {
			t.Fatalf("accepted settings update %s", invalid)
		}
		if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := openSettings(path); err == nil {
			t.Fatalf("accepted configuration %s", invalid)
		}
	}
}
