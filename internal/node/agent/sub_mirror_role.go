package agent

// The role of a subscription mirror (NodeSettings.sub_mirror): the name it serves and what it needs to answer. It comes with
// the key of the records and is kept beside the cursor in sub-mirror/state.json (sub_mirror.go), so the site comes back
// after a restart without the panel.

import (
	"net/url"
	"slices"
	"strings"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/mistgate/mistgate/internal/subclient"
)

// mirrorRole is SubMirrorRole as state.json keeps it. PassSecret is a secret (the file is 0600) and is never logged.
type mirrorRole struct {
	Name       string       `json:"name"`
	BaseURL    string       `json:"base_url"`
	PassSecret string       `json:"pass_secret"`
	Rules      []mirrorRule `json:"rules,omitempty"`
}

// mirrorPending is what could not be saved (subMirror.retry).
type mirrorPending struct {
	key  []byte
	role *mirrorRole
}

// mirrorRoleOf reads the role of the settings; invalid says they carry one the node cannot serve.
func mirrorRoleOf(r *pb.SubMirrorRole) (role *mirrorRole, invalid bool) {
	if r == nil {
		return nil, false
	}
	role = &mirrorRole{Name: r.Name, BaseURL: r.BaseUrl, PassSecret: r.PassSecret}
	for _, rule := range r.Rules {
		role.Rules = append(role.Rules, mirrorRule{rule.UaContains, subclient.Kind(rule.Format)})
	}
	if !role.valid() {
		return nil, true
	}
	return role, false
}

// valid: a name a certificate can be asked for, and the panel's address over https with the secret prefix.
func (r *mirrorRole) valid() bool {
	u, err := url.Parse(r.BaseURL)
	return err == nil && plugin.ValidSubMirrorName(r.Name) && u.Scheme == "https" && u.Host != "" && u.User == nil &&
		u.RawQuery == "" && u.Fragment == "" && strings.Trim(u.Path, "/") != ""
}

// prefix is the secret path prefix of the subscription links.
func (r *mirrorRole) prefix() string {
	u, err := url.Parse(r.BaseURL)
	if err != nil {
		return ""
	}
	return strings.TrimRight(u.Path, "/")
}

// retryRoles saves again a role of the subscription host or mirror that could not be saved.
func (a *Agent) retryRoles() {
	a.retrySubHost()
	if a.mirror.retry() {
		a.subHostChanged()
	}
}

func (r *mirrorRole) equal(o *mirrorRole) bool {
	if r == nil || o == nil {
		return r == o
	}
	return r.Name == o.Name && r.BaseURL == o.BaseURL && r.PassSecret == o.PassSecret && slices.Equal(r.Rules, o.Rules)
}
