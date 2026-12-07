package agent

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"probex/internal/release"
)

const agentUpdateUsage = `Usage: probex-agent update [--config FILE]

Check the configured server for a newer Agent and install it.
Uses the enrolled node token, including when auto_update is false.
Restart any running Agent using its existing launch method after installation.

Options:
  --config FILE   Read the Agent configuration from FILE.
  -h, --help      Show this help and exit.`

const agentUsage = `Usage: probex-agent [--config FILE]
       probex-agent update [--config FILE]

Start the Agent with config.json beside the executable.

Commands:
  update          Check the configured server and install a signed Agent update.

Options:
  --config FILE   Read the Agent configuration from FILE.
  -h, --help      Show this help and exit.
  -v, --version   Print the Agent version and exit.`

func Main(args []string) error {
	update := len(args) > 0 && args[0] == "update"
	usage := agentUsage
	if update {
		args, usage = args[1:], agentUpdateUsage
	}
	path, err := configPath(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Println(usage)
		return nil
	}
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	if update {
		defer stop()
		return manualUpdate(ctx, path, os.Stdout)
	}
	err = Run(ctx, Config{ConfigPath: path})
	stop()
	if errors.Is(err, release.ErrRestart) {
		return release.Restart(args, Main)
	}
	return err
}

func configPath(args []string) (string, error) {
	flags := flag.NewFlagSet("probex-agent", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("config", "", "Agent JSON configuration file")
	if err := flags.Parse(args); err != nil {
		return "", err
	}
	if flags.NArg() != 0 {
		return "", fmt.Errorf("unexpected argument %q (see probex-agent -h)", flags.Arg(0))
	}
	if flags.NFlag() == 0 {
		executable, err := os.Executable()
		if err != nil {
			return "", fmt.Errorf("cannot locate default config.json (use --config FILE): %w", err)
		}
		return filepath.Join(filepath.Dir(executable), "config.json"), nil
	}
	if *path == "" {
		return "", errors.New("--config requires a file path")
	}
	return filepath.Abs(*path)
}
