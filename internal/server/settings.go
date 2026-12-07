package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"probex/internal/protocol"
	"probex/internal/release"
	"probex/web"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

type browserSettings struct {
	Title  string `json:"title"`
	Editor struct {
		Palette      string  `json:"palette"`
		Font         string  `json:"font"`
		FontSize     int     `json:"font_size"`
		LineHeight   float64 `json:"line_height"`
		LineNumbers  bool    `json:"line_numbers"`
		WordWrap     bool    `json:"word_wrap"`
		TabWidth     int     `json:"tab_width"`
		Indentation  string  `json:"indentation"`
		AutoSave     bool    `json:"auto_save"`
		PreviewLines int     `json:"preview_lines"`
	} `json:"editor"`
	Terminal terminalSettings `json:"terminal"`
	Files    struct {
		Hidden           bool     `json:"hidden"`
		Columns          []string `json:"columns"`
		Sort             string   `json:"sort"`
		Order            string   `json:"order"`
		DirectoriesFirst bool     `json:"directories_first"`
		RowHeight        int      `json:"row_height"`
	} `json:"files"`
	Transfers struct {
		Conflict string `json:"conflict"`
	} `json:"transfers"`
	Shortcuts map[string]string `json:"shortcuts"`
}

type settings struct {
	Browser browserSettings `json:"browser"`
	Agent   struct {
		ReportInterval int `json:"report_interval"`
	} `json:"agent"`
	Server struct {
		CommandTimeout int `json:"command_timeout"`
		HistoryDays    int `json:"command_history_days"`
		SessionHours   int `json:"session_hours"`
	} `json:"server"`
}

type terminalSettings struct {
	Palette      string  `json:"palette"`
	Font         string  `json:"font"`
	FontSize     int     `json:"font_size"`
	LineHeight   float64 `json:"line_height"`
	CursorStyle  string  `json:"cursor_style"`
	CursorBlink  bool    `json:"cursor_blink"`
	ConfirmPaste bool    `json:"confirm_paste"`
}

func (c diskConfig) webSettings() settings {
	var s settings
	s.Browser = c.Browser
	s.Agent.ReportInterval = c.Agent.ReportInterval
	s.Server.CommandTimeout = c.Server.CommandTimeout
	s.Server.HistoryDays = c.Server.HistoryDays
	s.Server.SessionHours = c.Server.SessionHours
	return s
}

func (c *diskConfig) applySettings(s settings) {
	c.Browser = s.Browser
	c.Agent.ReportInterval = s.Agent.ReportInterval
	c.Server.CommandTimeout = s.Server.CommandTimeout
	c.Server.HistoryDays = s.Server.HistoryDays
	c.Server.SessionHours = s.Server.SessionHours
}

type settingsStore struct {
	mu   sync.Mutex
	path string
	data diskConfig
}

func embeddedDefaults[T any](data []byte) T {
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		panic(err)
	}
	return value
}

var (
	settingsDefaults = embeddedDefaults[settings](web.DefaultSettings)
	shortcutDefaults = embeddedDefaults[map[string]string](web.DefaultShortcuts)
)

func (s settings) clone() settings {
	s.Browser.Files.Columns = slices.Clone(s.Browser.Files.Columns)
	s.Browser.Shortcuts = maps.Clone(s.Browser.Shortcuts)
	return s
}

func defaultSettings() settings { return settingsDefaults.clone() }

func settingsDelta(current, defaults map[string]any) map[string]any {
	changes := make(map[string]any)
	for name, value := range current {
		if object, ok := value.(map[string]any); ok {
			base, _ := defaults[name].(map[string]any)
			if nested := settingsDelta(object, base); len(nested) != 0 {
				changes[name] = nested
			}
		} else if !reflect.DeepEqual(value, defaults[name]) {
			changes[name] = value
		}
	}
	return changes
}

func configObject(value diskConfig) (map[string]any, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	err = decoder.Decode(&result)
	return result, err
}

func readConfig(path string) (diskConfig, error) {
	config := defaultDiskConfig()
	file, err := os.Open(path)
	if err != nil {
		return config, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return config, err
	}
	if !info.Mode().IsRegular() {
		return config, fmt.Errorf("configuration %s must be a regular file", path)
	}
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	document := &config
	if err := decoder.Decode(&document); err != nil {
		return config, fmt.Errorf("invalid configuration %s: %w", path, err)
	}
	if document == nil {
		return config, fmt.Errorf("invalid configuration %s: expected a JSON object", path)
	}
	if config.Update.ReleaseType == "github" && config.Update.ReleaseURI == "" {
		config.Update.ReleaseURI = release.DefaultRepo
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return config, fmt.Errorf("unexpected data in %s", path)
	}
	if (config.Security.Password != "" || config.Security.totpConfig != (totpConfig{})) && runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return config, fmt.Errorf("configuration %s contains management credentials and must be accessible only to its owner", path)
	}
	if config.Security.totpConfig != (totpConfig{}) && !config.Security.valid() {
		return config, fmt.Errorf("invalid two-factor configuration in %s", path)
	}
	if config.TLS.Enable && (config.TLS.Cert == "" || config.TLS.Key == "") {
		return config, fmt.Errorf("tls.enable requires tls.cert and tls.key")
	}
	prefs := config.webSettings()
	if err := prefs.validateAndNormalize(); err != nil {
		return config, err
	}
	config.applySettings(prefs)
	return config, nil
}

func openSettings(path string) (*settingsStore, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	config, err := readConfig(path)
	if err != nil {
		return nil, fmt.Errorf("read server configuration %s: %w", path, err)
	}
	store := &settingsStore{path: path, data: config}
	if config.Security.Password == "" {
		store.data.Security.Password = protocol.RandomID()
		if err := store.persist(store.data); err != nil {
			return nil, err
		}
	}
	return store, nil
}

func (s *settingsStore) persist(config diskConfig) error {
	if s.path == "" {
		return nil
	}
	current, err := configObject(config)
	if err != nil {
		return err
	}
	base := defaultDiskConfig()
	if config.Update.ReleaseType == "github" {
		base.Update.ReleaseURI = release.DefaultRepo
	}
	defaults, err := configObject(base)
	if err != nil {
		return err
	}
	document := settingsDelta(current, defaults)
	file, err := os.CreateTemp(filepath.Dir(s.path), ".probex-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	writeErr := encoder.Encode(document)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), s.path)
}

func (s *settingsStore) current() settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.webSettings()
}

func (s *settingsStore) credentials() (string, totpConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Security.Password, s.data.Security.totpConfig
}

func (s *settingsStore) saveCredentials(password string, factor totpConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	next.Security.Password = password
	next.Security.totpConfig = factor
	if err := s.persist(next); err != nil {
		return err
	}
	s.data = next
	return nil
}

func (s *settingsStore) update(patch json.RawMessage) (settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prefs := s.data.webSettings().clone()
	var fields struct {
		Browser struct {
			Shortcuts json.RawMessage `json:"shortcuts"`
		} `json:"browser"`
	}
	if err := json.Unmarshal(patch, &fields); err != nil {
		return settings{}, operationError(400, "invalid_params", "invalid settings")
	}
	if fields.Browser.Shortcuts != nil {
		prefs.Browser.Shortcuts = make(map[string]string)
	}
	decoder := json.NewDecoder(bytes.NewReader(patch))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&prefs); err != nil {
		return settings{}, operationError(400, "invalid_params", "invalid settings")
	}
	if err := prefs.validateAndNormalize(); err != nil {
		return settings{}, err
	}
	return s.commitSettings(prefs)
}

func (s *settingsStore) reset() (settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commitSettings(defaultSettings())
}

func (s *settingsStore) commitSettings(prefs settings) (settings, error) {
	if reflect.DeepEqual(prefs, s.data.webSettings()) {
		return prefs, nil
	}
	next := s.data
	next.applySettings(prefs)
	if err := s.persist(next); err != nil {
		return settings{}, err
	}
	s.data = next
	return prefs, nil
}

func (s *settings) validateAndNormalize() error {
	s.Browser.Title = strings.TrimSpace(s.Browser.Title)
	if s.Browser.Title == "" {
		s.Browser.Title = settingsDefaults.Browser.Title
	}
	editor, term, files := s.Browser.Editor, s.Browser.Terminal, s.Browser.Files
	if editor.Font == "" || editor.FontSize < 8 || editor.FontSize > 32 || editor.LineHeight < 1 || editor.LineHeight > 2 ||
		editor.TabWidth < 1 || editor.TabWidth > 16 || editor.PreviewLines < 1 || editor.PreviewLines > 10000 ||
		term.Font == "" || term.FontSize < 8 || term.FontSize > 32 || term.LineHeight < 1 || term.LineHeight > 2 ||
		files.RowHeight < 24 || files.RowHeight > 44 ||
		s.Agent.ReportInterval < 5 || s.Agent.ReportInterval > 3600 || s.Server.CommandTimeout < 1 || s.Server.CommandTimeout > protocol.MaxCommandTimeout ||
		s.Server.HistoryDays < 0 || s.Server.HistoryDays > 3650 || s.Server.SessionHours < 1 || s.Server.SessionHours > 480 {
		return operationError(400, "invalid_params", "settings value is out of range")
	}
	if files.Columns == nil || s.Browser.Shortcuts == nil ||
		editor.Indentation != "spaces" && editor.Indentation != "tabs" ||
		term.CursorStyle != "block" && term.CursorStyle != "underline" && term.CursorStyle != "bar" ||
		files.Order != "asc" && files.Order != "desc" ||
		s.Browser.Transfers.Conflict != "ask" && s.Browser.Transfers.Conflict != "skip" && s.Browser.Transfers.Conflict != "replace" {
		return operationError(400, "invalid_params", "invalid settings choice")
	}
	for id, key := range s.Browser.Shortcuts {
		fallback, exists := shortcutDefaults[id]
		if !exists {
			return operationError(400, "invalid_params", fmt.Sprintf("unknown shortcut %q", id))
		}
		if key == fallback || strings.ContainsRune(key, ' ') {
			delete(s.Browser.Shortcuts, id)
		}
	}
	return nil
}

func (s *Server) pruneHistory() {
	days := s.settings.current().Server.HistoryDays
	if days == 0 {
		return
	}
	nodes, err := s.store.pruneCommands(time.Now().UTC().AddDate(0, 0, -days))
	if err != nil {
		log.Printf("prune command history: %v", err)
		return
	}
	for _, node := range nodes {
		s.publishUpdate("commands", node, "")
	}
}
