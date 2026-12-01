# Probex 简单高效的主机管理工具

[English](README.md) | 简体中文

无论设备身在何处，只要能连接 Probex 服务端，就能在无需 SSH 的情况下查看设备信息、打开终端、执行命令、管理和在线编辑文件，以及转发 TCP 或 UDP 流量。适用于远程运维、内网端口穿透和访问内网服务。

## 特性

- **认证与加密。** Web 管理端和管理 CLI 使用管理密码，浏览器登录后取得会话 Cookie，各远程 Agent 使用独立身份。启用 TLS 后，浏览器和原生连接均受加密保护。请妥善保管管理密码和 Agent 身份文件。
- **Agent 主动连接。** 在远程设备运行轻量 Agent。设备只需能访问服务端，无需开放入站管理端口或运行 SSH 服务。
- **文件管理与在线编辑。** 浏览、上传和下载文件，预览媒体与 PDF，在多标签编辑器中编辑文本。无法预览的文件也可在编辑器标签中直接下载。
- **远程终端与命令。** 支持 Unix Shell 和 Windows PowerShell，可在浏览器中打开持续会话和分屏。通过 CLI 执行单次命令，在 Web 中查看输出和退出码。
- **TCP/UDP 转发。** 在服务端监听端口，将流量转发到 Agent 本机或 Agent 可访问的内网服务。
- **Web 与 CLI 管理。** 日常运维可使用浏览器，也可通过 CLI 管理节点、执行命令、传输文件和配置转发。

## 快速开始

本文适用于 **v0.3.0**。请使用同一版本的服务端和客户端。可[从源码编译](#编译)，也可在 [GitHub Releases](https://github.com/geekip/probex/releases) 查看已发布的二进制文件。

| 程序      | 用途                                             | 编译目标                                                      |
| --------- | ------------------------------------------------ | ------------------------------------------------------------- |
| `probexd` | 服务端，内置 Web 管理界面、SQLite 存储和管理 CLI | Linux amd64                                                   |
| `probex`  | 运行在被管理设备上的 Agent                       | Linux amd64、arm64、mipsle 软浮点，macOS arm64，Windows amd64 |

### 服务端

在 Linux amd64 主机上给二进制文件添加执行权限，然后启动服务端。

```sh
chmod +x ./probexd-linux-amd64
./probexd-linux-amd64
```

在服务端主机上打开 <http://127.0.0.1:17892>。服务端默认在程序目录读取或创建 `config.json` 和数据库，启动时会生成缺失的 `password`。内置节点 **Probexd-Local**（ID 为 `0`）随服务端启动，终端和文件操作使用服务端进程账户的权限。

远程访问时，使用能解析到服务端的域名并为浏览器和原生客户端启用 TLS。使用私有 CA 时，先停止本地测试实例，再生成证书并以 TLS 启动服务端。将 `probex.example.com` 替换为实际域名。

```sh
./probexd-linux-amd64 create-tls --hosts probex.example.com,127.0.0.1
./probexd-linux-amd64 --listen 0.0.0.0:17892 \
  --tls-cert ./probexd.cert --tls-key ./probexd.key \
  --allow-registration=false
```

在浏览器信任生成的 `probex.crt` 后，打开 `https://probex.example.com:17892`。也可以使用已有的证书链和私钥。此示例允许持加入密钥的 Agent 接入。如需允许设备主动申请并由管理员审核，使用 `--allow-registration=true --auto-approve=false`。

启动配置、证书命令和管理命令见[服务端 CLI](#服务端-cli)。

### 客户端

在 Web 管理端点击 **添加节点**，节点名称填 `node1`，复制生成的加入密钥。在设备上选择对应平台的客户端并传入加入密钥。下面的命令使用 Linux arm64 客户端。

```sh
chmod +x ./probex-linux-arm64
./probex-linux-arm64 connect \
  --server tls://probex.example.com:17892 \
  --key 'px1_REPLACE_WITH_JOIN_KEY' \
  --state ./probex-state.json
```

Windows 上使用 `probex-windows-amd64.exe`，参数相同。若在同一台设备运行服务端和客户端，并使用服务端默认设置，连接地址填 `tcp://127.0.0.1:17892`。

加入密钥只可使用一次，默认 24 小时有效。首次连接后保留身份文件，后续启动可省略 `--key`。也可用 `--key-file` 从私有文件读取加入密钥。由 `probexd` 直接提供 TLS 时，加入密钥包含公开证书数据。如需显式指定私有 CA，使用 `--ca`。

#### 客户端连接参数

| 参数              | 默认值                                                   | 说明                                                                                     |
| ----------------- | -------------------------------------------------------- | ---------------------------------------------------------------------------------------- |
| `--server URL`    | 必填                                                     | 原生连接地址为 `tcp://HOST:PORT` 或 `tls://HOST:PORT`，必须写明端口，使用 443 时也一样。 |
| `--key KEY`       | 未设置                                                   | 一次性加入密钥，与 `--key-file` 二选一。                                                 |
| `--key-file PATH` | 未设置                                                   | 从文件读取加入密钥。                                                                     |
| `--name NAME`     | 使用加入密钥或已保存身份中的名称                         | 无加入密钥时，指定节点名称发起加入申请。与加入密钥一起使用时，名称须一致。               |
| `--state PATH`    | 当前目录下的 `probex-state.json`                         | 保存和复用 Agent 身份的文件。                                                            |
| `--ca PATH`       | 使用加入密钥或已保存身份中的证书数据，否则使用系统信任库 | 指定 TLS 校验使用的 PEM 格式 CA 证书。显式指定时优先于加入密钥或已保存身份中的证书数据。 |
| `--rejoin`        | `false`                                                  | 重新加入时生成新身份，并替换原有身份文件。                                               |

### Web 管理端

在 HTTP 或 HTTPS 地址登录。每个浏览器标签页复用一条同源 WebSocket 来管理节点、接收更新、运行终端和处理文件。

**节点总览。** 查看节点连接状态、系统、架构和最后上报时间，支持搜索和添加节点。

![Probex 节点总览与状态统计](screenshot/home.png)

**终端工作区。** 选择在线节点即可打开交互终端，按需分屏，在右侧查看设备信息和命令记录。

![Probex 终端会话与右侧节点信息](screenshot/terminal.png)

**文件管理与编辑器。** 在右侧浏览节点文件，双击打开预览或编辑。每次进入或手动刷新目录只请求一次，读取全部直接子项。搜索、排序、列设置和统计在浏览器本地完成。批量删除、移动、同节点复制、上传冲突检查以及创建缺失目录时，每项操作均一次提交清单，按项返回结果。

下载不超过 32 MiB 的文件时，浏览器通过 WebSocket 收取数据并保存为 Blob。超过 32 MiB 的文件通过 HTTP 附件流直接下载。

![Probex 文件列表与多标签编辑器](screenshot/file.png)

## 服务端 CLI

运行 `./probexd-linux-amd64 --version` 查看版本。用 `--help` 查看启动选项，用 `子命令 --help` 查看对应选项。`cp` 和 `forward` 的选项应写在位置参数前面。

### 服务端启动配置

```sh
./probexd-linux-amd64
./probexd-linux-amd64 --config ./config.json
./probexd-linux-amd64 listen 127.0.0.1:17892 --enable-web=false
```

默认配置文件是程序同目录的 `config.json`，可用 `--config PATH` 选择其他文件。显式启动参数优先，只对本次启动生效。`listen` 的监听地址可写在选项前作为位置参数。两者同时提供时，以 `--listen` 为准。

| 配置字段 | 默认值 | 启动参数 | 用途 |
| --- | --- | --- | --- |
| `listen` | `127.0.0.1:17892` | `--listen HOST:PORT` | 管理 CLI、Agent 和 Web 共用的监听地址。 |
| `db` | 程序目录下的 `probex.db` | `--db PATH` | SQLite 数据库。 |
| `password` | 缺失时自动生成 | `--password PASSWORD` | 管理密码。 |
| `tls-cert` | 未设置 | `--tls-cert PATH` | PEM 证书链。 |
| `tls-key` | 未设置 | `--tls-key PATH` | 与证书匹配的私钥。 |
| `allow-registration` | `true` | `--allow-registration BOOL` | 接受 Agent 主动申请。设为 `false` 时，持加入密钥的 Agent 仍可接入。 |
| `auto-approve` | `true` | `--auto-approve BOOL` | 自动批准新的加入申请。 |
| `join-ttl` | `"24h"` | `--join-ttl DURATION` | 新签发加入密钥的有效期。 |
| `enable-agent` | `true` | `--enable-agent BOOL` | 启动内置节点 `Probexd-Local`。 |
| `enable-web` | `true` | `--enable-web BOOL` | 启动 Web 界面、HTTP API 和 WebSocket。设为 `false` 时只提供原生 TCP／TLS 服务。 |

配置中的数据库和 TLS 相对路径以配置文件目录为准，命令行传入的相对路径以工作目录为准。证书链和私钥需同时配置。

### TLS 证书命令

| 命令 | 用途 |
| --- | --- |
| `create-tls` | 生成服务端证书链、配套私钥及公开 CA 证书。 |
| `create-ca` | 从已有证书链和配套私钥导出信任证书。CA 签发的证书链须以根 CA 结尾，也支持导出有效的自签名服务端证书。 |

| 参数 | 程序目录下的默认值 | `create-tls` | `create-ca` |
| --- | --- | --- | --- |
| `--hosts LIST` | `localhost,127.0.0.1,::1` | 写入服务端证书的域名和 IP，多个值用逗号分隔。 | |
| `--tls-cert PATH` | `probexd.cert` | 证书链输出路径。 | 证书链输入路径。 |
| `--tls-key PATH` | `probexd.key` | 私钥输出路径。 | 配套私钥输入路径。 |
| `--ca PATH` | `probex.crt` | 公开 CA 输出路径。 | 信任证书输出路径。 |

从已有证书链导出时，选择一个新的输出文件。

```sh
./probexd-linux-amd64 create-ca --tls-cert ./probexd.cert --tls-key ./probexd.key --ca ./exported-ca.crt
```

### 管理连接参数

以下参数供节点管理、远程命令、文件复制和端口转发使用。

| 参数 | 用途 |
| --- | --- |
| `--server URL` | 指定 `tcp://HOST:PORT` 或 `tls://HOST:PORT`。省略时读取本机配置中的监听地址和 TLS 设置。 |
| `--config PATH` | 选择本机配置文件，默认读取程序同目录的 `config.json`。服务端使用自定义配置时，CLI 可指定同一文件。 |
| `--password PASSWORD` | 指定管理密码。省略时先读 `PROBEX_PASSWORD`，使用配置推导出的入口或显式指定的回环入口时，再从配置读取 `password`。 |
| `--ca PATH` | 指定用于验证 TLS 的 PEM 信任证书。入口从本机配置推导时默认使用其 `tls-cert`，显式指定 TLS 入口时默认使用系统信任库。 |

TLS 证书须涵盖 CLI 实际连接的域名或 IP。例如，监听 `0.0.0.0` 时，本机 CLI 使用 `127.0.0.1`。如果服务端用启动参数覆盖了地址或协议，用 `--server` 指定实际入口。

```sh
./probexd-linux-amd64 list --server tls://probex.example.com:17892 --password "$password" --ca ./probex.crt
```

### 节点管理与远程命令

| 命令 | 用途 |
| --- | --- |
| `list` | 列出节点名称、状态、加入时间和数字 ID。 |
| `add --name NAME` | 创建待加入节点，并输出一次性加入密钥。 |
| `approve --client NODE` | 批准待审核的加入申请。 |
| `reject --client NODE` | 拒绝待审核的加入申请。 |
| `remove --client NODE` | 从服务端移除节点。 |
| `exec --client NODE --command COMMAND [--timeout SECONDS]` | 在指定节点执行 Shell 命令。 |

`NODE` 可以是节点名称或数字 ID，可用 `list` 查询。配置 `allow-registration=true` 和 `auto-approve=false` 后，通过 `approve` 或 `reject` 审核新的加入申请。

```sh
./probexd-linux-amd64 list
./probexd-linux-amd64 add --name node1
./probexd-linux-amd64 exec --client node1 --command 'uname -a' --timeout 30
./probexd-linux-amd64 approve --client node2
./probexd-linux-amd64 reject --client node3
./probexd-linux-amd64 remove --client node4
```

`exec` 实时写出远程标准输出和标准错误，并在有远程退出码时返回该退出码。`--timeout` 的单位是秒，省略或传入 `0` 时使用服务端设置，默认 60 秒。显式设置的正数范围是 1 至 86400 秒。Ctrl+C 会停止 CLI 等待。已启动的命令可能继续在节点上运行，再次执行前可查看命令历史。

### 文件复制

`cp [-r] [-f] SOURCE... DESTINATION` 用于在 CLI 所在机器和同一台在线节点之间复制。远程路径写成 `NODE:PATH`。本机文件名含有 `:` 时可加 `./` 前缀。复制多个源时，目标必须是已有目录。

- `-r` 递归复制目录，包括空目录。
- `-f` 直接覆盖已有文件。交互模式下默认先询问，非交互模式下覆盖必须指定 `-f`。

```sh
./probexd-linux-amd64 cp 'node1:/var/log/app.log' ./app.log
./probexd-linux-amd64 cp ./app.conf 'node1:/tmp/app.conf'
./probexd-linux-amd64 cp -r 'node1:/var/log/myapp' ./logs
```

### 端口转发

| 命令 | 用途 |
| --- | --- |
| `forward [--protocol PROTOCOL] LISTEN TARGET [LISTEN TARGET ...]` | 创建一条或多条规则。协议默认 `tcp`，可用 `udp` 或 `tcp+udp`。 |
| `forward list [--client NODE]` | 查看转发规则及其 ID，用 `--client` 按节点筛选。 |
| `forward remove ID [ID ...]` | 按转发 ID 删除规则。 |

`LISTEN` 是服务端监听地址，格式为 `HOST:PORT`。`TARGET` 可写成 `NODE:HOST:PORT` 或 `NODE:PORT`。简写时目标主机是节点上的 `127.0.0.1`。转发端口独立于 Web 登录接收连接。仅供服务端主机访问时，监听回环地址。

```sh
./probexd-linux-amd64 forward 127.0.0.1:8080 node1:8000
./probexd-linux-amd64 forward --protocol udp 127.0.0.1:5353 node1:127.0.0.1:53
./probexd-linux-amd64 forward list --client node1
./probexd-linux-amd64 forward remove 1 2
```

## 常见问题

### 客户端需要公网 IP 或开放端口吗？

Agent 主动向 `probexd` 建立连接，被管理设备只需能访问服务端。服务端默认监听回环地址，适用于本机体验。Agent 和管理 CLI 需要能访问原生 TCP 入口，浏览器仍通过 HTTP 或 HTTPS 地址访问。

### 浏览器与原生客户端怎样共用一个端口？

Web 和原生协议共用 `--listen`，默认地址为 `127.0.0.1:17892`。配置 TLS 证书和密钥后，同一端口提供 HTTPS、WSS，通过 ALPN 标识 `probex/1` 分流原生连接。明文模式用二进制前缀识别原生连接，同一端口提供 HTTP 和 WS。明文适用于回环或可信网络。转发规则保留各自的 TCP 或 UDP 监听端口。

已有 HTTP 反向代理可以继续处理 Web 页面、WebSocket 升级和流式附件下载。为 Agent 和管理 CLI 提供可直达的服务端 TCP 地址或独立的四层代理入口。若共用一个公网 TLS 端口，可用四层代理直通 Probex TLS 监听端口，或在终止浏览器 TLS 前按 ALPN 分流，将 `probex/1` 连接转给该监听端口。

### 怎么设置 Web 登录安全？

通过 HTTPS 或本机回环地址打开「设置 → 安全」。修改管理密码时输入当前密码并确认新密码。使用 `--password` 启动时，请从启动参数修改密码。

如果由反向代理终止 TLS，请让代理覆盖 `X-Forwarded-Proto` 为 `https`，并通过回环地址连接 `probexd`。服务端只信任来自回环连接的这个请求头。

启用两步验证时，用支持 TOTP 的验证器扫码，输入当前密码和六位验证码。之后 Web 登录需要密码和新的验证码，关闭两步验证时也需要这两项凭据。修改密码或启停两步验证会结束其他 Web 会话。原生管理 CLI 仍使用管理密码认证。

如果验证器丢失，可以停止 `probexd`，从仅属主可访问的 `config.json` 中移除顶层 `twoFactor` 字段，重启后重新绑定。

### 怎么通过 CLI 管理？

连接和管理命令见[服务端 CLI](#服务端-cli)。

### 转发端口开在哪里？

访问者连接服务端监听地址，由 Agent 连接目标地址。命令格式见[端口转发](#端口转发)。

### 支持哪些 Shell 和文件类型？

交互终端在 macOS 依次尝试 Zsh、Bash、`/bin/sh`，Linux 优先 Bash，其次 `/bin/sh`。Windows 依次尝试 PowerShell 7、Windows PowerShell、CMD。单次命令在 Unix 使用 `/bin/sh -c`，在 Windows 使用 CMD。

编辑器随数据到达逐步显示文本。读取完成后，2 MiB 以内的文本可编辑并按所选编码和换行格式保存，支持 UTF-8 和 GBK。保存时会检查文件自打开以来是否已被修改。超过 2 MiB 至 10 MiB 的文本只读，更大的文本及不支持预览的文件提供下载。图片、音频和视频的预览取决于浏览器，PDF 由内置预览器打开。

### 如何使用快捷键和另存为？

在「设置 → 快捷键」查看、录入、解绑或恢复默认按键。快捷键按焦点作用于编辑器、终端或文件列表。配置文件可从 `{}` 启动。服务端只保存管理密码和与默认值不同的设置。编辑器「显示 → 主题」和终端右键「主题」更新同一套设置。终端右键也可打开当前分屏的搜索。

同节点复制时遇到重名会保留两份，例如 `test.txt` 和 `test_1.txt`。「文件 → 另存为」显示节点、保存目录和建议名称，将当前缓冲区保存到新文件，并在当前标签中打开该文件。

### 断网和升级会怎样？

短时断网后，Agent 会自动重连。已经中断的终端和转发连接需要重新打开。结果未知的单次命令不会自动重跑。

从 v0.2.0 或 v0.2.1 升级时，按以下顺序切换。

1. 停止 Agent 和服务端，保留旧二进制文件及配置。备份数据库、管理密码、TLS 文件和各 Agent 的身份文件。
2. 将含内嵌 Web 的服务端、全部管理 CLI 和 Agent 同步切换至 v0.3.0。CLI 和 Agent 地址改为 `tls://HOST:PORT` 或 `tcp://HOST:PORT`。沿用浏览器地址、数据库路径及 Agent 身份文件路径。先启动服务端，再启动各 Agent，重新加载 Web 页面。旧 Agent WebSocket 入口和旧 HTTP 管理 API 已移除。
3. 核对原有节点 ID、命令历史和映射规则。重启服务端，确认 Agent 重连并通过已恢复的映射实际访问目标服务。
4. 如需回滚，停止 v0.3.0，另存一份当前数据，再恢复升级前快照。用原连接地址和同版旧服务端、Agent、CLI 重新启动，刷新 Web 页面。恢复的快照包含升级前的命令历史。

v0.2.0 和 v0.2.1 两条升级路径均已验证，包括节点身份、命令记录和实际转发。两个旧版本也都成功打开了升级后数据库的隔离副本，并读取了 v0.3.0 新增的命令记录。

## 开发者

### 技术原理

```mermaid
flowchart LR
    Browser["Web 浏览器"] -->|"HTTP(S) 和 WS(S)"| Server["probexd 服务端"]
    CLI["管理 CLI"] -->|"原生 TCP 或 TLS"| Server
    Agent["probex Agent"] -->|"主动连接 TCP 或 TLS"| Server
    Agent -->|TCP 或 UDP| Target["内网服务"]
```

Agent 通过持久的原生控制连接上报设备信息。服务端负责节点准入和管理员认证，使用 SQLite 保存节点信息、命令记录和转发规则。终端、文件和转发流使用独立认证的原生数据连接。Agent 在 Unix 上通过 PTY、在 Windows 上通过 ConPTY 启动系统终端。命令和文件操作使用 Agent 账户的权限。

服务端和 Agent 使用 Go，Web 使用 Svelte、TypeScript、xterm.js 和 CodeMirror。生产前端资源嵌入 `probexd`，一个服务端可执行文件即可提供 Web 管理界面。

### 开发

安装前端依赖并启动 Mock 工作区，即可独立开发前端。

```sh
npm --prefix web ci
npm --prefix web run dev:mock
```

打开 Vite 输出的地址，使用 `mock` 登录。联调真实后端时，运行 `npm --prefix web run dev`，并让已编译的 `probexd` 监听开发代理的目标地址 `127.0.0.1:17891`。[Web 源码结构](web/README.md) · [Mock 场景](web/mock/README.md)

### 编译

在 Linux 上使用 Bash、Go 1.26.11 和 Node.js 24.21.0，与发布工作流的版本一致。

```sh
npm --prefix web ci
bash scripts/build.sh
go test ./...
```

脚本检查前端格式及类型，构建 `web/dist/` 并嵌入服务端，在 `dist/` 输出服务端、五个平台的客户端和 `SHA256SUMS`。若 `web/dist/` 已存在，可运行 `bash scripts/build-go.sh`，使用现有 Web 产物重新编译二进制文件。[第三方许可声明](THIRD_PARTY_NOTICES)
