# Probex · Simple, efficient host management

English | [简体中文](README.zh-CN.md)

Manage devices wherever they are, as long as they can reach the Probex server. Without SSH, you can view device metrics, open a terminal, run commands, manage and edit files, and forward TCP or UDP traffic to private services. Probex is designed for remote operations and for reaching services behind NAT.

## Features

- **Authenticated access.** The Web UI and management CLI use a management password. The browser receives a session cookie at sign-in. Each remote agent has its own identity. With TLS enabled, browsers use HTTPS and Agents use WSS or native TLS according to the selected transport. Keep the management password and Agent configuration files private.
- **Outbound agent connection.** Run a lightweight agent on each remote device. The device needs a route to the server and requires no inbound management port or SSH service.
- **File management and editing.** Browse, upload, and download files, preview media and PDFs, and edit text in a multi-tab editor. Files that cannot be previewed open in an editor tab with a download button.
- **Interactive terminals and one-off commands.** Open persistent, split terminals with Unix shells or PowerShell on Windows. Run one-off commands from the CLI and view their output and exit status in the Web UI.
- **TCP and UDP forwarding.** Listen on the server and forward traffic to a service on the agent host or to a private address the agent can reach.
- **Web and CLI management.** Use the browser for daily operations and the CLI for node management, commands, file transfers, and forwarding.

## Quick start

Choose a binary for each machine’s operating system and architecture. This guide uses `probex-server` and `probex-agent` as short names. When running a downloaded file directly, use its full name, for example `./probex-server-linux-amd64 -h`. [GitHub Releases](https://github.com/geekip/probex/releases/latest) · [Build from source](#build)

| Program | Role | Build targets |
| --- | --- | --- |
| `probex-server` | Server with an embedded Web UI, SQLite storage, and management CLI | Linux amd64 |
| `probex-agent` | Agent running on the managed device | Linux amd64, arm64, and mipsle soft-float, macOS arm64, Windows amd64 |

### Server

For a first local run on Linux amd64, create a file named `config.json` containing `{}` beside the executable. Then run the following commands in that directory.

```sh
chmod 600 config.json
chmod +x ./probex-server-linux-amd64
./probex-server-linux-amd64
```

Open <http://127.0.0.1:17892> and sign in with `security.password` from the configuration. The server generates and saves this password when it is missing. The built-in **Probexd-Local** node (ID `0`) starts with the server and uses the server process account’s permissions.

The Web overview is at `/` and sign-in is at `/login`. Opening a node changes the address to `/node/{id}`. Bookmark or reload this address to open the same node tab.

For remote TLS access, set the following fields in the server configuration, restart the service and open `https://probex.example.com:17892`. Use a certificate chain issued for your server name and supply its matching private key.

```json
{
  "listen": "0.0.0.0:17892",
  "tls": { "enable": true, "cert": "certs/fullchain.pem", "key": "certs/privkey.pem" }
}
```

### Agent

**Connect with a node token.** This works with the default server configuration. In the Web UI, select **Add node**, enter a name and copy the long-term node token. With the default loopback listener, you can also open a second terminal on the server and run `./probex-server-linux-amd64 add --name node1`.

Create `config.json` beside the Agent executable on the managed device. Enter a reachable server address and the token you just copied. The Agent must first connect within 24 hours by default. After that it uses the same token for every connection. Regenerating a token before the node first connects invalidates the previous one. If upgrading with an unused `pxi_` invitation, regenerate the token for that pending node. Enrolled nodes keep using their saved tokens.

```json
{
  "server": "wss://probex.example.com:17892",
  "verify_tls": true,
  "token": "PASTE_NODE_TOKEN_HERE"
}
```

```sh
chmod 600 config.json
chmod +x ./probex-agent-linux-arm64
./probex-agent-linux-arm64
```

On macOS arm64 use `probex-agent-darwin-arm64`. On Windows amd64 use `probex-agent-windows-amd64.exe`. Both programs require an existing JSON configuration. Use separate paths if both run in one directory, for example `probex-agent --config ./agent.json` and `probex-server --config ./server.json`.

**Self-registration.** Add the following settings to the server’s `config.json` and restart it.

```json
{
  "agent": { "enable_registration": true, "auto_approve": false }
}
```

On the managed device, set the server address in the Agent configuration.

```json
{ "server": "wss://probex.example.com:17892" }
```

Start the Agent, then approve its request in the Web UI, or run `probex-server list` on the server to find the pending node ID and pass it to `probex-server approve --client ID`.

| Agent field | Default | Purpose |
| --- | --- | --- |
| `server` | Required | Endpoint for the server’s selected transport. Use `ws://` or `wss://` by default, with path `/ws/agent` and port 80 or 443. An explicit path selects a reverse proxy route. With `agent.enable_tcp` enabled, use `tcp://host:port` or `tls://host:port`. |
| `verify_tls` | `false` | `wss://` and `tls://` encrypt traffic. Set to `true` to verify the server's certificate chain and hostname or IP. With verification off, an impersonator can receive the node token. |
| `ca_file` | Empty | Used when `verify_tls` is `true`. Leave empty for the system trust store, or specify a PEM file to use its CA certificates as the trust roots. Relative paths resolve from the Agent configuration directory. |
| `token` | Empty | Enter the long-term node token issued by the administrator, or leave it empty to request registration. |
| `registration_id` | Empty | Optional private proof for self-registration. To resume a pending request across Agent restarts, supply a randomly generated 64-digit hexadecimal value unique to that device. |
| `auto_update` | `true` | Accept signed Agent updates from the server. |
| `enable_terminal` | `true` | Allow interactive terminals. When disabled, the Web terminal area displays “Terminal disabled”. |
| `enable_command` | `true` | Allow one-off commands such as `probex-server exec`, independently of the interactive terminal. |
| `enable_file_manager` | `true` | Allow Web file management and CLI file copying. Disabling it hides the node’s file manager tab. |
| `enable_forward` | `true` | Allow TCP and UDP forwarding through the node. Disabling it hides the port forwarding tab. |

The server stores each node’s ID and display name. Nodes created in the Web UI or CLI use the name chosen by the administrator. Self-registered nodes are named `node-<ID>`, with a numeric suffix if that name is taken. Administrators can rename nodes in the Web UI. The Agent reports its hostname as device information.

Restart the Agent after changing its permissions. The Web UI updates the node workspace when the Agent reconnects.

While awaiting approval, a running Agent can reconnect to the same request. If you omit `registration_id`, the Agent keeps the proof in memory and starts a new request when the process restarts.

The Agent writes to its configuration only after self-registration succeeds. It saves the issued `token` and preserves all user-configured fields, including a supplied `registration_id`. This write requires access to the configuration directory. Omitted options use their defaults at runtime. Check the connected version in the Web node details or the `AGENT_VERSION` column of `probex-server list`.

Each node token supports one online Agent at a time. If another Agent starts with the same token while the node is online, the server keeps the existing connection and the new Agent prints an error and exits. To move a node, stop the original Agent and wait for the server to show it as offline before starting the replacement.

### Web management

Sign in at the HTTP or HTTPS address. Each browser tab reuses one same-origin WebSocket for node management, updates, terminals and file operations.

**Node overview.** Open node information to see the reported Agent version, connection status, operating system, architecture, and last report time. Search for a node or add a new one.

![Probex node overview with status cards and a device list](screenshot/home.png)

**Terminal workspace.** Select an online node to open a terminal. Open split panes as needed, and check device metrics and command history in the side panel. An open terminal keeps its shell while idle and when you switch nodes. When a shell exits or its connection drops, the tab icon and name use the theme’s error color. If the node is online, press any key in the disconnected terminal to open a new shell.

![Probex terminal workspace with a shell session and node information](screenshot/terminal.png)

**File manager and editor.** Browse the node's files in the side panel, then double-click a file to preview or edit it. Opening or refreshing a directory reads all immediate entries in one request. Search, sorting, column settings and counts use the local list. Delete, move, copy on the same node, upload conflict checks and creation of missing directories each use a batch with per-item results.

Select files or folders on node A and choose Copy. Switch to node B in the same browser tab, open the destination directory and choose Paste. Both nodes must be online with file management enabled. The server streams the contents, including nested files and empty folders. On a name conflict it keeps both copies, for example `note.txt` and `note_1.txt`. Copying folders between nodes requires a destination Agent with directory transfer support. Cut moves entries within one node.

To paste from your computer, copy files or folders in your desktop file manager, focus the destination file list and press Ctrl+V (Command+V on macOS). You can also choose Paste from computer in the destination folder’s context menu and follow the keyboard prompt. If the browser cannot read folders from the clipboard, drag the folder into the list or choose Upload folder.

In File transfers, hover over or focus a filename to see its name, transfer type, source and destination. A cross-node paste appears as an upload with both endpoints shown as `node:path`. A local upload shows the filename or relative path within the selected folder. A download shows the filename handed to the browser for saving.

Downloads up to and including 32 MiB arrive over WebSocket and are saved as a browser Blob. Larger downloads stream directly to the browser as an HTTP attachment.

![Probex file manager beside the multi-tab editor](screenshot/file.png)

## Server CLI

Both programs support `-h` / `--help` and `-v` / `--version` without a configuration file. Run `probex-agent -h` or `probex-server -h` to list that program’s commands and startup options. Each command has its own help, for example `probex-server exec -h` or `probex-server forward list -h`. Put options before positional arguments in `cp` and `forward`.

### Server startup configuration

Run `probex-server` to load `config.json` beside the executable, or `probex-server --config FILE` to select an existing file. An explicit relative configuration path is resolved from the working directory. Within the JSON file, relative database, certificate and key paths are resolved from the configuration directory.

| Configuration field | Default | Purpose |
| --- | --- | --- |
| `listen` | `127.0.0.1:17892` | Shared Agent, management CLI and Web listener. |
| `db_file` | `probex.db` beside the executable | SQLite database. |
| `tls.enable` | `false` | Enable TLS on the shared listener. |
| `tls.cert`, `tls.key` | Empty | PEM certificate chain and private key. Both are required when TLS is enabled. |
| `auto_update.enable` | `true` | Update the server and participating remote Agents. |
| `auto_update.release_type` | `"github"` | Update source. Choose `github`, `url`, or `local`. |
| `auto_update.release_uri` | `"geekip/probex"` | GitHub repository in `owner/repo` form, an HTTP(S) directory for a mirror, or a filesystem directory for offline updates. |
| `auto_update.github_proxies` | See below | GitHub-only fallback prefixes, tried in order after a direct request. Set `[]` to use the origin only. |
| `auto_update.check_interval` | `"6h"` | Interval at which the server refreshes the release manifest and checks its own version. |
| `internal_agent.enable` | `true` | Run the built-in server node (ID `0`). |
| `internal_agent.enable_terminal` | `true` | Allow interactive terminals on the built-in node. |
| `internal_agent.enable_command` | `true` | Allow one-off commands on the built-in node. |
| `internal_agent.enable_forward` | `true` | Allow TCP and UDP forwarding through the built-in node. |
| `internal_agent.enable_file_manager` | `true` | Allow Web and CLI file access on the built-in node. |
| `server.enable_web` | `true` | Serve the Web UI, browser API and management WebSockets. Disabling it leaves the selected Agent transport and the management CLI available. |
| `server.command_timeout` | `60` | Default timeout for one-off commands, in seconds. |
| `server.command_history_days` | `0` | Command history retention in days. Zero keeps all history. |
| `server.session_hours` | `12` | Lifetime of a new Web session in hours. |
| `server.trusted_proxies` | Omitted | Additional proxy IPs or CIDR ranges trusted to report HTTPS via `X-Forwarded-Proto`. The default loopback listener recognizes local addresses in its network namespace. Restart the server after changing this list. |
| `agent.enable_tcp` | `false` | Select the remote Agent transport. The default accepts WebSocket. Set to `true` for native TCP. Both modes support TLS. Restart the server to apply changes. |
| `agent.enable_registration` | `false` | Accept registration requests from Agents with an empty token. |
| `agent.auto_approve` | `false` | Automatically approve new registration requests. |
| `agent.join_ttl` | `"24h"` | Time allowed for the first Agent connection after the administrator creates or regenerates a node token. |
| `agent.report_interval` | `30` | Dynamic metric reporting interval in seconds, from 5 to 3600. |
| `security.password` | Generated if missing | Web and CLI management password. |
| `security.2fa_secret`, `security.2fa_last_step` | Empty, `0` | Web two-factor secret and last accepted TOTP time step, maintained by the server. |
| `browser` | `{}` | Browser preference overrides, including editor, terminal, file manager and shortcut settings. |
| `browser.title` | `"Probex"` | Browser tab title and name shown on the sign-in page, overview and node sidebar. Only custom titles are stored. |

Dots in the table denote nested JSON objects. This example names the Web UI “Operations”, disables one-off commands on the built-in node, sets the Web editor font size to 14 and binds terminal search to F8.

```json
{
  "internal_agent": { "enable_command": false },
  "browser": {
    "title": "Operations",
    "editor": { "font_size": 14 },
    "shortcuts": { "search_terminal": "F8" }
  }
}
```

Restart the server to apply `internal_agent` changes. To change the title while the server is running, open **Settings → Page → Page title** and save. Changes take effect immediately. The server writes only credentials and values that differ from the built-in defaults. Saving an empty title or `Probex` therefore removes `browser.title` from the file. Multiword configuration keys and shortcut names use `snake_case`. [Web settings defaults](web/assets/settings-defaults.json) · [Shortcut names and default bindings](web/assets/shortcut-defaults.json)

#### Automatic updates

With automatic updates enabled, the server refreshes the release manifest and checks its own version at startup and every `auto_update.check_interval`. In GitHub mode it finds the `release.json` attachment through `https://api.github.com/repos/{owner}/{repo}/releases/latest`. The manifest records `server.version` and `agent.version` separately. Each component accepts a newer stable version for its platform. If both have an update, the server goes first.

When an Agent connects or reconnects, it sends its version, platform and update settings. The server compares these with its cached manifest. On the first successful manifest check and whenever `agent.version` changes, the server also checks connected Agents. It pushes the signed binary to Agents with automatic updates enabled, an older version and a matching platform. Periodic reports refresh node information. The Web UI and CLI show the version from the most recent connection. Run `probex-agent update` to check immediately.

Automatic Agent updates wait for running commands, open terminals, file saves, uploads, downloads and active forwarding sessions to finish. A chunked upload stays active between writes until it is committed, canceled or its file session closes. An HTTP download in progress remains protected while paused. An open terminal stays active even with no keyboard input. A forwarding listener alone allows updates. UDP releases its data connection after the last visitor has been idle for 60 seconds. The server checks for the same activity before installing its own update.

Install the first build with the publisher’s embedded verification key through your existing installation method. Both ends verify the Ed25519 signature and SHA-256 before installing. An update needs write access to the executable directory. If a container or package manager owns the binary, set `auto_update.enable` to `false` on the server or `auto_update` to `false` on the Agent and update it through that deployment method. Give Agents on the same host separate executable files if they must stay on different versions.

```json
{
  "auto_update": {
    "enable": true,
    "release_type": "github",
    "release_uri": "geekip/probex",
    "check_interval": "6h"
  }
}
```

For a manual update, run the command for the component on its host. Both commands read `config.json` beside the executable by default, or accept `--config FILE`.

```sh
./probex-server-linux-amd64 update --config ./server.json
./probex-agent-linux-amd64 update --config ./agent.json
```

`probex-server update` reads the server binary from the configured release source. A registered Agent uses its saved node token to get its platform binary from the server. Manual updates also work when background updates are disabled. An equal or newer installed version is kept. Each command verifies the signature and digest, installs an available upgrade, and exits. Restart an existing service using its normal deployment method to load the new binary.

The default GitHub proxy prefixes, in order, are `https://gh-proxy.org`, `https://ghfast.top`, `https://githubproxy.cc`, and `https://github.akams.cn`. Latest Release discovery, manifest lookup, and each binary download try the origin first.

For an HTTP mirror, set `release_type` to `url` and `release_uri` to the directory serving `release.json`, such as `https://updates.example.com/build/`.

In `github` and `url` modes, the server refreshes the release metadata on every check and downloads binaries only as needed. For each release source, component and platform, it keeps one verified binary in `probex-releases-<UID>/` under the server’s system temporary directory. Automatic and manual updates reuse that file when its SHA-256 matches the signed digest, including after a restart under the same account and temporary directory. A successful download replaces the previous file. An interrupted or invalid download leaves it intact. If the system clears the cache, the server downloads the binary again when needed.

For offline updates, set `release_type` to `local` and `release_uri` to any directory the server can read. Use an absolute path such as `/srv/probex/releases/` or a path relative to the server configuration file, such as `./build/`. The server reads `release.json` and its binaries directly from that directory. To build an offline bundle from GitHub attachments, set each asset’s `url` to its path relative to the bundle directory and keep the original binary, digest, and signature. You can also serve this bundle over HTTP.

The installer keeps the prior executable beside the new one as `.<filename>.old` and runs the new binary with `--version` before handing over. A failed probe restores the previous executable. On Linux and macOS, the running process executes the new binary with the same PID, working directory and environment. The Agent restarts with the same configuration path and node token. On Windows, a foreground Agent starts a successor and exits. For an existing Windows service wrapper, set `PROBEX_UPDATE_SUPERVISED=1`, configure it to restart on exit code `75`, and point its service command at the same configuration file. Confirm recovery by checking the server’s listening address and the Agent’s original node ID and version. A crash after a successful launch requires operator recovery.

### Migrating an existing installation

If an existing configuration contains `auto_update.release_url`, remove that field before starting this version. For the official source, set `release_type` to `github` and `release_uri` to `geekip/probex`. For a mirror, serve the manifest as `release.json` and set `release_uri` to its directory.

1. Back up the server database, both configuration files and TLS material. Replace the service executables with the appropriate `probex-server-<os>-<arch>` and `probex-agent-<os>-<arch>` builds. Update service definitions to start each executable with its own `--config FILE`.
2. Set `db_file`, `security` and `internal_agent` using the table above. Rename old keys before startup. For example, move `server.enable_agent` to `internal_agent.enable`, change `browser.editor.fontSize` to `browser.editor.font_size` and `browser.shortcuts.saveAs` to `browser.shortcuts.save_as`. Both programs reject unknown configuration fields at startup.
3. Reuse an existing certificate chain and key by configuring `tls.enable`, `tls.cert` and `tls.key`. Certificate issuance and renewal are managed externally. To verify the server, set `"verify_tls": true` in the Agent configuration. For a private CA, also set `"ca_file": "certs/root.pem"` or install the root in the Agent operating system’s trust store.
4. Choose the remote Agent transport. To continue using native TCP or TLS, set `"agent": {"enable_tcp": true}` on the server and keep the Agent’s `tcp://` or `tls://` address. To switch to the default WebSocket transport, coordinate the server and Agent upgrades, change the Agent address to `ws://` or `wss://`, and keep the issued node `token`. The server accepts one Agent transport at a time. After startup, use `probex-server list` to confirm the original node is online.

For direct connections, choose the matching Agent URL below. When Nginx terminates TLS, use the public proxy scheme on the Agent. For example, `wss://probex.example.com` can proxy to a loopback server with `tls.enable` set to `false`.

| Server `agent.enable_tcp` | Server `tls.enable` | Example Agent `server` |
| --- | --- | --- |
| `false` (default) | `false` | `ws://10.0.0.2:17892` |
| `false` | `true` | `wss://probex.example.com:17892` |
| `true` | `false` | `tcp://10.0.0.2:17892` |
| `true` | `true` | `tls://probex.example.com:17892` |

### Management connection options

These options apply to node, command, copy, and forwarding operations.

| Option | Purpose |
| --- | --- |
| `--server URL` | Connect to `tcp://HOST:PORT` or `tls://HOST:PORT`. If omitted, use the listen address and TLS settings in the local configuration. |
| `--config PATH` | Select the local configuration file. The default is `config.json` beside the executable. Use the same path when the service starts with a custom configuration file. |
| `--password PASSWORD` | Supply the management password. If omitted, the CLI checks `PROBEX_PASSWORD`, then `security.password` in the configuration when using its endpoint or an explicit loopback endpoint. |
| `--ca PATH` | Supply a PEM trust certificate for TLS. If the endpoint is derived from the local configuration, the CLI defaults to its `tls.cert`. Explicit TLS endpoints use system trust by default. |

For a local server started with `--config ./server.json`, use `probex-server list --config ./server.json`. When `listen` is `0.0.0.0:17892`, the CLI derives the address `127.0.0.1:17892`. If the TLS certificate covers only the public DNS name, pass that name with `--server` and set `PROBEX_PASSWORD` to the management password in the CLI environment. For a private CA, also pass `--ca PATH` with its root certificate.

```sh
./probex-server-linux-amd64 list --server tls://probex.example.com:17892
```

### Nodes and remote commands

| Command | Purpose |
| --- | --- |
| `list` | List names, status, join times, numeric IDs, and the Agent version from the most recent connection. The version remains visible after disconnect. |
| `add --name NAME` | Create a node and print only its long-term node token. |
| `approve --client NODE` | Approve a pending registration request. |
| `reject --client NODE` | Reject a pending registration request. |
| `remove --client NODE` | Remove a node from the server. |
| `exec --client NODE --command COMMAND [--timeout SECONDS]` | Run a shell command on the selected node. |

`NODE` is a node name or numeric ID. Use `list` to look up IDs. With `agent.enable_registration` enabled and `agent.auto_approve` disabled, review new requests with `approve` or `reject`.

```sh
./probex-server-linux-amd64 list
./probex-server-linux-amd64 add --name node1
./probex-server-linux-amd64 exec --client node1 --command 'uname -a' --timeout 30
./probex-server-linux-amd64 approve --client node2
./probex-server-linux-amd64 reject --client node3
./probex-server-linux-amd64 remove --client node4
```

`exec` writes remote output to standard output and standard error as it arrives. It returns the remote exit code when available. `--timeout` uses seconds. Omit it or pass `0` to use the configured server timeout, which defaults to 60 seconds. An explicit positive timeout can range from 1 to 86400 seconds. Ctrl+C stops the CLI from waiting. A command that has already started can continue on the node. Check command history before running it again.

### File copying

Use `cp [-r] [-f] SOURCE... DESTINATION` to copy between the CLI host and a node or between two different online nodes. Address node paths as `NAME:PATH` or `ID:PATH`. Both nodes must have file management enabled. The server streams the contents between them. Update the destination Agent before copying directories, including when merging into an existing directory. Prefix a local filename that contains `:` with `./`. Multiple sources require an existing destination directory.

- `-r` copies directories recursively, including empty directories.
- `-f` overwrites existing files without prompting. Interactive runs otherwise ask before overwriting. Non-interactive runs require `-f` to overwrite. When merging directories across nodes, the destination needs temporary space for the files being replaced until the source files have been read.

```sh
./probex-server-linux-amd64 cp 'node1:/var/log/app.log' ./app.log
./probex-server-linux-amd64 cp ./app.conf 'node1:/tmp/app.conf'
./probex-server-linux-amd64 cp -r 'node1:/var/log/myapp' ./logs
./probex-server-linux-amd64 cp 'node1:/var/log/app.log' 'node2:/backup/app.log'
./probex-server-linux-amd64 cp -r 'node1:/data/reports' 'node2:/backup/'
```

### Port forwarding

| Command | Purpose |
| --- | --- |
| `forward [--protocol PROTOCOL] LISTEN TARGET [LISTEN TARGET ...]` | Create one or more rules. The protocol defaults to `tcp`. Use `udp` or `tcp+udp` for UDP or both transports. |
| `forward list [--client NODE]` | List rules and their IDs. Use `--client` to filter by node. |
| `forward remove ID [ID ...]` | Remove rules by forwarding ID. |

`LISTEN` is the server address in `HOST:PORT` form. `TARGET` is `NODE:HOST:PORT` or `NODE:PORT`. The shorter form uses `127.0.0.1` on the node. Each listener accepts connections independently of Web sign-in. Use a loopback listen address for services that only the server host needs to reach.

```sh
./probex-server-linux-amd64 forward 127.0.0.1:8080 node1:8000
./probex-server-linux-amd64 forward --protocol udp 127.0.0.1:5353 node1:127.0.0.1:53
./probex-server-linux-amd64 forward list --client node1
./probex-server-linux-amd64 forward remove 1 2
```

## FAQ

### Do agents need a public IP or an open port?

Each Agent makes an outbound connection to its configured endpoint. The server listens on `127.0.0.1:17892` by default. A reverse proxy on the server host can expose it to managed devices. Published forwarding rules still listen on their own TCP or UDP ports.

### How do Agents and browsers share an HTTPS port on Nginx?

Use a single `location /` in the Nginx HTTPS site to forward the Web UI, sign-in API, management WebSocket and Agent endpoint at `/ws/agent`. When Nginx and Probex share a network namespace, use the default listener at `127.0.0.1:17892`.

```nginx
location / {
    proxy_pass http://127.0.0.1:17892;
    proxy_http_version 1.1;
    proxy_set_header Host $http_host;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_read_timeout 1h;
}
```

To expose only the Agent endpoint, change `location /` to `location = /ws/agent`. Native-mode Agents and the management CLI need a direct TCP route or a layer 4 proxy. If Nginx terminates native TLS, its `stream` listener must negotiate ALPN `probex/1`. [Nginx WebSocket proxy documentation](https://nginx.org/en/docs/http/websocket.html)

### Which certificate does the Agent verify behind Nginx?

With `verify_tls` enabled, the Agent verifies the Nginx certificate when Nginx terminates WSS. A direct connection or TCP passthrough verifies the certificate presented by `probex-server`. Omit `ca_file` for a CA trusted by the Agent OS, or point it at a private CA root on the Agent device. To verify `wss://10.0.0.2:17892`, the certificate needs an IP SAN for `10.0.0.2`. If it covers only a DNS name, resolve that name to the internal IP and use it in `server`.

### How do I set up Web sign-in security?

Open **Settings → Security** over HTTPS or a localhost address. To change the management password, enter the current password and confirm the new one. The server saves the new value to `security.password`.

When a proxy terminates TLS, preserve the public `Host` and overwrite `X-Forwarded-Proto` with the external protocol. Probex accepts a single `https` value from a trusted TCP peer for browser origin checks, secure session cookies and two-step sign-in.

When bound to loopback, Probex reads the interface addresses in its network namespace at startup. This lets Probex recognize a local connection even if NAT changes its source to a local interface IP. You can keep the same proxy configuration when moving to another server.

If the proxy connects from another host or across a container bridge, or if Probex listens on a non-loopback address such as `0.0.0.0`, add the proxy's non-loopback IP as seen by Probex (or its CIDR range) to `server.trusted_proxies` and restart Probex. Restrict access to the backend listener to trusted proxies.

To enable two-step verification, scan the QR code with a TOTP authenticator and enter your current password and the six-digit code. New Web sign-ins require both the password and a fresh code. Turning off two-step verification also requires both. Password and verification changes end other Web sessions. The native management CLI continues to authenticate with the management password.

If you lose the authenticator, stop `probex-server`, remove `security.2fa_secret` and `security.2fa_last_step` from its owner-only `config.json`, then restart and bind a new authenticator.

### How do I use the management CLI?

Use the [server CLI reference](#server-cli) to select the connection options and command.

### Where does forwarded traffic enter?

Connect to the server listen address. The Agent connects to the target address on behalf of the incoming connection. See [port forwarding](#port-forwarding) for the command syntax.

### Which shells and file types are supported?

Interactive sessions prefer Zsh, then Bash, then `/bin/sh` on macOS. Linux prefers Bash, then `/bin/sh`. Windows prefers PowerShell 7, then Windows PowerShell, then CMD. One-off commands use `/bin/sh -c` on Unix and CMD on Windows.

The editor progressively displays text as it arrives. Once loading finishes, text up to 2 MiB can be edited and saved with its encoding and line endings. UTF-8 and GBK are supported. A version check detects changes made to the file since it was opened. Text above 2 MiB and up to 10 MiB opens read-only. Larger text and unsupported files offer a download. Image, audio, and video previews depend on browser support. PDF preview is built in.

### How do shortcuts and Save As work?

Open **Settings → Shortcuts** to view, assign, unbind or reset keyboard shortcuts. Commands apply to the focused editor, terminal or file list. The server saves browser overrides under `browser` in its configuration. The **View → Theme** menu in the editor and the terminal context menu update the same settings. The terminal context menu also opens search for the current pane.

Copying into a folder that already contains an item of the same name keeps both items, for example `test.txt` and `test_1.txt`. **File → Save as** shows the node, destination folder and suggested file name. It creates a new file from the editor buffer and opens that file in the current tab.

### What happens during a network outage or upgrade?

Agents reconnect after temporary network interruptions. Interrupted terminal sessions and forwarded connections need to be opened again. A one-off command with an unknown result is never automatically rerun.

For existing deployments, follow the [installation upgrade steps](#migrating-an-existing-installation).

## Developers

### Architecture

```mermaid
flowchart LR
    Browser["Web browser"] -->|"HTTP(S) and WS(S)"| Server["probex-server"]
    CLI["Management CLI"] -->|"Native TCP or TLS"| Server
    Agent["probex-agent"] -->|"WS/WSS or native TCP/TLS"| Server
    Agent -->|TCP or UDP| Target["Private service"]
```

At startup, the Agent collects its hostname, operating system, kernel, architecture, CPU model and CPU count. Registration and reconnections reuse this inventory until the Agent restarts. Every `agent.report_interval` it samples CPU usage, uptime, memory, root filesystem capacity and free space, and network byte counters. Memory and disk resizing appear in the next successful sample. The built-in Agent follows the same rules. The server combines the inventory and the latest readings for the Web UI and CLI. The last snapshot remains available when the node is offline.

The agent reports host information over a persistent control connection on the selected transport. The server manages enrollment, authenticates operators, and stores node metadata, command history, and forwarding rules in SQLite. Terminal, file, and forwarding streams use independently authenticated data connections opened on demand over the same transport. The agent starts the system shell through PTY on Unix or ConPTY on Windows. Commands and file operations run with the agent account's permissions.

The server and agent are written in Go. The Web UI uses Svelte, TypeScript, xterm.js, and CodeMirror. The production assets are embedded in `probex-server`, so the deployed server can serve the Web UI from a single executable.

### Development

Install frontend dependencies and start the mock workspace to develop without a live backend.

```sh
npm --prefix web ci
npm --prefix web run dev:mock
```

Open the address printed by Vite and sign in with `mock`. For real-backend development, run `npm --prefix web run dev` and start a built `probex-server` on `127.0.0.1:17891`, the development proxy target. [Web source layout](web/README.md) · [Mock scenarios](web/mock/README.md)

### Build

Build on Linux with Bash, Go 1.26.11, and Node.js 24.21.0, the toolchain versions used by the release workflow.

```sh
npm --prefix web ci
bash scripts/build.sh
go test ./...
```

The script checks frontend formatting and types, builds `web/dist/`, embeds the assets in the server, and writes the server and five client binaries to `dist/` with `SHA256SUMS`. Once `web/dist/` exists, run `bash scripts/build-go.sh` to rebuild the binaries with the existing Web assets. [Third-party notices](THIRD_PARTY_NOTICES)

Every supported release tag, such as `v0.2.0`, builds and includes all five Agents and the server. Set the two component versions in `release-versions.json` before tagging. Each binary and its signature use that component’s version. For example, tag `v0.2.0` can specify `{"agent":"0.1.0","server":"0.2.0"}`. Users can download both products from the same Release, and an Agent running 0.1.0 skips the update. [Component versions](release-versions.json) · [Latest downloads](https://github.com/geekip/probex/releases/latest)

Set the GitHub Actions secret `PROBEX_RELEASE_SIGNING_KEY` to a persistent base64-encoded 32-byte Ed25519 seed before the first release. Generate it once with `openssl rand -base64 32` in a private environment. The workflow prepares the binaries, checksums, signatures, and complete `release.json` on a draft before publication. Every binary URL in the manifest points to an attachment on that tag.

To publish an existing tag, open **Actions → Release → Run workflow**, choose `main`, and enter the tag (for example, `v0.4.0`). The workflow builds the source at that tag.

After pushing the commit that sets the component versions, create a new tag with the GitHub CLI to trigger the build. Replace the example tag with the version you intend to publish.

```sh
tag=v0.2.0
gh api --method POST 'repos/{owner}/{repo}/git/refs' \
  -f ref="refs/tags/$tag" -f sha="$(git rev-parse HEAD)"
```

For your own release, update `release-versions.json` before building and load your seed into the signing environment. Sign the checksum file for the final bytes you will serve.

```sh
export PROBEX_RELEASE_PUBLIC_KEY="$(go run scripts/sign-release.go public-key)"
bash scripts/build-go.sh
go run scripts/sign-release.go sign dist/SHA256SUMS > dist/release-signatures.json
```

A build without an embedded public key cannot install updates. Switching to a different signing key requires distributing a new trusted build to existing installations.
