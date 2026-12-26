---
title: Updating the panel
description: A panel on a VPS installs a newer official release by itself when the signature verifies, and returns by itself if it did not start.
meta:
  Downtime: about a minute
  Nodes and people: keep working
  Check: 45 seconds without restarts
---

- **The panel sees the release.** It checks the newest release of its channel at start and every ten minutes. The owner sees a card with the version number.
- **Only the signed.** A release can be installed only when it carries a panel manifest whose signature verifies under the key stamped into this panel.
- **It returns by itself.** If the new panel did not run for 45 seconds without restarts, the previous binary and the copy of the data come back.

*Step by step*

## Update the panel

This section is about a VPS panel. A panel on the [Cloudflare edition](nodes.md#on-the-cloudflare-edition) is updated with `mistgate edge deploy`.

The Updates page checks the newest release of `Mistgate/mistgate` on the panel's [release channel](channels.md#release-channels) at startup and every ten minutes (the same pace as the node bundle). When a newer signed release is out, the owner sees a small card with its version on every page except Updates. It can be collapsed to a pill, or closed until a newer version appears. **Check GitHub** checks at once (a check made in the last three minutes is answered from memory, which keeps the unauthenticated GitHub quota for the bundle download).

**Update panel** first opens a window: what happens (the panel restarts for about a minute; nodes and people's connections keep working; it goes back by itself if the new version does not start) and a backup. When [backups to Cloudflare R2](../backups.md) are set up, the window shows the last one and offers **Back up now**; otherwise a link sets them up. **File on this computer** downloads an encrypted backup named `mistgate-backup-<panel>-<version>-<date>.tar.gz.age`: to your recovery key when there is one, else with a passphrase you make up for that file. **Update** never waits for a backup except one to R2 that is still running.

A release can be installed only when it carries `panel-manifest.json` and `panel-manifest.sig`, the signature verifies under the release key compiled into this panel (`release.pub` does not count: the panel's service user can write it), the manifest has not expired, and its build time is newer than this panel's. Releases are ordered by that build time, not by the version string: a panel built from a commit after the tag (for example `v0.1.6-3-gabc1234`) never sees `v0.1.6` as an update, so it is never offered a downgrade onto a database it already migrated. A release without such a manifest is shown as "not signed with this panel’s release key: it cannot be installed"; one whose manifest expired, as expired until it is signed again. The card shows the release's build date and the SHA-256 of the binary for this server. **Update panel** sends exactly that version and SHA-256, and the panel refuses if the latest signed release is another one by then.

Automatic installation is available to a root panel under systemd. A panel running as an unprivileged service user such as `mistgate` can use the fixed root helper below; the HTTP panel stays unprivileged. In either case, the owner must confirm with a fresh step-up, and an active node rollout must finish first. The panel writes the selected channel, confirmed version and SHA-256 to `<data-dir>/panel-update.request` and starts the helper (a transient systemd unit `mistgate-panel-update-<time>.service` for a root panel, `mistgate-panel-update.service` otherwise). The request can only narrow what the helper installs. The helper verifies the release's panel manifest itself with the key compiled into the installed binary, requires it to name exactly the confirmed version and SHA-256 and a build newer than its own, downloads the binary and checks its size, SHA-256 and ELF architecture. Only then does it stop the panel, back up its data directory, replace the binary and start the panel.

The helper's allowed release channel comes from the root-owned `/etc/mistgate/panel-update-channel` file. A fresh install creates it from the installer `--channel` (default `stable`) only if no policy file already exists. If the file is missing, the helper uses `stable`, so existing stable installations need no migration. The Updates page stores its channel choice in the panel database; step-up protects that setting but does not let the `mistgate` process write the root policy. The panel writes the selected channel, confirmed version and SHA-256 to `panel-update.request`. If the selected and allowed channels differ, the Updates page says so once, as the state of the panel card with the root command to change the allowed channel (no Update button, no repeated errors), and the helper refuses on its own with `panel_update_channel_not_allowed`. The file must be a regular file owned by root, not writable by group or others, holding one word (`stable`, `testing` or `dev`), in a directory owned by root that others cannot write; anything else, a symbolic link included, is refused with `panel_update_channel_config_invalid` and the page shows the command that replaces the file. Existing Testing or Development installations are not silently moved: their update waits until the owner runs that command, while an existing stable installation keeps updating without any action.

The new panel must stay active for 45 seconds without systemd restarting it (with `Restart=on-failure`, a crash a few seconds in shows only as a restart). Otherwise the helper stops it, puts back the previous binary and the data backup, including the original file ownership, and starts the previous panel. On success the previous binary is kept as `<binary>.prev`; the data snapshot is kept next to the data directory as `<data-dir>.panel-update-backup.tar.gz`. If the helper ends without replacing the panel (a failed check or download), the Updates page shows within seconds that the update did not finish, and a rollout or another update can start again; `journalctl -u 'mistgate-panel-update*'` says why.

The data backup is taken while the panel is stopped, before the new binary first runs. If the new panel fails its 45-second check, the database it may already have migrated forward is replaced by that backup, so the previous binary never runs on a schema it does not know; whatever the new panel wrote in those seconds is lost. To go back later by hand, stop the panel, restore the data directory from `<data-dir>.panel-update-backup.tar.gz`, put `<binary>.prev` back and start it; everything changed since the update is lost.

If the power goes during an update, the server finishes it at the next boot, before the panel starts: it keeps the new version if that has already run for a minute, otherwise it puts back the previous binary and the copy of the data. If the power goes within the new version's first minute, the update is undone and has to be started again.

This protection exists since v0.2.4-dev.4 and works from the next update on: the update to v0.2.4-dev.4 itself is done by the version before it, which cannot do this. No unit files need to be changed.

If the helper was cut off while the server kept running, the recovery starts at the next boot or at the panel's next request to the helper. To start it at once, as root:

```sh
systemctl start mistgate-panel-update-recover.service
journalctl -u mistgate-panel-update-recover.service
```

With no unfinished update the command changes nothing. The service appears with the first update done by v0.2.4-dev.4 or later; before that systemd answers that there is no such unit.

Before you remove the panel from a server, disable this service while its file is still there. Otherwise two links to a deleted file stay in systemd:

```sh
systemctl disable mistgate-panel-update-recover.service
```

*A service without root*

## Enable updates for a non-root panel service

For a systemd panel unit with `User=mistgate`, install the root-owned helper unit and its narrow PolicyKit rule. The rule allows that account to start only `mistgate-panel-update.service`; it does not grant general systemd control or a root shell. The panel unit can keep `NoNewPrivileges=yes`. The helper unit updates only the standard layout: the binary `/usr/local/bin/mistgate`, the data directory `/var/lib/mistgate` and the service `mistgate.service`. A non-root panel installed elsewhere refuses **Update panel** with an error that names these paths; update it by hand.

To allow a different channel deliberately, run the command shown by the panel as root. For example, this sets the allowed channel to Development:

```sh
sudo sh -c 'install -d -o root -g root -m 0755 /etc/mistgate && tmp=$(mktemp /etc/mistgate/.panel-update-channel.XXXXXX) && printf "%s\n" dev > "$tmp" && chmod 0644 "$tmp" && mv -f "$tmp" /etc/mistgate/panel-update-channel'
```

```sh
install -o root -g root -m 0644 deploy/systemd/mistgate-panel-update.service /etc/systemd/system/mistgate-panel-update.service
install -o root -g root -m 0644 deploy/polkit/60-mistgate-panel-update.rules /etc/polkit-1/rules.d/60-mistgate-panel-update.rules
```

Review the helper unit before loading it. Its `ExecStart` must name the installed binary, data directory and panel unit. The default panel unit is `mistgate.service`; if yours differs, set `--update-service` on the panel and `--service` in the helper unit to the same value. Set `ReadWritePaths` to the data directory's parent and the binary's directory; the helper needs the parent to atomically rename the data directory during rollback. If the service user is not `mistgate`, change `subject.user` in the PolicyKit rule to that exact account. Keep both files owned by root and not writable by the panel user.

```sh
systemctl daemon-reload
systemctl show --property=LoadState --value mistgate-panel-update.service
```

The last command should print `loaded`. The host also needs PolicyKit installed and its authorization service running for the panel user to start the helper. The helper is started on demand by the panel and should not be enabled or started manually. Check its result with `journalctl -u mistgate-panel-update.service` if the panel reports that an update could not be scheduled.

*By hand*

## Early builds and manual updates

Early commit builds such as `0.1.0-<commit>` predate the panel updater: they can show a release but cannot install it. Replace such a binary once with the matching asset of the current stable release from [GitHub Releases](https://github.com/Mistgate/mistgate/releases/latest), with the manual steps below. Later builds update from **Settings → System**: press **Check GitHub**, then **Update panel** when a newer release appears.

For a non-systemd installation, a panel built with your own key, or a manual fallback:

1. Use a binary with the same release key. A panel whose compiled-in key differs from `<data-dir>/release.pub` trusts no bundle until you run `mistgate release trust-key` (see [Releases and signing](../releases.md)); a build without a key keeps using `release.pub` for bundles but cannot install panel releases.
2. Do not update the panel while a rollout is running: pause it or let it finish. A restart in the middle of a step pauses the rollout ("the panel restarted during a step").
3. Copy the new binary next to the installed one, then stop the panel, back up the data directory, replace the binary and start it again. Here the binary is `/usr/local/bin/mistgate` and the systemd unit is `mistgate.service`, as in [Install the panel](../../getting-started/install-panel.md); use your own names:

```sh
scp mistgate-linux-amd64 panel.example.com:/usr/local/bin/mistgate.new
# on the panel server, as root
systemctl stop mistgate
tar czf /root/mistgate-backup-$(date +%F).tgz -C /var/lib mistgate
mv /usr/local/bin/mistgate.new /usr/local/bin/mistgate
chmod 0755 /usr/local/bin/mistgate
systemctl start mistgate
journalctl -u mistgate -n 50
```

4. The database is migrated when the panel starts; nothing else is needed. The log line `mistgate starting` shows the new version, and so do **This panel** on the Updates page and `mistgate version`.

What happens around the restart:

- The node agents reconnect by themselves (they retry with a growing pause of 1 to 60 seconds). Their profiles keep running while the panel is away.
- During the first 90 seconds after the start, the panel opens no "Node is unreachable" alert.
- Admin sessions survive the restart.

> **Warning:** Migrations only go forward. An older panel binary is not guaranteed to work with a database a newer one has migrated. To go back, stop the panel, restore the data directory from the backup taken before the update, put the old binary back and start it. Changes made after the backup are lost.

*Next*

## Next steps

- [Encrypted panel backups](../backups.md): A backup to Cloudflare R2 before the update.
- [Channels and old agents](channels.md): Which channel the panel sees.
- [Updating nodes](nodes.md): Nodes are updated after the panel.
