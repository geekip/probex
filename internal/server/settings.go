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
	"probex/web"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

type settings struct {
	Browser struct {
		Editor struct {
			Palette      string  `json:"palette"`
			Font         string  `json:"font"`
			FontSize     int     `json:"fontSize"`
			LineHeight   float64 `json:"lineHeight"`
			LineNumbers  bool    `json:"lineNumbers"`
			WordWrap     bool    `json:"wordWrap"`
			TabWidth     int     `json:"tabWidth"`
			Indentation  string  `json:"indentation"`
			AutoSave     bool    `json:"autoSave"`
			PreviewLines int     `json:"previewLines"`
		} `json:"editor"`
		Terminal terminalSettings `json:"terminal"`
		Files    struct {
			Hidden           bool     `json:"hidden"`
			Columns          []string `json:"columns"`
			Sort             string   `json:"sort"`
			Order            string   `json:"order"`
			DirectoriesFirst bool     `json:"directoriesFirst"`
			RowHeight        int      `json:"rowHeight"`
		} `json:"files"`
		Transfers struct {
			Conflict string `json:"conflict"`
		} `json:"transfers"`
		Shortcuts map[string]string `json:"shortcuts"`
	} `json:"browser"`
	Agent struct {
		ReportInterval int `json:"reportInterval"`
	} `json:"agent"`
	Server struct {
		CommandTimeout int `json:"commandTimeout"`
		HistoryDays    int `json:"historyDays"`
		SessionHours   int `json:"sessionHours"`
	} `json:"server"`
}

type terminalSettings struct {
	Palette      string  `json:"palette"`
	Font         string  `json:"font"`
	FontSize     int     `json:"fontSize"`
	LineHeight   float64 `json:"lineHeight"`
	CursorStyle  string  `json:"cursorStyle"`
	CursorBlink  bool    `json:"cursorBlink"`
	ConfirmPaste bool    `json:"confirmPaste"`
}

func (t *terminalSettings) UnmarshalJSON(data []byte) error {
	type current terminalSettings
	// Allow old config.json files to load after removing history settings.
	input := struct {
		*current
		RestoreHistory json.RawMessage `json:"restoreHistory"`
		HistoryLines   json.RawMessage `json:"historyLines"`
	}{current: (*current)(t)}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(&input)
}

type diskConfig struct {
	startupConfig
	TwoFactor totpConfig `json:"twoFactor,omitzero"`
	Settings  settings   `json:"settings"`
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

func (s *settings) normalizeShortcuts() {
	for id, key := range s.Browser.Shortcuts {
		if fallback, exists := shortcutDefaults[id]; !exists || key == fallback || strings.ContainsRune(key, ' ') {
			delete(s.Browser.Shortcuts, id)
		}
	}
}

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
	err = json.Unmarshal(encoded, &result)
	return result, err
}

func defaultDiskConfig() diskConfig {
	return diskConfig{startupConfig: defaultStartupConfig(), Settings: defaultSettings()}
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
	if err := decoder.Decode(&config); err != nil && err != io.EOF {
		return config, fmt.Errorf("invalid configuration %s: %w", path, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return config, fmt.Errorf("unexpected data in %s", path)
	}
	if (config.Password != "" || config.TwoFactor != (totpConfig{})) && runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return config, fmt.Errorf("configuration %s contains management credentials and must be accessible only to its owner", path)
	}
	if config.TwoFactor != (totpConfig{}) && !config.TwoFactor.valid() {
		return config, fmt.Errorf("invalid twoFactor configuration in %s", path)
	}
	config.Settings.normalizeShortcuts()
	return config, config.Settings.validate()
}

func openSettings(path, initialPassword string) (*settingsStore, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	config, err := readConfig(path)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return nil, err
	}
	store := &settingsStore{path: path, data: config}
	if missing || config.Password == "" {
		if initialPassword == "" {
			initialPassword = protocol.RandomID()
		}
		store.data.Password = initialPassword
		if err := store.persist(store.data, missing); err != nil {
			return nil, err
		}
	}
	return store, nil
}

func (s *settingsStore) persist(config diskConfig, create bool) error {
	if s.path == "" {
		return nil
	}
	current, err := configObject(config)
	if err != nil {
		return err
	}
	defaults, err := configObject(defaultDiskConfig())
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
	if create {
		return os.Link(file.Name(), s.path)
	}
	return os.Rename(file.Name(), s.path)
}

func (s *settingsStore) current() settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Settings
}

func (s *settingsStore) credentials() (string, totpConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Password, s.data.TwoFactor
}

func (s *settingsStore) saveCredentials(password string, factor totpConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	next.Password = password
	next.TwoFactor = factor
	if err := s.persist(next, false); err != nil {
		return err
	}
	s.data = next
	return nil
}

func (s *settingsStore) update(patch json.RawMessage) (settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	next.Settings = next.Settings.clone()
	var fields struct {
		Browser struct {
			Shortcuts json.RawMessage `json:"shortcuts"`
		} `json:"browser"`
	}
	if err := json.Unmarshal(patch, &fields); err != nil {
		return settings{}, operationError(400, "invalid_params", "invalid settings")
	}
	if fields.Browser.Shortcuts != nil {
		next.Settings.Browser.Shortcuts = make(map[string]string)
	}
	decoder := json.NewDecoder(bytes.NewReader(patch))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&next.Settings); err != nil {
		return settings{}, operationError(400, "invalid_params", "invalid settings")
	}
	next.Settings.normalizeShortcuts()
	if err := next.Settings.validate(); err != nil {
		return settings{}, err
	}
	return s.commitSettings(next)
}

func (s *settingsStore) reset() (settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	next.Settings = defaultSettings()
	return s.commitSettings(next)
}

func (s *settingsStore) commitSettings(next diskConfig) (settings, error) {
	if reflect.DeepEqual(next.Settings, s.data.Settings) {
		return s.data.Settings, nil
	}
	if err := s.persist(next, false); err != nil {
		return settings{}, err
	}
	s.data = next
	return next.Settings, nil
}

func (s settings) validate() error {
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
