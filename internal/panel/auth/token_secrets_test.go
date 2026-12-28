package auth

import (
	"regexp"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	_ "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// Nothing a token can call returns a secret (a subscription link, a page password, a device key or config, a server
// password, a WARP key). Every field, at any depth, of every response a token can reach (Direct and Approved) whose name
// looks like one is either listed here with the reason it is safe, or the test fails: a new one needs a deliberate line.
func TestTokenReachableResponsesCarryNoSecret(t *testing.T) {
	looksSecret := regexp.MustCompile(`(^|_)(url|uri|link|password|passwd|secret|private|psk|conf|config|vpn|token|key|preview|settings)(_|$)`)
	i18nKey := regexp.MustCompile(`^(title|why|error|pause)_key$`) // a message key the UI translates
	safe := map[protoreflect.FullName]string{
		"mistgate.admin.v1.ProtocolInfo.settings_schema_json":     "a protocol schema, not settings values",
		"mistgate.admin.v1.ProtocolInfo.default_settings_json":    "defaults with x-secret values masked",
		"mistgate.admin.v1.CreateUserResponse.subscription_url":   "left empty for a token (UserService.CreateUser; TestMCPEndToEnd calls it with one)",
		"mistgate.admin.v1.CreateUserResponse.page_password":      "left empty for a token, like subscription_url",
		"mistgate.admin.v1.GetProfileResponse.settings_json":      "x-secret values are masked (protocols.MaskSecrets)",
		"mistgate.admin.v1.GetProfileResponse.awg_key_owners":     "a count of people, not a key",
		"mistgate.admin.v1.ProfileImpact.key_owner_names":         "user names, like affected_user_names",
		"mistgate.admin.v1.PreviewProfileResponse.client_preview": "preview secrets are masked by the protocol renderer",
		"mistgate.admin.v1.ListUsersResponse.next_page_token":     "a page cursor (a user name)",
		"mistgate.admin.v1.CountryVantage.key":                    "a vantage's name: an AS number, a probe node id or an operator unit",
		"mistgate.admin.v1.PanelBuild.has_release_key":            "a bool",
		"mistgate.admin.v1.PanelBuild.release_key_fingerprint":    "the fingerprint of the public release key",
		"mistgate.admin.v1.PanelUpdate.url":                       "a public link to the official GitHub release",
		"mistgate.admin.v1.ReleaseNote.url":                       "a public link to the official GitHub release",
		"mistgate.admin.v1.NodeServerAccess.password_generated":   "a bool: whether the panel generated the saved password",
		"mistgate.admin.v1.DnsProviderVariant.doh_url":            "a public DNS resolver endpoint from the built-in provider catalog",
		"mistgate.admin.v1.GetBackupSettingsResponse.settings":    "the owner's session reads the storage settings; a token gets the status only (BackupSettings is rebuilt for it in backup.GetBackupSettings, checked on the real auth in cmd/mistgate)",
		"mistgate.admin.v1.BackupSettings.access_key_id":          "an access key identifier, not the secret access key",
		"mistgate.admin.v1.BackupSettings.has_secret":             "a bool that reports whether a secret is configured",
		// The subscription page every user sees (SubscriptionService.Get/UpdateSubscriptionSettings): names, texts and public
		// app links, no user's link or password.
		"mistgate.admin.v1.GetSubscriptionSettingsResponse.settings":          "the shared page's settings, checked field by field below",
		"mistgate.admin.v1.UpdateSubscriptionSettingsResponse.settings":       "the same settings after a save",
		"mistgate.admin.v1.SubscriptionSettings.support_url":                  "the public support link every user's page shows",
		"mistgate.admin.v1.SubscriptionSettings.link_awg":                     "a bool controlling AWG in subscription profiles, not a key",
		"mistgate.admin.v1.SubscriptionSettings.link_auto_select":             "a bool controlling automatic server groups in subscription profiles",
		"mistgate.admin.v1.SubscriptionSettings.link_auto_interval":           "seconds between the server checks of the Auto group (60, 120, 300 or 600), a number and no credential",
		"mistgate.admin.v1.PlatformApp.download_url":                          "a public app download link every user's page shows",
		"mistgate.admin.v1.PlatformApp.add_link_template":                     "a template with placeholders; the subscription URL is filled in only on the user's own page",
		"mistgate.admin.v1.UserPageOptions.require_page_password":             "a bool: whether the pages ask for a password",
		"mistgate.admin.v1.SubscriptionSettings.link_device_limit":            "an enum: how the device limit applies to the apps that take the link",
		"mistgate.admin.v1.SubscriptionSettings.link_dns":                     "the DNS presets offered for the apps that take the link: preset ids",
		"mistgate.admin.v1.GetUserDnsChoicesResponse.link":                    "the person's pick of a DNS preset for the link apps (subscription_preview): preset ids and names, no link",
		"mistgate.admin.v1.GetSubscriptionSettingsResponse.shared_link_users": "a count of people, not a link",
		"mistgate.admin.v1.GetSubscriptionSettingsResponse.link_awg_keys":     "a count of link AWG credentials, not their keys",
		"mistgate.admin.v1.WarpAccount.peer_public_key":                       "a public key; private keys are never returned",
		"mistgate.admin.v1.WarpAccount.has_token":                             "a bool: whether refresh is available, not a token",
		"mistgate.admin.v1.WarpAccount.tos_url":                               "the public Cloudflare terms link",
		"mistgate.admin.v1.GetWarpResponse.tos_url":                           "the public Cloudflare terms link",
		"mistgate.admin.v1.GetClientProbeResponse.settings":                   "the kl!ck reports' switch and two counts",
		"mistgate.admin.v1.GetClientApiResponse.settings":                     "a bool for the discovery switch",
		"mistgate.admin.v1.NodeServerAccess.password_saved":                   "a bool: whether a password is saved, not the password",
		"mistgate.admin.v1.NodeServerAccess.password_login":                   "a bool: whether the saved password last logged in over SSH",
		"mistgate.admin.v1.NodeServerAccess.panel_key_fingerprint":            "the fingerprint of the panel's public SSH key",
		"mistgate.admin.v1.NodeServerAccess.panel_key_lost":                   "a bool: the recorded panel key is none the panel has",
		"mistgate.admin.v1.GetPanelSSHKeyResponse.public_key":                 "the panel's public SSH key, meant to be copied to servers; the private key is never returned",
		"mistgate.admin.v1.ListNodeServerKeysResponse.keys":                   "public SSH keys from a server's authorized_keys file; private keys are never read or returned",
		"mistgate.admin.v1.AddNodeServerKeyResponse.key":                      "the public key just added to a server",
		"mistgate.admin.v1.NodeServerKey.panel_key":                           "a bool marking the panel's public SSH key",
		"mistgate.admin.v1.UserPageOptions.allow_ru_direct_key":               "a bool: whether people may take the AmneziaWG key that sends Russian services past the VPN",
		"mistgate.admin.v1.Node.link_sealed":                                  "a bool: the node has used an encrypted link session, not a key",
		"mistgate.admin.v1.Node.link_via_node_id":                             "the id of the entry node whose bridge the node's agent calls the panel through, not a link",
		"mistgate.admin.v1.RouterState.vpn":                                   "a word: whether the router is connected",
		"mistgate.admin.v1.Device.enrol_link_stale":                           "a bool: the person's link changed after the device enrolled; no hash is returned",
		"mistgate.ops.v1.NodeLoad.link_seen_mbps":                             "a number: the Mbit/s the node was seen to carry, not a link",
		"mistgate.ops.v1.RetentionItem.key":                                   "the name of a retention setting (journal_days ...), not a key",
		"mistgate.subhost.v1.SubscriptionHost.public_url":                     "the panel's public address, which every subscription link and agent already shows",
		"mistgate.subhost.v1.SubscriptionHost.lacking_link":                   "node ids and names whose agent lacks the link capabilities",
		"mistgate.submirror.v1.SubscriptionMirror.url":                        "left empty for a token (mirrorrpc.list; TestURLIsForTheSignedInOwner)",
		"mistgate.proposal.v1.GetAutomationResponse.settings":                 "the modes set at each level (kind, scope, mode, who and when): no credential",
		"mistgate.admin.v1.ApprovalFact.key":                                  "the label suffix of one fact line (\"node\", \"effect\"), not a key",
	}
	seen := map[protoreflect.FullName]bool{}
	var walk func(md protoreflect.MessageDescriptor, via string)
	walk = func(md protoreflect.MessageDescriptor, via string) {
		if seen[md.FullName()] {
			return
		}
		seen[md.FullName()] = true
		for i := 0; i < md.Fields().Len(); i++ {
			f := md.Fields().Get(i)
			name := string(f.Name())
			if _, ok := safe[f.FullName()]; !ok && !md.IsMapEntry() && !i18nKey.MatchString(name) && looksSecret.MatchString(name) {
				t.Errorf("%s returns %s, which looks like a secret", via, f.FullName())
			}
			if f.Message() != nil {
				walk(f.Message(), via)
			}
		}
	}
	for path := range tokenProcedures {
		svc, method, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
		d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(svc))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		m := d.(protoreflect.ServiceDescriptor).Methods().ByName(protoreflect.Name(method))
		if m == nil {
			t.Fatalf("%s: no such method", path)
		}
		walk(m.Output(), path)
	}

	checkNodeAddresses(t)
}

// A node's address, its IPv6 addresses, the pin of an inbound's certificate and what names the server in an answer are the owner's:
// a token sees them only when the owner has allowed it for that token (Principal.AllowNodeAddresses). Every field, at any depth, of
// every response a token can reach over the API (TokenAccessDirect; the rest is in process only, and the MCP views choose what to
// show) whose name looks like an address, a host or a pin is either left empty for a token without the permission (nodeAddressHidden:
// the helper that does it is named) or listed in addressNotNode with the reason it is not a node's. A new one needs a deliberate line.
// The end-to-end check that the answers really come back empty is in cmd/mistgate (TestTokenNodeAddresses).
func checkNodeAddresses(t *testing.T) {
	looksAddress := regexp.MustCompile(`(?i)(addr|host|(^|_)ips?(_|$)|_ip$|endpoint|(^|_)pin(_|$)|_pin_|entry|(^|_)src(_|$)|ipv[46]$|server_name)`)
	nodeAddressHidden := map[protoreflect.FullName]string{
		"mistgate.admin.v1.Node.address":              "HideNode",
		"mistgate.admin.v1.NodeIpv6.entry":            "HideNode",
		"mistgate.admin.v1.NodeIpv6.src":              "HideNode",
		"mistgate.admin.v1.Ipv6Address.address":       "HideNode",
		"mistgate.admin.v1.CheckIpv6Response.address": "HideNode: the last check of the node's IPv6 entry",
		"mistgate.admin.v1.NodeFacts.hostname":        "GetNode leaves it out: the server's own name usually resolves to its address",
		"mistgate.admin.v1.Inbound.cert_pin_sha256":   "HideInbound",
		"mistgate.admin.v1.Inbound.tls_server_name":   "HideInbound, when it is the node's own address",
		"mistgate.admin.v1.NodeUpdate.address":        "update NodeUpdate.protoFor",
		"mistgate.admin.v1.CheckResult.exit_ip":       "HideCheckResult",
		"mistgate.admin.v1.NodeServerAccess.host":     "provision.ListNodeServerAccess: the SSH host of a node is usually its address",
	}
	addressNotNode := map[protoreflect.FullName]string{
		"mistgate.admin.v1.AuditEntry.ip":                             "the address an admin or a token acted from, not a node's (node addresses in params: HideAuditParams)",
		"mistgate.admin.v1.Device.address":                            "the tunnel address of a person's AmneziaWG peer",
		"mistgate.admin.v1.DnsProviderVariant.dot_host":               "a public DNS resolver of the built-in catalog",
		"mistgate.admin.v1.DnsProviderVariant.ipv4":                   "a public DNS resolver of the built-in catalog",
		"mistgate.admin.v1.DnsProviderVariant.ipv6":                   "a public DNS resolver of the built-in catalog",
		"mistgate.admin.v1.DnsServer.address":                         "a resolver of a DNS preset the owner wrote",
		"mistgate.admin.v1.Inbound.tls_server_name_override":          "the server name the owner set on the inbound",
		"mistgate.admin.v1.ResolverReadiness.address":                 "the resolver's address inside the VPN, the same constant on every node",
		"mistgate.admin.v1.ResolverReadiness.block_address":           "the resolver's address inside the VPN, the same constant on every node",
		"mistgate.admin.v1.RoutingInfo.geoip_address":                 "a public rule-set address of the subscription page's routing",
		"mistgate.admin.v1.RoutingInfo.geosite_address":               "a public rule-set address of the subscription page's routing",
		"mistgate.admin.v1.SubscriptionSettings.server_name_template": "a template of the names the apps show",
		"mistgate.admin.v1.WarpAccount.address_v4":                    "the tunnel address Cloudflare gave the node's WARP account",
		"mistgate.admin.v1.WarpAccount.address_v6":                    "the tunnel address Cloudflare gave the node's WARP account",
		"mistgate.admin.v1.WarpAccount.endpoint_v4":                   "Cloudflare's WARP endpoint",
		"mistgate.admin.v1.WarpAccount.endpoint_v6":                   "Cloudflare's WARP endpoint",
		"mistgate.decoysite.v1.DecoyPanelState.address":               "the host of the panel's own public URL",
		"mistgate.nodecheck.v1.AsnInfo.ip_type":                       "a class of address (hosting, residential...), not an address",
		"mistgate.nodecheck.v1.CheckSource.host":                      "the DNS name of a third-party service the node calls",
		"mistgate.probe.v1.SniCandidate.ip":                           "an address of another server found next to the node, which the MCP view shows too",
	}
	seen := map[protoreflect.FullName]bool{}
	used := map[protoreflect.FullName]bool{}
	var walk func(md protoreflect.MessageDescriptor, via string)
	walk = func(md protoreflect.MessageDescriptor, via string) {
		if seen[md.FullName()] {
			return
		}
		seen[md.FullName()] = true
		for i := 0; i < md.Fields().Len(); i++ {
			f := md.Fields().Get(i)
			if f.Kind() == protoreflect.StringKind && !md.IsMapEntry() && looksAddress.MatchString(string(f.Name())) {
				_, hidden := nodeAddressHidden[f.FullName()]
				_, notNode := addressNotNode[f.FullName()]
				used[f.FullName()] = true
				if !hidden && !notNode {
					t.Errorf("%s returns %s, which looks like an address: hide it from a token (auth.HidesNodeAddresses) or list why it is not a node's", via, f.FullName())
				}
			}
			if f.Message() != nil {
				walk(f.Message(), via)
			}
		}
	}
	for path, access := range tokenProcedures {
		if access != TokenAccessDirect {
			continue
		}
		svc, method, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
		d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(svc))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		walk(d.(protoreflect.ServiceDescriptor).Methods().ByName(protoreflect.Name(method)).Output(), path)
	}
	for _, list := range []map[protoreflect.FullName]string{nodeAddressHidden, addressNotNode} {
		for name := range list {
			if !used[name] {
				t.Errorf("%s is listed but no response a token reaches carries it any more: remove the line", name)
			}
		}
	}
}
