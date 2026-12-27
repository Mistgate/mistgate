---
title: WARP
description: How to send a profile's traffic out through Cloudflare WARP, how to get an account for a node, what fail-closed means, and how to read and fix the WARP link.
meta:
  Protocols: "Hysteria2, VLESS, AmneziaWG"
  Account: "at most one per node"
  Without WARP: "the profile carries no traffic"
---

- **The exit is a profile setting.** Direct or WARP. To give people both exits, make a twin of the profile with the other exit.
- **The account belongs to a node.** A node has at most one WARP account, and every profile with the WARP exit on that node goes through it.
- **Fail-closed.** A profile with the WARP exit never leaves directly: if WARP is not there, it carries no traffic.

![The WARP card of a node: the tunnel does not come up, Restart WARP, then it is up and the egress check passes](../../images/readme/warp.webp)

By default a profile's traffic leaves a node from the node's own address. With WARP it leaves through Cloudflare's network instead: sites see a Cloudflare address, not your hoster's. A node has at most one WARP account, and every profile with the WARP exit on that node goes through it. Hysteria2, VLESS and AmneziaWG profiles can use it.

*The scheme*

## How it fits together

![One node with three profiles: Hysteria2 with the Direct exit leaves from the node's address; a WARP copy of it and an AmneziaWG profile with the WARP exit leave through the node's one WARP account; without working WARP those carry no traffic](../diagrams/node-exits.svg)

- **The exit is a profile setting.** **Exit** (in **Advanced** for Hysteria2 and VLESS, in **Basics** for AmneziaWG) is **Direct** or **WARP**.
- **The account belongs to a node.** It is set up on the WARP card of the node: node → **Exit**, the first card. The WARP chip in the node's header leads there too.
- **A profile with the WARP exit needs an account on every node it runs on.** The editor lists the nodes of the profile that have no working WARP, each a link to its WARP card.
- **MCP tools.** `warp_status` reads the account and the node's last probes. With an Admin token, `warp_restart_plan` / `_apply` restart the tunnel; `warp_reregister_plan` / `_apply` replace the account after the owner approves the plan and sees the terms link; a WARP+ key set on the account is bound to the new device. There is no tool for setting the key: it never goes through an agent.

To offer people both exits, make a twin of the profile with the other exit ("WARP copy"): see [Profiles](profiles.md).

*No leaks*

## Fail-closed

A profile with the WARP exit never leaves directly. If WARP is not there, the profile does not carry traffic, instead of silently showing people's traffic from the node's own address:

| Situation | What happens to WARP-exit profiles on the node |
|:--|:--|
| The node has no WARP account | They do not start ("There is no working WARP on the node"). |
| WARP is paused | They stop passing traffic until it is resumed. |
| The tunnel is down | They stop passing traffic until it comes back; if it is only slow, they work slowly. |

The add-profile dialog warns before the click when the node has no WARP, has it paused, or its tunnel is down. The doctor's **WARP exit** check and the client-eye checks show the same from the other side: a node whose direct profile works while its WARP profile fails gets an alert that names the WARP exit. See [Health](../operations/health.md).

*Two ways*

## Getting an account

The card of a node without an account says **Not set up** and offers two ways. Both need the owner and a fresh confirmation of the sign-in (step-up), and both need an agent that supports WARP; an older agent gets a link to **Updates**.

### Enable WARP (register)

**Enable WARP** registers a new Cloudflare WARP account for this node and stores it encrypted. The window says what the click does:

- it is an anonymous device account: no e-mail, no password;
- the request leaves from the panel's address, not from the node;
- it accepts the Cloudflare WARP terms on your behalf, for this one account. The window links the terms, and **Enable WARP** stays off until you tick "I have read the Cloudflare WARP terms and accept them for this account".

It takes a few seconds; then the node brings the tunnel up. If Cloudflare refuses new accounts from the panel's address ("Cloudflare refuses new accounts from the panel's address right now"), the window offers **Import wgcf profile**.

### Import a wgcf profile

Use this when registration from the panel does not work. Make the files with the `wgcf` tool on a computer where it works, then paste them or open them with **Open file**:

| File | Needed | What it gives |
|:--|:--|:--|
| `wgcf-profile.conf` | yes | The private key and the peer. It must have `[Interface]` with a `PrivateKey` and a `[Peer]`. |
| `wgcf-account.toml` | no | The access token. Without it, **Read from Cloudflare again** does not work and **Delete account** removes the account only here, not at Cloudflare. |

*On the node's page*

## The WARP card

Next to the title the card shows where the account came from (**Registered here** or **Imported**), the account type (`free` or `plus`) and the Cloudflare data centre of the last probe.

### States

| State | Meaning |
|:--|:--|
| **Not set up** | No account on this node. |
| **Waiting for the node** | The account exists, the node has not reported yet or is offline. |
| **No backend** | The host has neither a WireGuard kernel module nor `/dev/net/tun`. |
| **Starting** | The tunnel is coming up. "Starting: check failing" when the checks keep failing. |
| **Working** | Handshake and probes pass. "Working: last check failed" when the latest check did not. |
| **Not working** | The handshake or the probes fail. |
| **Paused** | You paused it. |

### Health of the link

- **Handshake**: when the tunnel last completed a handshake with Cloudflare.
- **Endpoint**: the Cloudflare address and port in use.
- **Exit**: the country Cloudflare reports for the exit address, and the Cloudflare data centre: "Germany · FRA". Sites may detect the country differently. When it is not the node's own country the card says so quietly: "The node is in Finland, sites see Germany"; that is not a fault. "Country unknown" means Cloudflare did not name it, or the node's agent is too old to send it. The **Exit through WARP** check in the Doctor says the same.
- **Traffic**: bytes in and out through the tunnel.
- **Cloudflare** and **Other site**: two probes through the tunnel, one to Cloudflare and one to a site outside it. Each reads **ok** with its time, **slow** (over 2 seconds), or **failed**. A probe times out after 20 seconds; HTTP failures show their status.
- "Checked N s ago". The node checks every 30 seconds, every 5 while the tunnel is starting. A run of failures shows as "3 failed checks in a row".
- **Details**: the WireGuard backend, Cloudflare's own flag (`warp=on`, `warp=plus` or `warp=off`) and whether the account's reserved bytes are stamped on packets.

When a check fails, the card says what happened and what it means, in words: a probe failed, traffic does not go through WARP (`warp=off`), the handshake is stale or missing, the interface is down, or the host has no WireGuard backend.

### Recovering by itself

The health panel's Doctor offers **Reconnect WARP** when it confirms that the tunnel is down. Review and confirm the plan first. It rebuilds the current tunnel and reapplies its routes without changing the account. Profiles using WARP may pause briefly. A slow but successful probe does not trigger a reconnect.

While the tunnel is down, the node climbs a ladder, one step per failed check:

1. it sets the routes, rules and device up again;
2. it tries the other Cloudflare addresses and ports: ports 2408, 500, 1701 and 4500, the IPv4 endpoint first, then the IPv6 one if the account has it;
3. it asks the panel to read the account from Cloudflare again (this needs the access token and creates nothing);
4. it gives up and the card says **Needs your attention**.

After the last step it rests for 10 minutes, still trying the next address after each failed check, and then starts over. The card shows the step it is on ("Trying to recover: switched the address and port to …").

### Buttons

| Button | When | What it does |
|:--|:--|:--|
| **Restart WARP** | The account is on and not revoked; the main button when the tunnel is down | Pauses and resumes in one step: the node tears the tunnel down and brings it up again with the ladder from the start. If the node did not confirm the pause in time, the resume goes out anyway: "WARP is on again, but the node did not confirm the pause: look again in a minute". |
| **Register again** | Always; the main button when Cloudflare no longer knows the account (revoked) | Registers a new account and puts it in the old one's place in one step; the old device is deleted at Cloudflare. Same terms window as **Enable WARP**. Use it, not **Delete account** followed by a new registration, to get a fresh device for a slow or flaky exit: the node keeps its WARP until the new account arrives, so nothing stops and no alert opens. |
| **Read from Cloudflare again** | The account has an access token | Re-reads the endpoint, addresses and client id from Cloudflare. Creates nothing. |
| **Set WARP+ key** / **Change WARP+ key** | Under **Details**; the account has an access token | Binds your paid WARP+ license key to the node's device. See [WARP+ license key](#warp-license-key). |
| **Pause** / **Resume** | Always | Pause tears the tunnel down. The window names the profiles that stop and how many connections go through them now. A paused account is resumed, not restarted. |
| **Delete account** | Always | Type the node name to confirm; needs a step-up. The node loses WARP; WARP-exit profiles stop. The device is deleted at Cloudflare too when a token is stored. You can register or import another account afterwards. |

Some problems need you, not a button. The card names them:

- the routing table WARP uses (51820) holds another program's routes, often `wg-quick`: free the table or stop the other tunnel;
- another program uses the routing-rule priorities WARP needs (90 and 110);
- a network interface named `mgwarp` already exists and is not WARP's;
- the node could not apply the account: the reason is in the node's events.

*A paid key*

## WARP+ license key

A node's account is a free one unless you give it a paid WARP+ license key. On the WARP card open **Details** and press **Set WARP+ key** (owner only, with a fresh step-up). The panel binds the key to the node's device at Cloudflare, the same request the 1.1.1.1 app and `wgcf update --license-key` make (`PUT /reg/{id}/account`), reads the account back and shows its type: when Cloudflare reports a WARP+ account the card gets a **Plus** badge and `warp=plus` shows in the probe details.

- **The key is a secret.** It is stored encrypted with the account's other secrets and never shown again. It does not appear in the API (the account only says "key set" and its type), the logs, the audit log (which records that a key was set, on which node, and the account type) or MCP. MCP has no tool for it: an agent must never see a key.
- **It needs an access token:** an account registered here, or imported with `wgcf-account.toml`. An imported account's type is read from Cloudflare when you import it (and by **Read from Cloudflare again**); an import without the token stays untyped.
- **Register again keeps the key.** The same key is bound to the new device by itself, also by the automatic re-registration. If Cloudflare refuses it (for example the key is already on all the devices it allows), the re-registration still goes through: the account stays `free`, the card says why and the audit entry records the outcome. Free a device or set another key, then press **Set WARP+ key** again.
- **Refusals are worded.** The window says whether the key is not accepted, is already on as many devices as it allows, whether Cloudflare is limiting requests from the panel's address or does not answer, or whether the account itself was revoked. Cloudflare's own texts for these are not documented, so an answer the panel cannot place reads "Cloudflare refused without saying why".

*Checking sites*

## Sites that refuse WARP

Some sites show a block page to WARP addresses at one Cloudflare colo and not at another, while the tunnel itself is healthy. Every 15 minutes the panel asks each node whose WARP is up to fetch a short list of sites through its tunnel and to say which answer with a block page. The list is the panel's built-in one (`notion.com`, `discord.com`, `chatgpt.com`, `claude.ai`) unless you change it; an empty list switches the check off. The owner changes the list in **Settings → System**, on the **WARP reach check** card: the sites are chips, **Add a site** takes a name such as `example.com` (no address, port or path; at most 8, lower case) and **Save** stores the list. A tag on the card says which list is in force: **built-in list**, **your list** or **check off** (an empty list), and **Restore the built-in list** brings the default back. The same is in the API (`WarpReachService.GetWarpReachSettings` and `UpdateWarpReachSettings`, owner only, audited as `warp_reach_settings`).

- The node reads at most 64 KiB of a page, follows at most one redirect, and refuses any address inside its own network after resolving the name. A node whose agent is older answers nothing, and the WARP card says so.
- The verdict is `blocked` for HTTP 451 or a 403 page of a known kind (a Cloudflare error 1006 to 1012 or 1020, "Sorry, you have been blocked", an Akamai "Access Denied" page, CloudFront's country block, a site's own "not available in your country"). A bare 403, a challenge page, a rate limit and a server error read `error`; no answer reads `unreachable`.
- The card and `warp_status` show the colo of the exit at that run. A site that is `blocked` in two runs, with no `ok` between them, raises the Health alert `warp_reach` (one per node and site, with the colo); restarting WARP may give another exit. The alert ends when a run says `ok` for the site (a timeout or an error does not end it), when the site leaves the list, or when no run renews the result for 3 hours.
- **Check now** on the card asks the node out of turn (the call that the card already makes, `GetWarp`, with `check_reach_now`; owner only like the whole call). It returns at once, the card shows *Check running* while the node opens the sites (up to a minute) and then the new list. At most once in 2 minutes per node, otherwise the card says when it may be asked again; a node that is silent, whose tunnel is down or paused, or whose agent is old is told nothing and the card says why. How the newest check ended is `reach_check.last` (`busy` or `too_soon` when the node ran one of its own a moment before, `warp_down`, `failed`).
- This check runs in the VPS edition. The Cloudflare edition runs no loops yet: the card shows `reach_state` `disabled`, and the two settings calls answer `unavailable_in_edition: feature=health_checks`.

*Addresses*

## IPv4 and IPv6

- The account stores Cloudflare's endpoint as IP addresses, never as a name. The node tries the IPv4 endpoint on every port first, then the IPv6 one, if the account has it.
- New accounts often have no IPv6 address inside the tunnel. Then the WARP exit dials IPv4 only, and IPv6-only destinations are not reachable through WARP.
- A node without IPv6 is fine for WARP: the doctor notes that WARP goes through its IPv4 address.
- Names are resolved with the node's **DNS resolvers for this node**, the same as for the direct exit. See [DNS](dns.md).

*Requirements*

## What the host needs

A WireGuard kernel module, or `/dev/net/tun` for the userspace one. If Health → Doctor reports an outdated unit, apply **Refresh the service** there; the agent restarts and connections can drop for a few seconds. For an agent too old to offer that fix, run `mistgate-node install` once with the current binary.

*API only*

## Registration settings

Two things about registration are not in the admin, only in the API (`WarpService.GetWarpRegistrationParams` and `UpdateWarpRegistrationParams`, owner only):

- the values the registration request is built from (the API version, the user agent, the client version and the TLS fingerprint). Cloudflare changes what it accepts from time to time. An empty value falls back to the built-in one, and the read call returns the built-in values next to yours;
- **automatic re-registration**, off by default. When it is on and Cloudflare revokes a registered account, the panel registers a new one by itself, at most once an hour per node. Before it replaces anything it asks Cloudflare whether the account is really revoked. Only Cloudflare's own answer about the account counts as revoked, not some other page with a 401 or 404. If Cloudflare still knows the account, or does not answer, the account stays, the card says so, and the panel asks again after the node’s next round, in about 10 minutes. Turning it on accepts the Cloudflare terms for those future accounts too.

See [API](../reference/api.md).

> **Note:** each node uses one free consumer WARP account, and the traffic of everyone on that node goes through it. Cloudflare may limit or suspend such an account; then the WARP-exit profiles stay down until you register or import another one. Do not rely on WARP for anything that must not fail.

Where to go next:

- [Profiles](profiles.md): the exit of a profile and the "WARP copy"
- [Health](../operations/health.md): the "WARP exit" check and its alerts
- [DNS](dns.md): the node's DNS servers for the exit
