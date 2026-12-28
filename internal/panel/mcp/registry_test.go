//go:build !js

package mcp

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/auth"
)

// Every tool's minimum profile is the strictest token role among the procedures it calls: a tool cannot claim to be safer
// than its procedures (auth.TokenProcedureRole is the token policy). Every procedure must be one tokens may reach, and one that
// needs the owner's approval or a step-up must belong to a dangerous tool, whose apply waits for the owner.
func TestRegistryMatchesPolicy(t *testing.T) {
	for _, td := range registry {
		want := 1
		for _, p := range td.procs {
			want = max(want, roleRank(auth.TokenProcedureRole(p)))
			access, ok := auth.TokenAccess(p)
			if !ok {
				t.Errorf("%s: %s is not on the token allow-list", td.name, p)
			}
			if (auth.NeedsStepUp(p) || access == auth.TokenAccessApproved) && !td.danger {
				t.Errorf("%s: calls %s, which needs the owner's approval, but is not marked dangerous", td.name, p)
			}
		}
		if got := roleRank(profileRole(td.min)); got != want {
			t.Errorf("%s: minimum profile %s is role rank %d, its procedures need %d", td.name, td.min, got, want)
		}
	}
}

// The link and the password of a user's page (GetSubscriptionLink) are the user's credentials: no tool reaches them, and
// the one that creates a user shows neither (the owner copies both in the admin panel).
func TestNoToolReachesTheLinkOrThePagePassword(t *testing.T) {
	for _, td := range registry {
		if slices.Contains(td.procs, adminv1connect.UserServiceGetSubscriptionLinkProcedure) {
			t.Errorf("%s calls GetSubscriptionLink, which returns the link and the page password", td.name)
		}
	}
	if _, ok := auth.TokenAccess(adminv1connect.UserServiceGetSubscriptionLinkProcedure); ok {
		t.Error("API tokens may call GetSubscriptionLink")
	}
}

// roleRank orders the roles the way the policy does.
func roleRank(role string) int {
	switch role {
	case "readonly":
		return 1
	case "helper":
		return 2
	case "owner":
		return 3
	}
	return 0
}

// profileRole is the role a token profile maps to.
func profileRole(p Profile) string {
	switch p {
	case ProfileReadonly:
		return "readonly"
	case ProfileOperator:
		return "helper"
	}
	return "owner"
}

func TestRegistryShape(t *testing.T) {
	seen := map[string]Profile{}
	for _, td := range registry {
		if td.add == nil || td.desc == "" || len(td.procs) == 0 {
			t.Errorf("%s: incomplete entry", td.name)
		}
		if prev, dup := seen[td.name+"/"+string(td.min)]; dup {
			t.Errorf("%s registered twice for %s", td.name, prev)
		}
		seen[td.name+"/"+string(td.min)] = td.min
		d := td.description()
		if strings.HasSuffix(td.name, "_plan") && !strings.Contains(d, planNotice) {
			t.Errorf("%s lacks the plan notice", td.name)
		}
		isRead := !strings.HasSuffix(td.name, "_apply")
		if isRead && !td.free {
			t.Errorf("%s returns text from data but is not marked free-text", td.name)
		}
		if td.free && !strings.HasSuffix(d, untrustedNotice) {
			t.Errorf("%s lacks the untrusted-data notice", td.name)
		}
		if strings.HasSuffix(td.name, "_apply") && td.free {
			t.Errorf("%s: apply results are panel text only", td.name)
		}
	}
}

func TestProfileRegistryEntries(t *testing.T) {
	want := map[string]struct {
		min     Profile
		phrases []string
	}{
		"protocols_list":       {min: ProfileReadonly, phrases: []string{"protocol plugins", "settings schemas", "secret fields", "default settings"}},
		"profiles_list":        {min: ProfileReadonly, phrases: []string{"profile", "warnings", "subscription formats", "groups"}},
		"profile_get":          {min: ProfileReadonly, phrases: []string{"masked settings", "node names", "override ports", "enabled state"}},
		"profile_create_plan":  {min: ProfileAdmin, phrases: []string{"create a protocol profile", "validates settings", "lossy-port override", planNotice}},
		"profile_create_apply": {min: ProfileAdmin, phrases: []string{"executes the plan made by profile_create_plan", "confirm_token"}},
		"profile_update_plan":  {min: ProfileAdmin, phrases: []string{"update a profile name or settings", "impact estimate", "devices need a reissue", planNotice}},
		"profile_update_apply": {min: ProfileAdmin, phrases: []string{"executes the plan made by profile_update_plan", "confirm_token"}},
		"profile_deploy_plan":  {min: ProfileAdmin, phrases: []string{"add or remove a profile", "counts users affected by removals", planNotice}},
		"profile_deploy_apply": {min: ProfileAdmin, phrases: []string{"executes the plan made by profile_deploy_plan", "confirm_token"}},
	}
	got := map[string]toolDef{}
	for _, td := range registry {
		if strings.HasPrefix(td.name, "profile_") || td.name == "protocols_list" || td.name == "profiles_list" {
			got[td.name] = td
		}
	}
	if len(got) != len(want) {
		t.Fatalf("registered %d profile tools, want %d", len(got), len(want))
	}
	for name, check := range want {
		td, ok := got[name]
		if !ok {
			t.Errorf("missing %s", name)
			continue
		}
		if td.min != check.min {
			t.Errorf("%s minimum profile = %s, want %s", name, td.min, check.min)
		}
		desc := strings.ToLower(td.description())
		for _, phrase := range check.phrases {
			if !strings.Contains(desc, strings.ToLower(phrase)) {
				t.Errorf("%s description misses %q", name, phrase)
			}
		}
	}
}

func TestConnectionDescriptionsExplainLimits(t *testing.T) {
	want := map[string][]string{
		"checks_results":    {"per-probe eyeball tag", "no_probe", "partial (some vantages are dark while others reach the node", "cheburcheck_own", "globalping ok with tspu tcp_blocked is partial/dc_only"},
		"user_connection":   {"cannot distinguish a freeze", "first 60 seconds", "64 kib", "10-second", "idle tail", "freezes", "quiet", "accepted", "hellos_foreign", "inbound-only", "rtt_samples", "pkts_sent", "responses_unmatched", "whose zero means nothing"},
		"node_connections":  {"cannot distinguish a freeze", "first 60 seconds", "64 kib", "10-second", "resumed tls sessions", "freezes", "quiet", "accepted", "hellos_foreign", "rtt_samples", "pkts_sent", "hs_unfinished", "tls_cert_refused", "tcp_stalls_16k", "kernel backend", "their zero values mean nothing"},
		"fleet_connections": {"cannot distinguish a freeze", "first 60 seconds", "64 kib", "10-second", "resumed tls sessions", "freezes", "quiet", "accepted", "hellos_foreign", "rtt_samples", "pkts_sent", "unsupported zero counters mean nothing"},
	}
	for name, phrases := range want {
		var description string
		for _, td := range registry {
			if td.name == name {
				description = td.description()
				break
			}
		}
		if description == "" {
			t.Errorf("missing %s tool", name)
			continue
		}
		for _, phrase := range phrases {
			if !strings.Contains(strings.ToLower(description), phrase) {
				t.Errorf("%s description misses %q", name, phrase)
			}
		}
	}
}

var updateToolsByProfile = flag.Bool("update-tools-by-profile", false, "rewrite testdata/tools_by_profile.txt")

// toolsByProfileFile is the tool list of every profile, one name a line under its profile's heading: a tool that appears or goes, or
// moves to another profile, shows as a line of the diff instead of as a count that someone edits.
func toolsByProfileFile() string {
	var b strings.Builder
	for _, p := range []Profile{ProfileReadonly, ProfileOperator, ProfileAdmin} {
		fmt.Fprintf(&b, "[%s]\n", p)
		for _, name := range ToolNames(p) {
			b.WriteString(name + "\n")
		}
	}
	return b.String()
}

// The tools each profile sees, as the golden file says, on the registry and on a running server.
func TestToolsPerProfile(t *testing.T) {
	path := filepath.Join("testdata", "tools_by_profile.txt")
	want := toolsByProfileFile()
	if *updateToolsByProfile {
		if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	have, err := os.ReadFile(path)
	if err != nil || strings.ReplaceAll(string(have), "\r\n", "\n") != want {
		t.Fatalf("%s is out of date: a tool came or went. Refresh it with `go test ./internal/panel/mcp -run ToolsPerProfile -update-tools-by-profile` and read the diff", path)
	}
	e := newTestEnv(t)
	got := map[Profile][]string{}
	for _, p := range []Profile{ProfileReadonly, ProfileOperator, ProfileAdmin} {
		_, secret := e.token(p)
		names := toolNames(t, e.session(secret))
		got[p] = names
		if !slices.Equal(slices.Sorted(slices.Values(names)), ToolNames(p)) {
			t.Errorf("%s: the server lists %d tools, the registry %d", p, len(names), len(ToolNames(p)))
		}
	}
	for _, n := range got[ProfileReadonly] {
		if strings.HasSuffix(n, "_plan") || strings.HasSuffix(n, "_apply") {
			t.Errorf("readonly sees a change tool: %s", n)
		}
	}
	for _, n := range got[ProfileOperator] {
		if slices.Contains([]string{"audit_search", "node_fix_plan", "rollout_start_plan", "node_rollback_apply", "node_server_keys_add_plan", "node_server_keys_add_apply"}, n) {
			t.Errorf("operator sees an admin tool: %s", n)
		}
	}
	for _, n := range []string{"node_fix_plan", "node_fix_apply", "rollout_start_plan", "rollout_pause_plan", "rollout_resume_plan", "rollout_cancel_plan", "node_rollback_plan", "node_server_keys_add_plan", "node_server_keys_add_apply", "os_rollout_start_plan", "os_rollout_start_apply", "os_rollout_pause_plan", "os_rollout_pause_apply", "os_rollout_resume_plan", "os_rollout_resume_apply", "os_rollout_cancel_plan", "os_rollout_cancel_apply", "audit_search",
		"subscription_host_get", "subscription_host_set_plan", "subscription_host_set_apply", "subscription_host_move_plan", "subscription_host_move_apply", "subscription_host_disable_plan", "subscription_host_disable_apply", "subscription_host_caa_waive_plan", "subscription_host_caa_waive_apply",
		"subscription_mirrors_list", "subscription_mirror_set_plan", "subscription_mirror_set_apply", "subscription_mirror_remove_plan", "subscription_mirror_remove_apply"} {
		if !slices.Contains(got[ProfileAdmin], n) {
			t.Errorf("admin lacks %s", n)
		}
	}
	if !slices.Contains(got[ProfileReadonly], "os_updates_status") {
		t.Error("readonly profile lacks stored OS update status")
	}
}

func TestProvisioningToolsKeepSecretsOutOfPlans(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)
	properties := map[string]map[string]any{}
	for tool, err := range s.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if tool.Name == "node_install_plan" || tool.Name == "node_install_apply" ||
			tool.Name == "node_server_password_rotate_plan" || tool.Name == "node_server_password_rotate_apply" ||
			tool.Name == "node_server_key_add_plan" || tool.Name == "node_server_key_add_apply" ||
			tool.Name == "node_server_keys_add_plan" || tool.Name == "node_server_keys_add_apply" ||
			tool.Name == "node_server_key_remove_plan" || tool.Name == "node_server_key_remove_apply" ||
			strings.HasPrefix(tool.Name, "panel_ssh_key_rotate_") || strings.HasPrefix(tool.Name, "subscription_host_") || strings.HasPrefix(tool.Name, "subscription_mirror_") {
			props, _ := tool.InputSchema.(map[string]any)["properties"].(map[string]any)
			properties[tool.Name] = props
		}
	}
	if properties["node_install_plan"]["password"] != nil || properties["node_server_password_rotate_plan"]["new_password"] != nil {
		t.Fatal("password appeared in an MCP plan input")
	}
	// the owner enters the root password and confirms the host key on the approval screen: the agent carries neither
	if properties["node_install_apply"]["password"] != nil || properties["node_install_apply"]["confirmed_fingerprint"] != nil ||
		properties["node_install_apply"]["confirm_token"] == nil || len(properties["node_install_apply"]) != 1 {
		t.Fatalf("node_install_apply takes only the confirm token: %v", properties["node_install_apply"])
	}
	if properties["node_server_password_rotate_apply"]["new_password"] != nil {
		t.Fatal("the generated node password must never be an MCP input")
	}
	if properties["node_server_password_rotate_apply"]["confirm_token"] == nil {
		t.Fatal("password rotation still requires an owner-approved plan")
	}
	for _, name := range []string{"node_server_key_add_plan", "node_server_keys_add_plan", "node_server_key_remove_plan"} {
		if properties[name]["private_key"] != nil || properties[name]["private_key_passphrase"] != nil {
			t.Fatalf("private key appeared in MCP tool %s: %v", name, properties[name])
		}
	}
	for _, name := range []string{"node_server_key_add_apply", "node_server_keys_add_apply", "node_server_key_remove_apply",
		"panel_ssh_key_rotate_apply", "panel_ssh_key_rotate_finish_apply", "subscription_host_set_apply", "subscription_host_move_apply", "subscription_host_disable_apply", "subscription_host_caa_waive_apply",
		"subscription_mirror_set_apply", "subscription_mirror_remove_apply"} {
		if len(properties[name]) != 1 || properties[name]["confirm_token"] == nil {
			t.Fatalf("%s must take only confirm_token: %v", name, properties[name])
		}
	}
	for _, name := range []string{"subscription_host_set_plan", "subscription_host_move_plan", "subscription_host_disable_plan"} {
		for prop := range properties[name] {
			if strings.Contains(prop, "path") || strings.Contains(prop, "prefix") || strings.Contains(prop, "secret") || strings.Contains(prop, "password") {
				t.Fatalf("%s takes a secret-shaped argument %q", name, prop)
			}
		}
	}
}

func TestProvisioningRevealIsNotAnMCPProcedure(t *testing.T) {
	if _, ok := auth.TokenAccess(adminv1connect.ProvisioningServiceRevealNodeServerPasswordProcedure); ok {
		t.Fatal("an MCP token can reach the panel-only password reveal procedure")
	}
	if !auth.NeedsStepUp(adminv1connect.ProvisioningServiceRevealNodeServerPasswordProcedure) {
		t.Fatal("password reveal does not require step-up")
	}
	for _, td := range registry {
		for _, procedure := range td.procs {
			if procedure == adminv1connect.ProvisioningServiceRevealNodeServerPasswordProcedure {
				t.Fatalf("%s exposes the panel-only SSH password reveal procedure", td.name)
			}
		}
	}
}

func TestNodeIPv6AddressIsHiddenFromThePlanInput(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)
	var properties map[string]any
	for tool, err := range s.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if tool.Name == "node_ipv6_plan" {
			properties, _ = tool.InputSchema.(map[string]any)["properties"].(map[string]any)
		}
	}
	if properties == nil || properties["address"] != nil {
		t.Fatalf("the agent can choose or see the stored address: %v", properties)
	}
}

// The doctor's refresh argument exists only for operators and admins.
func TestNodeDoctorRefreshOnlyForOperators(t *testing.T) {
	e := newTestEnv(t)
	has := func(p Profile) bool {
		_, secret := e.token(p)
		s := e.session(secret)
		for tool, err := range s.Tools(context.Background(), nil) {
			if err != nil {
				t.Fatal(err)
			}
			if tool.Name != "node_doctor" {
				continue
			}
			b, _ := tool.InputSchema.(map[string]any)["properties"].(map[string]any)["refresh"]
			return b != nil
		}
		t.Fatal("no node_doctor")
		return false
	}
	if has(ProfileReadonly) {
		t.Error("readonly's node_doctor has refresh")
	}
	if !has(ProfileOperator) || !has(ProfileAdmin) {
		t.Error("operator or admin lacks refresh")
	}
}

// A tool the profile does not see is unknown, whatever its name.
func TestHiddenToolIsUnknown(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileReadonly)
	s := e.session(secret)
	for _, name := range []string{"user_disable_plan", "node_fix_apply", "audit_search"} {
		_, err := s.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: map[string]any{}})
		if err == nil {
			t.Errorf("%s: a readonly token could call it", name)
		}
	}
	if n := len(e.w.log); n != 0 {
		t.Errorf("hidden tools reached the API %d times", n)
	}
}

// The owner's approved plan of a tool opens the procedures that tool calls and nothing else (auth's grants table). A procedure of
// an apply tool that needs the owner's approval or a step-up and that the tool's grant does not list is refused (403) on a real
// panel, however well the tool runs against the fakes; and a grant that names a procedure the tool never calls opens it for
// nothing. The two lists meet here, because auth cannot import the tool registry.
func TestToolGrantsMatchTheProceduresOfTheirTools(t *testing.T) {
	tools := map[string]toolDef{}
	for _, td := range registry {
		if name, ok := strings.CutSuffix(td.name, "_apply"); ok {
			tools[name] = td
		}
	}
	for name, td := range tools {
		for _, p := range td.procs {
			access, _ := auth.TokenAccess(p)
			if (access == auth.TokenAccessApproved || auth.NeedsStepUp(p)) && !auth.GrantAllows(name, p) {
				t.Errorf("%s_apply calls %s, which needs the owner's approval, and the grant of %s does not list it", name, p, name)
			}
		}
	}
	for name, td := range tools {
		for _, p := range auth.GrantedProcedures(name) {
			if !slices.Contains(td.procs, p) {
				t.Errorf("the grant of %s opens %s, which %s_apply does not list among its procedures", name, p, name)
			}
		}
	}
}
