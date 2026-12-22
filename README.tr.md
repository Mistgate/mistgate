<div align="center">

<img src="web/public/favicon.svg" width="96" height="96" alt="Mistgate logosu">

<h1>Mistgate</h1>

<p>Küçük bir VPN için kendi sunucunuzda çalışan bir panel: size ait birkaç sunucu ve onları paylaştığınız insanlar.</p>

<p>
<a href="#kararlı-mı"><img alt="Durum: beta" src="https://img.shields.io/badge/durum-beta-f2c46b"></a>
<a href="https://github.com/Mistgate/mistgate/releases/latest"><img alt="Son sürüm" src="https://img.shields.io/github/v/release/Mistgate/mistgate?sort=semver&color=b8acf2"></a>
<a href="https://github.com/Mistgate/mistgate/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Mistgate/mistgate/actions/workflows/ci.yml/badge.svg?branch=main"></a>
<a href="LICENSE"><img alt="Lisans: AGPL-3.0" src="https://img.shields.io/github/license/Mistgate/mistgate?color=b8acf2"></a>
<a href="https://x.com/mistgateapp"><img alt="X'te Mistgate" src="https://img.shields.io/badge/X-%40mistgateapp-000000?logo=x&logoColor=white"></a>
</p>

<p><a href="https://mistgate.app/tr/docs/"><b>Belgeler</b></a> · <a href="#hızlı-başlangıç"><b>Kurulum</b></a> · <a href="#protokoller"><b>Protokoller</b></a> · <a href="#neler-yapar"><b>Özellikler</b></a> · <a href="#kararlı-mı"><b>Kararlı mı?</b></a> · <a href="#diğer-panellerle-karşılaştırma"><b>Karşılaştırma</b></a></p>

<p><a href="README.md">English</a> · <a href="README.ru.md">Русский</a> · <a href="README.zh.md">简体中文</a> · <a href="README.fa.md">فارسی</a></p>

</div>

<img alt="Mistgate tanıtımı: tarayıcıdan SSH ile bir düğüm eklenir, bir profil alır, çevrimiçi olur ve bir kişinin sayfasında görünür" src="docs/images/video/hero-tr.webp" width="100%">

Paneli bir sunucuya kurar, VPN sunucularınızı ona düğüm olarak bağlarsınız. Gerisi tarayıcıda yapılır.

- **Kişi başına tek bağlantı.** Uygulama, kişinin kullanabileceği bütün sunucuları bu bağlantıdan alır. Aynı bağlantı tarayıcıda yönergelerin olduğu bir sayfa açar.
- **Sunucuları panel hazırlar.** SSH ile giriş yapar, ajanını kurar ve protokol ayarlarınızı uygular.
- **Panel onları da dener.** Her 5 dakikada bir, bir uygulama gibi her sunucuya bağlanır; bağlanamazsa uyarı verir.
- **VPN trafiği panelden geçmez.** Uygulama doğrudan düğüme bağlanır ve panel kapalıyken düğümler çalışmayı sürdürür.

Docker ve veritabanı sunucusu gerekmez: iki Go ikili dosyası, SQLite ve systemd.

## Hızlı başlangıç

Gerekenler:

- panel için bir sunucu: amd64 ya da arm64 üzerinde systemd'li Linux, boş TCP 80 ve 443 portları;
- arada CDN olmadan doğrudan bu sunucuya yönlendirilmiş bir alan adı (burada `panel.example.com`);
- VPN'in kendisi için en az bir sunucu daha: Ubuntu 22.04 veya üstü ya da Debian 12 veya üstü.

Panelin sunucusunda şunu çalıştırın:

```sh
curl -fsSL https://mistgate.app/install.sh | sudo bash -s -- --public-url https://panel.example.com
```

Kurulum betiği sürümün imzasını kontrol eder, paneli systemd altında başlatır ve 30 dakika geçerli, tek kullanımlık bir kurulum bağlantısı yazdırır. Güvenlik duvarını değiştirmez. İmzayı kontrol etmek için `ssh-keygen -Y verify` destekli `openssh-client` ya da OpenSSL 3.2 veya üstü gerekir. Seçenekler ve elle kurulum: [Paneli kurma](docs/tr/getting-started/install-panel.md).

Ardından:

1. Kurulum bağlantısını açın ve sahip hesabını oluşturun: bir geçiş anahtarıyla ya da parola ve doğrulayıcı koduyla.
2. **Düğümler → Düğüm ekle** bölümünden bir VPN sunucusu ekleyin ([Düğüm ekleme](docs/tr/getting-started/add-node.md)).
3. **Profiller → Yeni profil** bölümünde bir profil oluşturup düğüme koyun. Profil, tek bir protokolün ayarlarıdır.
4. **Kullanıcılar** bölümünde bir kişi ekleyin ve bağlantısını ona gönderin ([İlk kullanıcılar](docs/tr/getting-started/first-users.md)).

`ssh` çalıştırabilen bir yapay zekâ ajanı kurulumu [bu istemle](docs/en/getting-started/ai-agents.md#install-mistgate-with-an-ai-agent) yapabilir. Sahip hesabını yine siz oluşturursunuz.

## Protokoller

| Protokol | Neyle açılır |
|:--|:--|
| **[Hysteria2](docs/en/guide/hysteria2.md)**<br>UDP (QUIC), resmî çekirdekle. Salamander gizleme, port atlama. | Happ, Mihomo çekirdekli uygulamalar, sing-box uygulamaları |
| **[VLESS](docs/en/guide/vless.md)**<br>TCP, xray-core ile. REALITY ya da TLS; TLS doğrudan veya CDN arkasında. | Happ, Mihomo çekirdekli uygulamalar, sing-box uygulamaları |
| **[AmneziaWG](docs/en/guide/amneziawg.md)**<br>UDP. 3.1 ve 2.0 sürümleri, her cihaza ayrı anahtar. | AmneziaVPN, Mihomo çekirdekli uygulamalar |
| **[TrustTunnel](docs/en/guide/trusttunnel.md)** (deneysel)<br>Gerçek sertifikalı sıradan HTTPS içinde VPN. | Resmî TrustTunnel uygulamaları, Mistgate uygulaması |
| **[MTProto](docs/en/guide/mtproto.md)** (deneysel)<br>Yalnızca Telegram için bir proxy, VPN değil. | Telegram |
| **[Mist](docs/mist-v1.md)** (deneysel)<br>Mistgate'in kendi protokolü. Cihaz başka bir ağa geçince bağlantı kopmaz. | Mistgate uygulaması, 0.1.11 veya üstü |
| **[DNS tüneli](docs/en/guide/dns-tunnel.md)** (deneysel)<br>DNS sorgularının içinde TCP; başka hiçbir şeyin geçmediği ağlar için. Yavaş: mesajlara ve hafif sayfalara yeter. | Mistgate uygulaması, 0.1.12 veya üstü |

Deneysel protokoller yenidir ve gerçek kullanımda henüz sınanmamıştır. Önce bir iki kişiyle deneyin.

Abonelik bağlantısı Hysteria2, VLESS ve AmneziaWG'yi taşır; panel biçimi, isteyen uygulamaya göre seçer. Bazı uygulamalar her profili okuyamaz: bkz. [ne nerede çalışır](docs/en/guide/subscriptions/link.md#what-works-where). AmneziaVPN, TrustTunnel ve Telegram anahtarları kişinin sayfasındadır.

[Windows için Mistgate](https://github.com/Mistgate/mistgate-client) projenin kendi uygulamasıdır. Hem bu panellerle hem de sıradan abonelik bağlantılarıyla çalışır.

VMess, Trojan, Shadowsocks, TUIC ve düz WireGuard desteklenmez. Protokol eklemek için: [protokol eklentisi sözleşmesi](docs/en/reference/architecture.md#the-protocol-plugin-contract).

## Neler yapar

<img alt="Mistgate'in parçaları: yönetim panelini siz kullanırsınız, uygulama bağlantısını panelden alır, VPN trafiği uygulamadan düğüme gider, düğüm panelle bağlantısını korur" src="docs/en/diagrams/how-it-fits.svg" width="720">

Aşağıdaki klipler, uydurma verilerle çalışan gerçek yönetim panelini gösterir.

<table>
<tr>
<td width="50%">
<h3>Tarayıcıdan sunucu ekleme</h3>
<p>Sunucunun adresini yazın ve SSH anahtarını sağlayıcınızın gösterdiğiyle karşılaştırın. Panel kendi anahtarıyla ya da parolayla giriş yapar, etkin UFW veya firewalld içinde portları açar ve imzalı ajanı kurar. Panele SSH erişimi vermeden, tek kullanımlık bir komutu sunucuda kendiniz de çalıştırabilirsiniz.</p>
<p><a href="docs/tr/getting-started/add-node.md">Belgeler →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/addnode-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/addnode-light-en.webp"><img alt="Yeni düğüm penceresi: düğüm bağlanana kadar sunucunun adresi, giriş, kontroller ve kurulum adımları" src="docs/images/readme/addnode-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>Her kişiye bir bağlantı ve bir sayfa</h3>
<p>Beş dilde sunulan sayfada kişinin telefonu ya da bilgisayarı için yönergeler, kalan gün ve trafik, bir de cihazları bulunur. Trafiği, süreyi ve cihaz sayısını siz sınırlarsınız; kişinin hangi sunucuları alacağını gruplar belirler.</p>
<p><a href="docs/en/guide/users-and-groups.md">Gruplar</a> · <a href="docs/tr/guide/user-page.md">Belgeler →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/link-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/link-light-en.webp"><img alt="Yönetim panelinde bir kişinin kartı: trafik, abonelik bağlantısı ve QR kodlu pencere" src="docs/images/readme/link-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>İstemci gözüyle kontroller</h3>
<p>Bir sunucu çevrimiçi olduğu hâlde insanlar bağlanamayabilir. Bu yüzden panel her 5 dakikada bir, her düğümdeki her profile gerçek bir tünel açar. Art arda iki başarısızlıktan sonra uyarı alırsınız. Her düğüm ayrıca kendi sunucusunda 23 kontrol yapar.</p>
<p><a href="docs/en/operations/health.md">Belgeler →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/health-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/health-light-en.webp"><img alt="Kontrol tablosu: düğümler ve protokoller, yanıt süreleriyle; sorunlu bir düğüm nedenini göstermek için açılmış" src="docs/images/readme/health-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>Tek TCP 443 üzerinde birkaç protokol</h3>
<p>Birçok ağ yalnızca TCP 443'ü geçirir. Bir düğüm bu portta VLESS, TrustTunnel ve MTProto'yu birlikte sunabilir. Ajan, istemcinin istediği adı okur ve bağlantıyı şifresini çözmeden doğru hizmete iletir.</p>
<p><a href="docs/en/guide/shared-port.md">Belgeler →</a></p>
</td>
<td width="50%"><img alt="Tek TCP 443, birkaç hizmet: ajan her bağlantıyı içindeki ada göre bir hizmete iletir" src="docs/en/diagrams/shared-443.svg" width="100%"></td>
</tr>
<tr>
<td width="50%">
<h3>Geri alınabilen güncellemeler</h3>
<p>Düğümler siz başlatmadan güncellenmez. Önce tek bir düğüm güncellenir ve kontrolleri geçmek için en fazla 5 dakikası olur, sonra sıra diğerlerine gelir. Kontrolü geçemeyen düğüm önceki sürümüne döner ve güncelleme duraklar. Yeni sürüm ayakta kalamazsa panel de eskisine döner.</p>
<p><a href="docs/en/operations/updates.md">Belgeler →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/updates-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/updates-light-en.webp"><img alt="Güncellemeler sayfası: ilk düğüm güncellenip kontrol edilir, sonra sıra diğerlerine gelir" src="docs/images/readme/updates-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>Yapay zekâ hazırlar, siz onaylarsınız</h3>
<p>Asistan, kendi API anahtarınızla bir bulut modelinde çalışır; okudukları o sağlayıcıya gider. Siz <b>Uygula</b> düğmesine basmadan hiçbir şey değişmez. Dışarıdaki bir ajan MCP üzerinden bağlanır: düğümlerde, profillerde ve ortak ayarlarda yapacağı değişiklikler onayınızı bekler. Birkaç kişide onaysız değişiklik yapabilir; varsayılan sınır saatte 10 kişidir.</p>
<p><a href="docs/en/reference/mcp.md">MCP</a> · <a href="docs/en/guide/assistant.md">Belgeler →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/assistant-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/assistant-light-en.webp"><img alt="Asistan: bir soru, önerilen değişikliklerle yanıt, Onayla ve uygula düğmesi ve uygulandığını söyleyen satır" src="docs/images/readme/assistant-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>Şablondan kamuflaj siteleri</h3>
<p>Düğümü ya da paneli açan bir yabancı sıradan bir site görür. Bir ülke ve on türden birini seçin; panel o ülkenin dilinde bir site kurar. Kendi sitenizi de koyabilirsiniz. Yönetim paneli gizli bir yolun ya da ana bilgisayar adının arkasındadır.</p>
<p><a href="docs/en/guide/decoy-site.md#a-site-from-a-template">Belgeler →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/decoys-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/decoys-light-en.webp"><img alt="Şablondan penceresi: bir ülke, bir tür, yeni sitenin önizlemesi ve Başka sürüm düğmesi" src="docs/images/readme/decoys-dark-en.webp" width="100%"></picture><br><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/decoys-sites-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/decoys-sites-light-en.webp"><img alt="Üreticinin yaptığı beş türden beş site yan yana kayıyor" src="docs/images/readme/decoys-sites-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>Şifreli yedekler</h3>
<p>Kopyalar Cloudflare R2 kovanıza ya da bir dosyaya gider ve panelden çıkmadan önce şifrelenir. Geri yükleme, bir şeyi değiştirmeden önce kopyada ne olduğunu gösterir; önceki veriler de saklanır.</p>
<p><a href="docs/en/operations/backups.md">Belgeler →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/backups-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/backups-light-en.webp"><img alt="Yedekten geri yükle penceresi: dosya kontrol edildi, panel verilerini geri yüklüyor ve geri geliyor" src="docs/images/readme/backups-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>Sunucuların sistem güncellemeleri</h3>
<p>Hangi sunucuların güvenlik güncellemesi ya da yeniden başlatma beklediğini, her birine girmeden görün. Tek bir sunucuyu güncelleyin ya da birkaçını işaretleyin, sırayla güncellensinler. İlk gerçek hatada işlem durur.</p>
<p><a href="docs/en/operations/updates/os.md">Belgeler →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/os-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/os-light-en.webp"><img alt="Sunucu sistemleri sekmesi: çekirdekleri ve bekleyen güncellemeleriyle sunucular, biri güncelleniyor, bitti" src="docs/images/readme/os-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>WARP üzerinden çıkış</h3>
<p>Bir profil trafiğini Cloudflare WARP üzerinden çıkarabilir, düğüm başına tek hesapla. Panel tünelin çalışıp çalışmadığını ve hangi sitelerin onu engellediğini kontrol eder. WARP tüneli düştüğünde trafik düğümün kendi adresinden çıkmaz.</p>
<p><a href="docs/en/guide/warp.md">Belgeler →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/warp-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/warp-light-en.webp"><img alt="Bir düğümün WARP kartı: tünel açık ve çıkış kontrolü geçiyor, altında tüneli düşmüş bir kart" src="docs/images/readme/warp-dark-en.webp" width="100%"></picture></td>
</tr>
</table>

### Ayrıca

- **Engellere karşı.** Bir [aktarıcı](docs/en/guide/relays.md), kişileri sunucuya başka bir düğümünüz üzerinden ulaştırır. [Erişilebilirlik](docs/en/operations/reachability.md), sunucularınızın bir ülkenin içinden açılıp açılmadığını kontrol eder; varsayılan olarak kapalıdır ve kaynaklarının çoğu yalnızca Rusya'yı kapsar.
- **Uygulamalar için DNS.** [Ön ayarlar](docs/en/guide/dns.md) DNS sunucularını seçer, reklamları engeller ve bir ülkenin sitelerini VPN dışından geçirir. Bir gruba ya da tek bir kişiye verebilirsiniz.
- **Telegram.** Bir bot [yöneticiye uyarı gönderir](docs/en/operations/telegram-alerts.md). Diğeri, süreleri ya da trafikleri bittiğinde veya sunucuları çalışmadığında [kişilere yazar](docs/en/guide/notifications.md). Siz ayarlayana kadar ikisi de kapalıdır.
- **Sunucuların bakımı.** Düğüm adresinin itibarını ve oradan hangi sitelerin açıldığını görün ([v0.2.3](https://github.com/Mistgate/mistgate/releases/tag/v0.2.3) ile geldi), [sunucuyu UFW ile kapatın](docs/en/guide/nodes/server.md#server), [BitTorrent'i engelleyin](docs/en/guide/torrent-protection.md).
- **Herkese açık sunucu olmadan.** Panel [evde, NAT arkasında](docs/en/guide/subscription-host.md) ya da önizleme olarak [Cloudflare Workers üzerinde](docs/en/getting-started/install-edge.md) çalışabilir. İkisi de gerçek kullanımda henüz sınanmamıştır.

Bazı varsayılanlar Rusya'daki kullanıcılara göre seçilmiştir. Hepsi ayarlardan değiştirilebilir.

## Kararlı mı?

Beta aşamasında ve henüz yeni: v0.1.0, 3 Ekim 2026'da çıktı. 1.0'a kadar API, kayıtlı ayarlar ve düğüm protokolü değişebilir. Eski sürümlerden yükseltme henüz otomatik olarak test edilmiyor. 1.0'a kadar kalanlar: [Durum ve yol haritası](docs/en/roadmap/status.md).

Ben kendi altı sunucumda, ailem ve arkadaşlarım için kullanıyorum.

- **Bağlantılar.** Panel kapalıyken düğüm son ayarlarıyla çalışır; bir kişide yapılan değişiklik sunucuyu yeniden başlatmaz. [Performans testinde](docs/en/reference/benchmarks.md) kullanıcı ekleyip çıkarmak ve paneli yeniden başlatmak hiçbir bağlantıyı koparmadı.
- **Testler.** [CI](.github/workflows/ci.yml) her push'ta çalışır: panelin, ajanın ve yönetim panelinin testleri, veri yarışı dedektörü, `govulncheck`, Debian ve Ubuntu'da kurulum betiği. Gerçek istemcilerle (Hysteria2, AmneziaWG, Xray, mihomo, sing-box) [uçtan uca test](scripts/e2e-wsl.sh) her sürümden önce elle çalıştırılır.
- **İmzalı sürümler.** GitHub Actions her etiketi taslak olarak derler. Ben onu çevrimdışı sürüm anahtarının bulunduğu bir makinede etiketten yeniden derler ve yalnızca birebir aynı olan ikili dosyaları imzalarım. Panel ve düğümler yalnızca imzalı derlemeleri kurar. [Sürümler ve imzalama](docs/en/operations/releases.md)

Mistgate yapay zekâ kodlama ajanlarıyla yazılıyor. Yazdıklarını ben gözden geçiriyor, neyin birleştirilip yayımlanacağına ben karar veriyorum; yukarıdaki kontroller onların kodu için de herkesinkiyle aynıdır. Bir ajanla yapılan commit'ler bir `Co-Authored-By` satırı taşır; ajanların uyduğu kurallar [AGENTS.md](AGENTS.md) dosyasındadır.

## Diğer panellerle karşılaştırma

**Diğerleri önde:** protokol sayısında, topluluk büyüklüğünde, yönetici rollerinde ve Telegram botlarında. VMess, Trojan, Shadowsocks, TUIC ya da düz WireGuard, birden çok yönetici veya Telegram'dan yönetilen bir panel gerekiyorsa onlardan birini seçin.

**Mistgate'in farkı** sunucularla nasıl ilgilendiğinde: onları SSH ile ekler, gerçek bir tünelle dener ve yalnızca imzalı güncellemeleri kurar. AmneziaWG'de her cihazın ayrı anahtarı vardır.

**Bellek.** Boştaki panel 39-44 MiB kullanır, 3x-ui ise 73-76 MiB. VPN de aynı sunucudaysa durum tersine döner: Mistgate 92 MiB, 3x-ui 81 MiB.

<details>
<summary>Tablo: Mistgate, 3x-ui, Remnawave, Hiddify, PasarGuard, s-ui</summary>

| | Mistgate | 3x-ui | Remnawave | Hiddify | PasarGuard | s-ui |
|:--|:--|:--|:--|:--|:--|:--|
| Docker olmadan çalışır | ✅ | ✅ | ❌ | ✅ | 🟡 kısmen | ✅ |
| Veritabanı | SQLite | SQLite veya PostgreSQL | PostgreSQL + Redis | MySQL + Redis | SQLite, MySQL, MariaDB veya PostgreSQL | SQLite |
| Boştaki panelin RAM kullanımı | 39-44 MiB¹ | 73-76 MiB¹ | 436-464 MiB¹ | ölçülmedi | 273-277 MiB¹ | ölçülmedi |
| Panelden düğüm ekleme (SSH) | ✅ | ❌ | ❌ | ❌ | ❌ | ? |
| Hysteria2 | ✅ yerel | ✅ | 🟡 kısmen | ✅ | ✅ | ✅ |
| VLESS REALITY | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| AmneziaWG | ✅ yerel, 2.0 ve 3.1 | ✅ 3.1 | ❌ | ❌ | ❌ | ❌ |
| TrustTunnel | ✅ deneysel | ❌ | ❌ | ❌ | ❌ | ❌ |
| Telegram proxy (MTProto) | ✅ deneysel | ✅ | ❌ | ✅ | ✅ kaynak kodunda | ❌ |
| WireGuard | ❌ | ✅ | 🟡 yalnızca çekirdek yapılandırmasıyla | ✅ | ✅ | ✅ |
| TUIC | ❌ | ✅ | ❌ | ✅ | 🟡 sing-box çekirdeği, yalnızca kaynak kodunda | ✅ |
| VMess, Trojan, Shadowsocks | ❌ | ✅ | 🟡 kısmen | ✅ | ✅ | ✅ |
| Xray JSON ya da sing-box abonelikleri | ✅ ikisi de | Xray JSON | ✅ ikisi de | ✅ ikisi de | ✅ ikisi de | sing-box |
| Giriş düğümü üzerinden aktarma | ✅ | 🟡 giden zincirleme | 🟡 elle köprü | ✅ aktarıcı alan adları | ? | ? |
| Kamuflaj sitesi | ✅ | 🟡 yalnızca Hysteria2 | ? | ✅ | ? | ? |
| Cihaz sınırı | ✅ | ✅ | ✅ | ? | ✅ | ? |
| Rolleri olan birden çok yönetici | ❌ tek yönetici | ? | ❌ | ✅ | ✅ | ? |
| Sağlık kontrolleri ve uyarılar | ✅ istemci gözüyle kontroller, düğüm teşhisi, bir ülkenin içinden erişilebilirlik | ✅ tünel izleme (isteğe bağlı) | ✅ durum, Prometheus | 🟡 kısmen | 🟡 kısmen | 🟡 yalnızca durum |
| Telegram botu | 🟡 yöneticiye uyarılar, kişilere bildirimler | ✅ | 🟡 kısmen | ✅ | ✅ | 🟡 yalnızca üçüncü taraf botu |
| Yapay zekâ ajanları için yerleşik MCP sunucusu | ✅ | ❌ | ❌ | ? | ? | ? |

¹ Tüm panel süreç grubunun özel belleği; boşta, 0 ile 200 arası kullanıcı, bağlı düğüm yok, 1 vCPU / 1 GB'lık bir test sunucusunda (3x-ui'de Xray çekirdeği ve fail2ban dahil). Yöntem, sürümler ve sınırlar: [Performans testleri](docs/en/reference/benchmarks.md). “?”, projenin kendi README'sinin ve belgelerinin bu konuda bir şey söylemediği anlamına gelir. Başka bir proje için “❌”, projenin bunu kendisinin söylediği ya da kaynak kodunun bu özellikten söz etmediği anlamına gelir (2026-11-24 tarihli kod araması). "yerel", düğümde protokolün kendi çekirdeğinin çalıştığı anlamına gelir; Xray veya sing-box içindeki yeniden gerçekleştirimi değil.

</details>

9 Ekim 2026'da ve kısmen 24 Kasım'da kontrol edilen bütün kaynaklar: [Diğer panellerle karşılaştırma](docs/en/reference/comparison.md).

## Belgeler

Her şey [mistgate.app](https://mistgate.app/tr/docs/) adresinde ve [`docs/`](docs/README.md) klasöründe. Başlangıç sayfaları Türkçe, geri kalanı şimdilik İngilizce.

- Başlamak için: [Genel bakış](docs/tr/getting-started/overview.md), [Gereksinimler](docs/tr/getting-started/requirements.md), [İlk kullanıcılar](docs/tr/getting-started/first-users.md)
- İşletmek için: [Sağlık](docs/en/operations/health.md), [Güncellemeler](docs/en/operations/updates.md), [Yedekler](docs/en/operations/backups.md), [Sorun giderme](docs/en/operations/troubleshooting.md)
- Otomasyon için: [CLI](docs/en/reference/cli.md), [API](docs/en/reference/api.md), [MCP](docs/en/reference/mcp.md), [Mimari](docs/en/reference/architecture.md)

## Katkıda bulunmak

Hata bildirimleri, düzeltmeler ve belge katkıları memnuniyetle karşılanır. [CONTRIBUTING.md](CONTRIBUTING.md) (İngilizce) derlemeyi, kod haritasını ve kontrolleri anlatır. Kodlama ajanı için [AGENTS.md](AGENTS.md) ve [hazır bir istem](docs/en/getting-started/ai-agents.md#contribute-with-a-coding-agent) var.

## Güvenlik

Güvenlik açıklarını gizli olarak bildirin: bkz. [SECURITY.md](SECURITY.md). Panelin veri dizinini, `/var/lib/mistgate`, yedekleyin: veritabanı, ana anahtar ve düğümlerinizin güvendiği CA orada durur.

## Lisans

[GNU Affero General Public License v3.0 only](LICENSE). Değiştirilmiş bir paneli başkaları için çalıştırıyorsanız, yönetim panelindeki “Kaynak kod” bağlantısı (`serve --source-url`) sizin kaynak kodunuza gitmelidir.

## Yıldız geçmişi

<a href="https://www.star-history.com/?repos=mistgate%2Fmistgate&type=date&legend=top-left">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=mistgate/mistgate&type=date&theme=dark&legend=top-left" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=mistgate/mistgate&type=date&legend=top-left" />
   <img alt="Yıldız geçmişi grafiği" src="https://api.star-history.com/chart?repos=mistgate/mistgate&type=date&legend=top-left" />
 </picture>
</a>
