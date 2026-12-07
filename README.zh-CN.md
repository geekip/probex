# Probex 简单高效的主机管理工具

[English](README.md) | 简体中文

无论设备身在何处，只要能连接 Probex 服务端，就能在无需 SSH 的情况下查看设备信息、打开终端、执行命令、管理和在线编辑文件，以及转发 TCP 或 UDP 流量。适用于远程运维、内网端口穿透和访问内网服务。

## 特性

- **认证与加密。** Web 管理端和管理 CLI 使用管理密码，浏览器登录后取得会话 Cookie，各远程 Agent 使用独立身份。启用 TLS 后，浏览器使用 HTTPS，Agent 根据接入模式使用 WSS 或原生 TLS。请妥善保管管理密码和 Agent 配置文件。
- **Agent 主动连接。** 在远程设备运行轻量 Agent。设备只需能访问服务端，无需开放入站管理端口或运行 SSH 服务。
- **文件管理与在线编辑。** 浏览、上传和下载文件，预览媒体与 PDF，在多标签编辑器中编辑文本。无法预览的文件也可在编辑器标签中直接下载。
- **远程终端与命令。** 支持 Unix Shell 和 Windows PowerShell，可在浏览器中打开持续会话和分屏。通过 CLI 执行单次命令，在 Web 中查看输出和退出码。
- **TCP/UDP 转发。** 在服务端监听端口，将流量转发到 Agent 本机或 Agent 可访问的内网服务。
- **Web 与 CLI 管理。** 日常运维可使用浏览器，也可通过 CLI 管理节点、执行命令、传输文件和配置转发。

## 快速开始

按操作系统和架构选择发布文件。下文用 `probex-server` 和 `probex-agent` 简称两端的程序。直接运行下载的文件时，请使用实际文件名，例如 `./probex-server-linux-amd64 -h`。[GitHub Releases](https://github.com/geekip/probex/releases/latest) · [从源码编译](#编译)

| 程序 | 用途 | 编译目标 |
| --- | --- | --- |
| `probex-server` | 服务端，内置 Web 管理界面、SQLite 存储和管理 CLI | Linux amd64 |
| `probex-agent` | 运行在被管理设备上的 Agent | Linux amd64、arm64、mipsle 软浮点，macOS arm64，Windows amd64 |

### 服务端

首次在 Linux amd64 主机上本地试用时，先在程序旁新建 `config.json`，内容为 `{}`。然后在该目录执行以下命令。

```sh
chmod 600 config.json
chmod +x ./probex-server-linux-amd64
./probex-server-linux-amd64
```

在服务端主机上打开 <http://127.0.0.1:17892>，使用配置文件中的 `security.password` 登录。未指定密码时，服务端会生成随机密码并写回配置。内置节点 **Probexd-Local**（ID 为 `0`）随服务端启动，使用服务端进程账户的权限。

Web 首页位于 `/`，登录页位于 `/login`。打开节点后，地址会变为 `/node/{id}`。收藏或刷新这个地址即可打开同一节点的选项卡。

对外提供 TLS 服务时，在服务端配置中填写以下字段，重启后打开 `https://probex.example.com:17892`。将域名换为实际服务域名，提供为该域名签发的证书链和配套私钥。

```json
{
  "listen": "0.0.0.0:17892",
  "tls": { "enable": true, "cert": "certs/fullchain.pem", "key": "certs/privkey.pem" }
}
```

### 客户端

**使用节点 token 加入。** 这是默认配置支持的方式。在 Web 管理端选择「添加节点」，填写节点名称并复制长期节点 token。使用默认的本机监听配置时，也可在服务端另开一个终端运行 `./probex-server-linux-amd64 add --name node1`。

在被管理设备的 Agent 程序旁创建 `config.json`，填入可达的服务端地址和刚复制的 token。默认须在 24 小时内首次连接，成功后一直使用同一个 token。节点首次连接前，在 Web 端重新生成会使旧 token 失效。升级前尚未使用的 `pxi_` 邀请需在待加入节点上重新生成。已加入的节点继续使用配置中保存的 token。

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

macOS arm64 使用 `probex-agent-darwin-arm64`，Windows amd64 使用 `probex-agent-windows-amd64.exe`。两个程序启动时都要求配置文件已存在。如果部署在同一个目录，请分别指定文件，如 `probex-agent --config ./agent.json` 和 `probex-server --config ./server.json`。

**自主注册。** 在服务端的 `config.json` 中加入以下设置并重启。

```json
{
  "agent": { "enable_registration": true, "auto_approve": false }
}
```

在被管理设备的 Agent 配置中填写服务端地址。

```json
{ "server": "wss://probex.example.com:17892" }
```

启动 Agent 后，在 Web 管理端批准申请，或在服务端运行 `probex-server list` 找到待审批的节点 ID，再运行 `probex-server approve --client ID`。

| Agent 配置字段 | 默认值 | 用途 |
| --- | --- | --- |
| `server` | 必填 | 与服务端模式匹配的地址。默认使用 `ws://` 或 `wss://`，默认路径 `/ws/agent`，端口分别为 80、443，也可填写反向代理的完整路径。服务端开启 `agent.enable_tcp` 时使用 `tcp://主机:端口` 或 `tls://主机:端口`。 |
| `verify_tls` | `false` | `wss://` 和 `tls://` 始终加密传输。设为 `true` 时验证服务端证书链和连接的域名或 IP。关闭验证时，冒充服务端的一方可以收到节点 token。 |
| `ca_file` | 空 | 仅在 `verify_tls` 为 `true` 时使用。留空使用系统信任库，填写后使用该 PEM 文件中的 CA 作为信任根。相对路径从 Agent 配置文件所在目录解析。 |
| `token` | 空 | 填入管理员签发的长期节点 token 即可连接，省略或留空时向服务端申请注册。 |
| `registration_id` | 空 | 自主注册的可选私密凭证。如需在 Agent 重启后继续同一待审申请，可为该设备预设独立的 64 位十六进制随机值。 |
| `auto_update` | `true` | 接受服务端下发的签名更新。 |
| `enable_terminal` | `true` | 允许交互终端。关闭后，Web 终端区域显示“终端已禁用”。 |
| `enable_command` | `true` | 允许服务端执行单次命令（如 `probex-server exec`），可独立于交互终端配置。 |
| `enable_file_manager` | `true` | 允许 Web 文件管理和 CLI 文件复制。关闭后隐藏该节点的“文件管理”选项卡。 |
| `enable_forward` | `true` | 允许该节点转发 TCP 和 UDP。关闭后隐藏“端口转发”选项卡。 |

节点 ID 和显示名称由服务端保存。管理员在 Web 或 CLI 创建的节点沿用指定的名称。自主注册默认命名为 `node-<ID>`，如名称已被占用则追加数字后缀。管理员可在 Web 中重命名。Agent 只需配置服务地址和相应的 token，主机名作为设备信息上报。

修改操作权限后重启 Agent，Web 会根据重新连接时的上报刷新该节点的工作区。

等待审批期间，Agent 断线重连会继续同一申请。省略 `registration_id` 时，申请凭证仅保存在内存中，进程重启会重新申请。

Agent 仅在自主注册获准后写入配置，更新服务端签发的 `token`，并保留所有用户配置，包括预设的 `registration_id`。此时运行账户需要有配置目录的写入权限。省略的选项在运行时使用默认值。可在 Web 节点信息或 `probex-server list` 的 `AGENT_VERSION` 列核对上线版本。

一个节点 token 同时只允许一个 Agent 在线。节点在线时，其他 Agent 使用同一 token 启动会收到错误并退出，原连接继续运行。迁移节点时，先停止原 Agent，等服务端显示节点离线后再启动新设备。

### Web 管理端

在 HTTP 或 HTTPS 地址登录。每个浏览器标签页复用一条同源 WebSocket 来管理节点、接收更新、运行终端和处理文件。

**节点总览。** 查看节点连接状态、系统、架构和最后上报时间，支持搜索和添加节点。打开节点信息可查看 Agent 上报的版本。

![Probex 节点总览与状态统计](screenshot/home.png)

**终端工作区。** 选择在线节点即可打开交互终端，按需分屏，在右侧查看设备信息和命令记录。保持终端打开即可空闲等待，切换节点也会保留原 Shell。终端结束或连接中断后，对应标签的图标与名称显示为错误色。节点在线时，在已断开的终端按任意键可打开新的 Shell。

![Probex 终端会话与右侧节点信息](screenshot/terminal.png)

**文件管理与编辑器。** 在右侧浏览节点文件，双击打开预览或编辑。每次进入或手动刷新目录只请求一次，读取全部直接子项。搜索、排序、列设置和统计在浏览器本地完成。批量删除、移动、同节点复制、上传冲突检查以及创建缺失目录时，每项操作均一次提交清单，按项返回结果。

在节点 A 选中文件或文件夹并复制，在同一浏览器标签页切到节点 B，打开目标目录并粘贴。两端都需要在线并启用文件管理。服务端转发数据，并保留文件夹的层级和空目录。遇到同名文件或文件夹会保留两份，例如 `note.txt` 和 `note_1.txt`。跨节点复制文件夹需要支持目录接收的目标 Agent。剪切用于同一节点内移动。

从本地文件管理器复制文件或文件夹后，点击节点的文件列表，按 Ctrl+V（macOS 为 Command+V）。也可在目标文件夹的右键菜单选择“从本地粘贴”并按提示粘贴。浏览器无法读取剪贴板目录时，可将目录拖入列表或选择“上传文件夹”。

在“文件传输”中，将鼠标停在文件名上或用键盘聚焦，即可查看名称、传输类型、来源和目标。跨节点粘贴计为上传，两端显示 `节点名:路径`。本地上传显示文件名或所选文件夹内的相对路径，下载显示交给浏览器保存的文件名。

下载不超过 32 MiB 的文件时，浏览器通过 WebSocket 收取数据并保存为 Blob。超过 32 MiB 的文件通过 HTTP 附件流直接下载。

![Probex 文件列表与多标签编辑器](screenshot/file.png)

## 服务端 CLI

两个程序均支持 `-h`／`--help` 和 `-v`／`--version`，查看帮助和版本无需配置文件。运行 `probex-agent -h` 或 `probex-server -h` 查看各自的命令与启动选项。每个子命令都有自己的帮助，例如 `probex-server exec -h` 和 `probex-server forward list -h`。`cp` 和 `forward` 的选项应写在位置参数前面。

### 服务端启动配置

运行 `probex-server` 默认读取程序旁的 `config.json`，也可用 `probex-server --config FILE` 选择已有文件。`--config` 的相对路径以启动时的工作目录为准，配置文件中数据库、证书和私钥的相对路径以配置文件所在目录为准。

| 配置字段 | 默认值 | 用途 |
| --- | --- | --- |
| `listen` | `127.0.0.1:17892` | 管理 CLI、Agent 和 Web 共用的监听地址。 |
| `db_file` | 程序目录下的 `probex.db` | SQLite 数据库文件。 |
| `tls.enable` | `false` | 在共用监听端口上开启 TLS。 |
| `tls.cert`、`tls.key` | 空 | PEM 格式证书链和私钥，开启 TLS 时两项必填。 |
| `auto_update.enable` | `true` | 自动更新服务端及允许更新的远端 Agent。 |
| `auto_update.release_type` | `"github"` | 更新来源，可选 `github`、`url` 或 `local`。 |
| `auto_update.release_uri` | `"geekip/probex"` | GitHub 模式填 `所有者/仓库名`，自托管模式填 HTTP(S) 目录，本地模式填文件目录。 |
| `auto_update.github_proxies` | 见下方 | 仅 GitHub 模式使用。先尝试原址，再按数组顺序尝试代理。显式填 `[]` 表示仅使用原址。 |
| `auto_update.check_interval` | `"6h"` | 服务端刷新发布清单并检查自身版本的间隔。 |
| `internal_agent.enable` | `true` | 运行服务端内置节点（ID `0`）。 |
| `internal_agent.enable_terminal` | `true` | 允许在内置节点打开交互终端。 |
| `internal_agent.enable_command` | `true` | 允许在内置节点执行单次命令。 |
| `internal_agent.enable_forward` | `true` | 允许内置节点的 TCP 和 UDP 端口转发。 |
| `internal_agent.enable_file_manager` | `true` | 允许通过 Web 或 CLI 访问内置节点上的文件。 |
| `server.enable_web` | `true` | 提供 Web 管理界面、浏览器 API 和管理 WebSocket。关闭后，Agent 仍可通过所选模式接入，管理 CLI 也可使用。 |
| `server.command_timeout` | `60` | 单次命令的默认超时秒数。 |
| `server.command_history_days` | `0` | 命令历史的保留天数，零表示全部保留。 |
| `server.session_hours` | `12` | 新签发 Web 会话的有效小时数。 |
| `server.trusted_proxies` | 省略 | 允许通过 `X-Forwarded-Proto` 声明 HTTPS 的额外代理 IP 或 CIDR 网段。默认回环监听可自动识别同一网络命名空间的本机来源。修改此列表后重启服务端。 |
| `agent.enable_tcp` | `false` | 选择远端 Agent 的传输方式。默认接受 WebSocket，设为 `true` 接受原生 TCP。两种模式均支持 TLS，修改后重启服务端。 |
| `agent.enable_registration` | `false` | 接受 token 为空的 Agent 主动注册。 |
| `agent.auto_approve` | `false` | 自动批准新的注册申请。 |
| `agent.join_ttl` | `"24h"` | 管理员创建或重新生成节点 token 后，允许 Agent 首次连接的时间。 |
| `agent.report_interval` | `30` | 动态指标上报周期，单位为秒，可设为 5–3600。 |
| `security.password` | 缺失时自动生成 | Web 与管理 CLI 的登录密码。 |
| `security.2fa_secret`、`security.2fa_last_step` | 空、`0` | Web 两步验证密钥和上次通过的 TOTP 时间步，由服务端维护。 |
| `browser` | `{}` | 编辑器、终端、文件管理和快捷键等网页偏好，保存与默认值不同的选项。 |
| `browser.title` | `"Probex"` | 浏览器标签页标题，以及登录页、首页和节点侧栏的品牌文字。配置中只保存自定义标题。 |

表中的点号表示 JSON 对象的嵌套层级。下面的配置将网页标题设为「运维控制台」，关闭内置节点的单次命令，将 Web 编辑器字号设为 14，并把终端搜索绑定到 F8。

```json
{
  "internal_agent": { "enable_command": false },
  "browser": {
    "title": "运维控制台",
    "editor": { "font_size": 14 },
    "shortcuts": { "search_terminal": "F8" }
  }
}
```

`internal_agent` 的修改在服务端重启后生效。运行期间可在「设置 → 页面 → 页面标题」中修改标题，保存后立即生效。服务端写回配置时只保存凭据和与内置默认值不同的设置。清空或填入 `Probex` 后保存，会从文件中移除 `browser.title`。所有多词配置键和快捷键名称使用 `snake_case`。[网页设置默认值](web/assets/settings-defaults.json) · [快捷键名称与默认键位](web/assets/shortcut-defaults.json)

#### 自动更新

开启自动更新后，服务端在启动时及每次 `auto_update.check_interval` 到期时刷新发布清单，检查自身版本。GitHub 模式通过 `https://api.github.com/repos/{owner}/{repo}/releases/latest` 获取 `release.json` 附件。清单分别记录 `server.version` 和 `agent.version`。两端只升级到与本机平台匹配的更高稳定版本，都有新版时优先更新服务端。

Agent 首次连接或重连成功时上报版本、平台和更新设置。服务端用这些信息与缓存的清单比对。首次取得清单或发现 `agent.version` 变化时，服务端也会检查已在线节点，向开启自动更新、版本较旧且平台匹配的 Agent 推送签名二进制。日常上报只刷新节点信息，Web 和 CLI 显示最近一次连接的版本。要立即检查，可执行 `probex-agent update`。

Agent 自动升级会等正在执行的命令、打开的终端、文件保存、上传、下载和转发会话结束。分块上传在两块之间仍算活动，直到提交、取消或文件会话关闭。正在下载的 HTTP 响应即使暂停也受保护。打开终端后，即使没有输入也会等到终端关闭。单独配置的转发监听不会阻止升级，UDP 最后一个访客空闲 60 秒后会释放数据连接。服务端自更新也会在检查时避开这些活动。

首次请通过原有部署渠道安装内置发布公钥的版本。两端均校验 Ed25519 发布签名和 SHA-256，安装时需要对程序所在目录有写权限。若由容器镜像或包管理器维护程序，可将服务端的 `auto_update.enable` 或 Agent 的 `auto_update` 设为 `false`，沿用原部署方式升级。同一台机器上需要长期运行不同版本的 Agent 时，为它们使用独立的程序文件。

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

手动更新时在目标主机上运行对应命令。两个命令默认读取可执行文件旁的 `config.json`，也可指定 `--config FILE`。

```sh
./probex-server-linux-amd64 update --config ./server.json
./probex-agent-linux-amd64 update --config ./agent.json
```

`probex-server update` 从配置的发布源获取 Server 制品。已注册的 Agent 使用保存的节点 token 向 Server 请求自身平台的制品。关闭后台自动更新后仍可手动更新。已有相同或更高版本时保留当前程序；有新版时校验签名和摘要，安装后退出。如果已有进程正在运行，按原部署方式重启该进程以载入新版。

GitHub 镜像前缀的默认顺序为 `https://gh-proxy.org`、`https://ghfast.top`、`https://githubproxy.cc`、`https://github.akams.cn`。发现最新 Release、获取清单、下载每项二进制时均先直连，再按需使用代理。

使用 HTTP 镜像时，将 `release_type` 设为 `url`，`release_uri` 填写提供 `release.json` 的目录地址，例如 `https://updates.example.com/build/`。

在 `github` 和 `url` 模式下，服务端每次检查都重新获取发布元数据，按需下载二进制。服务端在系统临时目录的 `probex-releases-<UID>/` 下，为每个发布源、组件和平台的组合保留一份已校验的二进制。文件的 SHA-256 与签名中的摘要相符时，自动和手动更新都可复用。服务端以同一账户重启后，只要临时目录相同且文件仍在，缓存仍然有效。新下载的文件通过校验后才替换旧文件，中断或校验失败会保留旧文件。系统清理缓存后，服务端会在下次需要时重新下载。

离线更新时，将 `release_type` 设为 `local`，`release_uri` 可指向服务端可读的任意目录。既可以填绝对路径（如 `/srv/probex/releases/`），也可以填相对于服务端配置文件所在目录的路径（如 `./build/`）。服务端从该目录直接读取 `release.json` 和二进制。使用 GitHub 附件制作离线包时，将清单里各制品的 `url` 改为相对发布目录的路径，并保留原二进制、摘要和签名。同一份离线包也可以通过 HTTP 提供。

安装器把旧程序保存在相同目录的 `.<文件名>.old`，再用新版执行 `--version`。验证失败会恢复原文件。Linux 和 macOS 在原 PID、工作目录和环境中启动新版，Agent 沿用同一配置路径及节点 token。Windows 前台 Agent 启动新进程后退出。使用现有 Windows 服务包装器时，设置 `PROBEX_UPDATE_SUPERVISED=1`，配置退出码 `75` 时重启，并让服务启动命令指向同一配置文件。服务端恢复监听、Agent 以原节点 ID 和新版本回连，即可确认升级。新版已启动后发生的业务崩溃需要人工恢复。

### 迁移已有部署

旧配置若包含 `auto_update.release_url`，请在启动新版前删除该字段。官方源改填 `release_type: "github"`、`release_uri: "geekip/probex"`；使用自托管源时，将清单放在发布目录的 `release.json`，并把 `release_uri` 指向目录。

1. 备份数据库、两端的配置及 TLS 文件。将服务程序切换为对应平台的 `probex-server-<os>-<arch>` 和 `probex-agent-<os>-<arch>`，服务启动命令中只保留各自的 `--config FILE`。
2. 按上表配置 `db_file`、`security` 和 `internal_agent`。升级前手动把旧键改为当前名称，例如将 `server.enable_agent` 移到 `internal_agent.enable`，将 `browser.editor.fontSize` 改为 `browser.editor.font_size`，将 `browser.shortcuts.saveAs` 改为 `browser.shortcuts.save_as`。两端在遇到未知配置字段时都会报错并停止启动。
3. 已有证书链和私钥可继续使用，填写 `tls.enable`、`tls.cert` 和 `tls.key`。证书签发和续期由外部工具管理。如需验证服务端身份，在 Agent 配置中设置 `"verify_tls": true`。使用私有 CA 时，另填 `"ca_file": "certs/root.pem"`，或将根证书导入 Agent 所在系统的信任库。
4. 选择远端 Agent 的传输模式。要继续使用原生 TCP/TLS，在服务端设置 `"agent": {"enable_tcp": true}`，Agent 沿用 `tcp://` 或 `tls://` 地址。要切到默认的 WebSocket，协调更新两端，将 Agent 地址改为 `ws://` 或 `wss://`，保留已签发的节点 `token`。两个模式互斥，Agent 按配置的地址连接。两端启动后可用 `probex-server list` 确认原节点上线。

直连服务端时，请按下表配置。由 Nginx 终止 TLS 时，Agent 使用代理对外的协议，例如公网 `wss://probex.example.com` 可以转发到配置了 `tls.enable: false` 的回环后端。

| 服务端 `agent.enable_tcp` | 服务端 `tls.enable` | Agent 的 `server` 示例 |
| --- | --- | --- |
| `false`（默认） | `false` | `ws://10.0.0.2:17892` |
| `false` | `true` | `wss://probex.example.com:17892` |
| `true` | `false` | `tcp://10.0.0.2:17892` |
| `true` | `true` | `tls://probex.example.com:17892` |

### 管理连接参数

以下参数供节点管理、远程命令、文件复制和端口转发使用。

| 参数 | 用途 |
| --- | --- |
| `--server URL` | 指定 `tcp://HOST:PORT` 或 `tls://HOST:PORT`。省略时读取本机配置中的监听地址和 TLS 设置。 |
| `--config PATH` | 选择本机配置文件，默认读取程序同目录的 `config.json`。服务端使用自定义配置时，CLI 可指定同一文件。 |
| `--password PASSWORD` | 指定管理密码。省略时先读 `PROBEX_PASSWORD`，使用配置推导出的入口或显式指定的回环入口时，再从配置读取 `security.password`。 |
| `--ca PATH` | 指定用于验证 TLS 的 PEM 信任证书。入口从本机配置推导时默认使用其 `tls.cert`，显式指定 TLS 入口时默认使用系统信任库。 |

本机服务端若使用 `--config ./server.json` 启动，查询节点时可运行 `probex-server list --config ./server.json`。当 `listen` 为 `0.0.0.0:17892` 时，CLI 默认连接 `127.0.0.1:17892`。如果 TLS 证书仅包含公网域名，请通过 `--server` 指定证书上的域名，并在 CLI 环境中将 `PROBEX_PASSWORD` 设为管理密码。使用私有 CA 时，另加 `--ca PATH` 指定根证书。

```sh
./probex-server-linux-amd64 list --server tls://probex.example.com:17892
```

### 节点管理与远程命令

| 命令 | 用途 |
| --- | --- |
| `list` | 列出节点名称、状态、加入时间、数字 ID 和最近一次连接时的 Agent 版本。离线后仍可查看。 |
| `add --name NAME` | 创建待加入节点，标准输出仅包含长期节点 token。 |
| `approve --client NODE` | 批准待审核的加入申请。 |
| `reject --client NODE` | 拒绝待审核的加入申请。 |
| `remove --client NODE` | 从服务端移除节点。 |
| `exec --client NODE --command COMMAND [--timeout SECONDS]` | 在指定节点执行 Shell 命令。 |

`NODE` 可以是节点名称或数字 ID，可用 `list` 查询。开启 `agent.enable_registration` 并关闭 `agent.auto_approve` 后，通过 `approve` 或 `reject` 审核新的加入申请。

```sh
./probex-server-linux-amd64 list
./probex-server-linux-amd64 add --name node1
./probex-server-linux-amd64 exec --client node1 --command 'uname -a' --timeout 30
./probex-server-linux-amd64 approve --client node2
./probex-server-linux-amd64 reject --client node3
./probex-server-linux-amd64 remove --client node4
```

`exec` 实时写出远程标准输出和标准错误，并在有远程退出码时返回该退出码。`--timeout` 的单位是秒，省略或传入 `0` 时使用服务端设置，默认 60 秒。显式设置的正数范围是 1 至 86400 秒。Ctrl+C 会停止 CLI 等待。已启动的命令可能继续在节点上运行，再次执行前可查看命令历史。

### 文件复制

`cp [-r] [-f] SOURCE... DESTINATION` 支持本机与节点之间、两个不同在线节点之间的复制。节点路径写成 `节点名:路径` 或 `数字ID:路径`。跨节点时，两端均需启用文件管理，文件内容由服务端转发。跨节点复制目录前需更新目标 Agent，包括合并已有目录时。本机文件名含有 `:` 时可加 `./` 前缀。复制多个源时，目标必须是已有目录。

- `-r` 递归复制目录，包括空目录。
- `-f` 直接覆盖已有文件。交互模式下默认先询问，非交互模式下覆盖必须指定 `-f`。跨节点合并目录时，目标节点需有足够空间暂存待覆盖的文件，直到源文件读取完毕。

```sh
./probex-server-linux-amd64 cp 'node1:/var/log/app.log' ./app.log
./probex-server-linux-amd64 cp ./app.conf 'node1:/tmp/app.conf'
./probex-server-linux-amd64 cp -r 'node1:/var/log/myapp' ./logs
./probex-server-linux-amd64 cp 'node1:/var/log/app.log' 'node2:/backup/app.log'
./probex-server-linux-amd64 cp -r 'node1:/data/reports' 'node2:/backup/'
```

### 端口转发

| 命令 | 用途 |
| --- | --- |
| `forward [--protocol PROTOCOL] LISTEN TARGET [LISTEN TARGET ...]` | 创建一条或多条规则。协议默认 `tcp`，可用 `udp` 或 `tcp+udp`。 |
| `forward list [--client NODE]` | 查看转发规则及其 ID，用 `--client` 按节点筛选。 |
| `forward remove ID [ID ...]` | 按转发 ID 删除规则。 |

`LISTEN` 是服务端监听地址，格式为 `HOST:PORT`。`TARGET` 可写成 `NODE:HOST:PORT` 或 `NODE:PORT`。简写时目标主机是节点上的 `127.0.0.1`。转发端口独立于 Web 登录接收连接。仅供服务端主机访问时，监听回环地址。

```sh
./probex-server-linux-amd64 forward 127.0.0.1:8080 node1:8000
./probex-server-linux-amd64 forward --protocol udp 127.0.0.1:5353 node1:127.0.0.1:53
./probex-server-linux-amd64 forward list --client node1
./probex-server-linux-amd64 forward remove 1 2
```

## 常见问题

### 客户端需要公网 IP 或开放端口吗？

Agent 主动连接可达的服务地址。服务端默认监听 `127.0.0.1:17892`，可以让本机反向代理对外提供入口。转发规则发布的 TCP 或 UDP 端口仍按各自规则监听。

### Agent 和网页如何共用 Nginx 的 HTTPS 端口？

在 Nginx 的 HTTPS 站点中，用一个 `location /` 将网页、登录接口、管理 WebSocket 和 Agent 的 `/ws/agent` 一起转发到 Probex。Nginx 与 Probex 共享网络命名空间时，可直接使用默认的 `127.0.0.1:17892` 监听地址。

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

如果只开放 Agent，可将示例中的 `location /` 改为 `location = /ws/agent`。启用原生 TCP 模式的 Agent 和管理 CLI 都需要可直达的 TCP 地址或四层代理。若在 Nginx 上为原生连接终止 TLS，`stream` 入口需要协商 ALPN `probex/1`。[Nginx WebSocket 代理文档](https://nginx.org/en/docs/http/websocket.html)

### 经过 Nginx 时，Agent 验证哪张证书？

启用 `verify_tls` 后，如果 Nginx 终止 WSS，Agent 会验证 Nginx 的证书。直连或 TCP 透传时，Agent 验证 `probex-server` 的证书。用系统已信任的 CA 签发时可省略 `ca_file`，使用私有 CA 时可填写 Agent 设备上的根证书路径。验证 `wss://10.0.0.2:17892` 时，证书的 IP SAN 须包含 `10.0.0.2`。若证书只包含域名，可将该域名解析到内网 IP 并在 `server` 中使用域名。

### 怎么设置 Web 登录安全？

通过 HTTPS 或本机回环地址打开「设置 → 安全」。修改管理密码时输入当前密码并确认新密码。服务端会将新密码写入 `security.password`。

代理终止 TLS 时，应保留公网 `Host`，并用外部协议覆盖 `X-Forwarded-Proto`。Probex 仅在受信 TCP 对端发送单个 `https` 值时，按 HTTPS 校验网页来源、签发安全会话 Cookie 和处理两步登录。

只监听回环地址时，Probex 在启动时读取当前网络命名空间的接口地址，即使 NAT 将同机连接的源地址改为本机网卡 IP，也能自动识别。迁移到另一台服务器后，可继续使用相同的代理配置。

跨主机或容器网桥部署，或后端监听 `0.0.0.0` 等非回环地址时，如果代理使用非回环 IP 连接，请将 Probex 实际看到的代理 IP 或 CIDR 填入 `server.trusted_proxies`，然后重启服务端。后端监听端口应只向受信代理开放。

启用两步验证时，用支持 TOTP 的验证器扫码，输入当前密码和六位验证码。之后 Web 登录需要密码和新的验证码，关闭两步验证时也需要这两项凭据。修改密码或启停两步验证会结束其他 Web 会话。原生管理 CLI 仍使用管理密码认证。

如果验证器丢失，可以停止 `probex-server`，从仅属主可访问的 `config.json` 中移除 `security.2fa_secret` 和 `security.2fa_last_step` 两个字段，重启后重新绑定。

### 怎么通过 CLI 管理？

连接和管理命令见[服务端 CLI](#服务端-cli)。

### 转发端口开在哪里？

访问者连接服务端监听地址，由 Agent 连接目标地址。命令格式见[端口转发](#端口转发)。

### 支持哪些 Shell 和文件类型？

交互终端在 macOS 依次尝试 Zsh、Bash、`/bin/sh`，Linux 优先 Bash，其次 `/bin/sh`。Windows 依次尝试 PowerShell 7、Windows PowerShell、CMD。单次命令在 Unix 使用 `/bin/sh -c`，在 Windows 使用 CMD。

编辑器随数据到达逐步显示文本。读取完成后，2 MiB 以内的文本可编辑并按所选编码和换行格式保存，支持 UTF-8 和 GBK。保存时会检查文件自打开以来是否已被修改。超过 2 MiB 至 10 MiB 的文本只读，更大的文本及不支持预览的文件提供下载。图片、音频和视频的预览取决于浏览器，PDF 由内置预览器打开。

### 如何使用快捷键和另存为？

在「设置 → 快捷键」查看、录入、解绑或恢复默认按键。快捷键按焦点作用于编辑器、终端或文件列表。服务端在配置文件的 `browser` 中保存与默认值不同的网页偏好。编辑器「显示 → 主题」和终端右键「主题」更新同一套设置。终端右键也可打开当前分屏的搜索。

同节点复制时遇到重名会保留两份，例如 `test.txt` 和 `test_1.txt`。「文件 → 另存为」显示节点、保存目录和建议名称，将当前缓冲区保存到新文件，并在当前标签中打开该文件。

### 断网和升级会怎样？

短时断网后，Agent 会自动重连。已经中断的终端和转发连接需要重新打开。结果未知的单次命令不会自动重跑。

更新已有部署时，请参阅[迁移已有部署](#迁移已有部署)。

## 开发者

### 技术原理

```mermaid
flowchart LR
    Browser["Web 浏览器"] -->|"HTTP(S) 和 WS(S)"| Server["probex-server"]
    CLI["管理 CLI"] -->|"原生 TCP 或 TLS"| Server
    Agent["probex-agent"] -->|"WS/WSS 或原生 TCP/TLS"| Server
    Agent -->|TCP 或 UDP| Target["内网服务"]
```

Agent 启动时采集一次主机名、操作系统、内核、架构、CPU 型号和核心数量，注册和重连复用这份资料。重启 Agent 后会重新采集。正常连接后按 `agent.report_interval` 上报 CPU 使用率、运行时间、内存、根文件系统容量和剩余空间、网络收发字节计数。内存和磁盘扩容会反映在下一次成功采样中。内置 Agent 使用同一机制。服务端合并主机资料和最新指标，Web 和 CLI 都能查看完整快照，节点离线后仍可查看最后一次上报。

Agent 通过所选传输的持久控制连接上报设备信息。服务端负责节点准入和管理员认证，使用 SQLite 保存节点信息、命令记录和转发规则。终端、文件和转发流使用通过同一传输按需建立、独立认证的数据连接。Agent 在 Unix 上通过 PTY、在 Windows 上通过 ConPTY 启动系统终端。命令和文件操作使用 Agent 账户的权限。

服务端和 Agent 使用 Go，Web 使用 Svelte、TypeScript、xterm.js 和 CodeMirror。生产前端资源嵌入 `probex-server`，一个服务端可执行文件即可提供 Web 管理界面。

### 开发

安装前端依赖并启动 Mock 工作区，即可独立开发前端。

```sh
npm --prefix web ci
npm --prefix web run dev:mock
```

打开 Vite 输出的地址，使用 `mock` 登录。联调真实后端时，运行 `npm --prefix web run dev`，并让已编译的 `probex-server` 监听开发代理的目标地址 `127.0.0.1:17891`。[Web 源码结构](web/README.md) · [Mock 场景](web/mock/README.md)

### 编译

在 Linux 上使用 Bash、Go 1.26.11 和 Node.js 24.21.0，与发布工作流的版本一致。

```sh
npm --prefix web ci
bash scripts/build.sh
go test ./...
```

脚本检查前端格式及类型，构建 `web/dist/` 并嵌入服务端，在 `dist/` 输出服务端、五个平台的客户端和 `SHA256SUMS`。若 `web/dist/` 已存在，可运行 `bash scripts/build-go.sh`，使用现有 Web 产物重新编译二进制文件。[第三方许可声明](THIRD_PARTY_NOTICES)

每次发布正式版本标签（例如 `v0.2.0`）都会编译并附上全部五个 Agent 和一个 Server。打 tag 前在 `release-versions.json` 中分别填写两个组件的版本。两个版本会独立写入对应程序和签名。比如标签为 `v0.2.0`，可以填写 `{"agent":"0.1.0","server":"0.2.0"}`：用户可从该 Release 下载两端，已运行 Agent 0.1.0 的节点会跳过更新。[组件版本文件](release-versions.json) · [Latest 下载页](https://github.com/geekip/probex/releases/latest)

首次发布前，在 GitHub Actions 中配置 Secret `PROBEX_RELEASE_SIGNING_KEY`，内容是长期使用的 Ed25519 签名种子（32 字节，标准 Base64 编码），可在私有环境运行 `openssl rand -base64 32` 生成。工作流先在草稿中准备两端制品、摘要、签名和完整的 `release.json`，再公开发布。每个清单中的下载地址都指向本次标签的附件。

要补发已有标签，在 **Actions → Release → Run workflow** 选择 `main`，输入标签名（如 `v0.4.0`）。工作流会从该标签对应的源码构建。

将包含组件版本的提交推送到 GitHub 后，可用 GitHub CLI 创建一个新标签来触发构建。示例中的标签请替换成要发布的版本。

```sh
tag=v0.2.0
gh api --method POST 'repos/{owner}/{repo}/git/refs' \
  -f ref="refs/tags/$tag" -f sha="$(git rev-parse HEAD)"
```

自建发行版时，在构建前更新 `release-versions.json`，将同一签名种子载入环境变量。对最终分发的制品生成签名。以下示例复用已有 Web 构建产物。

```sh
export PROBEX_RELEASE_PUBLIC_KEY="$(go run scripts/sign-release.go public-key)"
bash scripts/build-go.sh
go run scripts/sign-release.go sign dist/SHA256SUMS > dist/release-signatures.json
```

未内置公钥的构建无法安装自动更新。更换签名密钥时，需通过原部署渠道为现有安装分发新的可信版本。
