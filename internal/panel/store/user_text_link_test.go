package store

import "testing"

// What the people's bot may not send, and what it may: a scheme, www., t.me and a bare domain are links (Telegram makes a link of a
// bare domain); a number, a version, an abbreviation, a name of a tool or a file is not.
func TestUserTextHasLink(t *testing.T) {
	for _, s := range []string{
		"see https://example.com", "HTTP://X.IO", "WWW.example", "write t.me/x", "tg://resolve?domain=x",
		"Visit example.com", "visit Example.com tonight", "EXAMPLE.COM", "(example.com)", "example.com/path?x=1", "example.com:8443",
		"sub.example.co.uk", "my-site2.org.", "mail me@example.org", "a.example.com", "Our site: panel.vpn-name.net, thanks",
		"\nexample.com\n", "text вот example.ru", "readme.md", "x.io",
	} {
		if !UserTextHasLink(s) {
			t.Errorf("passes, but is a link: %q", s)
		}
	}
	for _, s := range []string{
		"", "Works tonight: 00:00-02:00", "v2.0", "version 1.2.3 is out", "Node.js", "node.js and app.json, file.tar.gz", "т.е. сегодня", "т.д. и т.п.",
		"e.g. this", "i.e. that", "U.S.A", "5.5 GB", "5.5GB and 3.5mm", "price 5.99USD", "Mr.Smith", "St.Petersburg", "end.Next sentence",
		"tonight. Please", "wait...", "a.b", "1.", ".5", "the end.", "пример.рф", "сайт.example", "snake_case.com_x", "-.com", "a_b.com",
	} {
		if UserTextHasLink(s) {
			t.Errorf("blocked, but is no link: %q", s)
		}
	}
}
