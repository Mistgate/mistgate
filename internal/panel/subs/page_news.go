package subs

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mistgate/mistgate/internal/logscrub"
)

// "What's new" on the user page: the versions and short notes of the panel's own release notes (the ones the Updates screen of the
// admin shows). A person reads text, so this keeps text only: no link, no address, no path, no name of a person, no number of a
// pull request. A line that still looks like one of those after cleaning is dropped, not shortened: a half-cleaned address is still an
// address. The notes come from GitHub, unsigned, so nothing here is trusted: the result is capped in releases, lines and length.

// Release is one release of the panel, as the Releases hook gives it: the version, when it was published and its description in the
// three languages the release notes have (markdown, as written on GitHub). The hook returns the releases the running panel has
// already reached, newest first.
type Release struct {
	Version       string
	PublishedUnix int64
	En, Ru, Zh    string
}

const (
	newsReleases   = 5   // releases on the page
	newsChanges    = 6   // lines per release
	newsLineRunes  = 160 // longest line
	newsTitleRunes = 100
)

// pageRelease is one release of the page's "What's new".
type pageRelease struct {
	Version       string       `json:"version"`
	PublishedUnix int64        `json:"published_unix"`
	Title         string       `json:"title"`
	Changes       []pageChange `json:"changes"`
}

// pageChange is one line of a release; Kind is "new" | "chg" | "fix".
type pageChange struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

var (
	newsBullet   = regexp.MustCompile(`^\s{0,3}(?:[-*+]|\d{1,2}[.)])\s+(.*)$`)
	newsHeading  = regexp.MustCompile(`^\s{0,3}#{1,6}\s*(.*?)\s*#*\s*$`)
	newsImage    = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	newsLink     = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	newsURL      = regexp.MustCompile(`(?i)\b(?:https?://|www\.)\S+`)
	newsCode     = regexp.MustCompile("`([^`]*)`")
	newsWord     = regexp.MustCompile(`^[\w-]{1,30}$`)
	newsAuthor   = regexp.MustCompile(`(?i)\s+by\s+@[\w-]+`)
	newsMention  = regexp.MustCompile(`@[\w-]+`)
	newsPRRef    = regexp.MustCompile(`\(?\s*(?:in\s+)?(?:#|GH-)\d+\s*\)?`)
	newsHash     = regexp.MustCompile(`\b[0-9a-f]{7,40}\b`)
	newsEmphasis = regexp.MustCompile(`\*\*|__|~~`)
	newsPath     = regexp.MustCompile(`(?:^|[\s(])(?:~|\.{1,2})?/[\w.-]+|[A-Za-z]:\\`)
	newsKindNew  = regexp.MustCompile(`(?i)\b(new|add(?:ed)?|feature|features)\b|нов|добав|新|增加`)
	newsKindFix  = regexp.MustCompile(`(?i)\b(fix(?:es|ed)?|bug|bugs)\b|исправ|ошибк|修复|修正`)
)

// fileWins are the endings that are a top-level domain and also what a file is called (see logscrub.HostsKnownTLD): in a release note
// "config.sh" is a file, and "app.js" too.
var newsFileWins = []string{"zip", "py", "sh", "js", "md", "pl", "rs", "cc", "so", "mov", "ps", "exe", "pm"}

// pageWhatsNew turns the releases into the page's list in one language: the newest releases first, each with its cleaned lines, a
// release without a line left is dropped.
func pageWhatsNew(rels []Release, lang string) []pageRelease {
	out := []pageRelease{}
	for _, r := range rels {
		if len(out) == newsReleases {
			break
		}
		if !validVersionText(r.Version) {
			continue
		}
		title, changes := cleanNotes(releaseBody(r, lang))
		if len(changes) == 0 {
			continue
		}
		out = append(out, pageRelease{Version: r.Version, PublishedUnix: r.PublishedUnix, Title: title, Changes: changes})
	}
	return out
}

// validVersionText: a version is shown as it is, so it must look like one (v1.2.3, 1.2.3-rc.1) and nothing else.
var versionText = regexp.MustCompile(`^v?\d{1,4}\.\d{1,4}\.\d{1,4}(?:-[0-9A-Za-z.]{1,20})?$`)

func validVersionText(v string) bool { return versionText.MatchString(v) }

// releaseBody picks the description in the page's language: ru and zh have their own, every other language reads the English one; a
// language the release has no text in falls back to the others (the text is read, not matched).
func releaseBody(r Release, lang string) string {
	order := []string{r.En, r.Ru, r.Zh}
	switch lang {
	case "ru":
		order = []string{r.Ru, r.En, r.Zh}
	case "zh":
		order = []string{r.Zh, r.En, r.Ru}
	}
	for _, b := range order {
		if strings.TrimSpace(b) != "" {
			return b
		}
	}
	return ""
}

// cleanNotes reads one description: a heading names the kind of the bullets under it, the first plain line before any bullet is the
// title.
func cleanNotes(body string) (title string, changes []pageChange) {
	changes = []pageChange{}
	kind := "chg"
	fence := false
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = !fence
			continue
		}
		if fence || t == "" {
			continue
		}
		if m := newsHeading.FindStringSubmatch(line); m != nil {
			switch h := m[1]; {
			case newsKindFix.MatchString(h):
				kind = "fix"
			case newsKindNew.MatchString(h):
				kind = "new"
			default:
				kind = "chg"
			}
			continue
		}
		if m := newsBullet.FindStringSubmatch(line); m != nil {
			if text := cleanNoteLine(m[1], newsLineRunes); text != "" && len(changes) < newsChanges {
				changes = append(changes, pageChange{Kind: kind, Text: text})
			}
			continue
		}
		if title == "" && len(changes) == 0 {
			title = cleanNoteLine(t, newsTitleRunes)
		}
	}
	return title, changes
}

// cleanNoteLine is one line of a note with the links, addresses and references taken out; "" when what is left is not safe to show.
func cleanNoteLine(s string, max int) string {
	s = newsImage.ReplaceAllString(s, "")
	s = newsLink.ReplaceAllString(s, "$1")
	s = newsURL.ReplaceAllString(s, "")
	odd := false
	s = newsCode.ReplaceAllStringFunc(s, func(m string) string {
		in := m[1 : len(m)-1]
		if !newsWord.MatchString(in) { // a command, a path, an address, a file: the line is about something that is not for the page
			odd = true
		}
		return in
	})
	if odd {
		return ""
	}
	s = newsAuthor.ReplaceAllString(s, "")
	s = newsMention.ReplaceAllString(s, "")
	s = newsPRRef.ReplaceAllString(s, "")
	s = newsHash.ReplaceAllStringFunc(s, func(m string) string {
		if strings.ContainsAny(m, "0123456789") {
			return ""
		}
		return m
	})
	s = newsEmphasis.ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)), " ")
	s = strings.Trim(s, " -:;,|*")
	if utf8.RuneCountInString(s) < 3 || strings.Contains(s, "@") || newsPath.MatchString(s) ||
		logscrub.Addrs(s) != s || logscrub.HostsKnownTLD(s, newsFileWins...) != s {
		return ""
	}
	if utf8.RuneCountInString(s) > max {
		r := []rune(s)[:max]
		s = strings.TrimRight(string(r), " ,.;:") + "…"
	}
	return s
}
