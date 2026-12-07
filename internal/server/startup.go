package server

import (
	"flag"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"time"

	"probex/internal/release"
)

type diskConfig struct {
	Listen string `json:"listen"`
	DB     string `json:"db_file"`
	TLS    struct {
		Enable bool   `json:"enable"`
		Cert   string `json:"cert"`
		Key    string `json:"key"`
	} `json:"tls"`
	Update struct {
		Enable        bool     `json:"enable"`
		ReleaseType   string   `json:"release_type"`
		ReleaseURI    string   `json:"release_uri"`
		GitHubProxies []string `json:"github_proxies"`
		CheckInterval string   `json:"check_interval"`
	} `json:"auto_update"`
	InternalAgent internalAgentConfig `json:"internal_agent"`
	Server        struct {
		EnableWeb      bool     `json:"enable_web"`
		TrustedProxies []string `json:"trusted_proxies,omitempty"`
		CommandTimeout int      `json:"command_timeout"`
		HistoryDays    int      `json:"command_history_days"`
		SessionHours   int      `json:"session_hours"`
	} `json:"server"`
	Agent struct {
		EnableTCP         bool   `json:"enable_tcp"`
		AllowRegistration bool   `json:"enable_registration"`
		AutoApprove       bool   `json:"auto_approve"`
		JoinTTL           string `json:"join_ttl"`
		ReportInterval    int    `json:"report_interval"`
	} `json:"agent"`
	Security struct {
		Password string `json:"password"`
		totpConfig
	} `json:"security"`
	Browser browserSettings `json:"browser"`
}

type internalAgentConfig struct {
	Enable            bool `json:"enable"`
	EnableTerminal    bool `json:"enable_terminal"`
	EnableCommand     bool `json:"enable_command"`
	EnableForward     bool `json:"enable_forward"`
	EnableFileManager bool `json:"enable_file_manager"`
}

func defaultDiskConfig() diskConfig {
	var c diskConfig
	c.Listen = "127.0.0.1:17892"
	c.InternalAgent = internalAgentConfig{
		Enable: true, EnableTerminal: true, EnableCommand: true, EnableForward: true, EnableFileManager: true,
	}
	c.Server.EnableWeb = true
	c.Agent.JoinTTL = "24h"
	c.Update.Enable = true
	c.Update.ReleaseType = "github"
	c.Update.GitHubProxies = release.DefaultGitHubProxies()
	c.Update.CheckInterval = "6h"
	c.applySettings(defaultSettings())
	return c
}

func listenConfig(args []string, directory string) (diskConfig, *settingsStore, error) {
	flags := flag.NewFlagSet("probex-server", flag.ContinueOnError)
	flags.Usage = func() { serverUsage(flags) }
	path := flags.String("config", filepath.Join(directory, "config.json"), "server configuration file")
	if err := parseCLIFlags(flags, args); err != nil {
		return diskConfig{}, nil, err
	}
	if flags.NArg() != 0 || *path == "" {
		return diskConfig{}, nil, fmt.Errorf("usage: probex-server [--config FILE]")
	}
	store, err := openSettings(*path)
	if err != nil {
		return diskConfig{}, nil, err
	}
	c := store.data
	base := filepath.Dir(store.path)
	if c.DB == "" {
		c.DB = filepath.Join(directory, "probex.db")
	} else {
		c.DB = configFilePath(base, c.DB)
	}
	c.TLS.Cert = configFilePath(base, c.TLS.Cert)
	c.TLS.Key = configFilePath(base, c.TLS.Key)
	return c, store, nil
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

func (c diskConfig) releaseSettings(configDir string) (*release.Source, time.Duration, error) {
	source, err := c.releaseSource(configDir)
	if err != nil || !c.Update.Enable {
		return source, 0, err
	}
	interval, err := time.ParseDuration(c.Update.CheckInterval)
	if err != nil || interval <= 0 {
		return nil, 0, fmt.Errorf("auto_update.check_interval must be a positive duration")
	}
	return source, interval, nil
}

func (c diskConfig) releaseSource(configDir string) (*release.Source, error) {
	return release.NewSource(c.Update.ReleaseType, c.Update.ReleaseURI, c.Update.GitHubProxies, configDir)
}

func (c diskConfig) enrollmentTTL() (time.Duration, error) {
	ttl, err := time.ParseDuration(c.Agent.JoinTTL)
	if err != nil || ttl <= 0 {
		return 0, fmt.Errorf("agent.join_ttl must be a positive duration")
	}
	return ttl, nil
}

func parseTrustedProxies(entries []string) ([]netip.Prefix, error) {
	var proxies []netip.Prefix
	for i, entry := range entries {
		if addr, err := netip.ParseAddr(entry); err == nil && addr.Zone() == "" {
			addr = addr.Unmap()
			proxies = append(proxies, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(entry)
		if err != nil {
			return nil, fmt.Errorf("server.trusted_proxies[%d] must be an IP address or CIDR", i)
		}
		if prefix.Addr().Is4In6() {
			if prefix.Bits() < 96 {
				return nil, fmt.Errorf("server.trusted_proxies[%d]: IPv4-mapped IPv6 prefixes require at least 96 bits", i)
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
		proxies = append(proxies, prefix.Masked())
	}
	return proxies, nil
}

func (c diskConfig) managementEndpoint() (string, error) {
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
	scheme := "tcp://"
	if c.TLS.Enable {
		scheme = "tls://"
	}
	return scheme + net.JoinHostPort(host, port), nil
}
