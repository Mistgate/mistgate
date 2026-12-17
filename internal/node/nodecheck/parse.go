package nodecheck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

// Response is what a source answered, after the redirects the client followed.
type Response struct {
	Status int
	Header http.Header
	Body   []byte // at most maxBody bytes
	URL    string // where the answer came from (the last URL of a redirect chain)
}

var (
	errParser  = errors.New("parser_broken")
	errLimited = errors.New("limited")
)

// validCountry is an ISO 3166-1 alpha-2 code a source can vote for: two capital letters, and not the "unknown" codes some services
// answer with.
func validCountry(s string) bool { return countryRE.MatchString(s) && s != "XX" && s != "ZZ" }

// gate is the check every parser starts with: 429 and 403 are a limit, any other status but a 2xx is not the answer it was.
func gate(r Response) error {
	switch {
	case r.Status == http.StatusTooManyRequests || r.Status == http.StatusForbidden:
		return errLimited
	case r.Status < 200 || r.Status > 299:
		return errParser
	}
	return nil
}

func countryOf(code string) (Reading, error) {
	if !validCountry(code) {
		return Reading{}, errParser
	}
	return Reading{Country: code}, nil
}

func parseCloudflare(r Response) (Reading, error) {
	if err := gate(r); err != nil {
		return Reading{}, err
	}
	var rd Reading
	found := false
	for _, line := range strings.Split(string(r.Body), "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "loc="); ok {
			if !validCountry(v) {
				return Reading{}, errParser
			}
			rd.Country, found = v, true
		} else if v, ok := strings.CutPrefix(line, "ip="); ok {
			if a, err := netip.ParseAddr(v); err == nil {
				rd.Egress = a.Unmap()
			}
		}
	}
	if !found {
		return Reading{}, errParser
	}
	return rd, nil
}

// parseJSONCountry reads one string field of a JSON object as a country.
func parseJSONCountry(field string) func(Response) (Reading, error) {
	return func(r Response) (Reading, error) {
		if err := gate(r); err != nil {
			return Reading{}, err
		}
		var m map[string]any
		if json.Unmarshal(r.Body, &m) != nil {
			return Reading{}, errParser
		}
		s, _ := m[field].(string)
		return countryOf(s)
	}
}

func parseIPWho(r Response) (Reading, error) {
	if err := gate(r); err != nil {
		return Reading{}, err
	}
	var m struct {
		Success     bool   `json:"success"`
		Message     string `json:"message"`
		CountryCode string `json:"country_code"`
	}
	if json.Unmarshal(r.Body, &m) != nil {
		return Reading{}, errParser
	}
	if !m.Success {
		if msg := strings.ToLower(m.Message); strings.Contains(msg, "limit") || strings.Contains(msg, "rate") {
			return Reading{}, errLimited
		}
		return Reading{}, errParser
	}
	return countryOf(m.CountryCode)
}

func parseIPAPICo(r Response) (Reading, error) {
	if err := gate(r); err != nil {
		return Reading{}, err
	}
	var m struct {
		Error       bool   `json:"error"`
		Reason      string `json:"reason"`
		CountryCode string `json:"country_code"`
	}
	if json.Unmarshal(r.Body, &m) != nil {
		return Reading{}, errParser
	}
	if m.Error {
		if strings.Contains(strings.ToLower(m.Reason), "limit") {
			return Reading{}, errLimited
		}
		return Reading{}, errParser
	}
	return countryOf(m.CountryCode)
}

// parseIPQuery reads api.ipquery.io: the country, and its risk flags (vpn, proxy, Tor, data centre, mobile).
func parseIPQuery(r Response) (Reading, error) {
	if err := gate(r); err != nil {
		return Reading{}, err
	}
	var m struct {
		Location struct {
			CountryCode string `json:"country_code"`
		} `json:"location"`
		Risk *struct {
			Mobile     bool `json:"is_mobile"`
			VPN        bool `json:"is_vpn"`
			Tor        bool `json:"is_tor"`
			Proxy      bool `json:"is_proxy"`
			Datacenter bool `json:"is_datacenter"`
		} `json:"risk"`
	}
	if json.Unmarshal(r.Body, &m) != nil {
		return Reading{}, errParser
	}
	rd, err := countryOf(m.Location.CountryCode)
	if err != nil {
		return rd, err
	}
	if k := m.Risk; k != nil {
		rd.Anon = No
		if k.VPN || k.Tor || k.Proxy {
			rd.Anon = Yes
		}
		switch {
		case k.Datacenter:
			rd.Type = "hosting"
		case k.Mobile:
			rd.Type = "mobile"
		}
	}
	return rd, nil
}

// parseIP2LocationIO reads api.ip2location.io without a key: the country, and its proxy flag. The keyless answer is limited to
// 1,000 lookups a day for an address, which is far above what a node check asks; past it the service answers with an error.
func parseIP2LocationIO(r Response) (Reading, error) {
	if err := gate(r); err != nil {
		return Reading{}, err
	}
	var m struct {
		CountryCode string `json:"country_code"`
		Proxy       *bool  `json:"is_proxy"`
		Error       *struct {
			Message string `json:"error_message"`
		} `json:"error"`
	}
	if json.Unmarshal(r.Body, &m) != nil {
		return Reading{}, errParser
	}
	if m.Error != nil {
		if msg := strings.ToLower(m.Error.Message); strings.Contains(msg, "limit") || strings.Contains(msg, "quota") || strings.Contains(msg, "insufficient") {
			return Reading{}, errLimited
		}
		return Reading{}, errParser
	}
	rd, err := countryOf(m.CountryCode)
	if err != nil {
		return rd, err
	}
	if m.Proxy != nil {
		rd.Anon = No
		if *m.Proxy {
			rd.Anon = Yes
		}
	}
	return rd, nil
}

// parseIPAPI reads ip-api.com: the country, and what it says of the address (proxy, hosting, mobile).
func parseIPAPI(r Response) (Reading, error) {
	if err := gate(r); err != nil {
		return Reading{}, err
	}
	var m struct {
		Status      string `json:"status"`
		Message     string `json:"message"`
		CountryCode string `json:"countryCode"`
		Proxy       *bool  `json:"proxy"`
		Hosting     *bool  `json:"hosting"`
		Mobile      *bool  `json:"mobile"`
	}
	if json.Unmarshal(r.Body, &m) != nil || m.Status != "success" {
		return Reading{}, errParser
	}
	rd, err := countryOf(m.CountryCode)
	if err != nil {
		return rd, err
	}
	if m.Proxy != nil {
		rd.Anon = No
		if *m.Proxy {
			rd.Anon = Yes
		}
	}
	switch {
	case m.Hosting != nil && *m.Hosting:
		rd.Type = "hosting"
	case m.Mobile != nil && *m.Mobile:
		rd.Type = "mobile"
	}
	return rd, nil
}

func parseApple(r Response) (Reading, error) {
	if err := gate(r); err != nil {
		return Reading{}, err
	}
	return countryOf(strings.TrimSpace(string(r.Body)))
}

// parseSteam reads the steamCountry cookie of the store ("TR|<hash>", percent-encoded).
func parseSteam(r Response) (Reading, error) {
	if err := gate(r); err != nil {
		return Reading{}, err
	}
	for _, c := range (&http.Response{Header: r.Header}).Cookies() {
		if c.Name != "steamCountry" {
			continue
		}
		v, err := url.QueryUnescape(c.Value)
		if err != nil {
			return Reading{}, errParser
		}
		code, _, _ := strings.Cut(v, "|")
		return countryOf(code)
	}
	return Reading{}, errParser
}

func parseOokla(r Response) (Reading, error) {
	if err := gate(r); err != nil {
		return Reading{}, err
	}
	var m struct {
		Location struct {
			CountryCode string `json:"countryCode"`
		} `json:"location"`
	}
	if json.Unmarshal(r.Body, &m) != nil {
		return Reading{}, errParser
	}
	return countryOf(m.Location.CountryCode)
}

// parseRegexp reads the country a page carries as a quoted marker; the pattern has one group, the code.
func parseRegexp(pattern string) func(Response) (Reading, error) {
	re := regexp.MustCompile(pattern)
	return func(r Response) (Reading, error) {
		if err := gate(r); err != nil {
			return Reading{}, err
		}
		m := re.FindSubmatch(r.Body)
		if m == nil {
			return Reading{}, errParser
		}
		return countryOf(string(m[1]))
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// flags

// parseSearchCaptcha: Google answers a search from an address it distrusts with a redirect to /sorry/ and a 429; from one it
// trusts, with a page of its own.
func parseSearchCaptcha(r Response) (Reading, error) {
	body := bytes.ToLower(r.Body)
	if r.Status == http.StatusTooManyRequests || strings.Contains(r.URL, "/sorry/") ||
		bytes.Contains(body, []byte("/sorry/index")) || bytes.Contains(body, []byte("unusual traffic")) {
		return Reading{Value: Yes}, nil // a captcha: yes
	}
	if r.Status == http.StatusOK && bytes.Contains(body, []byte("window.google")) {
		return Reading{Value: No}, nil
	}
	if r.Status == http.StatusForbidden {
		return Reading{}, errLimited
	}
	return Reading{}, errParser
}

var notAvailable = regexp.MustCompile(`(?i)not available in your (country|region)|isn['’]t available in your (country|region)`)

// parseYouTubeFlag: the page says in words that the service is not available in the country, or it is the page of the service, which
// carries the marker (a page that is neither is a page that changed).
func parseYouTubeFlag(marker string) func(Response) (Reading, error) {
	re := regexp.MustCompile(marker)
	return func(r Response) (Reading, error) {
		if r.Status == http.StatusTooManyRequests || r.Status == http.StatusForbidden {
			return Reading{}, errLimited
		}
		if r.Status != http.StatusOK {
			return Reading{}, errParser
		}
		switch {
		case notAvailable.Match(r.Body):
			return Reading{Value: No}, nil
		case re.Match(r.Body):
			return Reading{Value: Yes}, nil
		}
		return Reading{}, errParser
	}
}

// parseChatGPT: the compliance endpoint answers a supported country with its cookie requirements and any other with an
// unsupported_country error.
func parseChatGPT(r Response) (Reading, error) {
	switch {
	case bytes.Contains(r.Body, []byte("unsupported_country")):
		return Reading{Value: No}, nil
	case r.Status == http.StatusTooManyRequests || r.Status == http.StatusForbidden:
		return Reading{}, errLimited
	case r.Status == http.StatusOK && bytes.Contains(r.Body, []byte("cookie_consent_required")):
		return Reading{Value: Yes}, nil
	}
	return Reading{}, errParser
}

// parseReddit: the front page opens for a guest, or Reddit says the network is blocked.
func parseReddit(r Response) (Reading, error) {
	body := bytes.ToLower(r.Body)
	switch {
	case r.Status == http.StatusTooManyRequests:
		return Reading{}, errLimited
	case r.Status == http.StatusOK && bytes.Contains(body, []byte("<title>reddit")):
		return Reading{Value: Yes}, nil
	case r.Status == http.StatusForbidden && bytes.Contains(body, []byte("blocked")):
		return Reading{Value: No}, nil
	case r.Status == http.StatusForbidden:
		return Reading{}, errLimited
	}
	return Reading{}, errParser
}

// Two Netflix titles tell the catalogue of the country apart without an account: 81280792 is an original (the same in every
// country), 70143836 is licensed (only in a country that has the full catalogue). A page opens (200) or does not exist there (404).
const (
	netflixOriginal = "https://www.netflix.com/title/81280792"
	netflixLicensed = "https://www.netflix.com/title/70143836"
)

func runNetflix(ctx context.Context, c *client) (Reading, error) {
	var avail [2]bool
	for i, u := range []string{netflixOriginal, netflixLicensed} {
		r, err := c.get(ctx, u, Source{Page: true, Raw: true}, false)
		if err != nil {
			return Reading{}, err
		}
		switch r.Status {
		case http.StatusOK:
			avail[i] = true
		case http.StatusNotFound:
		case http.StatusTooManyRequests, http.StatusForbidden:
			return Reading{}, errLimited
		default:
			return Reading{}, errParser
		}
	}
	return netflixValue(avail[0], avail[1])
}

func netflixValue(original, licensed bool) (Reading, error) {
	switch {
	case original && licensed:
		return Reading{Value: Yes}, nil
	case original:
		return Reading{Value: OriginalsOnly}, nil
	case !licensed:
		return Reading{Value: No}, nil
	}
	return Reading{}, errParser // the licensed title opens and the original does not
}
