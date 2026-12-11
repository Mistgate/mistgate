package store

import (
	"fmt"
	"slices"
)

// KeyDownSettings holds the policy for deciding when a silent device needs a notice.
type KeyDownSettings struct {
	QuietMin, UsualHours, CooldownMin, CauseBeforeMin, CauseAfterMin, QuietMaxHours int
	RequireCause, DeviceName                                                        bool
}

func keyDownSettings(v UserNoticeKindSettings) KeyDownSettings {
	return KeyDownSettings{
		QuietMin: v.QuietMin, UsualHours: v.UsualHours, CooldownMin: v.CooldownMin,
		CauseBeforeMin: v.CauseBeforeMin, CauseAfterMin: v.CauseAfterMin,
		QuietMaxHours: v.QuietMaxHours, RequireCause: v.RequireCause, DeviceName: v.DeviceName,
	}
}

// KeyDownCause describes an incident on a node and its most recent observation.
type KeyDownCause struct {
	Node, Kind, Verdict  string
	OpenedAt, NodeSeenAt int64
}

// KeyDownDevice contains the device and user facts needed for a notice decision.
type KeyDownDevice struct {
	ID, User, Name      string
	LastSeenAt          int64
	ServedHours         int
	HomeNodes           []string
	ProfileNodes        []string
	ReachableSince      int64
	LastNoticeAt        int64
	UserHasOpenIncident bool
	UserHasWorkingNode  bool
}

// KeyDownNotice describes a notice to produce for a silent device.
type KeyDownNotice struct {
	Device, User, Dedupe string
	Since                int64
	Nodes                []string
	Alt                  bool
	Name                 string
}

func keyDownCauseKind(c KeyDownCause) bool {
	switch c.Kind {
	case "node_down", "no_traffic", "silent_port":
		return true
	case "country_blocked":
		return c.Verdict != "tcp_blocked"
	default:
		return false
	}
}

// DecideKeyDown returns notices for eligible devices in their input order.
func DecideKeyDown(now int64, s KeyDownSettings, causes map[string][]KeyDownCause, devs []KeyDownDevice) []KeyDownNotice {
	var notices []KeyDownNotice
	for _, d := range devs {
		if d.ServedHours < s.UsualHours || d.LastSeenAt < now-int64(s.QuietMaxHours)*3600 ||
			d.LastSeenAt > now-int64(s.QuietMin)*60 || d.ReachableSince == 0 || d.LastSeenAt < d.ReachableSince ||
			(d.LastNoticeAt > 0 && d.LastNoticeAt > now-int64(s.CooldownMin)*60) ||
			d.UserHasOpenIncident || !d.UserHasWorkingNode || len(d.HomeNodes) == 0 {
			continue
		}
		if s.RequireCause {
			covered := true
			for _, node := range d.HomeNodes {
				found := false
				for _, c := range causes[node] {
					if keyDownCauseKind(c) && (c.Kind == "node_down" || c.NodeSeenAt >= now-300) &&
						d.LastSeenAt >= c.OpenedAt-int64(s.CauseBeforeMin)*60 &&
						d.LastSeenAt <= c.OpenedAt+int64(s.CauseAfterMin)*60 {
						found = true
						break
					}
				}
				if !found {
					covered = false
					break
				}
			}
			if !covered {
				continue
			}
		}
		n := KeyDownNotice{Device: d.ID, User: d.User, Dedupe: fmt.Sprintf("incident_key_down:%s:%d", d.ID, d.LastSeenAt), Since: d.LastSeenAt, Nodes: slices.Clone(d.HomeNodes)}
		if s.DeviceName {
			n.Name = d.Name
		}
		for _, node := range d.ProfileNodes {
			if slices.Contains(d.HomeNodes, node) {
				continue
			}
			blocked := false
			for _, c := range causes[node] {
				if keyDownCauseKind(c) {
					blocked = true
					break
				}
			}
			if !blocked {
				n.Alt = true
				break
			}
		}
		notices = append(notices, n)
	}
	return notices
}
