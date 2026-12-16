package subs

// The text of the user page's "Questions and answers" in the five languages of the page (see page_faq.go for the format and the
// conditions). The Russian text is the owner's approved draft (notes/sub-faq-draft.md); the other four are translations of it.

func onlyAWG(c faqCond) bool        { return c.AWG }
func relayOrWARP(c faqCond) bool    { return c.Relay || c.WARP }
func awgOrDNSChoice(c faqCond) bool { return c.AWG || c.DNS }

var faqGroups = []faqGroup{
	{id: "connect", title: faqLang{"en": "Connecting", "ru": "Подключение", "zh": "连接", "fa": "اتصال", "tr": "Bağlanma"}, items: []faqEntry{
		{id: "add_device",
			q: faqLang{
				"en": "How do I connect another device?", "ru": "Как подключить ещё одно устройство", "zh": "如何连接另一台设备？",
				"fa": "چطور یک دستگاه دیگر وصل کنم؟", "tr": "Başka bir cihazı nasıl bağlarım?"},
			a: faqLang{
				"en": "Tap “Add a device” and pick what kind of device it is. The page suggests an app and gives you a link or a QR code. Scan it with the phone camera or open the link on the device itself.\nHow many devices you can connect is shown in “My devices”.",
				"ru": "Нажмите «Добавить устройство» и выберите, что это за устройство. Страница предложит приложение и даст ссылку или QR-код. Отсканируйте его камерой телефона или откройте ссылку на самом устройстве.\nСколько устройств можно подключить, видно в разделе «Мои устройства».",
				"zh": "点击“添加设备”并选择设备类型。页面会推荐应用，并给出链接或二维码。用手机相机扫描二维码，或在该设备上直接打开链接。\n可连接的设备数量可在“我的设备”中查看。",
				"fa": "روی «افزودن دستگاه» بزنید و نوع دستگاه را انتخاب کنید. صفحه یک برنامه پیشنهاد می‌دهد و یک پیوند یا کد QR می‌دهد. آن را با دوربین گوشی اسکن کنید یا پیوند را روی خود دستگاه باز کنید.\nتعداد دستگاه‌های قابل اتصال در بخش «دستگاه‌های من» دیده می‌شود.",
				"tr": "“Cihaz ekle”ye dokunun ve cihazın türünü seçin. Sayfa bir uygulama önerir ve size bir bağlantı ya da QR kodu verir. Telefon kamerasıyla tarayın veya bağlantıyı cihazın kendisinde açın.\nKaç cihaz bağlayabileceğiniz “Cihazlarım” bölümünde görünür."}},
		{id: "which_app",
			q: faqLang{
				"en": "Which app should I choose?", "ru": "Какое приложение выбрать", "zh": "该选哪个应用？",
				"fa": "کدام برنامه را انتخاب کنم؟", "tr": "Hangi uygulamayı seçmeliyim?"},
			a: faqLang{
				"en": "Take the one the page suggests first for your device: it is checked to work with all the servers. If you already have another one, or it does not open in your app store, any other app on the list will do. The link is the same for all of them.",
				"ru": "Берите то, которое страница предлагает первым для вашего устройства: с ним проверено, что все серверы работают. Если оно у вас уже стоит или не открывается в вашем магазине приложений, подойдёт любое другое из списка. Ссылка одна и та же для всех.",
				"zh": "选页面为您的设备首先推荐的那个：已确认所有服务器都能正常使用。如果您已经装了别的应用，或应用商店里打不开它，列表中的其他应用也可以。所有应用使用同一个链接。",
				"fa": "همان را انتخاب کنید که صفحه برای دستگاه شما اول پیشنهاد می‌دهد: با آن بررسی شده که همه‌ی سرورها کار می‌کنند. اگر برنامه‌ی دیگری دارید یا این یکی در فروشگاه شما باز نمی‌شود، هر برنامه‌ی دیگری از فهرست مناسب است. پیوند برای همه یکی است.",
				"tr": "Sayfanın cihazınız için ilk önerdiğini seçin: tüm sunucularla çalıştığı denenmiştir. Başka bir uygulamanız varsa veya bu, uygulama mağazanızda açılmıyorsa listedeki herhangi biri olur. Bağlantı hepsi için aynıdır."}},
		{id: "app_vs_key", show: onlyAWG,
			q: faqLang{
				"en": "How is connecting with an app different from a key?", "ru": "Чем подключение через приложение отличается от ключа", "zh": "通过应用连接与使用密钥有什么区别？",
				"fa": "اتصال با برنامه چه فرقی با کلید دارد؟", "tr": "Uygulamayla bağlanmak anahtardan nasıl farklıdır?"},
			a: faqLang{
				"en": "The app gets the subscription link and updates the list of servers by itself. New countries and changed settings reach you without you doing anything.\nAn AmneziaVPN key is a ready file for one device. It does not update itself: if the servers change, the page shows “new key needed”, and you have to get it again.\nIf you are not sure what to choose, choose the app.",
				"ru": "Приложение получает ссылку подписки и само обновляет список серверов. Новые страны и смена настроек приходят без вашего участия.\nКлюч AmneziaVPN — это готовый файл для одного устройства. Он не обновляется сам: если серверы поменялись, страница покажет «нужен новый ключ», и его надо получить заново.\nЕсли не знаете, что выбрать, выбирайте приложение.",
				"zh": "应用会获取订阅链接并自动更新服务器列表，新的国家和设置变化无需您操作即可生效。\nAmneziaVPN 密钥是供单台设备使用的现成文件，不会自动更新：服务器变化后，页面会显示“需要新密钥”，需要重新获取。\n不确定选哪个时，请选择应用。",
				"fa": "برنامه پیوند اشتراک را می‌گیرد و فهرست سرورها را خودش به‌روز می‌کند. کشورهای جدید و تغییر تنظیمات بدون دخالت شما می‌رسند.\nکلید AmneziaVPN یک فایل آماده برای یک دستگاه است. خودش به‌روز نمی‌شود: اگر سرورها عوض شوند، صفحه «کلید جدید لازم است» را نشان می‌دهد و باید دوباره آن را بگیرید.\nاگر نمی‌دانید چه انتخاب کنید، برنامه را انتخاب کنید.",
				"tr": "Uygulama abonelik bağlantısını alır ve sunucu listesini kendisi günceller. Yeni ülkeler ve değişen ayarlar siz bir şey yapmadan gelir.\nAmneziaVPN anahtarı tek bir cihaz için hazır bir dosyadır. Kendiliğinden güncellenmez: sunucular değişirse sayfa “yeni anahtar gerekli” der ve anahtarı yeniden almanız gerekir.\nNe seçeceğinizi bilmiyorsanız uygulamayı seçin."}},
		{id: "open_on_phone",
			q: faqLang{
				"en": "How do I open this page on my phone?", "ru": "Как открыть эту страницу на телефоне", "zh": "如何在手机上打开此页面？",
				"fa": "چطور این صفحه را روی گوشی باز کنم؟", "tr": "Bu sayfayı telefonumda nasıl açarım?"},
			a: faqLang{
				"en": "{qr}Tap the QR code at the top of the page and scan it with the phone camera. You can also simply send the link to yourself.\n{noqr}Send the link of this page to yourself.\nThis is your personal link: do not publish it or send it to group chats.",
				"ru": "{qr}Нажмите на QR-код в шапке страницы и отсканируйте его камерой телефона. Можно и просто переслать себе ссылку.\n{noqr}Перешлите себе ссылку на эту страницу.\nЭто ваша личная ссылка: не публикуйте её и не отправляйте в общие чаты.",
				"zh": "{qr}点击页面顶部的二维码，用手机相机扫描即可。也可以直接把链接发给自己。\n{noqr}把本页面的链接发给自己即可。\n这是您的个人链接：请勿公开，也不要发到群聊。",
				"fa": "{qr}روی کد QR بالای صفحه بزنید و با دوربین گوشی اسکن کنید. می‌توانید پیوند را هم برای خودتان بفرستید.\n{noqr}پیوند این صفحه را برای خودتان بفرستید.\nاین پیوند شخصی شماست: آن را منتشر نکنید و در گروه‌ها نفرستید.",
				"tr": "{qr}Sayfanın üstündeki QR koduna dokunun ve telefon kamerasıyla tarayın. Bağlantıyı kendinize göndermeniz de yeterli.\n{noqr}Bu sayfanın bağlantısını kendinize gönderin.\nBu sizin kişisel bağlantınızdır: yayımlamayın, grup sohbetlerine göndermeyin."}},
	}},
	{id: "servers", title: faqLang{"en": "Servers", "ru": "Серверы", "zh": "服务器", "fa": "سرورها", "tr": "Sunucular"}, items: []faqEntry{
		{id: "labels", show: relayOrWARP,
			q: faqLang{
				"en": "What do the “via”, WARP and “direct” marks mean?", "ru": "Что значат метки «через», WARP и «напрямую»", "zh": "“经由”、WARP 和“直连”标签是什么意思？",
				"fa": "برچسب‌های «از طریق»، WARP و «مستقیم» یعنی چه؟", "tr": "“Üzerinden”, WARP ve “doğrudan” etiketleri ne demek?"},
			a: faqLang{
				"en": "- direct: you connect to the server in that country with no go-between. Usually the fastest way.\n{relay}- via (a country code follows, for example “via DE”): the same server, but the connection goes through a go-between server in another country. Useful when a direct connection does not work, for example on a mobile network.\n{warp}- WARP: sites see the address of Cloudflare, not the address of the server. Services that refuse the addresses of hosting companies open this way.",
				"ru": "- напрямую — вы подключаетесь к серверу в этой стране без посредников. Обычно это самый быстрый вариант.\n{relay}- через (дальше код страны, например «через DE») — тот же сервер, но подключение идёт через промежуточный сервер в другой стране. Пригодится, когда напрямую не подключается, например в мобильной сети.\n{warp}- WARP — сайты видят не адрес сервера, а адрес Cloudflare. Так открываются сервисы, которые не пускают адреса хостингов.",
				"zh": "- 直连：不经任何中转，直接连接该国家的服务器，通常最快。\n{relay}- 经由（后面是国家代码，例如“经由 DE”）：同一台服务器，但连接会经过另一个国家的中转服务器。直连不通时有用，例如在移动网络下。\n{warp}- WARP：网站看到的是 Cloudflare 的地址，而不是服务器的地址，因此能打开拒绝机房地址的服务。",
				"fa": "- مستقیم: بدون واسطه به سرور همان کشور وصل می‌شوید. معمولاً سریع‌ترین حالت است.\n{relay}- از طریق (بعد از آن کد کشور می‌آید، مثلاً «از طریق DE»): همان سرور، اما اتصال از یک سرور واسطه در کشور دیگری می‌گذرد. وقتی اتصال مستقیم کار نمی‌کند، مثلاً در شبکه‌ی موبایل، به کار می‌آید.\n{warp}- WARP: سایت‌ها نشانی Cloudflare را می‌بینند، نه نشانی سرور را. سرویس‌هایی که نشانی شرکت‌های هاستینگ را نمی‌پذیرند، این‌طور باز می‌شوند.",
				"tr": "- doğrudan: o ülkedeki sunucuya aracısız bağlanırsınız. Genellikle en hızlı yoldur.\n{relay}- üzerinden (ardından ülke kodu gelir, örneğin “üzerinden DE”): aynı sunucu, ancak bağlantı başka bir ülkedeki bir ara sunucudan geçer. Doğrudan bağlantı çalışmadığında, örneğin mobil ağda, işe yarar.\n{warp}- WARP: siteler sunucunun adresini değil Cloudflare adresini görür. Barındırma şirketlerinin adreslerini kabul etmeyen hizmetler böyle açılır."}},
		{id: "site_slow",
			q: faqLang{
				"en": "A site does not open or everything is slow", "ru": "Сайт не открывается или всё работает медленно", "zh": "网站打不开或整体很慢",
				"fa": "سایتی باز نمی‌شود یا همه‌چیز کند است", "tr": "Bir site açılmıyor ya da her şey yavaş"},
			a: faqLang{
				"en": "{checks}- Tap a server in the table: it shows which sites open from it and which do not.\n- If the site you need does not open on this server, switch to another country.\n{relay}- If it is slow everywhere, try the “via” version of a server or another app.\n{norelay}- If it is slow everywhere, try another app.\n- Refresh the subscription in the app: the list of servers may have changed.\n{support}If that does not help, write to support and name the server and the site.",
				"ru": "{checks}- Нажмите на сервер в таблице: там видно, какие сайты с него открываются, а какие нет.\n- Если нужный сайт на этом сервере не открывается, переключитесь на другую страну.\n{relay}- Если медленно везде, попробуйте вариант «через» у сервера или другое приложение.\n{norelay}- Если медленно везде, попробуйте другое приложение.\n- Обновите подписку в приложении: список серверов мог поменяться.\n{support}Не помогло — напишите в поддержку и укажите сервер и сайт.",
				"zh": "{checks}- 点击表格中的服务器：可以看到哪些网站能从它打开，哪些不能。\n- 如果需要的网站在这台服务器上打不开，请切换到另一个国家。\n{relay}- 如果到处都很慢，请试试服务器的“经由”版本，或换一个应用。\n{norelay}- 如果到处都很慢，请换一个应用试试。\n- 在应用中刷新订阅：服务器列表可能已经变化。\n{support}仍未解决，请联系客服，并说明服务器和网站。",
				"fa": "{checks}- روی یک سرور در جدول بزنید: نشان می‌دهد کدام سایت‌ها از آن باز می‌شوند و کدام نه.\n- اگر سایت موردنظر روی این سرور باز نمی‌شود، به کشور دیگری بروید.\n{relay}- اگر همه‌جا کند است، نسخه‌ی «از طریق» سرور یا برنامه‌ی دیگری را امتحان کنید.\n{norelay}- اگر همه‌جا کند است، برنامه‌ی دیگری را امتحان کنید.\n- اشتراک را در برنامه به‌روز کنید: فهرست سرورها ممکن است عوض شده باشد.\n{support}اگر نشد، به پشتیبانی بنویسید و سرور و سایت را بگویید.",
				"tr": "{checks}- Tablodaki bir sunucuya dokunun: hangi sitelerin ondan açıldığını, hangilerinin açılmadığını gösterir.\n- İhtiyacınız olan site bu sunucuda açılmıyorsa başka bir ülkeye geçin.\n{relay}- Her yerde yavaşsa sunucunun “üzerinden” sürümünü veya başka bir uygulamayı deneyin.\n{norelay}- Her yerde yavaşsa başka bir uygulamayı deneyin.\n- Aboneliği uygulamada yenileyin: sunucu listesi değişmiş olabilir.\n{support}Olmazsa desteğe yazın ve sunucuyu ve siteyi belirtin."}},
		{id: "no_new_server",
			q: faqLang{
				"en": "There is no new server in the app", "ru": "В приложении нет нового сервера", "zh": "应用里没有新服务器",
				"fa": "سرور جدید در برنامه نیست", "tr": "Uygulamada yeni sunucu yok"},
			a: faqLang{
				"en": "Refresh the subscription in the app: it is usually a refresh button next to its name. Most apps refresh the subscription by themselves every few hours.\n{awg}An AmneziaVPN key does not update itself: get it again on this page.",
				"ru": "Обновите подписку в приложении: обычно это кнопка обновления рядом с её названием. Большинство приложений обновляют подписку сами раз в несколько часов.\n{awg}Ключ AmneziaVPN сам не обновляется: получите его заново на этой странице.",
				"zh": "在应用中刷新订阅：通常是订阅名称旁边的刷新按钮。大多数应用每隔几个小时会自动刷新订阅。\n{awg}AmneziaVPN 密钥不会自动更新：请在本页面重新获取。",
				"fa": "اشتراک را در برنامه به‌روز کنید: معمولاً دکمه‌ی به‌روزرسانی کنار نام آن است. بیشتر برنامه‌ها اشتراک را هر چند ساعت خودشان به‌روز می‌کنند.\n{awg}کلید AmneziaVPN خودش به‌روز نمی‌شود: آن را دوباره از همین صفحه بگیرید.",
				"tr": "Aboneliği uygulamada yenileyin: genellikle adının yanındaki yenileme düğmesidir. Çoğu uygulama aboneliği birkaç saatte bir kendisi yeniler.\n{awg}AmneziaVPN anahtarı kendiliğinden güncellenmez: bu sayfadan yeniden alın."}},
		{id: "dns", show: awgOrDNSChoice,
			q: faqLang{
				"en": "What is DNS and why change it?", "ru": "Что такое DNS и зачем его менять", "zh": "什么是 DNS，为什么要更改？",
				"fa": "DNS چیست و چرا آن را عوض کنیم؟", "tr": "DNS nedir ve neden değiştirilir?"},
			a: faqLang{
				"en": "DNS turns the name of a site into the address of a server. The DNS set by default suits almost everyone.\nIt is worth changing if a site does not open only through this server, or if you want a DNS that blocks ads, when the owner offers one.\n{awg}After you change the DNS you need to get the AmneziaVPN key again. The key itself stays the same.",
				"ru": "DNS превращает адрес сайта в адрес сервера. Тот DNS, что стоит по умолчанию, подходит почти всем.\nМенять его стоит, если какой-то сайт не открывается только через этот сервер или если вы хотите DNS с блокировкой рекламы, когда владелец его предлагает.\n{awg}После смены DNS ключ AmneziaVPN нужно получить заново. Сам ключ при этом останется прежним.",
				"zh": "DNS 把网站名称转换成服务器地址。默认设置的 DNS 适合几乎所有人。\n如果某个网站只有通过这台服务器打不开，或者您想要屏蔽广告的 DNS（在所有者提供时），可以更改它。\n{awg}更改 DNS 后需要重新获取 AmneziaVPN 密钥，密钥本身保持不变。",
				"fa": "DNS نام یک سایت را به نشانی یک سرور تبدیل می‌کند. DNSی که به‌طور پیش‌فرض تنظیم است برای تقریباً همه مناسب است.\nاگر سایتی فقط از این سرور باز نمی‌شود، یا اگر DNS با مسدودسازی تبلیغات می‌خواهید (وقتی مالک ارائه کرده باشد)، می‌ارزد آن را عوض کنید.\n{awg}بعد از تغییر DNS باید کلید AmneziaVPN را دوباره بگیرید. خود کلید همان می‌ماند.",
				"tr": "DNS, bir sitenin adını sunucunun adresine çevirir. Varsayılan DNS hemen herkese uyar.\nBir site yalnızca bu sunucu üzerinden açılmıyorsa ya da reklam engelleyen bir DNS istiyorsanız (sahibi sunuyorsa) değiştirmeye değer.\n{awg}DNS’i değiştirdikten sonra AmneziaVPN anahtarını yeniden almanız gerekir. Anahtarın kendisi aynı kalır."}},
	}},
	{id: "keys", title: faqLang{"en": "AmneziaVPN keys", "ru": "Ключи AmneziaVPN", "zh": "AmneziaVPN 密钥", "fa": "کلیدهای AmneziaVPN", "tr": "AmneziaVPN anahtarları"}, items: []faqEntry{
		{id: "key_version", show: onlyAWG,
			q: faqLang{
				"en": "Which version of the key should I take?", "ru": "Какую версию ключа выбрать", "zh": "该选哪个版本的密钥？",
				"fa": "کدام نسخه‌ی کلید را بگیرم؟", "tr": "Anahtarın hangi sürümünü almalıyım?"},
			a: faqLang{
				"en": "If you have AmneziaVPN v5.0.1.5 or newer, take AWG 3.1. If the app is old and cannot be updated, take AWG 2.0: such keys still work. The page itself tells you which version of the app is needed.",
				"ru": "Если у вас AmneziaVPN v5.0.1.5 или новее, берите AWG 3.1. Если приложение старое и обновить его нельзя, берите AWG 2.0: такие ключи по-прежнему работают. Страница сама подскажет, какая версия приложения нужна.",
				"zh": "如果您的 AmneziaVPN 为 v5.0.1.5 或更新版本，请选 AWG 3.1。如果应用较旧且无法更新，请选 AWG 2.0：这类密钥仍然可用。页面会自行提示需要哪个版本的应用。",
				"fa": "اگر AmneziaVPN نسخه‌ی v5.0.1.5 یا جدیدتر دارید، AWG 3.1 را بگیرید. اگر برنامه قدیمی است و نمی‌شود به‌روزش کرد، AWG 2.0 را بگیرید: این کلیدها هنوز کار می‌کنند. صفحه خودش می‌گوید به کدام نسخه‌ی برنامه نیاز است.",
				"tr": "AmneziaVPN v5.0.1.5 veya daha yeniyse AWG 3.1’i alın. Uygulama eskiyse ve güncellenemiyorsa AWG 2.0’ı alın: bu anahtarlar hâlâ çalışır. Hangi uygulama sürümünün gerektiğini sayfa kendisi söyler."}},
		{id: "key_broken", show: onlyAWG,
			q: faqLang{
				"en": "The key stopped working", "ru": "Ключ перестал работать", "zh": "密钥不能用了",
				"fa": "کلید کار نمی‌کند", "tr": "Anahtar çalışmayı bıraktı"},
			a: faqLang{
				"en": "Look at the device in the list. If it says “new key needed”, the servers or the DNS have changed. Get the key again and replace it in the app.\nIf there is no such note, check that the subscription is active and that you picked the right server in AmneziaVPN.\n{support}If that does not help, write to support.",
				"ru": "Посмотрите на устройство в списке. Если там написано «нужен новый ключ», значит серверы или DNS поменялись. Получите ключ заново и замените его в приложении.\nЕсли такой надписи нет, проверьте, что подписка активна и что вы выбрали в AmneziaVPN нужный сервер.\n{support}Не помогло — напишите в поддержку.",
				"zh": "请查看列表中的设备。如果显示“需要新密钥”，说明服务器或 DNS 已变化。请重新获取密钥并在应用中替换。\n如果没有这样的提示，请检查订阅是否有效，以及在 AmneziaVPN 中是否选对了服务器。\n{support}仍未解决，请联系客服。",
				"fa": "دستگاه را در فهرست ببینید. اگر نوشته «کلید جدید لازم است»، سرورها یا DNS عوض شده‌اند. کلید را دوباره بگیرید و در برنامه جایگزین کنید.\nاگر چنین نوشته‌ای نیست، بررسی کنید اشتراک فعال باشد و در AmneziaVPN سرور درست را انتخاب کرده باشید.\n{support}اگر نشد، به پشتیبانی بنویسید.",
				"tr": "Listedeki cihaza bakın. “Yeni anahtar gerekli” yazıyorsa sunucular veya DNS değişmiştir. Anahtarı yeniden alın ve uygulamada değiştirin.\nBöyle bir not yoksa aboneliğin etkin olduğunu ve AmneziaVPN’de doğru sunucuyu seçtiğinizi kontrol edin.\n{support}Olmazsa desteğe yazın."}},
		{id: "key_move", show: onlyAWG,
			q: faqLang{
				"en": "How do I move a key to another device?", "ru": "Как перенести ключ на другое устройство", "zh": "如何把密钥转到另一台设备？",
				"fa": "چطور کلید را به دستگاه دیگری منتقل کنم؟", "tr": "Anahtarı başka bir cihaza nasıl aktarırım?"},
			a: faqLang{
				"en": "One key is for one device. If you open it on two devices at once, they will knock each other off.\nFor a new device, make its own key with “Add a device”. Remove the old device you no longer use, so it does not take a place.",
				"ru": "Один ключ — одно устройство. Если открыть его на двух устройствах сразу, они будут выбивать друг друга.\nДля нового устройства создайте свой ключ через «Добавить устройство». Старое устройство, которым больше не пользуетесь, удалите, чтобы оно не занимало место.",
				"zh": "一个密钥对应一台设备。如果同时在两台设备上使用，它们会互相把对方挤下线。\n新设备请通过“添加设备”创建它自己的密钥。不再使用的旧设备请删除，以免占用名额。",
				"fa": "هر کلید برای یک دستگاه است. اگر آن را هم‌زمان روی دو دستگاه باز کنید، یکدیگر را قطع می‌کنند.\nبرای دستگاه جدید با «افزودن دستگاه» کلید خودش را بسازید. دستگاه قدیمی را که دیگر استفاده نمی‌کنید حذف کنید تا جا اشغال نکند.",
				"tr": "Bir anahtar bir cihaz içindir. İki cihazda aynı anda açarsanız birbirlerini düşürürler.\nYeni cihaz için “Cihaz ekle” ile kendi anahtarını oluşturun. Artık kullanmadığınız eski cihazı silin, yer kaplamasın."}},
	}},
	{id: "subscription", title: faqLang{"en": "Subscription", "ru": "Подписка", "zh": "订阅", "fa": "اشتراک", "tr": "Abonelik"}, items: []faqEntry{
		{id: "device_count",
			q: faqLang{
				"en": "How many devices can I connect?", "ru": "Сколько устройств можно подключить", "zh": "可以连接多少台设备？",
				"fa": "چند دستگاه می‌توانم وصل کنم؟", "tr": "Kaç cihaz bağlayabilirim?"},
			a: faqLang{
				"en": "The number of places is shown in “My devices”: “N of M taken”. When all places are taken, remove a device you no longer use.\n{support}Or write to support to have a place added.",
				"ru": "Число мест видно в разделе «Мои устройства»: «занято N из M». Когда все места заняты, удалите устройство, которым больше не пользуетесь.\n{support}Или напишите в поддержку, чтобы добавили место.",
				"zh": "名额数量显示在“我的设备”中：“已用 N / M”。名额用完后，请删除不再使用的设备。\n{support}或联系客服增加名额。",
				"fa": "تعداد جاها در «دستگاه‌های من» دیده می‌شود: «N از M پر است». وقتی همه‌ی جاها پر شد، دستگاهی را که دیگر استفاده نمی‌کنید حذف کنید.\n{support}یا به پشتیبانی بنویسید تا جای دیگری اضافه کنند.",
				"tr": "Yer sayısı “Cihazlarım” bölümünde görünür: “M yerin N’i dolu”. Tüm yerler dolunca artık kullanmadığınız bir cihazı silin.\n{support}Ya da yer eklenmesi için desteğe yazın."}},
		{id: "expiry",
			q: faqLang{
				"en": "What happens when the subscription ends?", "ru": "Что будет, когда подписка закончится", "zh": "订阅到期后会怎样？",
				"fa": "وقتی اشتراک تمام شود چه می‌شود؟", "tr": "Abonelik bitince ne olur?"},
			a: faqLang{
				"en": "The connections stop working, but the page and the list of devices stay. After you renew, everything works again and there is nothing to set up.\n{awg}AmneziaVPN keys stay the same too, if the servers have not changed in the meantime.",
				"ru": "Подключения перестанут работать, но страница и список устройств останутся. После продления всё заработает снова, перенастраивать ничего не нужно.\n{awg}Ключи AmneziaVPN тоже останутся прежними, если за это время не поменялись серверы.",
				"zh": "连接将停止工作，但页面和设备列表会保留。续订后一切恢复正常，无需重新设置。\n{awg}如果期间服务器没有变化，AmneziaVPN 密钥也保持不变。",
				"fa": "اتصال‌ها کار نمی‌کنند، اما صفحه و فهرست دستگاه‌ها می‌مانند. بعد از تمدید دوباره همه‌چیز کار می‌کند و لازم نیست چیزی را از نو تنظیم کنید.\n{awg}اگر در این مدت سرورها عوض نشده باشند، کلیدهای AmneziaVPN هم همان می‌مانند.",
				"tr": "Bağlantılar çalışmayı bırakır, ancak sayfa ve cihaz listesi kalır. Yeniledikten sonra her şey yeniden çalışır, yeniden ayar yapmanız gerekmez.\n{awg}Bu sürede sunucular değişmediyse AmneziaVPN anahtarları da aynı kalır."}},
		{id: "renew",
			q: faqLang{
				"en": "How do I renew the subscription?", "ru": "Как продлить подписку", "zh": "如何续订？",
				"fa": "چطور اشتراک را تمدید کنم؟", "tr": "Aboneliği nasıl yenilerim?"},
			a: faqLang{
				"en": "{support}Write to support right from this page.\n{nosupport}Ask the person who gave you this link.\nThe end date is shown at the top of the page.",
				"ru": "{support}Напишите в поддержку прямо с этой страницы.\n{nosupport}Обратитесь к тому, кто дал вам эту ссылку.\nДата окончания показана вверху страницы.",
				"zh": "{support}可直接在本页面联系客服。\n{nosupport}请联系把此链接给您的人。\n到期日期显示在页面顶部。",
				"fa": "{support}مستقیم از همین صفحه به پشتیبانی بنویسید.\n{nosupport}به کسی که این پیوند را به شما داده مراجعه کنید.\nتاریخ پایان در بالای صفحه نشان داده شده است.",
				"tr": "{support}Doğrudan bu sayfadan desteğe yazın.\n{nosupport}Bu bağlantıyı size veren kişiye başvurun.\nBitiş tarihi sayfanın üstünde gösterilir."}},
		{id: "share_link",
			q: faqLang{
				"en": "Can I share the subscription link?", "ru": "Можно ли поделиться ссылкой подписки", "zh": "可以分享订阅链接吗？",
				"fa": "آیا می‌توانم پیوند اشتراک را به کسی بدهم؟", "tr": "Abonelik bağlantısını paylaşabilir miyim?"},
			a: faqLang{
				"en": "No. The link is personal, and everyone who connects with it takes your device places.\n{support}If the link got to strangers, write to support and it will be replaced.\n{nosupport}If the link got to strangers, tell the person who gave it to you: it can be replaced.\nTo connect someone else, ask for a separate subscription for them.",
				"ru": "Нет. Ссылка личная, и все, кто по ней подключится, займут ваши места для устройств.\n{support}Если ссылка попала к чужим, напишите в поддержку, и её заменят.\n{nosupport}Если ссылка попала к чужим, сообщите тому, кто вам её дал: её можно заменить.\nЧтобы подключить человека, попросите для него отдельную подписку.",
				"zh": "不可以。链接是个人专用的，所有通过它连接的人都会占用您的设备名额。\n{support}如果链接落入他人之手，请联系客服，我们会更换它。\n{nosupport}如果链接落入他人之手，请告知把链接给您的人：链接可以更换。\n如需让别人连接，请为其单独申请一个订阅。",
				"fa": "نه. پیوند شخصی است و هر کسی که با آن وصل شود جای دستگاه‌های شما را اشغال می‌کند.\n{support}اگر پیوند به دست دیگران افتاد، به پشتیبانی بنویسید تا آن را عوض کنند.\n{nosupport}اگر پیوند به دست دیگران افتاد، به کسی که آن را به شما داده خبر بدهید: می‌شود آن را عوض کرد.\nبرای وصل کردن شخص دیگری، برای او اشتراک جداگانه بخواهید.",
				"tr": "Hayır. Bağlantı kişiseldir ve onunla bağlanan herkes sizin cihaz yerlerinizi tutar.\n{support}Bağlantı yabancıların eline geçtiyse desteğe yazın, değiştirilir.\n{nosupport}Bağlantı yabancıların eline geçtiyse size verene bildirin: değiştirilebilir.\nBaşka birini bağlamak için onun adına ayrı bir abonelik isteyin."}},
	}},
}
