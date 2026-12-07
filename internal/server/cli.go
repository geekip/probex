package server

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"probex/internal/protocol"
	"probex/internal/release"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type cliCommand struct {
	action, subcommand, arguments, description string
}

var serverCommands = []cliCommand{
	{"update", "", "", "Check for a signed update and install it in the local server executable."},
	{"list", "", "", "List nodes, status, IDs and Agent versions."},
	{"add", "", "--name NAME", "Create a node and print its long-term token."},
	{"approve", "", "--client NODE", "Approve a pending registration."},
	{"reject", "", "--client NODE", "Reject a pending registration."},
	{"remove", "", "--client NODE", "Remove a node."},
	{"exec", "", "--client NODE --command COMMAND [--timeout SECONDS]", "Run a shell command on a node."},
	{"cp", "", "[-r] [-f] SOURCE... DESTINATION", "Copy files between this machine and a node, or between two nodes."},
	{"forward", "", "[--protocol PROTOCOL] LISTEN TARGET [LISTEN TARGET ...]", "Create TCP or UDP forwarding rules."},
	{"forward", "list", "[--client NODE]", "List forwarding rules, optionally filtered by node."},
	{"forward", "remove", "ID [ID ...]", "Remove forwarding rules by ID."},
}

func (c cliCommand) name() string {
	return strings.TrimSpace(c.action + " " + c.subcommand)
}

func serverUsage(f *flag.FlagSet) {
	out := f.Output()
	fmt.Fprintln(out, "Usage: probex-server [--config FILE]")
	fmt.Fprintln(out, "       probex-server COMMAND [options] [arguments]")
	fmt.Fprintln(out, "\nStart the server using config.json beside the executable or select a file with --config.")
	fmt.Fprintln(out, "\nOptions:")
	fmt.Fprintln(out, "  --config FILE     Path to the server JSON configuration.")
	fmt.Fprintln(out, "  -h, --help        Show this help.")
	fmt.Fprintln(out, "  -v, --version     Print the server version.")
	fmt.Fprintln(out, "\nCommands:")
	for _, c := range serverCommands {
		fmt.Fprintf(out, "  %-16s %s\n", c.name(), c.description)
	}
	fmt.Fprintln(out, "\nUse 'probex-server COMMAND -h' for command options and arguments.")
}

func (c cliCommand) printUsage(f *flag.FlagSet) {
	out := f.Output()
	fmt.Fprintln(out, "Usage: probex-server", strings.TrimSpace(c.name()+" [options] "+c.arguments))
	fmt.Fprintln(out, c.description)
	switch {
	case c.action == "cp":
		fmt.Fprintln(out, "Address node paths as NAME:PATH or ID:PATH. Unprefixed paths are local.")
		fmt.Fprintln(out, "Prefix local names containing ':' with './'. Local Windows drive letters take precedence.")
	case c.action == "forward" && c.subcommand == "":
		fmt.Fprintln(out, "LISTEN is HOST:PORT on the server. TARGET is NODE:PORT or NODE:HOST:PORT.")
		fmt.Fprintln(out, "\nSubcommands:")
		for _, sub := range serverCommands {
			if sub.action == c.action && sub.subcommand != "" {
				fmt.Fprintf(out, "  probex-server %s [options] %s\n", sub.name(), sub.arguments)
			}
		}
	}
	fmt.Fprintln(out, "\nOptions:")
	f.VisitAll(func(option *flag.Flag) {
		value, description := flag.UnquoteUsage(option)
		prefix := "--"
		if len(option.Name) == 1 {
			prefix = "-"
		}
		fmt.Fprintf(out, "  %-23s %s\n", strings.TrimSpace(prefix+option.Name+" "+value), description)
	})
	fmt.Fprintln(out, "  -h, --help              Show help for this command.")
}

// FlagSet writes help and errors to the same writer. Only explicit help goes
// to stdout; the caller reports parse errors on stderr.
func parseCLIFlags(f *flag.FlagSet, args []string) error {
	var output strings.Builder
	f.SetOutput(&output)
	err := f.Parse(args)
	if err == flag.ErrHelp {
		fmt.Print(output.String())
	}
	return err
}

func Main(args []string) error {
	var err error
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		err = listen(args)
	} else {
		err = manage(args[0], args[1:])
	}
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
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
	trustedProxies, err := parseTrustedProxies(config.Server.TrustedProxies)
	if err != nil {
		return err
	}
	releaseSource, releaseInterval, err := config.releaseSettings(filepath.Dir(preferences.path))
	if err != nil {
		return err
	}
	log.Printf("management password in configuration: %s", preferences.path)
	var tlsConfig *tls.Config
	if config.TLS.Enable {
		pair, err := tls.LoadX509KeyPair(config.TLS.Cert, config.TLS.Key)
		if err != nil {
			return fmt.Errorf("load configured TLS certificate and key: %w", err)
		}
		tlsConfig = &tls.Config{Certificates: []tls.Certificate{pair}}
	}
	store, err := OpenStore(config.DB)
	if err != nil {
		return err
	}
	defer store.Close()
	listener, err := net.Listen("tcp", config.Listen)
	if err != nil {
		return err
	}
	defer listener.Close()
	app, err := New(store, Config{
		TrustedProxies: trustedProxies,
		Password:       config.Security.Password, AgentTCP: config.Agent.EnableTCP, AllowRegistration: config.Agent.AllowRegistration, AutoApprove: config.Agent.AutoApprove,
		EnrollmentTTL: joinTTL, LocalNode: config.InternalAgent.Enable, DisableWeb: !config.Server.EnableWeb, settings: preferences, releaseSource: releaseSource,
	})
	if err != nil {
		return err
	}
	defer app.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var updates chan error
	if releaseInterval > 0 {
		updates = make(chan error, 1)
		go func() {
			err := app.checkReleases(serveCtx, releaseInterval)
			updates <- err
			if err != nil {
				cancel()
			}
		}()
	}
	log.Printf("probex-server %s listening on %s", protocol.Version, listener.Addr())
	err = app.Serve(serveCtx, listener, tlsConfig)
	cancel()
	if updates != nil {
		if updateErr := <-updates; updateErr != nil {
			return updateErr
		}
	}
	return err
}
func manualServerUpdate(f *flag.FlagSet, args []string) error {
	directory, err := programDirectory()
	if err != nil {
		return err
	}
	path := f.String("config", filepath.Join(directory, "config.json"), "server configuration `FILE`")
	if err := parseCLIFlags(f, args); err != nil {
		return err
	}
	if f.NArg() != 0 || *path == "" {
		return errors.New("usage: probex-server update [--config FILE]")
	}
	config, err := readConfig(*path)
	if err != nil {
		return fmt.Errorf("read server configuration %s: %w", *path, err)
	}
	source, err := config.releaseSource(filepath.Dir(*path))
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	target := runtime.GOOS + "-" + runtime.GOARCH
	latest, offer, data, err := manualRelease(ctx, source, "server", protocol.Version, target)
	if err != nil {
		return err
	}
	if data == nil {
		fmt.Printf("probex-server %s is up to date (release %s)\n", protocol.Version, latest)
		return nil
	}
	if err := release.Install(offer, "server", protocol.Version, target, data); err != nil {
		return err
	}
	fmt.Printf("Updated probex-server %s -> %s. Restart any running server to use the new version.\n", protocol.Version, latest)
	return nil
}

func manage(action string, args []string) error {
	forwardMode := ""
	if action == "forward" && len(args) > 0 && (args[0] == "list" || args[0] == "remove") {
		forwardMode, args = args[0], args[1:]
	}
	i := slices.IndexFunc(serverCommands, func(c cliCommand) bool {
		return c.action == action && c.subcommand == forwardMode
	})
	if i < 0 {
		return fmt.Errorf("unknown command %q (see 'probex-server -h')", action)
	}
	spec := serverCommands[i]
	f := flag.NewFlagSet(spec.name(), flag.ContinueOnError)
	f.Usage = func() { spec.printUsage(f) }
	if action == "update" {
		return manualServerUpdate(f, args)
	}
	serverURL := f.String("server", "", "management `URL` (tcp:// or tls://, defaults to the local configuration)")
	password := f.String("password", "", "management `PASSWORD` (or PROBEX_PASSWORD)")
	configPath := f.String("config", "", "local server configuration `FILE` (default: config.json beside the executable)")
	ca := f.String("ca", "", "TLS CA certificate `FILE`")
	var name, newName, command string
	var timeout int
	recursive, force := false, false
	network := "tcp"
	switch action {
	case "add":
		f.StringVar(&newName, "name", "", "display `NAME` for the invited node")
	case "approve", "reject", "remove", "exec":
		f.StringVar(&name, "client", "", "target `NODE` name or numeric ID")
		if action == "exec" {
			f.StringVar(&command, "command", "", "shell `COMMAND` to run")
			f.IntVar(&timeout, "timeout", 0, "timeout in `SECONDS` (default: configured server timeout)")
		}
	case "cp":
		f.BoolVar(&recursive, "r", false, "copy directories recursively, preserving empty directories")
		f.BoolVar(&force, "f", false, "overwrite existing files without prompting")
	case "forward":
		if forwardMode != "remove" {
			f.StringVar(&name, "client", "", "filter 'forward list' by `NODE` name or numeric ID")
		}
		if forwardMode == "" {
			f.StringVar(&network, "protocol", "tcp", "forwarding `PROTOCOL`: tcp (default), udp or tcp+udp")
		}
	}
	if err := parseCLIFlags(f, args); err != nil {
		return err
	}
	var paths []copyPath
	var pairs []forwardPair
	if action == "forward" {
		rest := f.Args()
		if forwardMode == "" && len(rest) > 0 && (rest[0] == "list" || rest[0] == "remove") {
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
			if config.TLS.Enable && !flagWasSet(f, "ca") {
				*ca = configFilePath(filepath.Dir(path), config.TLS.Cert)
			}
		}
		if useConfigPassword {
			*password = config.Security.Password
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
			Token string `json:"token"`
		}
		if err := client.call(ctx, "nodes.add", "", "", map[string]string{"name": newName}, &result); err != nil {
			return err
		}
		fmt.Println(result.Token)
		return nil
	}
	var nodes []protocol.Node
	if err := client.call(ctx, "nodes.list", "", "", nil, &nodes); err != nil {
		return err
	}
	if action == "list" {
		fmt.Println("NAME\tSTATUS\tJOINED_AT\tID\tAGENT_VERSION")
		for _, n := range nodes {
			joined := "—"
			if n.JoinedAt != nil {
				joined = n.JoinedAt.Local().Format(time.RFC3339)
			}
			version := "—"
			if n.Info.AgentVersion != "" {
				quoted := strconv.Quote(n.Info.AgentVersion)
				version = quoted[1 : len(quoted)-1]
			}
			fmt.Printf("%s\t%s\t%s\t%s\t%s\n", n.Name, n.Status, joined, n.ID, version)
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
