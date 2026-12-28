---
title: SSH ile düğüm kurma
description: Panelin düğüm ajanını temiz bir sunucuya kendi anahtarıyla ya da bir parolayla SSH üzerinden kurmasına izin verin, kurulum işlerini izleyin, iptal edin ve yeniden deneyin, kayıtlı SSH erişimini yönetin.
meta:
  Kim: "sahip"
  Sunucu: "Ubuntu 22.04+ veya Debian 12+, amd64 veya arm64"
  Giriş: "root ya da sudo -n kullanabilen bir kullanıcı"
---

- **Komut yok.** **Düğümler → Düğüm ekle → SSH ile** altındaki sihirbaz her şeyi kendisi yapar.
- **Sunucu anahtarını siz doğrularsınız.** Panel parmak izini gösterir, siz onu güvendiğiniz bir kopyayla karşılaştırırsınız.
- **Başlatana kadar sunucu değişmez.** İlk üç adım yalnızca okur. Değişiklikler **Kurulumu başlat** düğmesiyle başlar.
- **Arka planda çalışır.** Pencereyi kapatabilirsiniz: iş sürer ve kurulum yöneticisi aşamalarını gösterir.

SSH kurulumunda panelin kendisi yeni sunucuya bağlanır, onu kontrol eder, düğüm ajanını kurar ve bağlanmasını bekler: sunucuya hiçbir şey kopyalamaz ve hiçbir komut yapıştırmazsınız. Bu sahibin işidir ve **Düğümler → Düğüm ekle → SSH ile** yolundan başlar. Bir yapay zekâ ajanı aynı kurulumu MCP üzerinden başlatabilir ve siz onu yönetim panelinde onaylarsınız: bkz. [Yapay zekâ ajanı kılavuzu](ai-agents.md). Panel sunucuya SSH ile ulaşamıyorsa [elle kurulumu](add-node.md) kullanın.

*Başlamadan önce*

## Nelere ihtiyacınız var

### Sunucu

- Ubuntu 22.04 ya da daha yenisi veya Debian 12 ya da daha yenisi, amd64 ya da arm64, systemd, en az 256 MiB RAM ve `/root` içinde ajan için boş yer (boyutu artı 64 MiB) olan bir sunucu. Bkz. [Gereksinimler](requirements.md).
- `root` olarak ya da parola sormadan `sudo -n` çalıştıran bir hesap olarak SSH girişi; sunucuda panelin anahtarıyla (aşağıdaki “Panel anahtarıyla giriş” bölümüne bakın) ya da parolayla. Adres herkese açık olmalıdır: özel, loopback ve link-local adresler reddedilir.
- Panel sunucusuna açık SSH. Bir sağlayıcı güvenlik duvarı ya da güvenlik grubu SSH'ı sınırlıyorsa, önce SSH portuna gelen TCP'ye panel sunucusunun herkese açık çıkış adresinden izin verin. Panel yalnızca ana bilgisayardaki güvenlik duvarını ve yalnızca SSH bağlandıktan sonra değiştirebilir.

### Panel

- Panelin ajan adresine sunucudan ulaşılabilmelidir: panelin TCP 443 üzerindeki herkese açık adresi ya da `serve --agent-addr` ile verilen adres. Kontroller bunu dener.
- Panelin bildiği herkese açık bir adres: `setup --public-url` ya da `serve --agent-addr`. O olmadan sihirbaz “Panelin herkese açık adresi ayarlanmamış” der.
- Panelin veri dizininde güvenilir, süresi dolmamış bir düğüm ajanı paketi. Resmî sürümden bir panel onu başlarken ve ondan sonra her 10 dakikada bir GitHub Releases'tan indirir. Kendi derlediğiniz bir panelin `<data-dir>/dist` içinde sizin imzaladığınız bir pakete ihtiyacı vardır: bkz. [Sürümler ve imzalama](../operations/releases.md). Güncellemeler sayfasındaki **Sürüm paketi** satırı durumunu gösterir.

*Panelde*

## Dört adım

```tour
Düğüm ekle
[Sunucu]* (1) [Giriş] (2) [Kontrol] (3) [Kurulum] (4)

SSH sunucu adresi {203.0.113.10} | SSH portu {22}
[Sunucuyu kontrol et]*
```

1. **Sunucu.** **SSH sunucu adresi** ve **SSH portunu** (genellikle 22) girin ve **Sunucuyu kontrol et** düğmesine basın. Panel sunucunun SSH ana bilgisayar anahtarını kendi sunucusundan okur. Henüz hiçbir kullanıcı adı ya da parola gönderilmez.
2. **Giriş.** “Sunucu anahtarını onayla” altında SHA-256 parmak izini ve anahtar türünü güvenilir bir kopyayla karşılaştırın: sağlayıcınızın konsolunun gösterdiği ya da o konsol üzerinden sunucuda çalıştırılan `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub` çıktısı. Kontrol edemediğiniz bir anahtarı onaylamayın. Onay kutusunu işaretleyin, sonra düğümü doldurun: **Ad**, **Adres** (istemcilerin bağlandığı herkese açık alan adı ya da IP), **Ülke**, **Bölge veya şehir** ve **Sağlayıcı**. **Giriş yöntemi** altında **Panel anahtarı** ya da **Parola** seçin ve **SSH kullanıcı adını** (varsayılan `root`) girin; parola için ayrıca **SSH parolasını**. Panel anahtarı herhangi bir düğümde girişi başardığında **Panel anahtarı** sizin için önceden seçilir. **Devam** sizden oturum açışınızı yeniden doğrulamanızı isteyebilir ([Güvenlik](../operations/security.md) sayfasındaki “Yeniden doğrulama (step-up)” bölümüne bakın), sonra giriş yapar, yalnızca onaylanan ana bilgisayar anahtarını kabul eder, ve kontrolleri çalıştırır. Son seçenek olan **Kendi anahtarım**, kendi özel anahtarınızı yalnızca bu kurulum için alır: aşağıdaki "Kendi anahtarınızla giriş" bölümüne bakın. Parolayla **Panel anahtarını da sunucuya ekle** siz işareti kaldırmadıkça işaretli kalır.
3. **Kontrol.** **Sistem**, **Mimari**, **Çekirdek**, **İşlemciler**, **Bellek**, **Boş disk alanı**, **systemd**, **nftables** ve **Panel bağlantısı** satırlarına göz atın. `nft` komutu olmayan bir sunucu (Debian 13 bulut görüntüleri onsuz gelir) **nftables** altında “Yok, kurulum ekler” gösterir. Parolayla giriyorsanız yeniden girin; panel anahtarıyla girilecek bir şey yok. “Mistgate ajanı kurulur ve bu düğüm oluşturulur” kutusunu işaretleyin ve **Kurulumu başlat** düğmesine basın. Bu noktaya kadar sunucu değişmemiştir.
4. **Kurulum.** İş panelde aşama aşama çalışır: SSH ile bağlanma, sunucuyu kontrol etme, nftables kurma (yalnızca sunucuda `nft` komutu yoksa), ana bilgisayarın güvenlik duvarını hazırlama, ajanı gönderme, düğümü kaydetme, ajanı başlatma, düğümün bağlanmasını bekleme. **Kapat; arka planda sürsün** pencereyi kapatır; iş sürer. Ajan bağlandığında pencere “Düğüm kuruldu ve bağlandı” der ve **Düğümü aç** sunar. İş başarısız olursa pencere nedenini söyler ve **Kurulumu yeniden dene** (yeniden parolayla ya da panel anahtarıyla olduğu gibi) ya da **Kurulum yöneticisini aç** sunar. Kendi anahtarınızla ya da parola ve bu işaretle iş, başka bir şeyi değiştirmeden önce panel anahtarını ekler; kendi anahtarınızla yeniden denemek için anahtarı tekrar vermeniz gerekir.

```mermaid
sequenceDiagram
  accTitle: SSH ile düğüm kurulumu
  accDescr: Siz sunucunun adresini verir ve ana bilgisayar anahtarını onaylarsınız; panel yalnızca o anahtarla giriş yapar, sunucuyu kontrol eder, portları açar, imzalı ajanı gönderir, tek kullanımlık bir token'la kaydeder, hizmeti kurar ve ajanın bağlanmasını bekler.
  participant Y as Siz
  participant P as Panel
  participant S as Sunucu de1
  %% stage: Sunucu
  Y->>P: sunucu adresi
  P->>S: SSH ana bilgisayar anahtarını oku
  P-->>Y: karşılaştırılacak parmak izi
  %% stage: Giriş
  Y->>P: onay, düğüm bilgileri, giriş
  %% stage: Kontrol
  P->>S: yalnızca o anahtarla giriş yap, kontrolleri çalıştır
  P-->>Y: sistem, bellek, panele bağlantı
  %% stage: Kurulum
  Y->>P: Kurulumu başlat
  P->>S: etkin güvenlik duvarında portları aç
  P->>S: imzalı ajanı gönder
  P->>S: tek kullanımlık token'la kaydet
  P->>S: systemd hizmetini kur
  S->>P: ajan bağlanır (karşılıklı TLS)
  P-->>Y: Düğüm kuruldu ve bağlandı
```

Yeni düğümde henüz profil yoktur: [İlk kullanıcılar](first-users.md) sayfasıyla devam edin.

*Giriş yöntemi*

## Panel anahtarıyla giriş

Panelin, ilk gerektiğinde oluşturulan, kendine ait tek bir SSH anahtar çifti vardır. Özel yarısı ana anahtarla şifrelenerek saklanır ve panelden asla çıkmaz, size bile; genel yarısı her düğüm için aynıdır. Sunucuda o varken panel parolasız giriş yapar, yalnızca anahtar kabul eden bir sunucuda da. **Giriş yöntemi** altındaki **Panel anahtarı** anahtarı **Anahtarı kopyala** düğmesi ve parmak iziyle gösterir ve **Sağlayıcıda nasıl eklenir** bölümünü açar.

### Yeni sunucu

En basit yol anahtarı sağlayıcı hesabınıza bir kez eklemektir:

1. Sağlayıcının kontrol panelinde SSH anahtarlarını açın ve SSH anahtarı ekle'yi seçin.
2. Ona örneğin `mistgate` adını verin, anahtarı yapıştırın ve her yeni sunucunun onu alabilmesi için “Save key to account” seçeneğini açık tutun.
3. Sunucuyu bu anahtarla oluşturun ya da çalışan bir sunucuyu onunla yeniden kurun.
4. Sihirbaza dönün ve **Panel anahtarı** ile devam edin: parola gerekmez.

### Zaten çalışan bir sunucu

Zaten çalışan bir sunucu anahtarı, SSH kullanıcı adı olarak çalıştırılan tek bir komutla alır (yönergenin altındaki **Komutu kopyala** onu anahtar doldurulmuş olarak verir):

```sh
mkdir -p ~/.ssh && chmod 700 ~/.ssh && echo 'ssh-ed25519 AAAA… mistgate-panel' >> ~/.ssh/authorized_keys && chmod 600 ~/.ssh/authorized_keys
```

### Diğer giriş yolları

#### Sihirbaz “Sunucu panel anahtarını kabul etmedi” yazıyor

Sunucu anahtarı reddederse sihirbaz “Sunucu panel anahtarını kabul etmedi” der ve yönergeyi açar: anahtar, girdiğiniz kullanıcı adının `~/.ssh/authorized_keys` dosyasında olmalıdır. Anahtarla kurulan bir düğümün parolası saklanmaz; sonra SSH erişim kartında bir parola belirleyebilirsiniz (aşağıdaki “Kayıtlı SSH erişimi” bölümüne bakın). Bir yapay zekâ ajanı kurulumu planladığında onay ekranı aynı seçimi sunar: **Panel anahtarı** ya da **Parola**.

#### Parolayla giriş

Parolalı bir kurulum da panel anahtarını sunucuya koyar, **Panel anahtarını da sunucuya ekle** işaretini kaldırmadığınız sürece: panel anahtarı ekler, denemek için onunla girer ve bundan sonra anahtarla girer, parola yedek olarak kalır. Sunucu anahtarı kabul etmezse kurulum parolayla sürer ve kurulum yöneticisi nedenini yazar. Bir yapay zekâ ajanının parolayla planladığı kurulum anahtarı her zaman ekler ve onay ekranı bunu söyler.

#### Kendi anahtarınızla giriş

**Giriş yöntemi** altındaki son seçenek **Kendi anahtarım**, sunucuya zaten giren bir özel anahtarı alır, örneğin `~/.ssh/id_ed25519` dosyanızı: dosyayı alana bırakın ya da anahtarı yapıştırın. Sihirbaz anahtarı asla geri göstermez, yalnızca "Anahtar eklendi" der. Anahtarın parolası varsa, panel anahtarı okuduktan sonra sihirbaz onu sorar.

Anahtar yalnızca bu kurulum için kullanılır ve asla saklanmaz: iş çalışırken onu şifreli tutar ve bitince siler. Sunucuda başka bir şeyi değiştirmeden önce panel kendi anahtarını ekler ve onunla girer; bundan sonra düğümün kayıtlı erişimi panel anahtarıdır. Yeniden denemek için anahtarınızı tekrar vermeniz gerekir.

> **Uyarı:** panel anahtarını sağlayıcınızda eklemek daha güvenlidir. Kişisel anahtarınız çoğu zaman birçok sunucuyu açar ve bu yolla tarayıcıdan ve panelden geçer.

*Kaputun altında*

## Panel sunucuda neler yapar

Her şey yalnızca onaylanan ana bilgisayar anahtarını kabul eden tek bir SSH bağlantısı üzerinden çalışır. Root dışındaki bir kullanıcı adında her komut `sudo -n` ile çalıştırılır.

1. **Kontroller.** İşletim sistemini, mimariyi, çekirdeği, işlemcileri, belleği, `/root` içindeki boş diski ve systemd'nin olup olmadığını, sunucuda zaten bir Mistgate düğüm kimliği bulunup bulunmadığını ve sunucunun panelin ajan adresine bir TCP bağlantısı açıp açamadığını (5 saniyelik bir test) okur.
2. **nftables.** Sunucuda `nft` komutu yoksa panel `nftables` paketini `apt-get` ile kurar; sihirbazın adını verdiği ayrı bir adımdır: başka bir paket yöneticisi için en çok 5 dakika bekler (taze bir görüntünün ilk dakikalarında cloud-init ve unattended-upgrades çalışır), ilk deneme başarısız olursa paket listelerini yeniler ve başka hiçbir şey kurmaz. Paket kurulamazsa iş, ajan gönderilmeden önce kendi iletisiyle burada durur. `nft` bulunan bir sunucuya bu adımda dokunulmaz.
3. **Ana bilgisayar güvenlik duvarı.** Yalnızca zaten etkin olan bir güvenlik duvarına dokunulur; etkin olmayan etkin olmayan kalır. UFW'ye SSH portu, sonra `mistgate-node-provision-v1` yorumuyla 80/tcp, 443/tcp ve 443/udp eklenir; aynı kuralı zaten bulunan bir port hariç. firewalld'ye SSH portu, 80/tcp, 443/tcp ve 443/udp her etkin bölgede, hem çalışma anında hem kalıcı olarak eklenir; yalnızca çalışma anında olan kuralları düşürecek bir yeniden yükleme yapılmaz.
4. **Ajan.** Sunucunun mimarisine uygun ajanı güvenilir paketten `/root/mistgate-node` konumuna akıtır, boyutunu ve SHA-256 değerini kontrol eder ve çalıştırılabilir yapar.
5. **Kayıt.** Bir saat geçerli, tek kullanımlık bir token'la `mistgate-node enroll` çalıştırır. Token komut satırında değil, standart girdide (`--token-stdin`) verilir. `--resume-key` bekleyen anahtarı diskte tutar; bu yüzden yarıda kalan bir kayıt aynı anahtarla yeniden denenebilir.
6. **Hizmet.** Sertleştirilmiş systemd birimini yazan ve ajanı başlatan `mistgate-node install` komutunu çalıştırır; elle kurulumdakiyle tamamen aynıdır: bkz. [Düğüm ekleme](add-node.md) sayfasındaki “Sunucuda neler olur”.
7. **Bağlantı.** Ajanın bağlanması için en çok 2 dakika bekler, sonra SSH erişimini (şifreli olarak) kaydeder ve işi bitirir.

Bundan sonra ajan UFW'yi kendi profilleriyle uyumlu tutar: etkin bir UDP inbound'unu uyguladıktan sonra o tam portu ve kabul edilmiş bir Hysteria2 port atlama aralığını etkin bir UFW'ye kendi etiketli kuralları olarak ekler. Aynı port için eklemediği bir kuralı asla değiştirmez ya da kaldırmaz. UFW ajanın sanal alanı dışında, geçici bir systemd birimi olarak çalışır. firewalld yalnızca kontrol edilir: ajan varsayılan bölgede eksik portları söyler ve onları siz eklersiniz. Ana bilgisayar güvenlik duvarı uyumlu hale getirilemezse düğüm tek bir `host_firewall_sync_failed` uyarı olayı gösterir ve dinleyici çalışmaya devam eder. Düğümü kullanımdan kaldırmak etiketli kuralları, kurulumun 80/443 kuralları dahil, kaldırır; SSH kuralı asla kaldırılmaz.

*Kurulum yöneticisi*

## Kurulum işleri

Her kurulum, panelin sakladığı bir iştir. `<admin URL>nodes/install` adresindeki kurulum yöneticisi son 100 işi durumlarıyla (sırada, kuruluyor, durduruluyor, iptal edildi, düğüm bağlandı, başarısız) ve kayıtlı sunucu erişimini listeler. Bir işin sayfası adımlarını gösterir, her 4 saniyede bir yenilenir ve sunucudan gelen çıktıyı asla göstermez. Yalnızca sahip onu açar.

Kurulum yöneticisi İngilizce, Rusça ya da Basitleştirilmiş Çince konuşur: sihirbazdan açıldığında yönetim panelinin dili (`?lang=` geçirir; Farsça ya da Türkçe bir yönetici İngilizce alır), aksi halde tarayıcının ilk dili Çince ya da Rusçaysa o, yoksa İngilizce.

- **İptal.** Sıradaki bir iş hemen durur ve geçici SSH verileri silinir. Çalışan bir işten durması istenir; sunucuda zaten çalışan bir komut onu değiştirmiş olabilir, bu yüzden yeniden denemeden önce sunucuyu kontrol edin.
- **Yeniden deneme.** Başarısız ya da iptal edilmiş bir iş, SSH kullanıcı adı ve parolayla ya da panel anahtarıyla yeniden çalışabilir. Kontroller sunucuda bu düğümün kimliğinin zaten bulunup bulunmadığına bakar ve iş oradan devam eder; başka bir düğümün kimliğini taşıyan sunucu reddedilir. Düğümü kullanımdan kaldırılmış bir iş yeniden denenemez: yeni bir kurulum başlatın.
- **Adlar.** Düğüm canlı olduğu ya da onun için bir kurulum etkin olduğu sürece düğüm adı ayrılmış kalır. Bir düğümü kullanımdan kaldırmak geçmişini korur ve adı serbest bırakır.
- **Parola.** Bir iş çalışırken SSH parolası panelin ana anahtarıyla şifrelenerek saklanır ve o işe bağlanır. İş bittiğinde silinir; başarıda düğümün kayıtlı erişimi olur. Panel anahtarıyla çalışan bir iş hiçbir gizli bilgi saklamaz, yalnızca kullanıcı adını. Kendi özel anahtarınız da aynı şekilde, parolası olmadan saklanır ve iş bitince silinir.

*Kurulumdan sonra*

## Kayıtlı SSH erişimi

Başarılı bir kurulumdan sonra panel SSH kullanıcı adını ve parolayı (anahtarla kurulan bir düğümde parola yok), sabitlenmiş ana bilgisayar anahtarı ve panel anahtarının giriş yapıp yapmadığı bilgisiyle birlikte, ana anahtarla şifreleyerek saklar. Hiçbir API okuması, MCP aracı ya da günlük parolayı asla döndürmez. Panel önce anahtarıyla giriş yapar; kayıtlı parolayı ise yalnızca o parola SSH üzerinden son çalıştığında kullanır.

### “Sunucu → SSH erişimi” kartı

#### Görmek

Düğümün **Sunucu → SSH erişimi** kartı SSH sunucusunu, kullanıcı adını ve sabitlenmiş ana bilgisayar anahtarını, başlığında ise panelin içeri nasıl girdiğini gösterir: **Panel anahtarı** ya da **Yalnızca parola**. **Parolayı göster** oturum açışınızı yeniden doğrulamanızı ister ve denetim günlüğüne yazılır.

#### Değiştirmek

Aynı kartta **Parolayı değiştir**, **Oluştur** (panel 26 karakterlik bir parola üretir) ya da **Kendim yazayım** (en az 12 karakter) seçeneklerini sunar ve oturum açışınızı yeniden doğrulamanızı ister. Değişiklik bir dakikayı bulabilir, kart bu sırada ilerlemeyi gösterir; sayfayı kapatmayın. Ardından kart yeni parolayı kopyalama düğmesiyle 60 saniye boyunca ya da sekmeden ayrılana kadar gösterir: hemen kaydedin. Kurulum yöneticisindeki sunucu erişim tablosu da yazılan bir parolayı alır; MCP üzerinden `node_server_password_rotate`, panelin bir tane üretmesini sağlar ve ajan onu asla görmez. Her durumda panel yeni parolayı önce bekleyen olarak saklar, sunucuda `chpasswd` ile değiştirir, onunla yeniden giriş yapar ve ancak ondan sonra kayıtlı olanın yerine koyar: bundan sonra kart **Doğrulandı** gösterir. Kullanımdan kaldırılmış bir düğümde **Parolayı değiştir** yoktur.

#### Kayıtlı parola yok

Anahtarla kurulan bir düğümde parola yoktur: parola bloğu **Kaydedilmedi** yazar ve değiştirme gibi çalışan, panel anahtarı üzerinden yürüyen **Parola belirle** seçeneğini sunar. Anahtar üzerinden değişiklik, SSH ile parolayla girişi reddeden bir sunucuda bile başarılı olur; kart o zaman “Sunucuda SSH ile parolayla giriş kapalı — parola sağlayıcı konsolu ve sudo içindir” notunu düşer.

#### Yarıda kalan bir değişiklik

Sunucu yeni parolayı doğrulayamadıysa kart **Değişiklik doğrulanmadı** gösterir ve sonraki gösterme ya da değiştirme önce ikisini de dener. Hangisinin çalıştığını söylemek için sunucuya ulaşılamıyorsa **Parolayı göster** “Mevcut parola (doğrulanmadı)” ve “Yarıda kalan değişiklikteki yeni parola (doğrulanmadı)” gösterir: önce mevcut olanı deneyin. Yeni bir değişiklik sunucu yanıt verene kadar bekler. Sunucu ikisini de reddederse parolayı sağlayıcınızın konsolundan sıfırlayın.

#### Panelin ürettiği bir parola

Yalnızca panel bilir ve kart bunu söyler. Düğümü kullanımdan kaldırmadan önce onu gösterin ve bir kopyasını saklayın.

#### Kullanımdan kaldırılmış bir düğüm

SSH erişim kartı kalır: panel artık o sunucuyu değiştirmez, ama parolayı yine gösterebilirsiniz. İki kez sorulan ve yeni bir oturum doğrulamasıyla yapılan **Kayıtlı erişimi unut** onu kalıcı olarak siler. Yalnızca kullanımdan kaldırılmış bir düğümün erişimi unutulabilir. Panel anahtarı o sunucuda `~/.ssh/authorized_keys` içinde kalır: panel artık içeri girmeyecekse onu oradan silin.

### Sunucudaki SSH anahtarları

#### Anahtarlar bloğu ne gösterir

Canlı bir düğümün SSH erişimi kartındaki **Anahtarlar** bölümü, SSH girişinin `~/.ssh/authorized_keys` dosyasını listeler; kart açılınca SSH üzerinden okunur (**Anahtarları yeniden oku** bir kez daha okur). Her anahtar türünü (ED25519, RSA 3072, ECDSA 256, ED25519-SK), açıklamasını ve SHA-256 parmak izini, ayrıca işaretleri gösterir: **Panel anahtarı**, **Kısıtlı** (satırda `from=` veya `command=` gibi seçenekler var) ve aynı anahtarı kaç satırın taşıdığı. Yorumlar ve boş satırlar yalnızca sayılır. `sshd_config` içindeki standart dışı bir `AuthorizedKeysFile` okunmaz, bu yüzden orada liste eksik olabilir.

#### Anahtar bağlama ve kaldırma

- **Anahtar bağla** tek bir açık anahtar satırı alır, örneğin `~/.ssh/id_ed25519.pub` içeriğini; RSA anahtarları en az 2048 bit olmalıdır. Oraya yapıştırılan bir özel anahtar tarayıcıda reddedilir ve asla gönderilmez. Dosyada seçeneklerle zaten bulunan bir anahtar olduğu gibi bırakılır.
- **Kaldır** önce sorar. Bu sizin tek anahtarınızsa ve sunucuda parolayla giriş kapalıysa, sonra yalnızca panelden veya sağlayıcının konsolundan girebilirsiniz.

#### Panel anahtarı

Kaldırılırsa panel kayıtlı parolayla girer ve önce onu dener; kayıtlı parola yoksa kaldırılamaz. Anahtar dosyadan gitmişse bölüm "Panel anahtarı sunucuda yok" yazar ve **Geri getir** sunar; dosyada olduğu hâlde panel parolayla giriyorsa "Panel kullanmıyor" yazar ve **Kullan** sunar.

#### Yalnızca parolalı bir düğüm

Yalnızca parolalı bir düğüm kartın başlığının altında **Panel anahtarını kur** sunar: panel anahtarını ekler, denemek için onunla girer ve parolayı yedek olarak tutar.

**Düğümler** sayfasında, canlı düğümlerde panel anahtarı olmadığı sürece sahip "N düğüm yalnızca parolayla giriyor" görür. Oradaki **Panel anahtarını kur** bu düğümleri seçer ve toplu işlem çubuğunda **Panel anahtarı** işlemini çalıştırır: girişinizi onaylamanızı ister, sonra anahtarı düğümlere tek tek ekler ve her biri için kurulup kurulmadığını ya da nedenini gösterir. Yalnızca siz tıklayınca çalışır; **Gizle** öneriyi, başka bir düğüm yalnızca parolayla girmeye başlayana kadar kaldırır. Aynı çubuk birkaç düğümün SSH parolasını aynı anda değiştirir (her düğüm kendi üretilmiş parolasını alır, parola yalnızca o düğümün kartında gösterilir) ve onlara anahtarlarınızdan birini bağlar ya da kaldırır: bkz. [Toplu işlemler](../guide/nodes/list.md#bulk-actions).

#### Komutla kurulmuş bir düğüme SSH erişimi bağlamak

Elle komutla kurulmuş bir düğümün kayıtlı SSH erişimi yoktur: **Sunucu → SSH erişimi** kartı "Panel bu sunucu için SSH erişimi tutmuyor" yazar ve **SSH erişimini bağla** sunar. Pencere SSH adresini (düğümün adresi doldurulmuş) ve portu alır, onay için ana bilgisayar anahtarını gösterir ve girişi kurulum sihirbazı gibi sorar: **Panel anahtarı**, **Panel anahtarını da sunucuya ekle** ile **Parola** ya da **Kendi anahtarım**. Panel bir kez girer, sunucunun bu düğümün kimliğini taşıdığını denetler ve erişimi kaydeder; başka bir düğüme ait sunucu reddedilir. Parola girdiği hâlde panel anahtarı eklenemezse erişim parolayla kaydedilir ve kart nedenini yazar.

### Panel anahtarını değiştirme

Panelin bütün düğümler için tek bir SSH anahtarı vardır ve her yerde onun yerine yenisini koyabilir. Bunun için henüz düğme yok: [yapay zekâ ajanınızdan](ai-agents.md) `panel_ssh_key_rotate` çağırmasını isteyin ve planı yönetim panelinde onaylayın.

Panel düğüm düğüm ilerler:

1. Eski anahtarla girer ve yenisini `~/.ssh/authorized_keys` içinde onun yanına ekler; satırda `from=` gibi kısıtlamalar varsa yeni anahtar da aynılarını alır.
2. Bir kez daha, yalnızca yeni anahtarla girer.
3. Eski anahtarı ancak bundan sonra kaldırır ve sunucunun onu artık kabul etmediğini denetler.

- **Diğer satırlar olduğu gibi kalır**, tek bayt bile değişmez.
- **Yanıt vermeyen düğüm eski anahtarı korur.** Panel kendiliğinden yeniden dener: önce 10 dakika sonra, ardından en az saatte bir. Son düğüm bitene kadar panel iki anahtarı da saklar.
- **Yeni düğümler baştan yeni anahtarı alır** ve sihirbazdaki **Anahtarı kopyala** da yenisini verir. Barındırıcınız panel anahtarını yeni sunuculara ekliyorsa orada da, ayrıca anahtarı kendiniz koyduğunuz ve kurulumu bitmemiş bir sunucuda da değiştirin.
- **Panel başladıktan veya güncellendikten sonra** değişim iki dakika sonra devam eder.
- **Kullanımdan kaldırılan düğümlere dokunulmaz.** Eski anahtar, siz kaldırana kadar onlarda kalır.
- **Değişim sürerken** panel anahtarı hâlâ bekleyen bir düğüme eklenemez veya ondan kaldırılamaz ve ikinci bir değişim başlamaz. Bir kurulum işi sürerken değişim başlamaz.

Bütün düğümler bitince panel eski anahtarı kendisi siler. Bir düğüm artık yoksa `panel_ssh_key_rotate_finish` çağrılmasını isteyin: panel onu beklemeden eski anahtarı siler ve o düğüme bir daha anahtarla giremez. Girişi geri almak için yeni anahtarı barındırıcının konsolundan ekleyin.

Değişimden hemen sonra yeni bir yedek alın: öncekinde eski anahtar vardır. Değişim sürerken panelin önceki sürümünü geri koyarsanız o sürüm yalnızca yeni anahtarı bilir: yeni sürüm yeniden çalışana kadar bekleyen düğümlere yalnızca kayıtlı parolayla girilebilir.

*Cloudflare Workers üzerindeki panel*

## Cloudflare sürümünde

Uç sürüm (Cloudflare Workers üzerindeki panel) de düğümleri SSH ile kurar. Sihirbaz, adımlar, kurulum yöneticisi ve kayıtlı erişim aynıdır; kurulumlar, `mistgate edge deploy` komutunun panelle birlikte yayımladığı ikinci bir Worker betiğinde, `mistgate-edge-provision` içinde çalışır ([Cloudflare sürümünü kurma](install-edge.md) sayfasına bakın). Farklı olanlar:

- **Panel Cloudflare'in ağından bağlanır**, bildiğiniz bir sunucudan ya da bilgisayarınızdan değil. Kurulum süresince yeni sunucuda SSH, portunda internetten gelen TCP'yi kabul etmelidir; hem sağlayıcının güvenlik duvarında ya da güvenlik grubunda hem de ana bilgisayar güvenlik duvarında. Yalnızca kendi IP'nize ya da sabit bir panel adresine izin veren bir kural kontrolün zaman aşımına uğramasına yol açar: Cloudflare bir Worker'ın hangi adreslerden bağlandığını yayımlamaz. Kayıtlı parolayı sonra değiştirmeniz veya göstermeniz de SSH üzerinden olur; bunun için de yeniden açın.
- **Ajan GitHub'daki imzalı sürümden gelir**; panelin sürümüyle eşleşen sürüm. Düğüm panelin herkese açık adresi üzerinden kayıt olur. Sürüm olmayan bir panel derlemesinin güvenilir ajanı yoktur ve sihirbaz bunu söyler.
- **“Reddedildi ya da ulaşılamıyor”** (sihirbaz “Panelin ağı bu adresle bağlantıyı reddetti ya da sunucuya oradan ulaşılamıyor” der), Cloudflare ağının paneli o adrese bağlamadığı anlamına gelir. Bir Worker'dan platformun reddi ile kapalı bir port aynı görünür; bu yüzden panel hangisi olduğunu söyleyemez. Şunlara bakın: Cloudflare'e ait bir adres ya da Cloudflare'in proxy'sinin arkasındaki bir ad (DNS listesinde turuncu bulut), ki orada sunucunun kendi adresine ya da yalnızca DNS olan bir ada ihtiyacınız vardır; özel bir ağ ya da yalnızca bir VPN veya bastion üzerinden ulaşılan bir sunucu; yanlış bir port ya da üzerinde SSH hizmetinin olmaması.
- **Panel anahtarı** bu sürümde değiştirilemez: yapay zekâ ajanı araçları bu sürümde yoktur.

Panel sunucuya bu yolla ulaşamadığında düğümü elle kurulum komutuyla kurun: sihirbaz bu hatanın yanında **Komutla elle kur** seçeneğini sunar ve [Düğüm ekleme](add-node.md) sayfası onu anlatır. Cloudflare'in art arda üç kez yarıda kestiği bir kurulum başarısız olarak durur; yeniden deneyin ya da elle komutu kullanın.

*Sihirbaz nedeni yazdı*

## Başarısız olduğunda

Sihirbazın yazdığı ifadeyi bulun.

### Bağlantı

#### Panel bu SSH adresine ve portuna zamanında ulaşamadı

SSH'ın o portta çalıştığını kontrol edin ve sağlayıcının güvenlik duvarında panel sunucusunun çıkış adresinden gelen TCP'ye izin verin. Ana bilgisayarın güvenlik duvarı SSH'ı engelliyorsa sağlayıcının konsolundan açın.

#### Panelin ağı bu adresle bağlantıyı reddetti ya da sunucuya oradan ulaşılamıyor

Yalnızca uç sürüm: yukarıdaki “Cloudflare sürümünde” bölümüne bakın. Sunucunun kendi herkese açık adresini ya da [elle kurulumu](add-node.md) kullanın.

#### Panel bu SSH adresinden ve portundan zamanında yanıt alamadı ve metin Cloudflare'in ağını anıyor

Uç sürüm: kurulum süresince SSH portuna internetten gelen TCP'ye izin verin, yalnızca kendi IP'nize değil; ya da [elle kurulumu](add-node.md) kullanın.

#### Panel bu adresten bir SSH anahtarı okuyamadı

Ana bilgisayarı, portu ve SSH hizmetini kontrol edin.

#### SSH ile ulaşılabilen, herkese açık bir sunucu adresi gir

Adres özel, loopback ya da link-local, ya da çözümlenmiyor. Sunucunun herkese açık adresini kullanın.

#### SSH host anahtarı onaydan sonra değişti

Sunucu şimdi başka bir ana bilgisayar anahtarı gösteriyor: yeniden başlamadan önce nedenini öğrenin.

### Giriş

#### Sunucu bu SSH kullanıcı adını ya da parolayı reddetti

İkisini de kontrol edin. Sunucu yalnızca anahtar kabul ediyorsa **Panel anahtarı**'nı seçin.

#### Sunucu panel anahtarını kabul etmedi

Anahtarı SSH kullanıcı adının `~/.ssh/authorized_keys` dosyasına koyun (sağlayıcının SSH anahtarları ya da **Sağlayıcıda nasıl eklenir** altındaki komut), sonra yeniden **Devam**'a basın.

#### Sunucu parolayla girişi kabul etmiyor, yalnızca anahtarı kabul ediyor

**Panel anahtarı**'nı seçin ve panelin anahtarını sunucuya ekleyin.

#### SSH hesabının root erişimi ya da parolasız sudo yetkisi olmalı

root olarak girin ya da hesaba `sudo -n` izni verin.

### Sunucu ve panel

#### Ubuntu 22.04 ve üstünü ya da Debian 12 ve üstünü kullan / Sunucu amd64 ya da arm64 olmalı

Sunucu desteklenmiyor; yalnızca ajanın orada çalıştığını biliyorsanız [elle kurulumu](add-node.md) kullanın.

#### Panelin herkese açık adresi ayarlanmamış, bu yüzden düğüm geri bağlanamaz

`--public-url` ya da `--agent-addr` ayarlayın.

#### Sunucu panelin ajan adresine TCP bağlantısı açamadı

Panelin önündeki güvenlik duvarında ya da güvenlik grubunda ajan portuna izin verin, ajan adresinin DNS'ini ve sunucudan çıkan TCP'yi kontrol edin, sonra yeniden deneyin.

#### Sunucuda systemd yok

systemd'li Ubuntu 22.04+ ya da Debian 12+ kullanın.

#### Sunucunun belleği ya da işlemcisi yetersiz

Ajan en az 256 MB RAM ister.

#### Sunucuda ajan için yeterli boş disk alanı yok

Ajanın boyutu artı 64 MB gerekir. Biraz yer açın, sonra yeniden deneyin.

#### Sunucuda zaten başka bir ya da bozuk bir Mistgate düğüm kimliği var

`/var/lib/mistgate-node` dizinini sunucudan yalnızca o düğüm artık yoksa silin, sonra yeniden deneyin.

#### Panelin bu sunucunun mimarisi için güvenilir bir ajanı yok

Güncellemeler sayfasında **Sürüm paketi** bölümüne bakın, sonra yeniden deneyin.

#### Bu düğüm adı zaten kullanımda

Başka bir ad seçin ya da önce eski düğümü kullanımdan kaldırın.

### Kurulum sırasında

#### Sunucuda nft komutu yok ve panel nftables paketini kuramadı

Debian 13 bulut görüntüleri `nft` olmadan gelir. Root olarak elle kurun (`apt-get install -y nftables`), sonra **Kurulumu yeniden dene**. O olmadan ajanın SSH koruması, port atlama ve WARP çalışmaz.

#### Panel bağlandı ama sunucudaki etkin UFW/firewalld kurallarını hazırlayamadı

Hesabın root ya da `sudo -n` erişimini ve ana bilgisayar güvenlik duvarını kontrol edin, sonra yeniden deneyin.

#### SSH, sunucuda değişiklik yapıldıktan sonra kesildi

Bazı kurulum komutları çalışmış olabilir. Sunucuya bakın, sonra yeniden deneyin.

#### Ajan kuruldu ama panele bağlanmadı

Sunucuda: `journalctl -u mistgate-node -n 50 --no-pager`. Genellikle düğüm panelin ajan adresine ulaşamıyordur.

#### Mistgate systemd hizmetini kuramadı ya da başlatamadı

Sunucunun günlüğüne bakın, sonra yeniden deneyin.

#### Kurulum durdu. Ayrıntılar için kurulum yöneticisini aç

Sihirbazın sözcük bulamadığı bir neden; yönetici işin tam kodunu gösterir.

Sırada ne var:

- [İlk kullanıcılar](first-users.md): Düğümde bir profil, bir kullanıcı ve abonelik bağlantısı
- [Düğüm ekleme](add-node.md): Panel SSH ile bağlanamadığında komutla elle kurulum
- [Yapay zekâ ajanı kılavuzu](ai-agents.md): Aynı kurulumu bir ajan MCP üzerinden başlatır, siz yönetim panelinde onaylarsınız
