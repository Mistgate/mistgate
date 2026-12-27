package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

func fleetIsUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

func jsonStrings(v []string) string {
	if v == nil {
		v = []string{}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// NodeRow is one node row.
type NodeRow struct {
	ID, Name, Address, CountryCode, Location, Provider, Notes string
	DNSResolvers                                              []string
	LivenessTimeoutS, ApplyTimeoutS, DialTimeoutS             int
	State                                                     string // pending | active | retired
	CertSerial                                                string
	AgentVersion                                              string
	APIVersion                                                int
	BootAt, LastSeenAt, LastConnectedAt, LastDisconnectedAt   time.Time // zero = never
	AgentInstanceID                                           string
	LastSeq                                                   uint64
	DesiredRevision                                           uint64
	DesiredHash                                               string
	AppliedRevision                                           uint64
	AppliedHash                                               string
	CreatedAt                                                 time.Time
	RetiredAt                                                 time.Time
	// From the last Hello: Hello.built, Hello.capabilities and Hello.last_update as JSON
	// ("" = never reported; see LastUpdateRow).
	AgentBuilt       int64
	AgentCaps        []string
	LastUpdateJSON   string
	NetworksDBSHA256 string
	// AwgBackend is the node setting "auto" | "kernel" | "userspace" (migration 00014), sent to agents that list awg/1.
	AwgBackend string
	// AwgPrepareJSON is the state of the automatic kernel-module build (migration 00019, see AwgPrepareRow); "" = never asked.
	AwgPrepareJSON string
	// TorrentBlockerEnabled is the per-node recognized BitTorrent traffic setting (migration 00036).
	TorrentBlockerEnabled bool
	// ClientIPv6 is the per-node "IPv6 for clients" switch (migration 00046); true (the default, what every node did
	// before) lets clients leave over IPv6.
	ClientIPv6 bool
	// NodeResolver is the per-node "Mistgate resolver on this node" switch (migration 00182); off by default.
	NodeResolver bool
	// ResolverGivenAt is when the node was first marked to answer at its resolver's addresses always (migration 00183,
	// GiveResolver); zero = never. The mark is set before the address may go out. Nothing takes it back.
	ResolverGivenAt time.Time
	// BandwidthMbps is the optional symmetric network capacity used to report node utilization (migration 00039).
	BandwidthMbps int
	// DecoyMode is the configured per-node site. DecoyBundleHash names the uploaded own bundle; agent fields come from Hello.
	DecoyMode, DecoyBundleHash, DecoyAgentMode, DecoyAgentHash string
	// IPv6Entry is the address of the IPv6 entry (migration 00086): the node's "· IPv6" server in subscriptions connects to it;
	// "" = off. IPv6JSON is the document around it (IPv6State, ipv6_entry.go).
	IPv6Entry, IPv6JSON string
	// PublicLabel is the short text the owner shows people in the Mistgate app next to the server (migration 00129); "" = none.
	PublicLabel string
	// LinkSealed is set once the node opened a sealed link session (migration 00134); a plain one is refused after that.
	LinkSealed bool
	// BridgePort is the TCP port of the node's site that the bridge of a reverse relay arrives at when the node is an entry; 0 = 443
	// on the node's own site. BridgePath is the random path of the bridge ("" until the first reverse relay of the entry; migration
	// 00141). It is the panel's: it goes to the two agents of a pair and nowhere else.
	BridgePort uint16
	BridgePath string
	// DecoySiteID is the library site this node serves in mode "own" ("" = none; migration 00143). DecoyBundleHash follows the site's
	// current version while it is set.
	DecoySiteID string
	// Share is how a new node is handed out to groups: an input of CreateEnrollment only (read it with NodeShares). The zero
	// value decides by whether the node is the panel's first.
	Share NodeShareChoice
	// SubMirror says the node is a subscription mirror (it has a row in sub_mirror, migration 00181), SubMirrorName what it is
	// called ("" = it serves none) and SubMirrorAt the time of its row, as stored. Read only.
	SubMirror     bool
	SubMirrorName string
	SubMirrorAt   int64
	// RouterGateDomain is the domain of the routers' gate when the node is the gate, "" when it is not (migration 00190). Read only.
	RouterGateDomain string
}

const nodeCols = `id, name, address, country_code, location, provider, notes, dns_resolvers,
	liveness_timeout_s, apply_timeout_s, dial_timeout_s, state, cert_serial, agent_version, api_version,
	boot_at, last_seen_at, last_connected_at, last_disconnected_at, agent_instance_id, last_seq,
	desired_revision, desired_hash, applied_revision, applied_hash, created_at, retired_at,
	agent_built, agent_caps, last_update_json, awg_backend, awg_prepare_json, torrent_blocker_enabled, bandwidth_mbps, client_ipv6,
	decoy_mode, decoy_bundle_hash, decoy_agent_mode, decoy_agent_hash, ipv6_entry, ipv6_json, networks_db_sha256, public_label, link_sealed, bridge_port, bridge_path, decoy_site_id, node_resolver, resolver_given_unix,
	(SELECT m.name FROM sub_mirror m WHERE m.node_id = node.id) AS sub_mirror_name,
	(SELECT m.created_at FROM sub_mirror m WHERE m.node_id = node.id) AS sub_mirror_at,
	(SELECT g.domain FROM router_gate g WHERE g.node_id = node.id) AS router_gate_domain`

type rowScanner interface{ Scan(dest ...any) error }

func scanNode(r rowScanner) (NodeRow, error) {
	var n NodeRow
	var dns string
	var serial sql.NullString
	var boot, seen, conn, disc, created int64
	var retired, mirrorAt sql.NullInt64
	var mirrorName, gateDomain sql.NullString
	var lastSeq, desRev, appRev, bridgePort, resolverGiven int64
	var caps string
	err := r.Scan(&n.ID, &n.Name, &n.Address, &n.CountryCode, &n.Location, &n.Provider, &n.Notes, &dns,
		&n.LivenessTimeoutS, &n.ApplyTimeoutS, &n.DialTimeoutS, &n.State, &serial, &n.AgentVersion, &n.APIVersion,
		&boot, &seen, &conn, &disc, &n.AgentInstanceID, &lastSeq,
		&desRev, &n.DesiredHash, &appRev, &n.AppliedHash, &created, &retired,
		&n.AgentBuilt, &caps, &n.LastUpdateJSON, &n.AwgBackend, &n.AwgPrepareJSON, &n.TorrentBlockerEnabled, &n.BandwidthMbps, &n.ClientIPv6,
		&n.DecoyMode, &n.DecoyBundleHash, &n.DecoyAgentMode, &n.DecoyAgentHash, &n.IPv6Entry, &n.IPv6JSON, &n.NetworksDBSHA256, &n.PublicLabel, &n.LinkSealed, &bridgePort, &n.BridgePath, &n.DecoySiteID, &n.NodeResolver, &resolverGiven, &mirrorName, &mirrorAt, &gateDomain)
	if errors.Is(err, sql.ErrNoRows) {
		return NodeRow{}, ErrNotFound
	}
	if err != nil {
		return NodeRow{}, err
	}
	_ = json.Unmarshal([]byte(dns), &n.DNSResolvers)
	n.CertSerial = serial.String
	n.SubMirror, n.SubMirrorName, n.SubMirrorAt = mirrorAt.Valid, mirrorName.String, mirrorAt.Int64
	n.RouterGateDomain = gateDomain.String
	n.BootAt, n.LastSeenAt, n.LastConnectedAt, n.LastDisconnectedAt = fleetTime(boot), fleetTime(seen), fleetTime(conn), fleetTime(disc)
	if n.AgentBuilt > maxFleetUnix {
		n.AgentBuilt = 0
	}
	n.LastSeq, n.DesiredRevision, n.AppliedRevision = uint64(lastSeq), uint64(desRev), uint64(appRev)
	n.CreatedAt = fleetTime(created)
	n.RetiredAt = fleetTime(retired.Int64)
	n.AgentCaps = strings.Fields(caps)
	n.BridgePort = uint16(bridgePort)
	n.ResolverGivenAt = fleetTime(resolverGiven)
	return n, nil
}

// Node returns one node or ErrNotFound.
func (s *Store) Node(ctx context.Context, id string) (NodeRow, error) {
	return scanNode(s.R.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM node WHERE id = ?`, id))
}

// RelayExitNodes reads the exit nodes of the switched-on relays of an entry in one query, by name (retired nodes included, as in
// Node). A relay of the entry that is switched on has its exit here: the caller reads RelayLinks first, and a relay that went
// off or away between the two reads has no row. One query for all the relays, with the entry as its only parameter, so there is
// no list of ids to bound; and a slice, not a map of the rows: the provision Worker's size limit leaves no room for more code.
func (s *Store) RelayExitNodes(ctx context.Context, viaNodeID string) ([]NodeRow, error) {
	return s.nodesWhere(ctx, `id IN (SELECT i.node_id FROM relay r JOIN inbound i ON i.id = r.inbound_id WHERE r.via_node_id = ? AND r.enabled = 1)`, viaNodeID)
}

// MarkNodeLinkSealed records that the node opened a sealed link session.
func (s *Store) MarkNodeLinkSealed(ctx context.Context, id string) error {
	_, err := s.W.ExecContext(ctx, `UPDATE node SET link_sealed = 1 WHERE id = ?`, id)
	return err
}

// NodeWithSentDigest returns one node and its last-sent digest in one read batch.
func (s *Store) NodeWithSentDigest(ctx context.Context, id string) (NodeRow, []byte, error) {
	var node NodeRow
	var digest string
	r := reads{}
	r.add(oneRow(&node, scanNode), `SELECT `+nodeCols+` FROM node WHERE id = ?`, id)
	r.add(maybeOneRow(&digest, scanString), `SELECT digest FROM node_sent WHERE node_id = ?`, id)
	if err := r.run(ctx, s); err != nil {
		return NodeRow{}, nil, err
	}
	return node, []byte(digest), nil
}

// Nodes lists nodes by name; retired ones only when asked for.
func (s *Store) Nodes(ctx context.Context, includeRetired bool) ([]NodeRow, error) {
	if includeRetired {
		return s.nodesWhere(ctx, `1`)
	}
	return s.nodesWhere(ctx, `state <> 'retired'`)
}

// nodesWhere reads the nodes that satisfy where, by name. One text of the query for every reader: the column list is long, and
// each copy of it costs the provision Worker a kilobyte it has not got.
func (s *Store) nodesWhere(ctx context.Context, where string, args ...any) ([]NodeRow, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+nodeCols+` FROM node WHERE `+where+` ORDER BY name COLLATE NOCASE`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NodeRow
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// NodePatch updates the admin-editable fields; nil = unchanged.
type NodePatch struct {
	Name, Address, CountryCode, Location, Provider, Notes, PublicLabel *string
	DNSResolvers                                                       *[]string
	LivenessTimeoutS, ApplyTimeoutS, DialTimeoutS                      *int
	AwgBackend                                                         *string // "auto" | "kernel" | "userspace"
	TorrentBlockerEnabled                                              *bool
	BandwidthMbps                                                      *int
	ClientIPv6                                                         *bool
	NodeResolver                                                       *bool
}

// UpdateNode applies the patch and returns the new row. ErrConflict on a name clash.
func (s *Store) UpdateNode(ctx context.Context, id string, p NodePatch) (NodeRow, error) {
	var set []string
	var args []any
	add := func(col string, v any) { set = append(set, col+" = ?"); args = append(args, v) }
	for _, f := range []struct {
		col string
		v   *string
	}{{"name", p.Name}, {"address", p.Address}, {"country_code", p.CountryCode}, {"location", p.Location},
		{"provider", p.Provider}, {"notes", p.Notes}, {"awg_backend", p.AwgBackend}, {"public_label", p.PublicLabel}} {
		if f.v != nil {
			add(f.col, *f.v)
		}
	}
	if p.TorrentBlockerEnabled != nil {
		add("torrent_blocker_enabled", *p.TorrentBlockerEnabled)
	}
	if p.BandwidthMbps != nil {
		add("bandwidth_mbps", *p.BandwidthMbps)
	}
	if p.ClientIPv6 != nil {
		add("client_ipv6", *p.ClientIPv6)
	}
	if p.NodeResolver != nil {
		add("node_resolver", *p.NodeResolver)
	}
	if p.AwgBackend != nil {
		// A backend chosen by hand ends the wish of an unfinished kernel-module build: it must not switch the node later.
		set = append(set, `awg_prepare_json = CASE WHEN awg_prepare_json = '' THEN '' ELSE json_remove(awg_prepare_json, '$.want') END`)
	}
	if p.DNSResolvers != nil {
		add("dns_resolvers", jsonStrings(*p.DNSResolvers))
	}
	for _, f := range []struct {
		col string
		v   *int
	}{{"liveness_timeout_s", p.LivenessTimeoutS}, {"apply_timeout_s", p.ApplyTimeoutS}, {"dial_timeout_s", p.DialTimeoutS}} {
		if f.v != nil {
			add(f.col, *f.v)
		}
	}
	if len(set) > 0 {
		res, err := s.W.ExecContext(ctx, `UPDATE node SET `+strings.Join(set, ", ")+` WHERE id = ?`, append(args, id)...)
		if err != nil {
			if fleetIsUnique(err) {
				return NodeRow{}, ErrConflict
			}
			return NodeRow{}, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return NodeRow{}, ErrNotFound
		}
	}
	return s.Node(ctx, id)
}

// SetBandwidthIfUnset stores a measured capacity only while the field is still 0 (never measured, never typed): the one
// automatic write of a value, and never over what an admin entered, even if they did it while the measurement ran.
// It reports whether the value was stored.
func (s *Store) SetBandwidthIfUnset(ctx context.Context, id string, mbps int) (bool, error) {
	res, err := s.W.ExecContext(ctx, `UPDATE node SET bandwidth_mbps = ? WHERE id = ? AND bandwidth_mbps = 0 AND state <> 'retired'`, mbps, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// NodeFactsRow is the host facts block reported in Hello.
type NodeFactsRow struct {
	Hostname, OS, Kernel, Arch string
	CPUCount                   uint32
	RAMTotal, DiskTotal        uint64
	Virt                       string
	HasIPv6                    bool
	Engines                    []EngineRow
}

// EngineRow is one engine a node runs.
type EngineRow struct{ Protocol, Version string }

// HelloInfo is what a Hello tells the panel.
type HelloInfo struct {
	AgentVersion string
	APIVersion   uint32
	Instance     string
	BootAt       time.Time
	Facts        NodeFactsRow
	// Built is Hello.built, Caps Hello.capabilities. LastUpdateJSON is Hello.last_update as JSON (LastUpdateRow);
	// "" = the Hello carried none, which keeps what is stored (the agent reports an outcome once).
	Built            int64
	Caps             []string
	LastUpdateJSON   string
	NetworksDBSHA256 string
	DecoyMode        string
	DecoyHash        string
}

// NodeHello records a (re)connect: the node becomes active, facts are stored, and the reliable-message
// counter is reset when the agent instance changed. prev is the row before the update (for blip/restart
// detection); ackedSeq is the highest committed seq of this instance. ErrNodeRetired for retired nodes.
func (s *Store) NodeHello(ctx context.Context, id string, session uint64, h HelloInfo, now time.Time) (prev NodeRow, ackedSeq uint64, err error) {
	sessionID, err := nodeSessionValue(session)
	if err != nil {
		return NodeRow{}, 0, err
	}
	engines := make([]map[string]string, len(h.Facts.Engines))
	for i, e := range h.Facts.Engines {
		engines[i] = map[string]string{"protocol": e.Protocol, "version": e.Version}
	}
	eb, _ := json.Marshal(engines)
	f := h.Facts
	results, err := s.batch(ctx,
		Stmt{Query: `SELECT ` + nodeCols + ` FROM node WHERE id = ?`, Args: []any{id}, Returning: true},
		guard(`EXISTS (SELECT 1 FROM node WHERE id = ? AND state <> 'retired')`, id),
		Stmt{Query: `
		UPDATE node SET state = 'active', agent_version = ?, api_version = ?, boot_at = CASE WHEN ? > 0 THEN ? ELSE boot_at END,
			last_seen_at = ?, last_connected_at = ?, agent_instance_id = ?,
			last_seq = CASE WHEN agent_instance_id = ? THEN last_seq ELSE 0 END,
			agent_built = ?, agent_caps = ?, last_update_json = CASE WHEN ? <> '' THEN ? ELSE last_update_json END,
			decoy_agent_mode = ?, decoy_agent_hash = ?, networks_db_sha256 = ?
		WHERE id = ?`,
			Args: []any{h.AgentVersion, h.APIVersion, fleetUnix(h.BootAt), fleetUnix(h.BootAt), unix(now), unix(now), h.Instance, h.Instance,
				max(h.Built, 0), strings.Join(h.Caps, " "), h.LastUpdateJSON, h.LastUpdateJSON, h.DecoyMode, h.DecoyHash,
				h.NetworksDBSHA256, id}},
		Stmt{Query: `
		INSERT INTO node_facts (node_id, hostname, os, kernel, arch, cpu_count, ram_total_bytes, disk_total_bytes, virt, has_ipv6, engines_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (node_id) DO UPDATE SET hostname = excluded.hostname, os = excluded.os, kernel = excluded.kernel,
			arch = excluded.arch, cpu_count = excluded.cpu_count, ram_total_bytes = excluded.ram_total_bytes,
			disk_total_bytes = excluded.disk_total_bytes, virt = excluded.virt, has_ipv6 = excluded.has_ipv6,
			engines_json = excluded.engines_json, updated_at = excluded.updated_at`,
			Args: []any{id, f.Hostname, f.OS, f.Kernel, f.Arch, f.CPUCount, int64(f.RAMTotal), int64(f.DiskTotal), f.Virt, f.HasIPv6, string(eb), unix(now)}},
		// An older session's Hello cannot land after a newer one: the VPS has one writer and claimOwner cancels the
		// old session's context; the edge serialises with blockConcurrencyWhile.
		Stmt{Query: `INSERT OR REPLACE INTO node_live (node_id, session) VALUES (?, ?)`, Args: []any{id, sessionID}},
	)
	if errors.Is(err, errGuard) {
		current, readErr := s.Node(ctx, id)
		if errors.Is(readErr, ErrNotFound) {
			return NodeRow{}, 0, ErrNotFound
		}
		if readErr != nil {
			return NodeRow{}, 0, readErr
		}
		if current.State == "retired" {
			return NodeRow{}, 0, ErrNodeRetired
		}
		return NodeRow{}, 0, ErrConflict
	}
	if err != nil {
		return NodeRow{}, 0, err
	}
	prev, err = scanNode(batchRow(results[0].Rows[0]))
	if err != nil {
		return NodeRow{}, 0, err
	}
	if prev.AgentInstanceID == h.Instance {
		ackedSeq = prev.LastSeq
	}
	return prev, ackedSeq, nil
}

// NodeFacts returns the stored host facts (zero value if none yet).
func (s *Store) NodeFacts(ctx context.Context, id string) (NodeFactsRow, error) {
	var f NodeFactsRow
	var ram, disk int64
	var eng string
	err := s.R.QueryRowContext(ctx, `
		SELECT hostname, os, kernel, arch, cpu_count, ram_total_bytes, disk_total_bytes, virt, has_ipv6, engines_json
		FROM node_facts WHERE node_id = ?`, id).Scan(&f.Hostname, &f.OS, &f.Kernel, &f.Arch, &f.CPUCount, &ram, &disk, &f.Virt, &f.HasIPv6, &eng)
	if errors.Is(err, sql.ErrNoRows) {
		return NodeFactsRow{}, nil
	}
	if err != nil {
		return NodeFactsRow{}, err
	}
	f.RAMTotal, f.DiskTotal = uint64(ram), uint64(disk)
	f.Engines = engineRows(eng)
	return f, nil
}

func engineRows(stored string) []EngineRow {
	var es []EngineRow
	_ = json.Unmarshal([]byte(stored), &es)
	return es
}

// NodeEngines is what every node said of its engines in its last Hello, by node id.
func (s *Store) NodeEngines(ctx context.Context) (map[string][]EngineRow, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT node_id, engines_json FROM node_facts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]EngineRow{}
	for rows.Next() {
		var id, stored string
		if err := rows.Scan(&id, &stored); err != nil {
			return nil, err
		}
		out[id] = engineRows(stored)
	}
	return out, rows.Err()
}

// NodeDisconnected records the end of the session that still owns the live row.
func (s *Store) NodeDisconnected(ctx context.Context, id string, session uint64, seen, now time.Time) error {
	sessionID, err := nodeSessionValue(session)
	if err != nil {
		return err
	}
	_, err = s.batch(ctx,
		guard(`EXISTS (SELECT 1 FROM node_live WHERE node_id = ? AND session = ?)`, id, sessionID),
		Stmt{Query: `UPDATE node SET last_seen_at = max(last_seen_at, ?), last_disconnected_at = ? WHERE id = ?`,
			Args: []any{unix(seen), unix(now), id}},
		Stmt{Query: `DELETE FROM node_live WHERE node_id = ? AND session = ?`, Args: []any{id, sessionID}},
	)
	if errors.Is(err, errGuard) {
		return nil
	}
	return err
}

// NodeDesired stores the desired revision and hash (kept across panel restarts so revisions stay monotonic: an older
// revision leaves the node row alone) and, in the same batch, the digest of what was sent, which carries its own revision.
func (s *Store) NodeDesired(ctx context.Context, id string, rev uint64, hash string, digest []byte) error {
	_, err := s.batch(ctx,
		Stmt{Query: `UPDATE node SET desired_revision = ?, desired_hash = ? WHERE id = ? AND desired_revision <= ?`,
			Args: []any{int64(rev), hash, id, int64(rev)}},
		Stmt{Query: `INSERT INTO node_sent (node_id, digest) VALUES (?, ?) ON CONFLICT(node_id) DO UPDATE SET digest = excluded.digest`,
			Args: []any{id, string(digest)}},
	)
	return err
}

// NodeInSync records a node whose Hello reported the state the panel wants: its applied revision and hash, and no drift in
// the session's live row.
func (s *Store) NodeInSync(ctx context.Context, id string, session uint64, rev uint64, hash string) error {
	sessionID, err := nodeSessionValue(session)
	if err != nil {
		return err
	}
	_, err = s.batch(ctx,
		Stmt{Query: `UPDATE node SET applied_revision = ?, applied_hash = ? WHERE id = ?`, Args: []any{int64(rev), hash, id}},
		Stmt{Query: `UPDATE node_live SET drift = 0 WHERE node_id = ? AND session = ?`, Args: []any{id, sessionID}},
	)
	return err
}

// InboundApplied is one InboundResult as stored on the inbound row.
type InboundApplied struct {
	ID, State, Error, SpecHash, CertPin string
	CertNotAfter                        time.Time
}

// Bound both update work and serialized size because inbound identifiers are not clipped by the result handler.
const (
	maxNodeAppliedInbounds  = 256
	maxNodeAppliedJSONBytes = 1 << 20
)

type inboundAppliedJSON struct {
	ID           string `json:"id"`
	State        string `json:"state"`
	Error        string `json:"error"`
	SpecHash     string `json:"spec_hash"`
	CertPin      string `json:"cert_pin"`
	CertNotAfter int64  `json:"cert_not_after"`
}

// NodeApplied records an ApplyResult: the node's applied revision/hash and per-inbound outcome.
func (s *Store) NodeApplied(ctx context.Context, id string, session uint64, drift bool, rev uint64, hash string, in []InboundApplied, now time.Time) error {
	sessionID, err := nodeSessionValue(session)
	if err != nil {
		return err
	}
	stmts, err := nodeAppliedStmts(id, sessionID, drift, rev, hash, in, now)
	if err != nil {
		return err
	}
	_, err = s.batch(ctx, stmts...)
	return err
}

func nodeAppliedStmts(id string, sessionID int64, drift bool, rev uint64, hash string, in []InboundApplied, now time.Time) ([]Stmt, error) {
	if len(in) > maxNodeAppliedInbounds {
		return nil, errors.New("store: too many applied inbounds")
	}
	rows := make([]inboundAppliedJSON, 0, len(in))
	for _, r := range in {
		rows = append(rows, inboundAppliedJSON{ID: r.ID, State: r.State, Error: r.Error, SpecHash: r.SpecHash, CertPin: r.CertPin,
			CertNotAfter: fleetUnix(r.CertNotAfter)})
	}
	jsonRows, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	if len(jsonRows) > maxNodeAppliedJSONBytes {
		return nil, errors.New("store: applied inbound results exceed size limit")
	}
	return []Stmt{
		{Query: `UPDATE node SET applied_revision = ?, applied_hash = ? WHERE id = ?`, Args: []any{int64(rev), hash, id}},
		{Query: `UPDATE node_live SET drift = ? WHERE node_id = ? AND session = ?`, Args: []any{boolInt(drift), id, sessionID}},
		{Query: `WITH applied AS (
			SELECT CAST(item.key AS INTEGER) AS ordinal,
				json_extract(item.value, '$.id') AS inbound_id,
				json_extract(item.value, '$.state') AS state,
				json_extract(item.value, '$.error') AS last_error,
				json_extract(item.value, '$.spec_hash') AS applied_spec_hash,
				json_extract(item.value, '$.cert_pin') AS cert_pin_sha256,
				json_extract(item.value, '$.cert_not_after') AS cert_not_after
			FROM json_each(?1) AS item
		)
		UPDATE inbound
		SET (state, last_error, applied_spec_hash, cert_pin_sha256, cert_not_after, updated_at) = (
			SELECT r.state, r.last_error, r.applied_spec_hash, r.cert_pin_sha256, r.cert_not_after, ?2
			FROM applied AS r
			WHERE r.inbound_id = inbound.id
			ORDER BY r.ordinal DESC
			LIMIT 1
		)
		WHERE inbound.node_id = ?3 AND inbound.enabled = 1
			AND inbound.id IN (SELECT inbound_id FROM applied)`, Args: []any{string(jsonRows), unix(now), id}},
	}, nil
}

// SetInboundCert stores the certificate an inbound serves as the node's stats report it (an ACME certificate appears and
// renews after the ApplyResult was sent). Only an enabled inbound of this node, and only when the value differs.
func (s *Store) SetInboundCert(ctx context.Context, nodeID, inboundID, pin string, notAfter, now time.Time) error {
	stmt := inboundCertStmt(nodeID, inboundID, pin, notAfter, now)
	_, err := s.W.ExecContext(ctx, stmt.Query, stmt.Args...)
	return err
}

func inboundCertStmt(nodeID, inboundID, pin string, notAfter, now time.Time) Stmt {
	return Stmt{Query: `
		UPDATE inbound SET cert_pin_sha256 = ?1, cert_not_after = ?2, updated_at = ?3
		WHERE id = ?4 AND node_id = ?5 AND enabled = 1 AND (cert_pin_sha256 != ?1 OR cert_not_after != ?2)`,
		Args: []any{pin, fleetUnix(notAfter), unix(now), inboundID, nodeID}}
}

// ErrSubHostInUse means the node is still a subscription host or its successor.
var ErrSubHostInUse = errors.New("store: subscription host in use")

const nodeIsSubHost = `EXISTS (SELECT 1 FROM setting WHERE k IN ('` + SubHostNodeSetting + `', '` + SubHostNextSetting + `') AND v = ?1)`

// RetireNode marks the node retired, revokes every certificate and kills unused enrollment tokens.
// The row, its traffic and its events stay, and so does its saved server access: the sealed password may be the only
// copy (a generated one), so only the owner's ForgetNodeServerAccess deletes it. The node's inbounds go: they cannot be
// applied anywhere, and leaving them behind keeps their profiles from ever being deleted. ErrNotFound / ErrNodeRetired
// as appropriate.
func (s *Store) RetireNode(ctx context.Context, id string, now time.Time) error {
	stmts := []Stmt{
		guard(`EXISTS (SELECT 1 FROM node WHERE id = ?1 AND state <> 'retired') AND NOT `+nodeIsSubHost, id),
		Stmt{Query: `UPDATE node SET state = 'retired', retired_at = ?, desired_hash = '' WHERE id = ?`, Args: []any{unix(now), id}},
		Stmt{Query: `UPDATE node_cert SET revoked_at = ?, revoke_reason = 'retired' WHERE node_id = ? AND (revoked_at IS NULL OR revoked_at > ?)`, Args: []any{unix(now), id, unix(now)}},
		Stmt{Query: `UPDATE enrollment_token SET expires_at = ? WHERE node_id = ? AND used_at IS NULL AND expires_at > ?`, Args: []any{unix(now), id, unix(now)}},
		// An install still running for the node is cancelled; it may already have changed the host, so the remote-outcome
		// warning stays while its saved credentials go.
		Stmt{Query: `INSERT INTO node_provision_event (job_id, phase, code, created_at)
			SELECT id, 'cancelled', 'remote_outcome_unknown', ? FROM node_provision_job
			WHERE node_id = ? AND state IN ('queued', 'running', 'cancel_requested')`, Args: []any{unix(now), id}},
		Stmt{Query: `UPDATE node_provision_job
			SET state = 'cancelled', phase = 'cancelled', error_code = 'remote_outcome_unknown', secret = X'', updated_at = ?
			WHERE node_id = ? AND state IN ('queued', 'running', 'cancel_requested')`, Args: []any{unix(now), id}},
		// A retired node takes no inbounds any more: its parked AWG server keys are dead weight.
		Stmt{Query: `DELETE FROM awg_retained_key WHERE node_id = ?`, Args: []any{id}},
		// What its resolver last said goes too; the hourly counters go with the sweep.
		Stmt{Query: `DELETE FROM node_resolver WHERE node_id = ?`, Args: []any{id}},
		// A retired node mirrors no subscriptions any more (the node row stays, so the foreign key does not).
		Stmt{Query: `DELETE FROM sub_mirror WHERE node_id = ?`, Args: []any{id}},
		// The node's relays go with it, as the entry and as the exit (the node row stays, so the foreign keys do not).
		Stmt{Query: `DELETE FROM relay WHERE via_node_id = ?1 OR inbound_id IN (SELECT id FROM inbound WHERE node_id = ?1)`, Args: []any{id}},
		// Its inbounds go too: a retired node applies nothing, and an inbound left behind would block the deletion of its
		// profile. A tombstone keeps the stats identity a deleted inbound has (see DeleteInbound).
		Stmt{Query: `INSERT OR REPLACE INTO node_inbound_stats_tombstone (node_id, inbound_id, protocol)
			SELECT i.node_id, i.id, p.protocol FROM inbound i JOIN profile p ON p.id = i.profile_id WHERE i.node_id = ?1`, Args: []any{id}},
		Stmt{Query: `DELETE FROM inbound WHERE node_id = ?1`, Args: []any{id}},
	}
	// The routers' gate goes with its node, and the sign-ins through it end.
	stmts = append(stmts, endRouterLogins(`EXISTS (SELECT 1 FROM router_gate g WHERE g.node_id = ?)`, []any{id}, `'`+LoginEndedPanel+`'`, now)...)
	stmts = append(stmts, Stmt{Query: `DELETE FROM router_gate WHERE node_id = ?`, Args: []any{id}})
	_, err := s.batch(ctx, stmts...)
	if errors.Is(err, errGuard) {
		var nodeState string
		var protected bool
		readErr := s.R.QueryRowContext(ctx, `SELECT state, `+nodeIsSubHost+` FROM node WHERE id = ?1`, id).Scan(&nodeState, &protected)
		switch {
		case errors.Is(readErr, sql.ErrNoRows):
			return ErrNotFound
		case readErr != nil:
			return readErr
		case nodeState == "retired":
			return ErrNodeRetired
		case protected:
			return ErrSubHostInUse
		}
		return ErrConflict
	}
	return err
}
