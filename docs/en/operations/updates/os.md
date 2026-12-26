---
title: Server operating system
description: Which servers wait for a new kernel, a reboot or security updates, without a login to each of them.
meta:
  Systems: Debian and Ubuntu with systemd
  Reads: every six hours
  Cloudflare edition: has no such layer
---

- **Reads, does not touch.** The node agent reads everything on the server itself, from package lists already on disk, and changes nothing.
- **The state is about security.** Green when no security update waits and no reboot is due, even if ordinary packages wait.
- **The node decides on the reboot.** The node decides whether a reboot is safe, and the panel cannot override its answer.

*The Server systems layer*

## Server operating system

![The Server systems tab: de1 waits for 12 updates and a reboot, they are installed, and it is up to date on the new kernel](../../../images/readme/os.webp)

The **Server systems** tab of the Updates page shows the operating system of every server: this panel's own server first, then each node. It answers which servers wait for a new kernel, a reboot or security updates, without a login to each of them.

| Column | What it shows |
|---|---|
| Server | The node (or **This panel's server**) and how many people are online on it. |
| System | The distribution and its version. |
| Kernel | The running kernel and, when a newer one is installed, the one a reboot would start. |
| Updates | How many packages wait and how many of them are security updates, and how old the server's package lists are. With no security update, the column says **No security updates** and, beside it in a quiet line, how many ordinary updates wait ("18 ordinary updates"). |
| State | **Security up to date** (green), **Security updates** (amber), **Reboot needed** (amber), **Update failed** (red), **Updating…**, **Offline**, **Not available** or **Not read yet**. |

The state is about security and the reboot. A server with no security update waiting and no reboot due is green, **Security up to date** (**Up to date** when nothing at all waits), even when ordinary packages (everything that is not a security update) wait: those are the note beside the count, not the state, so the page can look all good. Amber is for security updates waiting and for a reboot that is due; red is for a failure. The line above the table adds up the same: how many servers need a reboot, how many have security updates, or "Security is up to date on every server" with the number of servers that have ordinary updates waiting.

Under a row the page names what needs a hand: why a reboot is needed (a new kernel, or the packages that ask for it), packages held back, interrupted installs, automatic security updates switched off or not installed, another package manager running at the moment, and a new kernel for which the AmneziaWG module is not built yet. On a container the kernel is the provider's, and the row says so.

How it is read:

- The node agent reads it on the server itself, from the package lists already on disk and a simulated upgrade (`apt-get -s`). It does not contact the package mirrors, does not run `apt update` and changes nothing on the server. The counts are therefore as fresh as the lists: "lists: 9 days ago" means the server has not refreshed them for nine days, and a server with no lists at all asks for one `apt update` by hand.
- The agent reads in full every six hours, and sooner when something on the server changed (a package installed, the lists refreshed, a reboot); it sends the result when it connects. A connected node whose last reading is older than 18 hours shows **Not read yet**.
- It works on Debian and Ubuntu with systemd. Other systems, and nodes whose agent is older than this feature, show **Not available** with the reason.
- The panel's own server is read only when the panel runs as root; otherwise the row says to check it by hand.

The status lists up to 32 pending security package names and marks names that have remained pending for more than two days while automatic updates are enabled. After `unattended-upgrade`, the node retries security packages it still sees in its own simulation, including any required new dependencies, and reports a failed retry without failing the job. When apt holds its lock, the status names the holder process and shows when it started.

From this tab the panel can install security updates or all packages, or reboot one node; see [Update one server's system](#update-one-servers-system). A fleet OS rollout can update 1–20 nodes: its canary has the fewest people online, then the fewest inbounds; later batches contain 1–5 nodes (default 1). Ordinary package updates use mode `all`; the panel's own server remains out of scope and must be updated by hand. The Cloudflare edition does not have this tab. The MCP tool `os_updates_status` returns the same stored readings and the last OS update; it never contacts a node.

*One server*

## Update one server's system

An owner can install security updates on one server, or reboot it, from the panel: on the node's **Server** tab (the **Operating system** card) or in the node's row of the **Server systems** tab. The panel asks for a fresh confirmation first, as for every change that runs as root on a node.

| Button | What it does |
|---|---|
| **Install security updates…** | Installs what the distribution calls security updates (`unattended-upgrade`). The window has a switch, **Reboot if required**, on by default (recommended): on, the server is rebooted after the install when a reboot is needed; off, it only installs, and the server shows **Reboot needed** until you reboot it. |
| **Reboot…** | Reboots the server and installs nothing. |
| **Check for updates** | Refreshes the server's package lists (`apt-get update`) so the counts are current. Installs and reboots nothing. Once per server in 30 minutes, three servers at a time. |

The confirmation window says what will happen: how many packages wait and how many of them are security updates, whether a new kernel is waiting, whether a reboot is already needed, how many people are online on the server, and that they are disconnected while it reboots (usually about two minutes) and reconnect by themselves. It warns about what makes the server refuse: `unattended-upgrades` set to reboot by itself, an AmneziaWG module that is not built for the new kernel, half-installed packages. Old kernels stay installed.

What happens next, in the server's row:

1. The panel gives the job a new id and sends it to the node's agent, which runs it as its own system service, so an agent restart does not cut it. The row shows the phase: checking the server, waiting for another package manager (up to 15 minutes), repairing interrupted packages, checking for updates, installing updates, building the AmneziaWG module for the new kernel, checking before the reboot, rebooting.
2. After a reboot the panel waits up to 15 minutes for the server to come back on a new boot. The node checks that it started on the kernel it installed, that the AmneziaWG module is loaded where it was in use, and that its profiles are up.
3. The panel then runs the same check as after an agent update: the configuration is applied, no profile that worked before has failed, WARP is up where a profile leaves through it, and the panel's own client-eye probes pass (up to 8 minutes). While it waits, the row says what for: the names of the profiles that have not passed yet (the first five, then "and N more"), or, when it is not a profile, that the panel is applying the node's settings, that WARP is starting or that the node is finishing its own check; and how long it has waited of the most it will. The panel passes the server only once it knows how the job ended: a server it found back on a new boot but heard nothing more about waits for the job's own report. If the server drops off during this check and no reboot was involved, the update stops with "the server was lost". Then the row says **Done**, with the number of packages installed and the new kernel.

**A reboot that is too early is not offered.** The node refuses a reboot less than 10 minutes after it booted (`too_soon`), and a reboot the panel asked for more than once an hour or three times in 24 hours (`reboot_limit`). The panel knows both: the node's boot time, and the reboots of its own OS updates. In the node's data it gives the time from which a reboot is possible again, the later of the two limits, and **Reboot…** stays off until then, with "Reboot possible in 12 min" under it (minutes rounded up, refreshed with the page). Installing is not held by it; the window then turns **Reboot if required** off and says why, because a reboot that the node holds after the install stops the update. An MCP plan for a reboot before that time is refused with the same reason (`reboot_wait`).

The node decides whether a reboot is safe, and the panel has no way around its answer: there is no "reboot anyway". When the node refuses, the updates it installed stay installed (a **Reboot…** run installs nothing, and says only that the server was not rebooted), the job ends as failed with the reboot **held**, and the row says why and what to do. The same sentences stand for every refusal and failure of a job:

| Code | What it means and what to do |
|---|---|
| `busy` | Another job is running on the server: wait for it to finish. |
| `too_soon` | The server restarted less than 10 minutes ago, so it was not rebooted again. |
| `reboot_limit` | The panel already rebooted this server within the last hour or three times today, so it will not do it again yet. |
| `boot_entry_missing` | `/boot/grub/grub.cfg` has no menu entry for the newest kernel, so a reboot would not start it and the node was not rebooted: run `update-grub` on the server or reboot from your provider’s panel. |
| `boot_default_custom` | The boot menu (GRUB) is set to a chosen or saved entry, not the newest kernel, so the node was not rebooted: set GRUB_DEFAULT=0 or reboot from your provider’s panel. |
| `awg_module_missing` | The AmneziaWG module is not built for the new kernel, so the node was not rebooted: build the module first. |
| `awg_module_build_failed` | The AmneziaWG module failed to build for the new kernel; the node was not rebooted and the loaded module keeps working: fix the build first. |
| `kernel_unknown` | The kernel the server will boot could not be determined, so it was not rebooted. |
| `kernel_older` | The next boot would start an older kernel, so it was not rebooted: check the boot menu (GRUB). |
| `initramfs_missing` | The files that start the new kernel are missing, so the node was not rebooted: reinstall the kernel package. |
| `boot_full` | The /boot partition is too full for the new kernel: remove old kernels. |
| `apt_lock` | Another package manager held the lock too long: try again in a few minutes. |
| `dpkg_interrupted` | A package installation was interrupted: run sudo dpkg --configure -a on the server. |
| `dpkg_broken` | The package database is broken: run sudo dpkg --configure -a on the server. |
| `disk_full` | The disk is too full: free some space. |
| `security_source_failed` | The server could not reach its security package source: check its mirror and network. |
| `refresh_failed` | The package lists could not be refreshed: check the server’s network and mirrors. |
| `install_failed` | Installing the updates failed: see the job’s log on the server (journalctl -u mistgate-os-update). |
| `auto_reboot_conflict` | Unattended-upgrades is set to reboot by itself, which would bypass the checks: turn Automatic-Reboot off. |
| `reboot_failed` | The reboot command was refused or the server did not go down: reboot it from your provider’s panel. |
| `kernel_not_switched` | The server restarted on another kernel than the one installed: check the boot menu (GRUB). |
| `awg_module_not_loaded` | After the reboot the AmneziaWG module did not load: rebuild it or switch the backend to Auto. |
| `inbound_failed` | After the reboot some profiles did not start: see the node’s Profiles tab. |
| `unsupported_os` | This system cannot be updated from the panel: update it by hand. |
| `no_systemd` | The server has no systemd: update it by hand. |
| `bad_request` | The node did not accept the request: update the node agent. |
| `launch_failed` | The job could not be started: check the node’s disk and the agent’s log. |
| `timeout` | The job took too long and was stopped. |
| `interrupted` | The job stopped without a result: check the server. |
| `cancelled` | The job was cancelled before it changed anything. |
| `unknown` | The node reported a problem the panel does not know: see its History tab. |

**It is not available** (the buttons are grey, with the reason under them) when: the server is offline; its agent is too old to run jobs (update the agent on the Updates page); the system is not Debian 12 or 13 or Ubuntu 22.04, 24.04 or 26.04 with systemd; it is the panel's own server (rebooting it would take the panel down; update it by hand); another job is running on it (an update, the AmneziaWG module build, an agent update); nothing has been read from it yet; there are no security updates to install (use **Reboot…** or **Check for updates**); or another update is running: an OS update of another node (running, or stopped and not yet closed), an agent rollout, a panel update or a bundle install. Only one at a time, so that two reboots or two package managers never overlap. In the other direction, agent rollouts and their resume, a panel update, a bundle install and scheduled node updates wait while an OS update is running and, after a pause or a cancel, while its job is still running on any node. A stopped OS update with no job on a node holds nothing but the next OS update. An OS update cannot be resumed while an agent rollout, a panel update or a bundle install is going.

When a node refuses a step for a self-closing reason (`busy`, `apt_lock`, `too_soon`, `reboot_limit`), that step waits and retries for up to two hours; then it is marked **Skipped** (`try_later`) and the run continues. A hard blocker such as a kernel that is not ready is skipped immediately with its reason. A real failure (job failure, node not returning, or a failed second gate check) pauses the whole run; no later node starts until the owner resumes or cancels it. Resume retries the failed step once, or `skip_failed` marks it skipped and continues. A job already running on a node is never interrupted by pause or cancel. **Cancel…** skips the nodes that have not started at once; while a job is running on a node (installing, rebooting or being checked), the run reads "Being cancelled: it ends as soon as the node that is updating now is decided" and ends as **Cancelled** when that node's step is decided, and continuing is refused meanwhile; with no job running it is cancelled at once. A stopped run is closed by cancel straight away. If the server does not come back within 15 minutes after reboot, open your hoster's console: if it hangs, choose the previous kernel under GRUB's *Advanced options* (old kernels are never removed by an update).

The panel keeps the run and its steps in the database, so after a panel restart it resumes from the stored step state. The node's events `os_update_started`, `os_update_done`, `os_update_failed` and `os_reboot_started` and the panel's `os_step_passed` and `os_step_failed` are on the node's **History** tab; the audit log has `os_rollout_start`, `os_rollout_pause`, `os_rollout_resume`, `os_rollout_cancel` and `os_refresh`.

*Node → Server*

## The kernel table

The node's Operating system card (Node → Server) lists the installed kernels, newest first, at most 8. One row is one kernel, with five small marks that say whether it can be started:

- **Boot**: the kernel image is in `/boot` and its initramfs is at least 1 MiB.
- **GRUB**: `/boot/grub/grub.cfg` names the kernel.
- **Headers**: `/usr/src/linux-headers-<kernel>` is there.
- **Module**: the AmneziaWG module is built for it. Grey when AmneziaWG does not use the kernel module, or when the agent cannot see the build (a plain build on Debian).
- **Packages**: the kernel's `linux-*` packages are fully configured.

The line under the title reads "Next boot: ready", or "A reboot would be refused: …" with the first reason (`initramfs_missing`, `boot_entry_missing`, `awg_module_missing`, `dpkg_interrupted`, `kernel_older` or `boot_default_custom`, the same codes as the reboot job below). In the Updates table the block appears, open, only for such a node. While a reboot would be refused, **Reboot…** is off with the same reason. The agent reads these files in its own sandbox and changes nothing; the reboot job checks again as root and decides, so the table is a preview, not a promise. An agent from before this version shows "Update the agent to see the kernel table".

The Security updates check in Health also warns when `unattended-upgrades` has `Automatic-Reboot` on while AmneziaWG runs on the kernel module: that reboot is outside the agent's guard and can land on a kernel without the module. Turn `Automatic-Reboot` off.

*Over SSH*

## Running by hand on a node

The panel starts this same job for one node (see [Update one server's system](#update-one-servers-system)). The node can also run one itself, and the owner can start it on one server over SSH (as root; Debian 12 or 13, Ubuntu 22.04, 24.04 or 26.04 with systemd):

```
mistgate-node host os-update --action upgrade --mode security --reboot if-required        # prints the plan, runs nothing
systemd-run --unit=mistgate-os-update --collect --property=KillMode=mixed --property=TimeoutStopSec=600 \
  mistgate-node host os-update --yes --action upgrade --mode security --reboot if-required
```

| Option | Values |
|---|---|
| `--action` | `refresh` (only refresh the package lists), `upgrade` (install updates; the default), `reboot` (no package change, only the reboot). |
| `--mode` | `security` (what `unattended-upgrade` installs; the default) or `all` (`apt-get upgrade --with-new-pkgs`). Only with `upgrade`. |
| `--reboot` | `never` (the default), `if-required` (only when a reboot is needed) or `always`. `refresh` takes `never`, `upgrade` takes `never` or `if-required`, `reboot` takes `if-required` or `always`. |
| `--awg-required` | Treat the AmneziaWG kernel module as needed. The command treats it as needed anyway whenever the module is loaded. |

Without `--yes` the command only prints the plan. Run it as its own unit, as in the second line, so that a dropped SSH session cannot interrupt `dpkg`. What it does, in order: checks the system and the free space; waits up to 15 minutes for another package manager; finishes interrupted package installs (`dpkg --configure -a`) if there are any; runs `apt-get update`; installs the updates; on Ubuntu builds the AmneziaWG module (DKMS) for a newly installed kernel; and, only as the last step and only when asked, reboots.

Before it reboots, the command checks and refuses, rebooting nothing and ending as failed with the reboot **held**, when:

- apt or `dpkg` is busy (`apt_lock`);
- a package install was interrupted, half installed or half configured (`dpkg_interrupted`, the packages are named);
- the kernel the next boot starts cannot be told (`kernel_unknown`) or is older than the running one (`kernel_older`);
- the AmneziaWG module is loaded (or `--awg-required` is given) and is not built for every kernel the boot menu can end up on: the newest installed one and each lower one that is not older than the running kernel (`awg_module_missing`);
- the image or initramfs of one of those kernels is missing or cut short (`initramfs_missing`), or, when the kernel changes, `/boot` has under 50 MB free (`boot_full`);
- GRUB may not start its first entry: there is no `/boot/grub/grub.cfg`, `GRUB_DEFAULT` is set to anything but `0` in `/etc/default/grub` or `/etc/default/grub.d/*.cfg`, `grub-editenv list` shows a `saved_entry` or a `next_entry`, or `grub-editenv` cannot be read (`boot_default_custom`);
- `/boot/grub/grub.cfg` exists but does not name `vmlinuz-<kernel>` for the newest installed kernel (`boot_entry_missing`);
- the host booted less than 10 minutes ago (`too_soon`): a node is not rebooted in a loop;
- for a job sent by the panel (an id that starts with `osj_`): the node was rebooted by such a job less than an hour ago or three times in the last 24 hours, or the reboot history, kept next to `os-update.json`, is unreadable or ahead of the clock (`reboot_limit`). Commands started by hand are not limited.

When the checks pass, the command takes the dpkg lock and keeps it until the reboot, so that no other package manager starts in between.

`--reboot always` skips only the question "is a reboot needed", never these checks. The command never removes the AmneziaWG packages and installs no package for the module, not even the kernel headers. When the module's own DKMS build fails, the command stops with `awg_module_build_failed`, naming the kernel and the `linux-headers-<kernel>` package whose configuration runs the build: nothing is removed, nothing more is installed, the reboot (if one was asked for) is held, and the module that is loaded keeps serving until the next boot. Fix the build (its `make.log` is under `/var/lib/dkms/amneziawg`) before any reboot. A DKMS build that fails for another reason, for instance because the headers of the new kernel are not installed, only leaves the module missing for that kernel and holds the reboot (`awg_module_missing`). Other refusals: `unsupported_os` (any system outside the list above), `no_systemd`, `disk_full`, `security_source_failed` (the security package source could not be refreshed; other sources that fail are only listed), `install_failed` (names the package), `auto_reboot_conflict` (`unattended-upgrades` is set to reboot by itself, which would bypass these checks: turn `Automatic-Reboot` off or use `--mode all`), `busy` (another OS job, an agent update or the module build is running).

The state is kept in `os-update.json` in the agent's state directory (default `/var/lib/mistgate-node`), so it survives an agent restart and the reboot itself. After the reboot the agent finds the file and checks that the host came back on the expected kernel, that the AmneziaWG module is loaded again where it was in use, and that the node's inbounds are up; the result is one event on the node's History tab (`os_update_done`, or `os_update_failed` with a code). The output of `apt` stays in the journal of the unit (`journalctl -u mistgate-os-update`), cut and without addresses. To cancel before the install starts, run `systemctl stop mistgate-os-update`: with `KillMode=mixed` the signal reaches the command only, and an `apt` that has already started is let finish (up to `TimeoutStopSec`). The same job id, sent again to the agent, is answered with the result of that job and starts nothing; after a refusal or a failure the panel sends its next attempt under a new job id.

What it does not do: it does not edit package sources, does not run `dist-upgrade` or `autoremove` (old kernels stay installed), does not upgrade the release, does not change the node's AmneziaWG backend setting and does not touch the agent's own binary. A node whose agent is older than this release has no such command.

*Next*

## Next steps

- [Updating nodes](nodes.md): The same check after an agent update.
- [Node doctor](../health/doctor.md): The Security updates check.
- [AmneziaWG](../../guide/amneziawg.md): The kernel module and the backend.
