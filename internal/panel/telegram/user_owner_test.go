package telegram

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// The words are the owner's, as the mock shows them.
func TestUserOwnerTextsAreTheMocks(t *testing.T) {
	kinds := defaultUserKinds()
	render := func(kind, lang string, p userParams) string { return kinds[kind].text(lang, p) }
	dec2 := float64(time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC).Unix())
	phone := userParams{"platform": "ios", "last": dec2, "name": ""}
	named := userParams{"platform": "ios", "last": dec2, "name": "iPhone Alice"}
	for _, tc := range []struct {
		kind, lang string
		p          userParams
		want       string
	}{
		{"link_rotated", "ru", nil, "Адрес вашего доступа сменился, старый больше не работает. Новый пришлёт тот, кто вас подключил: этот бот ссылок не присылает"},
		{"link_rotated", "en", nil, "The address of your access has changed and the old one no longer works. The person who set it up will send you the new one: this bot never sends links"},
		{"link_rotated", "zh", nil, "您的访问地址已更换，旧地址已失效。为您开通的人会发给您新地址：本机器人从不发送链接"},
		{"device_removed", "ru", phone, "Устройство отключено: iPhone, был в сети 2 декабря. Если это ошибка, напишите тому, кто вас подключил"},
		{"device_removed", "en", phone, "A device was disconnected: iPhone, last online on December 2. If this is a mistake, contact the person who set it up for you"},
		{"device_removed", "zh", phone, "一台设备已被断开：iPhone，最后在线时间 12 月 2 日。如有误，请联系为您开通的人"},
		{"device_removed", "ru", named, "Устройство отключено: «iPhone Alice», был в сети 2 декабря. Если это ошибка, напишите тому, кто вас подключил"},
		{"device_removed", "en", named, "A device was disconnected: “iPhone Alice”, last online on December 2. If this is a mistake, contact the person who set it up for you"},
		{"device_removed", "zh", named, "一台设备已被断开：“iPhone Alice”，最后在线时间 12 月 2 日。如有误，请联系为您开通的人"},
		{"awg_reconfig", "ru", nil, "Ключ для AmneziaWG устарел. Скачайте его заново на своей странице, иначе это устройство не подключится"},
		{"awg_reconfig", "en", nil, "Your AmneziaWG key is out of date. Download it again on your page, or this device won’t connect"},
		{"awg_reconfig", "zh", nil, "您的 AmneziaWG 密钥已过期。请在您的页面上重新下载，否则该设备将无法连接"},
		{"tg_key_changed", "ru", nil, "Ключ для Telegram сменился. Новый есть на вашей странице"},
		{"tg_key_changed", "en", nil, "Your Telegram key has changed. The new one is on your page"},
		{"tg_key_changed", "zh", nil, "您的 Telegram 密钥已更换。新密钥在您的页面上"},
		// what is not known is left out, not written as a hole
		{"device_removed", "en", userParams{"platform": "other"}, "A device was disconnected. If this is a mistake, contact the person who set it up for you"},
		{"device_removed", "en", userParams{"platform": "ios", "pad": 1.0}, "A device was disconnected: iPad. If this is a mistake, contact the person who set it up for you"},
		{"device_removed", "ru", userParams{"platform": "router"}, "Устройство отключено: роутер, NAS или приставка. Если это ошибка, напишите тому, кто вас подключил"},
		{"device_removed", "en", userParams{"platform": "router"}, "A device was disconnected: router, NAS or TV box. If this is a mistake, contact the person who set it up for you"},
		{"device_removed", "ru", userParams{"platform": "phone"}, "Устройство отключено: телефон. Если это ошибка, напишите тому, кто вас подключил"},
		{"device_removed", "ru", userParams{"platform": "computer"}, "Устройство отключено: компьютер. Если это ошибка, напишите тому, кто вас подключил"},
		{"device_removed", "en", userParams{"platform": "phone"}, "A device was disconnected: phone. If this is a mistake, contact the person who set it up for you"},
		{"device_removed", "ru", userParams{"last": dec2}, "Устройство отключено: был в сети 2 декабря. Если это ошибка, напишите тому, кто вас подключил"},
	} {
		if got := render(tc.kind, tc.lang, tc.p); got != tc.want {
			t.Errorf("%s %s = %q", tc.kind, tc.lang, got)
		}
	}
	// all five languages, and none says what the bot never says: a link, a key, the panel's words
	for _, kind := range []string{"link_rotated", "device_removed", "awg_reconfig", "tg_key_changed"} {
		for _, lang := range []string{"ru", "en", "zh", "tr", "fa"} {
			for _, p := range []userParams{nil, phone, {"platform": "android", "last": dec2}} {
				s := render(kind, lang, p)
				low := strings.ToLower(s)
				if s == "" || strings.Contains(low, "vpn") || strings.Contains(low, "прокси") || strings.Contains(low, "обход") || strings.Contains(low, "http") ||
					strings.Contains(low, "t.me") || strings.ContainsAny(s, "<>&") {
					t.Errorf("%s/%s: %q", kind, lang, s)
				}
			}
		}
	}
	if tr, fa := render("device_removed", "tr", phone), render("device_removed", "fa", phone); !strings.Contains(tr, "iPhone") || !strings.Contains(tr, "2 Aralık") ||
		!strings.Contains(fa, "iPhone") || !strings.Contains(fa, "۲ دسامبر") {
		t.Errorf("device_removed tr/fa: %q %q", tr, fa)
	}
}

// seedAWG makes a stale AmneziaWG key of a person.
func (e *sendEnv) seedAWG(user, profile string, keyEpoch, profileEpoch int64) {
	e.t.Helper()
	for _, q := range []struct {
		q    string
		args []any
	}{
		{`INSERT OR IGNORE INTO profile (id, protocol, name, settings_json, version, created_at, updated_at) VALUES (?, 'awg', ?, '{}', 1, 1, ?)`, []any{profile, profile, e.clk.now().Unix()}},
		{`UPDATE profile SET critical_epoch = ?, updated_at = ? WHERE id = ?`, []any{profileEpoch, e.clk.now().Unix(), profile}},
		{`INSERT INTO device (id, user_id, hwid_hash, kind, platform, model, first_seen_at, last_seen_at, created_at) VALUES (?, ?, ?, 'key', 'ios', 'k', 1, 1, 1)`, []any{"dev_" + user, user, []byte("h-" + user)}},
		{`INSERT INTO device_credential (id, device_id, user_id, protocol, profile_id, path, secret_enc, data_json, config_epoch, created_at) VALUES (?, ?, ?, 'awg', ?, '', x'01', '{}', ?, 1)`, []any{"crd_" + user, "dev_" + user, user, profile, keyEpoch}},
		{`INSERT INTO awg_peer (credential_id, profile_id, idx, public_key, created_at) VALUES (?, ?, 2, ?, 1)`, []any{"crd_" + user, profile, "pub_" + user}},
	} {
		if _, err := e.st.W.Exec(q.q, q.args...); err != nil {
			e.t.Fatalf("%s: %v", q.q, err)
		}
	}
}

// From the owner's action to the message in the person's chat, and nothing for what the person does themselves.
func TestUserOwnerEndToEnd(t *testing.T) {
	e := newStatusEnv(t)
	e.addUser("usr_a")
	e.addUser("usr_none")
	e.joinChat("usr_a", 500, "en")
	e.reset()
	ctx := context.Background()
	a := e.st.Access()
	now := e.clk.now()
	if _, err := e.st.W.Exec(`INSERT INTO device (id, user_id, hwid_hash, kind, platform, model, first_seen_at, last_seen_at, created_at) VALUES
		('dev_1', 'usr_a', x'01', 'link', 'android', 'Pixel Alice', 1, ?, 1), ('dev_2', 'usr_a', x'02', 'link', 'windows', 'PC', 1, 1, 1)`, now.Add(-48*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	// the owner's three actions: three rows, one message of three lines, loud (the link and the device are loud)
	if err := a.SetSubToken(ctx, "usr_a", []byte("new-hash-a"), []byte{1}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RevokeDeviceByOwner(ctx, "dev_1", now); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RevokeDevice(ctx, "dev_2", now); err != nil { // the person's own removal
		t.Fatal(err)
	}
	if err := a.SetSubToken(ctx, "usr_none", []byte("new-hash-n"), []byte{1}, now); err != nil { // a person with no chat
		t.Fatal(err)
	}
	e.pass()
	got := e.utg.sentTo(500)
	date := userDate("en", now.Add(-48*time.Hour).Unix())
	if len(got) != 1 || !strings.Contains(got[0], "The address of your access has changed") ||
		!strings.Contains(got[0], "A device was disconnected: Android, last online on "+date+".") || strings.Contains(got[0], "Pixel Alice") || strings.Contains(got[0], "PC") {
		t.Fatalf("messages = %q", got)
	}
	if m := e.sentMsgs(); len(m) != 1 || m[0].Silent {
		t.Errorf("sound: %+v", m)
	}
	if e.pass() != 0 {
		t.Error("the finished rows were taken again")
	}
}

func TestUserOwnerFreshChecks(t *testing.T) {
	e := newStatusEnv(t)
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	ctx := context.Background()
	fresh := func(kind, params string) bool {
		t.Helper()
		ok, err := defaultUserKinds()[kind].fresh(ctx, e.svc, store.UserNotice{UserID: "usr_a", ParamsJSON: params})
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	// no key of AmneziaWG: nothing to download again; a stale one: true; the person downloaded it since, or is not active: not
	if fresh("awg_reconfig", `{"profile":"prf_a","epoch":1}`) {
		t.Error("awg_reconfig with no key")
	}
	e.seedAWG("usr_a", "prf_a", 0, 1)
	if !fresh("awg_reconfig", `{"profile":"prf_a","epoch":1}`) {
		t.Error("awg_reconfig with a stale key")
	}
	if fresh("awg_reconfig", `{"profile":"prf_other","epoch":1}`) {
		t.Error("awg_reconfig for another profile")
	}
	if _, err := e.st.W.Exec(`UPDATE device_credential SET config_epoch = 1`); err != nil {
		t.Fatal(err)
	}
	if fresh("awg_reconfig", `{"profile":"prf_a","epoch":1}`) {
		t.Error("awg_reconfig after the download")
	}
	if _, err := e.st.W.Exec(`UPDATE device_credential SET config_epoch = 0`); err != nil {
		t.Fatal(err)
	}
	e.setUser("usr_a", `disabled = 1`)
	if fresh("awg_reconfig", `{"profile":"prf_a","epoch":1}`) {
		t.Error("awg_reconfig for a disabled person")
	}
	// the Telegram key: "the new one is on your page" only while there is one
	if fresh("tg_key_changed", `{}`) {
		t.Error("tg_key_changed with no key")
	}
	err := e.st.Access().AddTelegramKey(ctx, store.TelegramKeyAdd{
		Device: store.AccessDevice{ID: "dev_tg", UserID: "usr_a", Platform: "other", Model: "Telegram proxy", Client: "telegram"},
		Cred:   store.AccessCred{ID: "crd_tg", Protocol: store.TelegramProtocol, SecretEnc: []byte{1}, DataJSON: "{}"},
	}, e.clk.now())
	if err != nil {
		t.Fatal(err)
	}
	if !fresh("tg_key_changed", `{}`) {
		t.Error("tg_key_changed with a key")
	}
}

// The check of the AmneziaWG keys runs in every fifth minute of the clock, the rest of a pass in every call.
func TestUserOwnerAWGEveryFiveMinutes(t *testing.T) {
	e := newStatusEnv(t)
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	e.seedAWG("usr_a", "prf_a", 0, 1)
	e.clk.advance(2 * time.Minute) // minute 2 of the hour
	e.produce()
	if got := e.dedupes("awg_reconfig"); len(got) != 0 {
		t.Fatalf("minute 2: %q", got)
	}
	e.clk.advance(3 * time.Minute) // minute 5
	e.produce()
	e.produce()
	if got := e.dedupes("awg_reconfig"); len(got) != 1 || got[0] != "awg_reconfig:usr_a:prf_a:1" {
		t.Fatalf("minute 5: %q", got)
	}
	e.pass()
	if got := e.utg.sentTo(500); len(got) == 0 || !strings.Contains(got[len(got)-1], "AmneziaWG") {
		t.Fatalf("messages = %q", got)
	}
}
