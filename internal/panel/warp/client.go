package warp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/panel/httpheaders"
)

// Client is the Cloudflare client API (the one the 1.1.1.1 app and wgcf talk to), limited to what the panel
// needs: register a device, read it back, bind a WARP+ license key to it, delete it. Every call is made on the owner's click (see the package
// comment). It never logs a body, a header or a token.
type Client struct {
	base  string
	hc    *http.Client
	sleep func(context.Context, time.Duration) error
}

// NewClient returns a client for APIURL whose TLS ClientHello imitates the Android app, per p.TLSSpecID.
func NewClient(p Params) (*Client, error) {
	tr, err := newTransport(p.fill().TLSSpecID, nil)
	if err != nil {
		return nil, err
	}
	// the body of a redirected request may hold the WARP+ key
	return NewClientFor(APIURL, httpheaders.Redirects(&http.Client{Transport: tr, Timeout: 30 * time.Second}, httpheaders.SameHost)), nil
}

// NewClientFor is a client for another base URL and transport (tests run a fake API).
func NewClientFor(base string, hc *http.Client) *Client {
	return &Client{base: strings.TrimRight(base, "/"), hc: hc, sleep: sleep}
}

// sleep waits d or until ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// APIError is a non-2xx answer. Message is Cloudflare's own error text with our secrets cut out of it; Error cuts it short.
type APIError struct {
	Status     int
	Code       int // of Cloudflare's error envelope; 0 when the answer is not one: some other page with this status
	Message    string
	RetryAfter time.Duration // how long Cloudflare asks to wait, 0 when it does not say
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("cloudflare answered HTTP %d", e.Status)
	}
	return fmt.Sprintf("cloudflare answered HTTP %d: %.200s", e.Status, e.Message)
}

// apiStatus is the HTTP status of an APIError in err, 0 when err is not one.
func apiStatus(err error) int {
	var e *APIError
	if errors.As(err, &e) {
		return e.Status
	}
	return 0
}

// Registration is what the panel keeps from a registration answer. Endpoints are IP literals without a port.
type Registration struct {
	ID, Token, License, AccountType string // secrets except AccountType
	ClientID                        string // base64; its first three bytes are the "reserved" bytes
	PeerPublicKey                   string
	EndpointV4, EndpointV6          string
	Ports                           []uint16
	AddressV4, AddressV6            string // with prefix: "172.16.0.2/32", "2606:4700:110:1::2/128"
}

type regResponse struct {
	ID      string `json:"id"`
	Token   string `json:"token"`
	Account struct {
		AccountType string `json:"account_type"`
		License     string `json:"license"`
	} `json:"account"`
	Config struct {
		ClientID  string `json:"client_id"`
		Interface struct {
			Addresses struct {
				V4 string `json:"v4"`
				V6 string `json:"v6"`
			} `json:"addresses"`
		} `json:"interface"`
		Peers []struct {
			PublicKey string `json:"public_key"`
			Endpoint  struct {
				V4    string  `json:"v4"`
				V6    string  `json:"v6"`
				Ports []int64 `json:"ports"`
			} `json:"endpoint"`
		} `json:"peers"`
	} `json:"config"`
}

type regRequest struct {
	FcmToken     string `json:"fcm_token"`
	InstallID    string `json:"install_id"`
	Key          string `json:"key"`
	Locale       string `json:"locale"`
	Model        string `json:"model"`
	Tos          string `json:"tos"`
	SerialNumber string `json:"serial_number"`
	OsVersion    string `json:"os_version"`
	KeyType      string `json:"key_type"`
	TunnelType   string `json:"tunnel_type"`
}

// defaultPorts are the consumer WARP ingress ports in the order to try them.
var defaultPorts = []uint16{2408, 500, 1701, 4500}

// Register creates an anonymous device for the WireGuard public key pub (base64) and returns the account.
// tos is the moment the owner accepted the terms. An answer of 429 is an *APIError with Status 429.
func (c *Client) Register(ctx context.Context, p Params, pub string, tos time.Time) (Registration, error) {
	body, _ := json.Marshal(regRequest{Key: pub, Locale: "en_US", Model: "PC", Tos: tos.Format(time.RFC3339Nano),
		OsVersion: "16.0.0", KeyType: "curve25519", TunnelType: "wireguard"})
	return c.do(ctx, p, http.MethodPost, "/reg", "", body)
}

// Get reads a registered device back (its endpoint, addresses and client id may have changed).
func (c *Client) Get(ctx context.Context, p Params, id, token string) (Registration, error) {
	return c.do(ctx, p, http.MethodGet, "/reg/"+url.PathEscape(id), token, nil)
}

// SetLicense binds a WARP+ license key to our device: PUT /reg/{id}/account with {"license": key}, the request the
// 1.1.1.1 app makes when a key is typed in and that wgcf's "update --license-key" makes. The answer (the account) is
// not read: callers Get the device afterwards. The key is the only secret of the call: a copy of it in Cloudflare's
// error text is cut out before the error leaves, so no log line can carry it.
func (c *Client) SetLicense(ctx context.Context, p Params, id, token, key string) error {
	body, _ := json.Marshal(struct {
		License string `json:"license"`
	}{key})
	_, err := c.roundTrip(ctx, p, http.MethodPut, "/reg/"+url.PathEscape(id)+"/account", token, body)
	var ae *APIError
	if errors.As(err, &ae) {
		ae.Message = strings.ReplaceAll(ae.Message, key, "[key]")
	}
	return err
}

// Delete removes our own device. An answer of 404 or 410 (already gone) is success.
func (c *Client) Delete(ctx context.Context, p Params, id, token string) error {
	_, err := c.roundTrip(ctx, p, http.MethodDelete, "/reg/"+url.PathEscape(id), token, nil)
	if revoked(err) && apiStatus(err) != http.StatusUnauthorized {
		return nil
	}
	return err
}

func (c *Client) do(ctx context.Context, p Params, method, path, token string, body []byte) (Registration, error) {
	raw, err := c.roundTrip(ctx, p, method, path, token, body)
	if err != nil {
		return Registration{}, err
	}
	var r regResponse
	if err := json.Unmarshal(raw, &r); err != nil {
		return Registration{}, errors.New("cloudflare answer is not JSON")
	}
	// Only the registration answer carries "token"; GET /reg/{id} does not (checked live, 2026-10-01). The caller
	// already holds the token it authenticated with.
	if r.Token == "" {
		r.Token = token
	}
	return r.registration()
}

// What may be asked twice (a read, the deletion of our own device) is asked up to 1+len(retryWaits) times, each at most
// tryTimeout and all of them within retryBudget: less than any caller's own limit.
const (
	tryTimeout  = 7 * time.Second
	retryBudget = 14 * time.Second
)

var retryWaits = []time.Duration{500 * time.Millisecond, time.Second}

var errTimedOut = errors.New("cloudflare request timed out")

// roundTrip makes the call. A registration and a license change are made once: an answer that was lost does not say that
// nothing was done, and a repeat could leave a second device.
func (c *Client) roundTrip(ctx context.Context, p Params, method, path, token string, body []byte) ([]byte, error) {
	if method != http.MethodGet && method != http.MethodDelete {
		return c.once(ctx, p, method, path, token, body)
	}
	ctx, cancel := context.WithTimeout(ctx, retryBudget)
	defer cancel()
	for try := 0; ; try++ {
		tryCtx, cancel := context.WithTimeout(ctx, tryTimeout)
		raw, err := c.once(tryCtx, p, method, path, token, body)
		cancel()
		if err == nil || try >= len(retryWaits) || !passing(err) {
			return raw, err
		}
		wait := retryWaits[try]
		var ae *APIError
		if errors.As(err, &ae) {
			wait = max(wait, ae.RetryAfter)
		}
		if end, ok := ctx.Deadline(); ok && time.Until(end) <= wait || c.sleep(ctx, wait) != nil {
			return nil, err
		}
	}
}

// passing: the failure may be over a moment later. A 429 only counts when Cloudflare says how long it lasts.
func passing(err error) bool {
	var ae *APIError
	if !errors.As(err, &ae) {
		return errors.Is(err, errTimedOut)
	}
	return ae.Status == http.StatusRequestTimeout || ae.Status/100 == 5 || ae.Status == http.StatusTooManyRequests && ae.RetryAfter > 0
}

func (c *Client) once(ctx context.Context, p Params, method, path, token string, body []byte) ([]byte, error) {
	p = p.fill()
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/"+p.APIVersion+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	// The request the Android app makes: its user agent and client version, JSON with an explicit charset, no Accept.
	req.Header.Set("User-Agent", p.UserAgent)
	req.Header.Set("CF-Client-Version", p.CFClientVersion)
	if sendConnectionHeader {
		req.Header.Set("Connection", "Keep-Alive")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		// The URL and the transport error carry no secret, but keep it to the class: the caller logs and maps it.
		if timedOut(err) {
			return nil, errTimedOut
		}
		return nil, fmt.Errorf("cloudflare request failed: %w", unwrapURLError(err))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		if err != nil {
			raw = nil // the status counts, a text that was cut off does not
		}
		e := apiError(resp.StatusCode, raw)
		if token != "" {
			e.Message = strings.ReplaceAll(e.Message, token, "[token]")
		}
		e.RetryAfter = retryAfter(resp.Header.Get("Retry-After"), time.Now())
		return nil, e
	}
	if err != nil {
		if timedOut(err) {
			return nil, errTimedOut
		}
		return nil, errors.New("cloudflare answer cut off")
	}
	return raw, nil
}

func timedOut(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// retryAfter reads the header: seconds or a date (RFC 9110). 0 when it is absent, past or not readable.
func retryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if n, err := strconv.ParseInt(v, 10, 32); err == nil {
		return time.Duration(max(n, 0)) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil {
		return max(at.Sub(now), 0)
	}
	return 0
}

func unwrapURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// apiError reads Cloudflare's {"errors":[{"code":1006,"message":"..."}]} envelope; the text keeps printable
// characters only, so that it is safe in a log line.
func apiError(status int, raw []byte) *APIError {
	e := &APIError{Status: status}
	var env struct {
		Success *bool `json:"success"`
		Errors  []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(raw, &env) == nil && env.Success != nil && !*env.Success && len(env.Errors) > 0 {
		e.Code = env.Errors[0].Code
		e.Message = strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return ' '
			}
			return r
		}, env.Errors[0].Message)
	}
	return e
}

// registration checks and normalises an answer: the peer key, an IPv4 endpoint literal, the addresses.
func (r regResponse) registration() (Registration, error) {
	out := Registration{ID: r.ID, Token: r.Token, License: r.Account.License, AccountType: normalAccountType(r.Account.AccountType),
		ClientID: r.Config.ClientID}
	if out.ID == "" || out.Token == "" {
		return Registration{}, errors.New("cloudflare answer has no device id or token")
	}
	if len(r.Config.Peers) == 0 {
		return Registration{}, errors.New("cloudflare answer has no peer")
	}
	peer := r.Config.Peers[0]
	if !validKey(peer.PublicKey) {
		return Registration{}, errors.New("cloudflare answer has a bad peer key")
	}
	out.PeerPublicKey = peer.PublicKey
	var err error
	if out.EndpointV4, err = endpointIP(peer.Endpoint.V4, true); err != nil {
		return Registration{}, err
	}
	if peer.Endpoint.V6 != "" {
		if out.EndpointV6, err = endpointIP(peer.Endpoint.V6, false); err != nil {
			out.EndpointV6 = "" // informational only: never sent to the node
		}
	}
	for _, port := range peer.Endpoint.Ports {
		if port >= 1 && port <= 65535 {
			out.Ports = append(out.Ports, uint16(port))
		}
	}
	if len(out.Ports) == 0 {
		out.Ports = append([]uint16(nil), defaultPorts...)
	}
	if out.AddressV4, err = interfaceAddress(r.Config.Interface.Addresses.V4, 32, true); err != nil {
		return Registration{}, err
	}
	if r.Config.Interface.Addresses.V6 != "" {
		if out.AddressV6, err = interfaceAddress(r.Config.Interface.Addresses.V6, 128, false); err != nil {
			out.AddressV6 = ""
		}
	}
	return out, nil
}

// normalAccountType maps Cloudflare's account_type to what the panel shows: "free", or "plus" for every paid or
// quota kind ("unlimited" is WARP+, "limited" is WARP+ with a data quota). Anything else (an unknown kind) passes through.
func normalAccountType(t string) string {
	switch t = strings.ToLower(strings.TrimSpace(t)); t {
	case "unlimited", "limited", "premium":
		return "plus"
	}
	return t
}

// endpointIP turns "162.159.192.1:0" or "[2606:4700:d0::a29f:c001]:0" into the bare address. v4 selects the family.
func endpointIP(s string, v4 bool) (string, error) {
	host := s
	if h, _, err := net.SplitHostPort(s); err == nil {
		host = h
	}
	a, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil || a.Unmap().Is4() != v4 {
		return "", errors.New("cloudflare answer has a bad endpoint address")
	}
	return a.Unmap().String(), nil
}

// interfaceAddress adds the host prefix to a bare address and checks the family.
func interfaceAddress(s string, bits int, v4 bool) (string, error) {
	if strings.Contains(s, "/") {
		pf, err := netip.ParsePrefix(s)
		if err != nil || pf.Addr().Is4() != v4 {
			return "", errors.New("bad interface address")
		}
		return pf.String(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil || a.Is4() != v4 {
		return "", errors.New("bad interface address")
	}
	return netip.PrefixFrom(a, bits).String(), nil
}

// validKey is a WireGuard key: standard base64 of 32 bytes.
func validKey(s string) bool {
	b, err := base64.StdEncoding.DecodeString(s)
	return err == nil && len(b) == 32
}
