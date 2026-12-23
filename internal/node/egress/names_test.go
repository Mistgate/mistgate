package egress

import (
	"errors"
	"net"
	"net/netip"
	"testing"

	"github.com/apernet/hysteria/extras/v2/outbounds"

	"github.com/mistgate/mistgate/internal/node/engine"
)

func TestNamesAndFallbackCache(t *testing.T) {
	dns, queries := fakeDNS(t, map[string]string{"cache.example.test.": "127.0.0.1"})
	calls, on := 0, true
	r := &resolver{servers: func() []string { return []string{dns} }, cache: map[string]cacheEntry{}, names: func(host, user string) ([]netip.Addr, bool, bool) {
		calls++
		if host != "cache.example.test" {
			t.Fatalf("host = %q", host)
		}
		if user == "first" {
			return nil, false, on
		}
		return []netip.Addr{netip.MustParseAddr("192.0.2.42")}, true, true
	}}
	v4, _, err := r.lookup("Cache.Example.Test.", "first")
	if err != nil || !v4.Equal(net.ParseIP("127.0.0.1")) || queries.Load() == 0 {
		t.Fatalf("fallback: %v %v", v4, err)
	}
	v4, _, err = r.lookup("cache.example.test", "second")
	if err != nil || !v4.Equal(net.ParseIP("192.0.2.42")) || calls != 2 {
		t.Fatalf("names: %v %v calls %d", v4, err, calls)
	}
	_, _, err = r.lookup("cache.example.test", "third")
	if err != nil || calls != 2 {
		t.Fatalf("shared cache: %v calls %d", err, calls)
	}
	// Switched off, everybody shares the servers' answers as without the option.
	on, r.cache = false, map[string]cacheEntry{}
	r.lookup("cache.example.test", "first")
	n := queries.Load()
	if v4, _, err = r.lookup("cache.example.test", "fourth"); err != nil || !v4.Equal(net.ParseIP("127.0.0.1")) || queries.Load() != n {
		t.Fatalf("off: %v %v, %d queries more", v4, err, queries.Load()-n)
	}
}

func TestNamesDialAndNegative(t *testing.T) {
	dns, queries := fakeDNS(t, nil)
	echo := echoServer(t)
	_, port, _ := net.SplitHostPort(echo)
	e := New(func() []string { return []string{dns} }, AllowPrivate(), Names(func(host, user string) ([]netip.Addr, bool, bool) {
		if user != "alice" {
			t.Errorf("user = %q", user)
		}
		if host == "missing.example.test" {
			return nil, true, true
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, true, true
	}))
	person := engine.ForUser(e, "alice")
	c, err := person.TCP("ok.example.test:" + port)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, c, "hello")
	if _, err := person.TCP("missing.example.test:" + port); err == nil {
		t.Fatal("missing name succeeded")
	}
	if queries.Load() != 0 {
		t.Fatal("server was asked")
	}
	blocked := New(nil, Names(func(string, string) ([]netip.Addr, bool, bool) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, true, true
	}))
	if _, err := blocked.TCP("blocked.example.test:" + port); !errors.Is(err, ErrBlocked) {
		t.Fatalf("blocked: %v", err)
	}
	v4 := New(nil, IPv4OnlyWhen(func() bool { return true }), Names(func(string, string) ([]netip.Addr, bool, bool) {
		return []netip.Addr{netip.MustParseAddr("2001:db8::1")}, true, true
	}))
	if _, err := v4.TCP("v6.example.test:" + port); !errors.Is(err, ErrNoIPv4) {
		t.Fatalf("IPv4 only: %v", err)
	}
}

func TestNamesUDPUser(t *testing.T) {
	var hosts []string
	e := New(nil, AllowPrivate(), Names(func(host, user string) ([]netip.Addr, bool, bool) {
		if user != "alice" {
			t.Errorf("user = %q", user)
		}
		hosts = append(hosts, host)
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, true, true
	}))
	person := engine.ForUser(e, "alice")
	if err := person.CheckUDP("check.example.test:1234"); err != nil {
		t.Fatal(err)
	}
	u, err := person.UDP("open.example.test:1234")
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	if _, err := u.WriteTo([]byte("x"), "next.example.test:1234"); err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 3 {
		t.Fatalf("lookups: %v", hosts)
	}
}

// Both exits ask the same lookup; "IPv6 for clients" off on the direct one leaves WARP's IPv6 alone.
func TestIPv4OnlyStaysWithItsExit(t *testing.T) {
	names := func(host, _ string) ([]netip.Addr, bool, bool) {
		ips := []netip.Addr{netip.MustParseAddr("2001:db8::1")}
		if host == "both.example" {
			ips = append(ips, netip.MustParseAddr("192.0.2.42"))
		}
		return ips, true, true
	}
	direct, warp := New(nil, Names(names), IPv4OnlyWhen(func() bool { return true })), New(nil, Names(names))
	addrs := func(e *Direct, host string) (v4, v6 bool, err error) {
		a := &outbounds.AddrEx{Host: host, Port: 443}
		err = e.ad.PluggableOutbound.(*stage).prepare(a)
		return a.ResolveInfo != nil && a.ResolveInfo.IPv4 != nil, a.ResolveInfo != nil && a.ResolveInfo.IPv6 != nil, err
	}
	for range 2 { // the second time from the cache
		if v4, v6, err := addrs(direct, "both.example"); !v4 || v6 || err != nil {
			t.Fatal("direct:", v4, v6, err)
		}
		if _, _, err := addrs(direct, "six.example"); !errors.Is(err, ErrNoIPv4) {
			t.Fatal("direct, IPv6 only:", err)
		}
		if v4, v6, err := addrs(warp, "both.example"); !v4 || !v6 || err != nil {
			t.Fatal("warp:", v4, v6, err)
		}
		if _, v6, err := addrs(warp, "six.example"); !v6 || err != nil {
			t.Fatal("warp, IPv6 only:", v6, err)
		}
	}
}
