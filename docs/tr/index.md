---
title: Mistgate belgeleri
seoTitle: "Mistgate belgeleri: kurulum, düğümler, protokoller, API"
description: Belgelerde neler olduğu, nerede bulunacağı ve hangi sırayla okunacağı.
---

Mistgate, kendi VPN düğümleriniz için kendi sunucunuzda çalışan bir paneldir: panel için bir ikili dosya, düğüm ajanı için bir ikili dosya, tek abonelikte Hysteria2, VLESS REALITY ve AmneziaWG. Bu belgeler kodun bugün ne yaptığını anlatır; henüz geliştirilmekte olan özellikler **Planlanıyor** diye işaretlenir.

## Neler nerede

| Bölüm | Ne için |
|:--|:--|
| [Başlarken](getting-started/overview.md) | Kavramlar, nelere ihtiyacınız olduğu ve boş bir sunucudan çalışan aboneliği olan ilk kullanıcıya giden yol. |
| [Kılavuz](guide/nodes.md) | Yönetim panelinde günlük iş: düğümler, profiller, protokoller, WARP, kullanıcılar, abonelikler, istemci uygulamaları, kullanıcı sayfası, DNS. |
| [İşletim](operations/health.md) | Düğümleri sağlıklı, güncel ve güvenli tutmak ve bir şey bozulduğunda ne yapılacağı. |
| [Yol haritası](roadmap/status.md) | Nelerin bittiği, nelerin denendiği, sırada ne olduğu ve bilinen sınırlar. |
| [Başvuru](reference/cli.md) | Tam komutlar, bayraklar, ortam değişkenleri, API, MCP sunucusu ve parçaların nasıl birbirine bağlandığı. |

*Nereden başlamalı*

## Boş bir sunucudan ilk kişiye

Dört adım: panel, bir düğüm, kullanıcılı bir profil ve bir bağlantı. Aşağıdaki bölümler her adımda ne yapılacağını söyler; gerisi bağlantı verilen sayfalardadır. Okuma sırasıyla:

1. [Genel bakış](getting-started/overview.md) ve [Gereksinimler](getting-started/requirements.md): panel, düğüm ve profilin ne olduğu ve hangi sunuculara ihtiyacınız olduğu.
2. [Paneli kurma](getting-started/install-panel.md): resmî sürümden, elle ya da [yapay zekâ ajanı kılavuzundaki](getting-started/ai-agents.md) kurulum istemiyle. Ya da önizleme olarak, kendi sunucunuz olmadan [Cloudflare Workers üzerinde](getting-started/install-edge.md).
3. [SSH ile düğüm kurma](getting-started/ssh-install.md) ya da kendi çalıştırdığınız bir komutla [düğüm ekleme](getting-started/add-node.md).
4. [İlk kullanıcılar](getting-started/first-users.md): düğümde bir profil, bir grup, bir kullanıcı, bir abonelik bağlantısı.
5. Bağlantıları başkalarına vermeden önce [Sağlık](operations/health.md), [Güvenlik](operations/security.md) ve [şifreli yedekler](operations/backups.md).
6. Kılavuz sayfaları ihtiyaç duydukça; betik yazarken ya da otomasyon kurarken Başvuru.

*Başlamadan önce*

## Nelere ihtiyacınız var

Panel için bir Linux sunucusu, düğümler için bir ya da daha fazla Linux sunucusu ve bir alan adı. Tam liste [Gereksinimler](getting-started/requirements.md) sayfasındadır.

- **Panel sunucusu.** amd64 ya da arm64 üzerinde systemd'li Linux ve root erişimi. Alan adının A kaydı doğrudan ona işaret eder, TCP 80 ve 443 boştur. Paneli kendi sunucusunda tutun: aynı ana makinedeki bir düğüm bu portlar için onunla yarışırdı.
- **Düğüm sunucusu.** Ubuntu 22.04 ya da daha yenisi veya Debian 12 ya da daha yenisi, amd64 ya da arm64, systemd, en az 256 MiB bellek ve genel bir IPv4 adresi. SSH kurulum aracı panel sunucusundan root olarak ya da parolasız `sudo -n` kullanabilen bir kullanıcıyla girer.
- **Düğüm portları.** Gelen: Hysteria2 için UDP 443, her AmneziaWG profili için 10000 ile 60000 arasında rastgele bir UDP portu, VLESS için ve Hysteria2'nin istemci olmayan herkese gösterdiği HTTPS sitesi için TCP 443, port boşsa Let's Encrypt için TCP 80. Giden: panele TCP 443. Yönetim portu yoktur: ajan panele kendisi bağlanır.
- **`nft` komutu.** Debian 13 bulut imajlarında yoktur. SSH ile kurulum `nftables` paketini kendisi kurar; elle kurulumda root olarak `apt-get install -y nftables` çalıştırın.

*Şema*

## Parçalar nasıl birbirine oturur

Uygulama panelle yalnızca bağlantısını alırken konuşur. VPN trafiği doğrudan uygulamadan düğüme, oradan internete gider; panelden geçmez.

![Mistgate'in parçaları nasıl birbirine oturur: siz yönetim panelini kullanırsınız, kişinin uygulaması bağlantısını panelden çeker, VPN trafiği uygulamadan düğüme ve oradan internete gider, düğüm panele tek bir bağlantı açık tutar](diagrams/how-it-fits.svg)

- **Panel.** Kurulum başına bir tane. İnsanları, protokol ayarlarını ve sunucuları tutar; yönetim panelini, abonelikleri ve kullanıcı sayfalarını sunar.
- **Düğüm ve ajan.** Trafiğin geçtiği Linux sunucusu ve üzerindeki `mistgate-node` hizmeti.
- **Profil.** Bir protokolün hazır ayar kümesi. Bir düğüme konmadıkça hiçbir şey yapmaz.
- **Grup.** Profil kümesi. Her kullanıcı bir ya da birkaç gruptadır ve bu grupların profillerini alır.
- **Kullanıcı.** Erişimi olan kişi: bir grup, trafik kotası, süre ve cihaz sınırı.
- **Abonelik bağlantısı.** Kişi başına tek gizli bağlantı: uygulama sunucuları, tarayıcı kişinin sayfasını alır.

Kavramların tamamı [Genel bakış](getting-started/overview.md) sayfasında anlatılır.

*Birinci adım*

## Paneli kurun

Alan adı doğrudan sunucuyu gösteren ve TCP 80 ile 443 boş olan temiz bir Linux sunucusunda (amd64 ya da arm64, systemd) root olarak çalıştırın:

```domain
Panel alan adınız: panel.example.com
```

```sh
curl -fsSL https://mistgate.app/install.sh | sudo bash -s -- --public-url https://panel.example.com
```

Kurulum aracı son sürümü indirir, imzasını doğrular, `mistgate setup` komutunu çalıştırır ve systemd hizmetini kurar. Sonunda 30 dakika geçerli tek kullanımlık bir bağlantı yazdırır: onu açın ve sahibi oluşturun (geçiş anahtarı önerilir; ya da parola ve doğrulayıcı kodu). İlk yönetici sahiptir ve sihirbaz ilk kullanıcılarınız için boş bir "Herkes" grubu oluşturur.

Yönetim paneline ulaşma yolu bir kez, kurulumda seçilir: varsayılan panel adresinde gizli bir yoldur, diğer ikisi gizli ana bilgisayar adı ve ayrı bir yerel porttur. Sonradan değiştirilemez: baştan başlamak yeni bir veri dizini ve her düğümün yeniden kaydedilmesi demektir. Hemen veri dizininin (`/var/lib/mistgate`) bir kopyasını alın: ana anahtar içindedir ve o olmadan tüm düğümlerin yeniden kaydedilmesi gerekir. Hepsi [Paneli kurma](getting-started/install-panel.md) sayfasındadır; Cloudflare sürümünün (önizleme) [kendi sayfası](getting-started/install-edge.md) vardır.

*İkinci adım*

## Düğüm ekleyin

Olağan yol SSH ile otomatik kurulumdur: **Düğümler → Düğüm ekle**, **SSH ile** yolu. Panel sunucuya kendisi bağlanır, onu denetler, ajanı kurar ve bağlanmasını bekler. Ana bilgisayar anahtarını onaylamadan önce SHA-256 parmak izini barındırma sağlayıcınızın konsolunda gösterilenle karşılaştırın. Sunucuda Ubuntu 22.04 ya da daha yenisi veya Debian 12 ya da daha yenisi, en az 256 MiB bellek, root olarak ya da `sudo -n` kullanabilen bir kullanıcıyla SSH girişi ve genel bir adres olmalıdır. Panel SSH ile bağlanamıyorsa ya da komutları kendiniz çalıştırmak istiyorsanız [düğümü elle ekleyin](getting-started/add-node.md): root olarak çalıştırılan tek kullanımlık bir komut. Ayrıntılar [SSH ile düğüm kurma](getting-started/ssh-install.md) sayfasındadır.

```tour
Düğüm ekle
[Sunucu]* (1) [Giriş] (2) [Kontrol] (3) [Kurulum] (4)

SSH sunucu adresi {203.0.113.10} | SSH portu {22}
[Sunucuyu kontrol et]*
```

1. **Sunucu.** SSH adresi ve portu. Panel sunucunun ana makine anahtarını okur; henüz kullanıcı adı veya parola gönderilmez.
2. **Giriş.** Anahtarın parmak izini barındırma sağlayıcınızın konsoluyla karşılaştırın, düğüm bilgilerini doldurun ve giriş yöntemini seçin.
3. **Kontrol.** Sistem, bellek, nftables ve panelle bağlantı. Siz başlatana kadar sunucuda hiçbir şey değişmez.
4. **Kurulum.** İş aşama aşama ilerler. Pencereyi kapatabilirsiniz; kurulum arka planda sürer.

*Üçüncü adım*

## Profil, grup, kullanıcı

Bir kişinin bağlantısı dört şey olunca çalışır: bağlı bir düğüm, üzerinde bir profil, o profili içeren bir grup ve gruptaki bir kullanıcı. Genel bakışta aynı adımları gösteren bir **İlk adımlar** kartı vardır ve her birini kendisi işaretler.

- **Profil.** **Profiller → Yeni profil**. Hysteria2 abonelik uygulamaları içindir (Happ ya da mihomo çekirdekli kl!ck, Clash Verge ve FlClash gibi uygulamalar): tek bağlantı tüm sunucuları taşır. AmneziaWG, AmneziaVPN içindir: her cihaz kendi anahtarını alır. Varsayılanlar başlangıç için yeterlidir. Hysteria2'de yalnızca bir alana bakın, sertifikaya: Let's Encrypt, A kaydı düğümü gösteren bir alan adı ve üzerinde açık TCP 80 ile 443 ister; kendinden imzalı (sabitlenmiş) sertifika çıplak bir IP ile de çalışır.
- **Grup.** Kurulum sihirbazı "Herkes" grubunu oluşturdu. Profil formunun altındaki **Oluşturulur oluşturulmaz** bloğu profili tek geçişte düğümünüze koyar ve bu gruba ekler. Profili olmayan grup hiçbir erişim vermez.
- **Kullanıcı.** **Kullanıcılar → Yeni kullanıcı**: bir ad ve bir grup. Varsayılanlar 100 GB kota, aylık sıfırlama, 30 gün, 5 cihaz ve tüm düğümlerdir. Abonelik bağlantısı hemen panonuza kopyalanır.

Ayrıntılar [İlk kullanıcılar](getting-started/first-users.md) sayfasındadır.

```tour
Kullanıcılar [Yeni kullanıcı]* (1)

Ad {Alice} (2) | Grup {Herkes} (2)
Kota {100} (3) | Süre {30} (3) | Cihazlar {5} (3)
[Oluştur]* (4)
```

1. **Yeni kullanıcı.** Kullanıcılar → Yeni kullanıcı.
2. **Ad ve grup.** Kişinin hangi profilleri alacağını grup belirler.
3. **Sınırlar.** Kota, süre ve cihaz sayısı. Varsayılan değerler başlangıç için yeterlidir.
4. **Oluştur.** Abonelik bağlantısı hemen panoya kopyalanır.

*Dördüncü adım*

## Bağlantıyı gönderin

Kullanıcı sayfasındaki **Abonelik bağlantısı** düğmesi bağlantıyı, QR kodunu ve **Göndermek için kopyala** düğmesini gösterir. Bağlantıyı özel mesajla gönderin: kişinin platformu için yönergeleri, kurulacak uygulamaları ve aboneliği ekleyen bir düğmeyi olan bir sayfa açılır. **Abonelikler → Kullanıcı sayfası** altında **Sayfada cihazlar** açıksa, AmneziaVPN kullanan kişi cihazı için anahtarı aynı sayfada oluşturur. Sayfa parolaları açıksa **Göndermek için kopyala** bağlantıyı ve parolayı tek mesaja koyar. **Yeni bağlantı** eskisinin yerini hemen alır: bir bağlantı istediğinizden fazla yayıldıysa bunu yapın ve tanımadığınız cihazları silin.

Çalıştığını şöyle anlarsınız: kullanıcının **Cihazlar** listesinde bir cihaz görünür, kişi düğümün sayfasında ve Genel bakışta çevrimiçi görünür ve trafik saymaya başlar. Fazlası [Kullanıcı sayfası](guide/user-page.md) sayfasındadır.

*Sırada*

## Bağlantıları dağıtmadan önce

- [Sağlık](operations/health.md): istemci gözüyle denetimler, düğüm doktoru ve uyarılar.
- [Güvenlik](operations/security.md): yönetici girişi, roller, oturumlar, kamuflaj sitesi ve gizli yönetim paneli.
- [Şifreli yedekler](operations/backups.md): R2'yi kurma, çevrim dışı kurtarma anahtarı ve bir paneli geri yükleme.

## Tüm sayfalar

### Başlarken

**Tanıyın**

- [Genel bakış](getting-started/overview.md): Mistgate'in ne olduğu ve kavramları: panel, düğüm, profil, düğümdeki sunucu, kullanıcı, grup, cihaz, abonelik, kullanıcı sayfası.
- [Gereksinimler](getting-started/requirements.md): panelin ve düğümlerin neye ihtiyaç duyduğu ve kaynaktan derlemek için gerekenler.

**Panel**

- [Paneli kurma](getting-started/install-panel.md): temiz bir Linux sunucusundan yönetim panelindeki sahip hesabına kadar.
- [Cloudflare sürümünü kurma](getting-started/install-edge.md): sunucu yerine Cloudflare Workers üzerinde panel, `mistgate edge deploy` ile (önizleme).

**Düğümler**

- [Düğüm ekleme](getting-started/add-node.md): düğüm eklemenin iki yolu, elle kurulum komutu ve bir düğümü kaldırma.
- [SSH ile düğüm kurma](getting-started/ssh-install.md): ajanı panelin kendisi kurar; kurulum işleri ve kayıtlı SSH erişimi.

**Yapay zekâ**

- [Yapay zekâ ajanı kılavuzu](getting-started/ai-agents.md): paneli kurmak, düğümleri MCP üzerinden yönetmek ve koda katkıda bulunmak için hazır istemler.

**Kişiler**

- [İlk kullanıcılar](getting-started/first-users.md): bir düğüme profil koyma, onu bir gruba verme, kullanıcı oluşturma ve bağlantıyı gönderme.

### Kılavuz

**Düğümler ve profiller**

- [Düğümler](guide/nodes.md): düğüm sayfası, durumu ve ajanın sunucuda ne yaptığı.
- [Profiller](guide/profiles.md): profilin ne olduğu ve bir düğümde nasıl sunucuya dönüştüğü.

**Protokoller**

- [Hysteria2](guide/hysteria2.md): Hysteria2 profil ayarları, sertifikalar ve gizleme.
- [VLESS REALITY](guide/vless.md): TCP ve XHTTP üzerinden VLESS profilleri, Hysteria2 yerine ne zaman seçileceği, REALITY hedefinin nasıl seçileceği, portlar ve uygulamalar.
- [Aynı düğümde VLESS ve Hysteria2](guide/vless-and-hysteria2.md): kimin nerede dinlediği, VLESS TCP 443'ü alınca Hysteria2 sitesine ve Let's Encrypt'e ne olduğu ve VLESS'i birkaç kişiyle nasıl deneyeceğiniz.
- [MTProto (Telegram proxy'si)](guide/mtproto.md): yalnızca Telegram uygulaması için bir proxy (deneysel): el sıkışmadaki adın iki seçeneği, kişinin anahtarı ve bağlantısı, aktarıcılar ve sınırları.
- [AmneziaWG](guide/amneziawg.md): AmneziaWG 2.0 ve 3.1 profilleri, kullanıcı alanı ya da çekirdek modülü, cihazlar ve anahtarlar.
- [WARP](guide/warp.md): bir profilin trafiğini Cloudflare WARP üzerinden çıkarma.
- [Giriş düğümü üzerinden aktarıcılar](guide/relays.md): ağı bir düğümü engelleyen kişilere aktarıcının ne zaman yardım ettiği, neyi çözemediği, girişin neyi gördüğü ve nasıl ekleneceği.

**Kişiler ve abonelikler**

- [Kullanıcılar ve gruplar](guide/users-and-groups.md): kullanıcılar, gruplar, cihazlar, trafik sınırları ve süreler.
- [Abonelikler](guide/subscriptions.md): kişi başına bir bağlantı ve her uygulamanın hangi biçimi aldığı.
- [İstemci uygulamaları](guide/client-apps.md): hangi platformda hangi uygulama, her birinin ne aldığı, tek dokunuşla ekleme bağlantıları, kl!ck ve uygulamaların yönetim panelinde ve MCP üzerinden ayarlanması.
- [Kullanıcı sayfası](guide/user-page.md): kişinin kendi sayfası: talimatlar, QR kodu ve trafik.

**Ağ ve koruma**

- [DNS](guide/dns.md): kullanıcılar ve gruplar için DNS hazır ayarları ve düğümlerin DNS'i.
- [Torrent koruması](guide/torrent-protection.md): düğüm başına BitTorrent engelleyicisi, neyi yakaladığı ve olaylarının neyi gösterdiği.
- [Kendi kamuflaj siteniz](guide/decoy-site.md): yerleşik kamuflaj sayfasını kendi küçük sitenizle değiştirme ve benzersiz bir site uyduran bir yapay zekâ ajanı için hazır istem.

### İşletim

**İzleme**

- [Sağlık](operations/health.md): istemci gözüyle kontroller, düğüm Teşhisi ve uyarılar.
- [Erişilebilirlik](operations/reachability.md): düğümlerin bir ülkenin içinden açılıp açılmadığı: Globalping, engelleme listeleri, TSPU ölçümü, her düğümün haftası ve uyarı.
- [Telegram uyarıları](operations/telegram-alerts.md): bot, sohbetinizi bağlama, ne kime gönderilir ve panel gözcüsü.
- [Panel gözcüsü](operations/panel-watcher.md): Cloudflare paneli dakikada bir kontrol eder ve kesintileri Telegram'da bildirir.

**Güncellemeler**

- [Güncellemeler](operations/updates.md): düğümün kendi kendini güncellemesi, bir düğümü hemen ya da zamanlanmış güncelleme, geri almalar ve paneli güncelleme.
- [Sürümler ve imzalama](operations/releases.md): sürüm anahtarı, tekrarlanabilir derlemeler, imzalama ve yayımlama, kendi paketiniz.

**Koruma**

- [Şifreli yedekler](operations/backups.md): R2'yi yapılandırma, çevrimdışı kurtarma kimliğini koruma ve paneli geri yükleme.
- [Güvenlik](operations/security.md): yönetici girişi, roller, yeniden doğrulama, oturumlar, denetim, kamuflaj sitesi ve gizli yönetim paneli, veri dizini ve yedekler, erişimi kurtarma.

**Bir şey bozulduğunda**

- [Sorun giderme](operations/troubleshooting.md): sık karşılaşılan sorunlar ve nedenlerinin nasıl bulunacağı.

### Yol haritası

- [Durum ve yol haritası](roadmap/status.md): mevcut sürümün neler yaptığı, sırada neler olduğu ve bilinen sınırlar.

### Referans

**Komutlar ve ayarlar**

- [CLI](reference/cli.md): her `mistgate` ve `mistgate-node` komutu ve bayrağı.
- [Yapılandırma](reference/configuration.md): her `serve` ve `setup` bayrağı, her `MISTGATE_*` ortam değişkeni ve veri dizininin düzeni.

**Otomasyon**

- [API](reference/api.md): Connect API, API token'ları ve profilleri.
- [MCP](reference/mcp.md): MCP sunucusu, stdio proxy'si, araçlar, plan / uygulama ve onaylar.

**Nasıl çalışır**

- [Mimari](reference/architecture.md): panelin, ajanların ve istemcilerin birbirleriyle nasıl konuştuğu.
- [SSS](reference/faq.md): sık sorulan sorulara kısa yanıtlar.

**Karşılaştırmalar**

- [Diğer panellerle karşılaştırma](reference/comparison.md): Mistgate'in 3x-ui, Marzban, PasarGuard, Remnawave, Hiddify Manager ve s-ui ile yan yana karşılaştırması, kaynaklarıyla.
- [Performans testleri](reference/benchmarks.md): Mistgate'in belleği, işlemcisi, açılış süresi ve yükü; aynı küçük sunucuda 3x-ui, Remnawave ve PasarGuard ile karşılaştırmalı, yöntem ve sınırlarla birlikte.
