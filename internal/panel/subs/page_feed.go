package subs

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/instance"
	"github.com/mistgate/mistgate/internal/panel/pagereach"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// What the user page gets besides the person's own data: the owner's announcements, the panel's "What's new" and the checks of the
// servers. All of it is the same for every person, so it is read once and kept for a short while; none of it holds anything of a person.

const (
	announcementsTTL  = 15 * time.Second // an edit of the owner shows within this
	newsTTL           = 10 * time.Minute
	pageAnnouncements = 20 // on the page; the owner may keep more
)

// pageAnnouncement is one announcement of the page, in the language of the page: pinned ones come first, then the newest. Tag is one of
// AnnouncementTags; Text is plain text, "" when the owner wrote a title only.
type pageAnnouncement struct {
	ID       string `json:"id"`
	DateUnix int64  `json:"date_unix"`
	Tag      string `json:"tag"`
	Pinned   bool   `json:"pinned"`
	Title    string `json:"title"`
	Text     string `json:"text"`
}

// pageExtras is what writePage reads once per request for buildPageData.
type pageExtras struct {
	Announcements []pageAnnouncement
	WhatsNew      []pageRelease
	Reach         map[string]pagereach.Node
}

type feedCache struct {
	mu   sync.Mutex
	ann  []store.Announcement
	annT time.Time
	annK bool
	annR time.Time // no read before it: the last one failed
	news map[string]newsEntry
}

type newsEntry struct {
	at   time.Time
	list []pageRelease
}

// announcements lists the announcements that are on now, in the language of the page; the store read is reused for announcementsTTL.
func (c *common) announcements(ctx context.Context, lang string, now time.Time) []pageAnnouncement {
	out := []pageAnnouncement{}
	if c.cfg.Announcements == nil {
		return out
	}
	c.feed.mu.Lock()
	if (!c.feed.annK || now.Sub(c.feed.annT) >= announcementsTTL) && !c.cfg.Now().Before(c.feed.annR) {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockedReadTimeout)
		rows, err := c.cfg.Announcements(rctx)
		cancel()
		if err != nil {
			c.feed.annR = c.cfg.Now().Add(lockedReadRetry)
			c.cfg.Log.Warn("read announcements for the user page", "code", "user_page_announcements_failed", "err", err)
		} else {
			c.feed.ann, c.feed.annT, c.feed.annK = rows, now, true
		}
	}
	rows := c.feed.ann
	c.feed.mu.Unlock()
	for _, a := range rows {
		if a.EndsUnix != 0 && a.EndsUnix <= now.Unix() {
			continue
		}
		title, text := pickLang(a.Titles, lang), pickLang(a.Texts, lang)
		if title == "" {
			continue
		}
		out = append(out, pageAnnouncement{ID: a.ID, DateUnix: a.DateUnix, Tag: a.Tag, Pinned: a.Pinned, Title: title, Text: text})
	}
	slices.SortStableFunc(out, func(a, b pageAnnouncement) int {
		switch {
		case a.Pinned != b.Pinned:
			if a.Pinned {
				return -1
			}
			return 1
		case a.DateUnix != b.DateUnix:
			if a.DateUnix > b.DateUnix {
				return -1
			}
			return 1
		}
		return 0
	})
	if len(out) > pageAnnouncements {
		out = out[:pageAnnouncements]
	}
	return out
}

// pickLang is the text in the page's language, else English, else Russian (the panel's first languages), else any one of the others
// in the order of instance.Languages. "" when there is none. A text for the title and one for the body are picked apart: a title may
// be in a language the body is not.
func pickLang(m map[string]string, lang string) string {
	for _, l := range []string{lang, "en", "ru"} {
		if m[l] != "" {
			return m[l]
		}
	}
	for _, l := range instance.Languages {
		if m[l] != "" {
			return m[l]
		}
	}
	return ""
}

// whatsNew is the page's "What's new" in one language; the cleaning is reused for newsTTL.
func (c *common) whatsNew(lang string, now time.Time) []pageRelease {
	if c.cfg.Releases == nil {
		return []pageRelease{}
	}
	c.feed.mu.Lock()
	defer c.feed.mu.Unlock()
	if e, ok := c.feed.news[lang]; ok && now.Sub(e.at) < newsTTL {
		return e.list
	}
	if c.feed.news == nil {
		c.feed.news = map[string]newsEntry{}
	}
	list := pageWhatsNew(c.cfg.Releases(), lang)
	c.feed.news[lang] = newsEntry{at: now, list: list}
	return list
}

// extras reads what is shared by every page of a request for the person v.
func (c *common) extras(ctx context.Context, v access.SubView, lang string, now time.Time) pageExtras {
	ids := make([]string, 0, len(v.Nodes))
	for _, n := range v.Nodes {
		ids = append(ids, n.ID)
	}
	return pageExtras{Announcements: c.announcements(ctx, lang, now), WhatsNew: c.whatsNew(lang, now), Reach: c.reach(ctx, ids)}
}
