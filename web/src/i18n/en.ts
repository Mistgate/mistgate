// English is the source of truth: ru.ts is type-checked against this shape.
// Use {name} placeholders for values; no hard-coded text in components. A message with several forms
// separated by "|" is a plural (see tn() in index.ts).
import { en as opsEn } from "./ops";
import { en as profilesEn } from "./profiles";
import { en as usersEn } from "./users";
import { en as securityEn } from "./security";
import { en as subsEn } from "./subs";
import { en as healthEn } from "./health";
import { en as updatesEn } from "./updates";
import { en as awgEn } from "./awg";
import { en as warpEn } from "./warp";
import { en as integrationsEn } from "./integrations";
import { en as telegramEn } from "./telegram";
import { en as portsEn } from "./ports";
import { en as editionEn } from "./edition";
import { en as checksEn } from "./checks";
import { en as decoyEn } from "./decoy";
import { en as bulkEn } from "./bulk";
import { en as countryEn } from "./country";
import { en as probesEn } from "./probes";
import { en as connectionsEn } from "./connections";
import { en as journalEn } from "./journal";
import { en as relayEn } from "./relay";
import { en as waysEn } from "./ways";
import { en as tgproxyEn } from "./tgproxy";
import { en as clientcompatEn } from "./clientcompat";
import { en as protocolsEn } from "./protocols";
import { en as aiEn } from "./ai";
import { en as graphEn } from "./graph";
import { en as waysgraphEn } from "./waysgraph";
import { en as fleetmapEn } from "./fleetmap";
import { en as observabilityEn } from "./observability";
import { en as debugEn } from "./debug";
import { en as resourcesEn } from "./resources";
import { en as tasksEn } from "./tasks";
import { en as followupEn } from "./followup";
import { en as osupdatesEn } from "./osupdates";
import { en as fleetuiEn } from "./fleetui";
import { en as clientlogsEn } from "./clientlogs";
import { en as trusttunnelEn } from "./trusttunnel";
import { en as dnstunnelEn } from "./dnstunnel";
import { en as mistEn } from "./mist";
import { en as tcpshareEn } from "./tcpshare";
import { en as subhostEn } from "./subhost";
import { en as submirrorEn } from "./submirror";
import { en as shellEn } from "./shell";
import { en as hideEn } from "./hide";
import { en as nodesviewEn } from "./nodesview";
import { en as nodeswaysEn } from "./nodesways";
import { en as userslistEn } from "./userslist";
import { en as userspageEn } from "./userspage";
import { en as profilenewEn } from "./profilenew";
import { en as settingspageEn } from "./settingspage";
import { en as aipageEn } from "./aipage";
import { en as igpageEn } from "./igpage";
import { en as igregEn } from "./igreg";
import { en as aspageEn } from "./aspage";
import { en as nodeshareEn } from "./nodeshare";
import { en as channelEn } from "./channel";
import { en as countrynowEn } from "./countrynow";
import { en as dnspageEn } from "./dnspage";
import { en as sniEn } from "./sni";
import { en as peoplenotifyEn } from "./peoplenotify";
import { en as guardEn } from "./guard";
import { en as nodepresetEn } from "./nodepreset";
import { en as resolverEn } from "./resolver";
import { en as adblockEn } from "./adblock";
import { en as routerpageEn } from "./routerpage";
import { en as routerloginEn } from "./routerlogin";
import { en as overviewEn } from "./overview";
import { en as windowsEn } from "./windows";
import { en as nodepageEn } from "./nodepage";
import { en as nodewaysEn } from "./nodeways";
import { en as subspnEn } from "./subspn";
import { en as subshxEn } from "./subshx";
import { en as subsrtEn } from "./subsrt";
import { en as subsdnsEn } from "./subsdns";
import { en as usersgroupEn } from "./usersgroup";
import { en as usersextraEn } from "./usersextra";
import { en as decoysitesEn } from "./decoysites";
import { en as planwordsEn } from "./planwords";
import { en as profilespageEn } from "./profilespage";
import { en as profileversionsEn } from "./profileversions";
import { en as healthpageEn } from "./healthpage";
import { en as reachpageEn } from "./reachpage";
import { en as updatespageEn } from "./updatespage";
import { en as profilesrvEn } from "./profilesrv";

// The shell, auth and navigation copy. The screens' own copy lives next to their owners: ops.ts (overview, nodes,
// settings), users.ts and profiles.ts; `en` below is all of it, so `MessageKey` covers every key.
const core = {
  "common.loading": "Loading…",
  "common.retry": "Try again",
  "common.undo": "Undo",
  // a name from data inside a sentence, in the language's quotes
  "common.quoted": "“{name}”",
  // "label: value" where the label and the value are separate texts; the colon belongs to the language (full-width in Chinese)
  "common.labeled": "{label}: {value}",
  // a change or a span, "before → after"; the arrow points the way the language reads
  "common.fromTo": "{from} → {to}",

  // the pager at the bottom of a long list (components/ui/pagination.tsx)
  "pager.nav": "Pages",
  "pager.range": "Showing {from}–{to} of {total}",
  "pager.rangeFrom": "Entries {from}–{to}",
  "pager.count": "{n} entry|{n} entries",
  "pager.prev": "Back",
  "pager.next": "Next",
  "pager.prevAria": "Previous page",
  "pager.nextAria": "Next page",
  "pager.page": "Page {n}",
  "pager.pageOf": "{page} of {count}",
  "pager.perPage": "{n} per page",
  "pager.perPageLabel": "Rows per page",
  "pager.newer": "Newer",
  "pager.older": "Older",
  "pager.toNewest": "To newest",
  "pager.newerAria": "Newer entries",
  "pager.olderAria": "Older entries",
  "pager.toNewestAria": "Back to the newest entries",

  "nav.overview": "Overview",
  "nav.nodes": "Nodes",
  "nav.users": "Users",
  "nav.profiles": "Profiles",
  "nav.subscriptions": "Subscriptions",
  "nav.health": "Health",
  "nav.reachability": "Reachability",
  "nav.updates": "Updates",
  "nav.integrations": "Integrations",
  "nav.settings": "Settings",
  "nav.more": "More",
  "nav.main": "Main navigation",
  "nav.skip": "Skip to content",
  "nav.group.setup": "Setup",
  "nav.group.ops": "Operations",

  "section.overview.desc": "Fleet health at a glance, node cards, traffic and the latest events.",
  "section.nodes.desc": "Servers in your fleet, their protocols, load and the wizard to add a new one.",
  "section.users.desc": "People with access: apps, devices, traffic quotas and expiry dates.",
  "section.profiles.desc": "Ready-made protocol setups that you roll out to nodes and users.",
  "section.subscriptions.desc": "Subscription formats, delivery rules and the page users see.",
  "section.health.desc": "Alerts, client-eye checks and the fleet doctor.",
  "section.reachability.desc": "Whether the nodes open from inside a country: the sources, each node’s verdict and its week.",
  "section.updates.desc": "Panel and node agent versions, staged rollouts and rollback.",
  "section.integrations.desc": "Telegram alerts: every admin links their own chat.",
  "section.settings.desc": "Admins, security, backups and domains.",
  "section.empty": "Nothing here yet",

  "header.search": "Search nodes, users and sections",
  "header.language": "Language",
  "header.theme": "Theme",
  "header.signOut": "Sign out",
  "header.version": "Panel version {version}",
  "stale.title": "The panel was updated to {version}",
  "stale.msg": "Reload the page so the admin works with the new version.",
  "stale.reload": "Reload",
  "stale.expand": "Show the reload notice",
  "header.source": "Source code",
  "header.star": "Star on GitHub",

  "health.none": "No nodes",
  "health.ok": "Fleet is healthy",
  "health.okShort": "All good",
  "health.problems": "{n} problem|{n} problems",

  "palette.title": "Command palette",
  "palette.placeholder": "Node, person, section or action",
  "palette.empty": "Nothing found",
  "palette.searching": "Searching…",
  "palette.nodes": "Nodes",
  "palette.users": "People",
  "palette.places": "Sections",
  "palette.actions": "Actions",
  "palette.createUser": "Add a person",
  "palette.newToken": "New API token",
  "palette.newProfile": "New profile",
  "palette.approvals": "Approvals",

  "role.owner": "Owner",
  "role.helper": "Helper",
  "role.readonly": "Read-only",
  "role.unknown": "Admin",

  "status.ok": "Healthy",
  "status.warn": "Attention",
  "status.bad": "Broken",
  "status.off": "Off",
  "status.busy": "Updating",
  "status.blip": "Host blip",

  "settings.interface": "Interface",
  "settings.system": "System",
  "settings.admins": "Admins",
  "settings.security": "Security",
  "settings.sessions": "Sessions",
  "settings.audit": "Audit",
  "settings.backups": "Backups",
  "settings.domains": "Domains",
  "settings.nav": "Settings sections",
  "settings.language": "Language",
  "settings.theme": "Theme",
  "settings.theme.dark": "Dark",
  "settings.theme.light": "Light",
  "settings.accent": "Accent colour",
  "settings.accent.follow": "Like the panel",
  "settings.accent.own": "This device has a colour of its own",
  "settings.accent.reset": "Reset",
  "settings.accent.custom": "Custom",
  "settings.accent.mint": "Mint",
  "settings.accent.lavender": "Lavender",
  "settings.accent.sky": "Sky",
  "settings.accent.sand": "Sand",
  "settings.accent.rose": "Rose",
  "settings.accent.sage": "Sage",
  "settings.local": "These choices are kept on this device only.",
  "settings.fx": "Reveal animation",
  "settings.device": "Only on this device",

  "auth.setup.welcomeTitle": "Hi!",
  "auth.setup.welcomeBody": "This is {brand} — a panel for your VPN servers. Pick a language first; you can change it later.",
  "auth.next": "Next",
  "auth.setup.adminTitle": "Create the admin",
  "auth.setup.adminBody":
    "A passkey is best: sign in with a fingerprint or Face ID, no passwords. The key lives only on your device.",
  "auth.login": "Login",
  "auth.password": "Password",
  "auth.code": "Authenticator code",
  "auth.createPasskey": "Create passkey",
  "auth.waitingPasskey": "Waiting for passkey",
  "auth.setup.passkeyHint": "The browser will ask for a fingerprint, face or PIN",
  "auth.setup.otherWay": "password + authenticator code",
  "auth.setup.totpScan": "Scan with Google Authenticator, 1Password or Aegis",
  "auth.setup.createAdmin": "Create admin",
  "auth.setup.doneTitle": "Done",
  "auth.setup.doneBody": "Admin created. What next?",
  "auth.setup.addFirst": "Add your first node",
  "auth.setup.addFirstBody": "You’ll need a server with Ubuntu or Debian and root over SSH. The panel gives you the install command.",
  "auth.setup.later": "Later, let me look around first",
  "auth.recover.title": "Reset sign-in",
  "auth.recover.body": "You get a new password and a new authenticator code. Every session of this admin ends; passkeys stay.",
  "auth.recover.loginHint": "The login of the admin to reset. An admin with only passkeys gets this login.",
  "auth.recover.refused": "Nothing was reset.",
  "auth.recover.whichAdmin": "Not clear whose sign-in to reset. Enter the admin’s login and try again.",
  "auth.recover.submit": "Reset sign-in",
  "auth.recover.doneTitle": "New sign-in details",
  "auth.recover.doneBody": "For {admin}. Save the password and scan the QR code now.",
  "auth.recover.password": "New password",
  "auth.recover.onceTitle": "Shown only once.",
  "auth.recover.onceBody": "After a reload or leaving this page they cannot be shown again.",
  "auth.recover.nextTitle": "Next",
  "auth.recover.nextSignIn": "Sign in with this login, the password and a code from the app.",
  "auth.recover.nextPasskey": "Add a passkey in Settings → Security and remove the lost one there.",
  "auth.recover.sessions": "Signed out everywhere: {n} session ended.|Signed out everywhere: {n} sessions ended.",
  "auth.recover.linkTitle": "This link does not work",
  "auth.recover.linkBody": "It is incomplete, expired or already used. A recovery link works once, within 30 minutes. Get a new one on the computer with the key file:",
  "auth.login.title": "Sign in to the panel",
  "auth.login.body": "admin · {host}",
  "auth.login.passkey": "Sign in with passkey",
  "auth.login.passkeyHint": "Fingerprint, Face ID or a security key",
  "auth.login.otherWay": "another way",
  "auth.hideOtherWay": "hide",
  "auth.login.submit": "Sign in",
  "auth.checking": "Checking…",
  "auth.noPasskeyTitle": "This browser can’t do passkeys.",
  "auth.noPasskeyBody": "Sign in with password and code — or open the panel in a recent Safari, Chrome or Firefox.",
  "auth.badCode": "That code didn’t work. Make sure the phone clock is set automatically.",
  "auth.attemptsLeft": "{n} attempt left|{n} attempts left",
  "auth.lockedTitle": "Too many attempts",
  "auth.lockedBody":
    "Sign-in is locked for 15 minutes. The lockout is recorded in Settings → Audit with the IP address and time.",
  "auth.missingToken.title": "This setup link is incomplete",
  "auth.missingToken.body":
    "Open the full link printed by `mistgate setup`, including the part after the # sign. If it has expired, run the command again.",
  "auth.toLogin": "Go to sign in",
  "auth.step": "Step {n} of {total}",

  "err.unsupported":
    "This browser cannot use passkeys. Open the panel over HTTPS in a current Chrome, Safari, Firefox or Edge.",
  "err.cancelled": "The passkey request was cancelled or timed out. Try again when you are ready.",
  "err.alreadyRegistered": "This device already has a passkey for this panel.",
  "err.origin":
    "The browser refused the passkey for this address. The panel domain has to match its WebAuthn settings.",
  "err.setupLink": "The setup link is invalid or has expired. Run `mistgate setup` to get a new one.",
  "err.notRecognised": "That passkey is not registered with this panel.",
  "err.rateLimited": "Too many attempts. Wait a minute and try again.",
  "err.captcha": "The Cloudflare check did not pass. Wait for it to finish and try again.",
  "err.network": "Cannot reach the panel. Check the connection and try again.",
  "err.generic": "Something went wrong. Try again.",
  "err.guard": "Cannot load the panel",

  // The panel's refusal codes (src/lib/errors.ts errorCodes): what happened and what to do.
  "err.name_taken": "This name is taken. Pick another one.",
  "err.group_not_empty": "Users still in this group: {users}. Move them to another group, then delete it.",
  "err.page_password_removed": "This person’s page has no password now. Bring it back first.",
  "err.group_in_both": "The same group is in both lists: add it or take it away, not both.",
  "err.main_group": "The main group cannot be taken away: make another group the main one instead.",
  "err.too_many_groups": "A person can be in 16 groups at most.",
  "err.profile_deployed": "The profile is on nodes {nodes}. Remove it from them first.",
  "err.stale_version": "The profile was changed in another tab. Reload the page.",
  "err.stale_inbound": "The server's settings were changed somewhere else a moment ago. The list is refreshed: check it and repeat the change.",
  "err.stale_user": "This person was changed somewhere else a moment ago (switched off, extended or edited). Reload the page, check the person and repeat the change.",
  "err.router_not_linked": "This router has not asked the panel for commands yet.",
  "err.router_untrusted": "The router does not trust this panel’s key yet. The key is accepted on the router itself.",
  "err.router_level": "The router does not allow the panel to do this. Only the router itself can change that.",
  "err.router_unsupported": "The version of Mistgate on this router does not know this command.",
  "err.router_command_open": "This command is already on its way. Wait for its result.",
  "err.router_command_given": "The router already has this command, so it cannot be cancelled.",
  "err.resolver_rule_invalid": "{domain} is not a site name. Write one like example.com.",
  "err.resolver_rules_too_many": "One list takes at most 1000 sites.",
  "err.resolver_rules_stale": "The rules were changed somewhere else. Reload the page.",
  "err.adblock_retry_too_soon": "The lists were retried a moment ago. Wait a minute.",
  "err.adblock_domain_invalid": "This is not a site name. Write one like example.com.",
  "err.adblock_list_not_ready": "No list is downloaded yet.",
  "err.adblock_check_busy": "Another check is running. Try again in a moment.",
  "err.node_offline": "The node is not connected. Try again when its agent is back.",
  "err.agent_too_old": "The node’s agent is too old for this. Update it on the Updates page.",
  "err.node_retired": "The node is retired from the fleet.",
  "err.node_resolver_country_unconfirmed": "The node is in Russia: confirm that you want to switch its resolver on.",
  "err.sub_address_missing": "The subscription address is not ready. Check Settings → Domains.",
  "err.preset_is_default": "This is the default preset. Make another one the default first.",
  "err.preset_builtin": "A built-in preset cannot be deleted.",

  // A profile field the server refused: "field.<path>.<code>" of its FieldError; a pair without an entry shows the server’s text.
  "field.port.out_of_range": "The port is 1 to 65535",
  "field.obfuscation.jc.handshake_budget": "Jc plus the non-empty I1–I5 packets and one handshake packet must not exceed 128.",
  "field.obfuscation.header_protection_key.rt_range_requires_hpk": "With random trailers, any H1–H4 range wider than one value needs a header protection key.",
  "field.hop.from.invalid": "The port must be outside the hopping range",
  "field.hop.from.out_of_range": "The range starts between 1024 and 65535, clear of SSH and other well-known ports",
  "field.hop.to.too_wide": "The range holds at most 20,000 ports",
  "field.obfs.password.length": "The password is 8 to 128 characters",
  "field.sni.invalid": "This doesn’t look like a domain",
  "field.port.reserved": "Port 80 is kept for Let’s Encrypt: pick another one",
  "field.reality.target.required": "Enter the site’s address, for example www.example.org:443",
  "field.reality.target.format": "Write it as host:port, for example www.example.org:443",
  "field.reality.target.host": "The host is a plain name or an IP address, with no spaces or slashes",
  "field.reality.target.port_range": "The port is 1 to 65535",
  "field.reality.target.same_port": "The target uses this inbound’s own port: pick another address or port",
  "field.reality.target.unspecified": "An unspecified address (0.0.0.0, ::) is not a site: use a name or a real address",
  "field.reality.target.same_node": "The target is this node itself: pick another address or port",
  "field.reality.server_names.required": "The target is an IP address: list the names from its certificate",
  "field.reality.server_names.length": "At most 8 names",
  "field.reality.server_names.invalid": "A host name without wildcards, like www.example.org",
  "field.reality.server_names.duplicate": "Each name only once",
  "field.reality.short_ids.invalid": "Hex digits, an even number of them, at most 16",
  "field.reality.short_ids.length": "From 1 to 8 values",
  "field.xhttp.path.invalid": "Starts with /, then letters, digits and / _ -, at most 64 characters",
  "field.xhttp.host.invalid": "Empty, or a host name like cover.example.org",
  "field.xhttp.mode.invalid": "Auto, packet up, stream up or stream one",
  "field.xhttp.x_padding_bytes.invalid": "Write it as min-max, for example 100-1000: each from 1 to 4096, the first not above the second",
  "field.reality.short_ids.duplicate": "Each value only once",
  "field.security.invalid_enum": "REALITY or TLS",
  "field.transport.invalid_enum": "XHTTP, TCP or WebSocket",
  "field.transport.requires_tls": "WebSocket works only with TLS: switch Security to TLS",
  "field.transport.unsupported": "TCP with Vision works only with REALITY: pick XHTTP or WebSocket for TLS",
  "field.tls_mode.required": "Pick the origin certificate: Let’s Encrypt or self-signed",
  "field.tls_mode.invalid_enum": "Let’s Encrypt or self-signed",
  "field.tls_mode.unsupported": "The certificate mode belongs to TLS; REALITY has none",
  "field.sni.format": "A domain name like node.example.org (Let’s Encrypt needs a real domain)",
  "field.sni.unsupported": "The server name belongs to TLS; REALITY has none",
  "field.cdn.unsupported": "The CDN belongs to TLS; REALITY has none",
  "field.cdn.host.required": "A self-signed origin needs the CDN host: only a CDN accepts it",
  "field.cdn.host.format": "A plain domain name like cdn.example.org, with no scheme or path",
  "field.cdn.port.out_of_range": "The CDN port is 1 to 65535",
  "field.ws.path.format": "Starts with /, then letters, digits and / _ -, at most 64 characters",
  "field.ws.host.format": "Empty, or a host name like cover.example.org",
  "field.xhttp.host.unsupported": "TLS clients use the CDN host or the server name as Host: leave this empty",
  "field.egress.invalid_enum": "Direct or WARP",
  "field.reality.fingerprint.invalid_enum": "Chrome, Firefox, Safari, iOS, Edge or random",
  "field.reality.target_kind.invalid_enum": "This node’s site or another site",
  "field.hysteria2.tls_mode.unsupported": "A Let’s Encrypt certificate for an IP address is not available yet: use a domain or self-signed",
};

export type CoreMessages = typeof core;
export { core as coreEn };
export const en = { ...core, ...opsEn, ...usersEn, ...securityEn, ...profilesEn, ...subsEn, ...healthEn, ...updatesEn, ...awgEn, ...warpEn, ...integrationsEn, ...telegramEn, ...portsEn, ...editionEn, ...checksEn, ...decoyEn, ...bulkEn, ...countryEn, ...probesEn, ...connectionsEn, ...journalEn, ...relayEn, ...waysEn, ...tgproxyEn, ...clientcompatEn, ...protocolsEn, ...aiEn, ...graphEn, ...waysgraphEn, ...fleetmapEn, ...observabilityEn, ...debugEn, ...resourcesEn, ...tasksEn, ...followupEn, ...osupdatesEn, ...fleetuiEn, ...clientlogsEn, ...trusttunnelEn, ...dnstunnelEn, ...mistEn,...tcpshareEn, ...subhostEn, ...submirrorEn, ...shellEn, ...hideEn, ...overviewEn, ...nodesviewEn, ...windowsEn, ...nodepageEn, ...userslistEn, ...userspageEn, ...usersgroupEn, ...usersextraEn, ...decoysitesEn, ...planwordsEn, ...nodeswaysEn, ...nodewaysEn, ...profilespageEn, ...profileversionsEn, ...healthpageEn, ...reachpageEn, ...profilesrvEn, ...profilenewEn, ...subspnEn, ...subshxEn, ...subsrtEn, ...subsdnsEn, ...updatespageEn, ...settingspageEn, ...aipageEn, ...igpageEn, ...igregEn, ...aspageEn, ...nodeshareEn, ...channelEn, ...countrynowEn, ...sniEn, ...peoplenotifyEn, ...guardEn, ...dnspageEn, ...resolverEn, ...nodepresetEn, ...adblockEn, ...routerpageEn, ...routerloginEn };

export type Messages = typeof en;
export type MessageKey = keyof Messages;
