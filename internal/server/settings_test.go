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
	store, err := openSettings(path, "initial-password")
	if err != nil {
		t.Fatal(err)
	}
	configured, err := store.update(json.RawMessage(`{"browser":{"shortcuts":{"saveAs":"F8","save":"Mod+S","searchEditor":"","reloadEditor":"F9"}},"agent":{"reportInterval":5},"server":{"sessionHours":2}}`))
	if err != nil || configured.Browser.Shortcuts["saveAs"] != "F8" || configured.Agent.ReportInterval != 5 {
		t.Fatalf("update %v: %v", configured, err)
	}
	body, err := json.Marshal(configured)
	if err != nil || strings.Contains(string(body), "initial-password") {
		t.Fatal("settings response must omit the password")
	}
	if _, err := store.update(json.RawMessage(`{"agent":{"reportInterval":0}}`)); err == nil {
		t.Fatal("invalid interval accepted")
	}
	reopened, err := openSettings(path, "")
	if err != nil || reopened.data.Password != "initial-password" || reopened.current().Agent.ReportInterval != 5 || reopened.current().Browser.Shortcuts["saveAs"] != "F8" {
		t.Fatal("settings and password were not persisted", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored struct {
		Password string `json:"password"`
		Settings map[string]any
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Password != "initial-password" {
		t.Fatal("password was not saved under the password key")
	}
	want := "{\"agent\":{\"reportInterval\":5},\"browser\":{\"shortcuts\":{\"saveAs\":\"F8\",\"searchEditor\":\"\"}},\"server\":{\"sessionHours\":2}}"
	got, err := json.Marshal(stored.Settings)
	if err != nil || string(got) != want {
		t.Fatalf("stored settings: %s, want %s (%v)", got, want, err)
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
	store, err := openSettings(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if store.data.Password == "" || store.current().Agent.ReportInterval != 30 {
		t.Fatal("missing defaults or generated password")
	}
	if got := store.current().Browser.Editor.TabWidth; got != 2 {
		t.Fatalf("default editor Tab width = %d, want 2", got)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "settings") {
		t.Fatalf("zero config persisted defaults: %s (%v)", data, err)
	}
}

func TestConfigIgnoresRemovedTerminalHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	legacy := `{"password":"initial-password","settings":{"browser":{"terminal":{"restoreHistory":true,"historyLines":40,"fontSize":18}}}}`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := openSettings(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if store.data.Password != "initial-password" {
		t.Fatal("password was not loaded")
	}
	want := defaultSettings().Browser.Terminal
	want.FontSize = 18
	if got := store.current().Browser.Terminal; got != want {
		t.Fatalf("settings from old config = %+v, want %+v", got, want)
	}
	if _, err := store.update(json.RawMessage(`{"browser":{"terminal":{"typo":true}}}`)); err == nil {
		t.Fatal("accepted unknown terminal field")
	}
	updated, err := store.update(json.RawMessage(`{"browser":{"terminal":{"fontSize":20}}}`))
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(updated)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"password"`) {
		t.Fatal("saving settings dropped the password")
	}
	for _, document := range [][]byte{body, data} {
		if strings.Contains(string(document), "restoreHistory") || strings.Contains(string(document), "historyLines") {
			t.Fatalf("included removed settings: %s", document)
		}
	}
	reopened, err := openSettings(path, "")
	if err != nil {
		t.Fatal(err)
	}
	want.FontSize = 20
	if got := reopened.current().Browser.Terminal; got != want {
		t.Fatalf("persisted terminal settings = %+v, want %+v", got, want)
	}
}
