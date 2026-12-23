package subs_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/pagereach"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subs"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
)

// What the user page gets besides the person's own data: the owner's announcements, the panel's "What's new", the questions and
// the checks of each server (nodes de1 = nod_1 and nl1 = nod_2 of the DNS rig).

type fakeReach struct {
	nodes map[string]pagereach.Node
	err   error
	calls atomic.Int32
}

func (f *fakeReach) PageReach(_ context.Context, ids []string) (map[string]pagereach.Node, error) {
	f.calls.Add(1)
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]pagereach.Node{}
	for _, id := range ids {
		if n, ok := f.nodes[id]; ok {
			out[id] = n
		}
	}
	return out, nil
}

func svc(state string, detail ...string) pagereach.Service {
	s := pagereach.Service{State: state}
	if len(detail) > 0 {
		s.Detail = detail[0]
	}
	return s
}

// allOpen is a node where every service opens, from Russia it works, 412 Mbit/s to Moscow.
func allOpen() pagereach.Node {
	n := pagereach.Node{Services: map[string]pagereach.Service{}, SitesAtUnix: time.Now().Add(-time.Hour).Unix(), SeenCountry: "DE", Ru: pagereach.RuOK,
		SpeedMbit: 412, SpeedAtUnix: time.Now().Add(-48 * time.Hour).Unix()}
	for _, id := range pagereach.Services {
		n.Services[id] = svc(pagereach.Open)
	}
	return n
}

// pageWith serves the page of a new user with the hooks set.
func pageWith(t *testing.T, mut func(r *dnsRig, c *subs.Config), lang string) (*dnsRig, map[string]any, string) {
	t.Helper()
	r := newDNSRig(t, nil)
	h, cache := r.handler(func(c *subs.Config) {
		c.Announcements = r.st.Announcements
		if mut != nil {
			mut(r, c)
		}
	})
	r.h, r.cache = h, cache
	r.choice(true)
	_, tok := r.newUser("alice", nil)
	d, raw := r.page(tok, "Accept-Language", lang)
	return r, d, raw
}

func addAnn(t *testing.T, r *dnsRig, id string, date int64, tag string, pinned bool, ends int64, titles, texts map[string]string) {
	t.Helper()
	if err := r.st.AddAnnouncement(r.ctx, store.Announcement{ID: id, DateUnix: date, Tag: tag, Pinned: pinned, EndsUnix: ends, Titles: titles, Texts: texts, CreatedUnix: date, UpdatedUnix: date}); err != nil {
		t.Fatal(err)
	}
}

func annIDs(d map[string]any) []string {
	var ids []string
	for _, a := range arr(d["announcements"]) {
		ids = append(ids, obj(a)["id"].(string))
	}
	return ids
}

// A pinned announcement comes first, then the newest; an ended one is not shown; the title and text are in the language of the page and
// fall back to English, then Russian, then any other.
func TestPageAnnouncements(t *testing.T) {
	now := time.Now()
	r, d, _ := pageWith(t, nil, "ru")
	if got := annIDs(d); len(got) != 0 || d["announcements"] == nil {
		t.Fatalf("with none stored: announcements = %v, want an empty list", d["announcements"])
	}
	add := func(id string, date time.Time, tag string, pinned bool, ends time.Time, titles, texts map[string]string) {
		var e int64
		if !ends.IsZero() {
			e = ends.Unix()
		}
		addAnn(t, r, id, date.Unix(), tag, pinned, e, titles, texts)
	}
	add("a_old_pinned", now.Add(-72*time.Hour), "important", true, time.Time{}, map[string]string{"en": "Pinned", "ru": "Закреплено"}, map[string]string{"en": "Pinned text", "ru": "Текст закреплённого"})
	add("a_new", now.Add(-time.Hour), "work", false, time.Time{}, map[string]string{"en": "Works tonight", "ru": "Работы ночью"}, map[string]string{"ru": "Сервер DE перезагрузим."})
	add("a_mid", now.Add(-24*time.Hour), "new", false, now.Add(24*time.Hour), map[string]string{"zh": "新服务器"}, nil)
	add("a_ended", now.Add(-10*time.Hour), "servers", false, now.Add(-time.Hour), map[string]string{"en": "Gone", "ru": "Прошло"}, nil)
	add("a_pinned_new", now.Add(-2*time.Hour), "update", true, time.Time{}, map[string]string{"en": "Pinned newer"}, nil)

	page := func(lang string) map[string]any {
		_, tok := r.newUser("u"+lang, nil)
		// the announcements are read once for a few seconds: a new handler sees the rows added above
		h, _ := r.handler(func(c *subs.Config) { c.Announcements = r.st.Announcements })
		r.h = h
		d, _ := r.page(tok, "Accept-Language", lang)
		return d
	}
	ru := page("ru")
	if got, want := strings.Join(annIDs(ru), ","), "a_pinned_new,a_old_pinned,a_new,a_mid"; got != want {
		t.Errorf("order = %s, want %s (pinned first and the newest first among them, the ended one gone)", got, want)
	}
	first := obj(arr(ru["announcements"])[1])
	if first["title"] != "Закреплено" || first["text"] != "Текст закреплённого" || first["tag"] != "important" || first["pinned"] != true || first["date_unix"] == nil {
		t.Errorf("a_old_pinned in ru = %v", first)
	}
	if n := obj(arr(ru["announcements"])[2]); n["title"] != "Работы ночью" || n["text"] != "Сервер DE перезагрузим." {
		t.Errorf("a_new in ru = %v", n)
	}
	if m := obj(arr(ru["announcements"])[3]); m["title"] != "新服务器" || m["text"] != "" {
		t.Errorf("a_mid has only a Chinese title: it is shown as it is, got %v", m)
	}
	// fa has no text of its own anywhere: English, then Russian
	fa := page("fa")
	if n := obj(arr(fa["announcements"])[1]); n["title"] != "Pinned" {
		t.Errorf("fa falls back to English, got %v", n)
	}
	if n := obj(arr(fa["announcements"])[2]); n["title"] != "Works tonight" || n["text"] != "Сервер DE перезагрузим." {
		t.Errorf("a title in English and a text in Russian only: each takes its own fallback, got %v", n)
	}
	// the old one-line announcement of the settings is untouched
	if _, ok := ru["announcement"]; !ok {
		t.Error("the existing announcement field is gone")
	}
}

// "Show announcement" off: the announcements are not on the page at all (an empty list, not null), the rest of the extras stay.
func TestPageAnnouncementsFollowTheToggle(t *testing.T) {
	r, _, _ := pageWith(t, nil, "en")
	addAnn(t, r, "a1", time.Now().Add(-time.Hour).Unix(), "work", false, 0, map[string]string{"en": "Works tonight"}, nil)
	page := func() map[string]any {
		_, tok := r.newUser(fmt.Sprintf("u%d", time.Now().UnixNano()), nil)
		h, _ := r.handler(func(c *subs.Config) { c.Announcements = r.st.Announcements })
		r.h = h
		d, _ := r.page(tok, "Accept-Language", "en")
		return d
	}
	if got := annIDs(page()); len(got) != 1 || got[0] != "a1" {
		t.Fatalf("toggle on: announcements = %v, want [a1]", got)
	}
	set := subsettings.Defaults()
	set.Announcement = "One text"
	for _, show := range []bool{true, false} {
		set.UserPage.ShowAnnouncement = show
		if _, err := r.cache.Update(r.ctx, set); err != nil {
			t.Fatal(err)
		}
		if text, _ := page()["announcement"].(string); (text != "") != show {
			t.Errorf("toggle %v: the one text is %q", show, text)
		}
	}
	off := page()
	if off["announcements"] == nil || len(arr(off["announcements"])) != 0 {
		t.Fatalf("toggle off: announcements = %v, want an empty list", off["announcements"])
	}
}

const notesEn = "## What's new\n" +
	"- Added **the speed check** to Moscow, see [the docs](https://github.com/Mistgate/mistgate/pull/182) by @someone in #182\n" +
	"- Node `de1.example.com` got a new key at 203.0.113.7:443\n" +
	"- Wrote to `/etc/mistgate/panel.toml` and ran `systemctl restart mistgate`\n" +
	"## Fixes\n" +
	"- Fixed the page for a user named admin@example.com (3f2a9c1b)\n" +
	"- Fixed a crash when the list of servers is empty.\n" +
	"```\n- Added a secret inside a code block\n```\n"

const notesRu = "## Новое\n- Добавлена проверка скорости до Москвы (#182)\n## Исправления\n- Исправлено падение при пустом списке серверов\n"

func releaseList() []subs.Release {
	list := []subs.Release{
		{Version: "v0.2.0", PublishedUnix: 1700000300, En: notesEn, Ru: notesRu},
		{Version: "not a version", PublishedUnix: 1, En: "- Hidden because the version is not one"},
		{Version: "v0.1.9", PublishedUnix: 1700000200, En: "- Only addresses 203.0.113.9 and https://example.com/x here"},
		{Version: "v0.1.8", PublishedUnix: 1700000100, En: "- Smaller things", Zh: "- 速度检查"},
	}
	for i := 7; i >= 1; i-- {
		list = append(list, subs.Release{Version: fmt.Sprintf("v0.1.%d", i), PublishedUnix: int64(1000 + i), En: "- Change " + fmt.Sprint(i)})
	}
	return list
}

// The notes are text only: no link, address, path, name, reference or code; a line that still looks like one is dropped; a release
// with nothing left and a version that is not one are not shown; at most five releases, each in the language of the page.
func TestPageWhatsNewIsPlainText(t *testing.T) {
	_, d, raw := pageWith(t, func(_ *dnsRig, c *subs.Config) { c.Releases = releaseList }, "en")
	list := arr(d["whats_new"])
	if len(list) != 5 {
		t.Fatalf("whats_new has %d releases, want 5: %v", len(list), list)
	}
	first := obj(list[0])
	if first["version"] != "v0.2.0" || first["published_unix"] != float64(1700000300) {
		t.Errorf("newest release = %v", first)
	}
	var got []string
	for _, c := range arr(first["changes"]) {
		got = append(got, obj(c)["kind"].(string)+": "+obj(c)["text"].(string))
	}
	want := []string{
		"new: Added the speed check to Moscow, see the docs",
		"fix: Fixed a crash when the list of servers is empty.",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("v0.2.0 changes = %q\nwant %q", got, want)
	}
	if v := obj(list[1])["version"]; v != "v0.1.8" {
		t.Errorf("second release = %v, want v0.1.8: v0.1.9 had only addresses and the third had a bad version", v)
	}
	whole, _ := json.Marshal(d["whats_new"])
	for _, leak := range []string{"http", "github", "example.com", "203.0.113", "@", "#182", "/etc/", "systemctl", "someone", "3f2a9c1b", "secret", "not a version", "Hidden"} {
		if strings.Contains(string(whole), leak) {
			t.Errorf("whats_new holds %q: %s", leak, whole)
		}
	}
	_ = raw

	_, ru, _ := pageWith(t, func(_ *dnsRig, c *subs.Config) { c.Releases = releaseList }, "ru")
	if c := obj(arr(obj(arr(ru["whats_new"])[0])["changes"])[0]); c["kind"] != "new" || c["text"] != "Добавлена проверка скорости до Москвы" {
		t.Errorf("ru release = %v", c)
	}
	_, tr, _ := pageWith(t, func(_ *dnsRig, c *subs.Config) { c.Releases = releaseList }, "tr")
	if c := obj(arr(obj(arr(tr["whats_new"])[0])["changes"])[0]); !strings.HasPrefix(c["text"].(string), "Added the speed check") {
		t.Errorf("tr reads the English notes, got %v", c)
	}
	_, none, _ := pageWith(t, nil, "en")
	if v, ok := none["whats_new"].([]any); !ok || len(v) != 0 {
		t.Errorf("without releases whats_new = %v, want []", none["whats_new"])
	}
}

// Every new field of the page, taken together: no address of a node, no name or note of it, no id the page does not show already, no
// other person, no field named like a secret.
func newPageOutput(d map[string]any) string {
	out := map[string]any{"announcements": d["announcements"], "whats_new": d["whats_new"], "faq": d["faq"], "server_picker": d["server_picker"]}
	var checks []any
	for _, s := range arr(d["servers"]) {
		checks = append(checks, obj(s)["checks"])
	}
	out["checks"] = checks
	b, _ := json.Marshal(out)
	return string(b)
}

var ipRe = regexp.MustCompile(`\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b|[0-9a-fA-F]{0,4}:[0-9a-fA-F]{0,4}:[0-9a-fA-F:]+`)
var secretFieldRe = regexp.MustCompile(`(?i)"[a-z_]*(url|uri|link|password|secret|private|psk|token|key|conf|settings)[a-z_]*":`)

func TestPageChecksPerServerAndPicker(t *testing.T) {
	nl := allOpen()
	nl.SeenCountry = "NL"
	nl.Ru = pagereach.RuPart
	nl.Services[pagereach.Netflix] = svc(pagereach.Partial, pagereach.DetailOriginalsOnly)
	nl.Services[pagereach.Discord] = svc(pagereach.Closed)
	nl.Services[pagereach.Google] = svc(pagereach.Closed, pagereach.DetailCaptcha)
	nl.SpeedMbit = 0
	nl.SpeedAtUnix = 0
	fr := &fakeReach{nodes: map[string]pagereach.Node{"nod_1": allOpen(), "nod_2": nl}}

	r, d, _ := pageWith(t, func(_ *dnsRig, c *subs.Config) { c.Reach = fr; c.Releases = releaseList }, "ru")
	_, bobTok := r.newUser("bob-private-name", nil)
	_ = bobTok

	de, nlp := serverByID(d, "nod_1"), serverByID(d, "nod_2")
	ck := obj(de["checks"])
	if ck == nil {
		t.Fatalf("de1 has no checks: %v", de)
	}
	if ck["seen_country"] != "DE" || ck["checked_unix"] == float64(0) {
		t.Errorf("de1 checks = %v", ck)
	}
	if len(arr(ck["services"])) != 8 {
		t.Fatalf("services = %v", ck["services"])
	}
	first := obj(arr(ck["services"])[0])
	if first["id"] != "youtube" || first["name"] != "YouTube" || first["state"] != "open" || first["text"] != "Открывается" {
		t.Errorf("first service = %v", first)
	}
	if last := obj(arr(ck["services"])[7]); last["id"] != "google" || last["name"] != "Google без капчи" || last["state"] != "open" {
		t.Errorf("last service = %v", last)
	}
	if s := obj(ck["summary"]); s["kind"] != "all" || s["tone"] != "ok" || s["text"] != "Всё нужное" {
		t.Errorf("de1 summary = %v", s)
	}
	if ru := obj(ck["ru"]); ru["state"] != "ok" || ru["text"] != "Работает" {
		t.Errorf("de1 from Russia = %v", ru)
	}
	if sp := obj(ck["speed"]); sp["state"] != "ok" || sp["mbit_s"] != float64(412) || sp["at_unix"] == float64(0) {
		t.Errorf("de1 speed = %v", sp)
	}

	nk := obj(nlp["checks"])
	if s := obj(nk["summary"]); s["kind"] != "except" || s["tone"] != "warn" || s["text"] != "Кроме Discord, Google без капчи" || strings.Join(strs(s["missing"]), ",") != "discord,google" {
		t.Errorf("nl1 summary = %v", s)
	}
	var netflix, google map[string]any
	for _, s := range arr(nk["services"]) {
		switch obj(s)["id"] {
		case "netflix":
			netflix = obj(s)
		case "google":
			google = obj(s)
		}
	}
	if netflix["state"] != "partial" || netflix["detail"] != "originals_only" || netflix["text"] != "Только свои сериалы" || google["state"] != "closed" || google["detail"] != "captcha" || google["text"] != "С капчей" {
		t.Errorf("nl1 netflix = %v, google = %v", netflix, google)
	}
	if ru := obj(nk["ru"]); ru["state"] != "part" || ru["text"] != "Частично" {
		t.Errorf("nl1 from Russia = %v", ru)
	}
	if sp := obj(nk["speed"]); sp["state"] != "none" || sp["mbit_s"] != float64(0) {
		t.Errorf("nl1 speed = %v", sp)
	}

	// the picker: de1 is online (its agent answers), nl1 is not
	picks := map[string][]string{}
	for _, p := range arr(d["server_picker"]) {
		picks[obj(p)["need"].(string)] = strs(obj(p)["node_ids"])
	}
	if len(picks) != 7 {
		t.Fatalf("picker = %v", d["server_picker"])
	}
	for _, need := range []string{"any", "youtube", "discord", "telegram", "chatgpt", "netflix"} {
		if strings.Join(picks[need], ",") != "nod_1" {
			t.Errorf("picker[%s] = %v, want [nod_1] (nl1 is offline and not reached from Russia everywhere)", need, picks[need])
		}
	}
	if len(picks["ru"]) != 0 {
		t.Errorf("picker[ru] = %v, want none: no server is in Russia", picks["ru"])
	}

	// it is told once for a few minutes, for every page
	_, tok2 := r.newUser("carol", nil)
	before := fr.calls.Load()
	r.page(tok2, "Accept-Language", "en")
	r.page(tok2, "Accept-Language", "en")
	if fr.calls.Load() != before {
		t.Errorf("the source was asked %d more times for pages inside the cache time", fr.calls.Load()-before)
	}

	// everything new in one: no address, name, note, other person or secret-looking field
	out := newPageOutput(d)
	for _, leak := range []string{"de1.example.com", "nl1.example.com", de1Name, nl1Name, nodeNotes, "bob-private-name", "alice", "85000000", "Frankfurt", "Germany"} {
		if strings.Contains(out, leak) {
			t.Errorf("the new output holds %q: %s", leak, out)
		}
	}
	if m := ipRe.FindString(out); m != "" {
		t.Errorf("the new output holds an address: %s", m)
	}
	if m := secretFieldRe.FindString(out); m != "" {
		t.Errorf("the new output has a field named like a secret: %s", m)
	}
}

// A node with no check, a source that fails, and one whose answer says nothing: no checks on the page, and the page itself is served.
func TestPageChecksWithoutData(t *testing.T) {
	empty := pagereach.Node{Services: map[string]pagereach.Service{}, Ru: pagereach.RuUnknown}
	for _, id := range pagereach.Services {
		empty.Services[id] = svc(pagereach.Unknown)
	}
	for name, src := range map[string]*fakeReach{
		"no source":     nil,
		"error":         {err: errors.New("db down at 203.0.113.5")},
		"unknown node":  {nodes: map[string]pagereach.Node{}},
		"nothing fresh": {nodes: map[string]pagereach.Node{"nod_1": empty, "nod_2": empty}},
	} {
		t.Run(name, func(t *testing.T) {
			_, d, raw := pageWith(t, func(_ *dnsRig, c *subs.Config) {
				if src != nil {
					c.Reach = src
				}
			}, "en")
			for _, s := range arr(d["servers"]) {
				if obj(s)["checks"] != nil {
					t.Errorf("%s: checks = %v, want null", name, obj(s)["checks"])
				}
			}
			if p, ok := d["server_picker"].([]any); !ok || len(p) != 0 {
				t.Errorf("%s: server_picker = %v, want []", name, d["server_picker"])
			}
			if len(arr(d["servers"])) != 2 || strings.Contains(raw, "203.0.113.5") {
				t.Errorf("%s: the page is broken or leaks the error of the source", name)
			}
		})
	}
}

// A node whose site check is old says "not checked" for every service (the source leaves them unknown), but its speed and country still
// count while fresh: the summary does not claim anything the services do not.
func TestPageChecksStaleServicesAreNotClaimed(t *testing.T) {
	n := pagereach.Node{Services: map[string]pagereach.Service{}, Ru: pagereach.RuOK, SpeedMbit: 90, SpeedAtUnix: time.Now().Unix(), SeenCountry: "DE"}
	for _, id := range pagereach.Services {
		n.Services[id] = svc(pagereach.Unknown)
	}
	_, d, _ := pageWith(t, func(_ *dnsRig, c *subs.Config) { c.Reach = &fakeReach{nodes: map[string]pagereach.Node{"nod_1": n}} }, "en")
	ck := obj(serverByID(d, "nod_1")["checks"])
	if ck == nil {
		t.Fatal("a fresh speed and country are still told")
	}
	if s := obj(ck["summary"]); s["kind"] != "unknown" || s["text"] != "Not checked yet" {
		t.Errorf("summary = %v, want unknown: nothing about the services is fresh", s)
	}
	for _, s := range arr(ck["services"]) {
		if obj(s)["state"] != "unknown" || obj(s)["text"] != "Not checked" {
			t.Errorf("service %v claims something", s)
		}
	}
	if ck["checked_unix"] != float64(0) {
		t.Errorf("checked_unix = %v, want 0 with no fresh site check", ck["checked_unix"])
	}
}

// The questions are there in every language and finished: no condition left in a text. The user of the rig holds AmneziaVPN keys, so
// the group of keys is there; the one of a user without keys is checked in page_faq_test.go.
func TestPageFAQOnThePage(t *testing.T) {
	for _, lang := range []string{"en", "ru", "zh", "fa", "tr"} {
		_, d, _ := pageWith(t, nil, lang)
		faq := arr(d["faq"])
		if len(faq) != 4 {
			t.Fatalf("%s: %d groups, want 4", lang, len(faq))
		}
		for _, g := range faq {
			items := arr(obj(g)["items"])
			if obj(g)["title"] == "" || len(items) == 0 {
				t.Errorf("%s: group %v is empty", lang, obj(g)["id"])
			}
			for _, it := range items {
				q, a := obj(it)["q"].(string), obj(it)["a"].(string)
				if q == "" || a == "" || strings.ContainsAny(q+a, "{}") {
					t.Errorf("%s: question %v is not finished: %q / %q", lang, obj(it)["id"], q, a)
				}
			}
		}
	}
}
