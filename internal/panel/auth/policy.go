package auth

import (
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// BackupDownloadProcedure is the plain HTTP archive route mounted beside Connect services.
const BackupDownloadProcedure = "/backup/download"
const BackupUploadProcedure = "/backup/upload"

// The ProbeService procedures (proto/mistgate/probe/v1) as strings: importing probev1connect here would put the generated
// messages into the Cloudflare Workers, which have no room for them and never serve the service. A test compares them with the
// generated names.
const (
	PathProbeProcedure    = "/mistgate.probe.v1.ProbeService/PathProbe"
	NodeTraceProcedure    = "/mistgate.probe.v1.ProbeService/NodeTrace"
	NodeDnsCheckProcedure = "/mistgate.probe.v1.ProbeService/NodeDnsCheck"
	PathSpeedProcedure    = "/mistgate.probe.v1.ProbeService/PathSpeed"

	PathSpeedResultsProcedure = "/mistgate.probe.v1.ProbeService/PathSpeedResults"

	ChannelMeasurePlanProcedure   = "/mistgate.probe.v1.ProbeService/ChannelMeasurePlan"
	ChannelMeasureStartProcedure  = "/mistgate.probe.v1.ProbeService/ChannelMeasureStart"
	ChannelMeasureStatusProcedure = "/mistgate.probe.v1.ProbeService/ChannelMeasureStatus"
	ChannelMeasureCancelProcedure = "/mistgate.probe.v1.ProbeService/ChannelMeasureCancel"

	NodeSniScanProcedure = "/mistgate.probe.v1.ProbeService/NodeSniScan"
)

// The AssistantService procedures (proto/mistgate/admin/v1/assistant.proto) as strings, for the same reason: the generated code is
// the VPS edition's only (the build line at the top of the proto). A test compares them with the generated names.
const (
	AssistantServicePath = "/mistgate.admin.v1.AssistantService/"

	AssistantGetAccessProcedure              = AssistantServicePath + "GetAssistantAccess"
	AssistantGetSettingsProcedure            = AssistantServicePath + "GetAssistantSettings"
	AssistantUpdateSettingsProcedure         = AssistantServicePath + "UpdateAssistantSettings"
	AssistantSetNodeAddressesProcedure       = AssistantServicePath + "SetAssistantNodeAddresses"
	AssistantSetProviderKeyProcedure         = AssistantServicePath + "SetProviderKey"
	AssistantRemoveProviderKeyProcedure      = AssistantServicePath + "RemoveProviderKey"
	AssistantListProviderModelsProcedure     = AssistantServicePath + "ListProviderModels"
	AssistantListConversationsProcedure      = AssistantServicePath + "ListConversations"
	AssistantRecentQuestionsProcedure        = AssistantServicePath + "RecentQuestions"
	AssistantGetConversationProcedure        = AssistantServicePath + "GetConversation"
	AssistantDeleteConversationProcedure     = AssistantServicePath + "DeleteConversation"
	AssistantDeleteAllConversationsProcedure = AssistantServicePath + "DeleteAllConversations"
	AssistantChatProcedure                   = AssistantServicePath + "Chat"
	AssistantStopTurnProcedure               = AssistantServicePath + "StopTurn"
	AssistantApplyPlanProcedure              = AssistantServicePath + "ApplyPlan"
	AssistantDismissPlanProcedure            = AssistantServicePath + "DismissPlan"
	AssistantCancelFollowUpProcedure         = AssistantServicePath + "CancelFollowUp"
	AssistantListMemoryProcedure             = AssistantServicePath + "ListMemory"
	AssistantSaveMemoryProcedure             = AssistantServicePath + "SaveMemory"
	AssistantDeleteMemoryProcedure           = AssistantServicePath + "DeleteMemory"
	AssistantUndoMemoryProcedure             = AssistantServicePath + "UndoMemory"
	AssistantForgetAllProcedure              = AssistantServicePath + "ForgetAll"
)

// level is how much of the admin API a procedure needs.
type level int

const (
	// levelRead: any signed-in admin, readonly included. Reads, and the admin's own account (passkeys,
	// sessions, step-up): nothing that changes the fleet, the users or the settings of the installation.
	levelRead level = iota
	// levelWrite: owner or helper. Changes users, groups and what nodes run day to day.
	levelWrite
	// levelOwner: the owner only. Infrastructure (enrolling and retiring nodes, profiles and inbounds, logs),
	// the installation's identity and security, the audit log.
	levelOwner
)

// procedureLevels is the role policy, one entry per admin procedure. RequireSession enforces it on every
// request; a procedure that is not listed here needs the owner (fail closed), and TestEveryProcedureHasAPolicy
// fails until a new RPC is given a level on purpose. The public procedures (publicProcedures) bypass it.
var procedureLevels = map[string]level{
	// AuthService: own account.
	adminv1connect.AuthServiceMeProcedure:               levelRead,
	adminv1connect.AuthServiceListPasskeysProcedure:     levelRead,
	adminv1connect.AuthServiceBeginAddPasskeyProcedure:  levelRead, // also needs a step-up
	adminv1connect.AuthServiceFinishAddPasskeyProcedure: levelRead,
	adminv1connect.AuthServiceRemovePasskeyProcedure:    levelRead, // also needs a step-up
	adminv1connect.AuthServiceListSessionsProcedure:     levelRead,
	adminv1connect.AuthServiceEndSessionProcedure:       levelRead, // another session: also needs a step-up
	adminv1connect.AuthServiceEndOtherSessionsProcedure: levelRead, // also needs a step-up
	adminv1connect.AuthServiceBeginStepUpProcedure:      levelRead,
	adminv1connect.AuthServiceFinishStepUpProcedure:     levelRead,

	// AuthService: own account, the password + authenticator-code login (credentials.go).
	adminv1connect.AuthServiceGetPasswordLoginProcedure:     levelRead,
	adminv1connect.AuthServiceChangePasswordProcedure:       levelRead, // also needs a step-up and the current password
	adminv1connect.AuthServiceBeginTotpEnrollmentProcedure:  levelRead, // also needs a step-up
	adminv1connect.AuthServiceFinishTotpEnrollmentProcedure: levelRead,

	// AuthService: installation.
	adminv1connect.AuthServiceListAuditProcedure:              levelOwner,
	adminv1connect.AuthServiceGetSecuritySettingsProcedure:    levelOwner,
	adminv1connect.AuthServiceUpdateSecuritySettingsProcedure: levelOwner,

	adminv1connect.InstanceServiceGetInstanceProcedure:    levelRead,
	adminv1connect.InstanceServiceUpdateInstanceProcedure: levelOwner,
	adminv1connect.InstanceServiceEncodeQrProcedure:       levelRead, // draws a text the caller sends; keeps nothing

	adminv1connect.FleetServiceOverviewProcedure:   levelRead,
	adminv1connect.FleetServiceListEventsProcedure: levelRead,

	adminv1connect.NodeServiceListNodesProcedure:          levelRead,
	adminv1connect.NodeServiceSetNodeOrderProcedure:       levelOwner,
	adminv1connect.NodeServiceGetNodeProcedure:            levelRead,
	adminv1connect.NodeServiceGetNodeConnectionsProcedure: levelRead, // counts only, no address
	adminv1connect.NodeServiceGetNodeJournalProcedure:     levelRead, // addresses cut on the node and in the panel
	adminv1connect.NodeServiceGetNodeRuntimeProcedure:     levelRead, // desired vs applied: hashes, states, no address or pin
	adminv1connect.NodeServiceGetNodeHostHistoryProcedure: levelRead, // hourly host load
	adminv1connect.NodeServiceGetPathLossProcedure:        levelRead, // node names, never addresses
	adminv1connect.NodeServiceGetResolverFleetProcedure:   levelRead, // states and counts, no address
	// On-demand probes between nodes send test traffic (rate-limited, one per pair): day-to-day work like "check now".
	PathProbeProcedure:    levelWrite, // node names only, never addresses
	NodeTraceProcedure:    levelWrite, // hops with their round trip, no router address
	NodeDnsCheckProcedure: levelWrite, // resolver timings of the doctor's control domains
	PathSpeedProcedure:    levelOwner, // moves up to 32 MB between two nodes: owner only, and for tokens only through an approved plan (policy_tokens.go)
	// The kept figures of those tests: node names and numbers, nothing is sent.
	PathSpeedResultsProcedure: levelRead,
	// The channel measure of a node: 8 streams for 10 s each way against up to three nodes (up to 2 GiB a direction). Starting and
	// stopping it is the owner's; the plan and the status move nothing.
	ChannelMeasurePlanProcedure:   levelRead,
	ChannelMeasureStartProcedure:  levelOwner, // fills the links of the node and its partners: owner only, and for tokens only through an approved plan
	ChannelMeasureStatusProcedure: levelRead,
	ChannelMeasureCancelProcedure: levelOwner, // closed to tokens: only the owner's screen stops a run
	// The neighbour scan of a node: the node connects to up to 253 addresses of its /24 that are not the owner's, which a hoster may
	// read as a port scan. Starting it is the owner's, like the profile it serves; a token of the admin profile reads the last result
	// and starts a scan directly (the MCP tool node_neighbor_sites says so), the same call.
	NodeSniScanProcedure: levelOwner,
	adminv1connect.NodeServiceGetFleetConnectionsProcedure: levelRead,  // counts only, no address
	adminv1connect.NodeServiceGetNetworksProcedure:         levelRead,  // ASNs and counts only, no address
	adminv1connect.NodeServiceUpdateNodeProcedure:          levelWrite, // the handler refuses a helper that sets client_ipv6 (where people seem to come from) or the node resolver, or moves the address: owner only
	adminv1connect.NodeServiceSetNodeDecoyModeProcedure:    levelOwner,
	adminv1connect.NodeServiceUploadNodeDecoyProcedure:     levelOwner,
	adminv1connect.NodeServiceSetNodesDecoyModeProcedure:   levelOwner,
	adminv1connect.NodeServiceRestartInboundsProcedure:     levelWrite,
	adminv1connect.NodeServiceCheckPortsProcedure:          levelWrite,
	adminv1connect.NodeServiceCheckIpv6Procedure:           levelOwner, // sends test packets to an address of the node; MCP only for tokens (policy_tokens.go)
	adminv1connect.NodeServiceUpdateIpv6EntryProcedure:     levelOwner, // changes what every subscription of the node holds; only through the owner's approval for tokens
	FirewallPlanProcedure:                                  levelOwner, // the firewall changes who reaches the server: owner only, closed to tokens
	FirewallEnableProcedure:                                levelOwner, // step-up (policy_tokens.go)
	FirewallConfirmProcedure:                               levelOwner,
	FirewallCheckProcedure:                                 levelOwner, // confirms while an enable waits
	FirewallSetExceptionsProcedure:                         levelOwner,
	FirewallDisableProcedure:                               levelOwner, // step-up
	SubMirrorListProcedure:                                 levelOwner, // a token gets it without the address (it holds the secret path)
	SubMirrorCheckProcedure:                                levelOwner,
	SubMirrorSetProcedure:                                  levelOwner, // step-up
	SubMirrorRemoveProcedure:                               levelOwner, // step-up
	// The routers' gate and the remote sign-ins (policy_routergate.go): all the owner's, all closed to tokens.
	RouterGateGetProcedure:                              levelOwner,
	RouterGateCheckProcedure:                            levelOwner,
	RouterGateSetProcedure:                              levelOwner, // step-up
	RouterGateRemoveProcedure:                           levelOwner, // step-up
	RouterLoginGetProcedure:                             levelOwner, // may answer with the link that signs in
	RouterLoginOpenProcedure:                            levelOwner, // step-up
	RouterLoginCloseProcedure:                           levelOwner,
	adminv1connect.NodeServicePrepareAwgKernelProcedure: levelOwner, // installs packages on the node as root, like ApplyFix; closed to tokens (policy_tokens.go)
	adminv1connect.NodeServiceMeasureBandwidthProcedure: levelOwner, // makes the node push up to 1 GB through a public server; closed to tokens (policy_tokens.go)
	adminv1connect.NodeServiceCreateEnrollmentProcedure: levelOwner, // hands out the means to run an agent as a node
	adminv1connect.NodeServiceRetireNodeProcedure:       levelOwner,
	adminv1connect.NodeServiceStreamLogsProcedure:       levelOwner, // node logs carry client addresses

	// ProvisioningService can install a root agent over SSH or change server SSH keys; every operation is owner-only.
	adminv1connect.ProvisioningServiceGetSSHFingerprintProcedure:        levelOwner,
	adminv1connect.ProvisioningServiceGetPanelSSHKeyProcedure:           levelOwner,
	adminv1connect.ProvisioningServiceCheckSSHProcedure:                 levelOwner, // sends a root password after host-key confirmation; also needs step-up
	adminv1connect.ProvisioningServiceStartNodeProvisionProcedure:       levelOwner, // installs a root service; also needs step-up
	adminv1connect.ProvisioningServiceRetryNodeProvisionProcedure:       levelOwner, // resumes a root installation; also needs step-up
	adminv1connect.ProvisioningServiceGetNodeProvisionProcedure:         levelOwner,
	adminv1connect.ProvisioningServiceListNodeProvisionsProcedure:       levelOwner,
	adminv1connect.ProvisioningServiceListNodeProvisionEventsProcedure:  levelOwner,
	adminv1connect.ProvisioningServiceListNodeServerAccessProcedure:     levelOwner,
	adminv1connect.ProvisioningServiceListNodeServerKeysProcedure:       levelOwner,
	adminv1connect.ProvisioningServiceAddNodeServerKeyProcedure:         levelOwner,
	adminv1connect.ProvisioningServiceRemoveNodeServerKeyProcedure:      levelOwner,
	adminv1connect.ProvisioningServiceAttachNodeServerAccessProcedure:   levelOwner,
	adminv1connect.ProvisioningServiceRotateNodeServerPasswordProcedure: levelOwner, // SSH credentials need approval and step-up
	adminv1connect.ProvisioningServiceRevealNodeServerPasswordProcedure: levelOwner, // credential reveal is owner-only and needs step-up
	adminv1connect.ProvisioningServiceForgetNodeServerAccessProcedure:   levelOwner, // deletes a saved credential; needs step-up

	adminv1connect.ProvisioningServiceGetPanelSSHKeyRotationProcedure:    levelOwner,
	adminv1connect.ProvisioningServiceStartPanelSSHKeyRotationProcedure:  levelOwner, // changes authorized_keys on every node; needs step-up
	adminv1connect.ProvisioningServiceRetryPanelSSHKeyRotationProcedure:  levelOwner, // needs step-up
	adminv1connect.ProvisioningServiceFinishPanelSSHKeyRotationProcedure: levelOwner, // gives up the key login to nodes; needs step-up

	adminv1connect.ProfileServiceListProtocolsProcedure:          levelRead,
	adminv1connect.ProfileServiceListProfilesProcedure:           levelRead,
	adminv1connect.ProfileServiceSetProfileOrderProcedure:        levelOwner,
	adminv1connect.ProfileServiceGetProfileProcedure:             levelRead, // secrets come back masked
	adminv1connect.ProfileServicePreviewProfileProcedure:         levelRead, // masked too
	adminv1connect.ProfileServiceCreateProfileProcedure:          levelOwner,
	adminv1connect.ProfileServiceUpdateProfileProcedure:          levelOwner,
	adminv1connect.ProfileServiceDeleteProfileProcedure:          levelOwner,
	adminv1connect.ProfileServiceCreateInboundProcedure:          levelOwner,
	adminv1connect.ProfileServiceUpdateInboundProcedure:          levelOwner,
	adminv1connect.ProfileServiceDeleteInboundProcedure:          levelOwner,
	adminv1connect.ProfileServiceRemoveProfileFromNodesProcedure: levelOwner, // DeleteInbound for a list, and DeleteProfile after it
	adminv1connect.ProfileServiceTwinProfileProcedure:            levelOwner, // CreateProfile + CreateInbound + UpdateGroup in one
	adminv1connect.ProfileServiceGetDnsTunnelRecordsProcedure:    levelRead,  // the records of a zone, and with check the public DNS's answers about them: no secret, no change

	adminv1connect.GroupServiceListGroupsProcedure:  levelRead,
	adminv1connect.GroupServiceCreateGroupProcedure: levelWrite,
	adminv1connect.GroupServiceUpdateGroupProcedure: levelWrite,
	adminv1connect.GroupServiceDeleteGroupProcedure: levelWrite,
	// Who a node is handed out to is a group edit, with the same rights as UpdateGroup.
	adminv1connect.GroupServiceSetNodeSharingProcedure: levelWrite,

	// DnsService: presets decide which resolvers a user's traffic trusts, so editing them is owner-only;
	// choosing one for a user or group is a user/group edit (levelWrite above).
	adminv1connect.DnsServiceListDnsPresetsProcedure:  levelRead,
	adminv1connect.DnsServiceCreateDnsPresetProcedure: levelOwner,
	adminv1connect.DnsServiceUpdateDnsPresetProcedure: levelOwner,
	adminv1connect.DnsServiceDeleteDnsPresetProcedure: levelOwner,
	// DNS per server for the person (what the user page offers on a node, and what people picked): which resolvers a node
	// offers is the owner's call like the presets themselves; reading is for everyone, and removing a person's picks is a
	// user edit (levelWrite). None of it is open to tokens (policy_tokens.go).
	adminv1connect.DnsServiceListNodeDnsOptionsProcedure:  levelRead,
	adminv1connect.DnsServiceSetNodeDnsOptionsProcedure:   levelOwner,
	adminv1connect.DnsServiceGetUserDnsChoicesProcedure:   levelRead,
	adminv1connect.DnsServiceResetUserDnsChoicesProcedure: levelWrite,
	// The owner's own rules of the node resolver's blocking: what the whole fleet answers, so writing them is the owner's.
	adminv1connect.DnsServiceGetResolverRulesProcedure: levelRead,
	adminv1connect.DnsServiceSetResolverRulesProcedure: levelOwner,
	// The ad block lists: every admin reads how they stand and asks what they do with a name; a new download is the owner's.
	adminv1connect.DnsServiceGetAdblockListsProcedure:    levelRead,
	adminv1connect.DnsServiceCheckAdblockDomainProcedure: levelRead,
	adminv1connect.DnsServiceRetryAdblockListsProcedure:  levelOwner,

	// SubscriptionService: readonly may read; owner and helper change how subscriptions look.
	adminv1connect.SubscriptionServiceGetSubscriptionSettingsProcedure:    levelRead,
	adminv1connect.SubscriptionServiceUpdateSubscriptionSettingsProcedure: levelWrite,
	adminv1connect.SubscriptionServiceListClientsProcedure:                levelRead,
	adminv1connect.SubscriptionServiceTestUserAgentProcedure:              levelRead,
	adminv1connect.SubscriptionServicePreviewResponseHeadersProcedure:     levelRead,
	adminv1connect.SubscriptionServicePreviewMihomoTemplateProcedure:      levelRead, // builds a profile from a draft and writes nothing
	adminv1connect.SubscriptionServicePreviewRoutingProfileProcedure:      levelRead, // reads a pasted profile and writes nothing
	// The announcements of the user page: every admin reads them; only the owner writes them.
	adminv1connect.SubscriptionServiceListAnnouncementsProcedure:  levelRead,
	adminv1connect.SubscriptionServiceCreateAnnouncementProcedure: levelOwner,
	adminv1connect.SubscriptionServiceUpdateAnnouncementProcedure: levelOwner,
	adminv1connect.SubscriptionServiceDeleteAnnouncementProcedure: levelOwner,

	// HealthService: reads for every role; mute, "check now" and "run doctor" are day-to-day work; a fix
	// changes host configuration or drops sessions, so the owner (restart_inbound may later be relaxed
	// for helpers with an in-handler check).
	adminv1connect.HealthServiceListAlertsProcedure:   levelRead,
	adminv1connect.HealthServiceGetChecksProcedure:    levelRead,
	adminv1connect.HealthServiceGetDoctorProcedure:    levelRead,
	adminv1connect.HealthServiceMuteAlertProcedure:    levelWrite,
	adminv1connect.HealthServiceDismissAlertProcedure: levelWrite, // Close: like a mute, day-to-day work
	adminv1connect.HealthServiceRunChecksNowProcedure: levelWrite,
	adminv1connect.HealthServiceRunDoctorProcedure:    levelWrite,
	adminv1connect.HealthServiceApplyFixProcedure:     levelOwner,
	// "This is normal for this node" quiets a warning like a mute does, only for longer: day-to-day work too.
	adminv1connect.HealthServiceAcceptDoctorItemProcedure:   levelWrite,
	adminv1connect.HealthServiceUnacceptDoctorItemProcedure: levelWrite,

	// GlobalpingService: the integration that sends node addresses to a third party. All of it is the owner's; changing it
	// also needs a step-up (the handlers). Not open to tokens (policy_tokens.go).
	adminv1connect.GlobalpingServiceGetGlobalpingProcedure:        levelOwner,
	adminv1connect.GlobalpingServiceUpdateGlobalpingProcedure:     levelOwner, // also needs a step-up
	adminv1connect.GlobalpingServiceDisconnectGlobalpingProcedure: levelOwner, // also needs a step-up
	adminv1connect.GlobalpingServiceTestGlobalpingProcedure:       levelOwner,
	// Cheburcheck sends node IPv4 addresses to a third party; all controls are owner-only, and settings changes need a step-up.
	adminv1connect.CheburcheckServiceGetCheburcheckProcedure:        levelOwner,
	adminv1connect.CheburcheckServiceUpdateCheburcheckProcedure:     levelOwner, // also needs a step-up
	adminv1connect.CheburcheckServiceDisconnectCheburcheckProcedure: levelOwner, // also needs a step-up
	adminv1connect.CheburcheckServiceTestCheburcheckProcedure:       levelOwner,
	// Bsbord is a paid source that sends node addresses to a third party. It is owner-only; changing or disconnecting it
	// needs the handlers' step-up. None of its procedures are available to tokens.
	adminv1connect.BsbordServiceGetBsbordProcedure:        levelOwner,
	adminv1connect.BsbordServiceUpdateBsbordProcedure:     levelOwner, // also needs a step-up
	adminv1connect.BsbordServiceTestBsbordProcedure:       levelOwner,
	adminv1connect.BsbordServiceListBsbordUnitsProcedure:  levelOwner,
	adminv1connect.BsbordServicePreviewBsbordProcedure:    levelOwner,
	adminv1connect.BsbordServiceDisconnectBsbordProcedure: levelOwner, // also needs a step-up
	// BlocklistService: the block-list source of the country check. It sends nothing anywhere (the lists are downloaded, no
	// address goes out), but it is an integration like the other, so all of it is the owner's; changing it also needs a step-up
	// (the handlers). Not open to tokens (policy_tokens.go).
	adminv1connect.BlocklistServiceGetBlocklistProcedure:        levelOwner,
	adminv1connect.BlocklistServiceUpdateBlocklistProcedure:     levelOwner, // also needs a step-up
	adminv1connect.BlocklistServiceDisconnectBlocklistProcedure: levelOwner, // also needs a step-up
	adminv1connect.BlocklistServiceTestBlocklistProcedure:       levelOwner,
	// TspuProbeService: the TSPU probe of the country check. A node of the owner inside the country sends SYNs to the other nodes;
	// nothing goes to a third party. All of it is the owner's; changing it also needs a step-up (the handlers). Not open to tokens
	// (policy_tokens.go).
	adminv1connect.TspuProbeServiceGetTspuProbeProcedure:        levelOwner,
	adminv1connect.TspuProbeServiceUpdateTspuProbeProcedure:     levelOwner, // also needs a step-up
	adminv1connect.TspuProbeServiceDisconnectTspuProbeProcedure: levelOwner, // also needs a step-up
	adminv1connect.TspuProbeServiceTestTspuProbeProcedure:       levelOwner,
	// ClientProbeService: the kl!ck reports, what the people who use the app send of the servers from their own networks. The
	// counts are a read like GetChecks (every role, and tokens: the MCP tool klick_reports); the switch and Disconnect are the
	// owner's and need a step-up (the handlers).
	adminv1connect.ClientProbeServiceGetClientProbeProcedure:        levelRead,
	adminv1connect.ClientProbeServiceUpdateClientProbeProcedure:     levelOwner, // also needs a step-up
	adminv1connect.ClientProbeServiceDisconnectClientProbeProcedure: levelOwner, // also needs a step-up
	// ClientApiService: the client API discovery switch is a read for every role and token; changing it belongs to the owner and needs a step-up.
	adminv1connect.ClientApiServiceGetClientApiProcedure:    levelRead,
	adminv1connect.ClientApiServiceUpdateClientApiProcedure: levelOwner,
	// ClientCompatService: the client catalogue and the list of devices below its line are reads for every role; ListOutdatedDevices is
	// also open to tokens (the MCP tool outdated_devices). Changing the table belongs to the owner and needs a step-up.
	adminv1connect.ClientCompatServiceGetClientCompatProcedure:     levelRead,
	adminv1connect.ClientCompatServiceListOutdatedDevicesProcedure: levelRead,
	adminv1connect.ClientCompatServiceUpdateClientCompatProcedure:  levelOwner,
	// CountryReachabilityService: the country every source of the country check looks from. Owner's; it sends nothing anywhere,
	// so no step-up. Not open to tokens. The history of the verdicts is a read like GetChecks: every role, and tokens.
	adminv1connect.CountryReachabilityServiceGetCountryReachabilityProcedure:    levelOwner,
	adminv1connect.CountryReachabilityServiceUpdateCountryReachabilityProcedure: levelOwner,
	adminv1connect.CountryReachabilityServiceGetReachabilityHistoryProcedure:    levelRead,

	// RelayService: the ports a node forwards, unchanged, to servers on other nodes. Where people can come in is the owner's
	// call, like profiles and inbounds; the entry node sees who connects. All of it is the owner's. Tokens reach it only through
	// the MCP tools (policy_tokens.go): the reads and the check in-process, the changes through the owner's approval.
	adminv1connect.RelayServiceListRelaysProcedure:          levelOwner,
	adminv1connect.RelayServiceCreateRelayProcedure:         levelOwner,
	adminv1connect.RelayServiceUpdateRelayProcedure:         levelOwner,
	adminv1connect.RelayServiceDeleteRelayProcedure:         levelOwner,
	adminv1connect.RelayServiceCheckRelayProcedure:          levelOwner,
	adminv1connect.RelayServiceListRelayCandidatesProcedure: levelOwner,

	// UpdateService: the page is readable by everyone; every change decides what code runs as root on all
	// nodes (or on the panel itself), so it is owner-only and the handler also requires a fresh step-up
	// (auth.Service.RequireStepUp, like passkey removal). Not relaxed for helpers.
	adminv1connect.UpdateServiceGetUpdatesProcedure:               levelRead,
	adminv1connect.UpdateServiceGetOsUpdatesProcedure:             levelRead,
	adminv1connect.UpdateServiceCheckPanelUpdateProcedure:         levelRead,
	adminv1connect.UpdateServiceStartOsRolloutProcedure:           levelOwner, // also needs a step-up
	adminv1connect.UpdateServicePauseOsRolloutProcedure:           levelOwner, // also needs a step-up
	adminv1connect.UpdateServiceResumeOsRolloutProcedure:          levelOwner, // also needs a step-up
	adminv1connect.UpdateServiceCancelOsRolloutProcedure:          levelOwner, // also needs a step-up
	adminv1connect.UpdateServiceRefreshOsUpdatesProcedure:         levelOwner, // no step-up: it installs nothing, and is rate-limited by the panel
	adminv1connect.UpdateServiceInstallPanelUpdateProcedure:       levelOwner, // also needs a step-up
	adminv1connect.UpdateServiceStartRolloutProcedure:             levelOwner, // also needs a step-up
	adminv1connect.UpdateServicePauseRolloutProcedure:             levelOwner, // also needs a step-up
	adminv1connect.UpdateServiceResumeRolloutProcedure:            levelOwner, // also needs a step-up
	adminv1connect.UpdateServiceCancelRolloutProcedure:            levelOwner, // also needs a step-up
	adminv1connect.UpdateServiceRollbackNodeProcedure:             levelOwner, // also needs a step-up
	adminv1connect.UpdateServiceRescanBundleProcedure:             levelOwner, // also needs a step-up (reads disk, but it is the trigger of what gets rolled out)
	adminv1connect.UpdateServiceScheduleNodeUpdateProcedure:       levelOwner, // also needs a step-up
	adminv1connect.UpdateServiceCancelNodeUpdateScheduleProcedure: levelOwner, // also needs a step-up
	adminv1connect.UpdateServiceSetUpdateTimezoneProcedure:        levelOwner, // also needs a step-up
	adminv1connect.UpdateServiceSetUpdateChannelProcedure:         levelOwner, // also needs a step-up; never available to tokens
	adminv1connect.UpdateServiceSetUpdateDownloadTimeoutProcedure: levelOwner, // also needs a step-up
	adminv1connect.UpdateServiceSetUpdateDownloadSourcesProcedure: levelOwner, // also needs a step-up

	// DeviceService: devices that hold their own keys. All of it is levelWrite, like the subscription link
	// (it is a user credential), and every call that returns a private key writes an audit row in the handler;
	// none of it may ever be offered to a bot or MCP scope.
	adminv1connect.DeviceServiceCreateAwgDeviceProcedure:  levelWrite,
	adminv1connect.DeviceServiceGetDeviceConfigsProcedure: levelWrite,
	adminv1connect.DeviceServiceRotateDeviceKeysProcedure: levelWrite,
	adminv1connect.DeviceServiceRenameDeviceProcedure:     levelWrite,
	adminv1connect.RouterServiceGetRouterProcedure:        levelRead,
	// A helper may ask for the commands that change nothing at home; what does is the owner's and gets a procedure of its own.
	adminv1connect.RouterServiceSendRouterCommandProcedure:   levelWrite,
	adminv1connect.RouterServiceCancelRouterCommandProcedure: levelWrite,

	// AwgService: stateless editor helpers, nothing is stored.
	adminv1connect.AwgServiceListMimicryPresetsProcedure:  levelRead,
	adminv1connect.AwgServiceGenerateObfuscationProcedure: levelRead,

	// WarpService: the owner only, all of it. Registering creates an account at Cloudflare and accepts its
	// terms on the owner's behalf; import carries a private key; delete destroys the account. Those three also
	// require a fresh step-up in the handler (auth.Service.RequireStepUp).
	adminv1connect.WarpServiceGetWarpProcedure:                      levelOwner,
	adminv1connect.WarpServiceRegisterWarpProcedure:                 levelOwner, // also needs a step-up
	adminv1connect.WarpServiceImportWarpProcedure:                   levelOwner, // also needs a step-up
	adminv1connect.WarpServiceSetWarpLicenseProcedure:               levelOwner, // also needs a step-up
	adminv1connect.WarpServiceSetWarpEnabledProcedure:               levelOwner,
	adminv1connect.WarpServiceRestartWarpProcedure:                  levelOwner,
	adminv1connect.WarpServiceRefreshWarpProcedure:                  levelOwner,
	adminv1connect.WarpServiceDeleteWarpProcedure:                   levelOwner, // also needs a step-up
	adminv1connect.WarpServiceGetWarpRegistrationParamsProcedure:    levelOwner,
	adminv1connect.WarpServiceUpdateWarpRegistrationParamsProcedure: levelOwner,

	// ApiTokenService and ApprovalService: the owner only, in the signed-in UI, never with a
	// token. Creating or changing a token's bulk or node-address permission, revoking a token and approving a change decide what an agent may do, so the handlers
	// also require a fresh step-up (auth.Service.RequireStepUp). Rejecting is safe and needs none.
	adminv1connect.ApiTokenServiceCreateApiTokenProcedure:           levelOwner, // also needs a step-up
	adminv1connect.ApiTokenServiceSetApiTokenBulkProcedure:          levelOwner, // also needs a step-up
	adminv1connect.ApiTokenServiceSetApiTokenNodeAddressesProcedure: levelOwner, // also needs a step-up
	adminv1connect.ApiTokenServiceListApiTokensProcedure:            levelOwner,
	adminv1connect.ApiTokenServiceRevokeApiTokenProcedure:           levelOwner, // also needs a step-up
	adminv1connect.ApprovalServiceListApprovalsProcedure:            levelOwner,
	adminv1connect.ApprovalServiceApproveProcedure:                  levelOwner, // also needs a step-up
	adminv1connect.ApprovalServiceRejectProcedure:                   levelOwner,

	// IntegrationStatusService: every admin reads it; the rows only the owner may see come as needs_owner (the handler decides, by
	// the role of the signed-in admin or of the token).
	adminv1connect.IntegrationStatusServiceGetIntegrationStatusProcedure: levelRead,

	// ProposalService (policy_proposal.go): the reads are any admin's, the four decisions the owner's.
	ProposalListProcedure:          levelRead,
	ProposalGetAutomationProcedure: levelRead,
	ProposalAcceptProcedure:        levelOwner,
	ProposalRejectProcedure:        levelOwner,
	ProposalRevertProcedure:        levelOwner,
	ProposalSetAutomationProcedure: levelOwner, // also needs a step-up, only to choose AUTO

	// Backups hold the panel database and encrypted server credentials. Only the owner can manage them.
	adminv1connect.BackupServiceGetBackupSettingsProcedure:    levelOwner,
	adminv1connect.BackupServiceUpdateBackupSettingsProcedure: levelOwner, // also needs a step-up
	adminv1connect.BackupServiceTestBackupStorageProcedure:    levelOwner, // writes and deletes a probe object; also needs a step-up
	adminv1connect.BackupServiceCreateBackupProcedure:         levelOwner, // exports sensitive installation state; also needs a step-up
	adminv1connect.BackupServiceListBackupsProcedure:          levelOwner,
	adminv1connect.BackupServicePrepareRestoreProcedure:       levelOwner,
	adminv1connect.BackupServiceConfirmRestoreProcedure:       levelOwner, // also needs a step-up
	adminv1connect.BackupServiceListKeptDataProcedure:         levelOwner,
	adminv1connect.BackupServiceDeleteKeptDataProcedure:       levelOwner, // also needs a step-up
	adminv1connect.BackupServiceGetRestoreResultProcedure:     levelOwner,

	// TelegramService: setting the bot is the owner's (it decides where alerts go; also needs a step-up); linking, unlinking and
	// switching alerts is each admin's own account, any role, like passkeys (linking also needs a step-up). Not open to tokens.
	adminv1connect.TelegramServiceGetTelegramProcedure:       levelRead,
	adminv1connect.TelegramServiceSetTelegramBotProcedure:    levelOwner,
	adminv1connect.TelegramServiceBeginTelegramLinkProcedure: levelRead,
	adminv1connect.TelegramServiceUnlinkTelegramProcedure:    levelRead,
	adminv1connect.TelegramServiceSetTelegramAlertsProcedure: levelRead,
	adminv1connect.TelegramServiceSendTelegramTestProcedure:  levelRead,
	// The bot of the people (notifications to users): the bot and the chat limit are the owner's, setting or clearing the bot also
	// needs a step-up; handing out a link and managing a person's chats is what a helper does for a user; reading is for everybody.
	UserNotifyTestBotProcedure:      levelOwner,
	UserNotifyGetBotProcedure:       levelRead,
	UserNotifySetBotProcedure:       levelOwner,
	UserNotifyClearBotProcedure:     levelOwner,
	UserNotifyBeginLinkProcedure:    levelWrite,
	UserNotifyCancelLinkProcedure:   levelWrite,
	UserNotifyListChatsProcedure:    levelRead,
	UserNotifyUnlinkChatProcedure:   levelWrite,
	UserNotifySetChatMutedProcedure: levelWrite,
	UserNotifyTestChatProcedure:     levelWrite,
	UserNotifySetChatLimitProcedure: levelOwner,
	UserNotifyListSamplesProcedure:  levelRead,
	UserNotifyGetKindsProcedure:     levelRead,
	UserNotifySetKindProcedure:      levelOwner,
	UserNotifyResetKindProcedure:    levelOwner,
	UserNotifyGetOverridesProcedure: levelRead,
	UserNotifySetOffProcedure:       levelOwner,
	UserNotifyListNoticesProcedure:  levelRead,
	UserNotifyListHistoryProcedure:  levelRead,
	UserNotifyApplyProcedure:        levelOwner,

	UserNotifyCheckBroadcastProcedure: levelRead,
	UserNotifySendBroadcastProcedure:  levelOwner,
	UserNotifyGetBroadcastProcedure:   levelRead,

	adminv1connect.UserServiceListUsersProcedure:           levelRead,
	adminv1connect.UserServiceGetUserProcedure:             levelRead,
	adminv1connect.UserServiceGetUserConnectionProcedure:   levelRead, // counts only, no address
	adminv1connect.UserServiceGetUserCauseProcedure:        levelRead, // codes and counts, no address
	adminv1connect.UserServiceCreateUserProcedure:          levelWrite,
	adminv1connect.UserServiceUpdateUserProcedure:          levelWrite,
	adminv1connect.UserServiceSetUsersEnabledProcedure:     levelWrite,
	adminv1connect.UserServiceExtendUsersProcedure:         levelWrite,
	adminv1connect.UserServiceSetUsersNodesProcedure:       levelWrite,
	adminv1connect.UserServiceResetUserTrafficProcedure:    levelWrite,
	adminv1connect.UserServiceRevokeDeviceProcedure:        levelWrite,
	adminv1connect.UserServiceUnblockDeviceProcedure:       levelWrite,
	adminv1connect.UserServiceDeleteUsersProcedure:         levelWrite,
	adminv1connect.UserServiceGetSubscriptionLinkProcedure: levelWrite, // the link is the user's credential
	adminv1connect.UserServiceGetTelegramLinksProcedure:    levelWrite, // a tg:// link carries the proxy secret
	adminv1connect.UserServiceIssueTelegramKeyProcedure:    levelWrite, // like the AmneziaVPN key calls: the key is a user credential
	adminv1connect.UserServiceRotateTelegramKeyProcedure:   levelWrite,
	adminv1connect.UserServiceRevokeTelegramKeyProcedure:   levelWrite,

	// AssistantService is a signed-in UI surface only; token access is deliberately absent from policy_tokens.go.
	AssistantGetAccessProcedure:              levelRead,
	AssistantGetSettingsProcedure:            levelOwner,
	AssistantUpdateSettingsProcedure:         levelOwner,
	AssistantSetNodeAddressesProcedure:       levelOwner, // also needs a step-up
	AssistantSetProviderKeyProcedure:         levelOwner,
	AssistantRemoveProviderKeyProcedure:      levelOwner,
	AssistantListProviderModelsProcedure:     levelOwner,
	AssistantListConversationsProcedure:      levelRead,
	AssistantRecentQuestionsProcedure:        levelRead,
	AssistantGetConversationProcedure:        levelRead,
	AssistantDeleteConversationProcedure:     levelRead,
	AssistantDeleteAllConversationsProcedure: levelRead,
	AssistantChatProcedure:                   levelRead,
	AssistantStopTurnProcedure:               levelRead,
	AssistantApplyPlanProcedure:              levelRead,
	AssistantDismissPlanProcedure:            levelRead,
	AssistantCancelFollowUpProcedure:         levelRead,
	AssistantListMemoryProcedure:             levelRead,
	AssistantSaveMemoryProcedure:             levelRead,
	AssistantDeleteMemoryProcedure:           levelRead,
	AssistantUndoMemoryProcedure:             levelRead,
	AssistantForgetAllProcedure:              levelRead,
}

// levelOf is the level a procedure path needs; unknown paths need the owner.
func levelOf(path string) level {
	if l, ok := procedureLevels[path]; ok {
		return l
	}
	return levelOwner
}

func levelForRole(role string) level {
	switch role {
	case store.RoleReadonly:
		return levelRead
	case store.RoleHelper:
		return levelWrite
	default:
		return levelOwner
	}
}

// roleAllows reports whether an admin with this role may call a procedure of this level. An unknown role
// may call nothing above read.
func roleAllows(role string, l level) bool {
	switch l {
	case levelRead:
		return true
	case levelWrite:
		return role == store.RoleOwner || role == store.RoleHelper
	}
	return role == store.RoleOwner
}
