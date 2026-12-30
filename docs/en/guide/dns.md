---
title: DNS
description: What a DNS preset is, how split DNS works, which preset applies to a person, the DNS a person picks for the apps on the link and per server, how each app receives it, and when a change reaches people.
meta:
  Where: "DNS, the Presets tab"
  For: "a user or a group"
  Transport: "plain, DoT or DoH"
---

- **Inside the tunnel.** The queries travel inside the tunnel, so the person's provider does not see them.
- **Ready and your own presets.** The panel ships ready presets, one of them the default for everyone, and you can make your own.
- **For a user or a group.** A preset is made on the **Presets** tab of **DNS** and given to a user or a group.

![The DNS presets: the list, then one opened with its servers and what each app gets, then its split rules](../../images/readme/dns-dark-en.webp)

A DNS preset decides which DNS servers a person's app asks, and how. The queries travel inside the tunnel, so the person's provider does not see them. The panel ships ready presets (one is the default for everyone), and you can make your own and give one to a user or a group. Presets live in the menu section **DNS**, on its **Presets** tab.

This is the DNS of the apps. The node has DNS settings of its own: see "Node DNS is something else" below.

*What it is made of*

## What a preset holds

| Part | What it is |
|:--|:--|
| **Name** and **Description** | One short line of description shows on the card. |
| **Servers** | The main resolvers, asked in this order: the first one that answers wins. Each is a server **From the catalog** or a **Custom server**. |
| **How to ask** | The preferred transport: **Plain**, **DoT** or **DoH**. |
| **Split rules** | Domains that end with given suffixes, or belong to a whole country, are asked on their own servers, not the main ones. |
| **Options** | **Block ads and trackers in the apps**, **Split domains go direct, bypassing the VPN** and **IPv4 only**. |

### Servers

A server from the catalog is a provider variant ("Cloudflare", "AdGuard Family", "Yandex Safe"): the panel knows its plain, DoT and DoH addresses and picks one per app. A custom server has a fixed kind and address:

| Kind | Address |
|:--|:--|
| **Plain** | An IP address, with a port if needed: `1.1.1.1` or `1.1.1.1:53`. |
| **DoH** | An `https://` address: `https://dns.example.com/dns-query`. |
| **DoT** | A host name or an IP, with a port if needed: `dns.example.com` or `94.140.14.14:853`. |

### How to ask

Each app gets the preferred transport when it can carry it and the server has an endpoint for it; otherwise the next one down the chain DoH → DoT → plain. Custom servers keep their own kind: an app that cannot carry that kind skips the server. DoH and DoT matter mostly for the sites that go direct (the "direct" split): inside the tunnel the queries are encrypted already.

The editor shows the result under **What each app gets**, for example "Happ: DoH ✓ · Mihomo: DoH ✓ · Amnezia: Plain — a key can only hold IP addresses". The rows for Xray JSON and sing-box are there too: when DoT is preferred, Xray JSON says "Xray JSON has no DoT", and sing-box says "only the first resolver, no fallback" when the preset has more than one.

### Split rules

A split rule is a list of suffixes (type one and press Enter: `.ru`, `gosuslugi.ru`, `.рф`) and the servers for them. Suffixes are matched at a label boundary, and international names are stored as punycode.

**Split domains go direct, bypassing the VPN** decides what the split means:

- **On**: the sites of the split rules are resolved by the split servers and opened without the VPN. This is for people whose local sites work better, or only work, from a local address: inside Russia or China, for example.
- **Off**: everything goes through the tunnel. Apps that cannot keep a split inside the tunnel (Happ, Mihomo) then ignore the split and ask the main servers for every domain.

### Country lists

Next to suffixes (or instead of them) a split rule can name a whole country by a code: `cn` is China and `ru` is Russia, the sites of the country's geosite list and the addresses of its geoip list, thousands of domains that no hand-made list of suffixes would hold. `ir` is Iran, and **Iran: Iranian sites direct** uses it. A rule needs suffixes or a country list; an unknown code is refused ("unknown country list"). The built-ins **China: Chinese sites direct** and **Russia: Russian sites direct (community list)** are such rules. The Russian list (`category-ru` and `ru`, in the `geosite.dat` and `geoip.dat` files of Xray and Happ) holds the well-known Russian services, not every site: what is not in it goes through the VPN.

In the editor, **All sites of a country** under a rule's suffixes switches a country on. It offers **China** and **Russia**: the ones with a built-in preset and resolvers checked from inside the country. A rule that already names another code (set through the API, `DnsService`) shows it too, so it can be turned off. A rule with a country and no suffixes is complete: its suffix field just stays empty. Under the countries, **Site category (geosite)** takes a category by name (see "Site categories").

With **Split domains go direct, bypassing the VPN** on, the country's sites are asked at the rule's servers and open directly. The address lists decide only connections made to an address: a domain is never looked up just to be checked against them. What each app does:

| App | What happens |
|:--|:--|
| Apps on the mihomo core | The profile has two rule providers (the geosite and the geoip list, `mrs` files from the MetaCubeX rule lists), refreshed once a day, and the app downloads them **through the VPN group**, so the download works where the host is blocked. |
| sing-box JSON | Two remote rule sets (`.srs` files from the SagerNet lists). The app downloads and caches them through its default route, which is the selector, so through the VPN. |
| Xray JSON | `geosite:cn` and `geoip:cn`. Xray reads them from the `geosite.dat` and `geoip.dat` files the app carries; an app that does not have the files, or the code in them, cannot start the config at all. |
| Happ | `geosite:cn` among the direct sites and `geoip:cn` among the direct addresses; the app carries its own geo files. The first rule's first server is the resolver for the direct traffic, as for suffixes. |
| AmneziaVPN and AmneziaWG | No routing: everything goes through the tunnel, a country list changes nothing. |

### Site categories

A rule can also name one category of the geosite lists instead of a whole country: `geosite:telegram`, `geosite:category-media-ru`. In the editor, type the name in **Site category (geosite)** under the rule's countries (with or without `geosite:`; commas and spaces separate several), through the API write it in `geo` as `geosite:<name>`. Names are as in the lists of [v2fly/domain-list-community](https://github.com/v2fly/domain-list-community), lower case.

A category is only the domain half of a country list: its sites are asked at the rule's servers and open directly, and there is no address list, so no geoip rule is written anywhere. The apps handle it like the country's geosite list: two `mrs` and `srs` rule sets (`geosite/<name>.mrs` of the MetaCubeX lists, `geosite-<name>.srs` of the SagerNet lists) for the mihomo core and sing-box, `geosite:<name>` for Xray JSON and Happ, nothing for AmneziaWG and the plain link list. A category that Xray's or Happ's own `geosite.dat` does not hold stops the config at its start, as with a country.

The panel checks only how the name is written (lower-case Latin letters, digits, `-`, and `!` or `@` after the first character, at most 64 characters, at most 32 countries and categories in a rule) and carries no list of names, so a mistyped or missing category is not caught when you save: the app shows the error when it loads the list. Check the name against the list before you use it. If a country and a category of the same list (`cn` and `geosite:cn`) are in different rules, the first rule keeps it.

Some apps (Hiddify and others) ignore the routing of a profile and use their own.

### IPv4 only

Ask for A records only, for tunnels where IPv6 does not work. Happ ignores this option.

### Ads and trackers

**Block ads and trackers in the apps** makes the apps drop the domains of the community list `category-ads-all` themselves, before any other rule: before the split, the direct sites and the tunnel. The DNS servers stay as they are, so the option works with any servers and any split. The panel keeps no list: each app gets it on its own.

| App | What blocks and where the list comes from |
|:--|:--|
| Apps on the mihomo core | A rule provider with the list (an `mrs` file from the MetaCubeX rule lists), refreshed once a day and downloaded **through the VPN group**; the first rule of the profile rejects its domains. |
| sing-box JSON | A remote rule set (an `.srs` file from the SagerNet lists), downloaded through the VPN. Its domains get an empty DNS answer and their connections are refused. |
| Xray JSON | `geosite:category-ads-all` from the `geosite.dat` file the app carries; connections to its domains go nowhere. An app without the file, or without that code in it, cannot start the config at all, even when the preset has no split. For iOS, iPadOS, tvOS and a device that does not report its OS (`X-Device-OS`) the panel leaves the list out, as for Happ below. |
| Happ | `geosite:category-ads-all` among the blocked sites, from the app's own geo files. Happ applies the routing profile to the whole device, so the block also covers the person's other subscriptions in Happ. iOS lets a VPN extension use about 50 MB (tvOS the same) and the list does not fit, so the panel leaves it out of the profile for iOS, iPadOS and tvOS, and for a device that does not report its OS (`X-Device-OS`); Android, Windows, macOS and Linux get it. The small blocks of the preset (the messenger Max) stay. |
| AmneziaVPN and AmneziaWG keys | Nothing: a key holds only the addresses of the resolvers. Exception: with blocking turned on in the **Mistgate resolver** preset the node blocks ads (see "Mistgate resolver"). |
| Other base64 apps (v2rayNG, Streisand, Shadowrocket) | Nothing: they get no rules from the panel. |

The list is not the same everywhere. Mihomo and sing-box get about 900 domains. Xray and Happ use what their geo files hold: Happ's default files (Loyalsoldier) add a large block list of about 195 000 domains, so more is blocked there, and more by mistake.

**What can break.** Some domains on the list do more than show ads: `googleadservices.com` (the ad links in Google search do not open), `doubleclick.net`, `google-analytics.com`, `app-measurement.com`, `adjust.com` (marketplace promo links that go through adjust do not open). The list in the apps has no exceptions yet; the blocking on the node has them: [the Ad blocking tab](#the-ad-blocking-tab).

**Turning it off for one person.** Give them a preset without the flag on the user card (**Access and limits** → **DNS**): their own preset goes before the group's and the default. If people pick their DNS on the page, their own pick comes first: they pick another preset there, or you take this one out of the list. To turn it off for everyone, switch the flag off in the preset.

### The Max messenger

The Russian messenger Max (VK) sends a report to its servers when it starts: the device's public address, a flag that a VPN is running, and the reachability of several sites. So that the app cannot reach its servers while the VPN is on and cannot pass on the address of your node, **Block the Max messenger in the apps** makes the apps drop its own domains `max.ru` and `oneme.ru` (with subdomains) before any other rule, including the "`.ru` direct" rule: otherwise `max.ru` would go direct by its ending. **Max will not work while the VPN is on: that is the point.** The domains of VK, Mail, Odnoklassniki and the school platform Sferum are not touched.

The option is on in the three built-in Russian presets, **Russia: .ru direct**, **Russia: Russian sites direct (community list)** and **Russia: all through VPN** (Max reports the VPN whichever way Russian sites go): after the update it starts working for everyone who uses them. Your own presets do not get it: turn it on in the preset. To turn it off, switch it off in the preset (built-in presets can be edited).

| App | What happens |
|:--|:--|
| Apps on the mihomo core | The rules `DOMAIN-SUFFIX,max.ru,REJECT` and `DOMAIN-SUFFIX,oneme.ru,REJECT` are the first in the profile. Not applied in a profile built from a group template: the preset's rules are not added to it. |
| sing-box JSON | DNS answers these domains with an empty answer and connections to them are rejected. |
| Xray JSON | `domain:max.ru` and `domain:oneme.ru` go nowhere. |
| Happ | The same domains among the blocked sites. Happ applies the profile to the whole device, so the block also holds for the person's other subscriptions in Happ. |
| AmneziaVPN and AmneziaWG keys | **Not applied**: a key holds only DNS addresses, Max works there. |
| Other base64 apps (v2rayNG, Streisand, Shadowrocket) | **Not applied**: they get no rules from the panel. |

**What the block does not cover.** According to public analyses (Habr, ntc.party), Max also learns the device's public address through third-party services (`api.ipify.org`, `ifconfig.me`, `checkip.amazonaws.com`, Yandex, `ip.mail.ru`), and takes the VPN flag from Android itself. The panel does not block those addresses: other programs need them. The block stops Max from sending what it collected, but if the app moves to other domains or hard-coded addresses, the list will have to be extended. The sources are public and disputed by the company itself, so they cannot be fully verified.

### Torrents direct

**Send torrent clients direct** makes the apps send the traffic of torrent clients and the public trackers past the VPN, after the ad and Max blocks and before the split. A swarm through the tunnel is slow and costs the server's traffic; direct, it uses the person's own connection. It is off in every preset, built-in ones too: turn it on in the preset where it is wanted.

**Before you turn it on.** The person's real address is then visible to the other members of the swarm, which the VPN would hide. And a tracker blocked in their country does not open when it goes direct.

| App | What happens |
|:--|:--|
| Apps on the mihomo core | By the program: `PROCESS-NAME` rules for the usual torrent clients on Windows, macOS, Linux and Android (the panel's own list, the program names and Android packages of qBittorrent, uTorrent, BitTorrent, Transmission, Deluge, Tixati, BitComet, Vuze, BiglyBT, FrostWire, LibreTorrent, Flud and a few more) and the rule set of the public trackers `category-public-tracker`, all to `DIRECT`. Not applied in a profile built from a group template. |
| sing-box JSON | By the program (`process_name` on desktop systems, `package_name` on Android), by the BitTorrent protocol and by the rule set of the trackers, all to the direct outbound. |
| Xray JSON | By the protocol (`bittorrent`, which the config's sniffing recognises: not every torrent is recognised, an encrypted one may pass) and by `geosite:category-public-tracker`. Xray cannot tell the program, so there are no program names. |
| Happ | **Not applied**: the preset's torrent rules do not reach it. |
| AmneziaVPN and AmneziaWG keys, other base64 apps | **Not applied**: they get no rules from the panel. |

In the editor, **What each app gets** says the same per app: "by program" (Mihomo, sing-box), "by protocol, not all" (Xray), "no torrent rules" (Happ, AmneziaWG keys). A client that is not in the panel's list is sent direct only where the format also goes by the protocol.

**Next to the node's torrent blocker.** [Torrent protection](torrent-protection.md) of a node blocks the BitTorrent traffic that reaches the node. Torrents that the preset sends direct never reach it, so the blocker has nothing to catch there; it stays as a safety net for what the rules miss: a client that is not in the list, an unrecognised or encrypted torrent in Xray, an app with no such rules (Happ, AmneziaWG keys). Keep it on where the hoster punishes complaints.

*Ready-made*

## The built-in presets

Built-in presets exist on every install. They can be edited, not deleted.

| Category | Preset | What it does |
|:--|:--|:--|
| Russia | **Russia: .ru direct** (the built-in default) | `.ru`, `.su`, `.рф`, Yandex, VK and bank domains are asked at Yandex DNS and open directly, bypassing the VPN; everything else goes through the VPN to Cloudflare and Google. For people inside Russia. The Max messenger is blocked (see "The Max messenger"). |
| Russia | **Russia: all through VPN** | Everything through the VPN, Cloudflare and Google for every domain. For people abroad. The Max messenger is blocked (see "The Max messenger"). |
| China | **China: Chinese sites direct** | The sites of the Chinese lists (see "Country lists") are asked at AliDNS and DNSPod and open directly, bypassing the VPN; everything else goes through the VPN to Cloudflare and Google. For people inside China. Not the default: choose it as the default for everyone, or give it to a group. AliDNS and DNSPod are in the catalog with plain DNS only. |
| Iran | **Iran: Iranian sites direct** | The sites of the Iranian lists (`category-ir` and `ir`, see "Country lists") are asked at Google and open directly, bypassing the VPN; everything else goes through the VPN to Cloudflare. For people inside Iran. Not the default; nobody is moved to it. |
| Turkey | **Turkey: .tr direct** | Sites on `.tr` are asked at Google and open directly; everything else goes through the VPN to Cloudflare. For people inside Turkey. |
| Kazakhstan | **Kazakhstan: .kz direct** | The same for `.kz` and `.қаз`. |
| Belarus | **Belarus: .by direct** | The same for `.by` and `.бел`. |
| Uzbekistan | **Uzbekistan: .uz direct** | The same for `.uz`. |
| Russia | **Russia: Russian sites direct (community list)** | The same suffixes and Yandex DNS as **Russia: .ru direct**, plus the `ru` country list: the known Russian services of a community list (not every site) open directly, bypassing the VPN, and the app downloads and refreshes the list itself. Everything else goes through the VPN to Cloudflare and Google. Not the default; **Russia: .ru direct** is left as it was. Xray and Happ need the code `category-ru` in the app's `geosite.dat`: an app without it cannot start the config. AmneziaWG keys and the plain link list carry no rules. Max is blocked, as in **Russia: .ru direct**. |
| On the node | **Mistgate resolver** | The node finds the addresses of sites itself, Quad9 and Cloudflare stay as a backup. Nobody is moved to it; the resolver has to be switched on at a node first (see "Mistgate resolver"). |
| Regular | **Cloudflare + Google** | Cloudflare and Google for everything. |
| No ads | **AdGuard: no ads** | Blocks ads and trackers. |
| No ads | **No ads on the device** | The apps block ads and trackers themselves by the `category-ads-all` list (see "Ads and trackers"); Cloudflare and Google for DNS. Nobody is moved to it: give it to a person or a group, or make it the default. |
| For kids | **AdGuard Family: no ads, no 18+** | Blocks ads, trackers and adult content. |
| Security | **Quad9: malware blocking**, **Cloudflare Security: malware blocking**, **Yandex Safe: malware blocking** | Blocks known malware and phishing domains. |

The five country presets are not tested from inside the countries: the panel checked a local resolver only for Russia (Yandex DNS) and China (AliDNS and DNSPod). Here Google answers the direct sites, as it does from anywhere; whether it is reachable and fast from inside Iran, Turkey, Kazakhstan, Belarus and Uzbekistan, and whether a country filters it, has not been checked. If it does not work for someone, give them a custom preset with a local resolver of their provider. The domain presets know only the endings: a site of the country on `.com` goes through the VPN.

**Retired built-ins.** Seven presets that were one catalog server each are no longer built-in: **Yandex DNS**, **Cloudflare: no filtering**, **Google: no filtering**, **DNS.SB: no filtering**, **Cloudflare Family: no malware, no 18+**, **Yandex Family: no 18+** and **OpenDNS FamilyShield: no 18+**. On an existing install, one that is used anywhere (by a person, a group, as the default, in a node's offer, in the link's offer or in a person's own pick) or that you edited stays as an ordinary own preset: same name and id, nobody notices, and you can now delete it when it is not the default. Every other one is removed, and a new install does not have them. Any of these servers is still one tap away in a custom preset: **New preset** → add a server from the catalog.

**How to choose?** on the tab gives the short answer: people in Russia: **Russia: .ru direct**; people abroad: **Russia: all through VPN**; no ads: **AdGuard: no ads**. People inside China: **China: Chinese sites direct**. People in another country: the preset of their country (Iran, Turkey, Kazakhstan, Belarus, Uzbekistan). People inside Russia who want the list of known services instead of the suffixes alone: **Russia: Russian sites direct (community list)**. No ads in the apps themselves, whatever the DNS servers: **No ads on the device**. **AdGuard: no ads** filters at the DNS server, so it works in AmneziaWG keys too; **No ads on the device** works with any servers and next to a split, but only in Mihomo, sing-box, Xray JSON and Happ.

## Mistgate resolver

With this preset an app learns the addresses of sites not from Cloudflare or Google but from the node the traffic goes through. The node finds the address itself, starting from the DNS root servers. When that fails, it asks Quad9, then Cloudflare, then the DNS configured on the server itself. A server without IPv4 asks the first two over IPv6. If **DNS resolvers for this node** are set on the node, it asks only those.

Nobody has the preset until you give it out, and the resolver is off on every node by default.

The resolver is only in the trial builds, starting with v0.2.4-dev.3; the stable v0.2.4 does not have it. It is still being tried on one live node. Try it yourself, but do not give it to people yet. Leave for later the steps below that give the preset to other people.

### How to start

1. On the **Resolver** tab switch it on at one node abroad and watch it for a day or two. This does not change the DNS in the apps.
2. Give the **Mistgate resolver** preset to yourself or to a small group: **Access and limits** → **DNS** on the user card, or **More** → **DNS** in the group form.
3. Update the subscription in the app. If it has several nodes, update it once more a minute later: the first time the panel only asks the other nodes to get ready.
4. Get the AmneziaWG key and the TrustTunnel link again, as described below.
5. If everything opens, switch the resolver on at the other nodes and give the preset to the other people.

Switch the resolver on at a node in Russia after the first good check abroad. Normally the node finds the addresses itself, and then intercepted queries to well-known DNS servers do not affect it. It checks a suspicious answer with Quad9 and Cloudflare over encrypted DNS. Leave **DNS resolvers for this node** at the server's own resolver: with its own list the node asks only that. The resolver cannot recognise a forgery that looks exactly like a real answer. It does not open sites blocked by name or IP.

In Russia the resolver is switched on only on a node with an agent of v0.2.4-dev.4 or newer: with an older one the panel answers that the agent is too old. Update the panel first, then the agent of that node. If the resolver is already on there, the panel does not switch it off: update the agent, because an older one does not check a forged "no such name" answer.

In the app and in the `.conf` file the node's address looks like `192.0.2.53`, and with ad blocking like `192.0.2.54`. It is the same on all nodes and answers only inside the VPN.

### Who gets the node's address, and when

The panel puts the address in itself. Until the condition in the table is met, the person stays on the fallback servers, that is, the servers of the preset: Quad9 and Cloudflare. Sites open as with an ordinary preset.

| App | When it gets the node's address | When it asks the fallback servers |
|:--|:--|:--|
| Happ, INCY | All nodes of the subscription are ready and the resolver is on at one of them at least. | Only for sites that bypass the VPN. |
| Xray JSON | The same. | When the node did not answer or the name does not exist. |
| sing-box JSON | The same. The `direct` item disappears from the choice of server: the traffic of those who had it chosen goes through the VPN. | Only to find the addresses of the nodes themselves. |
| The Mistgate app | The same, but for AmneziaWG servers it looks at each node separately. | It does not ask them. |
| AmneziaVPN and AmneziaWG keys, the TrustTunnel link | Their own node is ready and the resolver is on there. | It does not ask them: the key holds only the node's address. |
| Apps on the mihomo core | Only for AmneziaWG servers, each node separately. | Always, for every VPN server other than AmneziaWG. |
| Other apps that get the list of links (v2rayNG by default, Streisand, Shadowrocket) | Never: they get no DNS from the panel. | |

**Ready** means that the agent is new and the node said it answers at the resolver's address. A short loss of connection or a failed check does not undo it. If a server works through a relay, the exit node has to be ready.

The resolver does not have to be on at every node. If it is on at one node of the subscription at least, the panel sets up the others itself: they accept requests at the same address and pass them to other servers. A node with an old agent cannot do that: until you update it, the whole subscription stays on the fallback servers.

Home devices behind a Keenetic router are answered by the router itself. If a group has its own routing profile for Happ and INCY, and that profile sends the node's address past the VPN or blocks it, the fallback servers stay.

### AmneziaWG and TrustTunnel keys

The DNS is written into the key, so after a change of preset the key has to be fetched again.

- **AmneziaWG.** The panel marks such keys "new key needed" itself.
- **TrustTunnel.** There is no mark. Reload the person's page or open their card again, take the TrustTunnel link there and add it to the app. If the resolver was switched on at the node only just now, wait a minute first: until then the link may hold the fallback servers, and the screen does not show that.

If the resolver was switched on at a node only after the person got the key, the key of that node has to be fetched once more.

You can switch the resolver off at any time, and no key has to be changed: the node goes on answering at the same address and passes the requests to other servers. It does not block ads then.

### If you enter the DNS by hand

The panel usually fills in the address. You need it by hand if a key was issued without the **Mistgate resolver** preset or the app takes DNS from its own settings. Both addresses, each with a copy button, are on the **Resolver** tab, in the card **Addresses for manual setup**: `192.0.2.53` and, with ad blocking, `192.0.2.54`. The card also says which nodes are answering now. A panel on Cloudflare shows only the first address: it does not block ads on the nodes.

1. **Enter the address without `https://`.** This is ordinary DNS on port 53, `https://192.0.2.53` will not work.
2. **If the app asks for two addresses, enter the same one twice.** The panel does the same in the keys. With another server as the second one, some of the requests go past the resolver.
3. **The addresses are the same on all nodes, but they answer only inside the VPN and only where the resolver is on.** On a node without it sites may not open. If so, go back to the previous DNS.

### Ad blocking

It is off in this preset. Turn on **Block ads and trackers in the apps** in it, and besides the apps the nodes with the resolver on start to block ads, by their own lists, for AmneziaWG and TrustTunnel keys as well. The keys have to be fetched again after that.

The lists and your own rules: [the Ad blocking tab](#the-ad-blocking-tab). The **Never block** field works in full in AmneziaWG and TrustTunnel keys. Happ, INCY, Xray JSON, Mihomo and the Mistgate app also keep an ad list of their own, and this field does not override it. In sing-box that list goes away when all nodes of the subscription block ads and the preset has no direct split.

In the Cloudflare edition of the panel the nodes do not block ads, and there is no TrustTunnel. The rest works the same.

### When the node does not answer

An app that already has the node's address does not move to the fallback servers by itself, except Xray JSON. Sites may not open for these people.

1. Open the node's doctor: it shows the reason and offers **Restart the resolver**. The VPN keeps running.
2. If that does not help, give the people another preset and ask them to update the subscription by hand; otherwise it updates by itself, within 12 hours by default. The keys have to be fetched again.

*In the panel*

## The Presets tab

- **Default for everyone**: the preset of everyone who has no preset of their own, on the user or on the group.
- **Presets**: one card per preset, with its badges (**built-in**, **default**, **direct** when its split goes direct, **no ads** when the apps block ads) and the number of people it applies to. The chips **All**, **Russia**, **China**, **Regular**, **No ads**, **For kids**, **Security**, **Own** and **On the node** filter the cards.
- **New preset** opens the editor; a card opens its preset.
- **Mistgate resolver**: a built-in preset where the node itself answers and the servers of the preset are the fallback (see "Mistgate resolver" above). The card under the default preset shows which nodes are ready. Before it becomes the preset for everyone the panel opens a window: on which nodes the resolver is off, does not answer or has an outdated agent, and that AmneziaWG keys and TrustTunnel links have to be fetched again. If you turn the resolver on at a node after that, its keys have to be fetched once more. You can assign the preset before all nodes are ready: a link subscription with a node that is not ready stays on the fallback servers meanwhile.

In the editor, **Use as the default** → **Make default** makes the preset the default. **Danger zone** → **Delete preset** removes it: the people who used it switch to the default preset with their next subscription update. The default preset and the built-ins cannot be deleted. Leaving with unsaved changes asks first.

## The Resolver tab

A node can find the addresses of sites itself. The tab shows how that works on each node.

- **State**: answers, on the fallback path, does not answer, trouble in AmneziaWG, no data, the agent is outdated, or off. Beside it are the shares of answers from the cache and of blocked queries in 24 hours. No log of queries is kept, there are only counters.
- **A switch** for each node; only the owner changes it. The card on the node's **Exit** tab does the same. Before the resolver is switched on at a node in Russia the panel reminds you to check **DNS resolvers for this node**. When the country of a node with the resolver on is changed to Russia, the panel reminds you to check that the node answers by itself.
- **Names sent by apps.** Some apps give the node the name of a site rather than its address. When the resolver is on, it looks such names up for everybody on the node, with the preset or without it, on the direct exit and through WARP. If it fails, ordinary DNS looks the name up, as before.
- **Addresses for manual setup**: the two addresses of the resolver, each with a copy button, and the nodes that are answering now. The card is not there while the resolver is off on all nodes. How to enter them: "If you enter the DNS by hand" above.
- **Who gets the resolver's address**: only people on a preset that gives it out. A link subscription gets it when all its nodes are ready and the resolver is on at one of them at least. An AmneziaWG or TrustTunnel key needs only its own node. Mihomo stays on the fallback servers, except for its AmneziaWG servers. App by app: "Mistgate resolver" above.
- **A node that is off** still forwards requests to other servers if a subscription may have received its address. It does not block ads then.

If the agent of a node is old, update the node first.

## The Ad blocking tab

A node with its own resolver can leave the names of ads and trackers without an answer. People on a preset that gives out the resolver of the node get the blocking when **Block ads and trackers in the apps** is on in it, and so do those who typed the address with ad blocking by hand. When the panel has no such preset, the tab says so, and the lists and rules work only for the address typed by hand.

- **Lists**: HaGeZi Multi NORMAL and the AdGuard DNS filter. They are always on. Each shows how many names it has and when it was updated. When a list did not download, the reason and the time of the next try are beside it, and the owner can press **Try again**. The last copy, if there is one, keeps working.
- **Your own rules**: **Block** adds names to the lists, **Never block** is stronger than both. One name per line, up to 1000 in a field, and subdomains are covered too. Only the owner changes them; every admin can read them. When somebody else changed them meanwhile, nothing is saved over their work: the panel offers to load the new rules and keeps your edits.
- The names of the panel, the subscriptions and the nodes are never blocked, so a rule on a domain above one of them does nothing.
- **Domain check** says whether a name is blocked and which rule decided it: one of a list or your own. Every admin can use it, and the name is not logged. A node also blocks a name by the target of its CNAME, which the check does not see.

The Cloudflare edition does not have this blocking: only a panel on its own server hands the lists out to nodes. The preset option **Block ads and trackers in the apps** works there too.

*Priority*

## Which preset applies

The first that is set wins:

1. the user's own preset (user card → **Access and limits** → **DNS**, or **More** → **DNS** when creating a user);
2. the group's preset (group form → **More** → **DNS**);
3. the default for everyone (**DNS** → **Presets**);
4. the built-in default, **Russia: .ru direct**.

The user card says which preset applies and where it comes from: "set on the user", "from the group" or "the default preset". In the selects, the empty choice names what it inherits: "Default — Russia: .ru direct", "Like the group — AdGuard: no ads".

This is the rule when the person has picked nothing. The owner can let people pick on their page, in two places that never mix: one DNS for the apps on the link (see "DNS for the apps on the link" below) and a DNS for the AmneziaWG keys of each server (see "DNS per server").

*The person's choice*

## DNS for the apps on the link

Happ, the apps on the mihomo core, Xray JSON and sing-box apps have one resolver for the whole subscription. The owner can let a person pick it on their page from a list of presets: one DNS for all servers, in all these apps. A typical list: **Cloudflare + Google** as the default, **AdGuard: no ads**, **Russia: .ru direct**.

### Setting it up

**Subscriptions** → **User page**: turn on **DNS choice on the page**, then, right under it, in **DNS for the apps on the link**, tick the presets a person may pick (their order is their order on the page) and mark one as **default**, or leave **No default**. They are saved with the page settings (`link_dns` in the subscription settings); a real change is written to the audit log as `link_dns_options` (how many presets and the default). The owner and helpers can change it, as every other subscription setting. With nothing ticked the page offers no choice for the apps on the link, as before.

### Which DNS a person's link apps have

The first that applies wins:

1. the person's own pick, while it is still in the list;
2. the user's own preset;
3. the group's preset;
4. the default of the list;
5. the default for everyone, then the built-in default.

A preset you set on a user or a group goes before the default of the list: the person keeps your assignment until they pick themselves. Taking a preset out of the list makes the picks of it fall back to rules 2–5; the picks are kept and work again if you offer the preset again. A deleted preset leaves the list and the picks.

### On the page

At the top of **Servers** the person sees a card named by their apps: **DNS in Happ and other apps that use the link** (the app is the one the page recommends on that device). It shows what applies and **Change**, which opens the same list as the DNS of a server; the default is listed first under its name. The apps get the new DNS with their next subscription update, within the refresh interval (12 hours by default); the page says so. A person who also uses AmneziaVPN keys reads one line under the card: the keys are not affected, their DNS is on each server's card.

The pick is written to the audit log as `page_link_dns_choice`: the person's name and the preset, never the link or an address. It counts against the limit shared by all actions on the page: 20 changes an hour per client network, up to 100 per link in total. Turning **DNS choice on the page** off hides the card and keeps the picks made.

*The person's choice*

## DNS per server

The DNS of the AmneziaWG keys can differ per server (node): the owner lets people choose it on their page, from the presets the owner picked for that node. Nothing changes until the owner turns it on and picks presets for a node.

### Setting it up

1. **Subscriptions** → **User page** → **DNS choice on the page** (`allow_dns_choice`): the switch. Off by default; a panel whose settings were saved before the option existed counts as off. See [User page](user-page.md).
2. **Node** → the **DNS choice on the user page** block: tick the presets offered to people on this node (their order is their order on the page) and mark one as **default**. Only the owner changes it; the change is written to the audit log (`node_dns_options`). A node with no offered presets gives no choice: everything works as before.

The **DNS choice on the user page** block is not the node's **DNS resolvers for this node**: that is the node's own resolver (see "Node DNS is something else" below), not what people's apps ask.

### Which DNS a person has on a node

The first that applies wins:

1. the person's own choice, when the node still offers that preset;
2. the node's default preset;
3. the usual rule: the user's own preset, then the group's, then the instance's, then the built-in one (see "Which preset applies").

### Where it works

| Format | Per server? | How it arrives |
|:--|:--|:--|
| AmneziaVPN and AmneziaWG keys (`.conf`, `vpn://`, QR code) | Yes | The DNS is written inside the key, so the person presses **Get a new key** on their page again. The key itself does not change; the page marks the device "new key needed" with the reason DNS, whenever the DNS that applies to the person on that server differs from the one in the key (their pick, the owner's offered presets or default, an edited or deleted preset). |
| The AmneziaWG proxies of a Mihomo profile (Clash Verge Rev, FlClash and the like) | Yes | At the next subscription update. |
| Hysteria2 in Mihomo | No | One resolver for the whole subscription: the DNS of the apps on the link (see above). A choice per server does not reach it. |
| Happ | No | The same: one resolver for the whole subscription. |
| Xray JSON and sing-box JSON | No | The same: the DNS of the apps on the link, one for all servers. |
| Other base64 apps (v2rayNG, Streisand, Shadowrocket) | No | They get no DNS from the panel at all. |

The node's block says so: "What this node offers a person. Per node, DNS works for AmneziaWG and TrustTunnel keys; the apps on the link have one for all nodes."

### What the person does and what you see

- On their page the row is called **Key DNS**, with a key icon, and it is shown only to a person who uses AmneziaVPN keys (the app is on for them, or they hold a key), on a server that carries keys. A person who uses only the apps on the link does not see it.
- The person picks a preset for each server. The choice is written to the audit log as `page_dns_choice`: the person's name, the node's name and the preset, never the link or an address. It counts against the limit shared by all actions on the page: 20 changes an hour per client network, up to 100 per link in total.
- On the user card, **DNS picked on the page** lists the person's pick for the apps on the link and their choices per node (read only). **Reset** removes all of them (the owner and helpers may); it is written to the audit log as `user_dns_choices_reset`. See [Users and groups](users-and-groups.md).
- Turning the switch off does not reset the choices already made: they keep working until you reset them on the user card.

*By app*

## How each app receives DNS

This table is about the preset that applies to the person: for the apps on the link, the DNS of the apps on the link. A per-server choice reaches only some formats: see "DNS per server". The **Mistgate resolver** preset arrives differently: see "Mistgate resolver".

| App | How the preset arrives | What it can carry |
|:--|:--|:--|
| Happ | A routing profile in the `routing` header of the subscription, applied when the app refreshes it. If the person's group has an own [routing profile](subscriptions/templates.md#routing-for-happ-and-incy), the preset's resolvers go into that profile in place of its own DNS and the preset's split and ad list are not added; INCY gets the same in its `incy://` form. | One resolver for the tunnel and one for direct traffic; plain DNS (port 53 only) and DoH, no DoT. Only the first main server is used. A split works only with **Split domains go direct** on, and then only the split rules with the same servers as the first one (Happ has a single resolver for direct traffic); their suffixes become direct sites. **IPv4 only** is ignored. |
| Apps on the mihomo core | The `dns:` section of the Mihomo YAML. | Plain, DoT and DoH, IPv6 addresses too. The main servers are asked through the tunnel; with **Split domains go direct** on, the split's suffixes are asked at their servers directly and their traffic goes direct. Some Mihomo-based apps ignore the section and use their own. |
| Xray JSON | The `dns` block of every config, and a routing rule `port 53 → dns-out` that hands the DNS queries of the device's apps to it. | Plain DNS (any port) and DoH, no DoT. Every main server, in order: Xray asks the next one when a query fails. The main servers are asked through the tunnel. With **Split domains go direct** on, the split's suffixes are asked at their own servers and their traffic goes direct. Only IPv4 addresses of resolvers are used and only IPv4 answers are asked for, whatever **IPv4 only** says. With no preset that Xray can carry, the config has no `dns` block and the app uses its system resolver. |
| sing-box JSON | The `dns` block of the profile, and `hijack-dns`, which hands the DNS queries that reach the tunnel to it. | Plain DNS, DoT and DoH. One main resolver: the first of the preset, no fallback; it is asked through the tunnel. With **Split domains go direct** on, the split's suffixes are asked at their own resolver directly and their traffic goes direct. IPv4 only. With no preset that sing-box can carry (or no DNS module), the profile uses a local fallback: the system resolver, which resolves outside the tunnel. |
| AmneziaVPN and AmneziaWG apps | `DNS =` in the `.conf`, the two DNS fields of the `vpn://` key. | Exactly two plain IPv4 addresses: the first two of the main servers. No split, no country lists. When the preset has no plain IPv4 server, 1.1.1.1 and 8.8.8.8 are written and the key window says so. |

Without a split, Happ's direct resolver is set to the main one too, so a site a person's own Happ rules send direct still uses the preset (an ad-blocking preset stays ad-blocking).

Routing by country or by suffix never reaches an AmneziaVPN key: a key holds addresses, not domains. Keeping Russian services off the node's address in such a key is a separate kind of key, **Russian services direct** ([AmneziaWG](amneziawg.md#key-russian-services-direct)): it works by IP ranges of the big services, not by domain, and the DNS preset has no part in it. The whole country by domain is what AmneziaWG inside a Mihomo profile does.

*Timing*

## When a change reaches people

- **Apps on the link** (Happ, apps on the mihomo core, Xray JSON and sing-box apps) get it with their next subscription update: within the refresh interval, 12 hours by default. A person can refresh the subscription by hand.
- **AmneziaVPN and WireGuard** only in new keys: the DNS is written into the key, so a person gets the new servers when they download their key again and import it (or a new one). A WireGuard file is on [their page](wireguard.md#what-the-person-sees) or comes from you.

Every DNS select (the default, a group's, a user's) says the same under it: "When it arrives: the apps on the link (Happ) with the next subscription update; AmneziaVPN and WireGuard only in new keys." The brackets name the link apps of the **User page** tab.

*Not the same thing*

## Node DNS is something else

Two things on the node side also involve DNS, and neither is a preset (the **DNS choice on the user page** block of a node only chooses which presets people may pick: see "DNS per server"):

- **DNS resolvers for this node** on the node's **Exit** tab: the addresses the node and its VPN engines resolve names with, the names in its users' traffic included. The default, **Server's own resolver**, is an empty list: the node uses whatever the server uses (some hosters allow only their own resolvers). **Yandex DNS** (`77.88.8.8`, `77.88.8.1`), **Cloudflare + Google** (`1.1.1.1`, `8.8.8.8`) and **Custom DNS** (IP addresses of your own, up to 8) are choices you make; pick Yandex DNS for a node in Russia, so Russian services such as gosuslugi.ru resolve reliably. If the Mistgate resolver is on at the node, leave **Server's own resolver**. For a node in China, use **Custom DNS** with AliDNS and DNSPod (`223.5.5.5`, `119.29.29.29`). See [Nodes](nodes.md) and [Hysteria2](hysteria2.md).
- **The server's system resolver** is the host DNS used by apt and certificate renewal. Doctor checks it and can offer to set it to the node's resolvers or, when the node has none, to Yandex DNS in Russia, AliDNS and DNSPod in China, and Cloudflare + Google elsewhere. See [Health](../operations/health.md).

A preset, on the other hand, goes to the apps in the subscription and is the same on every node the person can use, unless the person chose a DNS for the keys of a server (see "DNS per server"): switching servers does not change it. For example, **Russia: .ru direct** sends Russian domains to Yandex DNS directly and everything else to Cloudflare and Google through the VPN, whichever node the person is on.

*Rights*

## Who can do what

Creating, editing and deleting presets are for the owner: a preset decides which resolvers people's traffic trusts. The owner and helpers choose the default for everyone and the presets offered for the apps on the link (both are subscription settings) and pick a preset for a user or a group. Every admin can see the presets. Choosing the presets a node offers is for the owner; resetting a person's choices on the page is for the owner and helpers; every admin can read them. MCP tokens cannot do any of this.

Where to go next:

- [Subscriptions](subscriptions.md): the link, formats and templates
- [Client apps](client-apps.md): what each app can do
- [User page](user-page.md): where a person picks their DNS
