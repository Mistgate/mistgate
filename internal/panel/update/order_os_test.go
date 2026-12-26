package update

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/osupdate"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The order check of the OS rollout, like the one of the agent rollout. Only one panel ever runs it (the edge does not), so
// nothing happens in the middle of a pass here.

type osOrderCall struct {
	node  string
	job   string
	reply chan orderReply
}

type osOrderWorld struct {
	*env
	nodes     []string
	calls     []*osOrderCall
	dead      []*osOrderCall
	newCalls  int                        // calls the rules have not looked at yet
	job       map[string]*agentv1.OsJob  // the last job each node got, as its snapshot shows it
	shown     map[string]string          // the id of the job in the node's last snapshot
	view      map[string]string          // and how far it was there
	boots     map[string]int             // reboots of the node
	rebooted  map[string]bool            // the node rebooted in its last job
	jobs      map[string]map[string]int  // rollout/node -> job id -> times sent
	mayAgain  map[string]bool            // the step may go out under a new job id: it went back to the queue
	was       map[string]store.OsStepRow // rollout/node -> the step as last seen
	ro        map[string]store.OsRolloutRow
	order     []string
	cancelled map[string]bool
	late      bool // the answer just given was to a job the step no longer names
	broken    []string
}

func newOsOrderWorld(b *orderBase) *osOrderWorld {
	w := &osOrderWorld{env: b.fresh(), job: map[string]*agentv1.OsJob{}, boots: map[string]int{}, shown: map[string]string{}, view: map[string]string{}, rebooted: map[string]bool{}, jobs: map[string]map[string]int{}, mayAgain: map[string]bool{},
		was: map[string]store.OsStepRow{}, ro: map[string]store.OsRolloutRow{}, cancelled: map[string]bool{}}
	w.nodes = []string{w.osNode("de1"), w.osNode("nl1")}
	for _, node := range w.nodes {
		w.show(node)
	}
	w.fl.onOs = func(node string, req OsJobRequest) (*agentv1.CommandResult, error) {
		c := &osOrderCall{node: node, job: req.JobID, reply: make(chan orderReply, 1)}
		w.fl.mu.Lock()
		w.calls = append(w.calls, c)
		w.newCalls++
		w.fl.mu.Unlock()
		r := <-c.reply
		return r.res, r.err
	}
	return w
}

func (w *osOrderWorld) close() {
	for range 20 {
		for _, c := range append(w.calls, w.dead...) {
			c.reply <- orderReply{err: connect.NewError(connect.CodeCanceled, errors.New("the end"))}
		}
		w.calls, w.dead = nil, nil
		synctest.Wait()
		if len(w.calls) == 0 {
			return
		}
	}
}

func (w *osOrderWorld) faults() []string { return w.broken }

func (w *osOrderWorld) bad(format string, args ...any) {
	w.broken = append(w.broken, fmt.Sprintf(format, args...))
}

func (w *osOrderWorld) active() (store.OsRolloutRow, bool) {
	ro, err := w.st.ActiveOsRollout(w.ctx)
	return ro, err == nil
}

func (w *osOrderWorld) call(node string) int {
	return slices.IndexFunc(w.calls, func(c *osOrderCall) bool { return c.node == node })
}

func (w *osOrderWorld) answer(node string, state, code string, err error) {
	i := w.call(node)
	c := w.calls[i]
	w.calls = slices.Delete(w.calls, i, i+1)
	if ro, ok := w.active(); ok {
		w.late = c.job != w.was[ro.ID+"/"+node].JobID
	}
	if err != nil {
		c.reply <- orderReply{err: err}
		return
	}
	c.reply <- orderReply{res: &agentv1.CommandResult{Ok: true, Params: map[string]string{"state": state, "code": code, "job_id": c.job}}}
}

func (w *osOrderWorld) online(node string) bool {
	w.fl.mu.Lock()
	defer w.fl.mu.Unlock()
	return w.fl.live[node]
}

// running: the node has a job that has not ended.
func (w *osOrderWorld) running(node string) bool {
	return w.job[node] != nil && w.job[node].State == osupdate.StateRunning
}

func (w *osOrderWorld) bootHash(node string) string { return fmt.Sprintf("%016x", w.boots[node]+1) }

// refuses: the node did not start the job of this call.
func (w *osOrderWorld) refuses(node, code string) {
	c := w.calls[w.call(node)]
	if w.job[node].GetJobId() == c.job {
		w.job[node] = nil
	}
	w.answer(node, osupdate.AnswerUnsupported, code, nil)
}

// show stores the node's snapshot with its job, on the boot it is on.
func (w *osOrderWorld) show(node string) {
	w.osStatus(node, func(s *agentv1.OsStatus) {
		s.Job, s.BootIdHash = w.job[node], w.bootHash(node)
	})
	w.shown[node], w.view[node] = w.job[node].GetJobId(), ""
	if j := w.job[node]; j != nil {
		w.view[node] = strings.Join([]string{j.State, j.Phase, j.Code, j.Reboot}, " ")
	}
}

func (w *osOrderWorld) reboot(node string) {
	id := w.job[node].JobId
	w.job[node].Phase, w.job[node].KernelTo = osupdate.PhaseRebooting, kernelNew
	w.show(node)
	w.osEvent(node, "os_reboot_started", map[string]string{"job_id": id, "kernel_from": kernelOld, "kernel_to": kernelNew})
	w.osDown(node)
}

func (w *osOrderWorld) back(node string) {
	if j := w.job[node]; j != nil && j.Phase == osupdate.PhaseRebooting {
		w.boots[node]++
		w.rebooted[node] = true
		j.Phase = "settling"
		w.osBoot(node, w.clk.Now(), kernelNew)
	} else {
		w.fl.mu.Lock()
		w.fl.live[node] = true
		w.fl.mu.Unlock()
	}
	w.show(node)
}

func (w *osOrderWorld) end(node, state string) {
	j := w.job[node]
	reboot := osupdate.RebootNotRequired
	if w.rebooted[node] {
		reboot = osupdate.RebootDone
	}
	j.State, j.Phase, j.Reboot, j.Upgraded = state, "", reboot, 2
	code, params := "os_update_done", map[string]string{"job_id": j.JobId, "upgraded": "2", "reboot": reboot}
	if state == osupdate.StateFailed {
		j.Code, code, params["code"] = osupdate.CodeDiskFull, "os_update_failed", osupdate.CodeDiskFull
	}
	w.osEvent(node, code, params)
	w.show(node)
}

func osOrderEvents(nodes ...string) []orderEvent[*osOrderWorld] {
	active := func(status string) func(*osOrderWorld) bool {
		return func(w *osOrderWorld) bool { ro, ok := w.active(); return ok && (status == "" || ro.Status == status) }
	}
	resume := func(skipFailed bool) func(*osOrderWorld) {
		return func(w *osOrderWorld) {
			_, _ = w.s.resumeOs(w.ctx, "", skipFailed)
		}
	}
	evs := []orderEvent[*osOrderWorld]{
		{name: "pass", can: active(""), do: func(w *osOrderWorld) { w.s.tickOs(w.ctx) }},
		{name: "a minute and a half passes", can: active(""), do: func(w *osOrderWorld) { w.clk.Advance(90 * time.Second) }},
		{name: "two hours pass", can: active(""), do: func(w *osOrderWorld) { w.clk.Advance(2 * time.Hour) }},
		{name: "owner pauses", can: active(store.RolloutRunning), do: func(w *osOrderWorld) { _, _ = w.s.pauseOs(w.ctx, "") }},
		{name: "owner resumes", can: active(store.RolloutPaused), do: resume(false)},
		{name: "owner skips the failed one and resumes", can: active(store.RolloutPaused), do: resume(true)},
		{name: "owner cancels", can: active(""), do: func(w *osOrderWorld) {
			ro, _ := w.active()
			if _, err := w.s.cancelOs(w.ctx, ""); err != nil {
				w.bad("the owner may not cancel: %v", err)
				return
			}
			w.cancelled[ro.ID] = true
		}},
		{name: "owner starts another", can: func(*osOrderWorld) bool { return true }, do: func(w *osOrderWorld) {
			_, _ = w.s.startOs(w.ctx, w.nodes, store.OsModeSecurity, store.OsRebootIfRequired)
		}},
		{name: "panel restarts", can: active(""), do: func(w *osOrderWorld) {
			w.dead, w.calls = append(w.dead, w.calls...), nil
			w.s = w.newService(w.pub)
			w.s.recoverOs(w.ctx)
		}},
	}
	for _, node := range nodes {
		name := strings.TrimPrefix(node, "nod_")
		waits := func(w *osOrderWorld) bool { return w.call(node) >= 0 }
		// a node that showed the job, or ended it, does not then refuse it
		mayRefuse := func(w *osOrderWorld) bool { return waits(w) && w.calls[w.call(node)].job != w.shown[node] }
		runs := func(w *osOrderWorld) bool { return w.running(node) && w.online(node) }
		evs = append(evs,
			orderEvent[*osOrderWorld]{name: name + " accepts", can: waits, do: func(w *osOrderWorld) { w.answer(node, osupdate.AnswerStarted, "", nil) }},
			orderEvent[*osOrderWorld]{name: name + " refuses", can: mayRefuse, do: func(w *osOrderWorld) { w.refuses(node, osupdate.CodeDiskFull) }},
			orderEvent[*osOrderWorld]{name: name + " is busy now", can: mayRefuse, do: func(w *osOrderWorld) { w.refuses(node, osupdate.CodeBusy) }},
			orderEvent[*osOrderWorld]{name: "the answer of " + name + " is lost", can: waits, do: func(w *osOrderWorld) {
				w.answer(node, "", "", connect.NewError(connect.CodeUnavailable, errors.New("stream closed")))
			}},
			orderEvent[*osOrderWorld]{name: name + " reboots", can: func(w *osOrderWorld) bool { return runs(w) && w.job[node].Phase == "installing" }, do: func(w *osOrderWorld) { w.reboot(node) }},
			orderEvent[*osOrderWorld]{name: name + " is gone", can: isOnline(node, true), do: func(w *osOrderWorld) { w.osDown(node) }},
			orderEvent[*osOrderWorld]{name: name + " is back", can: isOnline(node, false), do: func(w *osOrderWorld) { w.back(node) }},
			orderEvent[*osOrderWorld]{name: name + " ends its job", can: runs, do: func(w *osOrderWorld) { w.end(node, osupdate.StateDone) }},
			orderEvent[*osOrderWorld]{name: name + " fails its job", can: runs, do: func(w *osOrderWorld) { w.end(node, osupdate.StateFailed) }},
			orderEvent[*osOrderWorld]{name: name + " passes its checks", can: func(w *osOrderWorld) bool { return w.job[node] != nil }, do: func(w *osOrderWorld) { w.hl.set(node, 1, 1, 0) }},
			orderEvent[*osOrderWorld]{name: name + " fails its checks", can: func(w *osOrderWorld) bool { return w.job[node] != nil }, do: func(w *osOrderWorld) { w.hl.set(node, 1, 0, 1) }},
		)
	}
	return evs
}

func isOnline(node string, online bool) func(*osOrderWorld) bool {
	return func(w *osOrderWorld) bool { return w.online(node) == online }
}

func (w *osOrderWorld) play(ev orderEvent[*osOrderWorld]) {
	before, wasActive := w.active()
	ev.do(w)
	synctest.Wait()
	w.check(ev, before, wasActive)
}

func (w *osOrderWorld) check(ev orderEvent[*osOrderWorld], before store.OsRolloutRow, wasActive bool) {
	ids := w.ids("os_rollout")
	live := 0
	now := map[string]store.OsStepRow{}
	for _, id := range ids {
		ro, err := w.st.OsRollout(w.ctx, id)
		if err != nil {
			w.t.Fatal(err)
		}
		if ro.Active() {
			live++
		}
		if !slices.Contains(w.order, id) {
			w.order = append(w.order, id)
		}
		steps, err := w.st.OsRolloutSteps(w.ctx, id)
		if err != nil {
			w.t.Fatal(err)
		}
		old, seen := w.ro[id]
		if seen && !old.Active() && (ro.Status != old.Status || ro.FinishedAt != old.FinishedAt) {
			w.bad("an ended rollout changed from %s to %s", old.Status, ro.Status)
		}
		if ro.Status == store.RolloutPaused && ro.PauseKey == "" {
			w.bad("paused without a reason")
		}
		if seen && old.Status == store.RolloutPaused && ro.Status == store.RolloutPaused && ro.PauseKey != old.PauseKey &&
			ro.PauseKey != pauseCancelWait && old.PauseKey != pauseOwner {
			w.bad("the pause %s was replaced by %s", old.PauseKey, ro.PauseKey)
		}
		if seen && !w.cancelled[id] {
			if why := pauseBroken(ev.name, old.Status, old.PauseKey, ro.Status, ro.PauseKey); why != "" {
				w.bad("%s", why)
			}
		}
		if key := ro.PauseKey; ro.Status == store.RolloutPaused && key != pauseOwner && key != pauseCancelWait &&
			!slices.ContainsFunc(steps, func(x store.OsStepRow) bool { return x.State == store.OsStepFailed }) {
			w.bad("paused for %s and no step failed", key)
		}
		if w.cancelled[id] && ro.Status != store.RolloutCancelled && (ro.Status != store.RolloutPaused || ro.PauseKey != pauseCancelWait) {
			w.bad("the owner cancelled, and the rollout is %s %s", ro.Status, ro.PauseKey)
		}
		for _, x := range steps {
			key := id + "/" + x.NodeID
			now[key] = x
			if w.cancelled[id] && x.State == store.OsStepPending {
				w.bad("the owner cancelled, and %s is queued", x.NodeName)
			}
			o, ok := w.was[key]
			if ok && x.State == store.OsStepPending && o.State != store.OsStepPending {
				w.mayAgain[key] = true
				if o.State != store.OsStepFailed && w.running(x.NodeID) && w.job[x.NodeID].JobId == o.JobID {
					w.bad("%s is queued again and works on its job", x.NodeName)
				}
			}
			retried := strings.Contains(ev.name, "resumes") && o.State == store.OsStepFailed
			if w.late && (x.State != o.State || !x.AckedAt.Equal(o.AckedAt)) {
				w.bad("an answer about an older job moved the step of %s from %s to %s", x.NodeName, o.State, x.State)
			}
			if ok && o.Decided() && !retried && (x.State != o.State || x.ErrorKey != o.ErrorKey) {
				w.bad("the decided step of %s changed from %s to %s", x.NodeName, o.State, x.State)
			}
		}
		w.ro[id] = ro
	}
	if live > 1 {
		w.bad("%d rollouts are active", live)
	}
	for _, c := range w.calls[len(w.calls)-w.newCalls:] { // the commands sent by this event
		ro, ok := w.active()
		if !ok {
			w.bad("a job went to %s and no rollout is active", c.node)
			ro.ID = "none"
		}
		key := ro.ID + "/" + c.node
		if w.jobs[key] == nil {
			w.jobs[key] = map[string]int{}
			w.mayAgain[key] = true
		}
		again := w.jobs[key][c.job] > 0
		if !again && !w.mayAgain[key] {
			w.bad("%s got a second job in the same step", c.node)
		}
		w.mayAgain[key] = false
		if w.jobs[key][c.job]++; w.jobs[key][c.job] > maxOsResends {
			w.bad("%s got the job %d times", c.node, w.jobs[key][c.job])
		}
		if x := now[key]; x.JobID != c.job {
			w.bad("%s got a job the step does not name", c.node)
		}
		if !again && wasActive && before.Status == store.RolloutPaused && before.ID == ro.ID && ro.Status == store.RolloutPaused {
			w.bad("%s got a job while the rollout was paused", c.node)
		}
		if !again && w.cancelled[ro.ID] {
			w.bad("%s got a job after the owner cancelled", c.node)
		}
		if c.node == w.nodes[1] {
			first := now[ro.ID+"/"+w.nodes[0]]
			switch {
			case !first.Decided():
				w.bad("%s got a job before the first node was decided", c.node)
			case first.State == store.OsStepFailed: // a resume queues it again or skips it
				w.bad("%s got a job after the first node failed", c.node)
			}
		}
		if !again || w.job[c.node] == nil {
			w.job[c.node] = running(c.job, "installing") // the node works on it whether or not its answer arrives
			w.rebooted[c.node] = false
		}
	}
	w.newCalls = 0
	w.was, w.late = now, false
}

func (w *osOrderWorld) settle() {
	for range 16 {
		if _, ok := w.active(); !ok {
			break
		}
		for _, node := range w.nodes {
			for w.call(node) >= 0 {
				w.play(orderEvent[*osOrderWorld]{name: "the node answers", do: func(w *osOrderWorld) { w.answer(node, osupdate.AnswerStarted, "", nil) }})
			}
			if !w.online(node) {
				w.back(node)
			}
			if w.running(node) {
				w.show(node)
				w.end(node, osupdate.StateDone)
			}
			w.hl.set(node, 1, 1, 0)
		}
		w.play(orderEvent[*osOrderWorld]{name: "pass", do: func(w *osOrderWorld) { w.s.tickOs(w.ctx) }})
		w.clk.Advance(10 * time.Minute)
	}
	if ro, ok := w.active(); ok {
		if ro.Status != store.RolloutPaused || ro.PauseKey == pauseCancelWait {
			w.bad("the nodes answered, the time passed, and the rollout is still %s %s", ro.Status, ro.PauseKey)
		}
		if _, err := w.s.cancelOs(w.ctx, ""); err != nil {
			w.bad("a rollout that stands cannot be cancelled: %v", err)
		}
		if ro, ok := w.active(); ok {
			w.bad("cancelled with nothing in flight and still %s %s", ro.Status, ro.PauseKey)
		}
	}
	if err := w.s.beginPanelUpdate(w.ctx); err != nil {
		w.bad("the rollout is over and the panel may not be updated: %v", err)
	}
}

func (w *osOrderWorld) state() string {
	var b strings.Builder
	now := w.clk.Now()
	ago := func(t time.Time) string {
		if t.IsZero() {
			return "-"
		}
		return now.Sub(t).String()
	}
	// Job ids are random: a job is called by the number of its first mention here, so two histories are one state only when the
	// step, the node, its snapshot and the waiting calls name the same jobs among themselves.
	var jobs []string
	num := func(id string) int {
		if id == "" {
			return -1
		}
		if !slices.Contains(jobs, id) {
			jobs = append(jobs, id)
		}
		return slices.Index(jobs, id)
	}
	current := ""
	for _, id := range w.order {
		ro := w.ro[id]
		fmt.Fprintf(&b, "%s %s %v|", ro.Status, ro.PauseKey, w.cancelled[id])
		if !ro.Active() {
			continue
		}
		current = id
		for _, n := range w.nodes {
			x := w.was[id+"/"+n]
			fmt.Fprintf(&b, "%s %s %s ×%d sent %s acked %s phase %s reboot %s back %s retried %s after %s since %s again %v job %d same boot %v|", x.State, x.ErrorKey, x.Phase, x.Sends, ago(x.SentAt),
				ago(x.AckedAt), ago(x.PhaseAt), ago(x.RebootAt), ago(x.BackAt), x.Params[osRetryCount], x.Params[osRetryAfter], x.Params[osRetrySince], w.mayAgain[id+"/"+n],
				num(x.JobID), x.Params["boot_hash"] == w.bootHash(n))
		}
	}
	for _, n := range w.nodes {
		row, err := w.st.Node(w.ctx, n)
		if err != nil {
			w.t.Fatal(err)
		}
		j := w.job[n]
		fmt.Fprintf(&b, "\n%s %v gone %s booted %s checks %d/%d inflight %v failing %s", n, w.online(n), ago(row.LastDisconnectedAt), ago(row.BootAt), w.hl.ok[n], w.hl.failed[n], w.s.osInflight[n], ago(w.s.failing[n]))
		if j != nil {
			fmt.Fprintf(&b, " job %d %s %s %s rebooted %v", num(j.JobId), j.State, j.Phase, j.Code, w.rebooted[n])
		}
		fmt.Fprintf(&b, " shown %d %s", num(w.shown[n]), w.view[n])
	}
	for _, c := range w.calls {
		fmt.Fprintf(&b, "\nwaits %s job %d", c.node, num(c.job))
	}
	for _, n := range w.nodes { // every job of the step counts for the rules, the ones nobody names any more (-1) as well
		var sent []string
		for id, times := range w.jobs[current+"/"+n] {
			sent = append(sent, fmt.Sprintf("%d×%d", slices.Index(jobs, id), times))
		}
		slices.Sort(sent)
		fmt.Fprintf(&b, "\nsent %s %v", n, sent)
	}
	return b.String()
}

func TestOsRolloutInEveryOrder(t *testing.T) {
	sent := []string{"owner starts another", "pass"}
	again := []string{"the answer of de1 is lost", "a minute and a half passes", "pass"}
	thrice := append(append(append(slices.Clone(sent), again...), again...), again[:1]...)
	back := append(slices.Clone(sent), "de1 accepts", "de1 reboots", "pass", "de1 is back", "pass")
	second := append(slices.Clone(back), "de1 ends its job", "de1 passes its checks", "pass", "pass")
	late := append(slices.Clone(sent), "de1 fails its job", "pass", "owner cancels", "owner starts another", "pass")
	inEveryOrder(t, newOsOrderWorld, osOrderEvents("nod_de1", "nod_nl1"), []orderStart{
		{"just started", sent[:1]},
		{"the first node has the job", sent},
		{"the first node lost three answers", thrice},
		{"the first node is back from the reboot", back},
		{"the last node has the job", second},
		{"the first node owes an answer to the rollout before", late},
	})
}
