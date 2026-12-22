<div dir="rtl">

<div align="center">

<img src="web/public/favicon.svg" width="96" height="96" alt="لوگوی Mistgate">

<h1>Mistgate</h1>

<p>پنلی برای یک VPN کوچک که روی سرور خودتان اجرا می‌شود: چند سرور از آنِ خودتان و کسانی که سرورها را با آن‌ها شریک می‌شوید.</p>

<p>
<a href="#آیا-پایدار-است"><img alt="وضعیت: بتا" src="https://img.shields.io/badge/status-beta-f2c46b"></a>
<a href="https://github.com/Mistgate/mistgate/releases/latest"><img alt="آخرین نسخه" src="https://img.shields.io/github/v/release/Mistgate/mistgate?sort=semver&color=b8acf2"></a>
<a href="https://github.com/Mistgate/mistgate/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Mistgate/mistgate/actions/workflows/ci.yml/badge.svg?branch=main"></a>
<a href="LICENSE"><img alt="مجوز: AGPL-3.0" src="https://img.shields.io/github/license/Mistgate/mistgate?color=b8acf2"></a>
<a href="https://x.com/mistgateapp"><img alt="Mistgate در X" src="https://img.shields.io/badge/X-%40mistgateapp-000000?logo=x&logoColor=white"></a>
</p>

<p><a href="https://mistgate.app/fa/docs/"><b>مستندات</b></a> · <a href="#شروع-سریع"><b>نصب</b></a> · <a href="#پروتکل‌ها"><b>پروتکل‌ها</b></a> · <a href="#چه-کارهایی-می‌کند"><b>قابلیت‌ها</b></a> · <a href="#آیا-پایدار-است"><b>آیا پایدار است؟</b></a> · <a href="#مقایسه-با-پنل‌های-دیگر"><b>مقایسه</b></a></p>

<p><a href="README.md">English</a> · <a href="README.ru.md">Русский</a> · <a href="README.zh.md">简体中文</a> · <a href="README.tr.md">Türkçe</a></p>

</div>

<img alt="نمایشی از Mistgate: یک نود از مرورگر و از راه SSH اضافه می‌شود، پروفایل می‌گیرد، آنلاین می‌شود و در صفحهٔ یک کاربر ظاهر می‌شود" src="docs/images/video/hero-fa.webp" width="100%">

پنل را روی یک سرور نصب می‌کنید و سرورهای VPN خود را به‌عنوان نود به آن وصل می‌کنید. بقیهٔ کارها در مرورگر انجام می‌شود.

- **برای هر نفر یک لینک.** برنامهٔ او همهٔ سرورهایی را که اجازه دارد از همین لینک می‌گیرد. همین لینک در مرورگر صفحه‌ای با راهنما باز می‌کند.
- **پنل سرورها را راه می‌اندازد.** از راه SSH وارد می‌شود، ایجنت خود را نصب می‌کند و تنظیمات پروتکل‌های شما را اعمال می‌کند.
- **خود پنل آن‌ها را امتحان هم می‌کند.** هر 5 دقیقه مثل یک برنامه به هر سرور وصل می‌شود و اگر نشد هشدار می‌دهد.
- **ترافیک VPN از پنل رد نمی‌شود.** برنامه مستقیم به نود وصل می‌شود و وقتی پنل از کار افتاده است، نودها به کارشان ادامه می‌دهند.

نه Docker لازم است و نه سرور پایگاه داده: دو فایل اجرایی Go، به‌علاوهٔ SQLite و systemd.

## شروع سریع

چیزهایی که لازم دارید:

- یک سرور برای پنل: لینوکس روی amd64 یا arm64 با systemd و پورت‌های TCP 80 و 443 آزاد؛
- دامنه‌ای که مستقیم و بدون CDN به این سرور اشاره کند (اینجا `panel.example.com`)؛
- دست‌کم یک سرور دیگر برای خود VPN: اوبونتو 22.04 یا جدیدتر، یا دبیان 12 یا جدیدتر.

روی سرور پنل اجرا کنید:

```sh
curl -fsSL https://mistgate.app/install.sh | sudo bash -s -- --public-url https://panel.example.com
```

نصب‌کننده امضای نسخه را بررسی می‌کند، پنل را زیر systemd راه می‌اندازد و یک لینک راه‌اندازی یک‌بارمصرف چاپ می‌کند که 30 دقیقه اعتبار دارد. فایروال را تغییر نمی‌دهد. برای بررسی امضا به `openssh-client` با پشتیبانی از `ssh-keygen -Y verify` یا OpenSSL نسخهٔ 3.2 یا جدیدتر نیاز دارد. گزینه‌ها و نصب دستی: [نصب پنل](docs/fa/getting-started/install-panel.md).

سپس:

1. لینک راه‌اندازی را باز کنید و حساب مالک را بسازید: با کلید عبور، یا با رمز عبور و کد برنامهٔ احراز هویت.
2. در **نودها ← افزودن نود** یک سرور VPN اضافه کنید ([افزودن نود](docs/fa/getting-started/add-node.md)).
3. در **پروفایل‌ها ← پروفایل جدید** یک پروفایل بسازید و آن را روی نود بگذارید. پروفایل یعنی تنظیمات یک پروتکل.
4. در **کاربران** یک نفر را اضافه کنید و لینکش را برایش بفرستید ([اولین کاربران](docs/fa/getting-started/first-users.md)).

یک ایجنت هوش مصنوعی که بتواند `ssh` اجرا کند، می‌تواند نصب را با [این پرامپت](docs/en/getting-started/ai-agents.md#install-mistgate-with-an-ai-agent) انجام دهد. حساب مالک را همچنان خودتان می‌سازید.

## پروتکل‌ها

| پروتکل | با چه باز می‌شود |
|--:|--:|
| **[Hysteria2](docs/en/guide/hysteria2.md)**<br>روی UDP (QUIC)، با هستهٔ رسمی. مبهم‌سازی Salamander و پرش پورت. | برنامهٔ Happ، برنامه‌های مبتنی بر هستهٔ Mihomo، برنامه‌های sing-box |
| **[VLESS](docs/en/guide/vless.md)**<br>روی TCP، با xray-core. با REALITY، یا TLS به‌صورت مستقیم یا پشت CDN. | برنامهٔ Happ، برنامه‌های مبتنی بر هستهٔ Mihomo، برنامه‌های sing-box |
| **[AmneziaWG](docs/en/guide/amneziawg.md)**<br>روی UDP. نسخه‌های 3.1 و 2.0، با کلید جداگانه برای هر دستگاه. | برنامهٔ AmneziaVPN، برنامه‌های مبتنی بر هستهٔ Mihomo |
| **[TrustTunnel](docs/en/guide/trusttunnel.md)** (آزمایشی)<br>یک VPN درون HTTPS معمولی با گواهی واقعی. | برنامه‌های رسمی TrustTunnel، برنامهٔ Mistgate |
| **[MTProto](docs/en/guide/mtproto.md)** (آزمایشی)<br>پروکسی فقط برای تلگرام، نه VPN. | تلگرام |
| **[Mist](docs/mist-v1.md)** (آزمایشی)<br>پروتکل خود Mistgate. وقتی دستگاه به شبکهٔ دیگری می‌رود، اتصال قطع نمی‌شود. | برنامهٔ Mistgate، نسخهٔ 0.1.11 یا جدیدتر |
| **[تونل DNS](docs/en/guide/dns-tunnel.md)** (آزمایشی)<br>عبور TCP درون پرس‌وجوهای DNS، برای شبکه‌هایی که چیز دیگری از آن‌ها رد نمی‌شود. کند است: برای پیام و صفحه‌های سبک کافی است. | برنامهٔ Mistgate، نسخهٔ 0.1.12 یا جدیدتر |

پروتکل‌های آزمایشی تازه‌اند و هنوز در استفادهٔ واقعی محک نخورده‌اند. اول با یک یا دو نفر امتحانشان کنید.

لینک اشتراک Hysteria2، VLESS و AmneziaWG را در خود دارد و پنل قالب را از روی برنامه‌ای که آن را می‌خواهد انتخاب می‌کند. بعضی برنامه‌ها همهٔ پروفایل‌ها را نمی‌خوانند: [چه چیزی کجا کار می‌کند](docs/en/guide/subscriptions/link.md#what-works-where) را ببینید. کلیدهای AmneziaVPN، TrustTunnel و تلگرام در صفحهٔ کاربر هستند.

برنامهٔ خود این پروژه [Mistgate برای ویندوز](https://github.com/Mistgate/mistgate-client) است. هم با این پنل‌ها کار می‌کند و هم با لینک‌های اشتراک معمولی.

از VMess، Trojan، Shadowsocks، TUIC و WireGuard ساده پشتیبانی نمی‌شود. برای افزودن یک پروتکل، [قرارداد افزونهٔ پروتکل](docs/en/reference/architecture.md#the-protocol-plugin-contract) را ببینید.

## چه کارهایی می‌کند

<p dir="rtl"><img alt="اجزای Mistgate چطور کنار هم کار می‌کنند: شما با پنل مدیریت کار می‌کنید، برنامه لینکش را از پنل می‌گیرد، ترافیک VPN از برنامه به نود می‌رود و نود اتصالش را به پنل نگه می‌دارد" src="docs/en/diagrams/how-it-fits.svg" width="720"></p>

کلیپ‌های زیر پنل مدیریت واقعی را با داده‌های ساختگی نشان می‌دهند.

<table>
<tr>
<td width="50%">
<h3>افزودن سرور از مرورگر</h3>
<p>نشانی سرور را بنویسید و کلید SSH آن را با چیزی که ارائه‌دهندهٔ سرور نشان می‌دهد مقایسه کنید. پنل با کلید خودش یا با رمز عبور وارد می‌شود، پورت‌ها را در UFW یا firewalld فعال باز می‌کند و ایجنت امضاشده را نصب می‌کند. می‌توانید به پنل دسترسی SSH ندهید و خودتان یک فرمان یک‌بارمصرف روی سرور اجرا کنید.</p>
<p><a href="docs/fa/getting-started/add-node.md">مستندات ←</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/addnode-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/addnode-light-en.webp"><img alt="پنجرهٔ «نود جدید»: نشانی سرور، ورود، بررسی‌ها و مرحله‌های نصب تا وصل شدن نود" src="docs/images/readme/addnode-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>یک لینک و یک صفحه برای هر نفر</h3>
<p>این صفحه به پنج زبان در دسترس است و راهنمای گوشی یا رایانهٔ همان فرد، روزها و ترافیک باقی‌مانده و دستگاه‌هایش را نشان می‌دهد. ترافیک، مدت و تعداد دستگاه‌ها را شما محدود می‌کنید و گروه‌ها مشخص می‌کنند هر نفر کدام سرورها را می‌گیرد.</p>
<p><a href="docs/en/guide/users-and-groups.md">گروه‌ها</a> · <a href="docs/fa/guide/user-page.md">مستندات ←</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/link-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/link-light-en.webp"><img alt="کارت یک کاربر در پنل مدیریت: ترافیک، لینک اشتراک و پنجرهٔ کد QR آن" src="docs/images/readme/link-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>بررسی از دید کلاینت</h3>
<p>ممکن است سروری آنلاین باشد ولی کسی نتواند به آن وصل شود. برای همین پنل هر 5 دقیقه به هر پروفایل روی هر نود یک تونل واقعی برقرار می‌کند. بعد از دو شکست پشت سر هم هشدار می‌گیرید. هر نود 23 بررسی هم روی سرور خودش انجام می‌دهد.</p>
<p><a href="docs/en/operations/health.md">مستندات ←</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/health-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/health-light-en.webp"><img alt="جدول بررسی‌ها: نودها و پروتکل‌ها با زمان پاسخ، و یک نود خراب که باز شده تا علت را نشان دهد" src="docs/images/readme/health-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>چند پروتکل روی یک TCP 443</h3>
<p>بسیاری از شبکه‌ها فقط TCP 443 را عبور می‌دهند. یک نود می‌تواند روی همین پورت VLESS، TrustTunnel و MTProto را با هم ارائه کند. ایجنت نامی را که کلاینت می‌خواهد می‌خواند و اتصال را بدون رمزگشایی به سرویس درست می‌دهد.</p>
<p><a href="docs/en/guide/shared-port.md">مستندات ←</a></p>
</td>
<td width="50%"><img alt="یک TCP 443 و چند سرویس: ایجنت هر اتصال را از روی نام درون آن به یک سرویس می‌دهد" src="docs/en/diagrams/shared-443.svg" width="100%"></td>
</tr>
<tr>
<td width="50%">
<h3>به‌روزرسانی با امکان بازگشت</h3>
<p>نودها بدون شما به‌روز نمی‌شوند. اول یک نود به‌روز می‌شود و تا 5 دقیقه فرصت دارد بررسی‌ها را بگذراند، بعد نوبت بقیه است. نودی که رد شود به نسخهٔ قبلی‌اش برمی‌گردد و به‌روزرسانی متوقف می‌ماند. پنل هم اگر نسخهٔ جدیدش سرپا نماند، به نسخهٔ قبلی برمی‌گردد.</p>
<p><a href="docs/en/operations/updates.md">مستندات ←</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/updates-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/updates-light-en.webp"><img alt="صفحهٔ «به‌روزرسانی‌ها»: نود اول به‌روز و بررسی می‌شود و بعد نوبت بقیه می‌رسد" src="docs/images/readme/updates-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>هوش مصنوعی تغییر را آماده می‌کند، شما تأیید می‌کنید</h3>
<p>دستیار با کلید API خودتان روی یک مدل ابری کار می‌کند و آنچه می‌خواند به ارائه‌دهندهٔ همان مدل می‌رود. تا <b>اعمال</b> را نزنید چیزی عوض نمی‌شود. یک ایجنت بیرونی از راه MCP وصل می‌شود: تغییرهایش در نودها، پروفایل‌ها و تنظیمات مشترک منتظر تأیید شما می‌مانند. چند کاربر را می‌تواند بدون تأیید تغییر دهد، به‌طور پیش‌فرض تا 10 نفر در ساعت.</p>
<p><a href="docs/en/reference/mcp.md">راهنمای MCP</a> · <a href="docs/en/guide/assistant.md">مستندات ←</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/assistant-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/assistant-light-en.webp"><img alt="دستیار: یک پرسش، پاسخ با تغییرهای پیشنهادی، «تأیید و اعمال» و سطری که می‌گوید اعمال شد" src="docs/images/readme/assistant-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>سایت‌های پوششی از روی قالب</h3>
<p>غریبه‌ای که نود یا پنل را باز کند یک سایت معمولی می‌بیند. یک کشور و یکی از ده نوع را انتخاب کنید تا پنل سایتی به زبان همان کشور بسازد. می‌توانید سایت خودتان را هم بگذارید. پنل مدیریت پشت یک مسیر یا نام میزبان مخفی است.</p>
<p><a href="docs/en/guide/decoy-site.md#a-site-from-a-template">مستندات ←</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/decoys-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/decoys-light-en.webp"><img alt="پنجرهٔ «از روی قالب»: کشور، نوع، پیش‌نمایش سایت جدید و دکمهٔ «نسخهٔ دیگر»" src="docs/images/readme/decoys-dark-en.webp" width="100%"></picture><br><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/decoys-sites-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/decoys-sites-light-en.webp"><img alt="پنج سایت از پنج نوع که مولد ساخته یکی پس از دیگری رد می‌شوند" src="docs/images/readme/decoys-sites-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>پشتیبان‌های رمزگذاری‌شده</h3>
<p>نسخه‌ها به سطل Cloudflare R2 شما یا به یک فایل می‌روند و پیش از خروج از پنل رمزگذاری می‌شوند. بازیابی پیش از آنکه چیزی را عوض کند، نشان می‌دهد در نسخهٔ پشتیبان چه هست؛ داده‌های قبلی هم می‌مانند.</p>
<p><a href="docs/en/operations/backups.md">مستندات ←</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/backups-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/backups-light-en.webp"><img alt="پنجرهٔ «بازیابی از پشتیبان»: فایل بررسی شد، پنل داده‌ها را بازیابی می‌کند و برمی‌گردد" src="docs/images/readme/backups-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>به‌روزرسانی سیستم سرورها</h3>
<p>بی‌آنکه به تک‌تک سرورها وارد شوید، ببینید کدام‌ها منتظر به‌روزرسانی امنیتی یا راه‌اندازی دوباره‌اند. یک سرور را به‌روز کنید یا چند تا را علامت بزنید تا به نوبت انجام شوند. با اولین شکست واقعی، کار متوقف می‌شود.</p>
<p><a href="docs/en/operations/updates/os.md">مستندات ←</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/os-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/os-light-en.webp"><img alt="زبانهٔ «سیستم سرورها»: سرورها با هسته و به‌روزرسانی‌های منتظر، یکی در حال نصب، انجام شد" src="docs/images/readme/os-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>خروجی از راه WARP</h3>
<p>یک پروفایل می‌تواند ترافیکش را از راه Cloudflare WARP بیرون بفرستد، با یک حساب برای هر نود. پنل بررسی می‌کند تونل کار می‌کند یا نه و کدام سایت‌ها آن را مسدود کرده‌اند. وقتی WARP قطع باشد، ترافیک از نشانی خود نود بیرون نمی‌رود.</p>
<p><a href="docs/en/guide/warp.md">مستندات ←</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/warp-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/warp-light-en.webp"><img alt="کارت WARP یک نود: تونل برقرار است و بررسی خروجی درست است، و پایین‌تر کارتی که تونلش قطع شده" src="docs/images/readme/warp-dark-en.webp" width="100%"></picture></td>
</tr>
</table>

### و همچنین

- **برای دور زدن مسدودسازی.** یک [رله](docs/en/guide/relays.md) کاربران را از راه نود دیگری از نودهای شما به سرور می‌رساند. بخش [دسترس‌پذیری](docs/en/operations/reachability.md) بررسی می‌کند سرورهایتان از داخل یک کشور باز می‌شوند یا نه؛ به‌طور پیش‌فرض خاموش است و بیشتر منابعش فقط روسیه را پوشش می‌دهند.
- **تنظیم DNS برای برنامه‌ها.** [پیش‌تنظیم‌ها](docs/en/guide/dns.md) سرورهای DNS را انتخاب می‌کنند، تبلیغ‌ها را می‌بندند و سایت‌های یک کشور را بیرون از VPN می‌فرستند. می‌توانید آن را به یک گروه یا یک نفر بدهید.
- **تلگرام.** یک ربات [به مدیر هشدار می‌دهد](docs/en/operations/telegram-alerts.md). ربات دیگری وقتی مدت یا ترافیک کاربران تمام می‌شود یا سرورهایشان از کار می‌افتد [به آن‌ها پیام می‌دهد](docs/en/guide/notifications.md). تا راهشان نیندازید هر دو خاموش‌اند.
- **رسیدگی به سرورها.** اعتبار نشانی نود و سایت‌هایی را که از آن باز می‌شوند ببینید (از نسخهٔ [v0.2.3](https://github.com/Mistgate/mistgate/releases/tag/v0.2.3))، [سرور را با UFW ببندید](docs/en/guide/nodes/server.md#server) و [جلوی BitTorrent را بگیرید](docs/en/guide/torrent-protection.md).
- **پنل بدون سرور عمومی.** پنل می‌تواند [در خانه و پشت NAT](docs/en/guide/subscription-host.md) یا به‌صورت پیش‌نمایش [روی Cloudflare Workers](docs/en/getting-started/install-edge.md) اجرا شود. هیچ‌کدام هنوز در استفادهٔ واقعی محک نخورده‌اند.

بعضی پیش‌فرض‌ها برای کاربران داخل روسیه انتخاب شده‌اند. همه را می‌توان در تنظیمات عوض کرد.

## آیا پایدار است؟

بتاست و هنوز تازه: v0.1.0 در 3 اکتبر 2026 منتشر شد. تا نسخهٔ 1.0 ممکن است API، تنظیمات ذخیره‌شده و پروتکل نود تغییر کنند. ارتقا از نسخه‌های قدیمی‌تر هنوز به‌طور خودکار آزموده نمی‌شود. آنچه تا 1.0 مانده: [وضعیت و نقشهٔ راه](docs/en/roadmap/status.md).

من خودم آن را روی شش سرورم برای خانواده و دوستانم به کار می‌برم.

- **اتصال‌ها.** وقتی پنل از کار افتاده است، نود با آخرین تنظیماتش کار می‌کند و تغییر یک کاربر سرور را دوباره راه‌اندازی نمی‌کند. در [بنچمارک](docs/en/reference/benchmarks.md)، افزودن و حذف کاربران و راه‌اندازی دوبارهٔ پنل هیچ اتصالی را قطع نکرد.
- **آزمون‌ها.** بررسی‌های [CI](.github/workflows/ci.yml) با هر push اجرا می‌شوند: آزمون‌های پنل، ایجنت و پنل مدیریت، ردیاب race، ابزار `govulncheck` و نصب‌کننده روی دبیان و اوبونتو. [یک آزمون سرتاسری](scripts/e2e-wsl.sh) با کلاینت‌های واقعی (Hysteria2، AmneziaWG، Xray، mihomo و sing-box) پیش از هر انتشار به‌صورت دستی اجرا می‌شود.
- **نسخه‌های امضاشده.** هر تگ را GitHub Actions به‌صورت پیش‌نویس می‌سازد. من آن را روی ماشینی که کلید آفلاین امضای نسخه‌ها روی آن است از روی همان تگ دوباره می‌سازم و فقط فایل‌های اجرایی‌ای را امضا می‌کنم که بایت به بایت یکسان باشند. پنل و نودها فقط بیلدهای امضاشده را نصب می‌کنند. [نسخه‌ها و امضا](docs/en/operations/releases.md)

کد Mistgate با کمک ایجنت‌های کدنویسی هوش مصنوعی نوشته می‌شود. من آنچه را می‌نویسند بازبینی می‌کنم و تصمیم می‌گیرم چه چیزی ادغام و منتشر شود؛ بررسی‌های بالا برای کد آن‌ها همان است که برای کد هر کس دیگری. کامیت‌هایی که با یک ایجنت ساخته شده‌اند خط `Co-Authored-By` دارند و قواعد ایجنت‌ها در [AGENTS.md](AGENTS.md) آمده است.

## مقایسه با پنل‌های دیگر

**دیگران جلوترند** در تعداد پروتکل‌ها، اندازهٔ جامعه، نقش‌های مدیر و ربات‌های تلگرام. اگر به VMess، Trojan، Shadowsocks، TUIC یا WireGuard ساده، چند مدیر، یا پنلی که از تلگرام اداره شود نیاز دارید، یکی از آن‌ها را انتخاب کنید.

**تفاوت Mistgate** در رسیدگی به سرورهاست: آن‌ها را از راه SSH اضافه می‌کند، با یک تونل واقعی امتحان می‌کند و فقط به‌روزرسانی‌های امضاشده را نصب می‌کند. در AmneziaWG هر دستگاه کلید جداگانه دارد.

**حافظه.** پنل در حالت بیکار 39 تا 44 MiB مصرف می‌کند و 3x-ui بین 73 تا 76. اگر VPN هم روی همان سرور باشد، برعکس می‌شود: Mistgate به 92 MiB و 3x-ui به 81 MiB نیاز دارد.

<details>
<summary>جدول: Mistgate، 3x-ui، Remnawave، Hiddify، PasarGuard، s-ui</summary>

| | Mistgate | 3x-ui | Remnawave | Hiddify | PasarGuard | s-ui |
|--:|--:|--:|--:|--:|--:|--:|
| اجرا بدون Docker | ✅ | ✅ | ❌ | ✅ | 🟡 تا حدی | ✅ |
| پایگاه داده | SQLite | SQLite یا PostgreSQL | PostgreSQL + Redis | MySQL + Redis | SQLite، MySQL، MariaDB یا PostgreSQL | SQLite |
| رم پنل در حالت بیکار | 39-44 MiB¹ | 73-76 MiB¹ | 436-464 MiB¹ | اندازه‌گیری نشده | 273-277 MiB¹ | اندازه‌گیری نشده |
| افزودن نود از پنل (SSH) | ✅ | ❌ | ❌ | ❌ | ❌ | ? |
| Hysteria2 | ✅ بومی | ✅ | 🟡 تا حدی | ✅ | ✅ | ✅ |
| VLESS REALITY | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| AmneziaWG | ✅ بومی، 2.0 و 3.1 | ✅ 3.1 | ❌ | ❌ | ❌ | ❌ |
| TrustTunnel | ✅ آزمایشی | ❌ | ❌ | ❌ | ❌ | ❌ |
| پروکسی Telegram (MTProto) | ✅ آزمایشی | ✅ | ❌ | ✅ | ✅ در سورس | ❌ |
| WireGuard | ❌ | ✅ | 🟡 فقط با پیکربندی هسته | ✅ | ✅ | ✅ |
| TUIC | ❌ | ✅ | ❌ | ✅ | 🟡 هستهٔ sing-box، فقط در سورس | ✅ |
| VMess، Trojan، Shadowsocks | ❌ | ✅ | 🟡 تا حدی | ✅ | ✅ | ✅ |
| اشتراک Xray JSON یا sing-box | ✅ هر دو | Xray JSON | ✅ هر دو | ✅ هر دو | ✅ هر دو | sing-box |
| رله از طریق نود ورودی | ✅ | 🟡 زنجیرهٔ خروجی | 🟡 پل دستی | ✅ دامنه‌های رله | ? | ? |
| سایت پوششی | ✅ | 🟡 فقط Hysteria2 | ? | ✅ | ? | ? |
| محدودیت تعداد دستگاه | ✅ | ✅ | ✅ | ? | ✅ | ? |
| چند مدیر با نقش | ❌ یک مدیر | ? | ❌ | ✅ | ✅ | ? |
| بررسی سلامت و هشدار | ✅ بررسی از دید کلاینت، عیب‌یاب نود، دسترس‌پذیری از داخل یک کشور | ✅ پایش تونل (اختیاری) | ✅ وضعیت، Prometheus | 🟡 تا حدی | 🟡 تا حدی | 🟡 فقط وضعیت |
| ربات Telegram | 🟡 هشدار به مدیر، اعلان به کاربران | ✅ | 🟡 تا حدی | ✅ | ✅ | 🟡 فقط ربات شخص ثالث |
| سرور MCP داخلی برای ایجنت‌های هوش مصنوعی | ✅ | ❌ | ❌ | ? | ? | ? |

¹ حافظهٔ خصوصی کل گروه پردازه‌های پنل، در حالت بیکار، با 0 تا 200 کاربر و بدون نود متصل، روی یک سرور آزمایشی با یک vCPU و یک گیگابایت رم (برای 3x-ui هستهٔ Xray و fail2ban آن هم حساب شده است). روش، نسخه‌ها و محدودیت‌ها: [بنچمارک‌ها](docs/en/reference/benchmarks.md). علامت «?» یعنی README و مستندات خود آن پروژه چیزی در این باره نمی‌گویند. «❌» برای پروژهٔ دیگر یعنی خودش این را می‌گوید یا کد منبع آن این قابلیت را ذکر نمی‌کند (جست‌وجوی کد در 2026-11-24). «بومی» یعنی روی نود هستهٔ خودِ پروتکل اجرا می‌شود، نه پیاده‌سازی دوبارهٔ آن درون Xray یا sing-box.

</details>

همهٔ منابع، که در 9 اکتبر 2026 و بخشی از آن‌ها در 24 نوامبر بررسی شده‌اند: [مقایسه با پنل‌های دیگر](docs/en/reference/comparison.md).

## مستندات

همه‌چیز در [mistgate.app](https://mistgate.app/fa/docs/) و در [پوشهٔ `docs`](docs/README.md) هست. صفحه‌های شروع به فارسی‌اند و بقیه فعلاً به انگلیسی.

- برای شروع: [نمای کلی](docs/fa/getting-started/overview.md)، [پیش‌نیازها](docs/fa/getting-started/requirements.md)، [اولین کاربران](docs/fa/getting-started/first-users.md)
- برای نگهداری: [سلامت](docs/en/operations/health.md)، [به‌روزرسانی‌ها](docs/en/operations/updates.md)، [پشتیبان‌ها](docs/en/operations/backups.md)، [رفع اشکال](docs/en/operations/troubleshooting.md)
- برای خودکارسازی: [CLI](docs/en/reference/cli.md)، [API](docs/en/reference/api.md)، [MCP](docs/en/reference/mcp.md)، [معماری](docs/en/reference/architecture.md)

## مشارکت

از گزارش باگ، اصلاح‌ها و بهبود مستندات استقبال می‌شود. فایل [CONTRIBUTING.md](CONTRIBUTING.md) (به انگلیسی) روش ساخت، نقشهٔ کد و بررسی‌ها را توضیح می‌دهد. برای ایجنت کدنویسی، [AGENTS.md](AGENTS.md) و [یک پرامپت آماده](docs/en/getting-started/ai-agents.md#contribute-with-a-coding-agent) هست.

## امنیت

آسیب‌پذیری‌ها را به‌صورت خصوصی گزارش دهید: [SECURITY.md](SECURITY.md) را ببینید. از پوشهٔ دادهٔ پنل، <code dir="ltr">/var/lib/mistgate</code>، نسخهٔ پشتیبان بگیرید: پایگاه داده، کلید اصلی و CA مورد اعتماد نودهای شما در آن است.

## مجوز

مجوز پروژه [GNU Affero General Public License v3.0 only](LICENSE) است. اگر یک پنل تغییریافته را برای دیگران اجرا می‌کنید، لینک «کد منبع» در پنل مدیریت آن (`serve --source-url`) باید به کد منبع شما اشاره کند.

## تاریخچهٔ ستاره‌ها

<a href="https://www.star-history.com/?repos=mistgate%2Fmistgate&type=date&legend=top-left">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=mistgate/mistgate&type=date&theme=dark&legend=top-left" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=mistgate/mistgate&type=date&legend=top-left" />
   <img alt="نمودار تاریخچهٔ ستاره‌ها" src="https://api.star-history.com/chart?repos=mistgate/mistgate&type=date&legend=top-left" />
 </picture>
</a>

</div>
