//go:build !js

package app

import (
	"context"
	"strings"
	"testing"
	"time"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/mirror"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
)

// The role names the panel's address and format rules, and carries a pass that the public listener takes. Settings that cannot
// be read as a document leave the default rules, as they do for the subscriptions.
func TestSubMirrorRoleOfAPanel(t *testing.T) {
	ctx := context.Background()
	c := roleConfig(t, &edgeTickRemote{})
	b, err := newBase(c)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id := store.NewID("nod_")
	if _, err := c.Store.CreateEnrollment(ctx, &store.NodeRow{ID: id, Name: "node-a", Address: "203.0.113.10"}, "", []byte("hash"), "adm_test", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetSubMirror(ctx, id, "m1.example.com", now); err != nil {
		t.Fatal(err)
	}
	n, err := c.Store.Node(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	role, err := b.subMirrorRole(ctx, n)
	if err != nil || role.Name != "m1.example.com" || role.BaseUrl != "https://example.com"+strings.TrimRight(roleSubPrefix, "/") || len(role.Rules) != len(subsettings.Defaults().Rules) {
		t.Fatalf("role = %v, %v", role, err)
	}
	if got, ok := mirror.NewPass(c.Store, c.Vault.Derive(mirror.PassKeyLabel), nil, nil).Node(ctx, id+" "+role.PassSecret); !ok || got != id {
		t.Fatal("the panel does not take the pass it gave")
	}

	set := subsettings.Defaults()
	set.Rules = []*adminv1.ServeRule{{UaContains: "newapp", Format: adminv1.SubFormat_SUB_FORMAT_MIHOMO_YAML}}
	if _, err := subsettings.NewCache(c.Store, b.log).Update(ctx, set); err != nil {
		t.Fatal(err)
	}
	if role, err = b.subMirrorRole(ctx, n); err != nil || len(role.Rules) != 1 || role.Rules[0].UaContains != "newapp" || role.Rules[0].Format != uint32(adminv1.SubFormat_SUB_FORMAT_MIHOMO_YAML) {
		t.Fatalf("role with a rule = %v, %v", role, err)
	}
	if _, err := c.Store.W.ExecContext(ctx, `UPDATE setting SET v = '{' WHERE k = ?`, subsettings.Key); err != nil {
		t.Fatal(err)
	}
	if role, err = b.subMirrorRole(ctx, n); err != nil || len(role.Rules) != len(subsettings.Defaults().Rules) {
		t.Fatalf("role with damaged settings = %v, %v", role, err)
	}
	b.addr.Set("")
	if role, err = b.subMirrorRole(ctx, n); err != nil || role != nil {
		t.Fatalf("role without a public address = %v, %v", role, err)
	}
}
