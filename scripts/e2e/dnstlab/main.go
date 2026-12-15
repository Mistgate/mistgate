// Command dnstlab is the tool of the DNS tunnel stand (scripts/e2e/dnstunnel.sh): "resolver" is a fake public resolver that is also the
// registrar (the records are a file the stand rewrites; a query under a delegated zone goes to the node, as a real resolver would send
// it), "serve" is an HTTP server of the fake internet, and "client" is a device of the Mistgate app: the tunnel client of the fork the
// node's engine is built from, configured from a sync answer of the client API. The key is never printed.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"
	mgdns "masterdnsvpn-go"
)

func main() {
	var err error
	if len(os.Args) < 2 {
		err = errors.New("usage: dnstlab resolver|serve|client ...")
	} else {
		switch os.Args[1] {
		case "resolver":
			err = resolverCommand(os.Args[2:])
		case "serve":
			err = serveCommand(os.Args[2:])
		case "client":
			err = clientCommand(os.Args[2:])
		default:
			err = errors.New("usage: dnstlab resolver|serve|client ...")
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "dnstlab:", err)
		os.Exit(1)
	}
}

type record struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
}

type resolver struct {
	path    string
	mu      sync.Mutex
	mod     time.Time
	size    int64
	loaded  bool
	records []record
	log     io.Writer
}

func name(s string) string { return strings.ToLower(strings.TrimSuffix(s, ".")) }

func (r *resolver) load() ([]record, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	info, err := os.Stat(r.path)
	if os.IsNotExist(err) {
		r.loaded = false
		r.records = nil
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if r.loaded && info.ModTime().Equal(r.mod) && info.Size() == r.size {
		return r.records, nil
	}
	b, err := os.ReadFile(r.path)
	if err != nil {
		return nil, err
	}
	var records []record
	if len(strings.TrimSpace(string(b))) > 0 {
		if err := json.Unmarshal(b, &records); err != nil {
			return nil, err
		}
	}
	for i := range records {
		records[i].Name = name(records[i].Name)
		records[i].Type = strings.ToUpper(records[i].Type)
	}
	r.records, r.mod, r.size, r.loaded = records, info.ModTime(), info.Size(), true
	return records, nil
}

func rr(rec record) dns.RR {
	h := dns.RR_Header{Name: dns.Fqdn(rec.Name), Class: dns.ClassINET, Ttl: 30}
	switch rec.Type {
	case "NS":
		h.Rrtype = dns.TypeNS
		return &dns.NS{Hdr: h, Ns: dns.Fqdn(rec.Value)}
	case "A":
		if ip := net.ParseIP(rec.Value).To4(); ip != nil {
			h.Rrtype = dns.TypeA
			return &dns.A{Hdr: h, A: ip}
		}
	case "AAAA":
		if ip := net.ParseIP(rec.Value); ip != nil && ip.To4() == nil {
			h.Rrtype = dns.TypeAAAA
			return &dns.AAAA{Hdr: h, AAAA: ip}
		}
	}
	return nil
}

func (r *resolver) ServeDNS(w dns.ResponseWriter, req *dns.Msg) {
	response := new(dns.Msg)
	response.SetReply(req)
	response.RecursionAvailable = true
	qname, qtype, forward := "-", "-", ""
	defer func() {
		response.Id = req.Id
		response.RecursionAvailable = true
		response.RecursionDesired = req.RecursionDesired
		_ = w.WriteMsg(response)
		if r.log != nil {
			r.mu.Lock()
			fmt.Fprintf(r.log, "%s %s %s %s %s", time.Now().Format(time.RFC3339Nano), w.RemoteAddr(), qname, qtype, dns.RcodeToString[response.Rcode])
			if forward != "" {
				fmt.Fprintf(r.log, " fwd %s", forward)
			}
			fmt.Fprintln(r.log)
			r.mu.Unlock()
		}
	}()
	if len(req.Question) != 1 {
		response.Rcode = dns.RcodeFormatError
		return
	}
	q := req.Question[0]
	qname, qtype = q.Name, dns.TypeToString[q.Qtype]
	if qtype == "" {
		qtype = strconv.Itoa(int(q.Qtype))
	}
	records, err := r.load()
	if err != nil {
		response.Rcode = dns.RcodeServerFailure
		return
	}
	n := name(q.Name)
	zone := ""
	for _, rec := range records {
		if rec.Type == "NS" && (n == rec.Name || strings.HasSuffix(n, "."+rec.Name)) && len(rec.Name) > len(zone) {
			zone = rec.Name
		}
	}
	if zone != "" && !(q.Qtype == dns.TypeNS && n == zone) {
		for _, ns := range records {
			if ns.Type != "NS" || ns.Name != zone {
				continue
			}
			for _, a := range records {
				if a.Type == "A" && a.Name == name(ns.Value) && net.ParseIP(a.Value).To4() != nil {
					forward = a.Value
					break
				}
			}
			if forward != "" {
				break
			}
		}
		if forward == "" {
			response.Rcode = dns.RcodeServerFailure
			return
		}
		query := req.Copy()
		query.Id = dns.Id()
		query.RecursionDesired = false
		addr := net.JoinHostPort(forward, "53")
		up, _, err := (&dns.Client{Net: "udp", Timeout: 3 * time.Second}).Exchange(query, addr)
		if err == nil && up.Truncated {
			up, _, err = (&dns.Client{Net: "tcp", Timeout: 3 * time.Second}).Exchange(query, addr)
		}
		if err != nil || up == nil {
			response.Rcode = dns.RcodeServerFailure
			return
		}
		response = up
		return
	}
	exists := false
	for _, rec := range records {
		if rec.Name != n {
			continue
		}
		exists = true
		if dns.StringToType[rec.Type] == q.Qtype {
			if answer := rr(rec); answer != nil {
				response.Answer = append(response.Answer, answer)
			}
		}
	}
	if !exists {
		response.Rcode = dns.RcodeNameError
	}
}

func resolverCommand(args []string) error {
	fs := flag.NewFlagSet("resolver", flag.ContinueOnError)
	listen := fs.String("listen", "", "comma-separated addresses")
	path := fs.String("records", "", "records JSON file")
	logPath := fs.String("log", "", "query log file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *listen == "" || *path == "" || fs.NArg() != 0 {
		return errors.New("resolver requires -listen and -records")
	}
	r := &resolver{path: *path}
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer f.Close()
		r.log = f
	}
	var servers []*dns.Server
	defer func() {
		for _, s := range servers {
			if s.PacketConn != nil {
				_ = s.PacketConn.Close()
			}
			if s.Listener != nil {
				_ = s.Listener.Close()
			}
		}
	}()
	for _, addr := range strings.Split(*listen, ",") {
		addr = strings.TrimSpace(addr)
		pc, err := net.ListenPacket("udp", addr)
		if err != nil {
			return err
		}
		servers = append(servers, &dns.Server{PacketConn: pc, Handler: r})
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		servers = append(servers, &dns.Server{Listener: ln, Handler: r})
	}
	errs := make(chan error, len(servers))
	for _, s := range servers {
		go func() { errs <- s.ActivateAndServe() }()
	}
	fmt.Println("listening")
	return <-errs
}

type stream struct{ offset int64 }

func (s *stream) Read(p []byte) (int, error) {
	for i := range p {
		n := s.offset + int64(i)
		p[i] = byte(n*7 + n/251)
	}
	s.offset += int64(len(p))
	return len(p), nil
}

func serveCommand(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("listen", "", "HTTP listen address")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *addr == "" || fs.NArg() != 0 {
		return errors.New("serve requires -listen")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/whoami", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", 405)
			return
		}
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			http.Error(w, "bad remote address", 500)
			return
		}
		fmt.Fprintf(w, "dnstlab whoami %s\n", host)
	})
	mux.HandleFunc("/bytes/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", 405)
			return
		}
		n, err := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/bytes/"), 10, 64)
		if err != nil || n < 0 {
			http.Error(w, "invalid size", 400)
			return
		}
		w.Header().Set("Content-Length", strconv.FormatInt(n, 10))
		_, _ = io.CopyN(w, &stream{}, n)
	})
	mux.HandleFunc("/sha", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", 405)
			return
		}
		h := sha256.New()
		if _, err := io.Copy(h, r.Body); err != nil {
			http.Error(w, "read failed", 400)
			return
		}
		fmt.Fprintf(w, "%x\n", h.Sum(nil))
	})
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	fmt.Println("listening")
	return http.Serve(ln, mux)
}

type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

type syncAnswer struct {
	Servers []struct {
		ID    string `json:"id"`
		Paths []struct {
			Protocol string `json:"protocol"`
			Settings struct {
				V               int    `json:"v"`
				Domain          string `json:"domain"`
				Key             string `json:"key"`
				ServerPublicKey string `json:"server_public_key"`
			} `json:"settings"`
		} `json:"paths"`
	} `json:"servers"`
	DNSTunnel struct {
		Resolvers []struct {
			Addr string `json:"addr"`
		} `json:"resolvers"`
	} `json:"dns_tunnel"`
}

type result struct {
	OK    bool    `json:"ok"`
	Bytes int64   `json:"bytes"`
	MS    int64   `json:"ms"`
	KbitS float64 `json:"kbit_s"`
	Error string  `json:"error"`
}

func clientCommand(args []string) error {
	fs := flag.NewFlagSet("client", flag.ContinueOnError)
	path := fs.String("sync", "", "sync JSON file")
	system := fs.String("system", "", "system resolver address")
	serverID := fs.String("server-id", "", "server ID")
	url := fs.String("url", "", "HTTP URL")
	down := fs.Int64("down", -1, "download bytes")
	up := fs.Int64("up", -1, "upload bytes")
	timeout := fs.Duration("timeout", 120*time.Second, "whole run timeout")
	var overrides stringList
	fs.Var(&overrides, "resolver", "resolver address (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *path == "" || *system == "" || *url == "" || fs.NArg() != 0 || *down < -1 || *up < -1 || (*down >= 0 && *up >= 0) || *timeout <= 0 {
		return errors.New("invalid client flags")
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	err := runClient(ctx, *path, *system, *serverID, *url, overrides, *down, *up)
	if *down >= 0 || *up >= 0 {
		n := *down
		if n < 0 {
			n = *up
		}
		elapsed := time.Since(start)
		out := result{OK: err == nil, Bytes: n, MS: elapsed.Milliseconds(), KbitS: float64(n) * 8 / 1000 / elapsed.Seconds()}
		if err != nil {
			out.Error = err.Error()
		}
		if e := json.NewEncoder(os.Stdout).Encode(out); e != nil {
			return e
		}
	}
	return err
}

func runClient(ctx context.Context, path, system, serverID, target string, overrides []string, down, up int64) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var syncData syncAnswer
	if err := json.Unmarshal(b, &syncData); err != nil {
		return errors.New("invalid sync JSON")
	}
	var cfg mgdns.ClientConfig
	found := false
	for _, server := range syncData.Servers {
		if serverID != "" && server.ID != serverID {
			continue
		}
		for _, p := range server.Paths {
			if p.Protocol != "dnstunnel" {
				continue
			}
			if p.Settings.V != 1 {
				return errors.New("unsupported DNS tunnel settings version")
			}
			cfg.Domains = []string{p.Settings.Domain}
			cfg.Credential = p.Settings.Key
			cfg.ServerPublicKey = p.Settings.ServerPublicKey
			found = true
			break
		}
		if found {
			break
		}
	}
	if !found {
		return errors.New("DNS tunnel path not found")
	}
	if len(overrides) == 0 {
		for _, r := range syncData.DNSTunnel.Resolvers {
			if r.Addr == "system" {
				overrides = append(overrides, system)
				continue
			}
			// "ip:port" as the panel sends it; a bare address means port 53
			if ap, err := netip.ParseAddrPort(r.Addr); err == nil && ap.Addr().Is4() {
				overrides = append(overrides, ap.String())
				continue
			}
			ip, err := netip.ParseAddr(r.Addr)
			if err != nil || !ip.Is4() {
				return fmt.Errorf("invalid sync resolver %q", r.Addr)
			}
			overrides = append(overrides, netip.AddrPortFrom(ip, 53).String())
		}
	}
	for _, addr := range overrides {
		ap, err := netip.ParseAddrPort(addr)
		if err != nil || ap.Port() == 0 {
			return errors.New("invalid resolver address")
		}
		cfg.Resolvers = append(cfg.Resolvers, ap)
	}
	cfg.IdleTimeout = -1
	cfg.SessionTimeout = 90 * time.Second
	cfg.LogLevel = "warn"
	cfg.LogWriter = os.Stderr
	client, err := mgdns.NewClient(cfg)
	if err != nil {
		return fmt.Errorf("the DNS tunnel client: %w", err)
	}
	if err := client.Start(ctx); err != nil {
		return fmt.Errorf("starting the DNS tunnel client: %w", err)
	}
	defer client.Close()
	transport := &http.Transport{DialContext: client.DialContext, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	httpClient := &http.Client{Transport: transport}
	method := http.MethodGet
	var body io.Reader
	var uploadHash = sha256.New()
	if down >= 0 {
		target = strings.TrimRight(target, "/") + "/bytes/" + strconv.FormatInt(down, 10)
	}
	if up >= 0 {
		target = strings.TrimRight(target, "/") + "/sha"
		method = http.MethodPost
		body = io.TeeReader(io.LimitReader(rand.Reader, up), uploadHash)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return errors.New("invalid HTTP request")
	}
	if up >= 0 {
		req.ContentLength = up
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("HTTP request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP status %d", resp.StatusCode)
	}
	if down >= 0 {
		h := sha256.New()
		n, err := io.Copy(h, resp.Body)
		if err != nil {
			return fmt.Errorf("download failed: %w", err)
		}
		expected := sha256.New()
		_, _ = io.CopyN(expected, &stream{}, down)
		if n != down || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), hex.EncodeToString(expected.Sum(nil))) {
			return errors.New("download size or hash mismatch")
		}
		return nil
	}
	if up >= 0 {
		b, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
		if err != nil {
			return fmt.Errorf("upload response failed: %w", err)
		}
		if string(b) != hex.EncodeToString(uploadHash.Sum(nil))+"\n" {
			return errors.New("upload hash mismatch")
		}
		return nil
	}
	_, err = io.Copy(os.Stdout, resp.Body)
	return err
}
