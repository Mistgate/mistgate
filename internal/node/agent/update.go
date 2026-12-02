package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/update"
	"github.com/mistgate/mistgate/internal/plugin"
)

// Self-update wiring (agent.proto "UPDATE"). The decisions and the filesystem work are
// internal/node/update; this file lends it the download client, the clock and the failed-inbound list, answers
// UpdateAgent/RollbackAgent, drains the agent before a re-exec, and runs the commit watch of a new build.

const (
	// A new build commits only after it has been connected this long with its state applied: engines need a moment
	// before a failing inbound shows up in their health.
	commitSettle = 10 * time.Second
	commitTick   = 2 * time.Second
	// Time the stream gets to finish after our half-close, before we exec regardless.
	execDrain = 2 * time.Second
)

// errExec is why Run returns when a re-exec failed: the process exits and the supervisor starts the restored binary.
var errExec = errors.New("re-exec failed")

// updSource is the update package's view of the agent.
type updSource struct {
	a            *Agent
	token        string
	requestID    string
	request      *pb.UpdateAgent
	touch        func()
	hostedUpdate bool // command received on a hosted mTLS session; acquire authenticated sessions on retry
}

// SetActivity lets the updater's common idle timer observe bytes that a link client reads while it is discarding a
// server's ignored Range prefix. The callback is best effort and is only used during one update.
func (s *updSource) SetActivity(fn func()) { s.touch = fn }

func (s updSource) Progress(p *pb.UpdateProgress) {
	if p == nil {
		return
	}
	if p.RequestId == "" {
		p.RequestId = s.requestID
	}
	session := s.a.cur.Load()
	if s.hostedUpdate {
		session, _ = s.a.currentMTLSSession()
	}
	if session != nil {
		session.send(&pb.ConnectRequest{Message: &pb.ConnectRequest_UpdateProgress{UpdateProgress: p}})
	}
}

func (s updSource) Now() time.Time { return s.a.now() }

func (updSource) LocalNow() time.Time { return time.Now() }

func (s updSource) Failed() []string { return s.a.failedInbounds() }

// Fetch downloads one bundle file and appends to w from offset. VPS agents use the panel's mTLS stream; link-only agents
// use the authenticated link route. Errors are mapped for the updater: busy is ErrRetryLater, unavailable files are
// ErrPermanent.
func (s updSource) Fetch(ctx context.Context, name string, offset uint64, w io.Writer) (uint64, error) {
	return s.fetchPanelSource(ctx, name, offset, w)
}

func (s updSource) fetchLink(ctx context.Context, name string, offset uint64, w io.Writer) (uint64, error) {
	// The edge's update command carries its own token for the /update/ route; anything else uses the session's token on the VPS
	// panel's /fetch/ route. Without either there is nothing to ask with yet: the next session brings a token.
	a := s.a
	token, route := s.token, linkDownloadURL
	if token == "" {
		if p := a.fetchToken.Load(); p != nil {
			token = *p
		}
		route = linkFetchURL
	}
	if token == "" {
		return 0, fmt.Errorf("%w: no link fetch token", update.ErrRetryLater)
	}
	rawURL, err := route(a.linkURL(), a.meta.NodeID, name)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid link download URL: %v", update.ErrPermanent, err)
	}
	idle := update.DefaultIdleTimeout
	if a.upd != nil {
		idle = a.upd.IdleTimeout()
	}
	if a.updateLinkIdle > 0 {
		idle = a.updateLinkIdle
	}
	requestCtx, cancel := context.WithCancel(ctx)
	var stallFired atomic.Bool
	stall := time.AfterFunc(idle, func() {
		stallFired.Store(true)
		cancel()
	})
	defer func() {
		stall.Stop()
		cancel()
	}()
	client, cleanup := a.newLinkHTTPClient()
	if cleanup != nil {
		defer cleanup()
	}
	requestClient := *client
	requestClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	headers := make(http.Header)
	headers.Set("Authorization", "Bearer "+token)
	total, err := rangedGET(requestCtx, &requestClient, rawURL, offset, w, rangedGETPolicy{
		headers: headers,
		parseRange: func(value string, offset uint64) (uint64, error) {
			return parseRangedContentRange(value, offset, 0, false)
		},
		statusError: func(status int) error {
			// the session's token is unknown to the panel (it restarted, or the grace after the session ended): the next
			// session brings a new one, so this is for later, never a failed file
			if status == http.StatusUnauthorized && s.token == "" {
				return fmt.Errorf("%w: the panel does not know the link fetch token", update.ErrRetryLater)
			}
			return &httpStatusError{status: status}
		},
		requestError: func(err error) error {
			if stallFired.Load() && ctx.Err() == nil {
				return errLinkStalled
			}
			return err
		},
		bodyReader: func(r io.Reader) io.Reader { return linkStallReader{r: r, stall: stall, idle: idle, touch: s.touch} },
	})
	if err != nil && stallFired.Load() && ctx.Err() == nil {
		return total, errLinkStalled
	}
	return total, err
}

type linkStallReader struct {
	r     io.Reader
	stall *time.Timer
	idle  time.Duration
	touch func()
}

func (r linkStallReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		r.stall.Reset(r.idle)
		if r.touch != nil {
			r.touch()
		}
	}
	return n, err
}

func linkDownloadURL(linkBase, nodeID, name string) (string, error) {
	return linkRouteURL(linkBase, "/update/", nodeID, name)
}

// linkFetchURL is the VPS panel's LINK FETCH route (agent.proto), which takes the session's fetch token.
func linkFetchURL(linkBase, nodeID, name string) (string, error) {
	return linkRouteURL(linkBase, "/fetch/", nodeID, name)
}

func linkRouteURL(linkBase, route, nodeID, name string) (string, error) {
	if nodeID == "" || name == "" {
		return "", errors.New("node id and file name are required")
	}
	u, err := parseLinkBase(linkBase)
	if err != nil {
		return "", err
	}
	escapedPrefix := strings.TrimRight(u.EscapedPath(), "/")
	u.Path = strings.TrimRight(u.Path, "/") + route + nodeID + "/" + name
	u.RawPath = escapedPrefix + route + url.PathEscape(nodeID) + "/" + url.PathEscape(name)
	u.Scheme = "https"
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.Opaque = ""
	return u.String(), nil
}

// failedInbounds lists the inbounds the engines report FAILED or whose last apply carried an error (a blocked inbound has
// no engine entry), sorted and unique (the same source the doctor reads; safe from any goroutine).
func (a *Agent) failedInbounds() []string {
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, p := range a.protocols {
		for _, h := range a.engines[p].Health() {
			if h.State == plugin.RunFailed {
				add(h.InboundID)
			}
		}
	}
	if f := a.failedApply.Load(); f != nil {
		for _, id := range *f {
			add(id)
		}
	}
	sort.Strings(out)
	return out
}

// updateStatus is what the commit watch asks every tick: is this stream up and settled with the desired state applied,
// and which inbounds are FAILED that were not before the update. The panel sends a desired state only when the node
// lacks it, so "applied" means: nothing is in flight and the last one on this connection was not refused.
func (a *Agent) updateStatus(preFailed []string) update.Status {
	var st update.Status
	at := a.connAt.Load()
	st.Settled = at != 0 && time.Since(time.Unix(0, at)) >= a.commitSettle && a.dsIn.Load() == a.dsDone.Load() && a.dsOK.Load()
	was := map[string]bool{}
	for _, id := range preFailed {
		was[id] = true
	}
	for _, id := range a.failedInbounds() {
		if !was[id] {
			st.NewFailed = append(st.NewFailed, id)
		}
	}
	return st
}

// startUpdate runs once at the start of Run, before anything touches the engines: it acts on the update marker files (Updater.Startup).
// It returns true when the process is being replaced (nothing more should run).
func (a *Agent) startUpdate(ctx context.Context) (stop bool) {
	if a.cfg.Updater == nil {
		return false
	}
	st := a.upd.Startup()
	if o := a.upd.Outcome(); o != nil && o.Outcome == pb.UpdateOutcome_UPDATE_OUTCOME_ROLLED_BACK {
		a.event(pb.Severity_SEVERITY_WARNING, "update_rolled_back", "", map[string]string{
			"from_version": o.FromVersion, "to_version": o.ToVersion, "reason": o.Reason,
		})
	}
	if st.Finish != nil {
		a.execVia(nil, st.Finish)
		return ctx.Err() != nil
	}
	if st.Pending != nil {
		a.upMarker = st.Pending
		go a.commitWatch(ctx, st.Pending)
	}
	return false
}

// commitWatch is the 5-minute window of a new build.
func (a *Agent) commitWatch(ctx context.Context, m *update.Marker) {
	o, fin, err := a.upd.Watch(ctx, a.commitTick, func() update.Status { return a.updateStatus(m.PreFailed) })
	switch {
	case err != nil:
		if ctx.Err() == nil {
			a.log.Error("update watch", "code", "update_watch_failed", "err", err)
		}
	case o != nil:
		a.event(pb.Severity_SEVERITY_INFO, "update_committed", "", map[string]string{
			"from_version": o.FromVersion, "from_built": strconv.FormatInt(o.FromBuilt, 10),
			"to_version": o.ToVersion, "to_built": strconv.FormatInt(o.ToBuilt, 10),
		})
	case fin != nil:
		a.execVia(a.cur.Load(), fin)
	}
}

// applyUpdate answers one UpdateAgent. Everything but the exec itself happens here; the CommandResult is on the wire
// before the engines are drained and the process is replaced.
func (a *Agent) applyUpdate(s *session, r *pb.UpdateAgent) {
	if a.osJobActive() { // dpkg is busy and the host may reboot: not the time to replace this binary
		s.send(cmdResult(&pb.CommandResult{RequestId: r.RequestId, Error: "busy", Detail: "an OS update job is running"}))
		return
	}
	if a.upd == nil {
		s.send(cmdResult(&pb.CommandResult{RequestId: r.RequestId, Error: "unsigned_build"}))
		return
	}
	ctx := s.ctx
	hosted := s.subHostHTTPClient() != nil
	if (hosted || a.linkOnly()) && a.runCtx != nil {
		ctx = a.runCtx
	}
	source := &updSource{a: a, token: r.GetDownloadToken(), requestID: r.RequestId, request: r, hostedUpdate: hosted}
	res, fin := a.upd.Apply(ctx, r, source)
	if hosted {
		a.finishHostedUpdate(ctx, res, fin)
		return
	}
	a.finishCommand(s, res, fin)
}

// A hosted update is owned by the process that accepted it, not by the HTTP/2 stream that delivered it.
// Report to the current authenticated mTLS panel stream before replacing the process.
func (a *Agent) finishHostedUpdate(ctx context.Context, res *pb.CommandResult, fin update.Finish) {
	if res == nil {
		return // a duplicate must not answer for the original run
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var sent *session
	message := cmdResult(res)
	for ctx.Err() == nil {
		if s, _ := a.currentMTLSSession(); s != nil && s.sendWait(ctx, message) {
			sent = s
			break
		}
		sleepCtx(ctx, 100*time.Millisecond)
	}
	if fin != nil {
		a.execVia(sent, fin)
	}
}

func (a *Agent) rollbackUpdate(s *session, r *pb.RollbackAgent) {
	if a.osJobActive() {
		s.send(cmdResult(&pb.CommandResult{RequestId: r.RequestId, Error: "busy", Detail: "an OS update job is running"}))
		return
	}
	if a.upd == nil {
		s.send(cmdResult(&pb.CommandResult{RequestId: r.RequestId, Error: "unsigned_build"}))
		return
	}
	res, fin := a.upd.Rollback(s.ctx, r)
	a.finishCommand(s, res, fin)
}

func (a *Agent) finishCommand(s *session, res *pb.CommandResult, fin update.Finish) {
	if res == nil {
		// A redelivery of a command that is still running: it gets no answer, the original
		// run sends the terminal one for that request id.
		return
	}
	if fin == nil {
		s.send(cmdResult(res))
		return
	}
	s.sendSync(cmdResult(res), 3*time.Second)
	a.execVia(s, fin)
}

// execVia drains the agent and runs fin (the re-exec). The stream gets a half-close first so the last frames (the
// CommandResult) reach the panel, then the engines close their sockets. If fin returns the exec failed: the updater has put
// the previous binary back, so the process exits and the supervisor starts it.
func (a *Agent) execVia(s *session, fin update.Finish) {
	a.exiting.Store(true)
	if s != nil {
		s.drain(execDrain)
	}
	a.closeEngines()
	if err := fin(); err != nil {
		a.log.Error("re-exec failed, exiting", "code", "update_exec_failed", "err", err)
		a.cancel(fmt.Errorf("%w: %v", errExec, err))
	}
}
