package agent

import (
	"context"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/tcpcheck"
)

// SPEED METER (agent.proto "SPEED METER"): the weekly speed check of the node checks. The same speed_test command and UdpSend fields
// as PATH SPEED, with two more steps: 6 = serve (the target), 7 = run (the node under test). One TCP connection carries the whole
// meter, so there is one listener, one token and one stop: meterPings echoes of one byte (ping and jitter), then the upload (the
// sender writes for the window or until the cap, closes its side, the target answers with the 8 bytes it received), then the
// download (the target writes for the window or until the cap, then closes). Every limit below holds on this node whatever the
// panel asks, on both ends independently:
//   - the listener takes one connection that starts with the one-time token, and closes after it; any other connection is closed;
//   - a direction moves at most the cap (8-64 MiB) and for at most the window (8 s), the whole meter lives at most the limit the
//     panel names (20-40 s, the listener's life included), so one run moves at most 2 x 64 MiB;
//   - one test per agent at a time (the gate of speed/1, also while a bandwidth test runs);
//   - the end of the panel's session (the link is lost) and a "stop" with the token close the connection.

const (
	// the size field of the UdpSend that carries the step (1 serve, 2 run, 3 stop belong to speed/1, 4 and 5 to speed-channel/1)
	speedStepServeMeter = 6
	speedStepRunMeter   = 7

	meterMinMB    = 8
	meterMaxMB    = 64
	meterMinS     = 20
	meterMaxS     = 40
	meterPings    = 10
	meterPingWait = 2 * time.Second
	meterWindow   = 8 * time.Second
)

func (st *speedState) meterWindow() time.Duration {
	if st.testMeter != nil {
		return *st.testMeter
	}
	return meterWindow
}

// speedMeter handles a meter serve or run (the stop is the same as speed/1's).
func (a *Agent) speedMeter(s *session, r *speedCmd, reply func(*pb.CommandResult)) {
	serve := r.Role == "serve-meter"
	if len(r.Token) != speedTokenSize || r.Mb < meterMinMB || r.Mb > meterMaxMB || r.MaxS < meterMinS || r.MaxS > meterMaxS ||
		(!serve && (r.Host == "" || r.Port == 0 || r.Port > 65535)) {
		reply(&pb.CommandResult{Error: "bad_params"})
		return
	}
	if a.measuring.Load() || !a.speed.acquire() {
		reply(&pb.CommandResult{Error: "busy"})
		return
	}
	window, hard, capBytes := a.speed.meterWindow(), time.Duration(r.MaxS)*time.Second, int64(r.Mb)<<20
	ctx, cancel := context.WithCancel(s.ctx)
	a.speed.mu.Lock()
	a.speed.token, a.speed.abort = append([]byte(nil), r.Token...), cancel
	a.speed.mu.Unlock()

	if serve {
		ln, err := net.Listen("tcp", ":0")
		if err != nil {
			cancel()
			a.speed.release()
			reply(&pb.CommandResult{Error: "failed: " + shortUDPError(err)})
			return
		}
		a.speed.mu.Lock()
		a.speed.listener = ln
		a.speed.mu.Unlock()
		go func() {
			defer a.speed.release()
			defer cancel()
			if err := serveMeter(ctx, ln, r.Token, capBytes, window, hard); err != nil {
				a.log.Debug("speed meter: serve ended", "code", speedServeLogCode(err))
			}
		}()
		reply(&pb.CommandResult{Ok: true, Params: map[string]string{"port": strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)}})
		return
	}

	// the run frees the node before it answers, as speed/1 does
	free := sync.OnceFunc(a.speed.release)
	defer free()
	defer cancel()
	answer := func(res *pb.CommandResult) { free(); reply(res) }
	runCtx, stop := context.WithTimeout(ctx, hard)
	defer stop()
	resolve := a.speed.resolve
	if resolve == nil {
		resolve = tcpcheck.ResolveDestination
	}
	ip, err := resolve(runCtx, r.Host)
	if err != nil {
		answer(&pb.CommandResult{Error: speedError(err)})
		return
	}
	res, err := runMeter(runCtx, net.JoinHostPort(ip.String(), strconv.Itoa(int(r.Port))), r.Token, capBytes, window)
	if s.ctx.Err() != nil {
		return
	}
	if err != nil {
		answer(&pb.CommandResult{Error: speedError(err)})
		return
	}
	rtt, jitter := rttStats(res.rtts)
	answer(&pb.CommandResult{Ok: true, Params: map[string]string{
		"down_mbit_s": strconv.FormatFloat(mbitPerSecond(res.downBytes, res.downDur), 'f', 1, 64),
		"up_mbit_s":   strconv.FormatFloat(mbitPerSecond(res.upBytes, res.upDur), 'f', 1, 64),
		"down_bytes":  strconv.FormatInt(res.downBytes, 10),
		"up_bytes":    strconv.FormatInt(res.upBytes, 10),
		"down_ms":     strconv.FormatInt(res.downDur.Milliseconds(), 10),
		"up_ms":       strconv.FormatInt(res.upDur.Milliseconds(), 10),
		"connect_ms":  strconv.FormatInt(res.connect.Milliseconds(), 10),
		"rtt_us":      strconv.FormatInt(rtt.Microseconds(), 10),
		"jitter_us":   strconv.FormatInt(jitter.Microseconds(), 10),
		"pings":       strconv.Itoa(len(res.rtts)),
	}})
}

func mbitPerSecond(bytes int64, d time.Duration) float64 {
	if d <= 0 {
		return 0
	}
	return float64(bytes) * 8 / d.Seconds() / 1e6
}

// rttStats is the median of the round trips and their jitter: the mean of the differences of consecutive ones (RFC 3550 without the
// smoothing, so that ten samples say what they are).
func rttStats(rtts []time.Duration) (median, jitter time.Duration) {
	if len(rtts) == 0 {
		return 0, 0
	}
	sorted := slices.Clone(rtts)
	slices.Sort(sorted)
	median = sorted[len(sorted)/2]
	if len(rtts) < 2 {
		return median, 0
	}
	var sum time.Duration
	for i := 1; i < len(rtts); i++ {
		sum += max(rtts[i]-rtts[i-1], rtts[i-1]-rtts[i])
	}
	return median, sum / time.Duration(len(rtts)-1)
}

// serveMeter is the target: it takes one connection that starts with the token, and then echoes the pings, reads the upload (to its
// end or the cap) and answers with the number of bytes it got, and sends the download (for the window or up to the cap). The listener
// closes at the first valid connection, at hard, or when ctx ends.
func serveMeter(ctx context.Context, ln net.Listener, token []byte, capBytes int64, window, hard time.Duration) error {
	defer ln.Close()
	deadline := time.Now().Add(hard)
	if tl, ok := ln.(*net.TCPListener); ok {
		tl.SetDeadline(deadline)
	}
	stopLn := context.AfterFunc(ctx, func() { ln.Close() })
	defer stopLn()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		tokenDeadline := time.Now().Add(speedTokenWait)
		if deadline.Before(tokenDeadline) {
			tokenDeadline = deadline
		}
		conn.SetDeadline(tokenDeadline)
		got := make([]byte, speedTokenSize)
		if _, err := io.ReadFull(conn, got); err != nil || subtle.ConstantTimeCompare(got, token) != 1 {
			conn.Close() // somebody else: the listener stays for the real sender until its limit
			continue
		}
		ln.Close()
		defer conn.Close()
		stopConn := context.AfterFunc(ctx, func() { conn.Close() })
		defer stopConn()
		conn.SetDeadline(deadline)
		return meterSession(conn, capBytes, window)
	}
}

// meterSession is the target's side of the connection after the token.
func meterSession(conn net.Conn, capBytes int64, window time.Duration) error {
	var b [1]byte
	for range meterPings {
		if _, err := io.ReadFull(conn, b[:]); err != nil {
			return err
		}
		if _, err := conn.Write(b[:]); err != nil {
			return err
		}
	}
	got, err := io.Copy(io.Discard, io.LimitReader(conn, capBytes)) // until the sender closes its side, or the cap
	if err != nil {
		return err
	}
	var ack [8]byte
	binary.BigEndian.PutUint64(ack[:], uint64(got))
	if _, err := conn.Write(ack[:]); err != nil {
		return err
	}
	conn.SetWriteDeadline(time.Now().Add(window))
	_ = writeSpeed(conn, capBytes) // the window ends it: a write that times out is the end of the download, not a failure
	if tc, ok := conn.(*net.TCPConn); ok {
		tc.CloseWrite()
	}
	conn.SetReadDeadline(time.Now().Add(speedTokenWait)) // the sender closes when it has read it all
	io.Copy(io.Discard, conn)
	return nil
}

type meterResult struct {
	connect            time.Duration
	rtts               []time.Duration
	upBytes, downBytes int64
	upDur, downDur     time.Duration
}

// runMeter is the sender: it connects, shows the token, pings, uploads (what the target says it received is what counts, so bytes
// still in flight are not counted as sent) and downloads. Everything ends with ctx.
func runMeter(ctx context.Context, addr string, token []byte, capBytes int64, window time.Duration) (meterResult, error) {
	var res meterResult
	d := net.Dialer{Timeout: speedDialWait}
	start := time.Now()
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		var ne net.Error
		if ctx.Err() != nil || errors.As(err, &ne) && ne.Timeout() {
			return res, ctxErr(ctx, err)
		}
		return res, errors.Join(errSpeedRefused, err)
	}
	defer conn.Close()
	res.connect = time.Since(start)
	hardEnd, hasEnd := ctx.Deadline()
	// within gives the time that is d from now, or the end of the whole meter if that comes first
	within := func(d time.Duration) time.Time {
		t := time.Now().Add(d)
		if hasEnd && hardEnd.Before(t) {
			return hardEnd
		}
		return t
	}
	if hasEnd {
		conn.SetDeadline(hardEnd)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	if _, err := conn.Write(token); err != nil {
		return res, ctxErr(ctx, err)
	}
	var b [1]byte
	for i := range meterPings {
		b[0] = byte(i)
		t0 := time.Now()
		conn.SetReadDeadline(within(meterPingWait))
		if _, err := conn.Write(b[:]); err != nil {
			return res, ctxErr(ctx, err)
		}
		if _, err := io.ReadFull(conn, b[:]); err != nil || b[0] != byte(i) {
			return res, ctxErr(ctx, errors.Join(err, errors.New("ping not answered")))
		}
		res.rtts = append(res.rtts, time.Since(t0))
	}
	if hasEnd {
		conn.SetReadDeadline(hardEnd)
	} else {
		conn.SetReadDeadline(time.Time{})
	}

	// upload
	begin := time.Now()
	conn.SetWriteDeadline(within(window))
	for sent := int64(0); sent < capBytes; {
		m, err := conn.Write(speedBlock[:min(capBytes-sent, int64(len(speedBlock)))])
		sent += int64(m)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() && ctx.Err() == nil {
				break // the window is over (if it was the end of the whole meter, the answer below times out too)
			}
			return res, ctxErr(ctx, err)
		}
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		tc.CloseWrite()
	}
	var ack [8]byte
	if _, err := io.ReadFull(conn, ack[:]); err != nil {
		return res, ctxErr(ctx, err)
	}
	res.upDur = time.Since(begin)
	got := binary.BigEndian.Uint64(ack[:])
	if got > uint64(capBytes) {
		return res, errors.New("the target counted more than was sent")
	}
	res.upBytes = int64(got)

	// download
	begin = time.Now()
	buf := make([]byte, speedChunk)
	for res.downBytes < capBytes {
		m, err := conn.Read(buf[:min(int64(len(buf)), capBytes-res.downBytes)])
		res.downBytes += int64(m)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return res, ctxErr(ctx, err)
		}
	}
	res.downDur = time.Since(begin)
	if res.upBytes <= 0 || res.downBytes <= 0 {
		return res, errors.New("no data moved")
	}
	return res, nil
}
