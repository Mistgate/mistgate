package telegram

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

const proposalAdminURL = "https://admin.example.com/x/"

func portNews() ProposalNews {
	return ProposalNews{ID: "prp_abc", Kind: "port_move", NodeID: "nod_1", SubjectID: "inb_1", From: "8443", To: "2087"}
}

func TestProposalTelegramTexts(t *testing.T) {
	open := map[L]string{
		"en": "Open the proposal", "ru": "Открыть предложение", "zh": "打开提案",
	}
	link := func(l L) string { return `<a href="https://admin.example.com/x/proposals/prp_abc">` + open[l] + `</a>` }
	for _, tc := range []struct {
		name string
		text func(L) string
		want map[L]string
	}{
		{"waiting", func(l L) string { return proposalWaitingText(l, portNews(), "de1", "VLESS", proposalAdminURL) }, map[L]string{
			"en": "<b>The panel proposes: move port “VLESS” on de1 · 8443 → 2087</b>\nNothing changes until you accept.\n",
			"ru": "<b>Панель предлагает: перенести порт «VLESS» на de1 · 8443 → 2087</b>\nПока ты не согласишься, ничего не изменится.\n",
			"zh": "<b>面板建议：迁移端口「VLESS」 · de1 · 8443 → 2087</b>\n在你接受之前不会有任何改动。\n",
		}},
		{"applied", func(l L) string { return proposalAppliedText(l, portNews(), "de1", "VLESS", proposalAdminURL) }, map[L]string{
			"en": "<b>The panel moved port “VLESS” on de1 by itself · 8443 → 2087</b>\n",
			"ru": "<b>Панель перенесла порт «VLESS» на de1 сама · 8443 → 2087</b>\n",
			"zh": "<b>面板已自行迁移端口「VLESS」 · de1 · 8443 → 2087</b>\n",
		}},
		{"failed", func(l L) string {
			n := portNews()
			n.Code = "node_rejected"
			return proposalFailedText(l, n, "de1", "VLESS", proposalAdminURL)
		}, map[L]string{
			"en": "<b>Failed: move port “VLESS” on de1 · 8443 → 2087</b>\nThe node did not accept the new value; everything stayed as it was.\n",
			"ru": "<b>Не удалось: перенести порт «VLESS» на de1 · 8443 → 2087</b>\nНода не приняла новое значение, всё осталось как было.\n",
			"zh": "<b>未能完成：迁移端口「VLESS」 · de1 · 8443 → 2087</b>\n节点未接受新值，一切保持原样。\n",
		}},
	} {
		for l, prefix := range tc.want {
			if got, want := tc.text(l), prefix+link(l); got != want {
				t.Errorf("%s %s:\n got %q\nwant %q", tc.name, l, got, want)
			}
		}
	}
}

// A kind whose values are not public (the REALITY target) names no value and no target, only the node; with no address of the panel
// there is no link, and a name that holds markup is escaped.
func TestProposalTelegramTextsOfOtherKinds(t *testing.T) {
	n := ProposalNews{ID: "prp_r", Kind: "reality_target", NodeID: "nod_1", SubjectID: "inb_1", Code: "node_offline"}
	for l, want := range map[L]string{
		"en": "<b>The panel proposes: change the REALITY target on de1</b>\nNothing changes until you accept.",
		"ru": "<b>Панель предлагает: сменить цель REALITY на de1</b>\nПока ты не согласишься, ничего не изменится.",
		"zh": "<b>面板建议：更换 REALITY 目标 · de1</b>\n在你接受之前不会有任何改动。",
	} {
		if got := proposalWaitingText(l, n, "de1", "a-profile-name", ""); got != want {
			t.Errorf("%s waiting = %q, want %q", l, got, want)
		}
	}
	if got := proposalFailedText("ru", n, "de1", "p", ""); got != "<b>Не удалось: сменить цель REALITY на de1</b>\nНода не отвечала." {
		t.Errorf("failed = %q", got)
	}
	if got := proposalAppliedText("ru", ProposalNews{ID: "x", Kind: "relay_leg"}, "de1", "", ""); got != "<b>Панель переключила плечо реле на de1 сама</b>" {
		t.Errorf("relay applied = %q", got)
	}
	if got := proposalWaitingText("en", portNews(), "<b>x</b>", "A<B", ""); strings.Contains(got, "<b>x</b>") || strings.Contains(got, "A<B") {
		t.Errorf("a name was not escaped: %q", got)
	}
}

// The owner's chat gets the messages with the link, nobody else does; the profile name comes from
// the inbound, and no address of the node (IPv4 or IPv6) is in the text of any language.
func TestProposalMessagesGoToTheOwnerOnlyWithoutAddresses(t *testing.T) {
	const v4, v6 = "203.0.113.7", "2001:db8::7"
	for _, lang := range []string{"en", "ru", "zh"} {
		e := newEnv(t, func(c *Config) { c.AdminURL = "https://panel.example/zz/" })
		owner := e.addAdmin("adm_o", "Owner", store.RoleOwner)
		helper := e.addAdmin("adm_h", "Helper", store.RoleHelper)
		if _, err := e.st.W.Exec(`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_1', 'de1', ?, 'active', 1)`, v4); err != nil {
			t.Fatal(err)
		}
		if err := e.st.SetSettings(context.Background(), map[string]string{"language": lang}); err != nil {
			t.Fatal(err)
		}
		acc := e.st.Access()
		now := time.Unix(1_800_000_000, 0).UTC()
		if err := acc.CreateProfile(context.Background(), store.AccessProfile{ID: "prf_1", Protocol: "vless", Name: "VLESS", SettingsJSON: "{}", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := acc.CreateInbound(context.Background(), store.AccessInbound{ID: "inb_1", ProfileID: "prf_1", NodeID: "nod_1", Enabled: true, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		e.setBot()
		e.link(owner, 1)
		e.link(helper, 2)
		e.run()
		n := portNews()
		n.Code = "node_rejected"
		e.svc.ProposalWaiting(n)
		e.svc.ProposalApplied(n)
		e.svc.ProposalFailed(n)
		waitFor(t, "the owner's messages", func() bool { return len(e.tg.sentTo(1)) >= 1 })
		e.quiet(1, 150*time.Millisecond) // one batch: the three lines go together
		got := strings.Join(e.tg.sentTo(1), "\n")
		for _, want := range []string{"VLESS", "de1", "8443", "2087", "https://panel.example/zz/proposals/prp_abc"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: the owner's message lacks %q: %q", lang, want, got)
			}
		}
		for _, bad := range []string{v4, v6, "inline_keyboard"} {
			if strings.Contains(got, bad) {
				t.Errorf("%s: the message holds %q: %q", lang, bad, got)
			}
		}
		if m := e.tg.sentTo(2); len(m) != 0 {
			t.Errorf("%s: the helper got %q", lang, m)
		}
	}
}
