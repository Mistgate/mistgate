// Package routergate is what a remote sign-in to a router's page is made of (agent.proto "ROUTER GATE"): the ticket, the token, the
// gate's secret path and the routers' names, all computed from the panel's key and stored nowhere, the role of the gate's node and
// the args of login.open. None of them goes into a log, an error or the journal. The owner's procedures are in routergaterpc.
package routergate

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// CAARequiredDefault is whether a new gate asks for the CAA record of a router before a sign-in. The only place that says so.
const CAARequiredDefault = true

const (
	// URLTTL is how long after the first "ready" the link is handed to the owner.
	URLTTL = 5 * time.Minute

	ticketSeconds = 300
	idleSeconds   = 900
	maxSeconds    = 14400
	gatePort      = 443
	nameLen       = 16
)

// Keys compute the secrets of the sign-ins; each has its own vault.Derive label.
type Keys struct{ ticket, token, path, name []byte }

// NewKeys takes vault.Derive.
func NewKeys(derive func(label string) []byte) *Keys {
	return &Keys{ticket: derive("mistgate router ticket/1"), token: derive("mistgate router gate token/1"),
		path: derive("mistgate router gate path/1"), name: derive("mistgate router name/1")}
}

func mac(key []byte, parts ...string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(strings.Join(parts, "\x00")))
	return h.Sum(nil)
}

func text(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// GateName is the name routers dial the gate of domain with.
func GateName(domain string) string { return "gate." + domain }

// RouterName is the name of a router's page at g: it follows the router's key and the choice of the gate, so a new binding has a new
// one, and so has every router after the owner chose another node or asked for the CAA record again.
func (k *Keys) RouterName(deviceID string, publicKey []byte, g store.RouterGate) string {
	b := mac(k.name, deviceID, string(publicKey), g.NodeID, strconv.FormatInt(g.SetAt.Unix(), 10))
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))[:nameLen] + "." + g.Domain
}

func (k *Keys) ticketOf(loginID string) string { return text(mac(k.ticket, loginID)) }

func (k *Keys) tokenOf(loginID string) string { return text(mac(k.token, loginID)) }

// PathOf is the secret path of the gate that was set at setAt on nodeID.
func (k *Keys) PathOf(g store.RouterGate) string {
	return "/" + text(mac(k.path, g.NodeID, strconv.FormatInt(g.SetAt.Unix(), 10)))
}

// URL is the link that signs in to the router of l. A secret.
func (k *Keys) URL(g store.RouterGate, l store.RouterLogin) string {
	return "https://" + k.RouterName(l.DeviceID, l.PublicKey, g) + "/e/" + k.ticketOf(l.ID)
}

// NodeRole is fleet.Config.RouterGateRole: what the node that is the gate needs, nil for any other, and the sign-ins in it that
// wait for the node's confirmation.
func (k *Keys) NodeRole(ctx context.Context, st *store.Store, nodeID string, now time.Time) (*agentv1.RouterGateRole, []string, error) {
	g, err := st.RouterGate(ctx)
	if errors.Is(err, store.ErrNotFound) || err == nil && g.NodeID != nodeID {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	members, err := st.RouterGateMembers(ctx, now)
	if err != nil {
		return nil, nil, err
	}
	var waiting []string
	for _, m := range members {
		if m.State == store.RouterLoginPreparing {
			waiting = append(waiting, m.LoginID)
		}
	}
	return k.Role(g, members), waiting, nil
}

// Role is the NodeSettings.router_gate of the gate's node for its members (store.RouterGateMembers).
func (k *Keys) Role(g store.RouterGate, members []store.RouterGateMember) *agentv1.RouterGateRole {
	role := &agentv1.RouterGateRole{Name: GateName(g.Domain), Path: k.PathOf(g)}
	for _, m := range members {
		name := k.RouterName(m.DeviceID, m.PublicKey, g)
		role.Routers = append(role.Routers, name)
		sum := sha256.Sum256([]byte(k.tokenOf(m.LoginID)))
		role.Logins = append(role.Logins, &agentv1.RouterGateLogin{Name: name, TokenSha256: sum[:],
			ExpiresUnix: m.CreatedAt.Add(store.RouterLoginTTL).Unix()})
	}
	return role
}

type openGate struct {
	Addrs []string `json:"addrs"`
	Port  int      `json:"port"`
	SNI   string   `json:"sni"`
	Path  string   `json:"path"`
	Pin   string   `json:"pin"`
	Token string   `json:"token"`
}

type openArgs struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Gate         openGate `json:"gate"`
	TicketSHA256 string   `json:"ticket_sha256"`
	TicketS      int      `json:"ticket_s"`
	IdleS        int      `json:"idle_s"`
	MaxS         int      `json:"max_s"`
}

// OpenArgs are the args of login.open, made when the command is handed out: the command table holds only the sign-in's id.
func (k *Keys) OpenArgs(g store.RouterGate, l store.RouterLogin) (json.RawMessage, error) {
	ticket := sha256.Sum256([]byte(k.ticketOf(l.ID)))
	return json.Marshal(openArgs{ID: l.ID, Name: k.RouterName(l.DeviceID, l.PublicKey, g),
		Gate:         openGate{Addrs: l.Addrs, Port: gatePort, SNI: GateName(g.Domain), Path: k.PathOf(g), Pin: g.Pin, Token: k.tokenOf(l.ID)},
		TicketSHA256: hex.EncodeToString(ticket[:]), TicketS: ticketSeconds, IdleS: idleSeconds, MaxS: maxSeconds})
}
