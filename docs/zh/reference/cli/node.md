---
title: "节点 Agent 命令"
description: "mistgate-node 的所有命令及其标志、环境变量和默认值。"
meta:
  二进制文件: "mistgate-node"
  帮助: "<command> -h"
---

*命令列表*

## mistgate-node

| 命令 | 功能 |
|---|---|
| `enroll` | 使用一次性令牌换取节点证书，或离线注册第一个订阅主机。 |
| `set-panel` | 保存新的面板连接地址，供 Agent 切换使用。 |
| `install` | 写入加固配置的 systemd 单元，并启用和启动它。 |
| `run` | 在前台运行 Agent。 |
| `cleanup-net` | 移除 Agent 的隧道接口、WARP 路由和 nftables 表。 |
| `awg prepare-kernel` | 安装 AmneziaWG 内核模块。 |
| `awg fix-source` | 修复在部分内核上无法构建的模块源码。 |
| `host enable-security-updates` | 开启自动安全更新（Debian 和 Ubuntu）。 |
| `version` | 显示版本、构建时间和发布密钥指纹。 |

`enroll` 和 `run` 都使用 `--state-dir`；两者必须指定同一目录。退出代码：成功为 0，错误为 1，用法错误为 2；节点尚未注册时 `run` 返回 78（此时 systemd 不会重启 Agent）。

在添加节点时，面板会显示完整的安装命令：

```sh
chmod +x /root/mistgate-node && /root/mistgate-node enroll --panel panel.example.com:443 --sni <secret name> \
  --ca-sha256 <fingerprint> --token <one-time token> && /root/mistgate-node install
```

*命令*

## mistgate-node enroll

| 标志 | 环境变量 | 默认值 | 含义 |
|---|---|---|---|
| `--panel` | `MISTGATE_PANEL` | none | 面板地址，格式为 `host:port`。 |
| `--sni` | `MISTGATE_AGENT_SNI` | none | 面板 Agent 接入端点的私密 TLS 名称。 |
| `--ca-sha256` | `MISTGATE_CA_SHA256` | none | 面板 CA 证书的 SHA-256 指纹（64 位十六进制数字）。Agent 只凭此指纹信任面板。 |
| `--token` | `MISTGATE_ENROLL_TOKEN` | none | 一次性注册令牌。使用环境变量可避免令牌出现在进程列表中。 |
| `--token-stdin` | none | off | 改为从 stdin 读取令牌（单行，最多 256 字节）：令牌不会出现在进程列表或 shell 历史记录中。不能与 `--token` 或 `MISTGATE_ENROLL_TOKEN` 同时使用。 |
| `--state-dir` | `MISTGATE_NODE_STATE_DIR` | `/var/lib/mistgate-node` | 状态目录。 |
| `--force` | none | off | 替换现有身份。 |
| `--resume-key` | none | off | 在状态目录中将新私钥保存在 `enroll-pending.pem`，直到注册成功；下次尝试时继续使用该密钥，以便重试中断的注册：10 分钟内使用相同令牌和密钥重复请求时，面板会返回相同证书。与 `--force` 一起使用时会生成新密钥。 |
| `--offline-csr` | none | off | 离线注册第 1 步：在 `enroll-pending.pem` 中保存新密钥（或复用已有的），并以一行 `csr=<base64 DER>` 输出其证书请求。 |
| `--offline-finish` | none | off | 离线注册第 2 步：从 stdin 读取一行 JSON，包含链接地址和订阅主机角色（`{"link_url":…,"sub_host":{"names":[…],"path":…,"site_name":…}}`，不放在命令行中），然后读取节点证书和面板 CA 证书（PEM），与待用密钥一起保存。角色带站点名称时输出站点证书的 `pin=<sha256>`。 |
| `--node-id` | none | none | 与 `--offline-finish` 一起使用：面板分配的节点 id。 |

必须提供 `--panel`、`--sni`、`--ca-sha256` 和令牌（`--token`、`MISTGATE_ENROLL_TOKEN` 或 `--token-stdin`）；缺少任一项时，`enroll` 都会以 2 退出。令牌只能使用一次，并且必须在面板显示的有效期内使用（默认一小时）。面板的 [SSH 安装](../../getting-started/ssh-install.md)会通过 SSH 使用相同的 `enroll` 和 `install` 命令，令牌通过 stdin 传入，并带有 `--token-stdin --resume-key`。成功后会显示节点 ID 和下一步：

```text
enrolled as nod_… with panel.example.com:443; state in /var/lib/mistgate-node
next: mistgate-node install   (or, in the foreground: mistgate-node run)
```

离线注册用于面板的第一个订阅主机：它此时还连不到 NAT 后的面板。面板的 SSH 安装会自己执行这两步：读取 `--offline-csr` 的请求、签发证书，并通过 stdin 把角色行和证书交给 `--offline-finish`；它只读回 `pin=` 一行。之后该节点是只通过链接连接、带订阅主机角色的 agent。`--offline-csr` 与 `--offline-finish` 互斥，也不能与 `--token`、`--token-stdin`、`--panel`、`--sni`、`--link-url` 同用；`--offline-finish` 需要 `--node-id` 和 `--ca-sha256`。CA 必须具有 `--ca-sha256` 指纹，证书必须属于待用密钥。带 `--force` 时两步都会替换已有身份。见[订阅主机](../../guide/subscription-host.md)。

*命令*

## mistgate-node set-panel

| 标志 | 环境变量 | 默认值 | 含义 |
|---|---|---|---|
| `--link-url` | none | none | 面板的新连接地址，`wss://host/<secret-prefix>/`。必填。 |
| `--state-dir` | `MISTGATE_NODE_STATE_DIR` | `/var/lib/mistgate-node` | 状态目录。 |

把该地址保存到 `agent.json`，作为下次尝试的地址；节点必须已注册。重启后，Agent 会轮流尝试新地址和当前地址。HelloAck 后不到 2 分钟就结束的链接会话会触发回退；切换 7 天后首次持续 2 分钟的会话会让 Agent 忘掉旧地址。

面板只向通过链接注册的节点下发新的 WebSocket 地址。mTLS 节点可在保留 mTLS 的同时经订阅主机连接。仅在手动尝试 WebSocket 链接时需要在本地执行 `set-panel`；连接失败时，节点可返回 mTLS 并恢复已配置的 `--link-url`。

*命令*

## mistgate-node install

仅限 Linux；注册后以 root 身份运行。

| 标志 | 环境变量 | 默认值 | 含义 |
|---|---|---|---|
| `--state-dir` | `MISTGATE_NODE_STATE_DIR` | `/var/lib/mistgate-node` | 状态目录；必须与 `enroll` 使用的目录相同。 |
| `--bin` | none | `/usr/local/bin/mistgate-node` | 二进制文件的存放位置。如果当前运行的二进制文件位于其他位置，则会复制到此处。 |
| `--no-start` | none | off | 写入并启用单元，但不启动它。 |

此命令会写入 `/etc/systemd/system/mistgate-node.service`，然后运行 `systemctl daemon-reload`、`enable` 和 `restart`。该单元会：

- 以 root 身份运行 Agent，仅授予两项能力（网络管理和绑定低端口），并将系统设为只读，但状态目录、二进制文件所在目录（供自更新使用）、`/etc/sysctl.d` 和 `/etc/systemd/journald.conf.d` 除外；
- 根据服务器 RAM 设置内存限制；
- Agent 发生故障后 5 秒重启，但退出代码为 78 时不重启；
- 每次启动前，若新更新导致程序反复崩溃，则恢复之前的二进制文件；每次停止后都会运行 `cleanup-net`。

替换为新二进制文件后再次运行 `install`，即可手动更新节点（参见[更新](../../operations/updates.md)）。路径只能包含字母、数字和 `_ . / -`。

*命令*

## mistgate-node run

在前台运行 Agent，也就是执行服务单元的操作；可用于不通过 systemd 试运行 Agent。

| 标志 | 环境变量 | 默认值 | 含义 |
|---|---|---|---|
| `--state-dir` | `MISTGATE_NODE_STATE_DIR` | `/var/lib/mistgate-node` | 状态目录。 |
| `--log-level` | `MISTGATE_LOG_LEVEL` | `info` | 可选值为 `debug`、`info`、`warn` 或 `error`。 |
| `--log-format` | `MISTGATE_LOG_FORMAT` | `text` | 可选值为 `text` 或 `json`。日志写入 stderr。 |

状态目录中没有身份时，命令以 78 退出；面板将节点退役时，以 0 退出。

*命令*

## mistgate-node cleanup-net

移除 Agent 的隧道接口、隧道 nftables 表，以及 WARP 设备、路由、规则和表（如果存在）。不需要状态目录或面板。服务单元每次停止后都会运行此命令；Agent 启动时会重新创建这些内容。

Agent 为 [IPv6 入口](../../guide/nodes/entries.md#ipv6-入口)保留的 IPv6 地址在停止、重启和更新后仍会保留。`--ipv6-addresses` 会一并移除它们，但只限 Agent 自己添加的地址（记录在状态目录的 `ipv6-owned.json` 中，`--state-dir`），绝不动主机自带的地址；用于手动清理服务器。

*命令*

## mistgate-node awg prepare-kernel

在节点上安装 AmneziaWG 内核模块。仅限 Linux，以 root 身份运行。默认的用户态后端无需内核模块。

```sh
mistgate-node awg prepare-kernel          # 输出计划，不执行任何操作
mistgate-node awg prepare-kernel --yes    # 执行命令
```

| 标志 | 默认值 | 含义 |
|---|---|---|
| `--yes` | off | 执行命令。不带此标志时只显示计划。 |
| `--verify-only` | off | 只检查已安装的模块（已加载、接口版本正确、已配置为在启动时加载）。 |
| `--status-file` | none | 将进度和结果写入此文件（面板要求 Agent 准备模块时使用）。 |
| `--timeout` | `45m` | 本次运行的最长时限。 |

它会使用 apt 安装软件包（非交互式；如其他包管理器持有锁，最多等待 30 分钟）。支持 Debian 和 Ubuntu；不支持容器；必须关闭 Secure Boot 并使用 systemd。参见 [AmneziaWG](../../guide/amneziawg.md)。

*命令*

## mistgate-node awg fix-source

当 AmneziaWG 模块源码是已知会在部分内核上导致构建失败的文件时，对其进行修复。仅限 Linux，以 root 身份运行。

```sh
mistgate-node awg fix-source --check    # 只报告，不做修改
mistgate-node awg fix-source            # 修复
```

它检查 `/usr/src/amneziawg-*/compat/compat.h`。已知有问题的文件只有在结果恰好是预期文件时才会被替换（通过临时文件和重命名）；正常的文件报告为 `ok`；其他任何文件保持原样，并附上其 sha256 的前 12 个字符。如果有文件仍需修复或不被认识，退出码为 1，否则为 0。更新任务和 `awg prepare-kernel` 会自行完成这一步；参见[内核更新在构建 AmneziaWG 模块时失败](../../operations/troubleshooting.md#内核更新在构建-amneziawg-模块时失败)。

*命令*

## mistgate-node host enable-security-updates

开启自动安全更新。仅限 Linux，以 root 身份运行。需要时安装 `unattended-upgrades`，并启用 APT 的周期性设置和 apt-daily 定时器；不会安装升级，也不会重启。不带 `--yes` 时只说明将做的更改。`--status-file` 把进度写入文件（诊断的修复**开启安全更新**运行此命令时，Agent 用它跟踪进度），`--timeout` 限制运行时间（默认 `20m`）。参见[修复](../../operations/health/doctor.md#修复)。

*命令*

## mistgate-node version

显示 `mistgate-node <version>`、`built <unix time>`，以及 `release key <fingerprint>` 或 `release key none (unsigned build: update by hand)`。

## 后续阅读

- [面板命令](panel.md)：面板的命令
- [配置](../configuration.md)：节点 Agent 的标志和状态目录
- [命令行](../cli.md)：返回概览
