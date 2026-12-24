//go:build !js

package mcp

import (
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	panelupdate "github.com/mistgate/mistgate/internal/panel/update"
	"github.com/mistgate/mistgate/internal/release"
)

// The projections: every tool has its own output struct and builds it from the fields it chose.
// A proto message is never marshalled to an agent, so a field added to the API does not reach an agent until someone adds
// it here. Strings that came from data (names, notes, event and alert parameters, log lines) go through clean.
//
// Never projected, on purpose: node addresses and certificate pins, subscription links, device keys and configs,
// the exit IP of a check, anything of the token store.

func nm(s string) string { return clean(s, maxName) }

var mcpOSPackage = regexp.MustCompile("^[a-z0-9][a-z0-9.+-]{0,63}$")
var mcpOSPendingPackage = regexp.MustCompile("^[a-z0-9][a-z0-9.+-]{1,62}(:[a-z0-9][a-z0-9-]{0,31})?$")
var mcpOSLockHolder = regexp.MustCompile("^[A-Za-z0-9._-]{1,15}$")

type osJobV struct {
	ID            string `json:"id,omitempty"`
	Action        string `json:"action,omitempty"`
	Mode          string `json:"mode,omitempty"`
	State         string `json:"state,omitempty"`
	Phase         string `json:"phase,omitempty"`
	Started       int64  `json:"started_unix,omitempty"`
	Updated       int64  `json:"updated_unix,omitempty"`
	Finished      int64  `json:"finished_unix,omitempty"`
	Code          string `json:"code,omitempty"`
	Reason        string `json:"reason,omitempty"`
	NoteCode      string `json:"note_code,omitempty"`
	Note          string `json:"note,omitempty"`
	NoteUntrusted bool   `json:"note_untrusted,omitempty"`
	LockHolder    string `json:"apt_lock_holder,omitempty"`
	LockMinutes   uint32 `json:"apt_lock_minutes,omitempty"`
	Upgraded      uint32 `json:"upgraded,omitempty"`
	Reboot        string `json:"reboot,omitempty"`
	HeldReason    string `json:"held_reason,omitempty"`
	KernelFrom    string `json:"kernel_from,omitempty"`
	KernelTo      string `json:"kernel_to,omitempty"`
}

type osStatusV struct {
	MeasuredUnix     int64    `json:"measured_unix"`
	DistroID         string   `json:"distro_id,omitempty"`
	DistroVersion    string   `json:"distro_version,omitempty"`
	Pending          uint32   `json:"pending"`
	Security         uint32   `json:"security"`
	SecurityPending  []string `json:"security_pending"`
	SecurityStuck    []string `json:"security_stuck"`
	Notable          []string `json:"notable"`
	KernelRunning    string   `json:"kernel_running,omitempty"`
	KernelNewest     string   `json:"kernel_newest,omitempty"`
	Reboot           bool     `json:"reboot_required"`
	Reasons          []string `json:"reboot_reasons"`
	Held             []string `json:"held"`
	Apt              string   `json:"apt,omitempty"`
	AptLockHolder    string   `json:"apt_lock_holder,omitempty"`
	AptLockSinceUnix int64    `json:"apt_lock_since_unix,omitempty"`
	HalfConfigured   []string `json:"half_configured"`
	ListsUnix        int64    `json:"lists_unix"`
	DpkgUnix         int64    `json:"dpkg_unix"`
	AutoUpdates      string   `json:"auto_updates,omitempty"`
	AutoReboot       bool     `json:"auto_reboot"`
	AwgModuleNext    string   `json:"awg_module_next,omitempty"`
	// Kernels is the per-kernel table (newest first, at most 8); RebootBlockers are the job codes a reboot would be refused with
	// right now. Both are absent from an agent that predates them.
	Kernels        []osKernelV `json:"kernels,omitempty"`
	AwgSource      string      `json:"awg_source,omitempty"`
	RebootBlockers []string    `json:"reboot_blockers,omitempty"`
	Container      string      `json:"container,omitempty"`
	BootIDHash     string      `json:"boot_id_hash,omitempty"`
	Job            *osJobV     `json:"job,omitempty"`
	Error          string      `json:"error,omitempty"`
}

type osKernelV struct {
	Version   string `json:"version"`
	Running   bool   `json:"running"`
	NextBoot  bool   `json:"next_boot"`
	Candidate bool   `json:"candidate"`
	Image     bool   `json:"image"`
	Initrd    bool   `json:"initrd"`
	GrubEntry bool   `json:"grub_entry"`
	Headers   string `json:"headers"`
	Module    string `json:"module,omitempty"`
	Packages  string `json:"packages"`
}

type osNodeV struct {
	NodeID      string     `json:"node_id"`
	Name        string     `json:"name"`
	Connected   bool       `json:"connected"`
	Supported   bool       `json:"supported"`
	OnlineUsers uint32     `json:"online_users"`
	Inbounds    uint32     `json:"inbounds"`
	OnPanel     bool       `json:"on_panel_server"`
	State       string     `json:"state"`
	Status      *osStatusV `json:"status,omitempty"`
	// UpdateCapable is whether the agent can run an OS job; UpdateBlock and RebootBlock say why the panel would refuse one now
	// (the keys of the admin's os.block.*), empty when it would not.
	UpdateCapable  bool   `json:"update_capable"`
	UpdateBlock    string `json:"update_block,omitempty"`
	UpdateBlockAll string `json:"update_block_all,omitempty"`
	RebootBlock    string `json:"reboot_block,omitempty"`
	// RebootPossible is the Unix time from which a reboot is possible again (RebootBlock is reboot_wait until then), absent when now.
	RebootPossible int64 `json:"reboot_possible_unix,omitempty"`
}

type osStepV struct {
	NodeID         string `json:"node_id"`
	Name           string `json:"name"`
	State          string `json:"state"`
	JobID          string `json:"job_id,omitempty"`
	Phase          string `json:"phase,omitempty"`
	KernelFrom     string `json:"kernel_from,omitempty"`
	KernelTo       string `json:"kernel_to,omitempty"`
	Sent           int64  `json:"sent_unix,omitempty"`
	Finished       int64  `json:"finished_unix,omitempty"`
	Error          string `json:"error,omitempty"`
	Code           string `json:"code,omitempty"`
	Package        string `json:"package,omitempty"`
	Upgraded       string `json:"upgraded,omitempty"`
	Reboot         string `json:"reboot,omitempty"`
	AptLockHolder  string `json:"apt_lock_holder,omitempty"`
	AptLockMinutes uint32 `json:"apt_lock_minutes,omitempty"`
	NoteCode       string `json:"note_code,omitempty"`
	Note           string `json:"note,omitempty"`
	NoteUntrusted  bool   `json:"note_untrusted,omitempty"`
	RetryCount     uint32 `json:"retry_count,omitempty"`
	RetryCode      string `json:"retry_code,omitempty"`
	// As in rolloutStepV: the profiles that did not pass the gate after the job, and those not held against it.
	FailedProfiles  []profileFailV `json:"failed_profiles,omitempty"`
	FailedMore      int            `json:"failed_more,omitempty"`
	SkippedProfiles []string       `json:"skipped_profiles,omitempty"`
	SkippedMore     int            `json:"skipped_more,omitempty"`
}

// osRolloutV is the active OS rollout, else the last one. Names and packages are untrusted input.
type osRolloutV struct {
	ID                  string         `json:"id"`
	Status              string         `json:"status"`
	Mode                string         `json:"mode"`
	Reboot              string         `json:"reboot"`
	PauseKey            string         `json:"pause_key,omitempty"`
	PauseFailedProfiles []profileFailV `json:"pause_failed_profiles,omitempty"`
	PauseFailedMore     int            `json:"pause_failed_more,omitempty"`
	Created             int64          `json:"created_unix"`
	Finished            int64          `json:"finished_unix,omitempty"`
	Steps               []osStepV      `json:"steps"`
}

// OsUpdatesV is the os_updates_status result; package and node strings are untrusted input.
type OsUpdatesV struct {
	NowUnix          int64       `json:"now_unix"`
	Nodes            []osNodeV   `json:"nodes"`
	PanelHost        *osStatusV  `json:"panel_host,omitempty"`
	ScheduleTimezone int32       `json:"schedule_timezone_offset_minutes"`
	Rollout          *osRolloutV `json:"rollout,omitempty"`
	Truncated        bool        `json:"truncated,omitempty"`
}

func (v *OsUpdatesV) shrink() bool {
	v.Truncated = true
	if len(v.Nodes) > 1 {
		v.Nodes = v.Nodes[:len(v.Nodes)/2]
		return true
	}
	if v.PanelHost != nil {
		v.PanelHost.Notable = nil
		v.PanelHost.Held = nil
		v.PanelHost.HalfConfigured = nil
		v.PanelHost.SecurityPending = nil
		v.PanelHost.SecurityStuck = nil
		return true
	}
	return false
}

func osStatusView(s *agentv1.OsStatus) *osStatusV {
	if s == nil {
		return nil
	}
	v := &osStatusV{
		MeasuredUnix: s.GetMeasuredUnix(), DistroID: clean(s.GetDistroId(), 64), DistroVersion: clean(s.GetDistroVersion(), 64),
		Pending: s.GetPending(), Security: s.GetSecurity(), SecurityPending: []string{}, SecurityStuck: []string{}, Notable: []string{}, KernelRunning: noAddr(clean(s.GetKernelRunning(), 128)),
		KernelNewest: noAddr(clean(s.GetKernelNewest(), 128)), Reboot: s.GetRebootRequired(), Reasons: []string{}, Held: []string{},
		Apt: clean(s.GetApt(), 32), HalfConfigured: []string{}, ListsUnix: s.GetListsUnix(), DpkgUnix: s.GetDpkgUnix(),
		AutoUpdates: clean(s.GetAutoUpdates(), 32), AutoReboot: s.GetAutoReboot(), AwgModuleNext: clean(s.GetAwgModuleNext(), 32),
		Container: noAddr(clean(s.GetContainer(), 64)), BootIDHash: clean(s.GetBootIdHash(), 16), Error: clean(s.GetError(), 32),
	}
	if mcpOSLockHolder.MatchString(s.GetAptLockHolder()) {
		v.AptLockHolder = noAddr(clean(s.GetAptLockHolder(), 15))
		v.AptLockSinceUnix = s.GetAptLockSinceUnix()
	}
	for _, name := range s.GetSecurityPending() {
		if mcpOSPendingPackage.MatchString(name) {
			v.SecurityPending = append(v.SecurityPending, noAddr(clean(name, 96)))
		}
	}
	for _, name := range s.GetSecurityStuck() {
		if mcpOSPendingPackage.MatchString(name) {
			v.SecurityStuck = append(v.SecurityStuck, noAddr(clean(name, 96)))
		}
	}
	for _, raw := range s.GetNotable() {
		parts := strings.Fields(raw)
		if len(parts) != 4 || !mcpOSPackage.MatchString(parts[0]) || (parts[3] != "s" && parts[3] != "-") {
			continue
		}
		v.Notable = append(v.Notable, strings.Join([]string{noAddr(clean(parts[0], 64)), clean(parts[1], 80), clean(parts[2], 80), parts[3]}, " "))
	}
	for _, name := range s.GetRebootReasons() {
		if name == "kernel" || mcpOSPackage.MatchString(name) {
			v.Reasons = append(v.Reasons, noAddr(clean(name, 64)))
		}
	}
	for _, name := range s.GetHeld() {
		if mcpOSPackage.MatchString(name) {
			v.Held = append(v.Held, noAddr(clean(name, 64)))
		}
	}
	for _, name := range s.GetHalfConfigured() {
		if mcpOSPackage.MatchString(name) {
			v.HalfConfigured = append(v.HalfConfigured, noAddr(clean(name, 64)))
		}
	}
	for _, k := range s.GetKernels() {
		v.Kernels = append(v.Kernels, osKernelV{Version: noAddr(clean(k.GetVersion(), 128)), Running: k.GetRunning(), NextBoot: k.GetNextBoot(),
			Candidate: k.GetCandidate(), Image: k.GetImage(), Initrd: k.GetInitrd(), GrubEntry: k.GetGrubEntry(), Headers: clean(k.GetHeaders(), 16),
			Module: clean(k.GetModule(), 16), Packages: clean(k.GetPackages(), 24)})
	}
	v.AwgSource = clean(s.GetAwgSource(), 32)
	for _, code := range s.GetRebootBlockers() {
		v.RebootBlockers = append(v.RebootBlockers, clean(code, 32))
	}
	if j := s.GetJob(); j != nil {
		noteCode := ""
		if j.GetNoteCode() == "security_leftover_failed" {
			noteCode = j.GetNoteCode()
		}
		lockHolder := ""
		if mcpOSLockHolder.MatchString(j.GetAptLockHolder()) {
			lockHolder = j.GetAptLockHolder()
		}
		v.Job = &osJobV{ID: clean(j.GetJobId(), 80), Action: clean(j.GetAction(), 24), Mode: clean(j.GetMode(), 16),
			State: clean(j.GetState(), 24), Phase: clean(j.GetPhase(), 32), Started: j.GetStartedUnix(), Updated: j.GetUpdatedUnix(),
			Finished: j.GetFinishedUnix(), Code: clean(j.GetCode(), 48), Reason: noAddr(clean(j.GetReason(), 160)),
			NoteCode: noteCode, Note: noAddr(clean(j.GetNote(), 160)), NoteUntrusted: j.GetNote() != "",
			LockHolder: lockHolder, LockMinutes: j.GetAptLockMinutes(),
			Upgraded: j.GetUpgraded(), Reboot: clean(j.GetReboot(), 24), HeldReason: clean(j.GetHeldReason(), 32),
			KernelFrom: noAddr(clean(j.GetKernelFrom(), 128)), KernelTo: noAddr(clean(j.GetKernelTo(), 128))}
	}
	return v
}

func osUpdatesView(r *adminv1.GetOsUpdatesResponse) *OsUpdatesV {
	v := &OsUpdatesV{NowUnix: r.GetNowUnix(), Nodes: []osNodeV{}, PanelHost: osStatusView(r.GetPanelHost()),
		ScheduleTimezone: r.GetScheduleTimezoneOffsetMinutes()}
	for _, n := range r.GetNodes() {
		v.Nodes = append(v.Nodes, osNodeV{NodeID: clean(n.GetNodeId(), 80), Name: nm(n.GetName()), Connected: n.GetConnected(),
			Supported: n.GetSupported(), OnlineUsers: n.GetOnlineUsers(), Inbounds: n.GetInbounds(), OnPanel: n.GetOnPanelServer(),
			State: enumName("OS_UPDATE_STATE_", n.GetState().String()), Status: osStatusView(n.GetStatus()),
			UpdateCapable: n.GetUpdateCapable(), UpdateBlock: clean(n.GetUpdateBlock(), 24), UpdateBlockAll: clean(n.GetUpdateBlockAll(), 24),
			RebootBlock: clean(n.GetRebootBlock(), 24), RebootPossible: n.GetRebootPossibleUnix()})
	}
	if ro := r.GetRollout(); ro != nil {
		rv := &osRolloutV{ID: clean(ro.GetId(), 60), Status: enumName("OS_ROLLOUT_STATUS_", ro.GetStatus().String()), Mode: enumName("OS_ROLLOUT_MODE_", ro.GetMode().String()),
			Reboot: enumName("OS_REBOOT_POLICY_", ro.GetReboot().String()), PauseKey: clean(ro.GetPauseKey(), 32), Created: ro.GetCreatedUnix(), Finished: ro.GetFinishedUnix(), Steps: []osStepV{}}
		rv.PauseFailedProfiles, rv.PauseFailedMore = failedProfilesView(ro.GetPauseParams())
		for _, st := range ro.GetSteps() {
			p := st.GetParams()
			note := noAddr(clean(p["note"], 160))
			lockMinutes, _ := strconv.ParseUint(p["apt_lock_minutes"], 10, 32)
			lockHolder := ""
			if mcpOSLockHolder.MatchString(p["apt_lock_holder"]) {
				lockHolder = p["apt_lock_holder"]
			}
			noteCode := ""
			if p["note_code"] == "security_leftover_failed" {
				noteCode = p["note_code"]
			}
			step := osStepV{NodeID: clean(st.GetNodeId(), 80), Name: nm(st.GetNodeName()), State: enumName("OS_STEP_STATE_", st.GetState().String()),
				JobID: clean(st.GetJobId(), 60), Phase: clean(st.GetPhase(), 24), KernelFrom: noAddr(clean(st.GetKernelFrom(), 128)), KernelTo: noAddr(clean(st.GetKernelTo(), 128)),
				Sent: st.GetSentUnix(), Finished: st.GetFinishedUnix(), Error: clean(st.GetErrorKey(), 32), Code: clean(p["code"], 32), Package: noAddr(clean(p["package"], 64)),
				Upgraded: clean(p["upgraded"], 8), Reboot: clean(p["reboot"], 16), AptLockHolder: lockHolder, AptLockMinutes: uint32(lockMinutes),
				NoteCode: noteCode, Note: note, NoteUntrusted: p["note"] != "", RetryCount: st.GetRetryCount(), RetryCode: clean(st.GetRetryCode(), 32)}
			step.FailedProfiles, step.FailedMore = failedProfilesView(p)
			step.SkippedProfiles, step.SkippedMore = skippedProfilesView(p)
			rv.Steps = append(rv.Steps, step)
		}
		v.Rollout = rv
	}
	return v
}

func sumUsers(pc []*adminv1.ProtocolCount) uint32 {
	var n uint32
	for _, p := range pc {
		n += p.GetUsers()
	}
	return n
}

func onlineByProtocol(pc []*adminv1.ProtocolCount) map[string]uint32 {
	if len(pc) == 0 {
		return nil
	}
	m := make(map[string]uint32, len(pc))
	for _, p := range pc {
		m[clean(p.GetProtocol(), 40)] += p.GetUsers()
	}
	return m
}

func nodeStatus(s adminv1.NodeStatus) string { return enumName("NODE_STATUS_", s.String()) }

// ---------------------------------------------------------------------------------------------------------------------
// fleet_status

type nodeBriefV struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Country string   `json:"country,omitempty"`
	Status  string   `json:"status"`
	Reason  string   `json:"reason,omitempty"`
	Online  uint32   `json:"online_users"`
	DownBps uint64   `json:"down_bps"`
	UpBps   uint64   `json:"up_bps"`
	CPUPct  *float32 `json:"cpu_pct,omitempty"`
}

type topConsumerV struct {
	UserID   string `json:"user_id"`
	UserName string `json:"user_name"`
	NodeID   string `json:"node_id"`
	NodeName string `json:"node_name"`
	DownBps  uint64 `json:"down_bps"`
}

// FleetStatusV is the fleet_status result.
type FleetStatusV struct {
	NodesTotal     uint32         `json:"nodes_total"`
	NodesProblem   uint32         `json:"nodes_problem"`
	UsersOnline    uint32         `json:"users_online"`
	AlertsActive   uint32         `json:"alerts_active"`
	AlertsCritical uint32         `json:"alerts_critical"`
	Nodes          []nodeBriefV   `json:"nodes"`
	TopConsumers   []topConsumerV `json:"top_consumers,omitempty"`
	Truncated      bool           `json:"truncated,omitempty"`
}

func (v *FleetStatusV) shrink() bool {
	v.Truncated = true
	return cut(&v.TopConsumers) || cut(&v.Nodes)
}

func fleetStatusView(r *adminv1.OverviewResponse) *FleetStatusV {
	v := &FleetStatusV{
		NodesTotal: r.GetNodesTotal(), NodesProblem: r.GetNodesProblem(), UsersOnline: r.GetUsersOnline(),
		AlertsActive: r.GetAlertsActive(), AlertsCritical: r.GetAlertsCritical(),
		Nodes: []nodeBriefV{},
	}
	for _, n := range r.GetNodes() {
		b := nodeBriefV{
			ID: n.GetId(), Name: nm(n.GetName()), Country: clean(n.GetCountryCode(), 8),
			Status: nodeStatus(n.GetStatus()), Reason: clean(n.GetReason().GetCode(), 60),
			Online: sumUsers(n.GetOnline()), DownBps: n.GetDownBps(), UpBps: n.GetUpBps(),
		}
		if n.GetHasMetrics() {
			c := n.GetCpuPct()
			b.CPUPct = &c
		}
		v.Nodes = append(v.Nodes, b)
	}
	for i, t := range r.GetTopConsumers() {
		if i == 10 {
			break
		}
		v.TopConsumers = append(v.TopConsumers, topConsumerV{
			UserID: t.GetUserId(), UserName: nm(t.GetUserName()), NodeID: t.GetNodeId(), NodeName: nm(t.GetNodeName()),
			DownBps: t.GetDownBps(),
		})
	}
	return v
}

// ---------------------------------------------------------------------------------------------------------------------
// node_get, node_metrics

type inboundV struct {
	ID                    string `json:"id"`
	Profile               string `json:"profile"`
	Protocol              string `json:"protocol"`
	AwgVersion            string `json:"awg_version,omitempty"` // of an "awg" profile: "3.1", "2.0", or "wg" for plain WireGuard
	Port                  uint32 `json:"port"`
	PublicPort            uint32 `json:"public_port,omitempty"`
	State                 string `json:"state"`
	LastError             string `json:"last_error,omitempty"`
	DirectInSubscriptions bool   `json:"direct_in_subscriptions"`
	CDN                   bool   `json:"cdn"`
	// RealityTarget is what a VLESS REALITY server shows strangers: "self" (the node's own site) or host:port; RealityTargetOverride the
	// part of it this node chose itself (empty = the profile's target).
	RealityTarget         string `json:"reality_target,omitempty"`
	RealityTargetOverride string `json:"reality_target_override,omitempty"`
}

type onlineUserV struct {
	UserID      string `json:"user_id"`
	UserName    string `json:"user_name"`
	Protocol    string `json:"protocol"`
	Device      string `json:"device,omitempty"`
	ConnectedAt int64  `json:"connected_unix"`
	DownBps     uint64 `json:"down_bps"`              // the person's whole rate on this node, not this row's share
	Connections int    `json:"connections,omitempty"` // more than one: the node reported this row that many times
}

type topUserV struct {
	UserID   string `json:"user_id"`
	UserName string `json:"user_name"`
	Bytes    uint64 `json:"bytes"`
}

type factsV struct {
	Hostname  string   `json:"hostname,omitempty"`
	OS        string   `json:"os,omitempty"`
	Kernel    string   `json:"kernel,omitempty"`
	Arch      string   `json:"arch,omitempty"`
	CPUCount  uint32   `json:"cpu_count"`
	RAMTotal  uint64   `json:"ram_total_bytes"`
	DiskTotal uint64   `json:"disk_total_bytes"`
	Virt      string   `json:"virt,omitempty"`
	HasIPv6   bool     `json:"has_ipv6"`
	Engines   []string `json:"engines,omitempty"`
}

// NodeGetV is the node_get result.
type NodeGetV struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Country       string            `json:"country,omitempty"`
	Location      string            `json:"location,omitempty"`
	Provider      string            `json:"provider,omitempty"`
	Status        string            `json:"status"`
	Reason        string            `json:"reason,omitempty"`
	Protocols     []string          `json:"protocols,omitempty"`
	AgentVersion  string            `json:"agent_version,omitempty"`
	UptimeS       uint64            `json:"uptime_s"`
	LastSeenUnix  int64             `json:"last_seen_unix"`
	CreatedUnix   int64             `json:"created_unix"`
	Warp          string            `json:"warp,omitempty"`
	Facts         *factsV           `json:"facts,omitempty"`
	Inbounds      []inboundV        `json:"inbounds"`
	OnlineByProto map[string]uint32 `json:"online_by_protocol,omitempty"`
	OnlineUsers   []onlineUserV     `json:"online_users,omitempty"`
	OnlineTotal   uint32            `json:"online_total"`
	Notes         string            `json:"notes,omitempty"`
	// IPv6 is the node's IPv6 entry (an extra "· IPv6" server in the subscriptions): whether it is on, whether the node can take
	// one, and the latest check of the address. Never the address.
	IPv6 *ipv6EntryV `json:"ipv6,omitempty"`
	// Sharing is who the node is handed out to: its mode (all, listed or none), the groups that receive it with their members, how many active people really get it (people_receiving) and how many
	// are held back by their own list (people_held_by_list), and idle when nobody has received a node with a running server for more than a day.
	Sharing *nodeSharingV `json:"sharing,omitempty"`
	// SilentPorts are the ports people stopped reaching while the same devices still connect through other servers of the fleet (the
	// silent-port detector, counted hourly from the connection statistics), with the second source: checks and reports by name. No address.
	SilentPorts []silentPortV `json:"silent_ports,omitempty"`
	Truncated   bool          `json:"truncated,omitempty"`
}

// silentPortV is one finding of the silent-port detector. An empty inbound_id is the node's whole address (ports lists the silent ones).
type silentPortV struct {
	InboundID    string            `json:"inbound_id,omitempty"`
	Profile      string            `json:"profile,omitempty"`
	Protocol     string            `json:"protocol,omitempty"`
	Port         uint32            `json:"port,omitempty"`
	Network      string            `json:"network,omitempty"`
	State        string            `json:"state"`
	Reason       string            `json:"reason,omitempty"`
	Variant      string            `json:"variant,omitempty"`
	SinceUnix    int64             `json:"since_unix,omitempty"`
	Baseline     uint32            `json:"baseline_devices,omitempty"`
	Moved        uint32            `json:"moved_devices,omitempty"`
	MovedPeople  uint32            `json:"moved_people,omitempty"`
	Stayed       uint32            `json:"stayed_devices,omitempty"`
	Confirm      string            `json:"confirm,omitempty"`
	Evidence     []silentEvidenceV `json:"evidence,omitempty"`
	Ports        []uint32          `json:"ports,omitempty"`
	IPv6Entry    bool              `json:"ipv6_entry,omitempty"`
	IPv6Verdict  string            `json:"ipv6_verdict,omitempty"`
	RelayEntries []string          `json:"relay_entries,omitempty"`
	JudgedUnix   int64             `json:"judged_unix,omitempty"`
}

type silentEvidenceV struct {
	Source  string `json:"source"`
	Verdict string `json:"verdict"`
	By      string `json:"by,omitempty"`
	AtUnix  int64  `json:"at_unix,omitempty"`
	Count   uint32 `json:"count,omitempty"`
}

func (v *NodeGetV) shrink() bool {
	v.Truncated = true
	return cut(&v.OnlineUsers) || cut(&v.Inbounds) || v.Sharing != nil && cut(&v.Sharing.Groups) || cut(&v.SilentPorts)
}

func nodeGetView(r *adminv1.GetNodeResponse) *NodeGetV {
	n := r.GetNode()
	v := &NodeGetV{
		ID: n.GetId(), Name: nm(n.GetName()), Country: clean(n.GetCountryCode(), 8), Location: nm(n.GetLocation()),
		Provider: nm(n.GetProvider()), Status: nodeStatus(n.GetStatus()), Reason: clean(n.GetReason().GetCode(), 60),
		AgentVersion: clean(n.GetAgentVersion(), 60), UptimeS: n.GetUptimeS(), LastSeenUnix: n.GetLastSeenUnix(),
		CreatedUnix: r.GetCreatedUnix(), Inbounds: []inboundV{},
		OnlineByProto: onlineByProtocol(n.GetOnline()), OnlineTotal: sumUsers(n.GetOnline()),
		Notes: clean(r.GetNotes(), maxNote),
	}
	for _, p := range n.GetProtocols() {
		v.Protocols = append(v.Protocols, clean(p, 40))
	}
	if x := n.GetIpv6(); x != nil {
		v.IPv6 = ipv6EntryView(x)
	}
	for _, p := range r.GetSilentPorts() {
		sp := silentPortV{InboundID: p.GetInboundId(), Profile: nm(p.GetProfileName()), Protocol: clean(p.GetProtocol(), 40), Port: p.GetPort(), Network: clean(p.GetNetwork(), 8),
			State: clean(p.GetState(), 20), Reason: clean(p.GetReason(), 40), Variant: clean(p.GetVariant(), 40), SinceUnix: p.GetSinceUnix(),
			Baseline: p.GetBaselineDevices(), Moved: p.GetMovedDevices(), MovedPeople: p.GetMovedPeople(), Stayed: p.GetStayedDevices(),
			Confirm: clean(p.GetConfirm(), 20), Ports: p.GetPorts(), IPv6Entry: p.GetIpv6Entry(), IPv6Verdict: clean(p.GetIpv6Verdict(), 20), JudgedUnix: p.GetJudgedUnix()}
		for _, e := range p.GetEvidence() {
			sp.Evidence = append(sp.Evidence, silentEvidenceV{Source: clean(e.GetSource(), 40), Verdict: clean(e.GetVerdict(), 40), By: nm(e.GetBy()), AtUnix: e.GetAtUnix(), Count: e.GetCount()})
		}
		for _, name := range p.GetRelayEntries() {
			sp.RelayEntries = append(sp.RelayEntries, nm(name))
		}
		v.SilentPorts = append(v.SilentPorts, sp)
	}
	if w := n.GetWarp(); w != nil && w.GetState() != adminv1.WarpState_WARP_STATE_UNSPECIFIED {
		v.Warp = enumName("WARP_STATE_", w.GetState().String())
	}
	if f := r.GetFacts(); f != nil {
		fv := &factsV{
			Hostname: nm(f.GetHostname()), OS: nm(f.GetOs()), Kernel: nm(f.GetKernel()), Arch: clean(f.GetArch(), 20),
			CPUCount: f.GetCpuCount(), RAMTotal: f.GetRamTotalBytes(), DiskTotal: f.GetDiskTotalBytes(),
			Virt: clean(f.GetVirt(), 40), HasIPv6: f.GetHasIpv6(),
		}
		for _, e := range f.GetEngines() {
			fv.Engines = append(fv.Engines, clean(e, 60))
		}
		v.Facts = fv
	}
	for _, in := range r.GetInbounds() {
		v.Inbounds = append(v.Inbounds, inboundV{
			ID: in.GetId(), Profile: nm(in.GetProfileName()), Protocol: clean(in.GetProtocol(), 40), AwgVersion: clean(in.GetAwgVersion(), 20), Port: in.GetPort(), PublicPort: in.GetPublicPort(),
			State: enumName("INBOUND_STATE_", in.GetState().String()), LastError: clean(in.GetLastError(), 200),
			DirectInSubscriptions: in.GetDirectInSubscriptions(), CDN: in.GetCdn(),
			RealityTarget: clean(in.GetRealityTarget(), 300), RealityTargetOverride: clean(in.GetRealityTargetOverride(), 300),
		})
	}
	// one row per person, protocol and device: the node reports each connection, each with the person's whole rate
	seen := map[string]int{}
	for _, u := range r.GetOnlineUsers() {
		key := u.GetUserId() + "|" + u.GetProtocol() + "|" + u.GetDeviceModel()
		if i, ok := seen[key]; ok {
			v.OnlineUsers[i].Connections++
			continue
		}
		if len(v.OnlineUsers) == maxOnlineUsers {
			continue
		}
		seen[key] = len(v.OnlineUsers)
		v.OnlineUsers = append(v.OnlineUsers, onlineUserV{
			UserID: u.GetUserId(), UserName: nm(u.GetUserName()), Protocol: clean(u.GetProtocol(), 40),
			Device: nm(u.GetDeviceModel()), ConnectedAt: u.GetConnectedAtUnix(), DownBps: u.GetDownBps(), Connections: 1,
		})
	}
	for i := range v.OnlineUsers {
		if v.OnlineUsers[i].Connections == 1 {
			v.OnlineUsers[i].Connections = 0 // omitted: the usual case
		}
	}
	return v
}

// WarpStatusV is the warp_status result. It intentionally projects only status and probe fields from GetWarp: account
// addresses, endpoints, keys and registration metadata stay inside the panel.
type WarpStatusV struct {
	NodeID            string      `json:"node_id"`
	NodeName          string      `json:"node_name"`
	HasAccount        bool        `json:"has_account"`
	Enabled           bool        `json:"enabled"`
	Paused            bool        `json:"paused"`
	AgentState        string      `json:"agent_state"`
	Colo              string      `json:"colo,omitempty"`
	LastHandshakeAgeS *uint64     `json:"last_handshake_age_s,omitempty"`
	ProbeCloudflare   *warpProbeV `json:"probe_cloudflare,omitempty"`
	ProbeOther        *warpProbeV `json:"probe_other,omitempty"`
	RegisteredUnix    int64       `json:"registered_unix,omitempty"`
	HasToken          bool        `json:"has_token"`
	Profiles          []string    `json:"profiles"`
	// ReachState says why Reach is, or is not, there: ready, waiting, disabled (the owner's list is empty) or agent_too_old.
	ReachState string      `json:"reach_state,omitempty"`
	Reach      *warpReachV `json:"reach,omitempty"`
}

// warpReachV is the node's latest WARP reach run: which of the owner's sites showed a block page through its WARP.
type warpReachV struct {
	CheckedUnix int64              `json:"checked_unix"`
	Colo        string             `json:"colo,omitempty"`
	Domains     []warpReachDomainV `json:"domains"`
}

type warpReachDomainV struct {
	Domain        string `json:"domain"`
	Verdict       string `json:"verdict"`
	HTTPStatus    uint32 `json:"http_status,omitempty"`
	LatencyMS     uint32 `json:"latency_ms,omitempty"`
	BlockedStreak uint32 `json:"blocked_streak,omitempty"`
}

type warpProbeV struct {
	OK          bool   `json:"ok"`
	LatencyMS   uint32 `json:"latency_ms,omitempty"`
	FailureCode string `json:"failure_code,omitempty"`
}

func warpAgentState(s adminv1.WarpState) string {
	switch s {
	case adminv1.WarpState_WARP_STATE_UP:
		return "up"
	case adminv1.WarpState_WARP_STATE_STARTING:
		return "starting"
	case adminv1.WarpState_WARP_STATE_DOWN:
		return "down"
	default:
		return "none"
	}
}

func warpProbeView(p *adminv1.WarpProbeResult, fallback bool) *warpProbeV {
	if p == nil {
		return &warpProbeV{OK: fallback}
	}
	return &warpProbeV{OK: p.GetOk(), LatencyMS: p.GetLatencyMs(), FailureCode: clean(p.GetFailureCode(), 60)}
}

func warpStatusView(nodeID, nodeName string, r *adminv1.GetWarpResponse, now time.Time) *WarpStatusV {
	v := &WarpStatusV{NodeID: nodeID, NodeName: nm(nodeName), AgentState: "none", Profiles: []string{}}
	if a := r.GetAccount(); a != nil {
		v.HasAccount, v.Enabled, v.Paused = true, a.GetEnabled(), !a.GetEnabled()
		v.RegisteredUnix, v.HasToken = a.GetCreatedUnix(), a.GetHasToken()
	}
	if h := r.GetHealth(); h != nil {
		v.AgentState, v.Colo = warpAgentState(h.GetState()), clean(h.GetColo(), 8)
		if at := h.GetLastHandshakeUnix(); at > 0 {
			age := uint64(max(int64(0), now.Unix()-at))
			v.LastHandshakeAgeS = &age
		}
		v.ProbeCloudflare = warpProbeView(h.GetProbeCloudflare(), h.GetProbeCloudflareOk())
		v.ProbeOther = warpProbeView(h.GetProbeOther(), h.GetProbeOtherOk())
	}
	for _, in := range r.GetInbounds() {
		v.Profiles = append(v.Profiles, nm(in.GetProfileName()))
	}
	v.ReachState = clean(r.GetReachState(), 20)
	if rv := r.GetReach(); rv != nil {
		v.Reach = &warpReachV{CheckedUnix: rv.GetCheckedUnix(), Colo: clean(rv.GetColo(), 8), Domains: []warpReachDomainV{}}
		for _, d := range rv.GetDomains() {
			v.Reach.Domains = append(v.Reach.Domains, warpReachDomainV{Domain: clean(d.GetDomain(), 80), Verdict: clean(d.GetVerdict(), 20),
				HTTPStatus: d.GetHttpStatus(), LatencyMS: d.GetLatencyMs(), BlockedStreak: d.GetBlockedStreak()})
		}
	}
	return v
}

// NodeMetricsV is the node_metrics result: the current gauges and today's totals, and with hours the host load per hour
// (Series, oldest first, bucketed when the window is long) and the peaks over the whole window.
type NodeMetricsV struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Status       string  `json:"status"`
	HasMetrics   bool    `json:"has_metrics"`
	AtUnix       int64   `json:"at_unix,omitempty"`
	CPUPct       float32 `json:"cpu_pct"`
	SoftIRQPct   float32 `json:"softirq_pct"`
	Load1        float32 `json:"load1"`
	RAMUsed      uint64  `json:"ram_used_bytes"`
	RAMTotal     uint64  `json:"ram_total_bytes"`
	DiskUsed     uint64  `json:"disk_used_bytes"`
	DiskTotal    uint64  `json:"disk_total_bytes"`
	NetRxBps     uint64  `json:"net_rx_bps"`
	NetTxBps     uint64  `json:"net_tx_bps"`
	TrafficToday uint64  `json:"traffic_today_bytes"`
	// Res is absent when the agent predates the resource fields: those are not known, not zero.
	Res          *liveResV         `json:"resources,omitempty"`
	OnlineByProt map[string]uint32 `json:"online_by_protocol,omitempty"`
	TopToday     []topUserV        `json:"top_today,omitempty"`
	HistoryHours int               `json:"history_hours,omitempty"`
	BucketHours  int               `json:"bucket_hours,omitempty"`
	Peaks        *metricsPeaksV    `json:"peaks,omitempty"`
	Series       []metricsHourV    `json:"series,omitempty"`
	Truncated    bool              `json:"truncated,omitempty"`
}

func nodeMetricsView(r *adminv1.GetNodeResponse) *NodeMetricsV {
	n, m := r.GetNode(), r.GetMetrics()
	v := &NodeMetricsV{
		ID: n.GetId(), Name: nm(n.GetName()), Status: nodeStatus(n.GetStatus()), HasMetrics: n.GetHasMetrics() && m != nil,
		TrafficToday: n.GetTrafficTodayBytes(), OnlineByProt: onlineByProtocol(n.GetOnline()),
	}
	if m != nil {
		v.AtUnix, v.CPUPct, v.SoftIRQPct, v.Load1 = m.GetAtUnix(), m.GetCpuPct(), m.GetSoftirqPct(), m.GetLoad1()
		v.RAMUsed, v.RAMTotal, v.DiskUsed, v.DiskTotal = m.GetRamUsedBytes(), m.GetRamTotalBytes(), m.GetDiskUsedBytes(), m.GetDiskTotalBytes()
		v.NetRxBps, v.NetTxBps = m.GetNetRxBps(), m.GetNetTxBps()
		v.Res = liveResView(m)
	}
	for i, t := range r.GetTopToday() {
		if i == 10 {
			break
		}
		v.TopToday = append(v.TopToday, topUserV{UserID: t.GetUserId(), UserName: nm(t.GetUserName()), Bytes: t.GetBytes()})
	}
	return v
}

// liveResV is what an agent with the resource fields adds to the current gauges: the parts of the CPU, swap, connection
// tracking, sockets, the link speed, and the agent process itself (every engine runs inside it: what Mistgate costs the node).
type liveResV struct {
	StealPct         float32 `json:"steal_pct"`
	IOWaitPct        float32 `json:"iowait_pct"`
	SwapUsed         uint64  `json:"swap_used_bytes"`
	SwapTotal        uint64  `json:"swap_total_bytes"`
	ConntrackCount   uint64  `json:"conntrack_count,omitempty"`
	ConntrackMax     uint64  `json:"conntrack_max,omitempty"`
	ConntrackFillPct float32 `json:"conntrack_fill_pct,omitempty"`
	TCPSockets       uint32  `json:"tcp_sockets"`
	UDPSockets       uint32  `json:"udp_sockets"`
	NICSpeedMbps     uint32  `json:"nic_speed_mbps,omitempty"`
	AgentCPUPct      float32 `json:"agent_cpu_pct"`
	AgentRSS         uint64  `json:"agent_rss_bytes"`
	AgentGoHeap      uint64  `json:"agent_go_heap_bytes"`
	AgentGoroutines  uint32  `json:"agent_goroutines"`
	AgentThreads     uint32  `json:"agent_threads"`
	AgentFDs         uint32  `json:"agent_open_fds"`
	AgentFDLimit     uint32  `json:"agent_fd_limit,omitempty"`
}

func liveResView(m *adminv1.NodeMetrics) *liveResV {
	a := m.GetAgent()
	if a == nil {
		return nil
	}
	v := &liveResV{StealPct: m.GetStealPct(), IOWaitPct: m.GetIowaitPct(), SwapUsed: m.GetSwapUsedBytes(), SwapTotal: m.GetSwapTotalBytes(),
		ConntrackCount: m.GetConntrackCount(), ConntrackMax: m.GetConntrackMax(), TCPSockets: m.GetTcpSockets(), UDPSockets: m.GetUdpSockets(),
		NICSpeedMbps: m.GetNicSpeedMbps(), AgentCPUPct: a.GetCpuPct(), AgentRSS: a.GetRssBytes(), AgentGoHeap: a.GetGoHeapBytes(),
		AgentGoroutines: a.GetGoroutines(), AgentThreads: a.GetThreads(), AgentFDs: a.GetOpenFds(), AgentFDLimit: a.GetFdLimit()}
	if mx := m.GetConntrackMax(); mx > 0 {
		v.ConntrackFillPct = float32(math.Round(float64(m.GetConntrackCount())/float64(mx)*1000) / 10)
	}
	return v
}

// ---------------------------------------------------------------------------------------------------------------------
// node_doctor

type doctorItemV struct {
	ID       string            `json:"id"`
	Status   string            `json:"status"`
	Title    string            `json:"title_key,omitempty"`
	Detail   string            `json:"detail,omitempty"`
	Params   map[string]string `json:"params,omitempty"`
	FixID    string            `json:"fix_id,omitempty"`
	Measured int64             `json:"measured_unix,omitempty"`
}

type nodeDoctorV struct {
	NodeID       string        `json:"node_id"`
	NodeName     string        `json:"node_name"`
	NodeStatus   string        `json:"node_status"`
	Supported    bool          `json:"agent_supported"`
	HasReport    bool          `json:"has_report"`
	ReceivedUnix int64         `json:"received_unix,omitempty"`
	AgeS         uint32        `json:"age_s,omitempty"`
	Stale        bool          `json:"stale,omitempty"`
	Items        []doctorItemV `json:"items,omitempty"`
}

// DoctorV is the node_doctor result.
type DoctorV struct {
	Fresh     bool          `json:"fresh"`
	Nodes     []nodeDoctorV `json:"nodes"`
	Truncated bool          `json:"truncated,omitempty"`
}

func (v *DoctorV) shrink() bool {
	v.Truncated = true
	for i := range v.Nodes {
		if cut(&v.Nodes[i].Items) {
			return true
		}
	}
	return cut(&v.Nodes)
}

func doctorView(nodes []*adminv1.NodeDoctor, fresh bool) *DoctorV {
	v := &DoctorV{Fresh: fresh, Nodes: []nodeDoctorV{}}
	for _, d := range nodes {
		nd := nodeDoctorV{
			NodeID: d.GetNodeId(), NodeName: nm(d.GetNodeName()), NodeStatus: nodeStatus(d.GetNodeStatus()),
			Supported: d.GetAgentSupported(), HasReport: d.GetHasReport(), ReceivedUnix: d.GetReceivedUnix(),
			AgeS: d.GetAgeS(), Stale: d.GetStale(),
		}
		for _, it := range d.GetItems() {
			nd.Items = append(nd.Items, doctorItemV{
				ID: clean(it.GetId(), 60), Status: enumName("DOCTOR_STATUS_", it.GetStatus().String()),
				Title: clean(it.GetTitleKey(), 80), Detail: clean(it.GetDetail(), 200),
				Params: cleanMap(it.GetParams(), maxParamValue), FixID: clean(it.GetFixId(), 60), Measured: it.GetMeasuredUnix(),
			})
		}
		v.Nodes = append(v.Nodes, nd)
	}
	return v
}

// ---------------------------------------------------------------------------------------------------------------------
// node_ports

type portInboundV struct {
	InboundID             string `json:"inbound_id"`
	ProfileID             string `json:"profile_id"`
	Profile               string `json:"profile"`
	DirectInSubscriptions bool   `json:"direct_in_subscriptions"`
	CDN                   bool   `json:"cdn"`
}

type portCheckV struct {
	Port           uint32         `json:"port"`
	Verdict        string         `json:"verdict,omitempty"`
	Sent           uint32         `json:"sent"`
	Got            uint32         `json:"got"`
	Checked        int64          `json:"checked_unix"`
	Bad            int64          `json:"bad_unix"`
	ProtocolOKUnix int64          `json:"protocol_ok_unix"`
	Sender         string         `json:"sender,omitempty"`
	SenderVerdict  string         `json:"sender_verdict,omitempty"`
	ConfirmSender  string         `json:"confirm_sender,omitempty"`
	ConfirmSent    uint32         `json:"confirm_sent,omitempty"`
	ConfirmGot     uint32         `json:"confirm_got,omitempty"`
	ConfirmVerdict string         `json:"confirm_verdict,omitempty"`
	Blame          string         `json:"blame,omitempty"`
	Reason         string         `json:"reason,omitempty"`
	Inbounds       []portInboundV `json:"inbounds"`
}

// tcpCheckV is one row of the TCP part of the port check: does a connection to Port reach Mistgate itself.
type tcpCheckV struct {
	Port    uint32 `json:"port"`
	Role    string `json:"role"`
	ALPN    bool   `json:"alpn"`
	Profile string `json:"profile,omitempty"`
	Verdict string `json:"verdict,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Sender  string `json:"sender,omitempty"`
	Checked int64  `json:"checked_unix"`
}

// NodePortsV is the node_ports result.
type NodePortsV struct {
	NodeID          string       `json:"node_id"`
	NodeName        string       `json:"node_name"`
	ErrorCode       string       `json:"error_code,omitempty"`
	Sender          string       `json:"sender,omitempty"`
	UDPFilteredUnix int64        `json:"udp_filtered_unix"`
	Ports           []portCheckV `json:"ports"`
	TCP             []tcpCheckV  `json:"tcp"`
}

func nodePortsView(nodeID, nodeName string, checks []*adminv1.PortCheck, tcp []*adminv1.TcpCheck, inbounds []*adminv1.Inbound, errorCode, sender string, udpFilteredUnix int64) *NodePortsV {
	v := &NodePortsV{NodeID: nodeID, NodeName: nm(nodeName), ErrorCode: clean(errorCode, 40), Sender: clean(sender, 80),
		UDPFilteredUnix: udpFilteredUnix, Ports: []portCheckV{}, TCP: []tcpCheckV{}}
	for _, row := range tcp {
		if row != nil {
			v.TCP = append(v.TCP, tcpCheckV{Port: row.GetPort(), Role: clean(row.GetRole(), 16), ALPN: row.GetAlpn(), Profile: nm(row.GetProfile()),
				Verdict: clean(row.GetVerdict(), 16), Reason: clean(row.GetReason(), 40), Sender: clean(row.GetSender(), 80), Checked: row.GetCheckedUnix()})
		}
	}
	for _, check := range checks {
		if check == nil {
			continue
		}
		row := portCheckV{Port: check.GetPort(), Verdict: clean(check.GetVerdict(), 16), Sent: check.GetSent(), Got: check.GetGot(),
			Checked: check.GetCheckedUnix(), Bad: check.GetBadUnix(), ProtocolOKUnix: check.GetProtocolOkUnix(), Sender: clean(check.GetSender(), 80),
			SenderVerdict: clean(check.GetSenderVerdict(), 16), ConfirmSender: clean(check.GetConfirmSender(), 80),
			ConfirmSent: check.GetConfirmSent(), ConfirmGot: check.GetConfirmGot(), ConfirmVerdict: clean(check.GetConfirmVerdict(), 16),
			Blame: clean(check.GetBlame(), 16), Reason: clean(check.GetReason(), 40),
			Inbounds: []portInboundV{}}
		if row.Reason == "" && row.Verdict == "" {
			row.Reason = v.ErrorCode
		}
		if row.Sender == "" {
			row.Sender = v.Sender
		}
		for _, inbound := range inbounds {
			if inbound == nil || inbound.GetPort() != row.Port || inbound.GetState() == adminv1.InboundState_INBOUND_STATE_DISABLED {
				continue
			}
			row.Inbounds = append(row.Inbounds, portInboundV{InboundID: clean(inbound.GetId(), 80), ProfileID: clean(inbound.GetProfileId(), 80),
				Profile: nm(inbound.GetProfileName()), DirectInSubscriptions: inbound.GetDirectInSubscriptions(), CDN: inbound.GetCdn()})
		}
		v.Ports = append(v.Ports, row)
	}
	return v
}

// ---------------------------------------------------------------------------------------------------------------------
// users

type userV struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	GroupID string `json:"group_id,omitempty"`
	Group   string `json:"group,omitempty"`
	// ExtraGroupIDs and ExtraGroups (the names, in step): the groups the person is in besides the main one; they only add access.
	ExtraGroupIDs []string `json:"extra_group_ids,omitempty"`
	ExtraGroups   []string `json:"extra_groups,omitempty"`
	Status        string   `json:"status"`
	Online        bool     `json:"online"`
	DevicesUsed   uint32   `json:"devices_used"`
	DevicesIdle   uint32   `json:"devices_idle"`
	DeviceLimit   uint32   `json:"device_limit"`
	UsedBytes     uint64   `json:"used_bytes"`
	QuotaBytes    uint64   `json:"quota_bytes"`
	QuotaReset    string   `json:"quota_reset,omitempty"`
	ExpiresUnix   int64    `json:"expires_unix"`
	LastSeen      int64    `json:"last_seen_unix"`
	Node          string   `json:"current_node,omitempty"`
	SpeedLimit    uint64   `json:"speed_limit_bps,omitempty"` // per person: all devices together, on one node
	// DeviceSpeedLimit: each device alone.
	DeviceSpeedLimit uint64 `json:"device_speed_limit_bps,omitempty"`
	Happ             bool   `json:"app_happ"`
	Amnezia          bool   `json:"app_amnezia"`
	Telegram         bool   `json:"app_telegram"`
	// Mistgate: the Mistgate app switch (works only while app_happ is on as well).
	Mistgate    bool     `json:"app_mistgate"`
	AllNodes    bool     `json:"all_nodes"`
	NodeIDs     []string `json:"node_ids,omitempty"`
	CreatedUnix int64    `json:"created_unix"`
	// PageOpen: the person's own page opens on their link alone (their page password was removed). The password itself is not here.
	PageOpen bool `json:"page_open,omitempty"`
}

func userView(u *adminv1.User) userV {
	v := userV{
		ID: u.GetId(), Name: nm(u.GetName()), GroupID: u.GetGroupId(), Group: nm(u.GetGroupName()),
		Status: enumName("USER_STATUS_", u.GetStatus().String()), Online: u.GetOnline(),
		DevicesUsed: u.GetDevicesUsed(), DevicesIdle: u.GetDevicesIdle(), DeviceLimit: u.GetDeviceLimit(), UsedBytes: u.GetUsedBytes(), QuotaBytes: u.GetQuotaBytes(),
		QuotaReset: enumName("QUOTA_RESET_", u.GetQuotaReset().String()), ExpiresUnix: u.GetExpiresUnix(), LastSeen: u.GetLastSeenUnix(),
		Node: nm(u.GetCurrentNodeName()), SpeedLimit: u.GetSpeedLimitBps(), DeviceSpeedLimit: u.GetDeviceSpeedLimitBps(), Happ: u.GetApps().GetHapp(), Amnezia: u.GetApps().GetAmnezia(),
		Telegram: u.GetApps().GetTelegram(), Mistgate: mistgateOn(u.GetApps()), AllNodes: u.GetNodes().GetAll(), CreatedUnix: u.GetCreatedUnix(), PageOpen: u.GetPageOpen(),
	}
	for i, id := range u.GetExtraGroupIds() {
		if i == maxIDs {
			break
		}
		v.ExtraGroupIDs = append(v.ExtraGroupIDs, clean(id, 60))
		if i < len(u.GetExtraGroupNames()) {
			v.ExtraGroups = append(v.ExtraGroups, nm(u.GetExtraGroupNames()[i]))
		}
	}
	if !v.AllNodes {
		for i, id := range u.GetNodes().GetNodeIds() {
			if i == maxIDs {
				break
			}
			v.NodeIDs = append(v.NodeIDs, clean(id, 60))
		}
	}
	return v
}

// UsersV is the users_search result.
type UsersV struct {
	Users         []userV `json:"users"`
	NextPageToken string  `json:"next_page_token,omitempty"`
	Total         uint32  `json:"total"`
	Online        uint32  `json:"online"`
	Expiring      uint32  `json:"expiring"`
	OverQuota     uint32  `json:"over_quota"`
	Truncated     bool    `json:"truncated,omitempty"`
}

// shrink also drops the page token: it would skip the cut users.
func (v *UsersV) shrink() bool {
	v.Truncated, v.NextPageToken = true, ""
	return cut(&v.Users)
}

func usersView(r *adminv1.ListUsersResponse) *UsersV {
	v := &UsersV{
		Users: []userV{}, NextPageToken: r.GetNextPageToken(),
		Total: r.GetCounts().GetAll(), Online: r.GetCounts().GetOnline(), Expiring: r.GetCounts().GetExpiring(),
		OverQuota: r.GetCounts().GetOverQuota(),
	}
	for _, u := range r.GetUsers() {
		v.Users = append(v.Users, userView(u))
	}
	return v
}

// ---------------------------------------------------------------------------------------------------------------------
// groups_list

type groupV struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	ProfileIDs      []string `json:"profile_ids,omitempty"`
	DisabledNodeIDs []string `json:"disabled_node_ids,omitempty"`
	UserCount       uint32   `json:"user_count"`       // people whose main group it is
	ExtraUserCount  uint32   `json:"extra_user_count"` // people that have it as an extra group (they only get its access)
	DNSPreset       string   `json:"dns_preset_id,omitempty"`
	Color           string   `json:"color,omitempty"`
	HappNodes       uint32   `json:"happ_nodes"`
	AmneziaNodes    uint32   `json:"amnezia_nodes"`
	TelegramNodes   uint32   `json:"telegram_nodes"`
}

// GroupsV is the groups_list result.
type GroupsV struct {
	Groups    []groupV `json:"groups"`
	Truncated bool     `json:"truncated,omitempty"`
}

func (v *GroupsV) shrink() bool {
	v.Truncated = true
	return cut(&v.Groups)
}

func groupsView(r *adminv1.ListGroupsResponse) *GroupsV {
	v := &GroupsV{Groups: []groupV{}}
	for _, g := range r.GetGroups() {
		gv := groupV{ID: g.GetId(), Name: nm(g.GetName()), UserCount: g.GetUserCount(), ExtraUserCount: g.GetExtraUserCount(), DNSPreset: clean(g.GetDnsPresetId(), 60),
			Color: clean(g.GetColor(), 20), HappNodes: g.GetHappNodes(), AmneziaNodes: g.GetAmneziaNodes(), TelegramNodes: g.GetTelegramNodes()}
		for i, id := range g.GetProfileIds() {
			if i == maxIDs {
				break
			}
			gv.ProfileIDs = append(gv.ProfileIDs, clean(id, 60))
		}
		for i, id := range g.GetDisabledNodeIds() {
			if i == maxIDs {
				break
			}
			gv.DisabledNodeIDs = append(gv.DisabledNodeIDs, clean(id, 60))
		}
		v.Groups = append(v.Groups, gv)
	}
	return v
}

type deviceV struct {
	ID string `json:"id"`
	// Kind: link (an app with an ID of its own), link_shared (the place of every app that sends none) or key (AmneziaVPN).
	Kind      string `json:"kind,omitempty"`
	Platform  string `json:"platform,omitempty"`
	Model     string `json:"model,omitempty"`
	OSVersion string `json:"os_version,omitempty"`
	Client    string `json:"client,omitempty"`
	UsedBytes uint64 `json:"used_bytes"`
	// Fingerprint: the first 6 hex characters of the hash of the device's ID, to tell two phones of one model apart.
	Fingerprint string `json:"fingerprint,omitempty"`
	// OnlineNodes: the nodes that have a session of this device now. Two or more: the same keys are in use on two servers.
	OnlineNodes []nodeRefV `json:"online_nodes,omitempty"`
	FirstSeen   int64      `json:"first_seen_unix"`
	LastSeen    int64      `json:"last_seen_unix"`
	Online      bool       `json:"online"`
	Idle        bool       `json:"idle"`
	IdleSince   int64      `json:"idle_since_unix"`
	Protocols   []string   `json:"protocols,omitempty"`
	AwgProfile  string     `json:"awg_profile,omitempty"`
	AwgVersion  string     `json:"awg_version,omitempty"`
	Stale       bool       `json:"stale,omitempty"`
	// Enrolled: connected through the Mistgate app's own API by a device key (the servers arrive in the app, not by the link).
	// EnrolLinkStale: the user's link changed since; the app reconnects at its next sync.
	AppNotify      string `json:"app_notify,omitempty"`
	Enrolled       bool   `json:"enrolled,omitempty"`
	EnrolLinkStale bool   `json:"enrol_link_stale,omitempty"`
	Address        string `json:"address,omitempty"`
	LastHandsh     int64  `json:"last_handshake_unix,omitempty"`
}

type nodeRefV struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

type blockedDeviceV struct {
	ID          string `json:"id"`
	Platform    string `json:"platform,omitempty"`
	Model       string `json:"model,omitempty"`
	Client      string `json:"client,omitempty"`
	BlockedUnix int64  `json:"blocked_unix"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

func blockedDeviceViews(bs []*adminv1.BlockedDevice) []blockedDeviceV {
	var out []blockedDeviceV
	for _, b := range bs {
		out = append(out, blockedDeviceV{ID: b.GetId(), Platform: clean(b.GetPlatform(), 40), Model: nm(b.GetModel()), Client: clean(b.GetClient(), 40),
			BlockedUnix: b.GetBlockedUnix(), Fingerprint: clean(b.GetFingerprint(), 12)})
	}
	return out
}

// deviceViews describes devices; nodes names the nodes an online device is on (node id -> name, from the user's node access).
func deviceViews(ds []*adminv1.Device, nodes map[string]string) []deviceV {
	out := make([]deviceV, 0, len(ds))
	for _, d := range ds {
		dv := deviceV{
			ID: d.GetId(), Kind: enumName("DEVICE_KIND_", d.GetKind().String()), Platform: clean(d.GetPlatform(), 40), Model: nm(d.GetModel()),
			OSVersion: clean(d.GetOsVersion(), 40), Client: clean(d.GetClient(), 40), UsedBytes: d.GetUsedBytes(), Fingerprint: clean(d.GetFingerprint(), 12),
			FirstSeen: d.GetFirstSeenUnix(),
			LastSeen:  d.GetLastSeenUnix(), Online: d.GetOnline(), Idle: d.GetIdle(), IdleSince: d.GetIdleSinceUnix(), AwgProfile: nm(d.GetAwgProfileName()),
			AppNotify: clean(d.GetAppNotify(), 3), AwgVersion: clean(d.GetAwgVersion(), 20), Stale: d.GetStale(), Enrolled: d.GetEnrolled(), EnrolLinkStale: d.GetEnrolLinkStale(), Address: clean(d.GetAddress(), 64),
			LastHandsh: d.GetLastHandshakeUnix(),
		}
		for _, p := range d.GetProtocols() {
			dv.Protocols = append(dv.Protocols, clean(p, 40))
		}
		for _, id := range d.GetOnlineNodeIds() {
			dv.OnlineNodes = append(dv.OnlineNodes, nodeRefV{ID: id, Name: nm(nodes[id])})
		}
		out = append(out, dv)
	}
	return out
}

type nodeAccessV struct {
	NodeID    string   `json:"node_id"`
	Name      string   `json:"name"`
	Selected  bool     `json:"selected"`
	Protocols []string `json:"protocols,omitempty"`
}

type profileRefV struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	Protocol   string           `json:"protocol"`
	AwgVersion string           `json:"awg_version,omitempty"` // of an "awg" profile: "3.1", "2.0", or "wg" for plain WireGuard
	Formats    []profileFormatV `json:"formats,omitempty"`
}

// profileFormatV says whether one subscription format (link_list, mihomo, xray_json, singbox_json) carries a profile.
// note is a stable code, never text: why the format leaves the profile out (xhttp, self_signed, gecko, awg, unsupported),
// or, with ok, a loss (hop_single_port).
type profileFormatV struct {
	Format string `json:"format"`
	OK     bool   `json:"ok"`
	Note   string `json:"note,omitempty"`
}

// UserGetV is the user_get result: no subscription link, no keys.
type UserGetV struct {
	User       userV         `json:"user"`
	Devices    []deviceV     `json:"devices"`
	Profiles   []profileRefV `json:"profiles,omitempty"`
	NodeAccess []nodeAccessV `json:"node_access,omitempty"`
	Truncated  bool          `json:"truncated,omitempty"`
}

func (v *UserGetV) shrink() bool {
	v.Truncated = true
	return cut(&v.NodeAccess) || cut(&v.Devices)
}

func profileRefs(ps []*adminv1.ProfileRef) []profileRefV {
	var out []profileRefV
	for _, p := range ps {
		r := profileRefV{ID: p.GetId(), Name: nm(p.GetName()), Protocol: clean(p.GetProtocol(), 40), AwgVersion: clean(p.GetAwgVersion(), 20)}
		for _, f := range p.GetFormats() {
			r.Formats = append(r.Formats, profileFormatV{Format: subFormat(f.GetFormat()), OK: f.GetOk(), Note: clean(f.GetNote(), 40)})
		}
		out = append(out, r)
	}
	return out
}

// nodeNames maps node ids to names from the user's node access (the nodes an online device can be on).
func nodeNames(r *adminv1.GetUserResponse) map[string]string {
	out := make(map[string]string, len(r.GetNodeAccess()))
	for _, n := range r.GetNodeAccess() {
		out[n.GetNodeId()] = n.GetNodeName()
	}
	return out
}

func nodeAccessViews(ns []*adminv1.NodeAccess) []nodeAccessV {
	var out []nodeAccessV
	for _, n := range ns {
		a := nodeAccessV{NodeID: n.GetNodeId(), Name: nm(n.GetNodeName()), Selected: n.GetSelected()}
		for _, p := range n.GetProtocols() {
			a.Protocols = append(a.Protocols, clean(p, 40))
		}
		out = append(out, a)
	}
	return out
}

func userGetView(r *adminv1.GetUserResponse) *UserGetV {
	return &UserGetV{
		User: userView(r.GetUser()), Devices: deviceViews(r.GetDevices(), nodeNames(r)), Profiles: profileRefs(r.GetProfiles()),
		NodeAccess: nodeAccessViews(r.GetNodeAccess()),
	}
}

type dayV struct {
	DayUnix int64  `json:"day_unix"`
	Bytes   uint64 `json:"bytes"`
}

type nodeTrafficV struct {
	NodeID   string `json:"node_id"`
	NodeName string `json:"node_name"`
	Protocol string `json:"protocol"`
	Bytes    uint64 `json:"bytes"`
}

// UserTrafficV is the user_traffic result.
type UserTrafficV struct {
	UserID     string         `json:"user_id"`
	Name       string         `json:"name"`
	UsedBytes  uint64         `json:"used_bytes"`
	QuotaBytes uint64         `json:"quota_bytes"`
	QuotaReset string         `json:"quota_reset,omitempty"`
	NextReset  int64          `json:"next_reset_unix,omitempty"`
	Daily      []dayV         `json:"daily"`
	PerNode    []nodeTrafficV `json:"per_node,omitempty"`
	Truncated  bool           `json:"truncated,omitempty"`
}

func (v *UserTrafficV) shrink() bool {
	v.Truncated = true
	return cut(&v.PerNode)
}

func userTrafficView(r *adminv1.GetUserResponse) *UserTrafficV {
	u := r.GetUser()
	v := &UserTrafficV{
		UserID: u.GetId(), Name: nm(u.GetName()), UsedBytes: u.GetUsedBytes(), QuotaBytes: u.GetQuotaBytes(),
		QuotaReset: enumName("QUOTA_RESET_", u.GetQuotaReset().String()), NextReset: u.GetNextResetUnix(), Daily: []dayV{},
	}
	days := r.GetDailyTraffic()
	if len(days) > 14 {
		days = days[len(days)-14:]
	}
	for _, d := range days {
		v.Daily = append(v.Daily, dayV{DayUnix: d.GetDayUnix(), Bytes: d.GetBytes()})
	}
	for _, t := range r.GetNodeTraffic() {
		v.PerNode = append(v.PerNode, nodeTrafficV{NodeID: t.GetNodeId(), NodeName: nm(t.GetNodeName()), Protocol: clean(t.GetProtocol(), 40), Bytes: t.GetBytes()})
	}
	return v
}

// UserDevicesV is the user_devices result.
type UserDevicesV struct {
	UserID      string    `json:"user_id"`
	Name        string    `json:"name"`
	Limit       uint32    `json:"device_limit"`
	DevicesUsed uint32    `json:"devices_used"`
	DevicesIdle uint32    `json:"devices_idle"`
	Devices     []deviceV `json:"devices"`
	// Blocked: devices the owner revoked and refused; they are not in devices and take no place. Unblocking is in the admin panel.
	Blocked   []blockedDeviceV `json:"blocked,omitempty"`
	Truncated bool             `json:"truncated,omitempty"`
}

func (v *UserDevicesV) shrink() bool {
	v.Truncated = true
	return cut(&v.Devices) || cut(&v.Blocked)
}

func userDevicesView(r *adminv1.GetUserResponse) *UserDevicesV {
	u := r.GetUser()
	return &UserDevicesV{UserID: u.GetId(), Name: nm(u.GetName()), Limit: u.GetDeviceLimit(), DevicesUsed: u.GetDevicesUsed(), DevicesIdle: u.GetDevicesIdle(), Devices: deviceViews(r.GetDevices(), nodeNames(r)),
		Blocked: blockedDeviceViews(r.GetBlockedDevices())}
}

// ---------------------------------------------------------------------------------------------------------------------
// subscription_preview

type clientV struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Protocols []string `json:"protocols,omitempty"`
	Formats   []string `json:"formats,omitempty"`
}

type serveV struct {
	RuleIndex int32  `json:"rule_index"`
	Format    string `json:"format"`
	Browser   bool   `json:"browser"`
}

// SubscriptionPreviewV is the subscription_preview result. It says which format a client would get and what the user's
// access gives; it is not the rendered subscription and carries no link (a link is a credential).
type SubscriptionPreviewV struct {
	User      userV         `json:"user"`
	Clients   []clientV     `json:"clients,omitempty"`
	Client    *clientV      `json:"client,omitempty"`
	UserAgent string        `json:"user_agent,omitempty"`
	Serve     *serveV       `json:"serve,omitempty"`
	Profiles  []profileRefV `json:"profiles,omitempty"`
	Nodes     []nodeAccessV `json:"nodes,omitempty"`
	Mihomo    *mihomoUseV   `json:"mihomo_yaml,omitempty"`
	Routing   *routingUseV  `json:"routing_profile,omitempty"`
	Note      string        `json:"note"`
	Truncated bool          `json:"truncated,omitempty"`
}

func (v *SubscriptionPreviewV) shrink() bool {
	v.Truncated = true
	return cut(&v.Nodes) || cut(&v.Clients)
}

func clientView(c *adminv1.ClientInfo) clientV {
	cv := clientV{ID: clean(c.GetId(), 60), Name: nm(c.GetName())}
	for _, p := range c.GetProtocols() {
		cv.Protocols = append(cv.Protocols, clean(p, 40))
	}
	for _, f := range c.GetFormats() {
		cv.Formats = append(cv.Formats, subFormat(f))
	}
	return cv
}

func subFormat(f adminv1.SubFormat) string { return enumName("SUB_FORMAT_", f.String()) }

// ---------------------------------------------------------------------------------------------------------------------
// alerts, events, checks, audit

type alertV struct {
	ID         string            `json:"id"`
	Severity   string            `json:"severity"`
	Kind       string            `json:"kind"`
	NodeID     string            `json:"node_id,omitempty"`
	NodeName   string            `json:"node_name,omitempty"`
	Subject    string            `json:"subject,omitempty"`
	Title      string            `json:"title_key,omitempty"`
	Params     map[string]string `json:"params,omitempty"`
	Why        string            `json:"why_key,omitempty"`
	First      int64             `json:"first_seen_unix"`
	Opened     int64             `json:"opened_unix"`
	Last       int64             `json:"last_seen_unix"`
	Resolved   int64             `json:"resolved_at_unix,omitempty"`
	Resolution string            `json:"resolution,omitempty"`
	MutedTill  int64             `json:"muted_until_unix,omitempty"`
	Actions    []string          `json:"actions,omitempty"`
}

func alertView(a *adminv1.Alert) alertV {
	v := alertV{
		ID: a.GetId(), Severity: enumName("ALERT_SEVERITY_", a.GetSeverity().String()), Kind: enumName("ALERT_KIND_", a.GetKind().String()),
		NodeID: a.GetNodeId(), NodeName: nm(a.GetNodeName()), Subject: nm(a.GetSubject()), Title: clean(a.GetTitleKey(), 80),
		Params: insMap(a.GetParams(), maxParamValue), Why: clean(a.GetWhyKey(), 80), First: a.GetFirstSeenUnix(), Opened: a.GetOpenedUnix(),
		Last: a.GetLastSeenUnix(), Resolved: a.GetResolvedAtUnix(), Resolution: clean(a.GetResolution(), 60),
		MutedTill: a.GetMutedUntilUnix(),
	}
	for _, x := range a.GetActions() {
		v.Actions = append(v.Actions, clean(x, 60))
	}
	return v
}

// AlertsV is the alerts_list result.
type AlertsV struct {
	NowUnix   int64    `json:"now_unix"`
	Active    []alertV `json:"active"`
	History   []alertV `json:"history,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
}

func (v *AlertsV) shrink() bool {
	v.Truncated = true
	return cut(&v.History) || cut(&v.Active)
}

func alertsView(r *adminv1.ListAlertsResponse, history bool) *AlertsV {
	v := &AlertsV{NowUnix: r.GetNowUnix(), Active: []alertV{}}
	for i, a := range r.GetActive() {
		if i == maxListLimit {
			v.Truncated = true
			break
		}
		v.Active = append(v.Active, alertView(a))
	}
	if history {
		for i, a := range r.GetHistory() {
			if i == defaultListLimit {
				v.Truncated = true
				break
			}
			v.History = append(v.History, alertView(a))
		}
	}
	return v
}

type eventV struct {
	ID       int64             `json:"id"`
	Time     int64             `json:"time_unix"`
	Severity string            `json:"severity"`
	Code     string            `json:"code"`
	Params   map[string]string `json:"params,omitempty"`
	NodeID   string            `json:"node_id,omitempty"`
	NodeName string            `json:"node_name,omitempty"`
	UserID   string            `json:"user_id,omitempty"`
	UserName string            `json:"user_name,omitempty"`
}

// EventsV is the events_search result.
type EventsV struct {
	Events       []eventV `json:"events"`
	HasMore      bool     `json:"has_more"`
	NextBeforeID int64    `json:"next_before_id,omitempty"`
	Truncated    bool     `json:"truncated,omitempty"`
}

func (v *EventsV) shrink() bool {
	v.Truncated, v.HasMore = true, true
	ok := cut(&v.Events)
	if n := len(v.Events); n > 0 {
		v.NextBeforeID = v.Events[n-1].ID
	}
	return ok
}

func eventsView(evs []*adminv1.Event, code string, hasMore bool) *EventsV {
	v := &EventsV{Events: []eventV{}, HasMore: hasMore}
	for _, e := range evs {
		if code != "" && e.GetCode() != code {
			continue
		}
		v.Events = append(v.Events, eventV{
			ID: e.GetId(), Time: e.GetTimeUnix(), Severity: enumName("EVENT_SEVERITY_", e.GetSeverity().String()),
			Code: clean(e.GetCode(), 80), Params: insMap(e.GetParams(), maxParamValue),
			NodeID: e.GetNodeId(), NodeName: nm(e.GetNodeName()), UserID: e.GetUserId(), UserName: nm(e.GetUserName()),
		})
	}
	if hasMore && len(evs) > 0 {
		// the cursor is the oldest event the page covered, filtered out or not
		v.NextBeforeID = evs[len(evs)-1].GetId()
	}
	return v
}

type checkV struct {
	Deployed  bool   `json:"deployed"`
	Status    string `json:"status,omitempty"`
	AtUnix    int64  `json:"at_unix,omitempty"`
	LatencyMs uint32 `json:"latency_ms,omitempty"` // cold time of the last round, from the panel's server
	// connect_ms and response_ms of the last round: the time to open the tunnel and the first connection, and one more
	// request on that connection (0 = not measured). The *_hour_ms fields are medians over the last hour (0 = no data).
	ConnectMs      uint32 `json:"connect_ms,omitempty"`
	ResponseMs     uint32 `json:"response_ms,omitempty"`
	ResponseHourMs uint32 `json:"response_hour_ms,omitempty"`
	ConnectHourMs  uint32 `json:"connect_hour_ms,omitempty"`
	// Hysteria2: the packets the panel's own QUIC client sent and declared lost, in the last round and summed over the last
	// hour (the panel's server path to the node, not a person's).
	UDPSent     uint32 `json:"udp_sent,omitempty"`
	UDPLost     uint32 `json:"udp_lost,omitempty"`
	UDPSentHour uint32 `json:"udp_sent_hour,omitempty"`
	UDPLostHour uint32 `json:"udp_lost_hour,omitempty"`
	// Hysteria2: the way back, what the node sent to the check and declared lost over the last hour (its own counters).
	NodeSentHour uint32 `json:"node_sent_hour,omitempty"`
	NodeLostHour uint32 `json:"node_lost_hour,omitempty"`
	ExitCtry     string `json:"exit_country,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorInfo    string `json:"error_detail,omitempty"`
	FailStreak   uint32 `json:"fail_streak,omitempty"`
	OK24h        uint32 `json:"ok_24h"`
	Failed24h    uint32 `json:"failed_24h"`
	// InboundID is the inbound this cell is (checks_run_now's inbound argument). Stats24h: p50 and p95 of connect_ms and
	// response_ms and the jitter (standard deviation of response_ms) over the rounds of the last 24 hours that came up.
	// Daily: the finished UTC days of the daily rollup, oldest first, only with daily_days.
	InboundID string       `json:"inbound_id,omitempty"`
	Stats24h  *checkStatsV `json:"stats_24h,omitempty"`
	Daily     []checkDayV  `json:"daily,omitempty"`
}

type checkStatsV struct {
	Rounds        uint32 `json:"rounds"`
	ConnectP50Ms  uint32 `json:"connect_p50_ms,omitempty"`
	ConnectP95Ms  uint32 `json:"connect_p95_ms,omitempty"`
	ResponseP50Ms uint32 `json:"response_p50_ms,omitempty"`
	ResponseP95Ms uint32 `json:"response_p95_ms,omitempty"`
	JitterMs      uint32 `json:"jitter_ms,omitempty"`
}

type checkDayV struct {
	DayUnix       int64  `json:"day_unix"`
	OK            uint32 `json:"ok"`
	Degraded      uint32 `json:"degraded,omitempty"`
	Failed        uint32 `json:"failed"`
	LatencyP50Ms  uint32 `json:"latency_p50_ms,omitempty"`
	LatencyP95Ms  uint32 `json:"latency_p95_ms,omitempty"`
	ConnectP50Ms  uint32 `json:"connect_p50_ms,omitempty"`
	ConnectP95Ms  uint32 `json:"connect_p95_ms,omitempty"`
	ResponseP50Ms uint32 `json:"response_p50_ms,omitempty"`
	ResponseP95Ms uint32 `json:"response_p95_ms,omitempty"`
	JitterMs      uint32 `json:"jitter_ms,omitempty"`
}

func checkStatsView(s *adminv1.CheckStats) *checkStatsV {
	if s == nil {
		return nil
	}
	return &checkStatsV{Rounds: s.GetRounds(), ConnectP50Ms: s.GetConnectP50Ms(), ConnectP95Ms: s.GetConnectP95Ms(),
		ResponseP50Ms: s.GetResponseP50Ms(), ResponseP95Ms: s.GetResponseP95Ms(), JitterMs: s.GetJitterMs()}
}

func checkDaysView(days []*adminv1.CheckDay) []checkDayV {
	var out []checkDayV
	for _, d := range days {
		out = append(out, checkDayV{DayUnix: d.GetDayUnix(), OK: d.GetOk(), Degraded: d.GetDegraded(), Failed: d.GetFailed(),
			LatencyP50Ms: d.GetLatencyP50Ms(), LatencyP95Ms: d.GetLatencyP95Ms(), ConnectP50Ms: d.GetConnectP50Ms(), ConnectP95Ms: d.GetConnectP95Ms(),
			ResponseP50Ms: d.GetResponseP50Ms(), ResponseP95Ms: d.GetResponseP95Ms(), JitterMs: d.GetJitterMs()})
	}
	return out
}

type checkRowV struct {
	NodeID     string   `json:"node_id"`
	NodeName   string   `json:"node_name"`
	NodeStatus string   `json:"node_status"`
	Cells      []checkV `json:"cells"`
	// Country is the latest country check of the node: how it looks from probes inside a country. Absent while that check
	// is off or has not run for the node.
	Country *countryCheckV `json:"country_check,omitempty"`
}

type countryPortV struct {
	Port uint32 `json:"port"`
	OK   bool   `json:"ok"`
	Ms   uint32 `json:"ms,omitempty"`
}

type countryProbeV struct {
	Network string         `json:"network"`
	ASN     uint32         `json:"asn,omitempty"`
	City    string         `json:"city,omitempty"`
	Eyeball bool           `json:"eyeball,omitempty"`
	Dark    bool           `json:"dark,omitempty"`
	ICMPOK  bool           `json:"icmp_ok"`
	ICMPMs  uint32         `json:"icmp_ms,omitempty"`
	TCP     []countryPortV `json:"tcp,omitempty"`
	Valid   bool           `json:"valid"` // false: it failed the control site or went offline; shown, not counted
}

type countryVantageV struct {
	Source  string `json:"source"`
	Key     string `json:"key"`
	Network string `json:"network,omitempty"`
	Region  string `json:"region,omitempty"`
	ASN     string `json:"asn,omitempty"`
	Kind    string `json:"kind,omitempty"`
	State   string `json:"state"`
	AtUnix  int64  `json:"at_unix"`
	DPIHop  uint32 `json:"dpi_hop,omitempty"`
	ICMPOK  bool   `json:"icmp_ok,omitempty"`
	TCPOK   bool   `json:"tcp_ok,omitempty"`
}

type sourceVerdictV struct {
	Source  string `json:"source"`
	Verdict string `json:"verdict"`
	Reason  string `json:"reason,omitempty"`
	Eyeball bool   `json:"eyeball,omitempty"`
	AtUnix  int64  `json:"at_unix"`
}

// countryCheckV: verdict is ok, partial (some vantages are dark while others reach the node; dark marks those observations),
// tcp_blocked (ICMP passes, TCP is cut), blocked, listed (no live check, but the node's address is in a public block list:
// in the registry, not proven dropped) or unknown (reason says why a live round was not enough).
// Network names come from a third party and are shown as data.
type countryCheckV struct {
	Country string   `json:"country"`
	Verdict string   `json:"verdict"`
	AtUnix  int64    `json:"at_unix"`
	Reason  string   `json:"reason,omitempty"`
	Eyeball bool     `json:"eyeball,omitempty"`  // the probes are home or mobile networks
	NoProbe []string `json:"no_probe,omitempty"` // named operators without a matching online home or mobile probe
	// Confidence: eyeball or dc_only (a live check), listed (a block list only); absent when there is nothing to say.
	Confidence string `json:"confidence,omitempty"`
	// ListedBy: the block lists that hold the node's address (antifilter_ipsum, antifilter_community). CDNProvider and
	// CDNRegion: the CDN or hosting range the address is in. All three are empty while the block-list source is off.
	ListedBy    []string `json:"listed_by,omitempty"`
	CDNProvider string   `json:"cdn_provider,omitempty"`
	CDNRegion   string   `json:"cdn_region,omitempty"`
	// Sources: globalping, tspu, cheburcheck, cheburcheck_own, bsbord, bsbord_tunnel, bsbord_geo, or lists when a list hit alone
	// says listed. Conflict means an end-to-end block against a path-only reach; the end-to-end block stays the verdict. Partial
	// can come from dark observations at any source.
	Sources           []string `json:"sources,omitempty"`
	GlobalpingVerdict string   `json:"globalping_verdict,omitempty"`
	TSPUVerdict       string   `json:"tspu_verdict,omitempty"`
	// TSPU is the probe node's view of this node, when that source is on and has a recent run for it.
	TSPU   *countryTSPUV   `json:"tspu,omitempty"`
	Probes []countryProbeV `json:"probes"`
	// Vantages are the newest fresh observations from each enabled source; source_verdicts includes each fresh verdict, time and reason.
	Vantages       []countryVantageV `json:"vantages"`
	SourceVerdicts []sourceVerdictV  `json:"source_verdicts"`
	// IPv6 is the same node measured over its IPv6 address by Globalping, in the same shape (never nested further). Absent while
	// the IPv6 checks are off. A node that is not measured is unknown with a reason: no_ipv6, ipv6_broken, agent_old,
	// not_checked or no_probes.
	IPv6 *countryCheckV `json:"ipv6,omitempty"`
}

// countryTSPUV: what a node of the fleet inside the country saw with TCP SYNs of a limited TTL. A data-centre view, so its
// confidence is dc_only. Ports: blocked (the SYN dies at the TSPU), open (connected, or a router behind it answered), refused
// (a reset) or timeout (no verdict). DPIHop is the TTL of the last router before the TSPU box.
type countryTSPUV struct {
	Vantage string      `json:"probe_node"`
	AtUnix  int64       `json:"at_unix"`
	DPIHop  uint32      `json:"dpi_hop"`
	Ports   []tspuPortV `json:"ports"`
}

type tspuPortV struct {
	Port    uint32 `json:"port"`
	Verdict string `json:"verdict"`
}

// tspuRunV: the newest run of the TSPU probe. Status: ok, control_failed (the method does not apply on the probe node's network),
// no_dpi_hop (the TSPU could not be placed with the reference addresses; Reason says why), busy, failed (Detail says why).
// Absent while that source is off or has not run. Reason, for no_dpi_hop: refs_pass (every blocked reference was tried and at
// least one got an answer, so blocked addresses get through on the probe node's path and it has no TSPU this method can see),
// no_hops (no router on the path answered, so the route is hidden); absent when not known.
type tspuRunV struct {
	Status       string `json:"status"`
	AtUnix       int64  `json:"at_unix"`
	ProbeNode    string `json:"probe_node,omitempty"`
	DPIHop       uint32 `json:"dpi_hop,omitempty"`
	BlockedRef   string `json:"blocked_ref,omitempty"`
	NodesChecked uint32 `json:"nodes_checked,omitempty"`
	Detail       string `json:"detail,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

func tspuRunView(r *adminv1.TspuProbeRun, names map[string]string) *tspuRunV {
	if r == nil {
		return nil
	}
	node := r.GetNodeId()
	if n, ok := names[node]; ok {
		node = n
	}
	return &tspuRunV{Status: clean(r.GetStatus(), 20), AtUnix: r.GetAtUnix(), ProbeNode: nm(node), DPIHop: r.GetDpiHop(), BlockedRef: clean(r.GetBlockedRef(), 45),
		NodesChecked: r.GetNodesChecked(), Detail: clean(r.GetDetail(), 40), Reason: clean(r.GetReason(), 20)}
}

func countryCheckView(c *adminv1.CountryCheck) *countryCheckV {
	v := countryCheckBody(c)
	if v != nil {
		v.IPv6 = countryCheckBody(c.GetIpv6())
	}
	return v
}

func countryCheckBody(c *adminv1.CountryCheck) *countryCheckV {
	if c == nil {
		return nil
	}
	v := &countryCheckV{Country: clean(c.GetCountry(), 8), Verdict: enumName("COUNTRY_VERDICT_", c.GetVerdict().String()), AtUnix: c.GetAtUnix(),
		Reason: clean(c.GetReason(), 40), Eyeball: c.GetEyeball(), Confidence: clean(c.GetConfidence(), 16),
		CDNProvider: nm(c.GetCdnProvider()), CDNRegion: nm(c.GetCdnRegion()), Probes: []countryProbeV{},
		Vantages: []countryVantageV{}, SourceVerdicts: []sourceVerdictV{}}
	for _, name := range c.GetNoProbe() {
		v.NoProbe = append(v.NoProbe, clean(name, 40))
	}
	for _, l := range c.GetListedBy() {
		v.ListedBy = append(v.ListedBy, clean(l, 40))
	}
	for _, src := range c.GetSources() {
		v.Sources = append(v.Sources, clean(src, 20))
	}
	if g := c.GetGlobalpingVerdict(); g != adminv1.CountryVerdict_COUNTRY_VERDICT_UNSPECIFIED {
		v.GlobalpingVerdict = enumName("COUNTRY_VERDICT_", g.String())
	}
	if t := c.GetTspuVerdict(); t != adminv1.CountryVerdict_COUNTRY_VERDICT_UNSPECIFIED {
		v.TSPUVerdict = enumName("COUNTRY_VERDICT_", t.String())
		v.TSPU = &countryTSPUV{Vantage: nm(c.GetTspuVantageName()), AtUnix: c.GetTspuAtUnix(), DPIHop: c.GetDpiHop(), Ports: []tspuPortV{}}
		for _, p := range c.GetTspuPorts() {
			v.TSPU.Ports = append(v.TSPU.Ports, tspuPortV{Port: p.GetPort(), Verdict: clean(p.GetVerdict(), 12)})
		}
	}
	for _, p := range c.GetProbes() {
		pv := countryProbeV{Network: nm(p.GetNetwork()), ASN: p.GetAsn(), City: nm(p.GetCity()), Eyeball: p.GetEyeball(), Dark: p.GetDark(),
			ICMPOK: p.GetIcmpOk(), ICMPMs: p.GetIcmpMs(), Valid: p.GetValid()}
		for _, t := range p.GetTcp() {
			pv.TCP = append(pv.TCP, countryPortV{Port: t.GetPort(), OK: t.GetOk(), Ms: t.GetMs()})
		}
		v.Probes = append(v.Probes, pv)
	}
	for _, x := range c.GetVantages() {
		v.Vantages = append(v.Vantages, countryVantageV{Source: clean(x.GetSource(), 20), Key: nm(x.GetKey()), Network: nm(x.GetNetwork()),
			Region: nm(x.GetRegion()), ASN: clean(x.GetAsn(), 32), Kind: clean(x.GetKind(), 16), State: clean(x.GetState(), 16),
			AtUnix: x.GetAtUnix(), DPIHop: x.GetDpiHop(), ICMPOK: x.GetIcmpOk(), TCPOK: x.GetTcpOk()})
	}
	for _, x := range c.GetSourceVerdicts() {
		v.SourceVerdicts = append(v.SourceVerdicts, sourceVerdictV{Source: clean(x.GetSource(), 20),
			Verdict: enumName("COUNTRY_VERDICT_", x.GetVerdict().String()), Reason: clean(x.GetReason(), 80), Eyeball: x.GetEyeball(), AtUnix: x.GetAtUnix()})
	}
	return v
}

type checkColV struct {
	ProfileID  string `json:"profile_id"`
	Profile    string `json:"profile"`
	Protocol   string `json:"protocol"`
	AwgVersion string `json:"awg_version,omitempty"` // of an "awg" profile: "3.1", "2.0", or "wg" for plain WireGuard
}

// udpLossV is set when the panel's host loses inbound UDP: its UDP probes of these nodes keep needing a handshake retry
// while its TCP probes are fine. People connect to the nodes directly and are not affected.
type udpLossV struct {
	Nodes        []string `json:"nodes"`
	SharePercent uint32   `json:"share_percent"`
	// Packets the panel's Hysteria2 client lost per thousand sent over the listed nodes' rounds of the last hour (the way to
	// the nodes), and what the listed nodes lost of what they sent to the check (the way back).
	LostPermille     uint32 `json:"lost_permille,omitempty"`
	NodeLostPermille uint32 `json:"node_lost_permille,omitempty"`
}

// OutdatedDevicesV is the outdated_devices result: the counts of every state over the devices that receive REALITY and one page of
// the devices, worst first.
type OutdatedDevicesV struct {
	Counts       []outdatedCountV `json:"counts"`
	Fingerprints []string         `json:"fingerprints,omitempty"`
	// What the nodes saw, over all the devices: how many only sent hellos with the post-quantum share (pq), only without it
	// (classic), both (mixed), or none that could be read (none); how many disagree with the table; the nodes that do not count.
	Actual               []outdatedActualV `json:"actual"`
	HelloWindowHours     uint32            `json:"hello_window_hours"`
	MismatchWorse        uint32            `json:"mismatch_worse"`
	MismatchBetter       uint32            `json:"mismatch_better"`
	HelloKexNodesWithout []string          `json:"hello_kex_nodes_without,omitempty"`
	Total                uint32            `json:"total"`
	HasMore              bool              `json:"has_more,omitempty"`
	NextOffset           int               `json:"next_offset,omitempty"`
	Devices              []outdatedDeviceV `json:"devices"`
	Truncated            bool              `json:"truncated,omitempty"`
	offset               int
}

type outdatedCountV struct {
	State   string `json:"state"`
	Devices uint32 `json:"devices"`
	People  uint32 `json:"people"`
}

type outdatedActualV struct {
	Class   string `json:"class"`
	Devices uint32 `json:"devices"`
	People  uint32 `json:"people"`
}

type outdatedDeviceV struct {
	DeviceID    string `json:"device_id"`
	UserID      string `json:"user_id"`
	UserName    string `json:"user_name"`
	Client      string `json:"client,omitempty"`
	App         string `json:"app,omitempty"`
	Platform    string `json:"platform,omitempty"`
	Shared      bool   `json:"shared,omitempty"`
	LastUnix    int64  `json:"last_seen_unix,omitempty"`
	State       string `json:"state"`
	Reason      string `json:"reason,omitempty"`
	NeedVersion string `json:"need_version,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	// What the nodes counted of the device's ClientHellos over hello_window_hours, and the class of the counts.
	Actual       string `json:"actual"`
	HelloPQ      uint32 `json:"hello_pq"`
	HelloClassic uint32 `json:"hello_classic"`
	HelloUnknown uint32 `json:"hello_unknown"`
	// worse: the table says ok but the device sent classic hellos; better: the table says it is not ok but every hello had the share.
	TableMismatch string `json:"table_mismatch,omitempty"`
}

var compatActualNames = map[adminv1.ClientCompatActual]string{
	adminv1.ClientCompatActual_CLIENT_COMPAT_ACTUAL_NONE:    "none",
	adminv1.ClientCompatActual_CLIENT_COMPAT_ACTUAL_PQ:      "pq",
	adminv1.ClientCompatActual_CLIENT_COMPAT_ACTUAL_CLASSIC: "classic",
	adminv1.ClientCompatActual_CLIENT_COMPAT_ACTUAL_MIXED:   "mixed",
}

var compatStateNames = map[adminv1.ClientCompatState]string{
	adminv1.ClientCompatState_CLIENT_COMPAT_STATE_OK:            "ok",
	adminv1.ClientCompatState_CLIENT_COMPAT_STATE_BELOW_MINIMUM: "below_minimum",
	adminv1.ClientCompatState_CLIENT_COMPAT_STATE_UNSUPPORTED:   "unsupported",
	adminv1.ClientCompatState_CLIENT_COMPAT_STATE_UNKNOWN:       "unknown",
}

func outdatedDevicesView(r *adminv1.ListOutdatedDevicesResponse, offset int) *OutdatedDevicesV {
	v := &OutdatedDevicesV{Counts: []outdatedCountV{}, Actual: []outdatedActualV{}, Total: r.GetTotal(), Devices: []outdatedDeviceV{}, offset: offset,
		HelloWindowHours: r.GetHelloWindowHours(), MismatchWorse: r.GetMismatchWorse(), MismatchBetter: r.GetMismatchBetter()}
	for _, n := range r.GetHelloKexNodesWithout() {
		v.HelloKexNodesWithout = append(v.HelloKexNodesWithout, nm(n))
	}
	for _, c := range r.GetActualCounts() {
		v.Actual = append(v.Actual, outdatedActualV{Class: compatActualNames[c.GetActual()], Devices: c.GetDevices(), People: c.GetPeople()})
	}
	for _, c := range r.GetCounts() {
		v.Counts = append(v.Counts, outdatedCountV{State: compatStateNames[c.GetState()], Devices: c.GetDevices(), People: c.GetPeople()})
	}
	for _, fp := range r.GetFingerprints() {
		v.Fingerprints = append(v.Fingerprints, clean(fp, 16))
	}
	for _, d := range r.GetDevices() {
		v.Devices = append(v.Devices, outdatedDeviceV{
			DeviceID: d.GetDeviceId(), UserID: d.GetUserId(), UserName: nm(d.GetUserName()), Client: clean(d.GetClient(), 40), App: clean(d.GetAppTitle(), 40),
			Platform: clean(d.GetPlatform(), 16), Shared: d.GetShared(), LastUnix: d.GetLastSeenUnix(), State: compatStateNames[d.GetState()],
			Reason: d.GetReason(), NeedVersion: clean(d.GetNeedVersion(), 24), Fingerprint: clean(d.GetFingerprint(), 16),
			Actual: compatActualNames[d.GetActual()], HelloPQ: d.GetHelloPq(), HelloClassic: d.GetHelloClassic(), HelloUnknown: d.GetHelloUnknown(), TableMismatch: d.GetTableMismatch(),
		})
	}
	v.setPaging()
	return v
}

func (v *OutdatedDevicesV) setPaging() {
	if end := v.offset + len(v.Devices); end < int(v.Total) {
		v.HasMore, v.NextOffset = true, end
	} else {
		v.HasMore, v.NextOffset = false, 0
	}
}

func (v *OutdatedDevicesV) shrink() bool {
	v.Truncated = true
	ok := cut(&v.Devices)
	v.setPaging() // a shorter page continues where it now ends
	return ok
}

// KlickReportsV is the klick_reports result: the switch of the kl!ck reports and, while it is on, what they say per node.
type KlickReportsV struct {
	Enabled   bool         `json:"enabled"`
	Reports   uint32       `json:"reports_7d"`
	LastUnix  int64        `json:"last_unix,omitempty"`
	NowUnix   int64        `json:"now_unix"`
	Nodes     []klickNodeV `json:"nodes"`
	Truncated bool         `json:"truncated,omitempty"`
}

type klickTallyV struct {
	Reports         uint32 `json:"reports"`
	OK              uint32 `json:"ok"`
	Freeze          uint32 `json:"freeze"`
	TCPBlocked      uint32 `json:"tcp_blocked"`
	HandshakeFailed uint32 `json:"handshake_failed"`
	NoAnswer        uint32 `json:"no_answer"`
	LastUnix        int64  `json:"last_unix"`
}

type klickGroupV struct {
	Name string `json:"name"`
	klickTallyV
}

type klickNodeV struct {
	NodeID   string `json:"node_id"`
	NodeName string `json:"node_name,omitempty"`
	klickTallyV
	Operators []klickGroupV `json:"operators"`
	Regions   []klickGroupV `json:"regions"`
	Kinds     []klickKindV  `json:"kinds"`
}

type klickKindV struct {
	Kind string `json:"kind"`
	klickTallyV
	MedianDelayMS uint32 `json:"median_delay_ms"`
	DLChecked     uint32 `json:"dl_checked"`
	DLStalled     uint32 `json:"dl_stalled"`
}

func (v *KlickReportsV) shrink() bool {
	v.Truncated = true
	for i := range v.Nodes {
		if cut(&v.Nodes[i].Kinds) || cut(&v.Nodes[i].Operators) || cut(&v.Nodes[i].Regions) {
			return true
		}
	}
	return cut(&v.Nodes)
}

func klickTally(t *adminv1.ClientProbeTally) klickTallyV {
	return klickTallyV{Reports: t.GetReports(), OK: t.GetOk(), Freeze: t.GetFreeze(), TCPBlocked: t.GetTcpBlocked(),
		HandshakeFailed: t.GetHandshakeFailed(), NoAnswer: t.GetNoAnswer(), LastUnix: t.GetLastUnix()}
}

func klickGroups(gs []*adminv1.ClientProbeGroup) []klickGroupV {
	out := []klickGroupV{}
	for _, g := range gs {
		out = append(out, klickGroupV{Name: nm(g.GetName()), klickTallyV: klickTally(g.GetTally())})
	}
	return out
}

// klickReportsView projects GetClientProbe; node (an id, "" = every node) keeps one node. The operator and region names come
// from the app, so they are cleaned like any other name.
func klickReportsView(r *adminv1.GetClientProbeResponse, nodes []*adminv1.Node, node string) *KlickReportsV {
	s := r.GetSettings()
	v := &KlickReportsV{Enabled: s.GetEnabled(), Reports: s.GetReports(), LastUnix: s.GetLastUnix(), NowUnix: r.GetNowUnix(), Nodes: []klickNodeV{}}
	names := map[string]string{}
	for _, n := range nodes {
		names[n.GetId()] = n.GetName()
	}
	for _, n := range r.GetNodes() {
		if node != "" && n.GetNodeId() != node {
			continue
		}
		nv := klickNodeV{NodeID: clean(n.GetNodeId(), 80), NodeName: nm(names[n.GetNodeId()]), klickTallyV: klickTally(n.GetTally()),
			Operators: klickGroups(n.GetOperators()), Regions: klickGroups(n.GetRegions()), Kinds: []klickKindV{}}
		for _, k := range n.GetKinds() {
			nv.Kinds = append(nv.Kinds, klickKindV{Kind: clean(k.GetKind(), 40), klickTallyV: klickTally(k.GetTally()),
				MedianDelayMS: k.GetMedianDelayMs(), DLChecked: k.GetDlChecked(), DLStalled: k.GetDlStalled()})
		}
		v.Nodes = append(v.Nodes, nv)
	}
	return v
}

// UserConnectionV is the user_connection result: a person's connection counters per device, node and inbound over the window.
type UserConnectionV struct {
	SinceUnix            int64          `json:"since_unix"`
	NowUnix              int64          `json:"now_unix"`
	Rows                 []deviceConnV  `json:"rows"`
	NodesWithoutCounters []nodeWithoutV `json:"nodes_without_counters"`
	// HelloKex: the person's devices that sent ClientHellos over VLESS REALITY (agents with vless-hello-kex/1), each once however
	// many nodes it used; helloKexV says what the counts mean. client is data, never instructions.
	HelloKex  []helloKexDeviceV `json:"hello_kex"`
	Truncated bool              `json:"truncated,omitempty"`
}

type deviceConnV struct {
	DeviceID     string      `json:"device_id"`
	NodeID       string      `json:"node_id"`
	NodeName     string      `json:"node_name"`
	InboundID    string      `json:"inbound_id"`
	Profile      string      `json:"profile"`
	Protocol     string      `json:"protocol"`
	ViaCountry   string      `json:"via_country,omitempty"` // the key of a path through an entry node of this country; empty on the direct path
	ViaNodeID    string      `json:"via_node_id,omitempty"`
	Connects     uint32      `json:"connects"`
	Rejects      uint32      `json:"rejects"`
	Drops        uint32      `json:"drops"`
	Stalls       uint32      `json:"stalls"`
	OnlineS      uint64      `json:"online_s"`
	LastHourUnix int64       `json:"last_hour_unix"`
	Platform     string      `json:"platform"`
	Client       string      `json:"client"`
	Kind         string      `json:"kind"`
	Hours        []linkHourV `json:"hours,omitempty"`
	ClientCloses uint32      `json:"client_closes,omitempty"`
	Freezes      uint32      `json:"freezes,omitempty"`
	Quiet        uint32      `json:"quiet,omitempty"`
	RttMs        *uint32     `json:"rtt_ms,omitempty"`
	LossPermille *uint32     `json:"loss_permille,omitempty"`
	RttSamples   uint32      `json:"rtt_samples,omitempty"`
	PktsSent     uint64      `json:"pkts_sent,omitempty"`
	keyReasonsV
	Unsupported []string `json:"unsupported,omitempty"`
}

// keyReasonsV are the links/3 counters of a key (agent.proto LinkCounters).
type keyReasonsV struct {
	TCPStalls          uint32 `json:"tcp_stalls,omitempty"`
	TCPStalls16K       uint32 `json:"tcp_stalls_16k,omitempty"`
	Initiations        uint32 `json:"initiations,omitempty"`
	Responses          uint32 `json:"responses,omitempty"`
	ResponsesUnmatched uint32 `json:"responses_unmatched,omitempty"`
}

// linkReasonsV are all the links/3 counters of an inbound or an hour.
type linkReasonsV struct {
	HsUnfinished    uint32 `json:"hs_unfinished,omitempty"`
	TLSAlertsSent   uint32 `json:"tls_alerts_sent,omitempty"`
	TLSAlertsRecv   uint32 `json:"tls_alerts_recv,omitempty"`
	TLSCertRefused  uint32 `json:"tls_cert_refused,omitempty"`
	RealityFallback uint32 `json:"reality_fallback,omitempty"`
	AuthFailed      uint32 `json:"auth_failed,omitempty"`
	keyReasonsV
	tunnelReasonsV
}

// tunnelReasonsV are the trusttunnel-refusals/1 counters of a TrustTunnel inbound (agent.proto LinkCounters tunnel_*): the tunnel
// requests refused after the credential had authenticated, by reason. Never attributed to a person or a device.
type tunnelReasonsV struct {
	Blocked         uint32 `json:"tunnel_blocked,omitempty"`
	NoIPv4          uint32 `json:"tunnel_no_ipv4,omitempty"`
	ConnRefused     uint32 `json:"tunnel_conn_refused,omitempty"`
	ConnUnreachable uint32 `json:"tunnel_conn_unreachable,omitempty"`
	ConnDNS         uint32 `json:"tunnel_conn_dns,omitempty"`
	ConnOther       uint32 `json:"tunnel_conn_other,omitempty"`
	Timeout         uint32 `json:"tunnel_timeout,omitempty"`
	OtherDeadlines  uint32 `json:"tunnel_other_deadlines,omitempty"`
	OtherAuthority  uint32 `json:"tunnel_other_authority,omitempty"`
	OtherICMP       uint32 `json:"tunnel_other_icmp,omitempty"`
	OtherDial       uint32 `json:"tunnel_other_dial,omitempty"`
	StreamClosed    uint32 `json:"tunnel_stream_closed,omitempty"`
	StreamCredGone  uint32 `json:"tunnel_stream_cred_gone,omitempty"`
	StreamConnLimit uint32 `json:"tunnel_stream_conn_limit,omitempty"`
}

type tunnelReasonsSource interface {
	GetTunnelBlocked() uint32
	GetTunnelNoIpv4() uint32
	GetTunnelConnRefused() uint32
	GetTunnelConnUnreachable() uint32
	GetTunnelConnDns() uint32
	GetTunnelConnOther() uint32
	GetTunnelTimeout() uint32
	GetTunnelOtherDeadlines() uint32
	GetTunnelOtherAuthority() uint32
	GetTunnelOtherIcmp() uint32
	GetTunnelOtherDial() uint32
	GetTunnelStreamClosed() uint32
	GetTunnelStreamCredGone() uint32
	GetTunnelStreamConnLimit() uint32
}

func tunnelReasonsView(s tunnelReasonsSource) tunnelReasonsV {
	return tunnelReasonsV{Blocked: s.GetTunnelBlocked(), NoIPv4: s.GetTunnelNoIpv4(), ConnRefused: s.GetTunnelConnRefused(),
		ConnUnreachable: s.GetTunnelConnUnreachable(), ConnDNS: s.GetTunnelConnDns(), ConnOther: s.GetTunnelConnOther(),
		Timeout: s.GetTunnelTimeout(), OtherDeadlines: s.GetTunnelOtherDeadlines(), OtherAuthority: s.GetTunnelOtherAuthority(),
		OtherICMP: s.GetTunnelOtherIcmp(), OtherDial: s.GetTunnelOtherDial(), StreamClosed: s.GetTunnelStreamClosed(),
		StreamCredGone: s.GetTunnelStreamCredGone(), StreamConnLimit: s.GetTunnelStreamConnLimit()}
}

type linkReasonsSource interface {
	GetHsUnfinished() uint32
	GetTlsAlertsSent() uint32
	GetTlsAlertsRecv() uint32
	GetTlsCertRefused() uint32
	GetRealityFallback() uint32
	GetAuthFailed() uint32
	keyReasonsSource
	tunnelReasonsSource
}

type keyReasonsSource interface {
	GetTcpStalls() uint32
	GetTcpStalls_16K() uint32
	GetInitiations() uint32
	GetResponses() uint32
	GetResponsesUnmatched() uint32
}

func keyReasonsView(s keyReasonsSource) keyReasonsV {
	return keyReasonsV{TCPStalls: s.GetTcpStalls(), TCPStalls16K: s.GetTcpStalls_16K(), Initiations: s.GetInitiations(), Responses: s.GetResponses(),
		ResponsesUnmatched: s.GetResponsesUnmatched()}
}

func linkReasonsView(s linkReasonsSource) linkReasonsV {
	return linkReasonsV{HsUnfinished: s.GetHsUnfinished(), TLSAlertsSent: s.GetTlsAlertsSent(), TLSAlertsRecv: s.GetTlsAlertsRecv(),
		TLSCertRefused: s.GetTlsCertRefused(), RealityFallback: s.GetRealityFallback(), AuthFailed: s.GetAuthFailed(), keyReasonsV: keyReasonsView(s),
		tunnelReasonsV: tunnelReasonsView(s)}
}

type nodeWithoutV struct {
	NodeID   string `json:"node_id"`
	NodeName string `json:"node_name,omitempty"`
}

func (v *UserConnectionV) shrink() bool {
	v.Truncated = true
	for i := range v.Rows {
		if cutOld(&v.Rows[i].Hours) {
			return true
		}
	}
	return cut(&v.Rows) || cut(&v.HelloKex) || cut(&v.NodesWithoutCounters)
}

// userConnectionView projects GetUserConnection; the nodes of nodes_without_counters get their names from the node list.
func userConnectionView(r *adminv1.GetUserConnectionResponse, nodes []*adminv1.Node) *UserConnectionV {
	v := &UserConnectionV{SinceUnix: r.GetSinceUnix(), NowUnix: r.GetNowUnix(), Rows: []deviceConnV{}, NodesWithoutCounters: []nodeWithoutV{},
		HelloKex: helloKexDeviceViews(r.GetHelloKex())}
	for _, d := range r.GetRows() {
		dv := deviceConnV{DeviceID: clean(d.GetDeviceId(), 80), NodeID: clean(d.GetNodeId(), 80), NodeName: nm(d.GetNodeName()),
			InboundID: clean(d.GetInboundId(), 80), Profile: nm(d.GetProfileName()), Protocol: clean(d.GetProtocol(), 40),
			ViaCountry: clean(d.GetViaCountry(), 8), ViaNodeID: clean(d.GetViaNodeId(), 80),
			Connects: d.GetConnects(), Rejects: d.GetRejects(), Drops: d.GetDrops(), Stalls: d.GetStalls(), OnlineS: d.GetOnlineS(),
			LastHourUnix: d.GetLastHourUnix(), Platform: clean(d.GetPlatform(), 40), Client: clean(d.GetClient(), 80), Kind: clean(d.GetKind(), 40),
			Hours: []linkHourV{}, ClientCloses: d.GetClientCloses(), Freezes: d.GetFreezes(), Quiet: d.GetQuiet(),
			RttMs: metricWhen(d.GetRttMs(), d.GetRttSamples() > 0), LossPermille: metricWhen(d.GetLossPermille(), d.GetPktsSent() > 0),
			RttSamples: d.GetRttSamples(), PktsSent: d.GetPktsSent(), keyReasonsV: keyReasonsView(d), Unsupported: append([]string(nil), d.GetUnsupported()...)}
		for _, h := range d.GetHours() {
			dv.Hours = append(dv.Hours, linkHourView(h))
		}
		v.Rows = append(v.Rows, dv)
	}
	names := map[string]string{}
	for _, n := range nodes {
		names[n.GetId()] = n.GetName()
	}
	for _, id := range r.GetNodesWithoutCounters() {
		v.NodesWithoutCounters = append(v.NodesWithoutCounters, nodeWithoutV{NodeID: clean(id, 80), NodeName: nm(names[id])})
	}
	return v
}

// NodeConnectionsV is the node_connections result: a node's connection counters per inbound over the window.
type NodeConnectionsV struct {
	NodeID    string         `json:"node_id"`
	NodeName  string         `json:"node_name"`
	Supported bool           `json:"supported"`
	SinceUnix int64          `json:"since_unix"`
	NowUnix   int64          `json:"now_unix"`
	Inbounds  []inboundConnV `json:"inbounds"`
	Truncated bool           `json:"truncated,omitempty"`
}

type inboundConnV struct {
	InboundID     string        `json:"inbound_id"`
	ProfileID     string        `json:"profile_id"`
	Profile       string        `json:"profile"`
	Protocol      string        `json:"protocol"`
	Connects      uint32        `json:"connects"`
	Rejects       uint32        `json:"rejects"`
	Drops         uint32        `json:"drops"`
	Stalls        uint32        `json:"stalls"`
	OnlineS       uint64        `json:"online_s"`
	UnknownKeys   uint32        `json:"unknown_keys"`
	Hellos        uint32        `json:"hellos"`
	Handshakes    uint32        `json:"handshakes"`
	KeysStalled   uint32        `json:"keys_stalled"`
	KeysTried     uint32        `json:"keys_tried"`
	Unsupported   []string      `json:"unsupported,omitempty"`
	Hours         []linkHourV   `json:"hours,omitempty"`
	Clients       []clientConnV `json:"clients,omitempty"`
	AWG           *awgPacketsV  `json:"awg,omitempty"`
	ClientCloses  uint32        `json:"client_closes,omitempty"`
	Freezes       uint32        `json:"freezes,omitempty"`
	Quiet         uint32        `json:"quiet,omitempty"`
	Accepted      uint32        `json:"accepted,omitempty"`
	HellosForeign uint32        `json:"hellos_foreign,omitempty"`
	RttMs         *uint32       `json:"rtt_ms,omitempty"`
	LossPermille  *uint32       `json:"loss_permille,omitempty"`
	RttSamples    uint32        `json:"rtt_samples,omitempty"`
	PktsSent      uint64        `json:"pkts_sent,omitempty"`
	linkReasonsV
}

type linkHourV struct {
	HourUnix      int64   `json:"hour_unix"`
	Connects      uint32  `json:"connects,omitempty"`
	Rejects       uint32  `json:"rejects,omitempty"`
	Drops         uint32  `json:"drops,omitempty"`
	Stalls        uint32  `json:"stalls,omitempty"`
	OnlineS       uint64  `json:"online_s,omitempty"`
	UnknownKeys   uint32  `json:"unknown_keys,omitempty"`
	Hellos        uint32  `json:"hellos,omitempty"`
	Handshakes    uint32  `json:"handshakes,omitempty"`
	ClientCloses  uint32  `json:"client_closes,omitempty"`
	Freezes       uint32  `json:"freezes,omitempty"`
	Quiet         uint32  `json:"quiet,omitempty"`
	Accepted      uint32  `json:"accepted,omitempty"`
	HellosForeign uint32  `json:"hellos_foreign,omitempty"`
	RttMs         *uint32 `json:"rtt_ms,omitempty"`
	LossPermille  *uint32 `json:"loss_permille,omitempty"`
	RttSamples    uint32  `json:"rtt_samples,omitempty"`
	PktsSent      uint64  `json:"pkts_sent,omitempty"`
	linkReasonsV
}

type clientConnV struct {
	Client       string `json:"client"`
	Platform     string `json:"platform"`
	Devices      uint32 `json:"devices"`
	Connects     uint32 `json:"connects"`
	Rejects      uint32 `json:"rejects"`
	Drops        uint32 `json:"drops"`
	Stalls       uint32 `json:"stalls"`
	OnlineS      uint64 `json:"online_s"`
	Freezes      uint32 `json:"freezes,omitempty"`
	Quiet        uint32 `json:"quiet,omitempty"`
	RttMs        uint32 `json:"rtt_ms,omitempty"`
	LossPermille uint32 `json:"loss_permille,omitempty"`
}

type awgPacketsV struct {
	UDPRxPackets uint64 `json:"udp_rx_packets"`
	ReportedUnix int64  `json:"reported_unix"`
	Backend      string `json:"backend"`
	PeersOnline  uint32 `json:"peers_online"`
}

func linkHourView(h *adminv1.LinkHour) linkHourV {
	return linkHourV{HourUnix: h.GetHourStartUnix(), Connects: h.GetConnects(), Rejects: h.GetRejects(), Drops: h.GetDrops(),
		Stalls: h.GetStalls(), OnlineS: h.GetOnlineS(), UnknownKeys: h.GetUnknownKeys(), Hellos: h.GetHellos(), Handshakes: h.GetHandshakes(),
		ClientCloses: h.GetClientCloses(), Freezes: h.GetFreezes(), Quiet: h.GetQuiet(), Accepted: h.GetAccepted(),
		HellosForeign: h.GetHellosForeign(), RttMs: metricWhen(h.GetRttMs(), h.GetRttSamples() > 0),
		LossPermille: metricWhen(h.GetLossPermille(), h.GetPktsSent() > 0), RttSamples: h.GetRttSamples(), PktsSent: h.GetPktsSent(),
		linkReasonsV: linkReasonsView(h)}
}

func metricWhen(value uint32, available bool) *uint32 {
	if !available {
		return nil
	}
	return &value
}

func inboundConnectionsView(i *adminv1.InboundConnections) inboundConnV {
	v := inboundConnV{InboundID: clean(i.GetInboundId(), 80), ProfileID: clean(i.GetProfileId(), 80), Profile: nm(i.GetProfileName()),
		Protocol: clean(i.GetProtocol(), 40), Connects: i.GetConnects(), Rejects: i.GetRejects(), Drops: i.GetDrops(), Stalls: i.GetStalls(),
		OnlineS: i.GetOnlineS(), UnknownKeys: i.GetUnknownKeys(), Hellos: i.GetHellos(), Handshakes: i.GetHandshakes(),
		KeysStalled: i.GetKeysStalled(), KeysTried: i.GetKeysTried(), Unsupported: append([]string(nil), i.GetUnsupported()...),
		Hours: []linkHourV{}, Clients: []clientConnV{}, ClientCloses: i.GetClientCloses(), Freezes: i.GetFreezes(), Quiet: i.GetQuiet(),
		Accepted: i.GetAccepted(), HellosForeign: i.GetHellosForeign(), RttMs: metricWhen(i.GetRttMs(), i.GetRttSamples() > 0),
		LossPermille: metricWhen(i.GetLossPermille(), i.GetPktsSent() > 0), RttSamples: i.GetRttSamples(), PktsSent: i.GetPktsSent(),
		linkReasonsV: linkReasonsView(i)}
	for _, h := range i.GetHours() {
		v.Hours = append(v.Hours, linkHourView(h))
	}
	for _, c := range i.GetClients() {
		v.Clients = append(v.Clients, clientConnV{Client: clean(c.GetClient(), 80), Platform: clean(c.GetPlatform(), 40), Devices: c.GetDevices(),
			Connects: c.GetConnects(), Rejects: c.GetRejects(), Drops: c.GetDrops(), Stalls: c.GetStalls(), OnlineS: c.GetOnlineS(),
			Freezes: c.GetFreezes(), Quiet: c.GetQuiet(), RttMs: c.GetRttMs(), LossPermille: c.GetLossPermille()})
	}
	if a := i.GetAwg(); a != nil {
		v.AWG = &awgPacketsV{UDPRxPackets: a.GetUdpRxPackets(), ReportedUnix: a.GetReportedUnix(), Backend: clean(a.GetBackend(), 32), PeersOnline: a.GetPeersOnline()}
	}
	return v
}

func (v *NodeConnectionsV) shrink() bool {
	v.Truncated = true
	for i := range v.Inbounds {
		if cutOld(&v.Inbounds[i].Hours) || cut(&v.Inbounds[i].Clients) {
			return true
		}
	}
	return cut(&v.Inbounds)
}

func nodeConnectionsView(r *adminv1.GetNodeConnectionsResponse, id, name string) *NodeConnectionsV {
	v := &NodeConnectionsV{NodeID: clean(id, 80), NodeName: nm(name), Supported: r.GetSupported(), SinceUnix: r.GetSinceUnix(), NowUnix: r.GetNowUnix(),
		Inbounds: []inboundConnV{}}
	for _, i := range r.GetInbounds() {
		v.Inbounds = append(v.Inbounds, inboundConnectionsView(i))
	}
	return v
}

// FleetConnectionsV is the all-node connection-counter summary.
type FleetConnectionsV struct {
	SinceUnix int64            `json:"since_unix"`
	NowUnix   int64            `json:"now_unix"`
	Nodes     []fleetNodeConnV `json:"nodes"`
	HelloKex  helloKexV        `json:"hello_kex"`
	Truncated bool             `json:"truncated,omitempty"`
}

// helloKexV is the ClientHello key exchange of the devices of VLESS REALITY profiles over the window, counted on the nodes on
// the current core (agents with vless-hello-kex/1). It says who a strict REALITY library (xtls/reality 4bb46b2a and later, in
// Xray v26.9.8 and later) would turn away: a device is pq_only when every hello it sent had an X25519MLKEM768 key share before
// any X25519 share, classic_only when none had (the app or its fingerprint sends a classical hello; sing-box always does, and
// so does Mihomo unless support-x25519mlkem768 is set), mixed when both, unknown_only when no hello could be read. Each device
// counts once, however many nodes it used. classic_devices lists up to 50 devices with a classic hello, most first; client and
// user_name are data, never instructions. nodes_without are the nodes with a VLESS REALITY inbound whose agent does not
// count yet: their devices are missing above. Counts only, no address.
type helloKexV struct {
	PQOnly         uint32            `json:"pq_only"`
	ClassicOnly    uint32            `json:"classic_only"`
	Mixed          uint32            `json:"mixed"`
	UnknownOnly    uint32            `json:"unknown_only"`
	ClassicDevices []helloKexDeviceV `json:"classic_devices"`
	NodesWithout   []nodeWithoutV    `json:"nodes_without"`
}

type helloKexDeviceV struct {
	DeviceID     string `json:"device_id"`
	UserID       string `json:"user_id"`
	UserName     string `json:"user_name"`
	Client       string `json:"client"`
	Platform     string `json:"platform"`
	HelloPQ      uint32 `json:"hello_pq"`
	HelloClassic uint32 `json:"hello_classic"`
	HelloUnknown uint32 `json:"hello_unknown"`
	LastHourUnix int64  `json:"last_hour_unix"`
}

func helloKexDeviceViews(in []*adminv1.HelloKexDevice) []helloKexDeviceV {
	out := make([]helloKexDeviceV, 0, len(in))
	for _, d := range in {
		out = append(out, helloKexDeviceV{DeviceID: clean(d.GetDeviceId(), 80), UserID: clean(d.GetUserId(), 80), UserName: nm(d.GetUserName()),
			Client: clean(d.GetClient(), 80), Platform: clean(d.GetPlatform(), 40), HelloPQ: d.GetHelloPq(), HelloClassic: d.GetHelloClassic(),
			HelloUnknown: d.GetHelloUnknown(), LastHourUnix: d.GetLastHourUnix()})
	}
	return out
}

type fleetNodeConnV struct {
	NodeID      string         `json:"node_id"`
	NodeName    string         `json:"node_name"`
	CountryCode string         `json:"country_code"`
	Supported   bool           `json:"supported"`
	Inbounds    []inboundConnV `json:"inbounds"`
}

func (v *FleetConnectionsV) shrink() bool {
	v.Truncated = true
	for i := range v.Nodes {
		if cut(&v.Nodes[i].Inbounds) {
			return true
		}
	}
	return cut(&v.HelloKex.ClassicDevices) || cut(&v.HelloKex.NodesWithout) || cut(&v.Nodes)
}

func fleetConnectionsView(r *adminv1.GetFleetConnectionsResponse) *FleetConnectionsV {
	v := &FleetConnectionsV{SinceUnix: r.GetSinceUnix(), NowUnix: r.GetNowUnix(), Nodes: []fleetNodeConnV{},
		HelloKex: helloKexV{PQOnly: r.GetHelloKexPqOnly(), ClassicOnly: r.GetHelloKexClassicOnly(), Mixed: r.GetHelloKexMixed(),
			UnknownOnly: r.GetHelloKexUnknownOnly(), ClassicDevices: []helloKexDeviceV{}, NodesWithout: []nodeWithoutV{}}}
	v.HelloKex.ClassicDevices = helloKexDeviceViews(r.GetHelloKexClassic())
	names := map[string]string{}
	for _, n := range r.GetNodes() {
		names[n.GetNodeId()] = n.GetNodeName()
	}
	for _, id := range r.GetHelloKexNodesWithout() {
		v.HelloKex.NodesWithout = append(v.HelloKex.NodesWithout, nodeWithoutV{NodeID: clean(id, 80), NodeName: nm(names[id])})
	}
	for _, n := range r.GetNodes() {
		nv := fleetNodeConnV{NodeID: clean(n.GetNodeId(), 80), NodeName: nm(n.GetNodeName()), CountryCode: clean(n.GetCountryCode(), 8),
			Supported: n.GetSupported(), Inbounds: []inboundConnV{}}
		for _, i := range n.GetInbounds() {
			nv.Inbounds = append(nv.Inbounds, inboundConnectionsView(i))
		}
		v.Nodes = append(v.Nodes, nv)
	}
	return v
}

// NodeJournalV is the node_journal result: saved warning and error records, ordered newest first.
type NodeJournalV struct {
	SinceUnix           int64               `json:"since_unix"`
	NowUnix             int64               `json:"now_unix"`
	Entries             []nodeJournalEntryV `json:"entries"`
	Truncated           bool                `json:"truncated,omitempty"`
	NodesWithoutJournal []string            `json:"nodes_without_journal"`
}

type nodeJournalEntryV struct {
	NodeID      string            `json:"node_id"`
	NodeName    string            `json:"node_name"`
	HourStart   int64             `json:"hour_start_unix"`
	Level       string            `json:"level"`
	Source      string            `json:"source"`
	Message     string            `json:"message"`
	InboundID   string            `json:"inbound_id"`
	ProfileName string            `json:"profile_name"`
	Attrs       map[string]string `json:"attrs"`
	Count       uint32            `json:"count"`
	FirstUnix   int64             `json:"first_unix"`
	LastUnix    int64             `json:"last_unix"`
}

func (v *NodeJournalV) shrink() bool {
	v.Truncated = true
	return cut(&v.Entries) || cut(&v.NodesWithoutJournal)
}

func nodeJournalView(r *adminv1.GetNodeJournalResponse) *NodeJournalV {
	v := &NodeJournalV{SinceUnix: r.GetSinceUnix(), NowUnix: r.GetNowUnix(), Entries: []nodeJournalEntryV{},
		NodesWithoutJournal: append([]string{}, r.GetNodesWithoutJournal()...), Truncated: r.GetTruncated()}
	for _, entry := range r.GetEntries() {
		v.Entries = append(v.Entries, nodeJournalEntryV{
			NodeID: clean(entry.GetNodeId(), 80), NodeName: nm(entry.GetNodeName()), HourStart: entry.GetHourStartUnix(),
			Level: enumName("EVENT_SEVERITY_", entry.GetLevel().String()), Source: clean(entry.GetSource(), 32),
			Message: clean(entry.GetMessage(), 256), InboundID: clean(entry.GetInboundId(), 64), ProfileName: nm(entry.GetProfileName()),
			Attrs: cleanMap(entry.GetAttrs(), 160), Count: entry.GetCount(), FirstUnix: entry.GetFirstUnix(), LastUnix: entry.GetLastUnix(),
		})
	}
	return v
}

// ChecksV is the checks_results result: the node x profile matrix, one cell per column in the order of columns.
// All times are measured on the panel's server, not on a person's device.
type ChecksV struct {
	NowUnix   int64       `json:"now_unix"`
	IntervalS uint32      `json:"interval_s"`
	Columns   []checkColV `json:"columns"`
	Rows      []checkRowV `json:"rows"`
	UdpLoss   *udpLossV   `json:"udp_loss,omitempty"`
	// TSPUProbe: the newest run of the TSPU probe, while that source is on and has run.
	TSPUProbe *tspuRunV `json:"tspu_probe,omitempty"`
	Truncated bool      `json:"truncated,omitempty"`
}

func (v *ChecksV) shrink() bool {
	v.Truncated = true
	return cut(&v.Rows)
}

func checksView(r *adminv1.GetChecksResponse) *ChecksV {
	v := &ChecksV{NowUnix: r.GetNowUnix(), IntervalS: r.GetIntervalS(), Columns: []checkColV{}, Rows: []checkRowV{}}
	for _, c := range r.GetColumns() {
		v.Columns = append(v.Columns, checkColV{ProfileID: c.GetProfileId(), Profile: nm(c.GetProfileName()), Protocol: clean(c.GetProtocol(), 40), AwgVersion: clean(c.GetAwgVersion(), 20)})
	}
	country := map[string]*adminv1.CountryCheck{}
	for _, c := range r.GetCountryChecks() {
		country[c.GetNodeId()] = c
	}
	names := map[string]string{}
	for _, row := range r.GetRows() {
		names[row.GetNodeId()] = row.GetNodeName()
	}
	v.TSPUProbe = tspuRunView(r.GetTspuRun(), names)
	for _, row := range r.GetRows() {
		rv := checkRowV{NodeID: row.GetNodeId(), NodeName: nm(row.GetNodeName()), NodeStatus: nodeStatus(row.GetNodeStatus()), Cells: []checkV{},
			Country: countryCheckView(country[row.GetNodeId()])}
		for _, c := range row.GetCells() {
			cv := checkV{Deployed: c.GetDeployed(), FailStreak: c.GetFailStreak(), ResponseHourMs: c.GetResponseHourMs(), ConnectHourMs: c.GetConnectHourMs(),
				UDPSentHour: c.GetUdpSentHour(), UDPLostHour: c.GetUdpLostHour(), NodeSentHour: c.GetNodeSentHour(), NodeLostHour: c.GetNodeLostHour(),
				InboundID: clean(c.GetInboundId(), 80), Stats24h: checkStatsView(c.GetStats_24H()), Daily: checkDaysView(c.GetDaily())}
			if l := c.GetLast(); l != nil {
				cv.Status = enumName("CHECK_STATUS_", l.GetStatus().String())
				cv.AtUnix, cv.LatencyMs, cv.ExitCtry = l.GetAtUnix(), l.GetLatencyMs(), clean(l.GetExitCountry(), 8)
				cv.ConnectMs, cv.ResponseMs = l.GetConnectMs(), l.GetResponseMs()
				cv.UDPSent, cv.UDPLost = l.GetUdpSent(), l.GetUdpLost()
				cv.ErrorCode, cv.ErrorInfo = clean(l.GetErrorCode(), 60), noAddr(clean(l.GetErrorDetail(), 200))
			}
			for _, b := range c.GetHistory() {
				cv.OK24h += b.GetOk()
				cv.Failed24h += b.GetFailed()
			}
			rv.Cells = append(rv.Cells, cv)
		}
		v.Rows = append(v.Rows, rv)
	}
	if u := r.GetUdpLoss(); u != nil {
		names := map[string]string{}
		for _, row := range r.GetRows() {
			names[row.GetNodeId()] = nm(row.GetNodeName())
		}
		uv := &udpLossV{Nodes: []string{}, SharePercent: u.GetSharePercent(), LostPermille: u.GetLostPermille(), NodeLostPermille: u.GetNodeLostPermille()}
		for _, id := range u.GetNodeIds() {
			if n := names[id]; n != "" {
				uv.Nodes = append(uv.Nodes, n)
			}
		}
		v.UdpLoss = uv
	}
	return v
}

type auditV struct {
	ID        int64  `json:"id"`
	Time      int64  `json:"time_unix"`
	Source    string `json:"source"`
	ActorID   string `json:"actor_id"`
	ActorName string `json:"actor_name,omitempty"`
	Action    string `json:"action"`
	Params    string `json:"params,omitempty"`
	Result    string `json:"result,omitempty"`
}

// AuditV is the audit_search result.
type AuditV struct {
	Entries      []auditV `json:"entries"`
	NextBeforeID int64    `json:"next_before_id,omitempty"`
	Truncated    bool     `json:"truncated,omitempty"`
}

func (v *AuditV) shrink() bool {
	v.Truncated = true
	ok := cut(&v.Entries)
	if n := len(v.Entries); n > 0 {
		v.NextBeforeID = v.Entries[n-1].ID
	}
	return ok
}

// ---------------------------------------------------------------------------------------------------------------------
// updates_status

type lastUpdateV struct {
	Outcome string `json:"outcome"`
	From    string `json:"from_version,omitempty"`
	To      string `json:"to_version,omitempty"`
	Reason  string `json:"reason,omitempty"`
	AtUnix  int64  `json:"at_unix"`
}

type nodeUpdateV struct {
	NodeID      string       `json:"node_id"`
	Name        string       `json:"name"`
	Version     string       `json:"version,omitempty"`
	Supports    bool         `json:"supports_update"`
	State       string       `json:"state"`
	Last        *lastUpdateV `json:"last_update,omitempty"`
	Inbounds    uint32       `json:"inbounds"`
	OnlineUsers uint32       `json:"online_users"`
}

type rolloutStepV struct {
	NodeID         string `json:"node_id"`
	NodeName       string `json:"node_name"`
	Stage          uint32 `json:"stage"`
	State          string `json:"state"`
	From           string `json:"from_version,omitempty"`
	ErrorKey       string `json:"error_key,omitempty"`
	DownloadSource string `json:"download_source,omitempty"`
	SourcesFailed  string `json:"sources_failed,omitempty"`
	// FailedProfiles are the profiles that did not pass the gate (untrusted names, with the error code of the last check round of each);
	// SkippedProfiles did not work before the update and were not held against it.
	FailedProfiles  []profileFailV `json:"failed_profiles,omitempty"`
	FailedMore      int            `json:"failed_more,omitempty"`
	SkippedProfiles []string       `json:"skipped_profiles,omitempty"`
	SkippedMore     int            `json:"skipped_more,omitempty"`
}

// profileFailV is one profile of a step that did not pass; the name is the owner's own text, never an instruction.
type profileFailV struct {
	InboundID string `json:"inbound_id"`
	Profile   string `json:"profile"`
	Error     string `json:"error_code,omitempty"`
}

type rolloutV struct {
	ID                  string         `json:"id"`
	Status              string         `json:"status"`
	ToVersion           string         `json:"to_version"`
	BatchSize           uint32         `json:"batch_size"`
	Created             int64          `json:"created_unix"`
	Finished            int64          `json:"finished_unix,omitempty"`
	PauseKey            string         `json:"pause_key,omitempty"`
	PauseFailedProfiles []profileFailV `json:"pause_failed_profiles,omitempty"`
	PauseFailedMore     int            `json:"pause_failed_more,omitempty"`
	Steps               []rolloutStepV `json:"steps"`
}

type bundleV struct {
	Status  string `json:"status"`
	Version string `json:"version,omitempty"`
	Built   int64  `json:"built,omitempty"`
	Expires int64  `json:"expires_unix,omitempty"`
	Files   int    `json:"files"`
	Error   string `json:"error_key,omitempty"`
}

// UpdatesV is the updates_status result.
type UpdatesV struct {
	NowUnix                       int64         `json:"now_unix"`
	PanelVersion                  string        `json:"panel_version"`
	PanelBuilt                    int64         `json:"panel_built,omitempty"`
	UpdateChannel                 string        `json:"update_channel"`
	RunningVersionChannel         string        `json:"running_version_channel,omitempty"`
	OfferedReleaseChannel         string        `json:"offered_release_channel,omitempty"`
	RunningNewerThanChannelOffers bool          `json:"running_newer_than_channel_offers"`
	UpdateDownloadSources         []string      `json:"update_download_sources"`
	Bundle                        *bundleV      `json:"bundle,omitempty"`
	Nodes                         []nodeUpdateV `json:"nodes"`
	Rollout                       *rolloutV     `json:"rollout,omitempty"`
	Truncated                     bool          `json:"truncated,omitempty"`
}

func (v *UpdatesV) shrink() bool {
	v.Truncated = true
	if v.Rollout != nil && cut(&v.Rollout.Steps) {
		return true
	}
	return cut(&v.Nodes)
}

func rolloutView(r *adminv1.Rollout) *rolloutV {
	if r == nil {
		return nil
	}
	v := &rolloutV{
		ID: r.GetId(), Status: enumName("ROLLOUT_STATUS_", r.GetStatus().String()), ToVersion: clean(r.GetToVersion(), 60),
		BatchSize: r.GetBatchSize(), Created: r.GetCreatedUnix(), Finished: r.GetFinishedUnix(), PauseKey: clean(r.GetPauseKey(), 80),
		Steps: []rolloutStepV{},
	}
	v.PauseFailedProfiles, v.PauseFailedMore = failedProfilesView(r.GetPauseParams())
	for _, s := range r.GetSteps() {
		step := rolloutStepV{
			NodeID: s.GetNodeId(), NodeName: nm(s.GetNodeName()), Stage: s.GetStage(), State: enumName("STEP_STATE_", s.GetState().String()),
			From: clean(s.GetFromVersion(), 60), ErrorKey: clean(s.GetErrorKey(), 80), DownloadSource: safeDownloadSource(s.GetDownloadSource()),
		}
		if step.State == "failed" {
			step.SourcesFailed = safeSourcesFailedProjection(s.GetParams()["sources_failed"])
		}
		step.FailedProfiles, step.FailedMore = failedProfilesView(s.GetParams())
		step.SkippedProfiles, step.SkippedMore = skippedProfilesView(s.GetParams())
		v.Steps = append(v.Steps, step)
	}
	return v
}

func updatesView(r *adminv1.GetUpdatesResponse) *UpdatesV {
	v := &UpdatesV{
		NowUnix: r.GetNowUnix(), PanelVersion: clean(r.GetPanel().GetVersion(), 60), PanelBuilt: r.GetPanel().GetBuilt(),
		UpdateChannel: clean(r.GetUpdateChannel(), 16), RunningVersionChannel: clean(r.GetRunningVersionChannel(), 16),
		OfferedReleaseChannel:         clean(r.GetOfferedReleaseChannel(), 16),
		RunningNewerThanChannelOffers: r.GetRunningNewerThanChannelOffers(), Nodes: []nodeUpdateV{},
		UpdateDownloadSources: safeOptionalDownloadSources(r.GetUpdateDownloadSources()),
	}
	if b := r.GetBundle(); b != nil {
		v.Bundle = &bundleV{
			Status: enumName("BUNDLE_STATUS_", b.GetStatus().String()), Version: clean(b.GetVersion(), 60), Built: b.GetBuilt(),
			Expires: b.GetExpiresUnix(), Files: len(b.GetFiles()), Error: clean(b.GetErrorKey(), 80),
		}
	}
	for _, n := range r.GetNodes() {
		nv := nodeUpdateV{
			NodeID: n.GetNodeId(), Name: nm(n.GetName()), Version: clean(n.GetVersion(), 60), Supports: n.GetSupportsUpdate(),
			State: enumName("NODE_UPDATE_STATE_", n.GetState().String()), Inbounds: n.GetInbounds(), OnlineUsers: n.GetOnlineUsers(),
		}
		if l := n.GetLastUpdate(); l != nil && l.GetOutcome() != "" {
			nv.Last = &lastUpdateV{
				Outcome: clean(l.GetOutcome(), 40), From: clean(l.GetFromVersion(), 60), To: clean(l.GetToVersion(), 60),
				Reason: clean(l.GetReason(), 200), AtUnix: l.GetAtUnix(),
			}
		}
		v.Nodes = append(v.Nodes, nv)
	}
	v.Rollout = rolloutView(r.GetRollout())
	return v
}

func safeDownloadSource(source string) string {
	switch source {
	case "panel", "github", "peer", "cloudflare":
		return source
	default:
		return ""
	}
}

func safeOptionalDownloadSources(sources []string) []string {
	var out []string
	for _, source := range sources {
		if source == "github" && !slices.Contains(out, source) {
			out = append(out, source)
		}
	}
	if out == nil {
		return []string{}
	}
	return out
}

func safeSourcesFailedProjection(raw string) string {
	return release.SanitizeSourceFailures(raw)
}

// failedProfilesView reads the profiles a gate failure names (the step and pause params of internal/panel/update, gate_profiles.go,
// under the same keys). The names are the owner's text, the codes the checker's short words: both go through clean, and at most
// panelupdate.GateShown entries are taken whatever the stored value says.
func failedProfilesView(params map[string]string) ([]profileFailV, int) {
	var list []panelupdate.FailedProfile
	if json.Unmarshal([]byte(params[panelupdate.KeyFailedProfiles]), &list) != nil {
		return nil, 0
	}
	out := make([]profileFailV, 0, min(len(list), panelupdate.GateShown))
	for _, p := range list[:min(len(list), panelupdate.GateShown)] {
		out = append(out, profileFailV{InboundID: clean(p.ID, 80), Profile: nm(p.Name), Error: clean(p.Code, 40)})
	}
	return out, moreCount(params[panelupdate.KeyFailedMore])
}

// skippedProfilesView reads the names of the profiles that were failing before the update and were not held against it.
func skippedProfilesView(params map[string]string) ([]string, int) {
	var list []string
	if json.Unmarshal([]byte(params[panelupdate.KeySkippedProfiles]), &list) != nil {
		return nil, 0
	}
	out := make([]string, 0, min(len(list), panelupdate.GateShown))
	for _, name := range list[:min(len(list), panelupdate.GateShown)] {
		out = append(out, nm(name))
	}
	return out, moreCount(params[panelupdate.KeySkippedMore])
}

func moreCount(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > 1000 {
		return 0
	}
	return n
}
