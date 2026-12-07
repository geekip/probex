package agent

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"probex/internal/filelock"
	"probex/internal/protocol"
)

type diskConfig struct {
	Server            string `json:"server"`
	Token             string `json:"token,omitempty"`
	VerifyTLS         bool   `json:"verify_tls,omitempty"`
	CAFile            string `json:"ca_file,omitempty"`
	AutoUpdate        bool   `json:"auto_update,omitempty"`
	EnableTerminal    bool   `json:"enable_terminal,omitempty"`
	EnableCommand     bool   `json:"enable_command,omitempty"`
	EnableFileManager bool   `json:"enable_file_manager,omitempty"`
	EnableForward     bool   `json:"enable_forward,omitempty"`
	RegistrationID    string `json:"registration_id,omitempty"`
}

func validToken(value string) bool {
	_, err := hex.DecodeString(value)
	return len(value) == 64 && err == nil
}

func readConfig(path string) (diskConfig, []byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return diskConfig{}, nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return diskConfig{}, nil, err
	}
	cfg := &diskConfig{AutoUpdate: true, EnableTerminal: true, EnableCommand: true, EnableFileManager: true, EnableForward: true}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return diskConfig{}, nil, fmt.Errorf("read Agent configuration %s: %w", path, err)
	}
	if cfg == nil {
		return diskConfig{}, nil, fmt.Errorf("invalid Agent configuration %s: expected a JSON object", path)
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF {
		return diskConfig{}, nil, fmt.Errorf("unexpected data in %s", path)
	}
	if cfg.Token != "" || cfg.RegistrationID != "" {
		info, err := f.Stat()
		if err != nil {
			return diskConfig{}, nil, err
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
			return diskConfig{}, nil, fmt.Errorf("configuration %s contains credentials and must be accessible only to its owner (chmod 600)", path)
		}
	}
	return *cfg, data, nil
}

func writeConfig(path string, fields map[string]json.RawMessage) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".probex-config-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(f.Name()))
		}
	}()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	err = enc.Encode(fields)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (c Config) lock() (*os.File, error) {
	return filelock.Open(filepath.Join(filepath.Dir(c.ConfigPath), "."+filepath.Base(c.ConfigPath)+".lock"))
}

func (c *Config) loadConnection(cfg diskConfig) error {
	endpoint, err := protocol.ParseAgentEndpoint(cfg.Server)
	if err != nil {
		return fmt.Errorf("server in %s: %w", c.ConfigPath, err)
	}
	c.skipTLSVerify, c.caPEM = !cfg.VerifyTLS, nil
	if (endpoint.Scheme == "tls" || endpoint.Scheme == "wss") && !c.skipTLSVerify && cfg.CAFile != "" {
		path := cfg.CAFile
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(c.ConfigPath), path)
		}
		c.caPEM, err = os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read ca_file: %w", err)
		}
		if len(c.caPEM) == 0 {
			return fmt.Errorf("ca_file %s is empty", path)
		}
	}
	c.Server, c.Token = cfg.Server, cfg.Token
	return nil
}

func (c Config) prepare() (Config, error) {
	if c.ConfigPath == "" {
		return c, errors.New("Agent config path is required")
	}
	cfg, _, err := readConfig(c.ConfigPath)
	if errors.Is(err, os.ErrNotExist) && c.Server != "" {
		// Programmatic callers may supply configuration without a file.
		cfg = diskConfig{Server: c.Server, Token: c.Token, AutoUpdate: !c.UpdateDisabled,
			EnableTerminal: !c.TerminalDisabled, EnableCommand: !c.CommandDisabled,
			EnableFileManager: !c.FileManagerDisabled, EnableForward: !c.ForwardDisabled}
	} else if err != nil {
		return c, err
	} else if cfg.Token == "" {
		c.registrationConfig = &cfg
	}
	// A programmatic caller can supply the address alongside a saved token.
	effective := cfg
	if effective.Server == "" {
		effective.Server = c.Server
	}
	if err := c.loadConnection(effective); err != nil {
		return c, err
	}
	if c.Token != "" && !validToken(c.Token) {
		return c, errors.New("invalid Agent token")
	}
	if c.Token == "" {
		c.registrationID = cfg.RegistrationID
		if c.registrationID == "" {
			c.registrationID = protocol.RandomID()
		} else if !validToken(c.registrationID) {
			return c, errors.New("invalid pending Agent registration_id")
		}
	}
	c.UpdateDisabled = !cfg.AutoUpdate
	c.TerminalDisabled = !cfg.EnableTerminal
	c.CommandDisabled = !cfg.EnableCommand
	c.FileManagerDisabled = !cfg.EnableFileManager
	c.ForwardDisabled = !cfg.EnableForward
	return c, nil
}

func (c Config) saveToken(token string) error {
	lock, err := c.lock()
	if err != nil {
		return err
	}
	defer lock.Close()

	cfg, data, err := readConfig(c.ConfigPath)
	fields := make(map[string]json.RawMessage)
	if err == nil {
		// Compare identity against the file as it was when registration started.
		// Other settings may have been edited while waiting for approval.
		base := c.registrationConfig
		if base == nil {
			base = &diskConfig{} // This caller originally had no file.
		}
		if cfg.Server != base.Server || cfg.RegistrationID != base.RegistrationID {
			return errors.New("Agent server or credentials changed while registration was pending")
		}
		if cfg.Token == token {
			return nil
		}
		if cfg.Token != "" {
			return errors.New("Agent token changed while registration was pending")
		}
		if err := json.Unmarshal(data, &fields); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) || c.registrationConfig != nil {
		return err
	}
	// encoding/json accepts case-insensitive field names on input.
	key := "token"
	for k := range fields {
		if strings.EqualFold(k, key) {
			delete(fields, k)
		}
	}
	fields[key], err = json.Marshal(token)
	if err != nil {
		return err
	}
	return writeConfig(c.ConfigPath, fields)
}
