package auth

import (
	"sort"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// API tokens. A token's profile maps to a role, and the role is checked against
// procedureLevels exactly like a signed-in admin's. On top of that a token may call only the procedures listed
// in tokenProcedures: anything else is refused whatever its level (fail closed). A token never passes step-up.

// Token access kinds, the first result of TokenAccess.
const (
	// TokenAccessDirect: a token of a sufficient profile may call the procedure.
	TokenAccessDirect = 1
	// TokenAccessApproved: only with a grant in the context (WithPlanning for a call that changes nothing,
	// WithApprovedStepUp for the owner's approved plan), which only the MCP layer can create. Never over /api.
	TokenAccessApproved = 2
	// TokenAccessPlanning: only for an in-process MCP call carrying WithPlanning on the MCP channel. It changes nothing
	// that matters (CheckRelay stores its own result), but the raw response is not a free tool for a script (for example,
	// GetSSHFingerprint probes a host and GetWarp contains node network details). Never over /api.
	TokenAccessPlanning = 3
	// TokenAccessDraft: an in-process MCP call made while planning, with no approved plan (WithPlanning), or inside an approved plan of the
	// procedure's tool. The handler itself refuses a call that has no approved plan whatever changes what a node or the panel serves
	// (AddDecoySiteVersion: only a draft), so a token saves drafts freely and a live site only through the owner.
	TokenAccessDraft = 4
)

// tokenProcedures is the allow-list for tokens. Adding a line is a deliberate act with a test
// (TestTokenAllowList): nothing here may return a secret (a subscription link, a device key, a credential); a response
// field that looks like one must be listed in TestTokenReachableResponsesCarryNoSecret with the reason it is safe.
var tokenProcedures = map[string]int{
	// Reads.
	ProposalListProcedure:          TokenAccessDirect, // policy_proposal.go
	ProposalGetAutomationProcedure: TokenAccessDirect,
	// The subscription mirrors (policy_submirror.go). In this table and not in an init: that would link the tables into every Worker.
	SubMirrorListProcedure:                                             TokenAccessDirect,
	SubMirrorCheckProcedure:                                            TokenAccessPlanning,
	SubMirrorSetProcedure:                                              TokenAccessApproved,
	SubMirrorRemoveProcedure:                                           TokenAccessApproved,
	adminv1connect.FleetServiceOverviewProcedure:                       TokenAccessDirect,
	adminv1connect.FleetServiceListEventsProcedure:                     TokenAccessDirect,
	adminv1connect.NodeServiceListNodesProcedure:                       TokenAccessDirect,
	adminv1connect.NodeServiceGetNodeProcedure:                         TokenAccessDirect,
	adminv1connect.NodeServiceSetNodeDecoyModeProcedure:                TokenAccessApproved,
	adminv1connect.HealthServiceListAlertsProcedure:                    TokenAccessDirect,
	adminv1connect.HealthServiceGetChecksProcedure:                     TokenAccessDirect,
	adminv1connect.HealthServiceGetDoctorProcedure:                     TokenAccessDirect,
	adminv1connect.UserServiceListUsersProcedure:                       TokenAccessDirect,
	adminv1connect.UserServiceGetUserProcedure:                         TokenAccessDirect,
	adminv1connect.RouterServiceGetRouterProcedure:                     TokenAccessDirect,
	adminv1connect.GroupServiceListGroupsProcedure:                     TokenAccessDirect,
	adminv1connect.GroupServiceCreateGroupProcedure:                    TokenAccessDirect,
	adminv1connect.GroupServiceDeleteGroupProcedure:                    TokenAccessDirect,
	adminv1connect.GroupServiceUpdateGroupProcedure:                    TokenAccessApproved,
	adminv1connect.GroupServiceSetNodeSharingProcedure:                 TokenAccessApproved,
	adminv1connect.ProfileServiceListProtocolsProcedure:                TokenAccessDirect,
	adminv1connect.ProfileServiceListProfilesProcedure:                 TokenAccessDirect,
	adminv1connect.ProfileServiceGetProfileProcedure:                   TokenAccessDirect,
	adminv1connect.ProfileServicePreviewProfileProcedure:               TokenAccessDirect,
	adminv1connect.ProfileServiceGetDnsTunnelRecordsProcedure:          TokenAccessDirect, // lookups in the public DNS; changes nothing
	adminv1connect.SubscriptionServiceGetSubscriptionSettingsProcedure: TokenAccessDirect, // the shared page: names, texts, public app links
	adminv1connect.SubscriptionServiceListClientsProcedure:             TokenAccessDirect,
	adminv1connect.SubscriptionServiceTestUserAgentProcedure:           TokenAccessDirect,
	adminv1connect.SubscriptionServiceListAnnouncementsProcedure:       TokenAccessDirect, // the owner's texts for the user page (announcements_list)
	adminv1connect.DnsServiceListDnsPresetsProcedure:                   TokenAccessDirect,
	adminv1connect.DnsServiceGetUserDnsChoicesProcedure:                TokenAccessDirect, // which preset a person picked for the link apps (subscription_preview); preset ids and names only
	adminv1connect.DnsServiceGetResolverRulesProcedure:                 TokenAccessDirect, // site names the owner blocks or lets through
	adminv1connect.BackupServiceGetBackupSettingsProcedure:             TokenAccessDirect, // the status only: the handler leaves the storage out of a token's answer (backup_status)
	adminv1connect.UpdateServiceGetUpdatesProcedure:                    TokenAccessDirect,
	adminv1connect.UpdateServiceGetOsUpdatesProcedure:                  TokenAccessDirect,
	adminv1connect.WarpServiceGetWarpProcedure:                         TokenAccessPlanning,
	adminv1connect.WarpServiceRestartWarpProcedure:                     TokenAccessDirect,
	adminv1connect.ProvisioningServiceGetSSHFingerprintProcedure:       TokenAccessPlanning, // node_install_plan only
	adminv1connect.ProvisioningServiceGetPanelSSHKeyProcedure:          TokenAccessPlanning, // node_install_plan and both SSH key add plans
	adminv1connect.ProvisioningServiceListNodeServerAccessProcedure:    TokenAccessDirect,
	adminv1connect.ProvisioningServiceListNodeServerKeysProcedure:      TokenAccessDirect,
	adminv1connect.ProvisioningServiceAddNodeServerKeyProcedure:        TokenAccessApproved, // node_server_key_add and node_server_keys_add
	adminv1connect.ProvisioningServiceRemoveNodeServerKeyProcedure:     TokenAccessApproved,
	adminv1connect.ProvisioningServiceStartNodeProvisionProcedure:      TokenAccessApproved,

	// The replacement of the panel's SSH key: fingerprints, node names and states are read directly, the changes need the approval.
	adminv1connect.ProvisioningServiceGetPanelSSHKeyRotationProcedure:    TokenAccessDirect,
	adminv1connect.ProvisioningServiceStartPanelSSHKeyRotationProcedure:  TokenAccessApproved,
	adminv1connect.ProvisioningServiceRetryPanelSSHKeyRotationProcedure:  TokenAccessApproved,
	adminv1connect.ProvisioningServiceFinishPanelSSHKeyRotationProcedure: TokenAccessApproved,

	// The country verdicts of GetChecks over time (the Reachability page), read like them.
	adminv1connect.CountryReachabilityServiceGetReachabilityHistoryProcedure: TokenAccessDirect,
	// The kl!ck reports per node, operator and region: counts and the names the app saw, no address or person.
	adminv1connect.ClientProbeServiceGetClientProbeProcedure: TokenAccessDirect,
	// Whether desktop client API discovery is enabled; no token, link or device data is returned.
	adminv1connect.ClientApiServiceGetClientApiProcedure: TokenAccessDirect,
	// The status of the integrations (integrations_status): states and short codes, no token, chat id, bucket or address; the rows
	// only the owner may see are left out of an answer to any other role.
	adminv1connect.IntegrationStatusServiceGetIntegrationStatusProcedure: TokenAccessDirect,
	// Which devices receive REALITY and whether their app sends a post-quantum handshake: the person, the app string the device reported
	// and counts; no link, no key, no address.
	adminv1connect.ClientCompatServiceListOutdatedDevicesProcedure: TokenAccessDirect,
	// What the nodes saw of connection attempts (agent.proto LinkCounters): counts per key and inbound, no address.
	adminv1connect.NodeServiceGetNodeConnectionsProcedure:  TokenAccessDirect,
	adminv1connect.UserServiceGetUserConnectionProcedure:   TokenAccessDirect,
	adminv1connect.NodeServiceGetFleetConnectionsProcedure: TokenAccessDirect,
	adminv1connect.NodeServiceGetNetworksProcedure:         TokenAccessDirect,
	// The node resolver of every node: states, counts, node names and versions, no address and no name anybody asked. GetNode shows the same.
	adminv1connect.NodeServiceGetResolverFleetProcedure: TokenAccessDirect,
	// The nodes' saved journal (agent.proto JournalEntry): warnings and errors, addresses cut on the node and in the panel.
	adminv1connect.NodeServiceGetNodeJournalProcedure: TokenAccessDirect,
	// What a node runs against what the panel wants, its host load per hour and the lossy UDP paths between nodes: hashes cut to
	// 12 characters, states, counts and node names; no address, certificate pin or key.
	adminv1connect.NodeServiceGetNodeRuntimeProcedure:     TokenAccessDirect,
	adminv1connect.NodeServiceGetNodeHostHistoryProcedure: TokenAccessDirect,
	adminv1connect.NodeServiceGetPathLossProcedure:        TokenAccessDirect,
	// Probes between the owner's own nodes (operator profile and up): path_probe, node_trace, node_dns_check. They send bounded test
	// traffic between fleet nodes, never to a host a caller names, and return node names, timings and counts: no address.
	PathProbeProcedure:    TokenAccessDirect,
	NodeTraceProcedure:    TokenAccessDirect,
	NodeDnsCheckProcedure: TokenAccessDirect,
	// path_speed moves bulk traffic between two nodes (up to 32 MB, once per node at a time, a few a day): only through the owner's approval.
	PathSpeedProcedure: TokenAccessApproved,
	// the kept figures of those tests (node names and numbers): read directly, so a later turn can read what the owner approved
	PathSpeedResultsProcedure: TokenAccessDirect,
	// the channel measure fills the links of a node and its partners for half a minute: only through the owner's approval; its plan and
	// its status are reads of names and figures
	ChannelMeasurePlanProcedure:   TokenAccessDirect,
	ChannelMeasureStartProcedure:  TokenAccessApproved,
	ChannelMeasureStatusProcedure: TokenAccessDirect,
	// the neighbour scan (node_neighbor_sites): reads the last result or has the node walk its /24; the owner's call, and a token of the
	// admin profile (the owner's role) only; the names it returns are text of other servers' certificates, which the MCP tool marks as such
	NodeSniScanProcedure: TokenAccessDirect,
	// The settings of the kinds of notice to people, the kinds switched off for a person and the journal of the notices (policy_usernotify.go):
	// a kind, a mode, counts, ids; no chat id, no text.
	UserNotifyListSamplesProcedure:  TokenAccessDirect,
	UserNotifyGetKindsProcedure:     TokenAccessDirect,
	UserNotifyGetOverridesProcedure: TokenAccessDirect,
	UserNotifyListNoticesProcedure:  TokenAccessDirect,
	// Who a broadcast would reach and how it fares: numbers, and the text the owner or this token wrote. The send is below.
	UserNotifyCheckBroadcastProcedure: TokenAccessDirect,
	UserNotifyGetBroadcastProcedure:   TokenAccessDirect,
	// Day-to-day changes (level write: the operator profile and up).
	adminv1connect.UserServiceCreateUserProcedure:       TokenAccessDirect,
	adminv1connect.UserServiceUpdateUserProcedure:       TokenAccessDirect,
	adminv1connect.UserServiceSetUsersEnabledProcedure:  TokenAccessDirect,
	adminv1connect.UserServiceExtendUsersProcedure:      TokenAccessDirect,
	adminv1connect.UserServiceSetUsersNodesProcedure:    TokenAccessDirect, // counted per changed person against the hourly user-change budget
	adminv1connect.UserServiceResetUserTrafficProcedure: TokenAccessDirect,
	adminv1connect.UserServiceRevokeDeviceProcedure:     TokenAccessDirect,
	// Only the commands that change nothing at home: a command that does is the owner's and must get a procedure of its own.
	adminv1connect.RouterServiceSendRouterCommandProcedure: TokenAccessDirect,
	adminv1connect.HealthServiceMuteAlertProcedure:         TokenAccessDirect,
	adminv1connect.HealthServiceDismissAlertProcedure:      TokenAccessDirect,
	adminv1connect.HealthServiceRunChecksNowProcedure:      TokenAccessDirect,
	adminv1connect.HealthServiceRunDoctorProcedure:         TokenAccessDirect,
	adminv1connect.NodeServiceCheckPortsProcedure:          TokenAccessDirect,
	// The outside check of an IPv6 address of a node (node_ipv6_check): test packets between the owner's nodes. Narrowed to the admin
	// profile by its level; MCP only, because the raw response carries the address that was checked.
	adminv1connect.NodeServiceCheckIpv6Procedure: TokenAccessPlanning,
	// Turning the entry on or off changes what people's subscriptions hold: only through the owner's approval (node_ipv6_plan / apply).
	adminv1connect.NodeServiceUpdateIpv6EntryProcedure: TokenAccessApproved,
	// Owner level (the admin profile): the audit log, which names admins, tokens and addresses.
	adminv1connect.AuthServiceListAuditProcedure: TokenAccessDirect,
	// Relays (relay.proto), through the MCP tools relays_list, relay_candidates, relay_check and relay_plan/apply only. The reads
	// and the check are MCP-only because the raw response names the exit's address (Relay.to_ip, RelayCheck.to); the check also
	// stores its result in the relay, changes no switch and sends nothing but test packets between the owner's nodes. The
	// changes go through the owner's approval.
	adminv1connect.RelayServiceListRelaysProcedure:          TokenAccessPlanning,
	adminv1connect.RelayServiceListRelayCandidatesProcedure: TokenAccessPlanning,
	adminv1connect.RelayServiceCheckRelayProcedure:          TokenAccessPlanning,
	adminv1connect.RelayServiceCreateRelayProcedure:         TokenAccessApproved,
	adminv1connect.RelayServiceUpdateRelayProcedure:         TokenAccessApproved,
	adminv1connect.RelayServiceDeleteRelayProcedure:         TokenAccessApproved,
	// Only through the owner's approval; no-change planning requests may also use WithPlanning. See Service.WithApprovedStepUp.
	adminv1connect.HealthServiceApplyFixProcedure:                       TokenAccessApproved,
	adminv1connect.ProfileServiceCreateProfileProcedure:                 TokenAccessApproved,
	adminv1connect.NodeServiceUpdateNodeProcedure:                       TokenAccessApproved,
	adminv1connect.ProfileServiceUpdateProfileProcedure:                 TokenAccessApproved,
	adminv1connect.ProfileServiceDeleteProfileProcedure:                 TokenAccessApproved,
	adminv1connect.ProfileServiceCreateInboundProcedure:                 TokenAccessApproved,
	adminv1connect.ProfileServiceUpdateInboundProcedure:                 TokenAccessApproved,
	adminv1connect.ProfileServiceDeleteInboundProcedure:                 TokenAccessApproved,
	adminv1connect.UpdateServiceStartRolloutProcedure:                   TokenAccessApproved,
	adminv1connect.UpdateServicePauseRolloutProcedure:                   TokenAccessApproved,
	adminv1connect.UpdateServiceResumeRolloutProcedure:                  TokenAccessApproved,
	adminv1connect.UpdateServiceCancelRolloutProcedure:                  TokenAccessApproved,
	adminv1connect.UpdateServiceStartOsRolloutProcedure:                 TokenAccessApproved,
	adminv1connect.UpdateServicePauseOsRolloutProcedure:                 TokenAccessApproved,
	adminv1connect.UpdateServiceResumeOsRolloutProcedure:                TokenAccessApproved,
	adminv1connect.UpdateServiceCancelOsRolloutProcedure:                TokenAccessApproved,
	adminv1connect.UpdateServiceRollbackNodeProcedure:                   TokenAccessApproved,
	adminv1connect.UpdateServiceScheduleNodeUpdateProcedure:             TokenAccessApproved,
	adminv1connect.UpdateServiceCancelNodeUpdateScheduleProcedure:       TokenAccessApproved,
	adminv1connect.UpdateServiceSetUpdateTimezoneProcedure:              TokenAccessApproved,
	adminv1connect.UpdateServiceSetUpdateDownloadTimeoutProcedure:       TokenAccessApproved,
	adminv1connect.ProvisioningServiceRotateNodeServerPasswordProcedure: TokenAccessApproved,
	adminv1connect.WarpServiceRegisterWarpProcedure:                     TokenAccessApproved,
	// What every user's page shows: one app at a time, through subscription_app_upsert / _remove (level write).
	adminv1connect.SubscriptionServiceUpdateSubscriptionSettingsProcedure: TokenAccessApproved,
	// DNS presets are owner-only API procedures and only used by the corresponding MCP plan/apply tools.
	adminv1connect.DnsServiceCreateDnsPresetProcedure: TokenAccessApproved,
	adminv1connect.DnsServiceUpdateDnsPresetProcedure: TokenAccessApproved,
	adminv1connect.DnsServiceDeleteDnsPresetProcedure: TokenAccessApproved,
	// The resolver's own rules, through resolver_rules_set only.
	adminv1connect.DnsServiceSetResolverRulesProcedure: TokenAccessApproved,
	// The announcements of the user page are owner-only API procedures, used by announcement_upsert / announcement_delete only.
	adminv1connect.SubscriptionServiceCreateAnnouncementProcedure: TokenAccessApproved,
	adminv1connect.SubscriptionServiceUpdateAnnouncementProcedure: TokenAccessApproved,
	adminv1connect.SubscriptionServiceDeleteAnnouncementProcedure: TokenAccessApproved,
	// What people are told, set through user_notify_settings_set_plan / _apply (policy_usernotify.go).
	UserNotifyApplyProcedure: TokenAccessApproved,
	// The owner's broadcast to people, through user_broadcast_plan / _apply only, and only with the owner's approval of the text.
	UserNotifySendBroadcastProcedure: TokenAccessApproved,
}

// stepUpProcedures lists exactly the procedures whose handlers call RequireStepUp. A token cannot call them
// directly (none is TokenAccessDirect); through MCP they run only inside an approved plan.
var stepUpProcedures = map[string]bool{
	adminv1connect.AuthServiceBeginAddPasskeyProcedure:                  true,
	adminv1connect.AuthServiceRemovePasskeyProcedure:                    true,
	adminv1connect.AuthServiceEndSessionProcedure:                       true, // another session
	adminv1connect.AuthServiceEndOtherSessionsProcedure:                 true,
	adminv1connect.UpdateServiceStartRolloutProcedure:                   true,
	adminv1connect.UpdateServicePauseRolloutProcedure:                   true,
	adminv1connect.UpdateServiceResumeRolloutProcedure:                  true,
	adminv1connect.UpdateServiceCancelRolloutProcedure:                  true,
	adminv1connect.UpdateServiceStartOsRolloutProcedure:                 true,
	adminv1connect.UpdateServicePauseOsRolloutProcedure:                 true,
	adminv1connect.UpdateServiceResumeOsRolloutProcedure:                true,
	adminv1connect.UpdateServiceCancelOsRolloutProcedure:                true,
	adminv1connect.UpdateServiceRollbackNodeProcedure:                   true,
	adminv1connect.UpdateServiceRescanBundleProcedure:                   true,
	adminv1connect.UpdateServiceInstallPanelUpdateProcedure:             true,
	adminv1connect.UpdateServiceScheduleNodeUpdateProcedure:             true,
	adminv1connect.UpdateServiceCancelNodeUpdateScheduleProcedure:       true,
	adminv1connect.UpdateServiceSetUpdateTimezoneProcedure:              true,
	adminv1connect.UpdateServiceSetUpdateChannelProcedure:               true,
	adminv1connect.UpdateServiceSetUpdateDownloadTimeoutProcedure:       true,
	adminv1connect.UpdateServiceSetUpdateDownloadSourcesProcedure:       true,
	adminv1connect.ProvisioningServiceCheckSSHProcedure:                 true,
	adminv1connect.ProvisioningServiceStartNodeProvisionProcedure:       true,
	adminv1connect.ProvisioningServiceRetryNodeProvisionProcedure:       true,
	adminv1connect.ProvisioningServiceRotateNodeServerPasswordProcedure: true,
	FirewallEnableProcedure:                                             true, // closes the server's incoming connections
	FirewallDisableProcedure:                                            true,
	FirewallSetExceptionsProcedure:                                      true, // removing one closes a port at once
	SubMirrorSetProcedure:                                               true, // the node reads the subscriptions that pass it
	RouterGateSetProcedure:                                              true, // the node that carries the sign-ins to people's routers
	RouterGateRemoveProcedure:                                           true,
	RouterLoginOpenProcedure:                                            true, // a way into a router at somebody's home
	SubMirrorRemoveProcedure:                                            true,
	adminv1connect.ProvisioningServiceRevealNodeServerPasswordProcedure: true,
	adminv1connect.ProvisioningServiceForgetNodeServerAccessProcedure:   true,
	adminv1connect.ProvisioningServiceAddNodeServerKeyProcedure:         true,
	adminv1connect.ProvisioningServiceRemoveNodeServerKeyProcedure:      true,
	adminv1connect.ProvisioningServiceAttachNodeServerAccessProcedure:   true,
	adminv1connect.WarpServiceRegisterWarpProcedure:                     true,
	adminv1connect.WarpServiceImportWarpProcedure:                       true,
	adminv1connect.WarpServiceSetWarpLicenseProcedure:                   true,
	adminv1connect.WarpServiceDeleteWarpProcedure:                       true,
	adminv1connect.ApiTokenServiceCreateApiTokenProcedure:               true,
	adminv1connect.ApiTokenServiceSetApiTokenBulkProcedure:              true,
	adminv1connect.ApiTokenServiceSetApiTokenNodeAddressesProcedure:     true,
	adminv1connect.ApiTokenServiceRevokeApiTokenProcedure:               true,
	adminv1connect.ApprovalServiceApproveProcedure:                      true,
	ProposalSetAutomationProcedure:                                      true, // only to choose AUTO (policy_proposal.go)
	adminv1connect.BackupServiceUpdateBackupSettingsProcedure:           true,
	adminv1connect.BackupServiceTestBackupStorageProcedure:              true,
	adminv1connect.BackupServiceCreateBackupProcedure:                   true,
	adminv1connect.BackupServicePrepareRestoreProcedure:                 true,
	adminv1connect.BackupServiceConfirmRestoreProcedure:                 true,
	adminv1connect.BackupServiceDeleteKeptDataProcedure:                 true,
	adminv1connect.TelegramServiceSetTelegramBotProcedure:               true,
	adminv1connect.TelegramServiceBeginTelegramLinkProcedure:            true,
	UserNotifySetBotProcedure:                                           true,
	UserNotifyClearBotProcedure:                                         true,
	adminv1connect.GlobalpingServiceUpdateGlobalpingProcedure:           true,
	adminv1connect.GlobalpingServiceDisconnectGlobalpingProcedure:       true,
	adminv1connect.CheburcheckServiceUpdateCheburcheckProcedure:         true,
	adminv1connect.CheburcheckServiceDisconnectCheburcheckProcedure:     true,
	adminv1connect.BsbordServiceUpdateBsbordProcedure:                   true,
	adminv1connect.BsbordServiceDisconnectBsbordProcedure:               true,
	adminv1connect.BlocklistServiceUpdateBlocklistProcedure:             true,
	adminv1connect.BlocklistServiceDisconnectBlocklistProcedure:         true,
	adminv1connect.TspuProbeServiceUpdateTspuProbeProcedure:             true,
	adminv1connect.TspuProbeServiceDisconnectTspuProbeProcedure:         true,
	adminv1connect.ClientProbeServiceUpdateClientProbeProcedure:         true,
	adminv1connect.ClientProbeServiceDisconnectClientProbeProcedure:     true,
	adminv1connect.ClientApiServiceUpdateClientApiProcedure:             true,
	adminv1connect.ClientCompatServiceUpdateClientCompatProcedure:       true,

	// the password + authenticator-code login (credentials.go)
	adminv1connect.AuthServiceChangePasswordProcedure:         true,
	adminv1connect.AuthServiceBeginTotpEnrollmentProcedure:    true,
	adminv1connect.AuthServiceUpdateSecuritySettingsProcedure: true, // the login captcha (turnstile.go)
	adminv1connect.UserServiceDeleteUsersProcedure:            true,
	AssistantSetProviderKeyProcedure:                          true,
	AssistantRemoveProviderKeyProcedure:                       true,
	AssistantSetNodeAddressesProcedure:                        true,

	adminv1connect.ProvisioningServiceStartPanelSSHKeyRotationProcedure:  true, // changes authorized_keys on every node
	adminv1connect.ProvisioningServiceRetryPanelSSHKeyRotationProcedure:  true,
	adminv1connect.ProvisioningServiceFinishPanelSSHKeyRotationProcedure: true, // gives up the key login to nodes
}

// userChangePlanProcedures identifies direct-write procedures whose owner-approved plan may exceed the unattended
// hourly user-change budget. These procedures remain outside TokenAccessApproved.
var userChangePlanProcedures = map[string][]string{
	"user_update":        {adminv1connect.UserServiceUpdateUserProcedure},
	"user_disable":       {adminv1connect.UserServiceSetUsersEnabledProcedure},
	"users_nodes_set":    {adminv1connect.UserServiceSetUsersNodesProcedure},
	"user_reset_traffic": {adminv1connect.UserServiceResetUserTrafficProcedure},
	"device_revoke":      {adminv1connect.UserServiceRevokeDeviceProcedure},
}

// grantProcedures says which procedures the approved plan of an MCP tool may open with its grant: the grant of
// a node_fix plan cannot start a rollout. A tool that is not listed gets no grant at all. The keys are the tool
// names without the _plan / _apply suffix, as stored in mcp_plan.tool.
var grantProcedures = map[string][]string{
	"warp_reregister":             {adminv1connect.WarpServiceRegisterWarpProcedure},
	"subscription_mirror_set":     {SubMirrorSetProcedure},
	"subscription_mirror_remove":  {SubMirrorRemoveProcedure},
	"node_decoy":                  {adminv1connect.NodeServiceSetNodeDecoyModeProcedure},
	"node_ipv6":                   {adminv1connect.NodeServiceUpdateIpv6EntryProcedure},
	"node_awg_backend":            {adminv1connect.NodeServiceUpdateNodeProcedure},
	"path_speed":                  {PathSpeedProcedure},
	"channel_measure":             {ChannelMeasureStartProcedure},
	"node_fix":                    {adminv1connect.HealthServiceApplyFixProcedure},
	"rollout_start":               {adminv1connect.UpdateServiceStartRolloutProcedure},
	"rollout_pause":               {adminv1connect.UpdateServicePauseRolloutProcedure},
	"rollout_resume":              {adminv1connect.UpdateServiceResumeRolloutProcedure},
	"rollout_cancel":              {adminv1connect.UpdateServiceCancelRolloutProcedure},
	"os_rollout_start":            {adminv1connect.UpdateServiceStartOsRolloutProcedure},
	"os_rollout_pause":            {adminv1connect.UpdateServicePauseOsRolloutProcedure},
	"os_rollout_resume":           {adminv1connect.UpdateServiceResumeOsRolloutProcedure},
	"os_rollout_cancel":           {adminv1connect.UpdateServiceCancelOsRolloutProcedure},
	"node_rollback":               {adminv1connect.UpdateServiceRollbackNodeProcedure},
	"node_update_schedule":        {adminv1connect.UpdateServiceScheduleNodeUpdateProcedure},
	"node_update_schedule_cancel": {adminv1connect.UpdateServiceCancelNodeUpdateScheduleProcedure},
	"update_timezone":             {adminv1connect.UpdateServiceSetUpdateTimezoneProcedure},
	"update_download_timeout":     {adminv1connect.UpdateServiceSetUpdateDownloadTimeoutProcedure},
	NodeInstallTool:               {adminv1connect.ProvisioningServiceStartNodeProvisionProcedure},
	"node_server_password_rotate": {adminv1connect.ProvisioningServiceRotateNodeServerPasswordProcedure},
	"panel_ssh_key_rotate":        {adminv1connect.ProvisioningServiceStartPanelSSHKeyRotationProcedure, adminv1connect.ProvisioningServiceRetryPanelSSHKeyRotationProcedure},
	"panel_ssh_key_rotate_finish": {adminv1connect.ProvisioningServiceFinishPanelSSHKeyRotationProcedure},
	"node_server_key_add":         {adminv1connect.ProvisioningServiceAddNodeServerKeyProcedure},
	"node_server_keys_add":        {adminv1connect.ProvisioningServiceAddNodeServerKeyProcedure},
	"node_server_key_remove":      {adminv1connect.ProvisioningServiceRemoveNodeServerKeyProcedure},
	"relay": {
		adminv1connect.RelayServiceCreateRelayProcedure,
		adminv1connect.RelayServiceUpdateRelayProcedure,
		adminv1connect.RelayServiceDeleteRelayProcedure,
	},
	"subscription_app_upsert":      {adminv1connect.SubscriptionServiceUpdateSubscriptionSettingsProcedure},
	"subscription_app_remove":      {adminv1connect.SubscriptionServiceUpdateSubscriptionSettingsProcedure},
	"subscription_rules_set":       {adminv1connect.SubscriptionServiceUpdateSubscriptionSettingsProcedure},
	"subscription_texts_set":       {adminv1connect.SubscriptionServiceUpdateSubscriptionSettingsProcedure},
	"subscription_link_limits_set": {adminv1connect.SubscriptionServiceUpdateSubscriptionSettingsProcedure},
	"subscription_page_set":        {adminv1connect.SubscriptionServiceUpdateSubscriptionSettingsProcedure},
	"subscription_routing_set":     {adminv1connect.SubscriptionServiceUpdateSubscriptionSettingsProcedure},
	"dns_settings_set":             {adminv1connect.SubscriptionServiceUpdateSubscriptionSettingsProcedure},
	"group_update":                 {adminv1connect.GroupServiceUpdateGroupProcedure},
	"node_sharing_set":             {adminv1connect.GroupServiceSetNodeSharingProcedure},
	"dns_preset_create":            {adminv1connect.DnsServiceCreateDnsPresetProcedure},
	"dns_preset_update":            {adminv1connect.DnsServiceUpdateDnsPresetProcedure},
	"dns_preset_delete":            {adminv1connect.DnsServiceDeleteDnsPresetProcedure},
	"resolver_rules_set":           {adminv1connect.DnsServiceSetResolverRulesProcedure},
	"announcement_upsert":          {adminv1connect.SubscriptionServiceCreateAnnouncementProcedure, adminv1connect.SubscriptionServiceUpdateAnnouncementProcedure},
	"announcement_delete":          {adminv1connect.SubscriptionServiceDeleteAnnouncementProcedure},
	"node_update":                  {adminv1connect.NodeServiceUpdateNodeProcedure, adminv1connect.ProfileServiceUpdateInboundProcedure},
	"profile_create": {
		adminv1connect.ProfileServiceCreateProfileProcedure,
		adminv1connect.ProfileServiceCreateInboundProcedure,
		adminv1connect.ProfileServiceDeleteInboundProcedure,
		adminv1connect.ProfileServiceDeleteProfileProcedure,
		adminv1connect.GroupServiceUpdateGroupProcedure,
	},
	"profile_update": {adminv1connect.ProfileServiceUpdateProfileProcedure},
	"profile_deploy": {
		adminv1connect.ProfileServiceCreateInboundProcedure,
		adminv1connect.ProfileServiceDeleteInboundProcedure,
		adminv1connect.GroupServiceUpdateGroupProcedure,
	},
	MihomoTemplateTool:     {adminv1connect.SubscriptionServiceUpdateSubscriptionSettingsProcedure},
	UserNotifySettingsTool: {UserNotifyApplyProcedure},
	UserBroadcastTool:      {UserNotifySendBroadcastProcedure},
}

// tokenProcedureRoles is narrower than the signed-in admin policy: the MCP projection for GetWarp omits its node
// addresses and public key, so readonly tokens may ask the MCP server for that redacted view without opening GetWarp
// to readonly panel sessions.
var tokenProcedureRoles = map[string]string{
	adminv1connect.WarpServiceGetWarpProcedure: store.RoleReadonly,
	// The relay reads: the MCP views leave out the exit's address, so a readonly token may ask for them.
	adminv1connect.RelayServiceListRelaysProcedure:          store.RoleReadonly,
	adminv1connect.RelayServiceListRelayCandidatesProcedure: store.RoleReadonly,
	// The settings of the notices to people are the owner's in the admin UI; a helper's token may make the plan (user_notify_settings_set_plan)
	// and the owner's approval lets its apply through (TokenAccessApproved; the handler asks for the owner or that approved plan).
	UserNotifyApplyProcedure:         store.RoleHelper,
	UserNotifySendBroadcastProcedure: store.RoleHelper,
}

// TokenProcedureRole is the minimum profile role for a token to call a procedure. It may be narrower than
// ProcedureRole when the MCP layer safely projects a response before returning it.
func TokenProcedureRole(path string) string {
	if role, ok := tokenProcedureRoles[path]; ok {
		return role
	}
	return ProcedureRole(path)
}

// ProcedureRole is the lowest role that may call a procedure: "readonly", "helper" or "owner". Unknown
// procedures need the owner.
func ProcedureRole(path string) string {
	switch levelOf(path) {
	case levelRead:
		return store.RoleReadonly
	case levelWrite:
		return store.RoleHelper
	}
	return store.RoleOwner
}

// NeedsStepUp reports whether the procedure or a plain HTTP backup transfer asks for a step-up.
func NeedsStepUp(path string) bool {
	return path == BackupDownloadProcedure || path == BackupUploadProcedure || stepUpProcedures[path]
}

// TokenAccess says how a token may reach a procedure: TokenAccessDirect, TokenAccessApproved or TokenAccessPlanning; ok
// is false when the procedure is closed to tokens.
func TokenAccess(path string) (access int, ok bool) {
	access, ok = tokenProcedures[path]
	return access, ok
}

// DirectTokenProcedures is every procedure a token reaches over the plain API (TokenAccessDirect), sorted: the end-to-end test of
// node addresses calls each of them.
func DirectTokenProcedures() []string {
	var out []string
	for path, access := range tokenProcedures {
		if access == TokenAccessDirect {
			out = append(out, path)
		}
	}
	sort.Strings(out)
	return out
}

// profileRole is the role a token profile acts with. An unknown profile acts as readonly.
func profileRole(profile string) string {
	switch profile {
	case store.ProfileAdmin:
		return store.RoleOwner
	case store.ProfileOperator:
		return store.RoleHelper
	}
	return store.RoleReadonly
}

// TokenProfileRole returns the role represented by a token profile.
func TokenProfileRole(profile string) string { return profileRole(profile) }
