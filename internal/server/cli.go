package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"probex/internal/protocol"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func Main(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return listen(args)
	}
	if args[0] == "listen" {
		return listen(args[1:])
	}
	if args[0] == "create-tls" || args[0] == "create-ca" {
		return certificateCommand(args[0], args[1:])
	}
	return manage(args[0], args[1:])
}

func listen(args []string) error {
	directory, err := programDirectory()
	if err != nil {
		return err
	}
	config, preferences, err := listenConfig(args, directory)
	if err != nil {
		return err
	}
	joinTTL, err := config.enrollmentTTL()
	if err != nil {
		return err
	}
	if (config.TLSCert == "") != (config.TLSKey == "") {
		return fmt.Errorf("both tls-cert and tls-key required")
	}
	if !config.passwordOverride {
		log.Printf("management password in configuration: %s", preferences.path)
	}

	store, err := OpenStore(config.DB)
	if err != nil {
		return err
	}
	defer store.Close()
	var publicCertificates []byte
	if config.TLSCert != "" {
		data, err := os.ReadFile(config.TLSCert)
		if err != nil {
			return err
		}
		for len(data) != 0 {
			block, rest := pem.Decode(data)
			if block == nil {
				break
			}
			data = rest
			if block.Type == "CERTIFICATE" {
				if _, err := x509.ParseCertificate(block.Bytes); err != nil {
					return err
				}
				publicCertificates = append(publicCertificates, pem.EncodeToMemory(block)...)
			}
		}
		if len(publicCertificates) == 0 {
			return fmt.Errorf("TLS file contains no certificates")
		}
	}
	listener, err := net.Listen("tcp", config.Listen)
	if err != nil {
		return err
	}
	defer listener.Close()
	app, err := New(store, Config{
		Password: config.Password, AllowRegistration: config.AllowRegistration, AutoApprove: config.AutoApprove,
		CA: string(publicCertificates), EnrollmentTTL: joinTTL, LocalNode: config.EnableAgent, DisableWeb: !config.EnableWeb,
		settings: preferences, passwordOverride: config.passwordOverride,
	})
	if err != nil {
		return err
	}
	defer app.Close()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		return err
	}
	app.config.Port, err = strconv.Atoi(port)
	if err != nil {
		return err
	}
	var tlsConfig *tls.Config
	if config.TLSCert != "" {
		pair, err := tls.LoadX509KeyPair(config.TLSCert, config.TLSKey)
		if err != nil {
			return err
		}
		tlsConfig = &tls.Config{Certificates: []tls.Certificate{pair}}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("probexd %s listening on %s", protocol.Version, listener.Addr())
	return app.Serve(ctx, listener, tlsConfig)
}
func manage(action string, args []string) error {
	if action != "cp" && action != "forward" && action != "list" && action != "add" && action != "approve" && action != "reject" && action != "remove" && action != "exec" {
		return fmt.Errorf("unknown command %q", action)
	}
	forwardMode := "create"
	if action == "forward" && len(args) > 0 && (args[0] == "list" || args[0] == "remove") {
		forwardMode, args = args[0], args[1:]
	}
	f := flag.NewFlagSet(action, flag.ContinueOnError)
	serverURL := f.String("server", "", "native management address (defaults to the address in the local config)")
	password := f.String("password", "", "management password (or PROBEX_PASSWORD)")
	configPath := f.String("config", "", "local server configuration file (default config.json beside the executable)")
	var name, newName, command string
	var timeout int
	if action != "cp" {
		f.StringVar(&name, "client", "", "node name or ID")
		f.StringVar(&newName, "name", "", "new node name")
		f.StringVar(&command, "command", "", "shell command")
		f.IntVar(&timeout, "timeout", 0, "remote command timeout in seconds")
	}
	ca := f.String("ca", "", "custom CA file")
	recursive, force := false, false
	if action == "cp" {
		f.Usage = func() {
			fmt.Fprintln(f.Output(), "Usage: probexd cp [-r] [-f] [--server tcp://HOST:PORT|tls://HOST:PORT] SOURCE... DESTINATION")
			fmt.Fprintln(f.Output(), "Use NAME:PATH or ID:PATH for a node; unprefixed paths belong to the CLI host.")
			fmt.Fprintln(f.Output(), "Prefix local names containing ':' with './'. Local Windows drive letters take precedence over node names.")
			f.PrintDefaults()
		}
		f.BoolVar(&recursive, "r", false, "copy directories recursively, preserving empty directories")
		f.BoolVar(&force, "f", false, "overwrite existing files without prompting")
	}
	network := "tcp"
	if action == "forward" {
		f.StringVar(&network, "protocol", "tcp", "forwarding protocol: tcp or udp")
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	var paths []copyPath
	var pairs []forwardPair
	if action == "forward" {
		rest := f.Args()
		if forwardMode == "create" && len(rest) > 0 && (rest[0] == "list" || rest[0] == "remove") {
			forwardMode = rest[0]
			rest = rest[1:]
		}
		args = rest
		switch forwardMode {
		case "list":
			if len(args) != 0 {
				return fmt.Errorf("forward list takes no positional arguments")
			}
		case "remove":
			if len(args) == 0 {
				return fmt.Errorf("forward remove requires one or more IDs")
			}
			for _, id := range args {
				if !protocol.ValidNodeID(id) {
					return fmt.Errorf("invalid forward ID %q", id)
				}
			}
		default:
			var err error
			pairs, err = parseForwardPairs(args, network)
			if err != nil {
				return err
			}
		}
	} else if action == "cp" {
		var err error
		paths, err = parseCopyPaths(f.Args(), runtime.GOOS == "windows")
		if err != nil {
			return err
		}
	} else if f.NArg() != 0 {
		return fmt.Errorf("unexpected arguments")
	}
	if !flagWasSet(f, "password") {
		*password = os.Getenv("PROBEX_PASSWORD")
	}
	useConfigEndpoint := !flagWasSet(f, "server")
	useConfigPassword := *password == "" && (useConfigEndpoint || localManagement(*serverURL))
	if useConfigEndpoint || useConfigPassword {
		path := *configPath
		if path == "" {
			dir, err := programDirectory()
			if err != nil {
				return err
			}
			path = filepath.Join(dir, "config.json")
		}
		config, err := readConfig(path)
		if err != nil && (!errors.Is(err, os.ErrNotExist) || *configPath != "" || useConfigPassword) {
			return err
		}
		if useConfigEndpoint {
			*serverURL, err = config.managementEndpoint()
			if err != nil {
				return err
			}
			if !flagWasSet(f, "ca") {
				*ca = configFilePath(filepath.Dir(path), config.TLSCert)
			}
		}
		if useConfigPassword {
			*password = config.Password
		}
	}
	if _, err := protocol.ParseNativeEndpoint(*serverURL); err != nil {
		return err
	}
	if *password == "" {
		return fmt.Errorf("management password required: use --password or PROBEX_PASSWORD")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	client, err := dialAdmin(ctx, *serverURL, *password, *ca)
	if err != nil {
		return err
	}
	defer client.conn.Close()
	if action == "cp" {
		return copyNativeCommand(ctx, client, paths, recursive, force)
	}
	if action == "forward" {
		return forwardCommand(ctx, forwardMode, args, pairs, name, client)
	}
	if action == "add" {
		var result struct {
			Key string `json:"key"`
		}
		if err := client.call(ctx, "nodes.add", "", "", map[string]string{"name": newName}, &result); err != nil {
			return err
		}
		fmt.Println(result.Key)
		return nil
	}
	var nodes []protocol.Node
	if err := client.call(ctx, "nodes.list", "", "", nil, &nodes); err != nil {
		return err
	}
	if action == "list" {
		fmt.Println("NAME\tSTATUS\tJOINED_AT\tID")
		for _, n := range nodes {
			joined := "—"
			if n.JoinedAt != nil {
				joined = n.JoinedAt.Local().Format(time.RFC3339)
			}
			fmt.Printf("%s\t%s\t%s\t%s\n", n.Name, n.Status, joined, n.ID)
		}
		return nil
	}
	selected, err := resolveNode(nodes, name)
	if err != nil {
		return err
	}
	node := &selected
	if action == "approve" || action == "reject" {
		var updated protocol.Node
		if err := client.call(ctx, "nodes."+action, node.ID, "", map[string]string{}, &updated); err != nil {
			return err
		}
		fmt.Printf("%s\t%s\n", updated.Name, updated.Status)
		return nil
	}
	if action == "remove" {
		var result map[string]bool
		if err := client.call(ctx, "nodes.remove", node.ID, "", nil, &result); err != nil {
			return err
		}
		fmt.Println("removed", node.Name)
		return nil
	}
	var c protocol.Command
	if err := client.request(ctx, "commands.exec", node.ID, "", commandInput{Command: command, TimeoutSeconds: timeout}, &c, commandOutput); err != nil {
		return err
	}
	if c.Truncated {
		fmt.Fprintln(os.Stderr, "[output truncated]")
	}
	if c.Error != "" {
		fmt.Fprintln(os.Stderr, c.Error)
	}
	if c.Status != "succeeded" {
		code := 1
		if c.ExitCode != nil && *c.ExitCode > 0 && *c.ExitCode <= 255 {
			code = *c.ExitCode
		}
		return &protocol.ExitError{Code: code}
	}
	return nil
}
