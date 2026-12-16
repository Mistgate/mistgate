package blockpage

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// read parses a stored raw HTTP response the way a live one is read (at most 64 KB of the page).
func read(t *testing.T, name string) (int, http.Header, []byte) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(raw)), nil)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, resp.Header, body
}

// The pages are the shapes of real answers, kept by hand (no network in a test): the cases the WARP reach check had, and the one
// that is new here, the challenge.
func TestClassifyStoredPages(t *testing.T) {
	for file, want := range map[string][2]string{
		"cloudflare_1020_access_denied.http": {Blocked, "cloudflare_error"},
		"cloudflare_1009_region.http":        {Blocked, "cloudflare_error"},
		"cloudflare_1006_ip_banned.http":     {Blocked, "cloudflare_error"},
		"cloudflare_sorry_blocked.http":      {Blocked, "cloudflare_blocked"},
		"akamai_access_denied.http":          {Blocked, "akamai"},
		"cloudfront_geo.http":                {Blocked, "cloudfront_geo"},
		"region_text_403.http":               {Blocked, "region_text"},
		"legal_451.http":                     {Blocked, ""},
		"cloudflare_challenge.http":          {Challenge, ""}, // a 403 that asks for a person
		"cloudflare_1015_rate_limited.http":  {Error, ""},     // 429
		"plain_403_nginx.http":               {Error, ""},     // a bare 403 is a site's own filter as likely as a refusal
		"server_503.http":                    {Error, ""},
		"ok_200_home.http":                   {OK, ""},
		"ok_200_article_about_blocks.http":   {OK, ""}, // talks about the pages, is not one
		"redirect_301.http":                  {OK, ""},
	} {
		status, header, body := read(t, file)
		if v, r := Classify(status, header, body); v != want[0] || r != want[1] {
			t.Errorf("%s: %q %q, want %q %q", file, v, r, want[0], want[1])
		}
	}
}

// Each pattern of a rule is needed, and the words on a page that was served are not a block.
func TestClassifyNeedsEveryPatternOfARule(t *testing.T) {
	for name, body := range map[string]string{
		"code without the name": `<h1>Error <span class="cf-error-code">1020</span></h1>`,
		"name without the code": `<p>Cloudflare Ray ID: abc</p><h1>Access denied</h1>`,
		"akamai without a ref":  `<h1>Access Denied</h1>You don't have permission to access "/" on this server.`,
		"other 1xxx code":       `<p>Cloudflare</p><span class="cf-error-code">1033</span>`,
		"empty":                 ``,
	} {
		if v, r := Classify(403, http.Header{}, []byte(body)); v != Error || r != "" {
			t.Errorf("%s: %q %q, want error", name, v, r)
		}
	}
	if v, _ := Classify(200, http.Header{}, []byte(`Cloudflare Error 1020 Sorry, you have been blocked`)); v != OK {
		t.Errorf("a 200 with the words: %q", v)
	}
	for status, want := range map[int]string{200: OK, 204: OK, 302: OK, 401: OK, 404: OK, 405: OK, 429: Error, 500: Error, 502: Error, 451: Blocked, 99: Error} {
		if v, _ := Classify(status, http.Header{}, nil); v != want {
			t.Errorf("status %d: %q, want %q", status, v, want)
		}
	}
	// a challenge is told by the header alone, in any case, and only on a 403
	h := http.Header{"Cf-Mitigated": {"Challenge"}}
	if v, _ := Classify(403, h, []byte(`Cloudflare Error 1020`)); v != Challenge {
		t.Errorf("403 with the header: %q", v)
	}
	if v, _ := Classify(200, h, nil); v != OK {
		t.Errorf("200 with the header: %q", v)
	}
}

func TestKnownRule(t *testing.T) {
	for _, r := range rules {
		if !KnownRule(r.name) {
			t.Errorf("%s is not known", r.name)
		}
	}
	if KnownRule("") || KnownRule("nope") {
		t.Error("an empty or an unknown name is a rule")
	}
}
