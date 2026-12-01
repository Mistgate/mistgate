package relayfwd

import (
	"bytes"
	"net/netip"
	"testing"
	"time"
)

// These need Linux: the destination of a datagram (IP_PKTINFO), 127.0.0.2 on the loopback and the MSG_TRUNC of a cut read.

// A listener on every address answers from the address the client sent to: an entry may hold several of one family, and a
// client drops a reply from another one.
func TestUDPRepliesFromTheAddressItWasSentTo(t *testing.T) {
	echo := udpEcho(t, "udp4", "127.0.0.1:0")
	s := New()
	defer s.Close()
	at := start(t, s, Forward{ID: "rly_u", Network: "udp", Port: 1, To: addrPort(t, echo.LocalAddr()), Address: "0.0.0.0:0"})
	to := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.2"), addrPort(t, mustAddr(t, at["rly_u"])).Port())
	client := udpSocket(t, "udp4", "127.0.0.1:0")
	if _, err := client.WriteToUDPAddrPort([]byte("ping"), to); err != nil {
		t.Fatal(err)
	}
	_ = client.SetDeadline(time.Now().Add(deadline))
	buf := make([]byte, 64)
	n, from, err := client.ReadFromUDPAddrPort(buf)
	if err != nil || string(buf[:n]) != "ping" || from != to {
		t.Fatalf("reply %q from %v, %v; want ping from %v", buf[:n], from, err, to)
	}
}

// A client's datagram of 8 KiB passes whole; a datagram from the exit too large for the reply buffer is counted and dropped,
// never passed on cut.
func TestLargeDatagrams(t *testing.T) {
	exit := udpSocket(t, "udp4", "127.0.0.1:0")
	s := New()
	defer s.Close()
	at := start(t, s, Forward{ID: "rly_u", Network: "udp", Port: 1, To: addrPort(t, exit.LocalAddr()), Address: "127.0.0.1:0"})
	client := udpClient(t, at["rly_u"])
	big := bytes.Repeat([]byte{7}, 8192)
	send(t, client, big)
	got, from := exitReads(t, exit)
	if !bytes.Equal(got, big) {
		t.Fatalf("the exit got %d bytes of 8192", len(got))
	}
	exitAnswers(t, exit, from, make([]byte, replyBuffer+1))
	exitAnswers(t, exit, from, []byte("small"))
	clientReads(t, client, "small") // the reply loop dropped the large one before it took this one
	if c := running(t, s, "rly_u").counters(); c.TooLarge != 1 {
		t.Fatalf("counters = %+v, want one datagram dropped for size", c)
	}
}
