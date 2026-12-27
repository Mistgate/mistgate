import type { CoreMessages, Messages } from "./en";
import { zh as opsZh } from "./ops";
import { zh as profilesZh } from "./profiles";
import { zh as usersZh } from "./users";
import { zh as securityZh } from "./security";
import { zh as subsZh } from "./subs";
import { zh as healthZh } from "./health";
import { zh as updatesZh } from "./updates";
import { zh as awgZh } from "./awg";
import { zh as warpZh } from "./warp";
import { zh as integrationsZh } from "./integrations";
import { zh as telegramZh } from "./telegram";
import { zh as portsZh } from "./ports";
import { zh as editionZh } from "./edition";
import { zh as checksZh } from "./checks";
import { zh as decoyZh } from "./decoy";
import { zh as bulkZh } from "./bulk";
import { zh as countryZh } from "./country";
import { zh as probesZh } from "./probes";
import { zh as connectionsZh } from "./connections";
import { zh as journalZh } from "./journal";
import { zh as relayZh } from "./relay";
import { zh as waysZh } from "./ways";
import { zh as tgproxyZh } from "./tgproxy";
import { zh as clientcompatZh } from "./clientcompat";
import { zh as protocolsZh } from "./protocols";
import { zh as aiZh } from "./ai";
import { zh as graphZh } from "./graph";
import { zh as waysgraphZh } from "./waysgraph";
import { zh as fleetmapZh } from "./fleetmap";
import { zh as observabilityZh } from "./observability";
import { zh as debugZh } from "./debug";
import { zh as resourcesZh } from "./resources";
import { zh as tasksZh } from "./tasks";
import { zh as followupZh } from "./followup";
import { zh as osupdatesZh } from "./osupdates";
import { zh as fleetuiZh } from "./fleetui";
import { zh as clientlogsZh } from "./clientlogs";
import { zh as trusttunnelZh } from "./trusttunnel";
import { zh as dnstunnelZh } from "./dnstunnel";
import { zh as mistZh } from "./mist";
import { zh as tcpshareZh } from "./tcpshare";
import { zh as subhostZh } from "./subhost";
import { zh as submirrorZh } from "./submirror";
import { zh as shellZh } from "./shell";
import { zh as hideZh } from "./hide";
import { zh as nodesviewZh } from "./nodesview";
import { zh as nodeswaysZh } from "./nodesways";
import { zh as userslistZh } from "./userslist";
import { zh as userspageZh } from "./userspage";
import { zh as profilenewZh } from "./profilenew";
import { zh as settingspageZh } from "./settingspage";
import { zh as aipageZh } from "./aipage";
import { zh as igpageZh } from "./igpage";
import { zh as igregZh } from "./igreg";
import { zh as aspageZh } from "./aspage";
import { zh as nodeshareZh } from "./nodeshare";
import { zh as channelZh } from "./channel";
import { zh as countrynowZh } from "./countrynow";
import { zh as dnspageZh } from "./dnspage";
import { zh as sniZh } from "./sni";
import { zh as peoplenotifyZh } from "./peoplenotify";
import { zh as guardZh } from "./guard";
import { zh as nodepresetZh } from "./nodepreset";
import { zh as resolverZh } from "./resolver";
import { zh as adblockZh } from "./adblock";
import { zh as routerpageZh } from "./routerpage";
import { zh as routerloginZh } from "./routerlogin";
import { zh as overviewZh } from "./overview";
import { zh as windowsZh } from "./windows";
import { zh as nodepageZh } from "./nodepage";
import { zh as nodewaysZh } from "./nodeways";
import { zh as subspnZh } from "./subspn";
import { zh as subshxZh } from "./subshx";
import { zh as subsrtZh } from "./subsrt";
import { zh as subsdnsZh } from "./subsdns";
import { zh as usersgroupZh } from "./usersgroup";
import { zh as usersextraZh } from "./usersextra";
import { zh as decoysitesZh } from "./decoysites";
import { zh as planwordsZh } from "./planwords";
import { zh as profilespageZh } from "./profilespage";
import { zh as profileversionsZh } from "./profileversions";
import { zh as healthpageZh } from "./healthpage";
import { zh as reachpageZh } from "./reachpage";
import { zh as updatespageZh } from "./updatespage";
import { zh as profilesrvZh } from "./profilesrv";

// Simplified Chinese (zh-CN). Typed against the English shape: a missing or extra key fails `pnpm typecheck`. Plurals: one form, no "|".
// `core` is the shell, auth and navigation copy (what ru.ts keeps in its own `core`).
const core: CoreMessages = {
  "common.loading": "正在加载…",
  "common.retry": "重试",
  "common.undo": "撤销",
  "common.quoted": "「{name}」",
  "common.labeled": "{label}：{value}",
  "common.fromTo": "{from} → {to}",

  "pager.nav": "分页",
  "pager.range": "显示第 {from}–{to} 条，共 {total} 条",
  "pager.rangeFrom": "第 {from}–{to} 条",
  "pager.count": "{n} 条记录",
  "pager.prev": "上一页",
  "pager.next": "下一页",
  "pager.prevAria": "上一页",
  "pager.nextAria": "下一页",
  "pager.page": "第 {n} 页",
  "pager.pageOf": "第 {page} 页，共 {count} 页",
  "pager.perPage": "每页 {n} 条",
  "pager.perPageLabel": "每页行数",
  "pager.newer": "较新",
  "pager.older": "较早",
  "pager.toNewest": "回到最新",
  "pager.newerAria": "较新的记录",
  "pager.olderAria": "较早的记录",
  "pager.toNewestAria": "回到最新的记录",

  "nav.overview": "概览",
  "nav.nodes": "节点",
  "nav.users": "用户",
  "nav.profiles": "协议配置",
  "nav.subscriptions": "订阅",
  "nav.health": "运行状况",
  "nav.reachability": "可达性",
  "nav.updates": "更新",
  "nav.integrations": "集成",
  "nav.settings": "设置",
  "nav.more": "更多",
  "nav.main": "主导航",
  "nav.skip": "跳到正文",
  "nav.group.setup": "配置",
  "nav.group.ops": "运维",

  "section.overview.desc": "集群状况一目了然，含节点卡片、流量和最新事件。",
  "section.nodes.desc": "集群中的服务器、它们的协议和负载，以及添加新节点的向导。",
  "section.users.desc": "有访问权限的用户：应用、设备、流量配额和到期日期。",
  "section.profiles.desc": "现成的协议配置，可下发到节点和用户。",
  "section.subscriptions.desc": "订阅格式、下发规则和用户看到的页面。",
  "section.health.desc": "告警、客户端视角检测和集群诊断。",
  "section.reachability.desc": "能否从某个国家境内访问节点：各个来源、每个节点的结论及其最近一周。",
  "section.updates.desc": "面板和节点 Agent 的版本、分批滚动更新与回滚。",
  "section.integrations.desc": "Telegram 提醒：每位管理员都可以绑定自己的聊天。",
  "section.settings.desc": "管理员、安全、备份和域名。",
  "section.empty": "这里还没有内容",

  "header.search": "搜索节点、用户和页面",
  "header.language": "语言",
  "header.theme": "主题",
  "header.signOut": "退出登录",
  "header.version": "面板版本 {version}",
  "stale.title": "面板已更新到 {version}",
  "stale.msg": "刷新页面后，管理后台才会用上新版本。",
  "stale.reload": "刷新",
  "stale.expand": "显示刷新提示",
  "header.source": "源代码",
  "header.star": "在 GitHub 上标星",

  "health.none": "暂无节点",
  "health.ok": "集群运行正常",
  "health.okShort": "一切正常",
  "health.problems": "{n} 个问题",

  "palette.title": "命令面板",
  "palette.placeholder": "节点、用户、页面或操作",
  "palette.empty": "未找到结果",
  "palette.searching": "正在搜索…",
  "palette.nodes": "节点",
  "palette.users": "用户",
  "palette.places": "页面",
  "palette.actions": "操作",
  "palette.createUser": "添加用户",
  "palette.newToken": "新建 API 令牌",
  "palette.newProfile": "新建协议配置",
  "palette.approvals": "审批",

  "role.owner": "所有者",
  "role.helper": "协作者",
  "role.readonly": "只读",
  "role.unknown": "管理员",

  "status.ok": "正常",
  "status.warn": "需要关注",
  "status.bad": "故障",
  "status.off": "已关闭",
  "status.busy": "更新中",
  "status.blip": "主机闪断",

  "settings.interface": "界面",
  "settings.system": "系统",
  "settings.admins": "管理员",
  "settings.security": "安全",
  "settings.sessions": "会话",
  "settings.audit": "审计",
  "settings.backups": "备份",
  "settings.domains": "域名",
  "settings.nav": "设置分区",
  "settings.language": "语言",
  "settings.theme": "主题",
  "settings.theme.dark": "深色",
  "settings.theme.light": "浅色",
  "settings.accent": "强调色",
  "settings.accent.follow": "与面板一致",
  "settings.accent.own": "此设备使用自己的颜色",
  "settings.accent.reset": "重置",
  "settings.accent.custom": "自定义",
  "settings.accent.mint": "薄荷绿",
  "settings.accent.lavender": "薰衣草紫",
  "settings.accent.sky": "天空蓝",
  "settings.accent.sand": "沙色",
  "settings.accent.rose": "玫瑰红",
  "settings.accent.sage": "鼠尾草绿",
  "settings.local": "这些选择只保存在此设备上。",
  "settings.fx": "出现动画",
  "settings.device": "仅限此设备",

  "auth.setup.welcomeTitle": "你好！",
  "auth.setup.welcomeBody": "这里是 {brand}，用来管理 VPN 服务器的面板。先选择语言，之后可以随时更改。",
  "auth.next": "下一步",
  "auth.setup.adminTitle": "创建管理员",
  "auth.setup.adminBody": "推荐使用通行密钥：用指纹或 Face ID 登录，无需密码。密钥只保存在你的设备上。",
  "auth.login": "用户名",
  "auth.password": "密码",
  "auth.code": "身份验证器验证码",
  "auth.createPasskey": "创建通行密钥",
  "auth.waitingPasskey": "正在等待通行密钥",
  "auth.setup.passkeyHint": "浏览器会请求指纹、面部识别或 PIN",
  "auth.setup.otherWay": "改用密码 + 身份验证器验证码",
  "auth.setup.totpScan": "使用 Google Authenticator、1Password 或 Aegis 扫描",
  "auth.setup.createAdmin": "创建管理员",
  "auth.setup.doneTitle": "完成",
  "auth.setup.doneBody": "管理员已创建。接下来做什么？",
  "auth.setup.addFirst": "添加第一个节点",
  "auth.setup.addFirstBody": "你需要一台运行 Ubuntu 或 Debian、可通过 SSH 以 root 登录的服务器。面板会给出安装命令。",
  "auth.setup.later": "先随便看看，以后再说",
  "auth.recover.title": "重置登录",
  "auth.recover.body": "重置后获得新密码和新的身份验证器验证码。此管理员的所有会话都会结束，通行密钥保留。",
  "auth.recover.loginHint": "要重置的管理员的用户名。只用通行密钥的管理员会获得这个用户名。",
  "auth.recover.refused": "登录未重置。",
  "auth.recover.whichAdmin": "无法确定要重置哪个管理员的登录。请输入管理员的用户名后重试。",
  "auth.recover.submit": "重置登录",
  "auth.recover.doneTitle": "新的登录信息",
  "auth.recover.doneBody": "管理员：{admin}。请立即保存密码并扫描二维码。",
  "auth.recover.password": "新密码",
  "auth.recover.onceTitle": "只显示这一次。",
  "auth.recover.onceBody": "刷新或离开此页面后无法再次查看。",
  "auth.recover.nextTitle": "接下来",
  "auth.recover.nextSignIn": "使用此用户名、密码和应用中的验证码登录。",
  "auth.recover.nextPasskey": "在「设置 → 安全」中添加通行密钥，并删除丢失的那个。",
  "auth.recover.sessions": "已在所有设备上退出登录：结束了 {n} 个会话。",
  "auth.recover.linkTitle": "此链接无效",
  "auth.recover.linkBody": "链接不完整、已过期或已使用。恢复链接只能使用一次，有效期 30 分钟。在存放密钥文件的电脑上获取新链接：",
  "auth.login.title": "登录面板",
  "auth.login.body": "管理后台 · {host}",
  "auth.login.passkey": "使用通行密钥登录",
  "auth.login.passkeyHint": "指纹、Face ID 或安全密钥",
  "auth.login.otherWay": "其他方式",
  "auth.hideOtherWay": "收起",
  "auth.login.submit": "登录",
  "auth.checking": "正在检查…",
  "auth.noPasskeyTitle": "此浏览器不支持通行密钥。",
  "auth.noPasskeyBody": "使用密码和验证码登录，或在较新的 Safari、Chrome 或 Firefox 中打开面板。",
  "auth.badCode": "验证码无效。请确认手机时间已设为自动。",
  "auth.attemptsLeft": "还剩 {n} 次尝试",
  "auth.lockedTitle": "尝试次数过多",
  "auth.lockedBody": "登录已锁定 15 分钟。锁定记录会连同 IP 地址和时间保存在「设置 → 审计」中。",
  "auth.missingToken.title": "此初始设置链接不完整",
  "auth.missingToken.body": "请打开 `mistgate setup` 输出的完整链接，包括 # 号之后的部分。链接已过期的话，重新运行该命令。",
  "auth.toLogin": "前往登录",
  "auth.step": "第 {n} 步，共 {total} 步",

  "err.unsupported": "此浏览器不支持通行密钥。请在当前版本的 Chrome、Safari、Firefox 或 Edge 中通过 HTTPS 打开面板。",
  "err.cancelled": "通行密钥请求已取消或超时。准备好后重试。",
  "err.alreadyRegistered": "此设备已有该面板的通行密钥。",
  "err.origin": "浏览器拒绝了此地址的通行密钥。面板域名必须与其 WebAuthn 设置一致。",
  "err.setupLink": "初始设置链接无效或已过期。运行 `mistgate setup` 获取新链接。",
  "err.notRecognised": "此通行密钥未在该面板注册。",
  "err.rateLimited": "尝试次数过多。请等待一分钟后重试。",
  "err.captcha": "Cloudflare 人机验证未通过。请等待验证完成后重试。",
  "err.network": "无法连接面板。请检查网络连接后重试。",
  "err.generic": "出现错误。请重试。",
  "err.guard": "无法加载面板",

  "err.name_taken": "此名称已被占用。请换一个。",
  "err.group_not_empty": "分组中仍有用户：{users}。先把他们移到其他分组，再删除此分组。",
  "err.page_password_removed": "此人的页面目前没有密码。请先恢复密码。",
  "err.group_in_both": "同一个分组同时出现在两个列表中：请只选择加入或移出其中一种。",
  "err.main_group": "不能移出主分组：请改为将另一个分组设为主分组。",
  "err.too_many_groups": "一个用户最多属于 16 个分组。",
  "err.profile_deployed": "此协议配置已部署在节点 {nodes} 上。请先从这些节点移除。",
  "err.stale_version": "此协议配置已在另一个标签页中被修改。请刷新页面。",
  "err.stale_inbound": "此服务器的设置刚刚在别处被修改。列表已刷新：请检查后再重复这次修改。",
  "err.stale_user": "此用户刚刚在别处被修改（已停用、已延期或已编辑）。请刷新页面，检查后再重复这次修改。",
  "err.router_not_linked": "此路由器尚未向面板请求过命令。",
  "err.router_untrusted": "路由器尚未信任此面板的密钥。需要在路由器上接受该密钥。",
  "err.router_level": "路由器未允许面板执行此操作。只能在路由器上更改。",
  "err.router_unsupported": "此路由器上的 Mistgate 版本不支持该命令。",
  "err.router_command_open": "该命令已发出，请等待结果。",
  "err.router_command_given": "路由器已收到该命令，无法取消。",
  "err.resolver_rule_invalid": "{domain} 不是网站域名。请按 example.com 这样填写。",
  "err.resolver_rules_too_many": "每个列表最多 1000 个网站。",
  "err.resolver_rules_stale": "规则已在别处被修改。请刷新页面。",
  "err.adblock_retry_too_soon": "刚刚已经重试过下载列表。请等一分钟。",
  "err.adblock_domain_invalid": "这不是网站域名。请按 example.com 这样填写。",
  "err.adblock_list_not_ready": "还没有下载任何列表。",
  "err.adblock_check_busy": "另一项检查正在进行。请稍后再试。",
  "err.node_offline": "节点未连接。请在它的 Agent 重新上线后再试。",
  "err.agent_too_old": "此节点的 Agent 版本过旧，无法执行此操作。请在「更新」页面更新它。",
  "err.node_retired": "此节点已从集群退役。",
  "err.node_resolver_country_unconfirmed": "该节点位于俄罗斯：请确认要开启它的解析器。",
  "err.sub_address_missing": "订阅地址尚未就绪，请检查「设置 → 域名」。",
  "err.preset_is_default": "这是默认预设。请先将其他预设设为默认。",
  "err.preset_builtin": "内置预设无法删除。",

  "field.port.out_of_range": "端口范围为 1–65535",
  "field.obfuscation.jc.handshake_budget": "Jc、非空的 I1–I5 特征包和一个握手包的总数不得超过 128。",
  "field.obfuscation.header_protection_key.rt_range_requires_hpk": "启用随机尾部时，任何宽于单个值的 H1–H4 范围都需要头部保护密钥。",
  "field.hop.from.invalid": "端口必须在跳跃范围之外",
  "field.hop.from.out_of_range": "范围起点须在 1024–65535 之间，且避开 SSH 和其他常用端口",
  "field.hop.to.too_wide": "范围最多包含 20,000 个端口",
  "field.obfs.password.length": "密码长度为 8–128 个字符",
  "field.sni.invalid": "这不像是一个域名",
  "field.port.reserved": "80 端口留给 Let’s Encrypt，请换一个",
  "field.reality.target.required": "输入站点地址，例如 www.example.org:443",
  "field.reality.target.format": "格式为「主机:端口」，例如 www.example.org:443",
  "field.reality.target.host": "主机是普通名称或 IP 地址，不含空格和斜杠",
  "field.reality.target.port_range": "端口范围为 1–65535",
  "field.reality.target.same_port": "目标指向本入口自身：请换一个地址或端口",
  "field.reality.target.unspecified": "未指定地址（0.0.0.0、::）不是站点：请使用域名或真实地址",
  "field.reality.target.same_node": "目标就是本节点：请换一个地址或端口",
  "field.reality.server_names.required": "目标是 IP 地址：请列出其证书中的名称",
  "field.reality.server_names.length": "最多 8 个名称",
  "field.reality.server_names.invalid": "不带通配符的主机名，例如 www.example.org",
  "field.reality.server_names.duplicate": "每个名称只能出现一次",
  "field.reality.short_ids.invalid": "十六进制字符，个数为偶数，最多 16 个",
  "field.reality.short_ids.length": "1–8 个值",
  "field.xhttp.path.invalid": "以 / 开头，后接字母、数字和 / _ -，最多 64 个字符",
  "field.xhttp.host.invalid": "留空，或填写主机名，例如 cover.example.org",
  "field.xhttp.mode.invalid": "自动、Packet up、Stream up 或 Stream one",
  "field.xhttp.x_padding_bytes.invalid": "格式为「最小值-最大值」，例如 100-1000：每个值为 1–4096，且前者不大于后者",
  "field.reality.short_ids.duplicate": "每个值只能出现一次",
  "field.security.invalid_enum": "REALITY 或 TLS",
  "field.transport.invalid_enum": "XHTTP、TCP 或 WebSocket",
  "field.transport.requires_tls": "WebSocket 仅适用于 TLS：请将「传输层安全」切换为 TLS",
  "field.transport.unsupported": "带 Vision 的 TCP 仅适用于 REALITY：TLS 请选择 XHTTP 或 WebSocket",
  "field.tls_mode.required": "选择源站证书：Let’s Encrypt 或自签名",
  "field.tls_mode.invalid_enum": "Let’s Encrypt 或自签名",
  "field.tls_mode.unsupported": "证书模式属于 TLS，REALITY 没有此项",
  "field.sni.format": "形如 node.example.org 的域名（Let’s Encrypt 需要真实域名）",
  "field.sni.unsupported": "服务器名称属于 TLS，REALITY 没有此项",
  "field.cdn.unsupported": "CDN 属于 TLS，REALITY 没有此项",
  "field.cdn.host.required": "自签名源站需要填写 CDN 主机名：只有 CDN 才会接受它",
  "field.cdn.host.format": "普通域名，例如 cdn.example.org，不含协议头和路径",
  "field.cdn.port.out_of_range": "CDN 端口范围为 1–65535",
  "field.ws.path.format": "以 / 开头，后接字母、数字和 / _ -，最多 64 个字符",
  "field.ws.host.format": "留空，或填写主机名，例如 cover.example.org",
  "field.xhttp.host.unsupported": "TLS 客户端会使用 CDN 主机名或服务器名称作为 Host：请留空",
  "field.egress.invalid_enum": "直连或 WARP",
  "field.reality.fingerprint.invalid_enum": "Chrome、Firefox、Safari、iOS、Edge 或随机",
  "field.reality.target_kind.invalid_enum": "本节点站点或其他站点",
  "field.hysteria2.tls_mode.unsupported": "暂不支持为 IP 地址申请 Let’s Encrypt 证书：请使用域名或自签名证书",
};

export const zh: Messages = { ...core, ...opsZh, ...usersZh, ...securityZh, ...profilesZh, ...subsZh, ...healthZh, ...updatesZh, ...awgZh, ...warpZh, ...integrationsZh, ...telegramZh, ...portsZh, ...editionZh, ...checksZh, ...decoyZh, ...bulkZh, ...countryZh, ...probesZh, ...connectionsZh, ...journalZh, ...relayZh, ...waysZh, ...tgproxyZh, ...clientcompatZh, ...protocolsZh, ...aiZh, ...graphZh, ...waysgraphZh, ...fleetmapZh, ...observabilityZh, ...debugZh, ...resourcesZh, ...tasksZh, ...followupZh, ...osupdatesZh, ...fleetuiZh, ...clientlogsZh, ...trusttunnelZh, ...dnstunnelZh, ...mistZh,...tcpshareZh, ...subhostZh, ...submirrorZh, ...shellZh, ...hideZh, ...overviewZh, ...nodesviewZh, ...windowsZh, ...nodepageZh, ...userslistZh, ...userspageZh, ...usersgroupZh, ...usersextraZh, ...decoysitesZh, ...planwordsZh, ...nodeswaysZh, ...nodewaysZh, ...profilespageZh, ...profileversionsZh, ...healthpageZh, ...reachpageZh, ...profilesrvZh, ...profilenewZh, ...subspnZh, ...subshxZh, ...subsrtZh, ...subsdnsZh, ...updatespageZh, ...settingspageZh, ...aipageZh, ...igpageZh, ...igregZh, ...aspageZh, ...nodeshareZh, ...channelZh, ...countrynowZh, ...sniZh, ...peoplenotifyZh, ...guardZh, ...dnspageZh, ...resolverZh, ...nodepresetZh, ...adblockZh, ...routerpageZh, ...routerloginZh };
