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
		"mistgate.admin.v1.GetPanelSSHKeyResponse.public_key":                 "the panel's public SSH key, meant to be copied to servers; the private key is never returned",
		"mistgate.admin.v1.ListNodeServerKeysResponse.keys":                   "public SSH keys from a server's authorized_keys file; private keys are never read or returned",
		"mistgate.admin.v1.AddNodeServerKeyResponse.key":                      "the public key just added to a server",
		"mistgate.admin.v1.NodeServerKey.panel_key":                           "a bool marking the panel's public SSH key",
		"mistgate.admin.v1.UserPageOptions.allow_ru_direct_key":               "a bool: whether people may take the AmneziaWG key that sends Russian services past the VPN",
		"mistgate.admin.v1.Node.link_sealed":                                  "a bool: the node has used an encrypted link session, not a key",
		"mistgate.admin.v1.Node.link_via_node_id":                             "the id of the entry node whose bridge the node's agent calls the panel through, not a link",
		"mistgate.admin.v1.Device.enrol_link_stale":                           "a bool: the person's link changed after the device enrolled; no hash is returned",
		"mistgate.ops.v1.NodeLoad.link_seen_mbps":                             "a number: the Mbit/s the node was seen to carry, not a link",
		"mistgate.ops.v1.RetentionItem.key":                                   "the name of a retention setting (journal_days ...), not a key",
		"mistgate.subhost.v1.SubscriptionHost.public_url":                     "the panel's public address, which every subscription link and agent already shows",
		"mistgate.subhost.v1.SubscriptionHost.lacking_link":                   "node ids and names whose agent lacks the link capabilities",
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
}
