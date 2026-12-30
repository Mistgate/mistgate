// Command fakerouter is a router with Mistgate for scripts/e2e/upgrade.sh: it sends the requests of the client API (client-api.md,
// "router") and nothing else. It carries out no command, it prints what it was given. Only for a lab: it does not check the panel's certificate.
//
//	fakerouter --state FILE enrol LINK                  connect as a new device by a person's link and make the router's key
//	fakerouter --state FILE sync                        GET <base>/sync
//	fakerouter --state FILE hello                       POST <base>/router/hello
//	fakerouter --state FILE [--times N] [--every D] [--ways N] [--deaf] poll
//
// Every request is one line of JSON on stdout. What the router keeps (its keys are secrets) is in FILE. After an answer that is not the
// panel's a router stops polling until a sync says that the panel talks to routers: poll then prints {"silent":true} and sends nothing.
// --deaf polls on. --ways is how many polls go one right after the other, as from a router that tries the VPN and then the direct way.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/routerlink"
)

type router struct {
	Base      string `json:"base"`
	DeviceID  string `json:"device_id"`
	DeviceKey string `json:"device_key"`
	Seed      []byte `json:"seed"`
	PanelKey  string `json:"panel_key"`
	Turn      string `json:"turn"`
	Last      int64  `json:"last"`
	Silent    bool   `json:"silent"`
}

// answered is one line of the output.
type answered struct {
	N       int                `json:"n,omitempty"`
	Status  int                `json:"status,omitempty"`
	Type    string             `json:"type,omitempty"`
	Bytes   int                `json:"bytes"`
	SHA     string             `json:"sha256,omitempty"`
	Headers map[string]string  `json:"headers,omitempty"` // of an answer that is not the panel's
	Body    string             `json:"body,omitempty"`    // the same, its beginning
	Error   string             `json:"error,omitempty"`   // the panel's own code
	Router  bool               `json:"router,omitempty"`  // sync: the panel talks to routers
	Answer  *routerlink.Answer `json:"answer,omitempty"`
	Silent  bool               `json:"silent,omitempty"`
}

var client = &http.Client{
	Timeout: 20 * time.Second,
	// the lab's own certificate; no proxy of the machine
	Transport:     &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fakerouter:", err)
		os.Exit(1)
	}
}

func run() error {
	state := flag.String("state", "", "file with what the router keeps")
	times := flag.Int("times", 1, "polls to send")
	every := flag.Duration("every", 5*time.Second, "pause between two polls")
	ways := flag.Int("ways", 1, "polls to send one right after the other")
	deaf := flag.Bool("deaf", false, "poll on after an answer that is not the panel's")
	flag.Parse()
	if *state == "" {
		return errors.New("--state is required")
	}
	var r router
	if flag.Arg(0) != "enrol" {
		raw, err := os.ReadFile(*state)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
	}
	var err error
	switch flag.Arg(0) {
	case "enrol":
		err = r.enrol(flag.Arg(1))
	case "sync":
		err = r.sync()
	case "hello":
		err = r.hello()
	case "poll":
		for i := range *times {
			if i > 0 {
				time.Sleep(*every)
			}
			for w := range *ways {
				if err = r.poll(i**ways+w+1, *deaf); err != nil {
					break
				}
			}
			if err != nil || r.Silent && !*deaf {
				break
			}
		}
	default:
		return fmt.Errorf("unknown command %q", flag.Arg(0))
	}
	if err != nil {
		return err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return os.WriteFile(*state, raw, 0o600)
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b) // never fails
	return b
}

func (r *router) key() ed25519.PrivateKey { return ed25519.NewKeyFromSeed(r.Seed) }

func (r *router) pub() string { return routerlink.Text(r.key().Public().(ed25519.PublicKey)) }

// send makes one request and fills in what every line has. An answer without a code of the panel in its body is shown whole.
func (r *router) send(method, addr, contentType string, body []byte) (answered, []byte, error) {
	req, err := http.NewRequest(method, addr, bytes.NewReader(body))
	if err != nil {
		return answered{}, nil, err
	}
	req.Header.Set("User-Agent", "Mistgate/0.0.0 (router; lab)")
	req.Header.Set("X-Mistgate-Caps", "router=1")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if r.DeviceID != "" {
		req.Header.Set("Authorization", "Bearer "+r.DeviceKey)
	}
	res, err := client.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) { // its text has the address, and that of enrol is a person's link
			err = u.Err
		}
		return answered{}, nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return answered{}, nil, err
	}
	sum := sha256.Sum256(raw)
	a := answered{Status: res.StatusCode, Type: res.Header.Get("Content-Type"), Bytes: len(raw), SHA: hex.EncodeToString(sum[:6])}
	var code struct {
		Error string `json:"error"`
	}
	if res.StatusCode != http.StatusOK && json.Unmarshal(raw, &code) == nil {
		a.Error = code.Error
	}
	if res.StatusCode != http.StatusOK && a.Error == "" {
		a.Headers, a.Body = map[string]string{}, string(raw[:min(len(raw), 600)])
		for name := range res.Header {
			a.Headers[name] = res.Header.Get(name)
		}
	}
	return a, raw, nil
}

func show(a answered) error { return json.NewEncoder(os.Stdout).Encode(a) }

func (r *router) enrol(link string) error {
	r.DeviceKey, r.Seed = routerlink.Text(random(32)), random(ed25519.SeedSize)
	body, err := json.Marshal(map[string]string{"hwid": hex.EncodeToString(random(16)), "platform": "router", "model": "Lab router",
		"os_version": "5.1.8", "device_key": r.DeviceKey})
	if err != nil {
		return err
	}
	a, raw, err := r.send(http.MethodPost, strings.TrimSuffix(link, "/")+"/client/enrol", "application/json", body)
	if err != nil {
		return err
	}
	if err := show(a); err != nil {
		return err
	}
	var got struct {
		DeviceID string `json:"device_id"`
		Base     string `json:"base"`
	}
	if a.Status != http.StatusOK || json.Unmarshal(raw, &got) != nil || got.DeviceID == "" || got.Base == "" {
		return errors.New("not enrolled")
	}
	r.DeviceID, r.Base = got.DeviceID, got.Base
	return nil
}

func (r *router) sync() error {
	a, raw, err := r.send(http.MethodGet, r.Base+"/sync", "", nil)
	if err != nil {
		return err
	}
	var got struct {
		Router *struct {
			V int `json:"v"`
		} `json:"router"`
	}
	if a.Status == http.StatusOK {
		if err := json.Unmarshal(raw, &got); err != nil {
			return fmt.Errorf("sync: %w", err)
		}
		a.Router = got.Router != nil && got.Router.V == routerlink.Version
		r.Silent = !a.Router
	}
	return show(a)
}

func (r *router) hello() error {
	n := routerlink.Text(random(16))
	body, err := routerlink.Seal(r.key(), routerlink.LabelHello, routerlink.Hello{V: routerlink.Version, DeviceID: r.DeviceID, KeyText: r.pub(), N: n})
	if err != nil {
		return err
	}
	a, raw, err := r.send(http.MethodPost, r.Base+"/router/hello", "application/octet-stream", body)
	if err != nil {
		return err
	}
	if a.Status == http.StatusOK {
		var got routerlink.HelloAnswer
		// The key comes in the answer it signs: the TLS of the panel vouches for it, in the lab nothing does.
		if len(raw) <= ed25519.SignatureSize || json.Unmarshal(raw[ed25519.SignatureSize:], &got) != nil || got.To != r.pub() || got.N != n {
			return errors.New("hello: not an answer to this request")
		}
		if err := open(got.PanelKey, routerlink.LabelHelloAnswer, raw, &got); err != nil {
			return fmt.Errorf("hello: %w", err)
		}
		r.PanelKey = got.PanelKey
	}
	return show(a)
}

func (r *router) poll(n int, deaf bool) error {
	if r.Silent && !deaf {
		return show(answered{Silent: true})
	}
	nonce, no := routerlink.Text(random(16)), false
	body, err := routerlink.Seal(r.key(), routerlink.LabelPoll, routerlink.Poll{V: routerlink.Version, DeviceID: r.DeviceID, PanelKey: r.PanelKey,
		N: nonce, Turn: &r.Turn, Last: r.Last, Level: "full", RemoteLogin: true, Results: []routerlink.Result{},
		State: &routerlink.State{Model: "Lab router", OS: "KeeneticOS 5.1.8", App: "0.0.0", VPN: "off", NetClosed: &no,
			Acts: []string{routerlink.ActSubsRefresh, routerlink.ActLoginOpen, routerlink.ActLoginClose}}})
	if err != nil {
		return err
	}
	a, raw, err := r.send(http.MethodPost, r.Base+"/router/poll", "application/octet-stream", body)
	if err != nil {
		return err
	}
	a.N = n
	if a.Status == http.StatusOK {
		var got routerlink.Answer
		if err := open(r.PanelKey, routerlink.LabelAnswer, raw, &got); err != nil {
			return fmt.Errorf("poll: %w", err)
		}
		if got.V != routerlink.Version || got.To != r.pub() || got.N != nonce {
			return errors.New("poll: not an answer to this request")
		}
		r.Turn, a.Answer = got.Turn, &got
	} else if a.Error == "" && a.Status < 500 && a.Status != http.StatusTooManyRequests {
		r.Silent = true // no panel that talks to routers answers here
	}
	return show(a)
}

// open reads a body signed with key.
func open(key, label string, body []byte, v any) error {
	pub, err := base64.RawURLEncoding.DecodeString(key)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("no key of the panel")
	}
	if len(body) <= ed25519.SignatureSize || !ed25519.Verify(pub, append([]byte(label+"\n"), body[ed25519.SignatureSize:]...), body[:ed25519.SignatureSize]) {
		return routerlink.ErrSignature
	}
	return json.Unmarshal(body[ed25519.SignatureSize:], v)
}
