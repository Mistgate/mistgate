package subs

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mistgate/mistgate/internal/panel/pagereach"
)

// "What opens on this server" of the user page: for each of the person's servers what the node checks know (which services open from
// the node's address, whether it is reached from Russia, how fast it is to Moscow), and "which server for Discord" built from the same
// data. It is the same for every person, so it is read once for a node and kept for a few minutes (reachTTL).
//
// What never gets here: the node's address, its name and id beyond what the server list already shows (pageNode.ID), the checks' own
// words and numbers, and anything of another person. A check that is old, failed or never ran says "not checked", never its old answer
// (that is the source's job, internal/panel/nodecheck/pagereach.go; this file only tells it in words).

const (
	reachTTL     = 5 * time.Minute
	reachTimeout = 3 * time.Second
	reachMaxKeep = 2000 // nodes kept; a panel has dozens
)

// pageChecks is what the page tells about one server. null in servers[].checks when nothing fresh is known of the node.
type pageChecks struct {
	// CheckedUnix is when the site check finished (the page says "checked N ago"); 0 when there is no fresh site check.
	CheckedUnix int64 `json:"checked_unix"`
	// SeenCountry is the country the sites see the server in (ISO code), "" when the address databases do not agree; it may differ
	// from the server's own country_code.
	SeenCountry string        `json:"seen_country"`
	Services    []pageService `json:"services"`
	Summary     pageSummary   `json:"summary"`
	RU          pageRU        `json:"ru"`
	Speed       pageSpeed     `json:"speed"`
}

// pageService is one service on one server. State is open | partial | closed | unknown; Detail is "" | originals_only | captcha; Text is the
// state in the language of the page.
type pageService struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	State  string `json:"state"`
	Detail string `json:"detail"`
	Text   string `json:"text"`
}

// pageSummary is the one line a server row folds to. Kind is all | except | ru_only | ru_partial | unknown, Tone ok | warn | ru | unknown;
// Missing lists the ids of the services that do not open (Kind except).
type pageSummary struct {
	Kind    string   `json:"kind"`
	Tone    string   `json:"tone"`
	Text    string   `json:"text"`
	Missing []string `json:"missing"`
}

// pageRU is "from Russia": State is ok | part | bad | unknown.
type pageRU struct {
	State string `json:"state"`
	Text  string `json:"text"`
}

// pageSpeed is the speed to the fleet's node in Moscow, in megabits a second. State is ok | none; MbitS is 0 with none. AtUnix is when it
// was measured.
type pageSpeed struct {
	State  string `json:"state"`
	MbitS  int    `json:"mbit_s"`
	AtUnix int64  `json:"at_unix"`
}

// pagePick is the servers that fit one need of "pick a server": Need is any | youtube | discord | telegram | chatgpt | netflix | ru; NodeIDs
// are the page's servers (pageNode.ID) best first, empty when none fits.
type pagePick struct {
	Need    string   `json:"need"`
	NodeIDs []string `json:"node_ids"`
}

// pickNeeds are the needs of the picker, in the page's order.
var pickNeeds = []string{"any", pagereach.YouTube, pagereach.Discord, pagereach.Telegram, pagereach.ChatGPT, pagereach.Netflix, "ru"}

type checkWords struct {
	open, partial, originals, closed, captcha, unknown string
	all, except, ruOnly, ruPartial, notChecked         string // except has %s for the names
	ruOK, ruPart, ruBad                                string
	google                                             string
}

var checkLang = map[string]checkWords{
	"en": {open: "Opens", partial: "Partly", originals: "Only its own series", closed: "Won't open", captcha: "With a captcha", unknown: "Not checked",
		all: "Everything you need", except: "Except %s", ruOnly: "Russian sites", ruPartial: "Not for every provider", notChecked: "Not checked yet",
		ruOK: "Works", ruPart: "Partly", ruBad: "Poorly", google: "Google without a captcha"},
	"ru": {open: "Открывается", partial: "Частично", originals: "Только свои сериалы", closed: "Не откроется", captcha: "С капчей", unknown: "Не проверено",
		all: "Всё нужное", except: "Кроме %s", ruOnly: "Российские сайты", ruPartial: "Не у всех операторов", notChecked: "Пока не проверено",
		ruOK: "Работает", ruPart: "Частично", ruBad: "Плохо", google: "Google без капчи"},
	"zh": {open: "可以打开", partial: "部分可用", originals: "仅限自制剧", closed: "打不开", captcha: "需要验证码", unknown: "未检测",
		all: "所需服务全部可用", except: "%s 除外", ruOnly: "俄罗斯网站", ruPartial: "并非所有运营商可用", notChecked: "尚未检测",
		ruOK: "可用", ruPart: "部分可用", ruBad: "效果差", google: "Google 无验证码"},
	"fa": {open: "باز می‌شود", partial: "نسبی", originals: "فقط سریال‌های اختصاصی", closed: "باز نمی‌شود", captcha: "با کپچا", unknown: "بررسی نشده",
		all: "همه‌ی موارد لازم", except: "به‌جز %s", ruOnly: "سایت‌های روسی", ruPartial: "نه برای همه‌ی اپراتورها", notChecked: "هنوز بررسی نشده",
		ruOK: "کار می‌کند", ruPart: "نسبی", ruBad: "ضعیف", google: "گوگل بدون کپچا"},
	"tr": {open: "Açılır", partial: "Kısmen", originals: "Yalnızca kendi dizileri", closed: "Açılmaz", captcha: "Captcha ile", unknown: "Denetlenmedi",
		all: "İhtiyacınız olan her şey", except: "%s hariç", ruOnly: "Rus siteleri", ruPartial: "Her operatörde değil", notChecked: "Henüz denetlenmedi",
		ruOK: "Çalışıyor", ruPart: "Kısmen", ruBad: "Kötü", google: "Captcha'sız Google"},
}

func checkWordsOf(lang string) checkWords {
	if w, ok := checkLang[lang]; ok {
		return w
	}
	return checkLang["en"]
}

// serviceName is a service's name on the page: the brands as they are, Google by its words.
func (w checkWords) serviceName(id string) string {
	switch id {
	case pagereach.YouTube:
		return "YouTube"
	case pagereach.Discord:
		return "Discord"
	case pagereach.Telegram:
		return "Telegram"
	case pagereach.ChatGPT:
		return "ChatGPT"
	case pagereach.Netflix:
		return "Netflix"
	case pagereach.Instagram:
		return "Instagram"
	case pagereach.Spotify:
		return "Spotify"
	}
	return w.google
}

func (w checkWords) stateText(s pagereach.Service) string {
	switch {
	case s.State == pagereach.Partial && s.Detail == pagereach.DetailOriginalsOnly:
		return w.originals
	case s.State == pagereach.Partial:
		return w.partial
	case s.State == pagereach.Closed && s.Detail == pagereach.DetailCaptcha:
		return w.captcha
	case s.State == pagereach.Open:
		return w.open
	case s.State == pagereach.Closed:
		return w.closed
	}
	return w.unknown
}

// pageChecksOf tells what the checks know of a node, or nil when they know nothing fresh. own is the server's own country code.
func pageChecksOf(n pagereach.Node, own, lang string) *pageChecks {
	if !n.Checked() {
		return nil
	}
	w := checkWordsOf(lang)
	c := &pageChecks{CheckedUnix: n.SitesAtUnix, SeenCountry: n.SeenCountry, Services: make([]pageService, 0, len(pagereach.Services)),
		Summary: pageSummary{Missing: []string{}}, Speed: pageSpeed{State: "none"}}
	var closed []string
	unknown := 0
	for _, id := range pagereach.Services {
		s, ok := n.Services[id]
		if !ok || s.State == "" {
			s = pagereach.Service{State: pagereach.Unknown}
		}
		c.Services = append(c.Services, pageService{ID: id, Name: w.serviceName(id), State: s.State, Detail: s.Detail, Text: w.stateText(s)})
		switch s.State {
		case pagereach.Closed:
			closed = append(closed, id)
		case pagereach.Unknown:
			unknown++
		}
	}

	c.RU = pageRU{State: n.Ru, Text: w.unknown}
	switch n.Ru {
	case pagereach.RuOK:
		c.RU.Text = w.ruOK
	case pagereach.RuPart:
		c.RU.Text = w.ruPart
	case pagereach.RuBad:
		c.RU.Text = w.ruBad
	default:
		c.RU.State = pagereach.RuUnknown
	}
	if n.SpeedMbit > 0 {
		c.Speed = pageSpeed{State: "ok", MbitS: n.SpeedMbit, AtUnix: n.SpeedAtUnix}
	}

	country := cmp.Or(n.SeenCountry, own)
	switch {
	case country == "RU":
		c.Summary = pageSummary{Kind: "ru_only", Tone: "ru", Text: w.ruOnly, Missing: []string{}}
	case len(closed) > 0:
		names := make([]string, 0, 3)
		for _, id := range closed[:min(len(closed), 3)] {
			names = append(names, w.serviceName(id))
		}
		text := strings.Join(names, ", ")
		if len(closed) > 3 {
			text += "…"
		}
		c.Summary = pageSummary{Kind: "except", Tone: "warn", Text: strings.Replace(w.except, "%s", text, 1), Missing: closed}
	case n.Ru == pagereach.RuPart || n.Ru == pagereach.RuBad:
		c.Summary = pageSummary{Kind: "ru_partial", Tone: "warn", Text: w.ruPartial, Missing: []string{}}
	case unknown == 0:
		c.Summary = pageSummary{Kind: "all", Tone: "ok", Text: w.all, Missing: []string{}}
	default:
		c.Summary = pageSummary{Kind: "unknown", Tone: "unknown", Text: w.notChecked, Missing: []string{}}
	}
	return c
}

// pageServerChecks sets servers[].checks and returns the picker. reach is by node id; a node it has nothing for keeps null.
func pageServerChecks(servers []pageNode, reach map[string]pagereach.Node, lang string) []pagePick {
	picks := []pagePick{}
	known := false
	type cand struct {
		id      string
		country string
		ru      string
		speed   int
		rank    int
		node    pagereach.Node
	}
	var cands []cand
	for i := range servers {
		s := &servers[i]
		n, ok := reach[s.ID]
		if !ok {
			continue
		}
		s.Checks = pageChecksOf(n, s.CountryCode, lang)
		if s.Checks == nil {
			continue
		}
		known = true
		if s.Online {
			cands = append(cands, cand{id: s.ID, country: cmp.Or(n.SeenCountry, s.CountryCode), ru: n.Ru, speed: n.SpeedMbit, rank: i, node: n})
		}
	}
	if !known {
		return picks
	}
	for _, need := range pickNeeds {
		var fit []cand
		for _, c := range cands {
			switch {
			case need == "ru":
				if c.country == "RU" {
					fit = append(fit, c)
				}
			case c.country == "RU" || c.ru == pagereach.RuPart || c.ru == pagereach.RuBad:
			case need == "any", c.node.Services[need].State == pagereach.Open:
				fit = append(fit, c)
			}
		}
		slices.SortStableFunc(fit, func(a, b cand) int {
			if r := cmp.Compare(b2i(b.ru == pagereach.RuOK), b2i(a.ru == pagereach.RuOK)); r != 0 {
				return r
			}
			if r := cmp.Compare(b.speed, a.speed); r != 0 {
				return r
			}
			return cmp.Compare(a.rank, b.rank)
		})
		ids := make([]string, 0, len(fit))
		for _, c := range fit {
			ids = append(ids, c.id)
		}
		picks = append(picks, pagePick{Need: need, NodeIDs: ids})
	}
	return picks
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// reachCache keeps what the node checks said of a node for reachTTL, for every page: it holds nothing of a person.
type reachCache struct {
	mu sync.Mutex
	m  map[string]reachEntry
}

type reachEntry struct {
	at time.Time
	n  pagereach.Node
	ok bool // the source knew the node
}

// reach returns the checks of the nodes by id, asking the source only for the ones it has not read lately. A source that fails or is
// too slow leaves those nodes out: the page shows no checks and goes on.
func (c *common) reach(ctx context.Context, ids []string) map[string]pagereach.Node {
	if c.cfg.Reach == nil || len(ids) == 0 {
		return nil
	}
	now := c.cfg.Now()
	out := make(map[string]pagereach.Node, len(ids))
	var ask []string
	c.reachC.mu.Lock()
	for _, id := range ids {
		if e, ok := c.reachC.m[id]; ok && now.Sub(e.at) < reachTTL {
			if e.ok {
				out[id] = e.n
			}
			continue
		}
		ask = append(ask, id)
	}
	c.reachC.mu.Unlock()
	if len(ask) == 0 {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, reachTimeout)
	defer cancel()
	got, err := c.cfg.Reach.PageReach(ctx, ask)
	if err != nil {
		c.cfg.Log.Warn("read the node checks for the user page", "code", "user_page_reach_failed", "err", err)
		return out
	}
	c.reachC.mu.Lock()
	defer c.reachC.mu.Unlock()
	if c.reachC.m == nil || len(c.reachC.m) > reachMaxKeep {
		c.reachC.m = map[string]reachEntry{}
	}
	for _, id := range ask {
		n, ok := got[id]
		c.reachC.m[id] = reachEntry{at: now, n: n, ok: ok}
		if ok {
			out[id] = n
		}
	}
	return out
}
