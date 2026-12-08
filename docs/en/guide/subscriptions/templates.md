---
title: "Templates and headers"
description: "Your own response headers, your own Mihomo profile for chosen groups and your own routing profile for Happ and INCY."
meta:
  Changes templates and profiles: "only the owner"
  Headers of your own: "up to 20 rows"
  Mihomo templates: "up to 20"
---

- **Response headers.** Headers of your own on the subscription answer, such as the `flclashx-*` headers FlClashX reads.
- **Mihomo templates.** Your own profile for chosen groups: your proxy groups, rules and rule lists. The panel puts the person's servers in.
- **Routing.** Your own profile for Happ and INCY: what goes direct, what goes through the VPN and what is blocked.

*Tab*

## Response headers

The **Response headers** tab adds headers of your own to the subscription answer: the `flclashx-*` headers FlClashX reads for its service name, logo, view, widgets and settings, for example. The headers the panel sets itself are listed in [What the apps receive](apps.md#what-the-apps-receive).

Each header is one row, with:

| Field | What it does |
|:--|:--|
| **Name** | An HTTP header name: Latin letters, digits and the symbols `- _ . ! # $ % & ' * + ^ ~` (the characters RFC 9110 allows in a token), up to 64 characters. It goes out in the spelling you typed. |
| **Value** | Up to 1000 bytes, with no line break or other control character. Only plain ASCII goes as it is. |
| **Send as base64** | The panel sends `base64:` and the base64 of the value, the way it sends the title. Needed for any other text, such as «Мой VPN». |
| **Formats** | **All formats**, or a choice of **Link list (base64)**, **Mihomo YAML**, **Xray JSON** and **sing-box JSON**: the format of the answer the app gets. |
| **Groups** | **Every group**, or **Chosen groups**. A group that is deleted drops out of the row at the next save; a row with no group left goes to nobody. |

The rows are in order: when two rows of one name apply to an answer, the first is sent. Up to 20 rows and 4096 bytes in all as sent (a proxy in front of the panel buffers the headers of an answer in 4 or 8 KiB).

A header goes with an answer that serves the person, and only with that. A refusal ([device limit, a blocked device, an app with no device ID](apps.md#what-the-app-shows-when-a-device-is-refused)), the note a person without access gets, and the user page carry none of them: they stay as they are.

**Names the panel keeps** are refused when you save, in any case: every header listed in [What the apps receive](apps.md#what-the-apps-receive) and in the refusal table, the families `X-Hwid-*`, `Profile-*`, `Subscription-*`, `Ping-*` and `Mistgate-*`, and the headers of the web server and the platform (`Content-*`, `Cache-Control`, `Set-Cookie`, `Location`, `Vary`, `ETag`, `Connection`, `Transfer-Encoding` and the other hop-by-hop headers, `Strict-Transport-Security`, `Access-Control-*`, `Sec-*` and so on). The tab shows the whole list. The panel's part of it comes from the code that sets the headers, and a test of that code fails when it sets a header that is not on the list, so a header the panel starts to send is kept from the same release.

**What an app gets** shows what one person's answer to one User-Agent carries of the rows on the screen, saved or not: pick a person, type a User-Agent or take a sample. The headers are shown as they go out (a base64 row with its `base64:` text). For a browser, a rule that answers as an unknown link, and a person without access it says why there is nothing. The panel's own headers are not part of it.

Changes wait for **Save**; **Discard** drops them. They apply at the next fetch, within a minute, without a restart. The Cloudflare edition serves them the same way.

*Tab*

## Mihomo templates

By default the Mihomo YAML is the panel's own profile: your servers, one group to pick from, an `Auto` group and the DNS of the person's preset. The **Mihomo templates** tab lets you write your own profile for chosen groups: your proxy groups, rules and rule lists, with the person's servers put in. A person gets the template assigned to their primary group, or the panel's own profile if no template is assigned. Additional groups affect access, not the choice of template or its blocks.

Only the owner changes templates. A template is the whole config its people get, with the `proxy-providers` and rules it names, which is more than the other settings of this section. A helper reads the templates and uses the preview, but a save of theirs that adds, deletes or changes a template (its name, text or groups) is refused with `mihomo_templates_owner_only`; the rest of the settings stay open to them. The same holds for a token: an agent changes a template only through the owner's approval of its plan.

The tab lists the templates (name, groups, size, a mark for errors and warnings). **Add template**, **Duplicate** (for a second device, start from a copy of the first) and **Delete** work on the list; a template has a **Name**, its **Groups** (a group already in another template is shown as taken) and the YAML text, which you type, paste or load with **Load .yaml**. Nothing is saved before **Save**. A change reaches people with their next fetch (in the Cloudflare edition, within a minute).

### Sharing one template across groups

Separate templates and blocks do not replace each other: the panel first picks the template by a person's primary group, then keeps or drops the blocks inside it for that same group. Blocks suit devices that differ by a few lines (ports, `tun`, a few rules); if most of the file differs, separate templates are simpler.

New templates include a commented-out group block example. To activate it, assign the template to the group you want, use its name in the opening marker, and remove the extra `# ` from the three example lines.

Assign the same template to Router and Phone. Select lines in the highlighted editor, click **Set groups for these lines**, and pick Router. Open **Blocks** beside **Source variant** to jump to a block or change its groups:

```yaml
mode: rule
# @mistgate-if ["Router"]
redir-port: 1182
tproxy-port: 1181
# @mistgate-end
```

Directives start in the first column, even inside a list. Use LF or CRLF line endings and keep the YAML lines at their original indentation. A list matches any of its primary groups; a nested block matches only if the same group is in every enclosing list. For example, a Phone block inside a PC/Phone block applies only to Phone. Select lines inside a block to add a nested condition, or place the cursor inside to change the innermost block. Removing a condition leaves the YAML in place and may share it with more groups. Any outer and inner conditions still apply. The shared part and each assigned variant must be valid.

Validation checks at most 1 MiB of resolved YAML across the shared part and distinct variants of one template.

Line numbers in the editor refer to the source, even when sections are folded. Choose a group under **Source variant** to dim lines that will not be in its config. The read-only preview numbers the generated YAML separately, displays emoji as characters rather than YAML escapes, supports folding and search (`Ctrl+F`), and **Copy YAML** copies the complete preview, including folded sections.

Download the source to move a template to another panel. On import, match all group names with local groups not assigned to another template, then confirm and save. Manually written secrets remain in the file. Do not load this source into Mihomo directly: it ignores directive comments. Subscription responses contain the resolved config.

### What the panel changes

The panel touches three keys of the root and leaves the rest as you wrote it, with comments, anchors, `<<` and the order of the keys:

| Key | What the panel does |
|:--|:--|
| `proxies` | Puts the person's servers **first**, before the proxies you wrote. A missing key (or `null`) is created. |
| `proxy-groups` | Expands groups that opt in to panel order (see below). Also adds `Auto` at the end while **Automatic server choice** is on and the template has no group of that name, even for a person with one server, so your groups can refer to it. It is a `url-test` over the person's servers (not over your own `proxies`). |
| `dns` | Only when the template has none: the resolvers of the person's DNS preset, with `respect-rules: true`. Nothing else of the preset is added (see below). |

Everything else is yours: `rules`, `rule-providers`, `proxy-providers`, `tun`, the ports. The rules of the person's DNS preset (blocked ads, the split, countries) are **not** added to a template, because the order of the rules and the `MATCH` are yours; write them in the template if you need them. When the template has its own `dns`, the person's DNS preset and their pick on the page do not apply to the Mihomo apps (the other apps keep them).

The panel names the person's servers by the [server name template](apps.md#names-texts). If one of those names is one that a proxy or group of the template already has, or a name of the Mihomo core (`DIRECT`, `REJECT`, `REJECT-DROP`, `PASS`, `COMPATIBLE`, `GLOBAL`), the server gets ` ·` added to its name. The names in your template are never changed, and none of them may be a core name.

### Getting the servers into your groups

Do not write a person's server name in a group: the servers differ from person to person, and a name a person does not have makes Mihomo refuse the whole file. The save refuses it too. You can refer to `Auto` for speed-based selection over the person's servers when the panel adds that group.

To use panel order, set `mistgate-ordered-proxies: true` on each proxy group you want to change. New templates start with this flag in their `Proxy` group. When rendering a subscription or preview, Mistgate keeps the entries already listed in the group's `proxies`, then appends the person's matching servers in panel order, then matching proxies declared in the template in declaration order, without adding names already present. Mistgate leaves the flag in the saved template but removes it from the rendered YAML. If no members match and the group has neither explicit members nor providers, the panel uses `empty-fallback`, or `COMPATIBLE` if it is not set.

Saved templates are not migrated. Without the opt-in, `include-all-proxies` and `include-all` keep their native Mihomo behavior, which sorts the automatically included local proxies by name. To switch an existing group:

- Replace `include-all-proxies: true` with `mistgate-ordered-proxies: true`. Keep any existing `include-all-providers` or `use` as written.
- Replace `include-all: true` with `mistgate-ordered-proxies: true` and `include-all-providers: true` to keep all providers. To use only selected providers in a specific order instead, leave `include-all-providers` off and list them in `use`. When all providers are enabled, Mihomo ignores `use`.
- Remove or set to `false` both native local inclusion flags, including any inherited through `<<`: the panel rejects either one set to `true` alongside the opt-in. Check the preview, save, then refresh the subscription in the app.

With the opt-in, the panel applies `filter` to the final names of the proxies it adds, not to the members you listed explicitly. Providers stay dynamic in Mihomo; the panel leaves `filter`, `exclude-filter` and `exclude-type` in the output. Use `filter: "Germany"` to match by name, not by IP or actual location. With providers and multiple backtick-separated expressions, Mihomo collects matches in expression order across all sources, including explicit members: `Auto` may no longer be first in a `select` group. A client's display sort by name or latency can differ from the order the core uses, including for `fallback`.

**Before downgrading:** Replace the new flag with `include-all-proxies: true` in groups that rely on it. An older panel does not expand the flag, so a group can be left without members and Mihomo can reject the profile.

A template for the group `ROUTER`, written with made-up names:

```yaml
# ROUTER: a transparent proxy for the home network
mixed-port: 7890
redir-port: 7892
allow-lan: true
mode: rule

proxy-groups:
  - name: Proxy
    type: select
    mistgate-ordered-proxies: true
    proxies: [Auto, DIRECT]   # Auto is the group the panel adds
  - name: Germany
    type: url-test
    mistgate-ordered-proxies: true
    filter: "Germany"
    url: https://www.gstatic.com/generate_204
    interval: 300

rule-providers:
  ads:
    type: http
    behavior: domain
    format: mrs
    url: https://rules.example.com/ads.mrs
    interval: 86400

rules:
  - RULE-SET,ads,REJECT
  - DOMAIN-SUFFIX,example.com,DIRECT
  - GEOIP,LAN,DIRECT,no-resolve
  - DOMAIN-SUFFIX,example.org,Germany
  - MATCH,Proxy
```

A person in `ROUTER` gets their servers at the top of `proxies`, expanded `Proxy` and `Germany` member lists, `Auto` at the end of `proxy-groups`, and a `dns` section.

### What a save checks

The limits: 20 templates, 64 KiB each and 256 KiB in all; a name of 1 to 60 characters (the same name in another letter case counts as the same); at most 100 groups in one template; a group in one template only. A group you delete drops out of its template at the next save.

The save refuses a template when:

- the text is not valid UTF-8 or YAML, holds a second document (`---`), a key given twice, or aliases that expand far beyond the text;
- the root is not a mapping or has `<<`, or `proxies` or `proxy-groups` is not a plain list (an alias there would let the panel change the anchor too);
- a proxy has no `name`, a group has no `name` or `type`, names repeat, or one is a core name;
- a group refers in its `proxies` to a name that is no proxy or group of the template, no core name and not `Auto` (while the panel adds that group), or in `use` to a provider you did not define;
- `mistgate-ordered-proxies` is not a YAML boolean, or a group enables it alongside `include-all-proxies` or `include-all` or shares its name with a proxy provider;
- an opted-in group has an invalid `filter` regular expression or matching exceeds the time limit;
- the panel cannot build a profile from it with three sample servers, one with a long name.

If matching runs out of time, the preview reports an error and the subscription refresh fails instead of sending the built-in profile. On Cloudflare Workers the clock does not advance during matching, so the Worker's CPU limit is the backstop.

Other findings do not stop a save and show in the preview as **Worth a look**: no group takes the person's servers (add `mistgate-ordered-proxies: true` or refer to `Auto`); the template has its own `dns`; the person's DNS preset has ad, split or country rules that the template does not get; the template has its own `Auto`, so the panel adds none; a rule sends to a name that is nothing in the template; no group is chosen. The panel does not check the rest of Mihomo's keys: run the file in Mihomo for that.

### Preview

**Preview** builds the profile of one person from the text on the screen, saved or not: pick a person (any person, not only one of the chosen groups) and read the YAML their link would give. The servers show only name, type, address and port, never a key or a password; nothing is saved and no device is created. It also says which template that person gets today and why, for example that they are in a group no template names, so they get the panel's own profile.

### Who gets the template

The template goes only into the **Mihomo YAML** answer of a link, to people whose subscription is on. A person whose subscription is off, expired or over the quota gets the panel's own profile with the note that says so, and so does a person none of whose servers can be put in a Mihomo profile (for example, only AmneziaWG servers while **AmneziaWG in apps on the link** is off): an empty `url-test` would break the file. The other formats (link list, Xray JSON, sing-box JSON) do not use templates. kl!ck reads only the `proxies` of the profile and keeps its own groups, rules and DNS: the proxies of your template show up in its list, its `proxy-providers` do not.

### Addresses in a template

The panel never opens an address from a template, and a save does not check that a list or a provider answers. The apps of your people do: each app downloads the `rule-providers` and `proxy-providers` itself. The host sees the person's IP address and the time of the request, and a `proxy-providers` source can add servers you do not control. Use hosts you trust.

Everything in a template is seen by every person of its groups, and by every admin, read-only ones too: the comments, and any token in the URL of a list. Keep secrets out of it. An agent that reads a template over [MCP](../../reference/mcp.md) gets it with query strings and long path segments cut, and cannot write such a text back; the owner's approval card for a change lists the hosts the template's addresses name.

### Keep it compact

The panel reads and writes the template again for every fetch. A template of 14 KB costs about 6 ms of processor time in the Cloudflare edition, one of 64 KiB about 27 ms. Put the rules in `rule-providers` instead of thousands of lines of `rules`.

### If you had one file with a block per device

The panel has no markers that cut one file by group. Make a template for each group: copy the file, delete the blocks of the other devices in each copy and give each copy to its group (**Duplicate** makes the copy). One group, one template: renaming a group breaks nothing.

A panel rolled back to a version without templates drops them from the settings at its next save of these settings: keep the texts elsewhere before you roll back.

*Tab*

## Routing for Happ and INCY

Happ and INCY have their own routing: what goes out directly, what goes through the VPN and what is blocked. The **Routing** tab gives them a profile of yours, for the groups you choose. Without one they get what they got before: the DNS of the person's preset as a profile (Happ since the DNS presets came, INCY too, with its own `incy://` scheme: the two apps read the same fields).

Only the owner changes the profiles, as with the [Mihomo templates](#mihomo-templates). A profile decides what goes outside the VPN for everybody in its groups. A helper reads the tab and sees what each profile holds, but a save of theirs that adds, deletes or changes a profile (its text, mode or groups) is refused with `routing_profiles_owner_only`; the rest of the settings stay open to them. The same holds for a token: an agent changes a profile only through the owner's approval of its plan.

### Getting the profile in

Make the profile where you already have it: in 3x-ui (the routing rules of a subscription), in Happ or in INCY. They give you a link like `happ://routing/onadd/eyJ…` or `incy://routing/onadd/eyJ…`. Paste it into **Link, base64 or JSON** of a new profile. These work as well:

- the link of any scheme (`sbx://routing/add/…`) or none (`://routing/onadd/…`), the way INCY's header has it;
- the bare base64 of the JSON, with or without the padding;
- the JSON itself: an object with `Name`, `GlobalProxy`, `DirectSites`, `DirectIp`, `ProxySites`, `ProxyIp`, `BlockSites`, `BlockIp`, `DnsHosts`, `Geoipurl`, `Geositeurl`, `DomainStrategy`, `FakeDNS`, `LastUpdated`, the DNS fields `RemoteDNSType`, `RemoteDNSDomain`, `RemoteDNSIP`, `DomesticDNSType`, `DomesticDNSDomain`, `DomesticDNSIP` (and the older `RemoteDns`, `DomesticDns`) and `useChunkFiles`.

A link `…/routing/off` (it only turns routing off) and an auto-updating `…/autorouting/…` (it holds the address of a profile, not a profile) are refused with the reason.

The panel reads the text at once and shows what it found in words, beside the list: the name the app will show, how many sites and addresses go direct, through the VPN and to the block list, what the rest does (`GlobalProxy`), the geo files and where they come from, how the profile reaches the app, and the fields it left out. A text it cannot read is refused with the reason (not a JSON object, a field of the wrong type, no routing field at all, a geo file or DoH address that is not `https`, a profile over 32 KiB) and cannot be saved.

### What the panel keeps

The panel does not pass your text on. A save reads it into the fields the two apps document, checks their types and stores the JSON it writes out of them; the answer to the app carries only that. A field of the pasted text that is not among them (an app may add one tomorrow) is **left out**, and the tab names it. The header is a fixed prefix and base64, whatever the text says. Addresses of geo files and of DoH are taken only as `https://`, without a login. The panel never opens them: the apps of your people do, so use hosts you trust.

The name of the profile is its `Name` (a profile without one is called `Routing`). Names are unique without regard to case: an app that gets a profile of a name it has already updates it, it does not add another. Put a new `LastUpdated` (Unix time) into the profile when you change it: both apps take an update only when it is higher than the one they have.

### Who gets it

Each profile is for **All groups** or for chosen **Groups**, and has a mode: **Adds it and turns it on** (`onadd`) or **Only adds it** (`add`: the app turns it on once the geo files are downloaded, or the person does). A pasted link sets the mode it says. A person gets the profile of their **main group**; the extra groups they are in do not count. A person whose main group no profile names gets the profile for all groups, and without one, the DNS profile as before. A group is in one profile only, and one profile is for all groups: the tab and the save refuse anything else.

### Where it goes

Only the link list of a person whose subscription is on, and only to **Happ** and **INCY** (INCY is told by `INCY/<version>/<platform>` in the User-Agent). Each gets the link in its own scheme. A device that the [device limit](apps.md#device-limit-for-apps-on-the-link) turns away gets none of your rules (it keeps what it got before). The other formats and apps (Mihomo YAML, Xray JSON, sing-box JSON, any other app) are not changed.

A link of at most 3000 bytes goes in the `routing` header. A proxy in front of the panel buffers the headers of an answer in 4 or 8 KiB; the panel's own take about 1 KiB and your own response headers up to 4096 bytes, so 3 KiB is what is left. A longer profile goes as one line of the subscription after the servers, where both apps read a routing link (their documentation shows it there); the tab says which of the two a profile takes.

### The DNS of the person

The DNS of a profile is not yours to fix: the DNS fields of the profile (`RemoteDNS*`, `DomesticDNS*`, the older aliases) are replaced by those of the person's DNS preset, and its host pins are added to `DnsHosts`. Your rules (`DirectSites`, `ProxySites`, `BlockSites` and the address lists), the geo files and the rest stay as you wrote them. The preset's own split and ad list are **not** added to a profile of yours: with your profile the rules are yours alone. A preset with no server the apps can take (DoT only, say) leaves the DNS written in your profile as it is.

### Limits

Up to 20 profiles, 32 KiB each once read (128 KiB of pasted text). Changes wait for **Save**; **Discard** drops them. They reach people with their next fetch, within a minute.

The format follows the documentation of the two apps (Happ: dev-docs/routing; INCY: docs.incy.cc, Routing and Subscription format). The panel has not been run against the apps themselves: whether INCY takes a `happ://` link, and exactly how each reads a routing line in a base64 body, was not checked on a device.

*Next*

## Next steps

- [The link and formats](link.md): who gets the Mihomo YAML and the link list
- [DNS](../dns.md): the person's DNS preset in a template and in a profile
- [MCP](../../reference/mcp.md): how an agent reads and changes templates
