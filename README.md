# Probex · Simple, efficient host management

English | [简体中文](README.zh-CN.md)

Manage devices wherever they are, as long as they can reach the Probex server. Without SSH, you can view device metrics, open a terminal, run commands, manage and edit files, and forward TCP or UDP traffic to private services. Probex is designed for remote operations and for reaching services behind NAT.

## Features

- **Authenticated access.** The Web UI and management CLI use a management password. The browser receives a session cookie at sign-in. Each remote agent has its own identity. TLS protects both the browser and native connections. Keep the management password and agent state files private.
- **Outbound agent connection.** Run a lightweight agent on each remote device. The device needs a route to the server and requires no inbound management port or SSH service.
- **File management and editing.** Browse, upload, and download files, preview media and PDFs, and edit text in a multi-tab editor. Files that cannot be previewed open in an editor tab with a download button.
- **Interactive terminals and one-off commands.** Open persistent, split terminals with Unix shells or PowerShell on Windows. Run one-off commands from the CLI and view their output and exit status in the Web UI.
- **TCP and UDP forwarding.** Listen on the server and forward traffic to a service on the agent host or to a private address the agent can reach.
- **Web and CLI management.** Use the browser for daily operations and the CLI for node management, commands, file transfers, and forwarding.

## Quick start

This guide covers **v0.3.0**. Use matching server and client binaries. [Build from source](#build) or check [GitHub Releases](https://github.com/geekip/probex/releases) for published binaries.

| Program   | Role                                                               | Build targets                                                         |
| --------- | ------------------------------------------------------------------ | --------------------------------------------------------------------- |
| `probexd` | Server with an embedded Web UI, SQLite storage, and management CLI | Linux amd64                                                           |
| `probex`  | Agent running on the managed device                                | Linux amd64, arm64, and mipsle soft-float, macOS arm64, Windows amd64 |

### Server

Mark the Linux amd64 binary executable and start the server.

```sh
chmod +x ./probexd-linux-amd64
./probexd-linux-amd64
```

Open <http://127.0.0.1:17892> on the server. The server reads or creates `config.json` and its database beside the executable by default and generates a missing `password` at startup. The built-in **Probexd-Local** node (ID `0`) starts with the server, and its terminal and file operations use the server process account’s permissions.

For remote access, use a DNS name that resolves to the server and enable TLS for both browsers and native clients. To use a private CA, stop the local test instance first, then generate a certificate and restart the server with TLS. Replace `probex.example.com` with the actual server name.

```sh
./probexd-linux-amd64 create-tls --hosts probex.example.com,127.0.0.1
./probexd-linux-amd64 --listen 0.0.0.0:17892 \
  --tls-cert ./probexd.cert --tls-key ./probexd.key \
  --allow-registration=false
```

Trust the generated `probex.crt` in the browser, then open `https://probex.example.com:17892`. You can also pass an existing certificate chain and private key. The example accepts agents with an invitation key. To allow devices to request enrollment while requiring manual approval, use `--allow-registration=true --auto-approve=false`.

See the [server CLI reference](#server-cli) for startup, certificates, and management commands.

### Client

In the Web UI, select **Add node**, name the node `node1`, and copy its join key. On the device, select the binary for its platform and pass it the join key. The commands below use the Linux arm64 binary.

```sh
chmod +x ./probex-linux-arm64
./probex-linux-arm64 connect \
  --server tls://probex.example.com:17892 \
  --key 'px1_REPLACE_WITH_JOIN_KEY' \
  --state ./probex-state.json
```

On Windows, run `probex-windows-amd64.exe` with the same arguments. If both programs run on the same host with the default server settings, use `tcp://127.0.0.1:17892`.

The join key is single-use and expires after 24 hours by default. After the first connection, keep the state file and omit `--key` on subsequent starts. Use `--key-file` to read the key from a private file. When `probexd` serves TLS directly, the join key carries the public certificate data. Use `--ca` to specify a private CA explicitly when needed.

#### Client options

| Option            | Default                                                                       | Description                                                                                                                      |
| ----------------- | ----------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------- |
| `--server URL`    | Required                                                                      | Native endpoint, either `tcp://HOST:PORT` or `tls://HOST:PORT`. Always include the port, including 443.                          |
| `--key KEY`       | Unset                                                                         | Single-use invitation key. Use either `--key` or `--key-file`.                                                                   |
| `--key-file PATH` | Unset                                                                         | Read the invitation key from a file.                                                                                             |
| `--name NAME`     | From the invitation key or saved identity                                     | Supply a node name to request enrollment without an invitation key. If used with a key, the name must match the name in the key. |
| `--state PATH`    | `probex-state.json` in the current directory                                  | File used to store and reuse the agent identity.                                                                                 |
| `--ca PATH`       | Certificate data from the invitation key or saved identity, then system trust | Use a PEM CA certificate for TLS verification. An explicit file overrides saved or invitation certificate data.                  |
| `--rejoin`        | `false`                                                                       | Generate a new identity and replace the existing state when enrolling again.                                                     |

### Web management

Sign in at the HTTP or HTTPS address. Each browser tab reuses one same-origin WebSocket for node management, updates, terminals and file operations.

**Node overview.** Check connection status, operating system, architecture, and last report time. Search for a node or add a new one.

![Probex node overview with status cards and a device list](screenshot/home.png)

**Terminal workspace.** Select an online node to open a terminal. Open split panes as needed, and check device metrics and command history in the side panel.

![Probex terminal workspace with a shell session and node information](screenshot/terminal.png)

**File manager and editor.** Browse the node's files in the side panel, then double-click a file to preview or edit it. Opening or refreshing a directory reads all immediate entries in one request. Search, sorting, column settings and counts use the local list. Delete, move, copy on the same node, upload conflict checks and creation of missing directories each use a batch with per-item results.

Downloads up to and including 32 MiB arrive over WebSocket and are saved as a browser Blob. Larger downloads stream directly to the browser as an HTTP attachment.

![Probex file manager beside the multi-tab editor](screenshot/file.png)

## Server CLI

Run `./probexd-linux-amd64 --version` to print the version. Use `--help` for startup options or `COMMAND --help` for a command. Put options before positional arguments in `cp` and `forward`.

### Server startup configuration

```sh
./probexd-linux-amd64
./probexd-linux-amd64 --config ./config.json
./probexd-linux-amd64 listen 127.0.0.1:17892 --enable-web=false
```

The default configuration is `config.json` beside the executable. `--config PATH` selects another file. Explicit startup options override configuration values for the current run. `listen` accepts a positional address before its options. If both are supplied, `--listen` takes precedence.

| Configuration field | Default | Startup option | Purpose |
| --- | --- | --- | --- |
| `listen` | `127.0.0.1:17892` | `--listen HOST:PORT` | Shared management, Agent, and Web listener. |
| `db` | `probex.db` beside the executable | `--db PATH` | SQLite database. |
| `password` | Generated if missing | `--password PASSWORD` | Management password. |
| `tls-cert` | Unset | `--tls-cert PATH` | PEM certificate chain. |
| `tls-key` | Unset | `--tls-key PATH` | Matching private key. |
| `allow-registration` | `true` | `--allow-registration BOOL` | Accept Agent registration requests. Invitation keys can still be used when this is `false`. |
| `auto-approve` | `true` | `--auto-approve BOOL` | Approve new registration requests automatically. |
| `join-ttl` | `"24h"` | `--join-ttl DURATION` | Lifetime of new invitation keys. |
| `enable-agent` | `true` | `--enable-agent BOOL` | Start the built-in node `Probexd-Local`. |
| `enable-web` | `true` | `--enable-web BOOL` | Serve the Web UI, HTTP API, and WebSockets. Set to `false` for native TCP/TLS service only. |

Database and TLS paths in the configuration are relative to the configuration directory. Relative paths passed on the command line use the working directory. Configure the certificate chain and private key together.

### TLS certificate commands

| Command | Purpose |
| --- | --- |
| `create-tls` | Generate a server certificate chain, matching private key, and public CA certificate. |
| `create-ca` | Export the trust certificate from an existing server certificate chain and matching private key. For a CA-signed chain, include the root CA as the last certificate. A valid self-signed server certificate can also be exported. |

| Option | Default beside the executable | `create-tls` | `create-ca` |
| --- | --- | --- | --- |
| `--hosts LIST` | `localhost,127.0.0.1,::1` | Comma-separated DNS names and IP addresses for the server certificate. | |
| `--tls-cert PATH` | `probexd.cert` | Certificate chain output. | Certificate chain input. |
| `--tls-key PATH` | `probexd.key` | Private key output. | Matching private key input. |
| `--ca PATH` | `probex.crt` | Public CA output. | Trust certificate output. |

Choose a new output path when exporting from an existing chain.

```sh
./probexd-linux-amd64 create-ca --tls-cert ./probexd.cert --tls-key ./probexd.key --ca ./exported-ca.crt
```

### Management connection options

These options apply to node, command, copy, and forwarding operations.

| Option | Purpose |
| --- | --- |
| `--server URL` | Connect to `tcp://HOST:PORT` or `tls://HOST:PORT`. If omitted, use the listen address and TLS settings in the local configuration. |
| `--config PATH` | Select the local configuration file. The default is `config.json` beside the executable. Use the same path when the service starts with a custom configuration file. |
| `--password PASSWORD` | Supply the management password. If omitted, the CLI checks `PROBEX_PASSWORD`, then `password` in the configuration when using its endpoint or an explicit loopback endpoint. |
| `--ca PATH` | Supply a PEM trust certificate for TLS. If the endpoint is derived from the local configuration, the CLI defaults to its `tls-cert`. Explicit TLS endpoints use system trust by default. |

TLS certificates must cover the hostname or IP address used by the CLI. For example, a local CLI uses `127.0.0.1` with a configured listener on `0.0.0.0`. If the service uses a startup flag to override its address or protocol, pass the actual endpoint with `--server`.

```sh
./probexd-linux-amd64 list --server tls://probex.example.com:17892 --password "$password" --ca ./probex.crt
```

### Nodes and remote commands

| Command | Purpose |
| --- | --- |
| `list` | List nodes with their names, status, join time, and numeric IDs. |
| `add --name NAME` | Create an invited node and print its one-time join key. |
| `approve --client NODE` | Approve a pending registration request. |
| `reject --client NODE` | Reject a pending registration request. |
| `remove --client NODE` | Remove a node from the server. |
| `exec --client NODE --command COMMAND [--timeout SECONDS]` | Run a shell command on the selected node. |

`NODE` is a node name or numeric ID. Use `list` to look up IDs. With `allow-registration=true` and `auto-approve=false`, review new requests with `approve` or `reject`.

```sh
./probexd-linux-amd64 list
./probexd-linux-amd64 add --name node1
./probexd-linux-amd64 exec --client node1 --command 'uname -a' --timeout 30
./probexd-linux-amd64 approve --client node2
./probexd-linux-amd64 reject --client node3
./probexd-linux-amd64 remove --client node4
```

`exec` writes remote output to standard output and standard error as it arrives. It returns the remote exit code when available. `--timeout` uses seconds. Omit it or pass `0` to use the configured server timeout, which defaults to 60 seconds. An explicit positive timeout can range from 1 to 86400 seconds. Ctrl+C stops the CLI from waiting. A command that has already started can continue on the node. Check command history before running it again.

### File copying

Use `cp [-r] [-f] SOURCE... DESTINATION` to copy between the machine running the CLI and one online node. Remote paths have the form `NODE:PATH`. Prefix a local filename that contains `:` with `./`. Multiple sources require an existing destination directory.

- `-r` copies directories recursively, including empty directories.
- `-f` overwrites existing files without prompting. Interactive runs otherwise ask before overwriting. Non-interactive runs require `-f` to overwrite.

```sh
./probexd-linux-amd64 cp 'node1:/var/log/app.log' ./app.log
./probexd-linux-amd64 cp ./app.conf 'node1:/tmp/app.conf'
./probexd-linux-amd64 cp -r 'node1:/var/log/myapp' ./logs
```

### Port forwarding

| Command | Purpose |
| --- | --- |
| `forward [--protocol PROTOCOL] LISTEN TARGET [LISTEN TARGET ...]` | Create one or more rules. The protocol defaults to `tcp`. Use `udp` or `tcp+udp` for UDP or both transports. |
| `forward list [--client NODE]` | List rules and their IDs. Use `--client` to filter by node. |
| `forward remove ID [ID ...]` | Remove rules by forwarding ID. |

`LISTEN` is the server address in `HOST:PORT` form. `TARGET` is `NODE:HOST:PORT` or `NODE:PORT`. The shorter form uses `127.0.0.1` on the node. Each listener accepts connections independently of Web sign-in. Use a loopback listen address for services that only the server host needs to reach.

```sh
./probexd-linux-amd64 forward 127.0.0.1:8080 node1:8000
./probexd-linux-amd64 forward --protocol udp 127.0.0.1:5353 node1:127.0.0.1:53
./probexd-linux-amd64 forward list --client node1
./probexd-linux-amd64 forward remove 1 2
```

## FAQ

### Do agents need a public IP or an open port?

Each agent initiates an outbound connection to `probexd`. Make the server's address reachable from the managed devices. The default loopback listener is for local use. Point the agent and CLI at a reachable native TCP endpoint. Keep the browser URL as HTTP or HTTPS.

### How do browsers and native clients share one port?

The Web UI and native protocol share `--listen` (default `127.0.0.1:17892`). With a TLS certificate and key, the listener accepts HTTPS and WSS and routes native connections using the ALPN identifier `probex/1`. Without TLS, it identifies the native protocol by its binary prefix and serves HTTP and WS on the same port. Use plaintext on loopback or a trusted network. Published forwarding rules keep their own TCP or UDP ports.

An existing HTTP reverse proxy can continue to serve the Web UI, WebSocket upgrades and streaming attachments. Give agents and the management CLI a direct TCP route or a separate TCP proxy endpoint. To share one public TLS port, use TCP passthrough to the Probex TLS listener or route the `probex/1` ALPN connection to it before terminating browser TLS.

### How do I set up Web sign-in security?

Open **Settings → Security** over HTTPS or a localhost address. To change the management password, enter the current password and confirm the new one. If the server starts with `--password`, change the password in the startup argument.

If a reverse proxy terminates TLS, have it overwrite `X-Forwarded-Proto` with `https` and connect to `probexd` over loopback. `probexd` trusts this header only from a loopback connection.

To enable two-step verification, scan the QR code with a TOTP authenticator and enter your current password and the six-digit code. New Web sign-ins require both the password and a fresh code. Turning off two-step verification also requires both. Password and verification changes end other Web sessions. The native management CLI continues to authenticate with the management password.

If you lose the authenticator, stop `probexd`, remove the top-level `twoFactor` entry from its owner-only `config.json`, then restart and bind a new authenticator.

### How do I use the management CLI?

Use the [server CLI reference](#server-cli) to select the connection options and command.

### Where does forwarded traffic enter?

Connect to the server listen address. The Agent connects to the target address on behalf of the incoming connection. See [port forwarding](#port-forwarding) for the command syntax.

### Which shells and file types are supported?

Interactive sessions prefer Zsh, then Bash, then `/bin/sh` on macOS. Linux prefers Bash, then `/bin/sh`. Windows prefers PowerShell 7, then Windows PowerShell, then CMD. One-off commands use `/bin/sh -c` on Unix and CMD on Windows.

The editor progressively displays text as it arrives. Once loading finishes, text up to 2 MiB can be edited and saved with its encoding and line endings. UTF-8 and GBK are supported. A version check detects changes made to the file since it was opened. Text above 2 MiB and up to 10 MiB opens read-only. Larger text and unsupported files offer a download. Image, audio, and video previews depend on browser support. PDF preview is built in.

### How do shortcuts and Save As work?

Open **Settings → Shortcuts** to view, assign, unbind or reset keyboard shortcuts. Commands apply to the focused editor, terminal or file list. The configuration can start as `{}`. The server saves the management password and only settings that differ from the defaults. The **View → Theme** menu in the editor and the terminal context menu update the same settings. The terminal context menu also opens search for the current pane.

Copying into a folder that already contains an item of the same name keeps both items, for example `test.txt` and `test_1.txt`. **File → Save as** shows the node, destination folder and suggested file name. It creates a new file from the editor buffer and opens that file in the current tab.

### What happens during a network outage or upgrade?

Agents reconnect after temporary network interruptions. Interrupted terminal sessions and forwarded connections need to be opened again. A one-off command with an unknown result is never automatically rerun.

To upgrade from v0.2.0 or v0.2.1:

1. Stop the agents and server. Keep the old binaries and configurations. Back up the database, management password, TLS files and each agent’s state file.
2. Switch the server with its embedded Web UI, every management CLI and all agents to v0.3.0. Change each CLI and agent endpoint to `tls://HOST:PORT` or `tcp://HOST:PORT`. Keep the browser URL, database and agent state paths. Start the server, start the agents and reload the Web UI. The old WebSocket agent endpoint and HTTP management API have been removed.
3. Check the existing node IDs, command history and forwarding rules. Restart the server and verify that the agents reconnect and a restored forwarding rule passes traffic.
4. To roll back, stop v0.3.0, save a separate copy of its data, restore the pre-upgrade snapshot, and restart the matching old server, agents and CLI with their original endpoints. Reload the Web UI. The restored snapshot contains the history recorded before the upgrade.

Both upgrade paths have been tested with persistent agent identities, command records and active forwarding rules. Each old version also successfully opened an isolated copy of the upgraded database and read commands recorded by v0.3.0.

## Developers

### Architecture

```mermaid
flowchart LR
    Browser["Web browser"] -->|"HTTP(S) and WS(S)"| Server["probexd server"]
    CLI["Management CLI"] -->|"Native TCP or TLS"| Server
    Agent["probex agent"] -->|"Outbound native TCP or TLS"| Server
    Agent -->|TCP or UDP| Target["Private service"]
```

The agent reports host information over a persistent native control connection. The server manages enrollment, authenticates operators, and stores node metadata, command history, and forwarding rules in SQLite. Terminal, file, and forwarding streams use independently authenticated native data connections. The agent starts the system shell through PTY on Unix or ConPTY on Windows. Commands and file operations run with the agent account's permissions.

The server and agent are written in Go. The Web UI uses Svelte, TypeScript, xterm.js, and CodeMirror. The production assets are embedded in `probexd`, so the deployed server can serve the Web UI from a single executable.

### Development

Install frontend dependencies and start the mock workspace to develop without a live backend.

```sh
npm --prefix web ci
npm --prefix web run dev:mock
```

Open the address printed by Vite and sign in with `mock`. For real-backend development, run `npm --prefix web run dev` and start a built `probexd` on `127.0.0.1:17891`, the development proxy target. [Web source layout](web/README.md) · [Mock scenarios](web/mock/README.md)

### Build

Build on Linux with Bash, Go 1.26.11, and Node.js 24.21.0, the toolchain versions used by the release workflow.

```sh
npm --prefix web ci
bash scripts/build.sh
go test ./...
```

The script checks frontend formatting and types, builds `web/dist/`, embeds the assets in the server, and writes the server and five client binaries to `dist/` with `SHA256SUMS`. Once `web/dist/` exists, run `bash scripts/build-go.sh` to rebuild the binaries with the existing Web assets. [Third-party notices](THIRD_PARTY_NOTICES)
