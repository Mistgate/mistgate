package access

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/dns"
	"github.com/mistgate/mistgate/internal/panel/pagepass"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
	"github.com/mistgate/mistgate/internal/plugin"
)

const (
	defaultDeviceLimit = 5
	maxBulk            = 5000
	viaWindow          = 7 * 24 * time.Hour
)

var statusProto = map[string]adminv1.UserStatus{
	StatusActive:   adminv1.UserStatus_USER_STATUS_ACTIVE,
	StatusDisabled: adminv1.UserStatus_USER_STATUS_DISABLED,
	StatusExpired:  adminv1.UserStatus_USER_STATUS_EXPIRED,
	StatusLimited:  adminv1.UserStatus_USER_STATUS_LIMITED,
}

var resetToProto = map[string]adminv1.QuotaReset{
	ResetNone:         adminv1.QuotaReset_QUOTA_RESET_NONE,
	ResetDay:          adminv1.QuotaReset_QUOTA_RESET_DAY,
	ResetWeek:         adminv1.QuotaReset_QUOTA_RESET_WEEK,
	ResetMonth:        adminv1.QuotaReset_QUOTA_RESET_MONTH,
	ResetRollingMonth: adminv1.QuotaReset_QUOTA_RESET_ROLLING_MONTH,
}

func resetFromProto(r adminv1.QuotaReset) (string, error) {
	for k, v := range resetToProto {
		if v == r {
			return k, nil
		}
	}
	if r == adminv1.QuotaReset_QUOTA_RESET_UNSPECIFIED {
		return ResetMonth, nil
	}
	return "", invalid("unknown quota reset")
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func timeOrZero(unix int64) time.Time {
	if unix <= 0 {
		return time.Time{}
	}
	return time.Unix(unix, 0).UTC()
}

// userProtos converts users to their API form with the derived columns (devices, via, online).
func (s *Service) userProtos(ctx context.Context, users []store.AccessUser) ([]*adminv1.User, error) {
	if len(users) == 0 {
		return nil, nil
	}
	ids := make([]string, len(users))
	for i, u := range users {
		ids[i] = u.ID
	}
	a := s.st.Access()
	now := s.now()
	devs, err := a.DeviceCounts(ctx, ids, now)
	if err != nil {
		return nil, s.internal("device counts", err)
	}
	telegramKeys, err := a.TelegramKeyUsers(ctx, ids)
	if err != nil {
		return nil, s.internal("telegram keys", err)
	}
	viaProtos, err := a.UsersProtocolsSince(ctx, ids, s.now().Add(-viaWindow))
	if err != nil {
		return nil, s.internal("via", err)
	}
	nodes, err := a.Nodes(ctx)
	if err != nil {
		return nil, s.internal("nodes", err)
	}
	nodeName := map[string]string{}
	for _, n := range nodes {
		nodeName[n.ID] = n.Name
	}
	online := s.online.OnlineUsers()
	dnsLookup, err := s.st.DNS().Lookup(ctx)
	if err != nil {
		return nil, s.internal("dns presets", err)
	}
	// what each user's page offers (access_happ / access_amnezia): the groups and the inbounds, read once
	gs, err := a.Groups(ctx)
	if err != nil {
		return nil, s.internal("groups", err)
	}
	groups := map[string]store.AccessGroup{}
	for _, g := range gs {
		groups[g.ID] = g
	}
	full, err := a.InboundsFull(ctx, "")
	if err != nil {
		return nil, s.internal("inbounds", err)
	}
	out := make([]*adminv1.User, len(users))
	for i, u := range users {
		var via []adminv1.App
		for _, pid := range viaProtos[u.ID] {
			if p, ok := s.reg.Get(pid); ok {
				_, _, _, _, apps := clientApps(p)
				for _, app := range apps {
					if !slices.Contains(via, app) {
						via = append(via, app)
					}
				}
			}
		}
		slices.Sort(via)
		cur, isOnline := online[u.ID]
		var next int64
		if !NextReset(u.QuotaReset, u.PeriodStart).IsZero() {
			next = NextReset(u.QuotaReset, u.PeriodStart).Unix()
		}
		deviceCounts := devs[u.ID]
		out[i] = &adminv1.User{
			Id: u.ID, Name: u.Name, SubscriptionName: u.SubscriptionName, GroupId: u.GroupID, GroupName: u.GroupName, Status: statusProto[u.Status],
			Apps: &adminv1.AppToggles{Happ: u.AppHapp, Amnezia: u.AppAmnezia, Telegram: u.AppTelegram, Mistgate: new(!u.AppMistgateOff), TrustTunnel: new(u.AppTrustTunnel)}, Via: via,
			DevicesUsed: uint32(deviceCounts.Used), DevicesIdle: uint32(deviceCounts.Idle), DeviceLimit: uint32(u.DeviceLimit),
			UsedBytes: u.UsedBytes, QuotaBytes: u.QuotaBytes, QuotaReset: resetToProto[u.QuotaReset], NextResetUnix: next,
			ExpiresUnix: unixOrZero(u.ExpiresAt), LastSeenUnix: unixOrZero(u.LastSeenAt), Online: isOnline,
			SpeedLimitBps: u.SpeedLimitBps, DeviceSpeedLimitBps: u.DeviceSpeedLimitBps, Nodes: &adminv1.NodeSelection{All: u.AllNodes, NodeIds: u.NodeIDs},
			CreatedUnix: u.CreatedAt.Unix(), DnsPresetId: u.DNSPresetID, PageOpen: u.PageOpen,
		}
		effID, effName, src := dnsLookup.Resolve(u.DNSPresetID, u.GroupDNSPresetID)
		out[i].EffectiveDnsPresetId, out[i].EffectiveDnsPresetName, out[i].DnsSource = effID, effName, dns.Source(src).Proto()
		out[i].GroupColor = groups[u.GroupID].Color
		for _, g := range sortedExtraGroups(u, groups) {
			out[i].ExtraGroupIds, out[i].ExtraGroupNames, out[i].ExtraGroupColors = append(out[i].ExtraGroupIds, g.ID), append(out[i].ExtraGroupNames, g.Name), append(out[i].ExtraGroupColors, g.Color)
		}
		out[i].AccessHapp, out[i].AccessAmnezia, out[i].AccessTelegram, _ = s.accessOf(u, store.GroupsOf(u, groups), full)
		_, out[i].TelegramIssued = telegramKeys[u.ID]
		if isOnline {
			out[i].CurrentNodeId, out[i].CurrentNodeName = cur, nodeName[cur]
		}
	}
	return out, nil
}

// resolveNodes validates a node selection (nil = all nodes).
func (s *Service) resolveNodes(ctx context.Context, sel *adminv1.NodeSelection) (all bool, ids []string, err error) {
	if sel == nil || sel.All {
		return true, nil, nil
	}
	ids = slices.Compact(slices.Sorted(slices.Values(sel.NodeIds)))
	if len(ids) == 0 {
		return false, nil, invalid("select at least one node or all nodes")
	}
	have, err := s.st.Access().ExistingNodeIDs(ctx, ids)
	if err != nil {
		return false, nil, s.internal("nodes", err)
	}
	for _, id := range ids {
		if !have[id] {
			return false, nil, notFound("node " + id)
		}
	}
	return false, ids, nil
}

// subscriptionBase is the public subscription address of the moment.
func (s *Service) subscriptionBase() string {
	if s.cfg.SubscriptionBase != nil {
		return s.cfg.SubscriptionBase()
	}
	return s.cfg.SubscriptionBaseURL
}

func (s *Service) subscriptionURL(token string) (string, error) {
	base := strings.TrimRight(s.subscriptionBase(), "/")
	if base == "" {
		return "", coded(connect.CodeFailedPrecondition, "sub_address_missing")
	}
	return base + "/" + token, nil
}

// missingProtocols are the protocols the apps allow, a device gets one credential for, and that are not in have. A per-device
// protocol (AWG) is not among them: its credentials are issued on request, bound to one profile (AddAWGDevice, and
// lazily for the device of a Mihomo subscription).
func (s *Service) missingProtocols(happ, amnezia, telegram bool, have map[string]bool) []protocols.Protocol {
	var out []protocols.Protocol
	for _, p := range s.reg.List() {
		// A per-device protocol (AWG) is issued on request, and Telegram/TrustTunnel keys belong to the person: none go to a link device.
		if !have[p.ID()] && !protocols.IsPerDevice(p) && !isTelegram(p) && !isTrustTunnel(p) && protocols.AllowedForApps(p, appsOf(happ, amnezia, telegram, false)...) {
			out = append(out, p)
		}
	}
	return out
}

// newCred issues the credential of p for a device and seals its secret under the credential's id. The caller puts the owner on it
// (a key of the person is made before its device is stored).
func (s *Service) newCred(p protocols.Protocol, userID, deviceID string) (store.AccessCred, error) {
	iss, err := p.IssueCredential(protocols.IssueInput{UserID: userID, DeviceID: deviceID})
	if err != nil {
		return store.AccessCred{}, err
	}
	id := store.NewID("crd_")
	return store.AccessCred{ID: id, Protocol: p.ID(), SecretEnc: s.vault.Seal([]byte(iss.Secret), id), DataJSON: string(iss.NodeData)}, nil
}

// deviceCred is newCred for a device that exists.
func (s *Service) deviceCred(p protocols.Protocol, userID, deviceID string, now time.Time) (store.AccessCred, error) {
	cred, err := s.newCred(p, userID, deviceID)
	cred.DeviceID, cred.UserID, cred.CreatedAt = deviceID, userID, now
	return cred, err
}

// newCreds issues a credential for every protocol missingProtocols names.
func (s *Service) newCreds(userID, deviceID string, happ, amnezia, telegram bool, have map[string]bool) ([]store.AccessCred, error) {
	var out []store.AccessCred
	now := s.now()
	for _, p := range s.missingProtocols(happ, amnezia, telegram, have) {
		cred, err := s.deviceCred(p, userID, deviceID, now)
		if err != nil {
			return nil, err
		}
		out = append(out, cred)
	}
	return out, nil
}

// newEnrolledClientCreds adds the capability-gated Mistgate-only protocols' credentials to the link-app credentials. This method
// is called only for a device already authenticated by its client API key; a basic subscription fetch never reaches it.
func (s *Service) newEnrolledClientCreds(userID, deviceID string, happ, amnezia, telegram bool, have map[string]bool,
	caps []string, mistgateEnabled bool) ([]store.AccessCred, error) {
	out, err := s.newCreds(userID, deviceID, happ, amnezia, telegram, have)
	if err != nil {
		return out, err
	}
	for _, id := range s.mistgateWanted(caps, mistgateEnabled, have) {
		p, _ := s.reg.Get(id)
		cred, err := s.deviceCred(p, userID, deviceID, s.now())
		if err != nil {
			return nil, err
		}
		out = append(out, cred)
	}
	return out, nil
}

// mistgateOnly are the protocols that only the first-party app takes, each given to an enrolled device that announced "<id>=1" (and
// only while the person's Mistgate switch is on).
var mistgateOnly = []string{"trusttunnel", protocols.DNSTunnelID, protocols.MistID}

// mistgateWanted lists the Mistgate-only protocols this panel has, the app announced, and the device holds no credential of yet.
func (s *Service) mistgateWanted(caps []string, enabled bool, have map[string]bool) []string {
	if !enabled {
		return nil
	}
	var out []string
	for _, id := range mistgateOnly {
		if protocols.HasCapability(caps, id, "1") && !have[id] && s.mistgateConsumes(id) {
			out = append(out, id)
		}
	}
	return out
}

func (s *Service) CreateUser(ctx context.Context, req *connect.Request[adminv1.CreateUserRequest]) (*connect.Response[adminv1.CreateUserResponse], error) {
	m := req.Msg
	name, err := cleanName("user", m.Name)
	if err != nil {
		return nil, err
	}
	if m.GroupId == "" {
		return nil, invalid("group is required")
	}
	reset, err := resetFromProto(m.QuotaReset)
	if err != nil {
		return nil, err
	}
	limit := int(m.DeviceLimit)
	if limit == 0 {
		limit = defaultDeviceLimit
	}
	if limit < 1 || limit > 100 {
		return nil, invalid("device limit must be 1-100")
	}
	if m.TermDays > 36500 {
		return nil, invalid("term is too long")
	}
	happ, amnezia, telegram, mistgateOff, trustTunnel := true, true, false, false, false
	if m.Apps != nil {
		happ, amnezia, telegram, mistgateOff = m.Apps.Happ, m.Apps.Amnezia, m.Apps.Telegram, m.Apps.Mistgate != nil && !*m.Apps.Mistgate
		trustTunnel = m.Apps.TrustTunnel != nil && *m.Apps.TrustTunnel
	}
	if !happ && !amnezia {
		return nil, invalid("at least one of Happ and Amnezia must be on")
	}
	all, nodeIDs, err := s.resolveNodes(ctx, m.Nodes)
	if err != nil {
		return nil, err
	}
	if err := s.checkDNSPreset(ctx, m.DnsPresetId); err != nil {
		return nil, err
	}
	now := s.now()
	var expires time.Time
	if m.TermDays > 0 {
		expires = now.AddDate(0, 0, int(m.TermDays))
	}
	token, hash := newToken()
	url, err := s.subscriptionURL(token) // before anything is stored: no link, no user
	if err != nil {
		return nil, err
	}
	id := store.NewID("usr_")
	u := store.AccessUser{
		ID: id, Name: name, GroupID: m.GroupId, Status: ComputeStatus(false, expires, m.QuotaBytes, 0, now),
		AppHapp: happ, AppAmnezia: amnezia, AppTelegram: telegram, AppTrustTunnel: trustTunnel, AppMistgateOff: mistgateOff, AllNodes: all, NodeIDs: nodeIDs,
		QuotaBytes: m.QuotaBytes, QuotaReset: reset, PeriodStart: PeriodStart(reset, now), ExpiresAt: expires,
		DeviceLimit: limit, SpeedLimitBps: m.SpeedLimitBps, DeviceSpeedLimitBps: m.DeviceSpeedLimitBps, DNSPresetID: m.DnsPresetId,
		SubTokenHash: hash, SubTokenEnc: s.vault.Seal([]byte(token), id), CreatedAt: now,
	}
	// No link device yet: the first app that fetches the subscription makes its own, with its own credentials. The Telegram and
	// TrustTunnel keys are the person's own and are made with them when their switches are on.
	var keys []store.AccessKeyDevice
	if telegram {
		var dev store.AccessDevice
		var creds []store.AccessCred
		if dev, creds, err = s.telegramKeyForNewUser(id, now); err != nil {
			return nil, err
		}
		keys = append(keys, store.AccessKeyDevice{Device: dev, Creds: creds})
	}
	if trustTunnel && u.Status == StatusActive {
		key, keyErr := s.trustTunnelKeyForNewUser(id, now)
		if keyErr != nil {
			return nil, keyErr
		}
		keys = append(keys, key)
	}
	// Creating a person is not counted against a token's hourly limit of user changes: the limit is for what takes
	// access away or rewrites a person, and a billing script creates, extends and enables people all day.
	switch err := s.st.Access().CreateUserWithKeys(ctx, u, keys...); {
	case errors.Is(err, store.ErrAccessExists):
		return nil, coded(connect.CodeAlreadyExists, "name_taken")
	case errors.Is(err, store.ErrNotFound):
		return nil, notFound("group or node")
	case err != nil:
		return nil, s.internal("create user", err)
	}
	s.tokens.add([32]byte(hash))
	s.notify.StateChanged()
	s.audit(ctx, actor(ctx), "user_create", map[string]any{"user": id, "name": name})
	created, err := s.loadUsers(ctx, id)
	if err != nil {
		return nil, err
	}
	resp := &adminv1.CreateUserResponse{User: created[0]}
	// The link and the page password are the user's credentials: an API token (and MCP behind it) never gets them, the
	// owner copies them in the admin panel (GetSubscriptionLink, closed to tokens).
	if auth.PrincipalFrom(ctx).Token {
		return connect.NewResponse(resp), nil
	}
	if resp.PagePassword, _, err = s.pagePassword(ctx, token, 0, false); err != nil {
		return nil, err
	}
	resp.SubscriptionUrl = url
	return connect.NewResponse(resp), nil
}

func (s *Service) loadUsers(ctx context.Context, ids ...string) ([]*adminv1.User, error) {
	us, err := s.st.Access().UsersByIDs(ctx, ids)
	if err != nil {
		return nil, s.internal("load users", err)
	}
	return s.userProtos(ctx, us)
}

func (s *Service) ListUsers(ctx context.Context, req *connect.Request[adminv1.ListUsersRequest]) (*connect.Response[adminv1.ListUsersResponse], error) {
	m := req.Msg
	now := s.now()
	sortValue, _, err := listUsersInteger(m, "sort", 7)
	if err != nil || sortValue > uint64(store.AccessUserSortStatus) {
		return nil, invalid("unknown sort")
	}
	descending, _, err := listUsersInteger(m, "descending", 8)
	if err != nil {
		return nil, invalid("unknown sort")
	}
	q := store.AccessUserQuery{
		Query: strings.TrimSpace(m.Query), GroupID: m.GroupId, Sort: store.AccessUserSort(sortValue), Descending: descending != 0,
		Limit: int(m.PageSize), Offset: int(min(m.Offset, 100000)), Now: now, DeviceOnlineAfter: now.Add(-awgOnlineWindow),
	}
	if q.Limit == 0 {
		q.Limit = 50
	}
	q.Limit = min(q.Limit, 200)
	switch m.Filter {
	case adminv1.UserFilter_USER_FILTER_UNSPECIFIED:
	case adminv1.UserFilter_USER_FILTER_ONLINE:
		q.Filter = "online"
	case adminv1.UserFilter_USER_FILTER_EXPIRING:
		q.Filter = "expiring"
	case adminv1.UserFilter_USER_FILTER_OVER_QUOTA:
		q.Filter = "over_quota"
	case adminv1.UserFilter_USER_FILTER_OVER_DEVICE_LIMIT:
		q.Filter = "over_device_limit"
	case adminv1.UserFilter_USER_FILTER_TELEGRAM:
		q.Filter = "telegram"
	default:
		return nil, invalid("unknown filter")
	}
	for id := range s.online.OnlineUsers() {
		q.OnlineIDs = append(q.OnlineIDs, id)
	}
	for id := range s.online.OnlineDevices() {
		q.OnlineDeviceIDs = append(q.OnlineDeviceIDs, id)
	}
	if m.PageToken != "" {
		if q.Sort != store.AccessUserSortUnspecified && q.Sort != store.AccessUserSortName {
			return nil, invalid("page token requires name sort")
		}
		q.After, err = decodeUserListPageToken(m.PageToken, q.Descending)
		if errors.Is(err, errUserListPageTokenFormat) {
			return nil, invalid("bad page token")
		}
		if errors.Is(err, errUserListPageTokenDirection) {
			return nil, invalid("page token does not match name direction")
		}
	}
	users, more, counts, err := s.st.Access().ListUsers(ctx, q)
	if err != nil {
		return nil, s.internal("list users", err)
	}
	resp := &adminv1.ListUsersResponse{Counts: &adminv1.UserCounts{
		All: uint32(counts.All), Online: uint32(counts.Online), Expiring: uint32(counts.Expiring), OverQuota: uint32(counts.OverQuota),
		OverDeviceLimit: uint32(counts.OverDeviceLimit), Telegram: uint32(counts.Telegram),
	}}
	setListUserCountField(resp.Counts, "devices_used", 5, uint32(counts.DevicesUsed))
	setListUserCountField(resp.Counts, "devices_online", 6, uint32(counts.DevicesOnline))
	if resp.Users, err = s.userProtos(ctx, users); err != nil {
		return nil, err
	}
	if more && (q.Sort == store.AccessUserSortUnspecified || q.Sort == store.AccessUserSortName) {
		resp.NextPageToken = encodeUserListPageToken(users[len(users)-1].Name, q.Descending)
	}
	return connect.NewResponse(resp), nil
}

func (s *Service) GetUser(ctx context.Context, req *connect.Request[adminv1.GetUserRequest]) (*connect.Response[adminv1.GetUserResponse], error) {
	a := s.st.Access()
	u, err := a.User(ctx, req.Msg.UserId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound("user")
	} else if err != nil {
		return nil, s.internal("get user", err)
	}
	protos, err := s.userProtos(ctx, []store.AccessUser{u})
	if err != nil {
		return nil, err
	}
	resp := &adminv1.GetUserResponse{User: protos[0]}
	now := s.now()

	devs, err := a.Devices(ctx, u.ID, now)
	if err != nil {
		return nil, s.internal("devices", err)
	}
	awgDevs, err := a.AWGDevices(ctx, u.ID)
	if err != nil {
		return nil, s.internal("awg devices", err)
	}
	awgByID := map[string]store.AccessAWGDevice{}
	for _, d := range awgDevs {
		awgByID[d.ID] = d
	}
	lastOnline, err := a.DeviceLastOnline(ctx, u.ID)
	if err != nil {
		return nil, s.internal("devices last online", err)
	}
	onlineDevices := s.online.OnlineDevices()
	for _, d := range devs {
		if ad, ok := awgByID[d.ID]; ok {
			dev := s.deviceProto(ad)
			dev.UsedBytes = d.UsedBytes
			dev.Idle, dev.IdleSinceUnix = d.Idle, unixOrZero(d.IdleSinceAt)
			dev.LastOnlineUnix = unixOrZero(lastOnline[d.ID])
			resp.Devices = append(resp.Devices, dev)
			continue
		}
		kind := adminv1.DeviceKind_DEVICE_KIND_LINK
		switch {
		case d.Kind == store.DeviceKindKey && slices.Contains(d.Protocols, store.TrustTunnelProtocol):
			kind = adminv1.DeviceKind_DEVICE_KIND_KEY
		case d.Kind == store.DeviceKindKey: // not an AmneziaVPN or TrustTunnel key (those are above): the Telegram key
			kind = adminv1.DeviceKind_DEVICE_KIND_TELEGRAM_KEY
		case d.Implicit:
			kind = adminv1.DeviceKind_DEVICE_KIND_LINK_SHARED
		}
		nodes := onlineDevices[d.ID]
		resp.Devices = append(resp.Devices, &adminv1.Device{
			Id: d.ID, Platform: d.Platform, Model: d.Model, FirstSeenUnix: unixOrZero(d.FirstSeenAt), LastSeenUnix: unixOrZero(d.LastSeenAt),
			Online: len(nodes) > 0, Protocols: d.Protocols, Kind: kind, OsVersion: d.OSVersion, Client: d.Client, UsedBytes: d.UsedBytes,
			OnlineNodeIds: nodes, Fingerprint: d.Fingerprint, Idle: d.Idle, IdleSinceUnix: unixOrZero(d.IdleSinceAt), LastOnlineUnix: unixOrZero(lastOnline[d.ID]),
			AppNotify: d.AppNotify, Enrolled: len(d.KeyHash) > 0, EnrolLinkStale: len(d.KeyHash) > 0 && !bytes.Equal(d.EnrolTokenHash, u.SubTokenHash),
		})
	}

	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	from := today.AddDate(0, 0, -13)
	daily, err := a.DailyTraffic(ctx, u.ID, from)
	if err != nil {
		return nil, s.internal("daily traffic", err)
	}
	for d := from; !d.After(today); d = d.AddDate(0, 0, 1) {
		resp.DailyTraffic = append(resp.DailyTraffic, &adminv1.DayTraffic{DayUnix: d.Unix(), Bytes: daily[d.Unix()]})
	}
	nt, err := a.NodeTraffic(ctx, u.ID, u.PeriodStart)
	if err != nil {
		return nil, s.internal("node traffic", err)
	}
	for _, t := range nt {
		resp.NodeTraffic = append(resp.NodeTraffic, &adminv1.NodeTraffic{NodeId: t.NodeID, NodeName: t.NodeName, Protocol: t.Protocol, Bytes: t.Bytes})
	}

	gs, err := a.UserGroups(ctx, u)
	if err != nil {
		return nil, s.internal("group", err)
	}
	profs, err := a.Profiles(ctx)
	if err != nil {
		return nil, s.internal("profiles", err)
	}
	for _, p := range profs {
		if gs.Holds(p.ID) {
			ref := &adminv1.ProfileRef{Id: p.ID, Name: p.Name, Protocol: p.Protocol, AwgVersion: protocols.AWGVersion(p.Protocol, []byte(p.SettingsJSON))}
			if proto, ok := s.reg.Get(p.Protocol); ok {
				if merged, err := s.mergedSettings(p); err == nil { // the formats are a hint: a profile that will not open still shows
					ref.Formats = s.profileFormats(proto, merged)
				}
			}
			resp.Profiles = append(resp.Profiles, ref)
		}
	}

	nodes, err := a.Nodes(ctx)
	if err != nil {
		return nil, s.internal("nodes", err)
	}
	full, err := a.InboundsFull(ctx, "")
	if err != nil {
		return nil, s.internal("inbounds", err)
	}
	s.markLeftOut(ctx, u, gs, full, devs, resp.Devices)
	// Only plain WireGuard keys: no notice goes to the person about them, so the owner sees here that the file on the device has an old DNS or an old list of Russian services.
	if wgDevs := slices.DeleteFunc(awgDevs, func(d store.AccessAWGDevice) bool { return !wireGuard(d.ProfileSettingsJSON) }); len(wgDevs) > 0 {
		s.markDNSStale(u, gs, full, s.newNodeDNS(ctx, u.ID), wgDevs)
		for _, d := range resp.Devices {
			if i := slices.IndexFunc(wgDevs, func(w store.AccessAWGDevice) bool { return w.ID == d.Id }); i >= 0 {
				d.DnsStale, d.RouteStale = len(wgDevs[i].DNSStale) > 0, wgDevs[i].RouteStale
			}
		}
	}
	var relayed map[string]bool // the nodes a relay of the person leads to, by the rule of their subscription; nil = not known
	if auth.SeesRelays(ctx) {
		if relays, err := s.st.RelayLinks(ctx, store.RelayFilter{EnabledOnly: true}); err != nil {
			s.log.Error("access: relays of a person", "code", "person_relays_unread", "err", err)
		} else {
			relayed = map[string]bool{}
			for _, format := range []plugin.ClientFormat{plugin.FormatMistgate, plugin.FormatTTLink} {
				for _, links := range s.subRelays(relays, full, gs, u, format) {
					relayed[links[0].ExitNodeID] = true
				}
			}
		}
	}
	for _, n := range nodes {
		na := &adminv1.NodeAccess{
			NodeId: n.ID, NodeName: n.Name, CountryCode: n.CountryCode, Location: n.Location, Provider: n.Provider,
			Selected: u.AllNodes || slices.Contains(u.NodeIDs, n.ID),
		}
		for _, f := range full {
			if f.Node.ID != n.ID || !f.Inbound.Enabled {
				continue
			}
			shown := protocols.ShownAs(f.Profile.Protocol, []byte(f.Profile.SettingsJSON))
			if !slices.Contains(na.NodeProtocols, shown) {
				na.NodeProtocols = append(na.NodeProtocols, shown)
			}
			if gs.Gives(f.Profile.ID, n.ID) && (s.allowed(f.Profile.Protocol, u.AppHapp, u.AppAmnezia, u.AppTelegram, u.AppTrustTunnel) || !u.AppMistgateOff && s.mistgateConsumes(f.Profile.Protocol)) {
				if !slices.Contains(na.Protocols, shown) {
					na.Protocols = append(na.Protocols, shown)
				}
				na.ProfileIds = append(na.ProfileIds, f.Profile.ID)
			}
		}
		if relayed != nil {
			given := relayed[n.ID]
			na.Relayed = &given
		}
		resp.NodeAccess = append(resp.NodeAccess, na)
	}
	blocked, err := a.BlockedDevices(ctx, u.ID)
	if err != nil {
		return nil, s.internal("blocked devices", err)
	}
	for _, b := range blocked {
		resp.BlockedDevices = append(resp.BlockedDevices, &adminv1.BlockedDevice{
			Id: b.ID, Platform: b.Platform, Model: b.Model, Client: b.Client, BlockedUnix: b.BlockedAt.Unix(), Fingerprint: b.Fingerprint,
		})
	}
	// A subscription device holds a credential for every protocol the apps allow (newCreds), a group that gives none
	// included. It lists only the protocols the person has servers for: the group's, on the nodes they use.
	has := map[string]bool{}
	for _, na := range resp.NodeAccess {
		for _, p := range na.Protocols {
			has[p] = has[p] || na.Selected
		}
	}
	for _, d := range resp.Devices {
		if d.AwgProfileId == "" {
			d.Protocols = slices.DeleteFunc(slices.Clone(d.Protocols), func(p string) bool { return !has[p] })
		}
	}
	return connect.NewResponse(resp), nil
}

// takeBackKey revokes a key that UpdateUser made just before its write was refused. The stored switch is read again first: a
// concurrent update may have switched the app on in the meantime and now holds the same key.
func (s *Service) takeBackKey(ctx context.Context, by, userID string, made bool, appOn func(store.AccessUser) bool, revoke func(context.Context, string, string) error) {
	if !made {
		return
	}
	if current, err := s.st.Access().User(ctx, userID); err == nil && appOn(current) {
		return
	}
	_ = revoke(ctx, by, userID)
}

func (s *Service) UpdateUser(ctx context.Context, req *connect.Request[adminv1.UpdateUserRequest]) (*connect.Response[adminv1.UpdateUserResponse], error) {
	m := req.Msg
	a := s.st.Access()
	old, err := a.User(ctx, m.UserId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound("user")
	} else if err != nil {
		return nil, s.internal("get user", err)
	}
	u := old
	u.NodeIDs = slices.Clone(old.NodeIDs)
	now := s.now()
	setNodes := false
	if m.Name != nil {
		if u.Name, err = cleanName("user", *m.Name); err != nil {
			return nil, err
		}
	}
	if m.SubscriptionName != nil {
		if u.SubscriptionName, err = cleanSubscriptionName(*m.SubscriptionName); err != nil {
			return nil, err
		}
	}
	if m.GroupId != nil {
		if *m.GroupId == "" {
			return nil, invalid("group is required")
		}
		u.GroupID = *m.GroupId
	}
	change, nextExtra, err := groupChangeOf(old, u.GroupID, m.AddGroupIds, m.RemoveGroupIds)
	if err != nil {
		return nil, err
	}
	if m.QuotaBytes != nil {
		u.QuotaBytes = *m.QuotaBytes
	}
	if m.QuotaReset != nil {
		if *m.QuotaReset == adminv1.QuotaReset_QUOTA_RESET_UNSPECIFIED {
			return nil, invalid("unknown quota reset")
		}
		if u.QuotaReset, err = resetFromProto(*m.QuotaReset); err != nil {
			return nil, err
		}
		if u.QuotaReset != old.QuotaReset {
			u.PeriodStart = PeriodStart(u.QuotaReset, now)
		}
	}
	if m.ExpiresUnix != nil {
		u.ExpiresAt = timeOrZero(*m.ExpiresUnix)
	}
	if m.DeviceLimit != nil {
		if *m.DeviceLimit < 1 || *m.DeviceLimit > 100 {
			return nil, invalid("device limit must be 1-100")
		}
		u.DeviceLimit = int(*m.DeviceLimit)
	}
	if m.Apps != nil {
		u.AppHapp, u.AppAmnezia, u.AppTelegram = m.Apps.Happ, m.Apps.Amnezia, m.Apps.Telegram
		if m.Apps.TrustTunnel != nil { // absent: the switch stays as it was (an older client does not know it)
			u.AppTrustTunnel = *m.Apps.TrustTunnel
		}
		if m.Apps.Mistgate != nil { // absent: the switch stays as it was (an older client does not know it)
			u.AppMistgateOff = !*m.Apps.Mistgate
		}
		if !u.AppHapp && !u.AppAmnezia {
			return nil, invalid("at least one of Happ and Amnezia must be on")
		}
	}
	if m.Nodes != nil {
		var nodeIDs []string
		if u.AllNodes, nodeIDs, err = s.resolveNodes(ctx, m.Nodes); err != nil {
			return nil, err
		}
		if !u.AllNodes {
			u.NodeIDs = nodeIDs
			setNodes = true
		}
	}
	if m.SpeedLimitBps != nil {
		u.SpeedLimitBps = *m.SpeedLimitBps
	}
	if m.DeviceSpeedLimitBps != nil {
		u.DeviceSpeedLimitBps = *m.DeviceSpeedLimitBps
	}
	if m.DnsPresetId != nil {
		if err := s.checkDNSPreset(ctx, *m.DnsPresetId); err != nil {
			return nil, err
		}
		u.DNSPresetID = *m.DnsPresetId // DNS is client-side (the subscription): no state push for the nodes
	}
	pageAction, err := pagePasswordAction(m.PagePasswordAction, old)
	if err != nil {
		return nil, err
	}
	u.Status = ComputeStatus(u.Disabled, u.ExpiresAt, u.QuotaBytes, u.UsedBytes, now)
	u.ExtraGroupIDs = nextExtra
	groupsChanged := u.GroupID != old.GroupID || !slices.Equal(old.ExtraGroupIDs, nextExtra)
	var impact *adminv1.AccessImpact
	if groupsChanged || len(change.Add)+len(change.Remove) > 0 { // an unknown group is NOT_FOUND on a dry run too
		if impact, err = s.userGroupsImpact(ctx, old, u); err != nil {
			return nil, err
		}
	}
	if m.DryRun {
		users, err := s.loadUsers(ctx, old.ID)
		if err != nil {
			return nil, err
		}
		return connect.NewResponse(&adminv1.UpdateUserResponse{User: users[0], Impact: impact}), nil
	}
	asked := 0
	if userUpdateChanges(old, u) || groupsChanged || pageAction != "" {
		asked = 1
	}
	reservation, err := s.reserveTokenUserChanges(ctx, adminv1connect.UserServiceUpdateUserProcedure, asked)
	if err != nil {
		return nil, err
	}
	defer reservation.finish()
	// The keys of the apps this update switches on are made before it writes (a person with the app on and no key has no link), and
	// taken back when the write is refused or a later key is.
	var telegramKeyMade, trustTunnelKeyMade bool
	takeBackKeys := func() {
		s.takeBackKey(ctx, actor(ctx), u.ID, telegramKeyMade, func(p store.AccessUser) bool { return p.AppTelegram }, s.revokeTelegramKey)
		s.takeBackKey(ctx, actor(ctx), u.ID, trustTunnelKeyMade, func(p store.AccessUser) bool { return p.AppTrustTunnel }, s.revokeTrustTunnelKey)
	}
	if u.AppTelegram && !old.AppTelegram {
		if telegramKeyMade, err = s.issueTelegramKey(ctx, actor(ctx), u); err != nil {
			return nil, err
		}
	}
	// With the switch whatever the person's status: nothing makes the key when an ended term is extended later, and the nodes take the
	// keys of active people only.
	if u.AppTrustTunnel && (!old.AppTrustTunnel || u.Status == StatusActive && old.Status != StatusActive) {
		if trustTunnelKeyMade, err = s.issueTrustTunnelKey(ctx, actor(ctx), u); err != nil {
			takeBackKeys()
			return nil, err
		}
	}
	// A request that asks for nothing but the page password does not rewrite the row from the values read above (a change made in
	// between would be lost): the password is one statement of its own, below.
	if changedUserFields(m) != "page_password" {
		err = a.UpdateUser(ctx, u, old, setNodes, change)
	}
	switch {
	case errors.Is(err, store.ErrAccessVersion): // the person changed after the read above (switched off, extended, edited): nothing is written over it
		takeBackKeys()
		return nil, coded(connect.CodeAborted, "stale_user")
	case errors.Is(err, store.ErrAccessExists):
		takeBackKeys()
		return nil, coded(connect.CodeAlreadyExists, "name_taken")
	case errors.Is(err, store.ErrNotFound):
		takeBackKeys()
		return nil, notFound("user, group or node")
	case err != nil:
		takeBackKeys()
		return nil, s.internal("update user", err)
	}
	// The status comes from the row as it is now: traffic or a reset may have landed since the read above. The edit is saved, so
	// a failure here does not fail the call; the sweep does it within a minute anyway.
	if err := s.Recompute(context.WithoutCancel(ctx), []string{u.ID}); err != nil {
		s.log.Error("access: recompute after an edit", "code", "edit_recompute_failed", "err", err)
	}
	if pageAction != "" {
		if _, err := a.SetPagePassword(ctx, u.ID, pageAction); errors.Is(err, store.ErrNotFound) {
			return nil, notFound("user")
		} else if err != nil {
			return nil, s.internal("set page password", err)
		}
	}
	reservation.markTouched(asked)
	if !u.AppTelegram && old.AppTelegram {
		if err := s.revokeTelegramKey(ctx, actor(ctx), u.ID); err != nil {
			return nil, err
		}
	}
	if !u.AppTrustTunnel && old.AppTrustTunnel {
		if err := s.revokeTrustTunnelKey(ctx, actor(ctx), u.ID); err != nil {
			return nil, err
		}
	}
	// No other credentials are issued here: a device gets the ones its apps allow when it fetches the subscription.
	if groupsChanged || u.AppHapp != old.AppHapp || u.AppAmnezia != old.AppAmnezia || u.AppTelegram != old.AppTelegram || u.AppTrustTunnel != old.AppTrustTunnel || u.AppMistgateOff != old.AppMistgateOff ||
		u.AllNodes != old.AllNodes || !slices.Equal(u.NodeIDs, old.NodeIDs) || u.SpeedLimitBps != old.SpeedLimitBps ||
		u.DeviceSpeedLimitBps != old.DeviceSpeedLimitBps || u.DeviceLimit != old.DeviceLimit || !u.ExpiresAt.Equal(old.ExpiresAt) {
		s.notify.StateChanged()
	}
	fields := map[string]any{"user": u.ID, "name": u.Name, "fields": changedUserFields(m)}
	if added, removed := idsDiff(old.ExtraGroupIDs, nextExtra); len(added)+len(removed) > 0 { // what the person's extra groups really did
		fields["groups_added"], fields["groups_removed"] = strings.Join(added, ","), strings.Join(removed, ",")
	}
	if pageAction != "" { // the word of what was done; the password is computed and never written anywhere
		fields["page_password"] = map[string]string{store.PagePassChange: "changed", store.PagePassRemove: "removed", store.PagePassRestore: "restored"}[pageAction]
	}
	s.audit(ctx, actor(ctx), "user_update", fields)
	users, err := s.loadUsers(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.UpdateUserResponse{User: users[0], Impact: impact}), nil
}

// maxUserGroups is how many groups one person may be in, the main one counted. A check at the edge of what the API takes, not a
// setting: a person's subscription and desired state read every one of their groups.
const maxUserGroups = 16

// groupChangeOf validates the group part of an update and works out the person's next extra groups. main is the main group
// after the request (the request's group_id, or the stored one). The extra groups are the stored ones, plus add, minus remove,
// without main: the old main group stays only when add names it. Errors are INVALID_ARGUMENT group_in_both, main_group and
// too_many_groups. The returned change is what the store applies as deltas (ids sorted, without repeats).
func groupChangeOf(old store.AccessUser, main string, add, remove []string) (store.AccessGroupChange, []string, error) {
	add, remove = slices.Compact(slices.Sorted(slices.Values(add))), slices.Compact(slices.Sorted(slices.Values(remove)))
	if len(add) > 0 && add[0] == "" || len(remove) > 0 && remove[0] == "" {
		return store.AccessGroupChange{}, nil, invalid("group id is empty")
	}
	if len(add)+len(remove) > 2*maxUserGroups {
		return store.AccessGroupChange{}, nil, coded(connect.CodeInvalidArgument, "too_many_groups")
	}
	for _, id := range add {
		if slices.Contains(remove, id) {
			return store.AccessGroupChange{}, nil, coded(connect.CodeInvalidArgument, "group_in_both", "group", id)
		}
	}
	if slices.Contains(remove, main) {
		return store.AccessGroupChange{}, nil, coded(connect.CodeInvalidArgument, "main_group", "group", main)
	}
	next := slices.Clone(old.ExtraGroupIDs)
	next = append(next, add...)
	next = slices.DeleteFunc(next, func(id string) bool { return id == main || slices.Contains(remove, id) })
	slices.Sort(next)
	next = slices.Compact(next)
	if 1+len(next) > maxUserGroups {
		return store.AccessGroupChange{}, nil, coded(connect.CodeInvalidArgument, "too_many_groups")
	}
	return store.AccessGroupChange{Add: add, Remove: remove}, next, nil
}

// idsDiff is the ids that are in next and not in old (added) and the other way round (removed).
func idsDiff(old, next []string) (added, removed []string) {
	for _, id := range next {
		if !slices.Contains(old, id) {
			added = append(added, id)
		}
	}
	for _, id := range old {
		if !slices.Contains(next, id) {
			removed = append(removed, id)
		}
	}
	return added, removed
}

// sortedExtraGroups are the person's extra groups that exist (by the map of all groups), ordered by name.
func sortedExtraGroups(u store.AccessUser, byID map[string]store.AccessGroup) []store.AccessGroup {
	var out []store.AccessGroup
	for _, id := range u.ExtraGroupIDs {
		if g, ok := byID[id]; ok {
			out = append(out, g)
		}
	}
	slices.SortFunc(out, func(a, b store.AccessGroup) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// userGroupsImpact is what a person's change of groups (the main group and the extra ones, as in `to`: GroupID and ExtraGroupIDs)
// does to their profiles, AmneziaVPN keys and nodes: all their groups before against all after. Profiles by the union of what
// the groups hold (for one group each side this is the plain profile impact); nodes by pairs (profile, node) on live inbounds
// within the person's own node choice (to.AllNodes, to.NodeIDs), so a group with the same profiles but another set of nodes
// shows as a change. NOT_FOUND "group" for an id that does not exist. Nil when nothing changes.
func (s *Service) userGroupsImpact(ctx context.Context, from, to store.AccessUser) (*adminv1.AccessImpact, error) {
	a := s.st.Access()
	all, err := a.Groups(ctx)
	if err != nil {
		return nil, s.internal("group", err)
	}
	byID := make(map[string]store.AccessGroup, len(all))
	for _, g := range all {
		byID[g.ID] = g
	}
	for _, id := range append([]string{to.GroupID}, to.ExtraGroupIDs...) {
		if _, ok := byID[id]; !ok {
			return nil, notFound("group")
		}
	}
	before, after := store.GroupsOf(from, byID), store.GroupsOf(to, byID)
	awg, err := a.AWGDevicesPerProfile(ctx, "", from.ID)
	if err != nil {
		return nil, s.internal("awg devices", err)
	}
	imp, err := s.impactOf(ctx, before.ProfileIDs(), after.ProfileIDs(), 1, awg)
	if err != nil {
		return nil, err
	}
	full, err := a.InboundsFull(ctx, "")
	if err != nil {
		return nil, s.internal("inbounds", err)
	}
	gets := func(gs store.AccessGroups) map[string]bool {
		out := map[string]bool{}
		for _, f := range full {
			if liveInbound(f) && gs.Gives(f.Profile.ID, f.Node.ID) && (to.AllNodes || slices.Contains(to.NodeIDs, f.Node.ID)) {
				out[f.Node.ID] = true
			}
		}
		return out
	}
	was, will := gets(before), gets(after)
	var gained, lost []string
	for id := range will {
		if !was[id] {
			gained = append(gained, id)
		}
	}
	for id := range was {
		if !will[id] {
			lost = append(lost, id)
		}
	}
	if len(gained)+len(lost) == 0 {
		return imp, nil
	}
	if imp == nil {
		imp = &adminv1.AccessImpact{Users: 1}
	}
	slices.Sort(gained)
	slices.Sort(lost)
	imp.GainedNodeIds, imp.LostNodeIds = gained, lost
	return imp, nil
}

func checkIDs(ids []string) error {
	if len(ids) == 0 {
		return invalid("no users given")
	}
	if len(ids) > maxBulk {
		return invalid("too many users at once (max %d)", maxBulk)
	}
	return nil
}

func (s *Service) SetUsersEnabled(ctx context.Context, req *connect.Request[adminv1.SetUsersEnabledRequest]) (*connect.Response[adminv1.SetUsersEnabledResponse], error) {
	if err := checkIDs(req.Msg.UserIds); err != nil {
		return nil, err
	}
	usersBefore, err := s.st.Access().UsersByIDs(ctx, req.Msg.UserIds)
	if err != nil {
		return nil, s.internal("load users to update", err)
	}
	// Only disabling counts against a token's hourly limit, and only the people it really disables: enabling gives
	// access back, and repeating a call changes nobody.
	asked := 0
	if !req.Msg.Enabled {
		for _, u := range usersBefore {
			if !u.Disabled {
				asked++
			}
		}
	}
	reservation, err := s.reserveTokenUserChanges(ctx, adminv1connect.UserServiceSetUsersEnabledProcedure, asked)
	if err != nil {
		return nil, err
	}
	defer reservation.finish()
	if err := s.st.Access().SetUsersDisabled(ctx, req.Msg.UserIds, !req.Msg.Enabled); err != nil {
		return nil, s.internal("set disabled", err)
	}
	reservation.markTouched(asked)
	// The switch is written: a caller that hangs up now must not leave a person who was switched off connected until the sweep.
	ctx = context.WithoutCancel(ctx)
	if err := s.Recompute(ctx, req.Msg.UserIds); err != nil {
		return nil, s.internal("recompute", err)
	}
	users, err := s.loadUsers(ctx, req.Msg.UserIds...)
	if err != nil {
		return nil, err
	}
	action := map[bool]string{true: "users_enable", false: "users_disable"}[req.Msg.Enabled]
	s.audit(ctx, actor(ctx), action, usersParams(users))
	return connect.NewResponse(&adminv1.SetUsersEnabledResponse{Users: users}), nil
}

// ExtendUsers moves the term end to max(now, current) + days. Users without a term end are left alone:
// extending "forever" would silently put an end date on them. All of them are extended or none, so a caller that got an error
// may repeat the call.
func (s *Service) ExtendUsers(ctx context.Context, req *connect.Request[adminv1.ExtendUsersRequest]) (*connect.Response[adminv1.ExtendUsersResponse], error) {
	m := req.Msg
	if err := checkIDs(m.UserIds); err != nil {
		return nil, err
	}
	if m.Days < 1 || m.Days > 36500 {
		return nil, invalid("days must be 1-36500")
	}
	a := s.st.Access()
	us, err := a.UsersByIDs(ctx, m.UserIds)
	if err != nil {
		return nil, s.internal("load users", err)
	}
	// Extending is not counted against a token's hourly limit of user changes: it only gives people more time.
	n, err := a.ExtendUsers(ctx, m.UserIds, s.now(), int(m.Days))
	if err != nil {
		return nil, s.internal("extend", err)
	}
	// The new terms are written: nothing below fails the call, or a repeat would add the days again.
	ctx = context.WithoutCancel(ctx)
	if n > 0 {
		s.notify.StateChanged()
	}
	names := make([]string, len(us))
	for i, u := range us {
		names[i] = u.Name
	}
	s.audit(ctx, actor(ctx), "users_extend", map[string]any{"count": len(us), "names": nameList(names), "days": m.Days})
	if err := s.Recompute(ctx, m.UserIds); err != nil { // a quota period that is due; the sweep does it within a minute anyway
		s.log.Error("access: recompute after an extension", "code", "extend_recompute_failed", "err", err)
	}
	users, err := s.loadUsers(ctx, m.UserIds...)
	if err != nil {
		s.log.Error("access: read the people after an extension", "code", "extend_read_failed", "err", err)
	}
	return connect.NewResponse(&adminv1.ExtendUsersResponse{Users: users}), nil
}

// maxUsersNodes is how many people one SetUsersNodes call changes, and maxNodesAsked how many nodes it names.
const (
	maxUsersNodes = 500
	maxNodesAsked = 200
)

// SetUsersNodes chooses nodes for many people at once. all keeps the own list (switching all off later gives it back); add and remove
// change the own list of people who do not use all nodes and report the others as skipped. The whole call is one write, and the
// nodes hear the new desired state through the same notice UpdateUser sends. The people it really changes count against a token's
// hourly limit of user changes.
func (s *Service) SetUsersNodes(ctx context.Context, req *connect.Request[adminv1.SetUsersNodesRequest]) (*connect.Response[adminv1.SetUsersNodesResponse], error) {
	m := req.Msg
	ids := slices.Compact(slices.Sorted(slices.Values(m.UserIds)))
	if len(ids) == 0 || len(ids) > maxUsersNodes {
		return nil, invalid("give 1 to %d people", maxUsersNodes)
	}
	add, remove := slices.Compact(slices.Sorted(slices.Values(m.AddNodeIds))), slices.Compact(slices.Sorted(slices.Values(m.RemoveNodeIds)))
	asks := 0
	for _, on := range []bool{m.All, len(add) > 0, len(remove) > 0} {
		if on {
			asks++
		}
	}
	if asks != 1 || len(add) > 0 && add[0] == "" || len(remove) > 0 && remove[0] == "" || len(add)+len(remove) > maxNodesAsked {
		return nil, invalid("give exactly one of all, add_node_ids and remove_node_ids (at most %d nodes)", maxNodesAsked)
	}
	for i, list := range [][]string{add, remove} {
		for _, id := range list {
			switch n, err := s.st.Node(ctx, id); {
			case errors.Is(err, store.ErrNotFound):
				return nil, notFound("node " + id)
			case err != nil:
				return nil, s.internal("node", err)
			case i == 0 && n.State == "retired": // a retired node can still be taken out of lists, never put into one
				return nil, coded(connect.CodeFailedPrecondition, "node_retired")
			}
		}
	}
	a := s.st.Access()
	before, err := a.UsersByIDs(ctx, ids)
	if err != nil {
		return nil, s.internal("load users", err)
	}
	if len(before) != len(ids) {
		return nil, notFound("user")
	}
	var changeIDs []string // the people the call writes: the others are skipped, with the reason
	var skipped []*adminv1.SetUsersNodesSkipped
	for _, u := range before {
		reason := ""
		switch {
		case m.All && u.AllNodes:
			reason = "unchanged"
		case !m.All && u.AllNodes:
			reason = "all_nodes"
		case len(add) > 0 && !slices.ContainsFunc(add, func(id string) bool { return !slices.Contains(u.NodeIDs, id) }),
			len(remove) > 0 && !slices.ContainsFunc(remove, func(id string) bool { return slices.Contains(u.NodeIDs, id) }):
			reason = "unchanged"
		case len(remove) > 0 && !slices.ContainsFunc(u.NodeIDs, func(id string) bool { return !slices.Contains(remove, id) }):
			reason = "last_node" // the list would be empty, and a person with no node gets nothing: UpdateUser refuses an empty list too
		}
		if reason != "" {
			skipped = append(skipped, &adminv1.SetUsersNodesSkipped{UserId: u.ID, Reason: reason})
		} else {
			changeIDs = append(changeIDs, u.ID)
		}
	}
	changed := len(changeIDs)
	reservation, err := s.reserveTokenUserChanges(ctx, adminv1connect.UserServiceSetUsersNodesProcedure, changed)
	if err != nil {
		return nil, err
	}
	defer reservation.finish()
	if changed > 0 {
		switch err := a.SetUsersNodes(ctx, changeIDs, m.All, add, remove); {
		case errors.Is(err, store.ErrNotFound):
			return nil, notFound("node")
		case err != nil:
			return nil, s.internal("set users nodes", err)
		}
	}
	reservation.markTouched(changed)
	if changed > 0 {
		s.notify.StateChanged()
	}
	users, err := s.loadUsers(ctx, ids...)
	if err != nil {
		return nil, err
	}
	p := usersParams(users)
	p["changed"] = changed
	switch {
	case m.All:
		p["mode"] = "all"
	case len(add) > 0:
		p["mode"], p["nodes"] = "add", strings.Join(add, ",")
	default:
		p["mode"], p["nodes"] = "remove", strings.Join(remove, ",")
	}
	s.audit(ctx, actor(ctx), "users_nodes_set", p)
	return connect.NewResponse(&adminv1.SetUsersNodesResponse{Users: users, Skipped: skipped}), nil
}

// ResetUserTraffic zeroes used_bytes of the current period. The period start (so the next reset) and the traffic
// history stay; the status is recomputed from current data, which lifts LIMITED, and the nodes are notified after a reset.
func (s *Service) ResetUserTraffic(ctx context.Context, req *connect.Request[adminv1.ResetUserTrafficRequest]) (*connect.Response[adminv1.ResetUserTrafficResponse], error) {
	m := req.Msg
	if err := checkIDs(m.UserIds); err != nil {
		return nil, err
	}
	a := s.st.Access()
	us, err := a.UsersByIDs(ctx, m.UserIds)
	if err != nil {
		return nil, s.internal("load users", err)
	}
	if len(us) == 0 {
		return nil, notFound("user")
	}
	now := s.now()
	asked := 0
	for _, u := range us {
		status := ComputeStatus(u.Disabled, u.ExpiresAt, u.QuotaBytes, 0, now)
		if u.UsedBytes > 0 || status != u.Status {
			asked++
		}
	}
	reservation, err := s.reserveTokenUserChanges(ctx, adminv1connect.UserServiceResetUserTrafficProcedure, asked)
	if err != nil {
		return nil, err
	}
	defer reservation.finish()
	reset := false
	ids := make([]string, 0, len(us))
	for _, u := range us {
		status := ComputeStatus(u.Disabled, u.ExpiresAt, u.QuotaBytes, 0, now)
		if u.UsedBytes > 0 || status != u.Status {
			if err := a.ResetUserTraffic(ctx, u.ID, status); err != nil {
				if reset { // the people before this one are changed already, and the sweep would see nothing to tell
					s.notify.StateChanged()
				}
				return nil, s.internal("reset traffic", err)
			}
			reservation.markTouched(1)
			reset = true
		}
		ids = append(ids, u.ID)
		s.audit(ctx, actor(ctx), "user_reset_traffic", map[string]any{"user": u.ID, "was_bytes": u.UsedBytes})
	}
	changed, refreshed, err := s.recompute(ctx, ids)
	if reset || changed > 0 || refreshed && err != nil {
		s.notify.StateChanged()
	}
	if err != nil {
		return nil, s.internal("recompute", err)
	}
	users, err := s.loadUsers(ctx, ids...)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.ResetUserTrafficResponse{Users: users}), nil
}

// usersParams are the audit params of a bulk change: how many users and the first names.
func usersParams(users []*adminv1.User) map[string]any {
	names := make([]string, len(users))
	for i, u := range users {
		names[i] = u.Name
	}
	return map[string]any{"count": len(users), "names": nameList(names)}
}

// nameList is "Marina, Oleg, Lena" for the audit log: the first five names, then "…".
func nameList(names []string) string {
	if len(names) > 5 {
		return strings.Join(names[:5], ", ") + ", …"
	}
	return strings.Join(names, ", ")
}

// changedUserFields names what an UpdateUser request sets, for the audit row.
func changedUserFields(m *adminv1.UpdateUserRequest) string {
	var f []string
	for _, x := range []struct {
		set  bool
		name string
	}{
		{m.Name != nil, "name"}, {m.GroupId != nil, "group"}, {len(m.AddGroupIds)+len(m.RemoveGroupIds) > 0, "groups"}, {m.QuotaBytes != nil, "quota"}, {m.QuotaReset != nil, "quota_reset"},
		{m.ExpiresUnix != nil, "expires"}, {m.DeviceLimit != nil, "device_limit"}, {m.Apps != nil, "apps"}, {m.Apps != nil && m.Apps.Mistgate != nil, "app_mistgate"},
		{m.Apps != nil && m.Apps.TrustTunnel != nil, "app_trusttunnel"}, {m.Nodes != nil, "nodes"},
		{m.SpeedLimitBps != nil, "speed_limit"}, {m.DeviceSpeedLimitBps != nil, "device_speed_limit"}, {m.DnsPresetId != nil, "dns"}, {m.SubscriptionName != nil, "subscription_name"},
		{m.PagePasswordAction != adminv1.PagePasswordAction_PAGE_PASSWORD_ACTION_UNSPECIFIED, "page_password"},
	} {
		if x.set {
			f = append(f, x.name)
		}
	}
	return strings.Join(f, ",")
}

// pagePasswordAction is the store's word for what a request does to the page password of a person ("" for nothing: no action asked,
// or one that changes nothing, like removing a password that is removed). Changing a removed password is refused: there is none to
// change, and "restore" is what brings one back.
func pagePasswordAction(a adminv1.PagePasswordAction, old store.AccessUser) (string, error) {
	switch a {
	case adminv1.PagePasswordAction_PAGE_PASSWORD_ACTION_UNSPECIFIED:
		return "", nil
	case adminv1.PagePasswordAction_PAGE_PASSWORD_ACTION_CHANGE:
		if old.PageOpen {
			return "", coded(connect.CodeFailedPrecondition, "page_password_removed")
		}
		return store.PagePassChange, nil
	case adminv1.PagePasswordAction_PAGE_PASSWORD_ACTION_REMOVE:
		if old.PageOpen {
			return "", nil
		}
		return store.PagePassRemove, nil
	case adminv1.PagePasswordAction_PAGE_PASSWORD_ACTION_RESTORE:
		if !old.PageOpen {
			return "", nil
		}
		return store.PagePassRestore, nil
	}
	return "", invalid("unknown page password action")
}

// userUpdateChanges reports whether the normalized update differs from a stored, admin-editable user field.
func userUpdateChanges(old, next store.AccessUser) bool {
	return old.Name != next.Name || old.SubscriptionName != next.SubscriptionName || old.GroupID != next.GroupID ||
		old.Disabled != next.Disabled || old.Status != next.Status || old.AppHapp != next.AppHapp ||
		old.AppAmnezia != next.AppAmnezia || old.AppTelegram != next.AppTelegram || old.AppTrustTunnel != next.AppTrustTunnel || old.AppMistgateOff != next.AppMistgateOff || old.AllNodes != next.AllNodes ||
		!slices.Equal(old.NodeIDs, next.NodeIDs) || old.QuotaBytes != next.QuotaBytes || old.QuotaReset != next.QuotaReset ||
		!old.PeriodStart.Equal(next.PeriodStart) || !old.ExpiresAt.Equal(next.ExpiresAt) || old.DeviceLimit != next.DeviceLimit ||
		old.SpeedLimitBps != next.SpeedLimitBps || old.DeviceSpeedLimitBps != next.DeviceSpeedLimitBps || old.DNSPresetID != next.DNSPresetID
}

// RevokeDevice removes a device of any kind. With block the HWID of an app's device is also refused from now on (the app gets
// "device_blocked" instead of servers) until UnblockDevice; the shared device and a key have no HWID to block
// (FailedPrecondition cannot_block). Both write the audit entry device_revoke.
func (s *Service) RevokeDevice(ctx context.Context, req *connect.Request[adminv1.RevokeDeviceRequest]) (*connect.Response[adminv1.RevokeDeviceResponse], error) {
	reservation, err := s.reserveTokenUserChanges(ctx, adminv1connect.UserServiceRevokeDeviceProcedure, 1)
	if err != nil {
		return nil, err
	}
	defer reservation.finish()
	var userID string
	if req.Msg.Block {
		userID, err = s.st.Access().BlockDevice(ctx, req.Msg.DeviceId, s.now())
	} else {
		userID, err = s.st.Access().RevokeDeviceByOwner(ctx, req.Msg.DeviceId, s.now())
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, notFound("device")
	case errors.Is(err, store.ErrCannotBlock):
		return nil, failed("cannot_block: only the device of an app that reports a device ID can be blocked")
	case err != nil:
		return nil, s.internal("revoke device", err)
	}
	reservation.markTouched(1)
	s.notify.StateChanged()
	s.audit(ctx, actor(ctx), "device_revoke", map[string]any{"user": userID, "device": req.Msg.DeviceId, "block": req.Msg.Block})
	users, err := s.loadUsers(ctx, userID)
	if err != nil || len(users) == 0 {
		return nil, err
	}
	return connect.NewResponse(&adminv1.RevokeDeviceResponse{User: users[0]}), nil
}

// UnblockDevice lets the HWID of a blocked device register again (a new device with new keys, on the next fetch of the app).
// It writes the audit entry device_unblock. Nothing changes on the nodes.
func (s *Service) UnblockDevice(ctx context.Context, req *connect.Request[adminv1.UnblockDeviceRequest]) (*connect.Response[adminv1.UnblockDeviceResponse], error) {
	userID, err := s.st.Access().UnblockDevice(ctx, req.Msg.DeviceId, s.now())
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound("blocked device")
	} else if err != nil {
		return nil, s.internal("unblock device", err)
	}
	s.audit(ctx, actor(ctx), "device_unblock", map[string]any{"user": userID, "device": req.Msg.DeviceId})
	users, err := s.loadUsers(ctx, userID)
	if err != nil || len(users) == 0 {
		return nil, err
	}
	return connect.NewResponse(&adminv1.UnblockDeviceResponse{User: users[0]}), nil
}

func (s *Service) DeleteUsers(ctx context.Context, req *connect.Request[adminv1.DeleteUsersRequest]) (*connect.Response[adminv1.DeleteUsersResponse], error) {
	if s.cfg.StepUp == nil {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("step-up required"))
	}
	if err := s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	if err := checkIDs(req.Msg.UserIds); err != nil {
		return nil, err
	}
	gone, err := s.st.Access().UsersByIDs(ctx, req.Msg.UserIds) // their names, for the audit row
	if err != nil {
		return nil, s.internal("load users", err)
	}
	n, err := s.st.Access().DeleteUsers(ctx, req.Msg.UserIds)
	if err != nil {
		return nil, s.internal("delete users", err)
	}
	if n > 0 {
		s.notify.StateChanged()
		names := make([]string, len(gone))
		for i, u := range gone {
			names[i] = u.Name
		}
		s.audit(ctx, actor(ctx), "user_delete", map[string]any{"count": n, "names": nameList(names)})
	}
	return connect.NewResponse(&adminv1.DeleteUsersResponse{}), nil
}

func (s *Service) GetSubscriptionLink(ctx context.Context, req *connect.Request[adminv1.GetSubscriptionLinkRequest]) (*connect.Response[adminv1.GetSubscriptionLinkResponse], error) {
	a := s.st.Access()
	u, err := a.User(ctx, req.Msg.UserId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound("user")
	} else if err != nil {
		return nil, s.internal("get user", err)
	}
	var token string
	gen, open := u.PagePassGen, u.PageOpen
	if req.Msg.Rotate {
		tok, hash := newToken()
		if err := a.SetSubToken(ctx, u.ID, hash, s.vault.Seal([]byte(tok), u.ID), s.now()); err != nil {
			return nil, s.internal("rotate token", err)
		}
		s.notify.StateChanged() // the open sign-ins to this person's routers ended with the link: the gate's node cuts them
		s.tokens.remove([32]byte(u.SubTokenHash))
		s.tokens.add([32]byte(hash))
		s.audit(ctx, actor(ctx), "user_link_rotate", map[string]any{"user": u.ID, "name": u.Name})
		token, gen = tok, 0 // SetSubToken starts the password's number again; page_open stays as the owner left it
	} else {
		pt, err := s.vault.Open(u.SubTokenEnc, u.ID)
		if err != nil {
			return nil, s.internal("open subscription token", err)
		}
		token = string(pt)
	}
	url, err := s.subscriptionURL(token)
	if err != nil {
		return nil, err
	}
	pw, state, err := s.pagePassword(ctx, token, gen, open)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.GetSubscriptionLinkResponse{Url: url, PagePassword: pw, PagePasswordState: state}), nil
}

// pagePassword is the password of the page of a token in a generation, "" when the instance does not ask for one or the person's
// password was removed (open); the state says which, the instance first. It is computed (package pagepass), so a new link or a change of the password is a new one.
func (s *Service) pagePassword(ctx context.Context, token string, gen int, open bool) (string, adminv1.PagePasswordState, error) {
	set, err := subsettings.Load(ctx, s.st)
	if err != nil {
		return "", 0, s.internal("load subscription settings", err)
	}
	switch {
	case !subsettings.PagePassword(set):
		return "", adminv1.PagePasswordState_PAGE_PASSWORD_STATE_OFF, nil
	case open:
		return "", adminv1.PagePasswordState_PAGE_PASSWORD_STATE_REMOVED, nil
	}
	return pagepass.Password(s.vault.Derive(pagepass.KeyLabel), token, gen), adminv1.PagePasswordState_PAGE_PASSWORD_STATE_SET, nil
}
