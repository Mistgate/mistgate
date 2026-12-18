package nodecheck

import (
	"bufio"
	"bytes"
	"errors"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// loadFixture reads testdata/<name>.txt: "HTTP <status>", header lines, a blank line, the body. The answers are real ones, with
// the address, place and token of the machine they were taken on replaced (testdata/README.md). An X-Final-URL header names the
// URL the answer came from.
func loadFixture(t *testing.T, name string) Response {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	head, body, ok := bytes.Cut(raw, []byte("\n\n"))
	if !ok {
		t.Fatalf("%s: no blank line after the headers", name)
	}
	sc := bufio.NewScanner(bytes.NewReader(head))
	if !sc.Scan() || !strings.HasPrefix(sc.Text(), "HTTP ") {
		t.Fatalf("%s: no status line", name)
	}
	status, err := strconv.Atoi(strings.TrimPrefix(sc.Text(), "HTTP "))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	r := Response{Status: status, Header: http.Header{}, Body: body}
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), ": ")
		if k == "X-Final-URL" {
			r.URL = v
			continue
		}
		r.Header.Add(k, v)
	}
	return r
}

func sourceByID(t *testing.T, id string) Source {
	t.Helper()
	s, ok := lookup(table, id)
	if !ok {
		t.Fatalf("no source %q", id)
	}
	return s
}

// Every parser reads the fixture of its source's real answer.
func TestParsersReadTheRealAnswers(t *testing.T) {
	for _, tc := range []struct {
		id, fixture string
		want        Reading
	}{
		{"cloudflare", "cloudflare", Reading{Country: "TR", Egress: netip.MustParseAddr("203.0.113.77")}},
		{"ipinfo", "ipinfo", Reading{Country: "TR"}},
		{"ipwho_is", "ipwho_is", Reading{Country: "TR"}},
		{"country_is", "country_is", Reading{Country: "TR"}},
		{"geojs", "geojs", Reading{Country: "TR"}},
		{"ipapi_co", "ipapi_co", Reading{Country: "TR"}},
		{"ip_api", "ip_api", Reading{Country: "TR", Anon: No}},
		{"ipquery", "ipquery", Reading{Country: "TR", Anon: No}},
		{"ip2location_io", "ip2location_io", Reading{Country: "MY"}},
		{"google", "google", Reading{Country: "TR"}},
		{"youtube", "youtube", Reading{Country: "TR"}},
		{"apple", "apple", Reading{Country: "TR"}},
		{"steam", "steam", Reading{Country: "TR"}},
		{"ookla", "ookla", Reading{Country: "TR"}},
		{"jetbrains", "jetbrains", Reading{Country: "TR"}},
		{"bing", "bing", Reading{Country: "TR"}},
		{"search_captcha", "search_captcha", Reading{Value: No}},
		{"youtube_premium", "youtube_premium", Reading{Value: Yes}},
		{"youtube_music", "youtube_music", Reading{Value: Yes}},
		{"chatgpt", "chatgpt", Reading{Value: Yes}},
		{"reddit_guest", "reddit_guest", Reading{Value: Yes}},
	} {
		t.Run(tc.id, func(t *testing.T) {
			got, err := sourceByID(t, tc.id).parse(loadFixture(t, tc.fixture))
			if err != nil || got != tc.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

// Every source of the table has a parser or a runner and a fixture of a real answer; a source without one is not in the table.
func TestEverySourceHasAFixture(t *testing.T) {
	for _, s := range table {
		if s.parse == nil && s.run == nil {
			t.Errorf("%s: no parser", s.ID)
		}
		if s.run != nil { // netflix: two pages, each with a fixture
			for _, f := range []string{"netflix_originals", "netflix_full"} {
				if _, err := os.Stat(filepath.Join("testdata", f+".txt")); err != nil {
					t.Errorf("%s: %v", s.ID, err)
				}
			}
			continue
		}
		if _, err := os.Stat(filepath.Join("testdata", s.ID+".txt")); err != nil {
			t.Errorf("%s: no fixture: %v", s.ID, err)
		}
		if strings.HasPrefix(s.URL, "http://") != s.Plain {
			t.Errorf("%s: plain http only for a source marked Plain", s.ID)
		}
	}
	if table[0].ID != Canary {
		t.Error("the canary is asked first")
	}
	got := map[string]bool{}
	for _, in := range Sources() {
		got[in.ID] = true
	}
	if len(got) != len(table) {
		t.Errorf("Sources lists %d of %d ids", len(got), len(table))
	}
}

// The netflix titles map to the three values, and the fixtures of both titles are pages that open.
func TestNetflixValues(t *testing.T) {
	for _, f := range []string{"netflix_originals", "netflix_full"} {
		if r := loadFixture(t, f); r.Status != 200 || !strings.Contains(r.URL, "/title/") {
			t.Errorf("%s: %+v", f, r)
		}
	}
	for _, tc := range []struct {
		original, licensed bool
		want               string
		bad                bool
	}{{true, true, Yes, false}, {true, false, OriginalsOnly, false}, {false, false, No, false}, {false, true, "", true}} {
		got, err := netflixValue(tc.original, tc.licensed)
		if got.Value != tc.want || (err != nil) != tc.bad {
			t.Errorf("%v/%v: %+v, %v", tc.original, tc.licensed, got, err)
		}
	}
}

// Hostile or changed answers are never a country: HTML in place of JSON, three letters, control characters, a lower-case code, an
// empty body, the "unknown" codes. A limit is a limit, whatever the body says.
func TestParsersRefuseWhatIsNotTheAnswer(t *testing.T) {
	ok := func(body string) Response { return Response{Status: 200, Header: http.Header{}, Body: []byte(body)} }
	bad := []string{
		`<html><body>Just a moment...</body></html>`, ``, `{"country":"ZZZ"}`, `{"country":"tr"}`, `{"country":"T\u0000"}`,
		"{\"country\":\"T\nR\"}", `{"country":"XX"}`, `{"country":null}`, `{"country":["TR"]}`, `[]`, "loc=TR\x00",
	}
	for _, id := range []string{"ipinfo", "country_is", "geojs", "ipwho_is", "ipapi_co", "ip_api", "ipquery", "ip2location_io", "ookla", "jetbrains", "apple", "google", "youtube", "bing", "steam", "cloudflare"} {
		s := sourceByID(t, id)
		for _, body := range bad {
			if got, err := s.parse(ok(body)); !errors.Is(err, errParser) || got != (Reading{}) {
				t.Errorf("%s on %q: %+v, %v", id, body, got, err)
			}
		}
		for _, status := range []int{403, 429} {
			if _, err := s.parse(Response{Status: status, Body: []byte(`{"country":"NL"}`)}); !errors.Is(err, errLimited) {
				t.Errorf("%s on %d: %v", id, status, err)
			}
		}
		if _, err := s.parse(Response{Status: 404, Body: []byte(`{"country":"NL"}`)}); !errors.Is(err, errParser) {
			t.Errorf("%s on 404: %v", id, err)
		}
	}
	// the canary needs a loc line
	if _, err := parseCloudflare(ok("fl=1\nip=203.0.113.1\n")); !errors.Is(err, errParser) {
		t.Errorf("a trace without loc: %v", err)
	}
	// the rate-limit answers of the services that answer them with a 200
	for _, tc := range []struct {
		id, body string
	}{{"ipwho_is", `{"success":false,"message":"You've hit the monthly limit"}`}, {"ipapi_co", `{"error":true,"reason":"RateLimited"}`}} {
		if _, err := sourceByID(t, tc.id).parse(ok(tc.body)); !errors.Is(err, errLimited) {
			t.Errorf("%s: %v", tc.id, err)
		}
	}
	// IP2Location.io answers the end of its keyless daily quota with a 429 and error 10007
	if _, err := parseIP2LocationIO(Response{Status: 429, Body: []byte(`{"error":{"error_code":10007,"error_message":"(For Keyless API) Daily quota exceeded. Sign up for a free API key at https://www.ip2location.io to get higher quota."}}`)}); !errors.Is(err, errLimited) {
		t.Errorf("ip2location_io quota: %v", err)
	}
	if _, err := parseIPAPI(ok(`{"status":"fail","message":"reserved range"}`)); !errors.Is(err, errParser) {
		t.Errorf("ip_api fail: %v", err)
	}
	if _, err := parseIP2LocationIO(ok(`{"error":{"error_code":10000,"error_message":"Invalid API key."}}`)); !errors.Is(err, errParser) {
		t.Errorf("ip2location_io error: %v", err)
	}
}

// ipquery says what the address is, too: vpn, proxy and Tor, data centre, mobile.
func TestIPQueryReputation(t *testing.T) {
	for body, want := range map[string]Reading{
		`{"location":{"country_code":"NL"},"risk":{"is_vpn":true}}`:                      {Country: "NL", Anon: Yes},
		`{"location":{"country_code":"NL"},"risk":{"is_tor":true,"is_datacenter":true}}`: {Country: "NL", Anon: Yes, Type: "hosting"},
		`{"location":{"country_code":"NL"},"risk":{"is_proxy":true}}`:                    {Country: "NL", Anon: Yes},
		`{"location":{"country_code":"NL"},"risk":{"is_mobile":true}}`:                   {Country: "NL", Anon: No, Type: "mobile"},
		`{"location":{"country_code":"NL"}}`:                                             {Country: "NL"},
	} {
		got, err := parseIPQuery(Response{Status: 200, Body: []byte(body)})
		if err != nil || got != want {
			t.Errorf("%s: %+v, %v; want %+v", body, got, err, want)
		}
	}
}

// IP2Location.io is read for the country only: its proxy flag is not used, so an answer never claims anything about it.
func TestIP2LocationIOCountryOnly(t *testing.T) {
	for body, want := range map[string]Reading{
		`{"country_code":"NL","is_proxy":true}`:  {Country: "NL"},
		`{"country_code":"NL","is_proxy":false}`: {Country: "NL"},
		`{"country_code":"NL"}`:                  {Country: "NL"},
		`{"country_code":"-","is_proxy":false}`:  {},
	} {
		got, err := parseIP2LocationIO(Response{Status: 200, Body: []byte(body)})
		if want == (Reading{}) {
			if !errors.Is(err, errParser) {
				t.Errorf("%s: %+v, %v; want parser_broken", body, got, err)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("%s: %+v, %v; want %+v", body, got, err, want)
		}
	}
}

// ip-api says what the address is: proxy, hosting, mobile.
func TestIPAPIReputation(t *testing.T) {
	got, err := parseIPAPI(Response{Status: 200, Body: []byte(`{"status":"success","countryCode":"NL","proxy":true,"hosting":true,"mobile":false}`)})
	if err != nil || got.Anon != Yes || got.Type != "hosting" {
		t.Fatalf("%+v, %v", got, err)
	}
	got, _ = parseIPAPI(Response{Status: 200, Body: []byte(`{"status":"success","countryCode":"NL","proxy":false,"hosting":false,"mobile":true}`)})
	if got.Anon != No || got.Type != "mobile" {
		t.Fatalf("%+v", got)
	}
	got, _ = parseIPAPI(Response{Status: 200, Body: []byte(`{"status":"success","countryCode":"NL"}`)})
	if got.Anon != "" || got.Type != "" {
		t.Fatalf("no fields, no claim: %+v", got)
	}
}

// The flags' refusals are answers: a captcha, a region wall, a network block. Their negative sides are made up from what these
// services are known to say (the fixtures are the answers of a country where they work), so they are written here, not in testdata.
func TestFlagParsers(t *testing.T) {
	r := func(status int, url, body string) Response {
		return Response{Status: status, Header: http.Header{}, URL: url, Body: []byte(body)}
	}
	cases := []struct {
		name  string
		parse func(Response) (Reading, error)
		in    Response
		want  string
		err   error
	}{
		{"captcha by 429", parseSearchCaptcha, r(429, "https://www.google.com/sorry/index?continue=x", "<html>unusual traffic from your computer network</html>"), Yes, nil},
		{"captcha by redirect", parseSearchCaptcha, r(200, "https://www.google.com/sorry/index", "x"), Yes, nil},
		{"captcha by 403", parseSearchCaptcha, r(403, "https://www.google.com/search", "no"), "", errLimited},
		{"search page changed", parseSearchCaptcha, r(200, "https://www.google.com/search", "<html></html>"), "", errParser},
		{"premium wall", parseYouTubeFlag(`"GL":"[A-Z]{2}"`), r(200, "", `<p>YouTube Premium is not available in your country</p> "GL":"RU"`), No, nil},
		{"music wall", parseYouTubeFlag(`WEB_REMIX`), r(200, "", `<p>YouTube Music isn’t available in your country yet</p>`), No, nil},
		{"premium changed", parseYouTubeFlag(`"GL":"[A-Z]{2}"`), r(200, "", `<html>hello</html>`), "", errParser},
		{"premium limited", parseYouTubeFlag(`"GL":"[A-Z]{2}"`), r(429, "", ``), "", errLimited},
		{"chatgpt unsupported", parseChatGPT, r(403, "", `{"error":{"code":"unsupported_country","message":"Country, region, or territory not supported"}}`), No, nil},
		{"chatgpt blocked", parseChatGPT, r(403, "", `<html>Attention Required! | Cloudflare</html>`), "", errLimited},
		{"chatgpt changed", parseChatGPT, r(200, "", `{}`), "", errParser},
		{"reddit blocked", parseReddit, r(403, "", `<h1>whoa there, pardner!</h1> you've been blocked by network security.`), No, nil},
		{"reddit 403", parseReddit, r(403, "", `forbidden`), "", errLimited},
		{"reddit changed", parseReddit, r(200, "", `<html></html>`), "", errParser},
		{"reddit limited", parseReddit, r(429, "", ``), "", errLimited},
	}
	for _, tc := range cases {
		got, err := tc.parse(tc.in)
		if !errors.Is(err, tc.err) || got.Value != tc.want {
			t.Errorf("%s: %+v, %v", tc.name, got, err)
		}
	}
}
