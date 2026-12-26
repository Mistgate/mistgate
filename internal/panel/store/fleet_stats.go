package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"math/bits"
	"sort"
	"time"
)

// maxDelta clamps a single reported counter so a broken or hostile node cannot overflow SQLite integers
// (1 PiB per 10 s interval is beyond any real link).
const maxDelta = 1 << 50

// FleetTraffic is one TrafficDelta of a StatsBatch.
type FleetTraffic struct {
	CredID, InboundID string
	Up, Down          uint64
}

// FleetSessionRef is one open session of a StatsBatch (used for the hourly peaks and device touches).
type FleetSessionRef struct {
	CredID, InboundID string
	ConnectedAt       time.Time
}

// FleetInboundCert is a certificate reported for one inbound in a StatsBatch.
type FleetInboundCert struct {
	InboundID, Pin string
	NotAfter       time.Time
}

// FleetInboundKey is the public key of the node's static key reported for one DNS tunnel inbound in a StatsBatch.
type FleetInboundKey struct{ InboundID, Key string }

// FleetRunning is one inbound a StatsBatch reports as running, and since when.
type FleetRunning struct {
	InboundID string
	StartedAt time.Time
}

// FleetStatsIn is one reliable StatsBatch to commit.
type FleetStatsIn struct {
	NodeID, Instance string
	Session          uint64
	Seq              uint64
	Now              time.Time
	HourStart        int64     // bucket hour (multiple of 3600), already clamped by the caller
	UsedAt           time.Time // when the batch was made, clamped by the caller: the use of its devices. Zero or ahead of Now is Now
	Traffic          []FleetTraffic
	Links            []FleetLink // connection counters (agent.proto LinkCounters), stored in the same hour bucket
	Networks         []FleetNetwork
	PersonNetworks   []FleetPersonNetwork
	NetworksDBSHA256 string // digest the agent has loaded, from StatsBatch.networks_db_sha256
	Journal          []FleetJournal
	JournalSecrets   []string // this panel's secret names and path prefixes, removed before the journal is stored
	Sessions         []FleetSessionRef
	Certs            []FleetInboundCert
	Keys             []FleetInboundKey
	Running          []FleetRunning // the caller leaves out a start too far ahead of its clock
	// Host is the batch's HostMetrics (nil = the agent sent none): folded into node_host_hour in the same batch.
	Host *HostSample
	// Resolver is the batch's resolver counters (nil = it has none): folded into node_resolver_hour in the same batch.
	Resolver *ResolverCounts
	// Live builds the session projection inside each guarded attempt. It must not mutate captured state.
	Live func(refs map[string]FleetCredRef) FleetLive
	// SessionsCut: the caller did not take all the connections and traffic of the batch, so a device that is not in it may still be connected.
	SessionsCut bool
	// Span is the interval the node was credited for this batch; with it a credential's speed limit caps its delta
	// (speedCeiling). 0 = no cap, for callers that do not know it.
	Span time.Duration
}

// shownProtocol is protocols.ShownAs in SQL: the protocol, or "wg" where the settings of its profile are plain WireGuard.
func shownProtocol(protocol, settings string) string {
	return `CASE WHEN ` + protocol + ` = 'awg' AND json_extract(` + settings + `, '$.version') = 'wg' THEN 'wg' ELSE ` + protocol + ` END`
}

// FleetCredRef is what a credential id resolves to (credentials are soft-deleted, so revoked ones resolve).
type FleetCredRef struct {
	UserID, DeviceID string
	// Protocol is the plugin id, as the inbounds and the credentials have it. Shown is the name the traffic and the people online
	// are counted and shown under: the same, but "wg" for a key of a plain WireGuard profile (whose plugin is "awg").
	Protocol, Shown string
	// OnNode: the credential's user belongs on this node by group, profile and node selection, or had traffic accepted
	// from it in the last nodeUserWindow. A disabled user, a revoked device or a switched-off inbound still count, so the
	// last batch a node sends after such a change is still booked. Zero when a ref is built without a lookup (tests).
	OnNode bool
	// MayUse: by group, profile and node selection the user may use a server of this protocol on the node, whether or not
	// the node has one now. It books the tail of a deleted server from people no traffic was accepted from yet.
	MayUse bool
	// RateBps is the strictest speed limit of the credential (its device's or its person's), 0 = unlimited.
	RateBps uint64
	// Idle: the device filled no place when the batch came, and the limit is on.
	Idle bool
}

// nodeUserWindow is how long a user stays "on a node" after the last traffic the panel accepted from it there. It covers
// the longest outbox a node replays (about six hours) with a wide margin, so a person moved off a node still has the
// tail of their traffic booked.
const nodeUserWindow = 48 * time.Hour

// speedCeilingFactor and speedCeilingSlack give a credential's speed limit room: the node's shaper allows bursts and the
// agent's interval floats, so the cap is factor x limit x interval plus slack, and a delta above it is counted at the cap.
const (
	speedCeilingFactor = 2
	speedCeilingSlack  = 16 << 20
)

// speedCeiling is the most bytes (up and down together) a credential with this speed limit may be credited in span.
// 0 = no cap.
func speedCeiling(rateBps uint64, span time.Duration) uint64 {
	if rateBps == 0 || span <= 0 {
		return 0
	}
	ceiling := float64(rateBps)/8*span.Seconds()*speedCeilingFactor + speedCeilingSlack
	if ceiling >= 1<<62 {
		return 0 // beyond anything a node can carry: the node's own guard is the cap
	}
	return uint64(ceiling)
}

// strictestLimit is the smaller non-zero of the person's and the device's speed limit, 0 when neither is set.
func strictestLimit(person, device uint64) uint64 {
	if person == 0 || (device != 0 && device < person) {
		return device
	}
	return person
}

// capDelta lowers up and down together so that their sum is at most ceiling, keeping their proportion.
func capDelta(up, down, ceiling uint64) (uint64, uint64, bool) {
	if ceiling == 0 || satAdd(up, down) <= ceiling {
		return up, down, false
	}
	total := satAdd(up, down)
	hi, lo := bits.Mul64(up, ceiling)
	if hi >= total { // cannot happen while up <= total, kept so Div64 never panics
		return ceiling, 0, true
	}
	newUp, _ := bits.Div64(hi, lo, total)
	return newUp, ceiling - newUp, true
}

// FleetStatsOut is the outcome of IngestStats.
type FleetStatsOut struct {
	Duplicate  bool                    // seq already committed: nothing was written
	Refs       map[string]FleetCredRef // every credential of the batch that resolved
	InboundIDs []string                // live inbounds currently assigned to this node
	Healed     []string                // inbounds stored as failed that started again since: active now
	Skipped    int                     // deltas and link rows dropped: unknown credential, or inbound not on this node
	OffNode    int                     // deltas dropped: the credential resolves but its user does not belong on this node
	Clamped    int                     // deltas counted at their credential's speed-limit ceiling instead of the reported size
	Probe      int                     // deltas and link rows of the health probe system credential, ignored on purpose (not an anomaly)
	Users      []string                // users whose used_bytes grew (for the access module's status recompute)
	Returned   bool                    // an idle device is in use again and takes a place, so others may have to be parked (never in the mode that only counts)
}

type fleetStatsSums struct{ up, down uint64 }

type fleetStatsBucketWrite struct {
	UserID    string `json:"user_id"`
	NodeID    string `json:"node_id"`
	Protocol  string `json:"protocol"`
	HourStart int64  `json:"hour_start"`
	BytesUp   int64  `json:"bytes_up"`
	BytesDown int64  `json:"bytes_down"`
}

type fleetStatsHourWrite struct {
	NodeID      string `json:"node_id"`
	Protocol    string `json:"protocol"`
	HourStart   int64  `json:"hour_start"`
	BytesUp     int64  `json:"bytes_up"`
	BytesDown   int64  `json:"bytes_down"`
	PeakUsers   int    `json:"peak_users"`
	PeakDevices int    `json:"peak_devices"`
}

type fleetStatsUserWrite struct {
	UserID string `json:"user_id"`
	Bytes  int64  `json:"bytes"`
}

type fleetStatsInboundWrite struct {
	InboundID string `json:"inbound_id"`
	BytesUp   int64  `json:"bytes_up"`
	BytesDown int64  `json:"bytes_down"`
}

type fleetStatsDeviceWrite struct {
	DeviceID string `json:"device_id"`
	Bytes    int64  `json:"bytes"`
	// UsedAt moves last_connected_at in the row this write changes anyway; 0 (nothing came from the device) leaves it alone.
	UsedAt int64 `json:"used_at,omitempty"`
}

type fleetInboundHealWrite struct {
	InboundID string `json:"inbound_id"`
	StartedAt int64  `json:"started_at"`
}

type fleetInboundCertWrite struct {
	InboundID string `json:"inbound_id"`
	Pin       string `json:"pin"`
	NotAfter  int64  `json:"not_after"`
}

type fleetDeviceTouchWrite struct {
	DeviceID   string `json:"device_id"`
	LastSeenAt int64  `json:"last_seen_at"`
	NotAfter   int64  `json:"not_after"`
	// ConnectedAt is when a node saw an open session of the device (any protocol); 0 leaves last_connected_at alone. It is written
	// once per deviceUseEvery, for a session stays open for days and every batch lists it. LastSeenAt moves only where NotAfter is
	// newer than the stored one, so a touch with a zero NotAfter is for last_connected_at only.
	ConnectedAt int64 `json:"connected_at,omitempty"`
	// OSVersion and Client are what a subscription fetch reports about its device; a node's touch leaves them out.
	OSVersion string `json:"os_version,omitempty"`
	Client    string `json:"client,omitempty"`
	SubFormat string `json:"sub_format,omitempty"` // the same, and a change of it is written even while NotAfter is older than the stored time
}

// IngestStats commits one StatsBatch in one read batch and one guarded write batch together with node.last_seq
// (agent.proto "RELIABLE MESSAGES"): traffic buckets and hourly peaks, user usage, inbound certificates, device touches, and
// the connection counters.
// seq == 0 (not a reliable message) skips the dedup and the counter update.
//
// An inbound stored as failed that the batch reports as started after the row was written is active again: only an ApplyResult
// writes the state, and a node starts an inbound again without one. One that refused a change and runs as before was started
// earlier, and stays failed.
func (s *Store) IngestStats(ctx context.Context, in FleetStatsIn) (FleetStatsOut, error) {
	type bucketKey struct{ user, protocol string }
	var out FleetStatsOut
	_, err := s.retryGuarded(ctx, func() ([]Stmt, error) {
		out = FleetStatsOut{Refs: map[string]FleetCredRef{}}
		var instance string
		var last uint64
		onNode := map[string]string{} // inbound id -> its protocol
		liveInboundIDs := map[string]struct{}{}
		creds := map[string]FleetCredRef{}
		probes := map[string]bool{}
		failedAt := map[string]int64{} // enabled inbounds stored as failed -> when the row was written

		credIDs := make([]string, 0, len(in.Traffic)+len(in.Sessions))
		seenCreds := map[string]bool{}
		for _, d := range in.Traffic {
			if !seenCreds[d.CredID] {
				seenCreds[d.CredID] = true
				credIDs = append(credIDs, d.CredID)
			}
		}
		for _, se := range in.Sessions {
			if !seenCreds[se.CredID] {
				seenCreds[se.CredID] = true
				credIDs = append(credIDs, se.CredID)
			}
		}
		for _, l := range in.Links {
			if l.CredID != "" && !seenCreds[l.CredID] {
				seenCreds[l.CredID] = true
				credIDs = append(credIDs, l.CredID)
			}
		}
		for _, network := range in.PersonNetworks {
			if network.CredID != "" && !seenCreds[network.CredID] {
				seenCreds[network.CredID] = true
				credIDs = append(credIDs, network.CredID)
			}
		}

		idleSQL, _ := deviceIdleSQL("d", "?4")
		r := reads{}
		r.add(func(rows [][]any) error {
			if len(rows) != 1 {
				return ErrNotFound
			}
			return batchRow(rows[0]).Scan(&instance, &last)
		}, `SELECT agent_instance_id, last_seq FROM node WHERE id = ?`, in.NodeID)
		r.add(func(rows [][]any) error {
			for _, row := range rows {
				var id, protocol, state string
				var live, enabled int
				var updatedAt int64
				if err := batchRow(row).Scan(&id, &protocol, &live, &enabled, &state, &updatedAt); err != nil {
					return err
				}
				onNode[id] = protocol
				if enabled != 0 && state == "failed" {
					failedAt[id] = updatedAt
				}
				if live != 0 {
					liveInboundIDs[id] = struct{}{}
				}
			}
			return nil
		}, `SELECT i.id, p.protocol, 1 AS is_live, i.enabled, i.state, i.updated_at FROM inbound i JOIN profile p ON p.id = i.profile_id
			WHERE i.node_id = ?
			UNION ALL
			SELECT t.inbound_id, t.protocol, 0 AS is_live, 0 AS enabled, '' AS state, 0 AS updated_at FROM node_inbound_stats_tombstone t
			WHERE t.node_id = ? AND NOT EXISTS (SELECT 1 FROM inbound i WHERE i.id = t.inbound_id AND i.node_id = t.node_id)`, in.NodeID, in.NodeID)
		r.add(func(rows [][]any) error {
			for _, row := range rows {
				var id string
				var ref FleetCredRef
				var personBps, deviceBps int64
				if err := batchRow(row).Scan(&id, &ref.UserID, &ref.DeviceID, &ref.Protocol, &ref.Shown, &personBps, &deviceBps, &ref.OnNode, &ref.MayUse, &ref.Idle); err != nil {
					return err
				}
				ref.RateBps = strictestLimit(uint64(max(personBps, 0)), uint64(max(deviceBps, 0)))
				creds[id] = ref
			}
			return nil
		}, `SELECT c.id, c.user_id, c.device_id, c.protocol, `+shownProtocol("c.protocol", "(SELECT p.settings_json FROM profile p WHERE p.id = c.profile_id)")+`,
				u.speed_limit_bps, u.device_speed_limit_bps,
				(EXISTS (SELECT 1 FROM inbound i
					JOIN profile p ON p.id = i.profile_id AND p.protocol = c.protocol AND (c.profile_id IS NULL OR c.profile_id = i.profile_id)
					JOIN user_group_profile gp ON gp.profile_id = p.id AND `+accUserInGroup+`
					WHERE i.node_id = ?1 AND (u.all_nodes = 1 OR EXISTS (SELECT 1 FROM user_node un WHERE un.user_id = u.id AND un.node_id = ?1)))
				OR EXISTS (SELECT 1 FROM traffic_bucket t WHERE t.user_id = c.user_id AND t.node_id = ?1 AND t.protocol IN (c.protocol, iif(c.protocol = 'awg', 'wg', c.protocol)) AND t.hour_start >= ?2)) AS on_node,
				((u.all_nodes = 1 OR EXISTS (SELECT 1 FROM user_node un WHERE un.user_id = u.id AND un.node_id = ?1))
				AND EXISTS (SELECT 1 FROM profile p
					JOIN user_group_profile gp ON gp.profile_id = p.id AND `+accUserInGroup+`
					WHERE p.protocol = c.protocol AND (c.profile_id IS NULL OR c.profile_id = p.id))) AS may_use,
				(`+accLimitOnSQL+` AND `+idleSQL+`) AS idle
			FROM device_credential c JOIN user u ON u.id = c.user_id JOIN device d ON d.id = c.device_id
			WHERE c.id IN (SELECT value FROM json_each(?3))`, in.NodeID, unix(in.Now)-int64(nodeUserWindow/time.Second), jsonStrings(credIDs), unix(in.Now))
		r.add(func(rows [][]any) error {
			for _, row := range rows {
				var id string
				if err := batchRow(row).Scan(&id); err != nil {
					return err
				}
				probes[id] = true
			}
			return nil
		}, `SELECT cred_id FROM health_probe_cred WHERE cred_id IN (SELECT value FROM json_each(?))`, jsonStrings(credIDs))
		if err := r.run(ctx, s); err != nil {
			return nil, err
		}
		out.InboundIDs = make([]string, 0, len(liveInboundIDs))
		for id := range liveInboundIDs {
			out.InboundIDs = append(out.InboundIDs, id)
		}
		sort.Strings(out.InboundIDs)
		// An agent may only attach a journal record to one of this node's inbounds. Keep the record, but remove a
		// foreign or stale inbound id so it cannot be used to attribute a message to another node.
		if len(in.Journal) > 0 {
			journal := append([]FleetJournal(nil), in.Journal...)
			for i := range journal {
				if _, ok := onNode[journal[i].InboundID]; journal[i].InboundID != "" && !ok {
					journal[i].InboundID = ""
				}
			}
			in.Journal = journal
		}
		lastForInstance := last
		if instance != in.Instance {
			lastForInstance = 0 // another agent instance took over: its seq space starts fresh
		}
		if in.Seq != 0 && in.Seq <= lastForInstance {
			out.Duplicate = true
			return nil, nil
		}
		out.Refs = creds
		var heals []fleetInboundHealWrite
		for _, run := range in.Running {
			if at, ok := failedAt[run.InboundID]; ok && run.StartedAt.Unix() > at {
				heals = append(heals, fleetInboundHealWrite{InboundID: run.InboundID, StartedAt: run.StartedAt.Unix()})
				out.Healed = append(out.Healed, run.InboundID)
				delete(failedAt, run.InboundID)
			}
		}
		live := FleetLive{}
		if in.Live != nil {
			live = in.Live(creds)
		}

		perBucket := map[bucketKey]*fleetStatsSums{}
		perProto := map[string]*fleetStatsSums{}
		perUser := map[string]uint64{}
		perDevice := map[string]uint64{}
		usedAt := in.UsedAt
		if usedAt.IsZero() || usedAt.After(in.Now) {
			usedAt = in.Now
		}
		sent := map[string]bool{} // devices that sent something in this batch

		perInbound := map[string]*fleetStatsSums{} // live inbounds only: a deleted one has no counter to grow
		for _, d := range in.Traffic {
			ref, ok := creds[d.CredID]
			if !ok && probes[d.CredID] {
				out.Probe++
				continue
			}
			if !ok || onNode[d.InboundID] != ref.Protocol { // also: the credential must be of the inbound's protocol
				out.Skipped++
				continue
			}
			// A node books traffic of its own users only. That holds for an inbound deleted since too; with it gone, "own" is who
			// had traffic here lately or may still use such a server on the node.
			if _, live := liveInboundIDs[d.InboundID]; !ref.OnNode && (live || !ref.MayUse) {
				out.OffNode++
				continue
			}
			up, down := min(d.Up, maxDelta), min(d.Down, maxDelta)
			var clamped bool
			if up, down, clamped = capDelta(up, down, speedCeiling(ref.RateBps, in.Span)); clamped {
				out.Clamped++
			}
			if _, live := liveInboundIDs[d.InboundID]; live {
				if perInbound[d.InboundID] == nil {
					perInbound[d.InboundID] = &fleetStatsSums{}
				}
				perInbound[d.InboundID].up = satAdd(perInbound[d.InboundID].up, up)
				perInbound[d.InboundID].down = satAdd(perInbound[d.InboundID].down, down)
			}
			k := bucketKey{ref.UserID, ref.Shown}
			if perBucket[k] == nil {
				perBucket[k] = &fleetStatsSums{}
			}
			perBucket[k].up = satAdd(perBucket[k].up, up)
			perBucket[k].down = satAdd(perBucket[k].down, down)
			if perProto[ref.Shown] == nil {
				perProto[ref.Shown] = &fleetStatsSums{}
			}
			perProto[ref.Shown].up = satAdd(perProto[ref.Shown].up, up)
			perProto[ref.Shown].down = satAdd(perProto[ref.Shown].down, down)
			perUser[ref.UserID] = satAdd(perUser[ref.UserID], satAdd(up, down))
			if ref.DeviceID != "" {
				// Only what comes from the device is its use: the node may keep sending to a phone that is gone.
				sent[ref.DeviceID] = sent[ref.DeviceID] || d.Up > 0
				out.Returned = out.Returned || ref.Idle && d.Up > 0
				perDevice[ref.DeviceID] = satAdd(perDevice[ref.DeviceID], satAdd(up, down))
			}
		}

		// Connection counters: the same filter as the traffic (the key resolves and is of the inbound's protocol), and a row of the
		// inbound itself (cred "") only for an inbound of this node. A probe key's row is not stored: its connects and rejects (one
		// per handshake that reached authentication) go to the inbound row as probe_handshakes, which the reads take off the
		// inbound's hellos and handshakes (migration 00077), and the packets the node sent to the check and lost go there as
		// probe_pkts_sent and probe_pkts_lost (00081).
		linkRows := make([]linkRow, 0, len(in.Links))
		for _, l := range in.Links {
			if l.zero() {
				continue
			}
			user := ""
			if l.CredID == "" {
				if _, ok := onNode[l.InboundID]; !ok {
					out.Skipped++
					continue
				}
			} else {
				ref, ok := creds[l.CredID]
				if !ok && probes[l.CredID] {
					out.Probe++
					if _, on := onNode[l.InboundID]; on && (l.Connects|l.Rejects != 0 || l.PktsSent|l.PktsLost != 0) {
						r := linkRow{inbound: l.InboundID}
						r.n[lcProbeHandshakes] = min(uint64(l.Connects)+uint64(l.Rejects), maxLinkCount)
						r.n[lcProbePktsSent], r.n[lcProbePktsLost] = min(l.PktsSent, maxLinkSum), min(l.PktsLost, maxLinkSum)
						linkRows = append(linkRows, r)
					}
					continue
				}
				if !ok || onNode[l.InboundID] != ref.Protocol {
					out.Skipped++
					continue
				}
				user = ref.UserID
			}
			linkRows = append(linkRows, l.row(user))
		}

		networkRows := make([]FleetNetwork, 0, len(in.Networks))
		for _, network := range in.Networks {
			if _, ok := onNode[network.InboundID]; !ok {
				out.Skipped++
				continue
			}
			network.Attempts = min(network.Attempts, uint32(maxLinkCount))
			network.Unfinished = min(network.Unfinished, uint32(maxLinkCount))
			network.Connects = min(network.Connects, uint32(maxLinkCount))
			network.Broken = min(network.Broken, uint32(maxLinkCount))
			network.People = min(network.People, uint32(maxLinkCount))
			if network.Attempts|network.Unfinished|network.Connects|network.Broken|network.People == 0 {
				continue
			}
			networkRows = append(networkRows, network)
		}
		personRows := make([]userNetworkWrite, 0, len(in.PersonNetworks))
		for _, network := range in.PersonNetworks {
			if probes[network.CredID] {
				out.Probe++
				continue
			}
			ref, ok := creds[network.CredID]
			if !ok || ref.UserID == "" || onNode[network.InboundID] != ref.Protocol {
				out.Skipped++
				continue
			}
			if network.Connects == 0 {
				continue
			}
			personRows = append(personRows, userNetworkWrite{UserID: ref.UserID, ASN: network.ASN,
				Connects: int64(min(network.Connects, uint32(maxLinkCount))), LastHour: in.HourStart})
		}

		// Peaks: distinct users / devices per protocol in this snapshot.
		users := map[string]map[string]bool{}
		devs := map[string]map[string]bool{}
		for _, se := range in.Sessions {
			ref, ok := creds[se.CredID]
			if !ok || onNode[se.InboundID] != ref.Protocol {
				continue
			}
			if users[ref.Shown] == nil {
				users[ref.Shown], devs[ref.Shown] = map[string]bool{}, map[string]bool{}
			}
			users[ref.Shown][ref.UserID] = true
			devs[ref.Shown][ref.DeviceID] = true
		}

		bucketWrites := make([]fleetStatsBucketWrite, 0, len(perBucket))
		for k, v := range perBucket {
			bucketWrites = append(bucketWrites, fleetStatsBucketWrite{UserID: k.user, NodeID: in.NodeID, Protocol: k.protocol,
				HourStart: in.HourStart, BytesUp: i64(v.up), BytesDown: i64(v.down)})
		}
		sort.Slice(bucketWrites, func(i, j int) bool {
			if bucketWrites[i].UserID != bucketWrites[j].UserID {
				return bucketWrites[i].UserID < bucketWrites[j].UserID
			}
			return bucketWrites[i].Protocol < bucketWrites[j].Protocol
		})
		protos := map[string]bool{}
		for p := range perProto {
			protos[p] = true
		}
		for p := range users {
			protos[p] = true
		}
		protocolIDs := make([]string, 0, len(protos))
		for p := range protos {
			protocolIDs = append(protocolIDs, p)
		}
		sort.Strings(protocolIDs)
		hourWrites := make([]fleetStatsHourWrite, 0, len(protocolIDs))
		for _, p := range protocolIDs {
			var up, down uint64
			if v := perProto[p]; v != nil {
				up, down = v.up, v.down
			}
			hourWrites = append(hourWrites, fleetStatsHourWrite{NodeID: in.NodeID, Protocol: p, HourStart: in.HourStart,
				BytesUp: i64(up), BytesDown: i64(down), PeakUsers: len(users[p]), PeakDevices: len(devs[p])})
		}
		userIDs := make([]string, 0, len(perUser))
		for uid := range perUser {
			userIDs = append(userIDs, uid)
		}
		sort.Strings(userIDs)
		userWrites := make([]fleetStatsUserWrite, 0, len(userIDs))
		for _, uid := range userIDs {
			userWrites = append(userWrites, fleetStatsUserWrite{UserID: uid, Bytes: i64(perUser[uid])})
			out.Users = append(out.Users, uid)
		}
		deviceIDs := make([]string, 0, len(perDevice))
		for id := range perDevice {
			deviceIDs = append(deviceIDs, id)
		}
		sort.Strings(deviceIDs)
		deviceWrites := make([]fleetStatsDeviceWrite, 0, len(deviceIDs))
		for _, id := range deviceIDs {
			write := fleetStatsDeviceWrite{DeviceID: id, Bytes: i64(perDevice[id])}
			if sent[id] {
				write.UsedAt = unix(usedAt)
			}
			deviceWrites = append(deviceWrites, write)
		}
		inboundIDs := make([]string, 0, len(perInbound))
		for id := range perInbound {
			inboundIDs = append(inboundIDs, id)
		}
		sort.Strings(inboundIDs)
		inboundWrites := make([]fleetStatsInboundWrite, 0, len(inboundIDs))
		for _, id := range inboundIDs {
			inboundWrites = append(inboundWrites, fleetStatsInboundWrite{InboundID: id, BytesUp: i64(perInbound[id].up), BytesDown: i64(perInbound[id].down)})
		}
		certByInbound := make(map[string]FleetInboundCert, len(in.Certs))
		for _, cert := range in.Certs {
			if _, ok := liveInboundIDs[cert.InboundID]; !ok {
				continue
			}
			certByInbound[cert.InboundID] = cert
		}
		certIDs := make([]string, 0, len(certByInbound))
		for id := range certByInbound {
			certIDs = append(certIDs, id)
		}
		sort.Strings(certIDs)
		certWrites := make([]fleetInboundCertWrite, 0, len(certIDs))
		for _, id := range certIDs {
			cert := certByInbound[id]
			certWrites = append(certWrites, fleetInboundCertWrite{InboundID: cert.InboundID, Pin: cert.Pin, NotAfter: fleetUnix(cert.NotAfter)})
		}
		// An open session is a use of its device now, however long ago it began, and moves last_connected_at, the evidence the idle
		// rule reads (device_idle.go). A device that sent traffic has it in its deviceWrites row already. last_seen_at means
		// something else for a link device, its last subscription fetch (the user page says so and the health check compares it
		// with the traffic), so only a key's own sessions move it: an AmneziaWG key's handshake, a Telegram key's proxy session.
		touchByDevice := make(map[string]fleetDeviceTouchWrite)
		for _, se := range in.Sessions {
			ref, ok := creds[se.CredID]
			if !ok || ref.DeviceID == "" {
				continue
			}
			out.Returned = out.Returned || ref.Idle
			touch := touchByDevice[ref.DeviceID]
			touch.DeviceID = ref.DeviceID
			if !sent[ref.DeviceID] {
				touch.ConnectedAt = unix(usedAt)
			}
			if (ref.Protocol == "awg" || ref.Protocol == TelegramProtocol) && se.ConnectedAt.Unix() > 0 {
				seenAt := se.ConnectedAt
				if seenAt.After(in.Now) {
					seenAt = in.Now
				}
				touch.LastSeenAt = max(touch.LastSeenAt, unix(seenAt))
				touch.NotAfter = touch.LastSeenAt
			}
			if touch.ConnectedAt != 0 || touch.NotAfter != 0 {
				touchByDevice[ref.DeviceID] = touch
			}
		}
		touchIDs := make([]string, 0, len(touchByDevice))
		for id := range touchByDevice {
			touchIDs = append(touchIDs, id)
		}
		sort.Strings(touchIDs)
		touchWrites := make([]fleetDeviceTouchWrite, 0, len(touchIDs))
		for _, id := range touchIDs {
			touchWrites = append(touchWrites, touchByDevice[id])
		}
		stmts, err := fleetStatsWriteStmts(in, instance, last, bucketWrites, hourWrites, userWrites, deviceWrites, inboundWrites, certWrites,
			heals, touchWrites, linkRows, networkRows, personRows, live)
		if err != nil {
			return nil, err
		}
		return stmts, nil
	})
	if err != nil {
		return FleetStatsOut{}, err
	}
	return out, nil
}

func fleetStatsWriteStmts(in FleetStatsIn, instance string, last uint64, buckets []fleetStatsBucketWrite,
	hours []fleetStatsHourWrite, users []fleetStatsUserWrite, devices []fleetStatsDeviceWrite, inbounds []fleetStatsInboundWrite, certs []fleetInboundCertWrite,
	heals []fleetInboundHealWrite, touches []fleetDeviceTouchWrite, links []linkRow, networks []FleetNetwork, personNetworks []userNetworkWrite, live FleetLive) ([]Stmt, error) {
	bucketJSON, err := json.Marshal(buckets)
	if err != nil {
		return nil, err
	}
	hourJSON, err := json.Marshal(hours)
	if err != nil {
		return nil, err
	}
	userJSON, err := json.Marshal(users)
	if err != nil {
		return nil, err
	}
	deviceJSON, err := json.Marshal(devices)
	if err != nil {
		return nil, err
	}
	inboundJSON, err := json.Marshal(inbounds)
	if err != nil {
		return nil, err
	}
	certStmt, err := inboundCertsStmt(in.NodeID, in.Now, certs)
	if err != nil {
		return nil, err
	}
	keyStmt, err := inboundKeysStmt(in.NodeID, in.Now, in.Keys)
	if err != nil {
		return nil, err
	}
	touchStmt, err := deviceTouchStmt(touches)
	if err != nil {
		return nil, err
	}
	linkStmt, err := linkHourStmt(in.NodeID, in.HourStart, links)
	if err != nil {
		return nil, err
	}
	networkStmt, err := networkHourStmt(in.NodeID, in.HourStart, networks)
	if err != nil {
		return nil, err
	}
	personStmt, err := userNetworkStmt(personNetworks)
	if err != nil {
		return nil, err
	}
	journalStmt, err := nodeJournalStmt(in.NodeID, in.HourStart, in.Journal, in.JournalSecrets)
	if err != nil {
		return nil, err
	}
	liveStmt, err := nodeLiveStatsStmt(in.NodeID, in.Session, live)
	if err != nil {
		return nil, err
	}
	stmts := []Stmt{
		guard(`EXISTS (SELECT 1 FROM node WHERE id = ? AND agent_instance_id = ? AND last_seq = ?)`, in.NodeID, instance, int64(last)),
		{Query: `
			INSERT INTO traffic_bucket (user_id, node_id, protocol, hour_start, bytes_up, bytes_down)
			SELECT json_extract(bucket.value, '$.user_id'), json_extract(bucket.value, '$.node_id'),
				json_extract(bucket.value, '$.protocol'), CAST(json_extract(bucket.value, '$.hour_start') AS INTEGER),
				CAST(json_extract(bucket.value, '$.bytes_up') AS INTEGER), CAST(json_extract(bucket.value, '$.bytes_down') AS INTEGER)
			FROM json_each(?1) AS bucket
			WHERE 1
			ON CONFLICT (user_id, node_id, protocol, hour_start) DO UPDATE SET
				bytes_up = bytes_up + excluded.bytes_up, bytes_down = bytes_down + excluded.bytes_down`, Args: []any{string(bucketJSON)}},
		{Query: `
			INSERT INTO node_traffic_hour (node_id, protocol, hour_start, bytes_up, bytes_down, peak_users, peak_devices)
			SELECT json_extract(hour.value, '$.node_id'), json_extract(hour.value, '$.protocol'),
				CAST(json_extract(hour.value, '$.hour_start') AS INTEGER), CAST(json_extract(hour.value, '$.bytes_up') AS INTEGER),
				CAST(json_extract(hour.value, '$.bytes_down') AS INTEGER), CAST(json_extract(hour.value, '$.peak_users') AS INTEGER),
				CAST(json_extract(hour.value, '$.peak_devices') AS INTEGER)
			FROM json_each(?1) AS hour
			WHERE 1
			ON CONFLICT (node_id, protocol, hour_start) DO UPDATE SET
				bytes_up = bytes_up + excluded.bytes_up, bytes_down = bytes_down + excluded.bytes_down,
				peak_users = max(peak_users, excluded.peak_users), peak_devices = max(peak_devices, excluded.peak_devices)`, Args: []any{string(hourJSON)}},
		{Query: `
			UPDATE user SET used_bytes = used_bytes + CAST(json_extract(change.value, '$.bytes') AS INTEGER),
				last_seen_at = ?2, last_node_id = ?3
			FROM json_each(?1) AS change
			WHERE user.id = json_extract(change.value, '$.user_id')`, Args: []any{string(userJSON), unix(in.Now), in.NodeID}},
		{Query: `
			UPDATE device SET used_bytes = used_bytes + CAST(json_extract(change.value, '$.bytes') AS INTEGER),
				last_connected_at = max(last_connected_at, coalesce(CAST(json_extract(change.value, '$.used_at') AS INTEGER), 0))
			FROM json_each(?1) AS change
			WHERE device.id = json_extract(change.value, '$.device_id')`, Args: []any{string(deviceJSON)}},
		// The running total of an inbound's booked traffic. The join drops an inbound deleted since it was read (no orphan row).
		{Query: `
			INSERT INTO inbound_traffic (inbound_id, bytes_up, bytes_down, used_at, blind_at)
			SELECT i.id, CAST(json_extract(change.value, '$.bytes_up') AS INTEGER), CAST(json_extract(change.value, '$.bytes_down') AS INTEGER),
				CASE WHEN json_extract(change.value, '$.bytes_up') > 0 THEN ?2 ELSE 0 END, ?2
			FROM json_each(?1) AS change JOIN inbound i ON i.id = json_extract(change.value, '$.inbound_id')
			WHERE 1
			ON CONFLICT (inbound_id) DO UPDATE SET
				bytes_up = bytes_up + excluded.bytes_up, bytes_down = bytes_down + excluded.bytes_down,
				used_at = CASE WHEN excluded.used_at > 0 THEN excluded.used_at ELSE used_at END,
				blind_at = CASE WHEN excluded.used_at > 0 AND abs(excluded.used_at - used_at) > ?3 THEN ?2 ELSE min(blind_at, ?2) END`,
			Args: []any{string(inboundJSON), unix(in.Now), seconds(awgSilence)}},
	}
	// Before the certificate and the key: they move updated_at, which says when the failure was written.
	if len(heals) > 0 {
		healStmt, err := inboundHealStmt(in.NodeID, in.Now, heals)
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, healStmt)
	}
	stmts = append(stmts,
		certStmt,
		touchStmt,
		linkStmt,
		journalStmt,
		liveStmt,
	)
	if len(in.Keys) > 0 {
		stmts = append(stmts, keyStmt)
	}
	if in.Host != nil {
		stmts = append(stmts, HostHourStmt(in.NodeID, in.HourStart, *in.Host))
	}
	if in.Resolver != nil {
		stmts = append(stmts, resolverHourStmt(in.NodeID, in.HourStart, *in.Resolver, in.Now))
	}
	if len(networks) > 0 && networkStmt.Query != "" {
		stmts = append(stmts, networkStmt)
	}
	if len(personNetworks) > 0 && personStmt.Query != "" {
		stmts = append(stmts, personStmt)
	}
	return append(stmts, commitStatsSeqStmt(in.NodeID, in.Instance, in.Seq, in.Now, in.NetworksDBSHA256, in.SessionsCut)), nil
}

func nodeLiveStatsStmt(nodeID string, session uint64, live FleetLive) (Stmt, error) {
	sessionID, err := nodeSessionValue(session)
	if err != nil {
		return Stmt{}, err
	}
	if live.UsersJSON == "" {
		live.UsersJSON = "{}"
	}
	if live.DevicesJSON == "" {
		live.DevicesJSON = "{}"
	}
	if live.LiveJSON == "" {
		live.LiveJSON = "{}"
	}
	return Stmt{Query: `
		UPDATE node_live SET drift = ?, sample_at = ?, rx_bps = ?, tx_bps = ?, cpu_pct = ?, users = ?, devices = ?, live_json = ?
		WHERE node_id = ? AND session = ? AND ? = 1`,
		Args: []any{boolInt(live.Drift), live.SampleAt, int64(live.RxBps), int64(live.TxBps),
			live.CPUPct, live.UsersJSON, live.DevicesJSON, live.LiveJSON, nodeID, sessionID, boolInt(live.Apply)}}, nil
}

func inboundCertsStmt(nodeID string, now time.Time, certs []fleetInboundCertWrite) (Stmt, error) {
	encoded, err := json.Marshal(certs)
	if err != nil {
		return Stmt{}, err
	}
	return Stmt{Query: `
		UPDATE inbound SET cert_pin_sha256 = json_extract(cert.value, '$.pin'),
			cert_not_after = CAST(json_extract(cert.value, '$.not_after') AS INTEGER), updated_at = ?2
		FROM json_each(?1) AS cert
		WHERE inbound.id = json_extract(cert.value, '$.inbound_id') AND inbound.node_id = ?3 AND inbound.enabled = 1
			AND (inbound.cert_pin_sha256 != json_extract(cert.value, '$.pin') OR
				inbound.cert_not_after != CAST(json_extract(cert.value, '$.not_after') AS INTEGER))`,
		Args: []any{string(encoded), unix(now), nodeID}}, nil
}

// inboundHealStmt marks the inbounds that started again as active. It repeats the conditions of the read: the row may have
// been written since.
func inboundHealStmt(nodeID string, now time.Time, heals []fleetInboundHealWrite) (Stmt, error) {
	encoded, err := json.Marshal(heals)
	if err != nil {
		return Stmt{}, err
	}
	return Stmt{Query: `
		UPDATE inbound SET state = 'active', last_error = '', updated_at = ?2
		FROM json_each(?1) AS run
		WHERE inbound.id = json_extract(run.value, '$.inbound_id') AND inbound.node_id = ?3 AND inbound.enabled = 1
			AND inbound.state = 'failed' AND inbound.updated_at < CAST(json_extract(run.value, '$.started_at') AS INTEGER)`,
		Args: []any{string(encoded), unix(now), nodeID}}, nil
}

// inboundKeysStmt puts the node's public key (DNS tunnel) into the public document of the node's enabled inbounds of that protocol,
// where the Mistgate app's path settings read it (InboundInput.PluginPublic). Only where it differs, and only a dnstunnel profile's
// inbound: a node cannot write into the public document of another protocol.
func inboundKeysStmt(nodeID string, now time.Time, keys []FleetInboundKey) (Stmt, error) {
	type row struct {
		InboundID string `json:"inbound_id"`
		Key       string `json:"key"`
	}
	rows := make([]row, 0, len(keys))
	for _, k := range keys {
		rows = append(rows, row{InboundID: k.InboundID, Key: k.Key})
	}
	encoded, err := json.Marshal(rows)
	if err != nil {
		return Stmt{}, err
	}
	return Stmt{Query: `
		UPDATE inbound SET plugin_public_json = json_set(plugin_public_json, '$.server_public_key', json_extract(k.value, '$.key')),
			updated_at = ?2
		FROM json_each(?1) AS k
		WHERE inbound.id = json_extract(k.value, '$.inbound_id') AND inbound.node_id = ?3 AND inbound.enabled = 1
			AND inbound.profile_id IN (SELECT id FROM profile WHERE protocol = 'dnstunnel')
			AND coalesce(json_extract(inbound.plugin_public_json, '$.server_public_key'), '') != json_extract(k.value, '$.key')`,
		Args: []any{string(encoded), unix(now), nodeID}}, nil
}

// deviceUseEvery is how old last_connected_at gets before an open session without traffic writes it again. The idle rule counts
// in days, so an hour is exact enough.
const deviceUseEvery = time.Hour

func deviceTouchStmt(touches []fleetDeviceTouchWrite) (Stmt, error) {
	encoded, err := json.Marshal(touches)
	if err != nil {
		return Stmt{}, err
	}
	return Stmt{Query: `
		UPDATE device SET
			last_seen_at = CASE WHEN device.last_seen_at < CAST(json_extract(touch.value, '$.not_after') AS INTEGER)
				THEN CAST(json_extract(touch.value, '$.last_seen_at') AS INTEGER) ELSE device.last_seen_at END,
			last_connected_at = max(device.last_connected_at, coalesce(CAST(json_extract(touch.value, '$.connected_at') AS INTEGER), 0)),
			os_version = coalesce(nullif(json_extract(touch.value, '$.os_version'), ''), os_version),
			client = coalesce(nullif(json_extract(touch.value, '$.client'), ''), client),
			sub_format = coalesce(json_extract(touch.value, '$.sub_format'), sub_format)
		FROM json_each(?1) AS touch
		WHERE device.id = json_extract(touch.value, '$.device_id')
			AND (device.last_seen_at < CAST(json_extract(touch.value, '$.not_after') AS INTEGER)
				OR device.last_connected_at < coalesce(CAST(json_extract(touch.value, '$.connected_at') AS INTEGER), 0) - ?2
				OR device.sub_format <> json_extract(touch.value, '$.sub_format'))`,
		Args: []any{string(encoded), int64(deviceUseEvery / time.Second)}}, nil
}

func commitSeqStmt(nodeID, instance string, seq uint64, now time.Time) Stmt {
	if seq == 0 {
		return Stmt{Query: `UPDATE node SET last_seen_at = max(last_seen_at, ?) WHERE id = ?`, Args: []any{unix(now), nodeID}}
	}
	return Stmt{Query: `UPDATE node SET last_seq = ?, agent_instance_id = ?, last_seen_at = max(last_seen_at, ?) WHERE id = ?`,
		Args: []any{int64(seq), instance, unix(now), nodeID}}
}

// commitStatsSeqStmt also keeps when the panel last heard the node and when it last missed some of its statistics: until enough
// time has passed since then, the silence of a device proves nothing (device_park.go). A jump of the panel's clock, either way,
// looks like a gap, and that is right: the times of use before and after it do not compare.
func commitStatsSeqStmt(nodeID, instance string, seq uint64, now time.Time, networksDBSHA256 string, cut bool) Stmt {
	query := `UPDATE node SET last_seen_at = max(last_seen_at, ?1), networks_db_sha256 = ?2, stats_at = ?1,
		stats_gap_at = CASE WHEN abs(?1 - stats_at) > ?4 THEN ?1 ELSE min(stats_gap_at, ?1) END,
		stats_blind_at = CASE WHEN ?5 OR (stats_at > 0 AND abs(?1 - stats_at) > ?6) THEN ?1 ELSE min(stats_blind_at, ?1) END`
	args := []any{unix(now), networksDBSHA256, nodeID, seconds(statsBreak), accBool(cut), seconds(statsSettle)}
	if seq != 0 {
		query += `, last_seq = ?7, agent_instance_id = ?8`
		args = append(args, int64(seq), instance)
	}
	return Stmt{Query: query + ` WHERE id = ?3`, Args: args}
}

// satAdd adds without wrapping around; i64 converts without turning a huge value negative. The fleet module
// filters implausible numbers before they get here (statsguard.go): these keep SQLite from ever being handed
// something it cannot store, whatever the caller does.
func satAdd(a, b uint64) uint64 {
	if a > math.MaxUint64-b {
		return math.MaxUint64
	}
	return a + b
}

func i64(n uint64) int64 { return int64(min(n, math.MaxInt64)) }

// SkipSeq marks the reliable message seq of the node's current agent instance as processed without applying
// its effects, for a batch that cannot be stored (the node gets its Ack and moves on).
func (s *Store) SkipSeq(ctx context.Context, nodeID, instance string, seq uint64, now time.Time) error {
	_, err := s.batch(ctx, commitSeqStmt(nodeID, instance, seq, now))
	return err
}

// Agent events stored per node and UTC day, one budget per class, so a flood of one class cannot hide another: an
// honest agent sends an info event per engine start, apply and restart (a link that flaps every minute makes about 1,500
// a day), warnings and errors only when something is wrong, and a torrent_attempt (a warning) at most once per inbound and
// person every five minutes, which is why that code has a budget of its own. Over the budget a new event is dropped (and
// acked) and one panel marker "node_event_daily_limit" with the class in its params is written for that node, class and day.
const (
	eventClassInfo    = "info"
	eventClassWarning = "warning"
	eventClassError   = "error"
	eventClassTorrent = "torrent"
)

var agentEventDailyLimits = map[string]int{eventClassInfo: 2000, eventClassWarning: 1000, eventClassError: 1000, eventClassTorrent: 1000}

// eventClassSQL is the class of a row of the event table, the same rule as agentEventClass.
const eventClassSQL = `CASE WHEN code = 'torrent_attempt' THEN 'torrent' WHEN severity = 1 THEN 'info' WHEN severity = 2 THEN 'warning' ELSE 'error' END`

func agentEventClass(e EventRow) string {
	switch {
	case e.Code == "torrent_attempt":
		return eventClassTorrent
	case e.Severity == 1:
		return eventClassInfo
	case e.Severity == 2:
		return eventClassWarning
	default:
		return eventClassError
	}
}

// IngestEvent stores one reliable agent Event and node.last_seq in one atomic batch. dup reports that the seq was already
// committed.
func (s *Store) IngestEvent(ctx context.Context, nodeID, instance string, seq uint64, now time.Time, e EventRow) (dup bool, err error) {
	dup, _, err = s.IngestEventBounded(ctx, nodeID, instance, seq, now, e)
	return dup, err
}

// IngestEventBounded is IngestEvent under the daily budget of the event's class; overLimit reports that the row was
// dropped for it (node.last_seq still moves, so the node is acked).
func (s *Store) IngestEventBounded(ctx context.Context, nodeID, instance string, seq uint64, now time.Time, e EventRow) (dup, overLimit bool, err error) {
	now = now.UTC()
	dayStart := now.Truncate(24 * time.Hour).Unix()
	dayEnd := now.Truncate(24 * time.Hour).Add(24 * time.Hour).Unix()
	e.NodeID, e.Source, e.SrcInstance, e.SrcSeq, e.ReceivedAt = nodeID, "agent", instance, seq, now
	class := agentEventClass(e)
	limit := agentEventDailyLimits[class]
	// Rows of this class that the node's agent has had stored today.
	used := `(SELECT count(*) FROM event WHERE source = 'agent' AND node_id = ? AND received_at >= ? AND received_at < ? AND ` + eventClassSQL + ` = ?)`
	stmts := []Stmt{
		{Query: `SELECT id FROM node WHERE id = ?`, Args: []any{nodeID}, Returning: true},
		agentEventInsertStmt(eventInsertArgs(e), used, nodeID, instance, seq, []any{nodeID, dayStart, dayEnd, class, limit}),
		// The marker is looked up first (one index probe), so the count runs only until the day's marker exists.
		{Query: `INSERT OR IGNORE INTO event (ts, received_at, severity, code, source, node_id, params_json)
			SELECT ?, ?, 2, 'node_event_daily_limit', 'panel', ?, ?
			WHERE NOT EXISTS (SELECT 1 FROM event WHERE source = 'panel' AND code = 'node_event_daily_limit' AND node_id = ?
				AND received_at / 86400 = ? AND json_extract(params_json, '$.level') = ?)
			AND ` + used + ` >= ?`,
			Args: []any{unix(now), unix(now), nodeID, `{"level":"` + class + `","limit":"` + fmt.Sprint(limit) + `"}`,
				nodeID, dayStart / 86400, class, nodeID, dayStart, dayEnd, class, limit}},
	}
	if seq == 0 {
		stmts = append(stmts, Stmt{Query: `UPDATE node SET last_seen_at = max(last_seen_at, ?) WHERE id = ? RETURNING id`,
			Args: []any{unix(now), nodeID}, Returning: true})
	} else {
		stmts = append(stmts, Stmt{Query: `UPDATE node SET last_seq = ?, agent_instance_id = ?, last_seen_at = max(last_seen_at, ?)
				WHERE id = ? AND (agent_instance_id <> ? OR last_seq < ?) RETURNING id`,
			Args: []any{int64(seq), instance, unix(now), nodeID, instance, int64(seq)}, Returning: true})
	}
	results, err := s.batch(ctx, stmts...)
	if err != nil {
		return false, false, err
	}
	if len(results[0].Rows) == 0 {
		return false, false, ErrNotFound
	}
	dup = len(results[len(results)-1].Rows) == 0
	overLimit = len(results[1].Rows) == 0 && !dup // not stored and not a repeat: the budget refused it
	return dup, overLimit, nil
}

func agentEventInsertStmt(args []any, used, nodeID, instance string, seq uint64, usedArgs []any) Stmt {
	args = append(args, nodeID, int64(seq), instance, int64(seq))
	args = append(args, usedArgs...)
	return Stmt{Query: `INSERT OR IGNORE INTO event (ts, received_at, severity, code, source, node_id, user_id, device_id, inbound_id, params_json, src_instance, src_seq)
		SELECT ?, ?, ?, ?, ?, nullif(?, ''), nullif(?, ''), nullif(?, ''), nullif(?, ''), ?, ?, ?
		WHERE EXISTS (SELECT 1 FROM node WHERE id = ? AND (? = 0 OR agent_instance_id <> ? OR last_seq < ?))
		AND ` + used + ` < ?
		RETURNING id`, Args: args, Returning: true}
}

type fleetExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func insertEvent(ctx context.Context, ex fleetExecer, e EventRow) error {
	if e.ReceivedAt.IsZero() {
		e.ReceivedAt = e.Time
	}
	_, err := ex.ExecContext(ctx, `
		INSERT OR IGNORE INTO event (ts, received_at, severity, code, source, node_id, user_id, device_id, inbound_id, params_json, src_instance, src_seq)
		VALUES (?, ?, ?, ?, ?, nullif(?, ''), nullif(?, ''), nullif(?, ''), nullif(?, ''), ?, ?, ?)`, eventInsertArgs(e)...)
	return err
}

func eventInsertArgs(e EventRow) []any {
	params := "{}"
	if len(e.Params) > 0 {
		b, _ := json.Marshal(e.Params)
		params = string(b)
	}
	var seq any
	var inst any
	if e.SrcSeq != 0 {
		seq, inst = int64(e.SrcSeq), e.SrcInstance
	}
	receivedAt := e.ReceivedAt
	if receivedAt.IsZero() {
		receivedAt = e.Time
	}
	return []any{unix(e.Time), unix(receivedAt), e.Severity, e.Code, e.Source, e.NodeID, e.UserID, e.DeviceID, e.InboundID, params, inst, seq}
}
