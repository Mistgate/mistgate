package routerlink

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

type vectors struct {
	Seeds   map[string]string
	Vectors []struct {
		Name, Label, JSON, Body, Reason string
		PublicKey                       string `json:"public_key"`
		N                               string `json:"expect_n"`
		To                              string `json:"expect_to"`
		Valid                           bool
	}
}

func load(t *testing.T) (v vectors, router, panel ed25519.PrivateKey) {
	t.Helper()
	raw, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	key := func(name string) ed25519.PrivateKey {
		seed, err := hex.DecodeString(v.Seeds[name])
		if err != nil || len(seed) != ed25519.SeedSize {
			t.Fatalf("seed %s: %v", name, err)
		}
		return ed25519.NewKeyFromSeed(seed)
	}
	return v, key("router"), key("panel")
}

// The examples of the contract, which the router's tests read too.
func TestVectors(t *testing.T) {
	v, router, panel := load(t)
	seen := 0
	for _, c := range v.Vectors {
		body, err := base64.RawURLEncoding.DecodeString(c.Body)
		if err != nil {
			t.Fatal(err)
		}
		pub, _ := base64.RawURLEncoding.DecodeString(c.PublicKey)
		var a Answer
		switch err = open(pub, c.Label, body, &a); {
		case c.Reason == "signature" && !errors.Is(err, ErrSignature), c.Reason == "size" && !errors.Is(err, ErrForm):
			t.Errorf("%s: %v", c.Name, err)
		case c.Reason == "to" && a.To == c.To, c.Reason == "n" && a.N == c.N:
			t.Errorf("%s: the example does not differ", c.Name)
		case c.Valid && err != nil:
			t.Errorf("%s: %v", c.Name, err)
		}
		if !c.Valid {
			continue
		}
		seen++
		key := router
		if c.Label == LabelAnswer || c.Label == LabelHelloAnswer {
			key = panel
		}
		if got, _ := Seal(key, c.Label, json.RawMessage(c.JSON)); !bytes.Equal(got, body) {
			t.Errorf("%s: other bytes are signed", c.Name)
		}
		switch c.Label {
		case LabelHello:
			if h, err := OpenHello(body); err != nil || h.DeviceID != "dev_example" || !bytes.Equal(h.Key, pub) {
				t.Errorf("%s: %+v, %v", c.Name, h, err)
			}
		case LabelPoll:
			if p, err := OpenPoll(pub, body); err != nil || p.DeviceID != "dev_example" || p.PanelKey != Text(panel.Public().(ed25519.PublicKey)) {
				t.Errorf("%s: %+v, %v", c.Name, p, err)
			} else if (p.Turn != nil) != strings.Contains(c.JSON, `"turn":`) || p.Turn != nil && !strings.Contains(c.JSON, `"turn":"`+*p.Turn+`"`) {
				t.Errorf("%s: turn = %v", c.Name, p.Turn)
			}
		case LabelAnswer: // what the panel writes is the contract's text to the byte
			if err := json.Unmarshal([]byte(c.JSON), &a); err != nil {
				t.Fatal(err)
			}
			if got, _ := json.Marshal(a); string(got) != c.JSON {
				t.Errorf("%s:\n got %s\nwant %s", c.Name, got, c.JSON)
			}
		}
	}
	if seen != 14 || len(v.Vectors) != 20 {
		t.Errorf("%d examples, %d good", len(v.Vectors), seen)
	}
}

func TestPollRefusesWhatIsNotTheContract(t *testing.T) {
	_, router, _ := load(t)
	const good = `{"v":1,"device_id":"d","panel_key":"k","n":"ERERERERERERERERERERER","last":5,"level":"full","remote_login":true,` +
		`"acme_account":"https://acme-v02.api.letsencrypt.org/acme/acct/1","results":[{"seq":5,"act":"subs.refresh","state":"done"}],` +
		`"state":{"model":"m","cpu":7,"home_devices":["tv"]},"later":1}`
	n := Text(bytes.Repeat([]byte{1}, nonceSize))
	ask := func(old, new string) (Poll, error) {
		msg := strings.Replace(good, "ERERERERERERERERERERER", n, 1)
		if !strings.Contains(msg, old) {
			t.Fatalf("%q is not in the poll", old)
		}
		body, err := Seal(router, LabelPoll, json.RawMessage(strings.Replace(msg, old, new, 1)))
		if err != nil {
			t.Fatal(err)
		}
		return OpenPoll(router.Public().(ed25519.PublicKey), body)
	}
	p, err := ask("", "")
	if err != nil || p.ACMEAccount == "" {
		t.Fatalf("a good poll: %+v, %v", p, err)
	}
	if kept, _ := json.Marshal(p.State); string(kept) != `{"model":"m","cpu":7}` {
		t.Errorf("kept of the state: %s", kept)
	}
	for _, c := range [][2]string{
		{`"v":1`, `"v":2`}, {n, "short"}, {`"last":5`, `"last":-1`}, {`"last":5`, `"last":4503599627370497`}, {`"last":5`, `"last":4`},
		{`"level":"full"`, `"level":"root"`}, {`"seq":5`, `"seq":0`}, {`"act":"subs.refresh"`, `"act":"rm -rf"`}, {`"state":"done"`, `"state":"maybe"`},
		{`"state":"done"`, `"state":"failed","code":"Text of an error"`}, {`"model":"m"`, `"model":"` + strings.Repeat("m", 129) + `"`},
		{`"model":"m"`, `"model":"a\nb"`}, {`"cpu":7`, `"cpu":101`}, {`"cpu":7`, `"vpn":"<b>"`}, {`"cpu":7`, `"check":{"ok":false,"code":"a b","ago_s":1}`},
		{`[{"seq":5,"act":"subs.refresh","state":"done"}]`, `[` + strings.Repeat(`{"seq":5,"act":"a","state":"done"},`, 8) + `{"seq":5,"act":"a","state":"done"}]`},
	} {
		if _, err := ask(c[0], c[1]); !errors.Is(err, ErrForm) {
			t.Errorf("%.60s: %v", c[1], err)
		}
	}
	// The sign-in: its id and the form of the words are checked, a state this panel does not know does not break the poll.
	for login, fine := range map[string]bool{
		`{"id":"lgn_a1","state":"ready"}`: true, `{"id":"lgn_a1","state":"later_state"}`: true, `{"id":"lgn_a1","state":"closed","code":"idle"}`: true,
		`{"id":"rcm_a1","state":"ready"}`: false, `{"id":"lgn_a1","state":""}`: false, `{"id":"lgn_a1","state":"<b>"}`: false,
		`{"id":"lgn_a1","state":"closed","code":"Text of an error"}`: false,
	} {
		p, err := ask(`"later":1`, `"login":`+login)
		if fine != (err == nil) || fine && p.Login == nil {
			t.Errorf("login %s: %+v, %v", login, p.Login, err)
		}
	}
	for _, bad := range []string{"http://acme-v02.api.letsencrypt.org/acme/acct/1", `https://acme-v02.api.letsencrypt.org/acme/acct/1\"; x`, "https://example.com/acme/acct/1"} {
		if p, err := ask("https://acme-v02.api.letsencrypt.org/acme/acct/1", bad); err != nil || p.ACMEAccount != "" {
			t.Errorf("account %s: %q, %v", bad, p.ACMEAccount, err)
		}
	}
}

// Whoever has only the device key cannot give the router another key's name.
func TestHelloIsSignedWithTheKeyItBrings(t *testing.T) {
	_, router, panel := load(t)
	n := Text(bytes.Repeat([]byte{1}, nonceSize))
	h := Hello{V: 1, DeviceID: "d", KeyText: Text(router.Public().(ed25519.PublicKey)), N: n}
	for name, c := range map[string]struct {
		by    ed25519.PrivateKey
		label string
		want  error
	}{"its own": {router, LabelHello, nil}, "another": {panel, LabelHello, ErrSignature}, "a poll": {router, LabelPoll, ErrSignature}} {
		body, _ := Seal(c.by, c.label, h)
		if _, err := OpenHello(body); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, bad := range []Hello{{V: 2, KeyText: h.KeyText, N: n}, {V: 1, KeyText: h.KeyText + "A", N: n}, {V: 1, KeyText: h.KeyText}} {
		body, _ := Seal(router, LabelHello, bad)
		if _, err := OpenHello(body); !errors.Is(err, ErrForm) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if _, err := OpenHello(nil); !errors.Is(err, ErrForm) {
		t.Error(err)
	}
}
