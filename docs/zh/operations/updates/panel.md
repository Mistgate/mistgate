---
title: 更新面板
description: VPS 上的面板在签名验证通过时会自行安装较新的正式版本，若未能启动则自行回退。
---

## 更新面板

本节介绍 VPS 面板。[Cloudflare 版](nodes.md#在-cloudflare-版中)的面板通过 `mistgate edge deploy` 更新。

更新页面会在启动时检查 `Mistgate/mistgate` 在面板[发布渠道](channels.md#发布渠道)中的最新版本，此后每 10 分钟检查一次（与节点发布包的检查频率相同）。有新的已签名版本时，所有非更新页面都会显示一个包含版本号的小卡片。可以将卡片折叠为标记，或关闭卡片直到出现更新版本。选择**检查 GitHub**可立即检查（最近 3 分钟内执行过检查时会直接使用缓存结果，以便将未认证的 GitHub 配额留给发布包下载）。

**更新面板**会先打开一个窗口：说明会发生什么（面板重启约一分钟；节点和用户连接继续工作；新版本无法启动时面板会自动回退），以及备份。如果已设置[备份到 Cloudflare R2](../backups.md)，窗口会显示上次备份并提供**立即备份**；否则提供设置链接。**保存到这台电脑**会下载名为 `mistgate-backup-<面板>-<版本>-<日期>.tar.gz.age` 的加密备份：有恢复密钥时用它加密，否则用你为该文件设置的密码加密。**更新**不会等待备份，除非 R2 备份正在进行。

仅当发布版本包含 `panel-manifest.json` 和 `panel-manifest.sig`、签名通过编译进此面板的发布密钥验证（`release.pub` 不计入：面板服务用户可以写入该文件）、清单未过期且构建时间晚于当前面板时，才可以安装面板发布版本。发布版本按构建时间而不是版本字符串排序：如果面板是从标签之后的提交构建的（例如 `v0.1.6-3-gabc1234`），则不会将 `v0.1.6` 视为更新，因此也不会向已执行相应数据库迁移的面板提供降级版本。没有此类清单的发布版本会显示「没有使用此面板的发布密钥签名，无法安装」；清单过期的发布版本会显示为已过期，直到重新签名。卡片会显示发布版本构建日期和适用于此服务器的二进制 SHA-256。**更新面板**会提交该版本和 SHA-256；如果此时最新的已签名发布版本已不同，面板会拒绝更新。

面板以 root 身份运行并由 systemd 管理时，可以自动安装更新。使用非特权服务用户（例如 `mistgate`）运行的面板可以使用下面固定的 root 辅助程序；HTTP 面板本身仍以非特权用户运行。无论哪种情况，所有者都必须重新验证，并且必须先完成当前节点滚动更新。面板会将所选渠道、已确认的版本和 SHA-256 写入 `<data-dir>/panel-update.request`，然后启动辅助程序（root 面板使用临时 systemd 单元 `mistgate-panel-update-<time>.service`，其他面板使用 `mistgate-panel-update.service`）。请求只能缩小辅助程序可以安装的范围。辅助程序会使用编译进已安装二进制的密钥自行验证发布版本的面板清单，确认清单中的版本和 SHA-256 与已确认内容完全相同且构建时间更新，下载二进制并检查大小、SHA-256 和 ELF 架构。只有全部检查通过后，辅助程序才会停止面板、备份数据目录、替换二进制并重新启动面板。

辅助程序允许的发布渠道来自 root 所有的 `/etc/mistgate/panel-update-channel` 文件。全新安装仅在策略文件不存在时，才会根据安装器的 `--channel` 创建该文件（默认 `stable`）。如果文件不存在，辅助程序按 `stable` 处理，因此现有稳定版安装无需迁移。更新页面把渠道选择保存在面板数据库中；重新验证保护该设置，但不会让 `mistgate` 进程有权写入 root 策略文件。面板会把所选渠道、已确认版本和 SHA-256 写入 `panel-update.request`。如果所选渠道与允许渠道不同，更新页面只会在面板卡片上以状态的形式说明一次，并附上用于修改允许渠道的 root 命令（没有“更新”按钮，也不会反复报错），辅助程序自身也会以 `panel_update_channel_not_allowed` 拒绝。该文件必须是 root 所有、组和其他用户不可写的普通文件，内容为一个词（`stable`、`testing` 或 `dev`），且位于 root 所有、其他用户不可写的目录中；其他情况（包括符号链接）都会以 `panel_update_channel_config_invalid` 拒绝，页面会显示替换该文件的命令。当前使用 Testing 或 Development 的安装不会被静默切换：在所有者运行该命令之前，它们的更新会等待，而现有稳定版安装无需任何操作即可继续更新。

新面板必须在 systemd 未重启它的情况下持续运行 45 秒（设置为 `Restart=on-failure` 时，几秒后的崩溃只会显示为重启）。否则，辅助程序会停止新面板、恢复旧二进制和数据备份（包括原始文件所有权），再启动旧面板。更新成功后，旧二进制会保留为 `<binary>.prev`；数据快照会保存在数据目录旁边，路径为 `<data-dir>.panel-update-backup.tar.gz`。如果辅助程序在未替换面板的情况下退出（检查或下载失败），更新页面会在几秒内显示更新未完成；随后可以重新开始滚动更新或其他更新。`journalctl -u 'mistgate-panel-update*'` 会说明原因。

面板停止后、首次运行新二进制之前，会创建数据备份。如果新面板未能通过 45 秒检查，可能已升级的数据库会被该备份替换，因此旧二进制不会在不兼容的数据库结构上运行；新面板在这几秒内写入的内容会丢失。以后如需手动回滚，请停止面板，从 `<data-dir>.panel-update-backup.tar.gz` 恢复数据目录，放回 `<binary>.prev` 并启动面板；更新后所做的所有更改都会丢失。

如果更新过程中断电，服务器会在下次启动时、面板启动之前自行完成收尾：新版本若已运行满一分钟则保留，否则恢复之前的二进制文件和数据备份。如果在新版本运行的第一分钟内断电，更新会被撤销，需要重新开始。

这项保护从 v0.2.4-dev.4 开始提供，并从下一次更新起生效：升级到 v0.2.4-dev.4 本身由之前的版本执行，它还不具备此功能。无需修改服务文件。

如果辅助程序中断而服务器仍在运行，恢复会在下次启动时，或面板下一次请求辅助程序时开始。如需立即开始，请以 root 身份运行：

```sh
systemctl start mistgate-panel-update-recover.service
journalctl -u mistgate-panel-update-recover.service
```

如果没有未完成的更新，该命令不会改变任何内容。该服务在 v0.2.4-dev.4 或更高版本第一次执行更新时出现；在此之前，systemd 会提示没有这个单元。

从服务器上移除面板之前，请在服务文件仍存在时停用该服务，否则 systemd 中会留下两个指向已删除文件的链接：

```sh
systemctl disable mistgate-panel-update-recover.service
```

## 为非 root 面板服务启用更新

对于使用 `User=mistgate` 的 systemd 面板单元，请安装由 root 所有的辅助单元及其受限 PolicyKit 规则。该规则只允许此账户启动 `mistgate-panel-update.service`；不会授予通用 systemd 控制权限或 root shell。面板单元可以保留 `NoNewPrivileges=yes`。辅助单元只会更新标准目录结构：二进制 `/usr/local/bin/mistgate`、数据目录 `/var/lib/mistgate` 和服务 `mistgate.service`。如果非 root 面板安装在其他位置，选择**更新面板**时会显示包含这些路径的错误；请手动更新。

如需明确允许其他渠道，请以 root 身份运行面板显示的命令。以下命令将允许渠道设为 Development：

```sh
sudo sh -c 'install -d -o root -g root -m 0755 /etc/mistgate && tmp=$(mktemp /etc/mistgate/.panel-update-channel.XXXXXX) && printf "%s\n" dev > "$tmp" && chmod 0644 "$tmp" && mv -f "$tmp" /etc/mistgate/panel-update-channel'
```

```sh
install -o root -g root -m 0644 deploy/systemd/mistgate-panel-update.service /etc/systemd/system/mistgate-panel-update.service
install -o root -g root -m 0644 deploy/polkit/60-mistgate-panel-update.rules /etc/polkit-1/rules.d/60-mistgate-panel-update.rules
```

加载辅助单元前请先检查它。其 `ExecStart` 必须指定已安装的二进制、数据目录和面板单元。默认面板单元为 `mistgate.service`；如果你的单元名称不同，请在面板中将 `--update-service` 和辅助单元中的 `--service` 设为相同值。将 `ReadWritePaths` 设为数据目录的父目录和二进制所在目录；回滚时，辅助程序需要使用父目录原子重命名数据目录。如果服务用户不是 `mistgate`，请在 PolicyKit 规则中将 `subject.user` 改为该账户的准确名称。两个文件都应归 root 所有，且面板用户不能写入。

```sh
systemctl daemon-reload
systemctl show --property=LoadState --value mistgate-panel-update.service
```

最后一条命令应输出 `loaded`。主机还必须安装 PolicyKit，并运行其授权服务，才能允许面板用户启动辅助程序。辅助程序由面板按需启动，不应手动启用或启动。如果面板提示无法安排更新，请用 `journalctl -u mistgate-panel-update.service` 检查结果。

## 早期构建和手动更新

`0.1.0-<commit>` 等早期提交构建版本早于面板更新程序：它们可以显示发布版本，但无法安装。请按照下方手动步骤，使用 [GitHub Releases](https://github.com/Mistgate/mistgate/releases/latest) 中当前稳定发布版本对应的二进制替换一次。较新的构建版本可从**设置 → 系统**更新：先选择**检查 GitHub**，然后在有新版本时选择**更新面板**。

对于非 systemd 安装、使用自有密钥构建的面板，或手动更新的备用方式：

1. 使用包含相同发布密钥的二进制。如果面板编译进的密钥与 `<data-dir>/release.pub` 不同，在运行 `mistgate release trust-key` 前，面板不会信任任何发布包（参见[发布版本和签名](../releases.md)）；不包含密钥的构建仍使用 `release.pub` 检查节点发布包，但无法安装面板发布版本。
2. 节点滚动更新期间不要更新面板：请先暂停或等待其完成。步骤中途重启会暂停滚动更新（「更新步骤期间面板重启」）。
3. 将新二进制复制到已安装二进制旁边，然后停止面板、备份数据目录、替换二进制并再次启动。以下使用[安装面板](../../getting-started/install-panel.md)中的标准路径：二进制为 `/usr/local/bin/mistgate`，systemd 单元为 `mistgate.service`；请按需替换为自己的名称：

```sh
scp mistgate-linux-amd64 panel.example.com:/usr/local/bin/mistgate.new
# 在面板服务器上以 root 身份运行
systemctl stop mistgate
tar czf /root/mistgate-backup-$(date +%F).tgz -C /var/lib mistgate
mv /usr/local/bin/mistgate.new /usr/local/bin/mistgate
chmod 0755 /usr/local/bin/mistgate
systemctl start mistgate
journalctl -u mistgate -n 50
```

4. 面板启动时会迁移数据库；不需要其他操作。日志中的 `mistgate starting` 会显示新版本；更新页面上的**此面板**和 `mistgate version` 也会显示版本。

重启前后会发生以下情况：

- 节点 Agent 会自行重新连接（重试间隔逐渐增加，从 1 秒到 60 秒）。面板停止期间，协议配置会继续运行。
- 启动后的前 90 秒内，面板不会打开「节点无法连接」告警。
- 管理员会话会在重启后保留。

> **警告：** 数据库迁移只会向前执行。旧版面板二进制不保证能与新版迁移过的数据库兼容。如需回滚，请停止面板，从更新前的备份恢复数据目录，放回旧二进制并启动面板。备份之后所做的更改都会丢失。

## 后续步骤

- [面板加密备份](../backups.md)：更新前先备份到 Cloudflare R2。
- [渠道与旧 Agent](channels.md)：面板能看到哪个渠道。
- [更新节点](nodes.md)：先更新面板，再更新节点。
