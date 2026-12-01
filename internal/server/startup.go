package server

import (
	"flag"
	"fmt"
	"net"
	"path/filepath"
	"time"
)

type startupConfig struct {
	Listen            string `json:"listen"`
	DB                string `json:"db"`
	Password          string `json:"password"`
	TLSCert           string `json:"tls-cert"`
	TLSKey            string `json:"tls-key"`
	AllowRegistration bool   `json:"allow-registration"`
	AutoApprove       bool   `json:"auto-approve"`
	JoinTTL           string `json:"join-ttl"`
	EnableAgent       bool   `json:"enable-agent"`
	EnableWeb         bool   `json:"enable-web"`
	passwordOverride  bool
}

func defaultStartupConfig() startupConfig {
	return startupConfig{
		Listen: "127.0.0.1:17892", AllowRegistration: true, AutoApprove: true,
		JoinTTL: "24h", EnableAgent: true, EnableWeb: true,
	}
}

func listenConfig(args []string, directory string) (startupConfig, *settingsStore, error) {
	explicit := defaultStartupConfig()
	var address string
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		address, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet("listen", flag.ContinueOnError)
	configPath := flags.String("config", filepath.Join(directory, "config.json"), "global configuration file")
	flags.StringVar(&explicit.Listen, "listen", explicit.Listen, "listen address")
	flags.StringVar(&explicit.DB, "db", filepath.Join(directory, "probex.db"), "database file")
	flags.StringVar(&explicit.Password, "password", "", "management password")
	flags.StringVar(&explicit.TLSCert, "tls-cert", "", "TLS certificate file")
	flags.StringVar(&explicit.TLSKey, "tls-key", "", "TLS key file")
	flags.BoolVar(&explicit.AllowRegistration, "allow-registration", explicit.AllowRegistration, "allow clients to submit registration requests")
	flags.BoolVar(&explicit.AutoApprove, "auto-approve", explicit.AutoApprove, "automatically approve new registration requests")
	flags.StringVar(&explicit.JoinTTL, "join-ttl", explicit.JoinTTL, "join key validity period (for example, 24h)")
	flags.BoolVar(&explicit.EnableAgent, "enable-agent", explicit.EnableAgent, "enable the built-in local node")
	flags.BoolVar(&explicit.EnableWeb, "enable-web", explicit.EnableWeb, "serve the Web UI and HTTP endpoints")
	if err := flags.Parse(booleanArgs(args)); err != nil {
		return startupConfig{}, nil, err
	}
	if flags.NArg() != 0 {
		return startupConfig{}, nil, fmt.Errorf("unexpected arguments")
	}
	passwordOverride := flagWasSet(flags, "password")
	if passwordOverride && explicit.Password == "" {
		return startupConfig{}, nil, fmt.Errorf("management password required")
	}
	store, err := openSettings(*configPath, explicit.Password)
	if err != nil {
		return startupConfig{}, nil, err
	}
	config := store.data.startupConfig
	config.passwordOverride = passwordOverride
	if address != "" {
		config.Listen = address
	}
	base := filepath.Dir(store.path)
	if config.DB == "" {
		config.DB = filepath.Join(directory, "probex.db")
	} else {
		config.DB = configFilePath(base, config.DB)
	}
	config.TLSCert = configFilePath(base, config.TLSCert)
	config.TLSKey = configFilePath(base, config.TLSKey)
	flags.Visit(func(option *flag.Flag) {
		switch option.Name {
		case "listen":
			config.Listen = explicit.Listen
		case "db":
			config.DB = explicit.DB
		case "password":
			config.Password = explicit.Password
		case "tls-cert":
			config.TLSCert = explicit.TLSCert
		case "tls-key":
			config.TLSKey = explicit.TLSKey
		case "allow-registration":
			config.AllowRegistration = explicit.AllowRegistration
		case "auto-approve":
			config.AutoApprove = explicit.AutoApprove
		case "join-ttl":
			config.JoinTTL = explicit.JoinTTL
		case "enable-agent":
			config.EnableAgent = explicit.EnableAgent
		case "enable-web":
			config.EnableWeb = explicit.EnableWeb
		}
	})
	return config, store, nil
}

func configFilePath(base, path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(base, path)
}

func flagWasSet(flags *flag.FlagSet, name string) bool {
	set := false
	flags.Visit(func(option *flag.Flag) { set = set || option.Name == name })
	return set
}

func (c startupConfig) enrollmentTTL() (time.Duration, error) {
	ttl, err := time.ParseDuration(c.JoinTTL)
	if err != nil || ttl <= 0 {
		return 0, fmt.Errorf("join-ttl must be a positive duration")
	}
	return ttl, nil
}

func (c startupConfig) managementEndpoint() (string, error) {
	host, port, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return "", fmt.Errorf("invalid configured listen address: %w", err)
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	if (c.TLSCert == "") != (c.TLSKey == "") {
		return "", fmt.Errorf("both tls-cert and tls-key required")
	}
	scheme := "tcp://"
	if c.TLSCert != "" {
		scheme = "tls://"
	}
	return scheme + net.JoinHostPort(host, port), nil
}
