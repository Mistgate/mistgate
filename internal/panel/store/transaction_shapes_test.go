//go:build !js

package store

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

var transactionShape1 = map[string]string{
	"decoy_site.go:CreateDecoySite":                  "A library-size guard precedes the bundle upsert, the site insert and its first version in one fixed batch.",
	"decoy_site.go:SetPanelDecoySource":              "A ready-site guard precedes the panel-source upsert in one fixed batch.",
	"decoy_site.go:SetDecoySiteReady":                "A not-in-use guard (for a draft) and a site guard precede the state change, the clearing of stale node references and the bundle collection in one fixed batch.",
	"decoy_site.go:AddDecoySiteVersion":              "A site guard precedes the bundle upsert, the new version, the site and node hash updates, the version pruning and the bundle collection in one fixed batch.",
	"decoy_site.go:RevertDecoySite":                  "A version guard precedes the copy of the old version as the newest one, the site and node hash updates, the pruning and the bundle collection in one fixed batch.",
	"decoy_site.go:DeleteDecoySite":                  "A not-in-use guard precedes the node reference clearing, the version and site deletion and the bundle collection in one fixed batch.",
	"decoy_site.go:AssignDecoySite":                  "A ready-site guard and a live-node guard per node precede the mode, site and hash updates and the bundle collection in one fixed batch.",
	"decoy_site.go:UnassignDecoySite":                "A guard per node (it serves this site) precedes the mode change, the site and hash clearing and the bundle collection in one fixed batch.",
	"restored.go:HoldRestoredWork":                   "Pauses the unfinished rollouts of restored data and ends or parks its other commands to nodes in one fixed, idempotent batch.",
	"admin.go:OfferSetupToken":                       "Inserts the supplied token hash only while no admin exists and reads it back, in one fixed batch.",
	"admin.go:OfferRecoveryToken":                    "Offers a recovery hash only while an admin exists, preserves earlier rows, and reads back its first expiry in one fixed batch.",
	"admin.go:ConsumeRecoveryToken":                  "A single live, unused-token UPDATE RETURNING spends the recovery token atomically.",
	"admin.go:PutSetupToken":                         "Replaces unused setup tokens and inserts the latest in one fixed batch.",
	"access_user.go:CreateUserWithKeys":              "Inserts the user, selected nodes, and optional initial key devices with credentials in one fixed batch.",
	"access_trusttunnel.go:AddTrustTunnelKey":        "A held-key and device-limit read precede a guarded counted-key insert in one retried batch.",
	"access_user.go:ResetUserPeriod":                 "The period and usage reset, guarded by the period that was read, precedes the status the stored row gives in one fixed batch.",
	"access_user.go:SetSubToken":                     "The token update and the insert of the notice link_rotated (a row only for a person with a chat, once per new token) run in one fixed batch, with the end of the open sign-ins to the person's routers.",
	"access_user.go:SetUsersNodes":                   "A live-node guard (for add) precedes the all_nodes switch, the own-list insert or the own-list delete in one fixed batch.",
	"access_user.go:DeleteUsers":                     "Deletes the user's network rows and the user in one fixed batch.",
	"access_linkdevice.go:SetLinkDeviceKeyHash":      "One UPDATE compare-and-swap changes key and enrol-token hashes only for the expected live link device.",
	"access_linkdevice.go:RevokeEnrolledLinkDevice":  "A live-device-by-key guard precedes the device, credential and AWG peer revocation in one atomic batch.",
	"access_profile.go:CreateInbound":                "A node-not-retired guard precedes the inbound insert and its retained-key clear in one fixed batch.",
	"access_profile.go:CreateGroup":                  "Computes an automatic color in the insert and replaces the profile set in one fixed batch.",
	"batch_native.go:runSQLBatch":                    "Runs one SQL transaction on the explicitly selected reader or writer pool.",
	"batch_d1.go:batchDurable":                       "D1 keeps a batch before it answers, so this is the batch itself.",
	"batch.go:retryGuarded":                          "Runs guarded batches and serializes local retries after a guard fails.",
	"device_park.go:ParkIdleDevices":                 "Releases the parked devices whose conditions ended and parks the idle ones of full people, each in one idempotent UPDATE, in one fixed batch.",
	"fleet_node.go:NodeDesired":                      "The desired revision update and node_sent digest upsert run in one fixed batch.",
	"fleet_node.go:NodeInSync":                       "The applied revision update and the session's live drift reset run in one fixed batch.",
	"node_resolver.go:SetNodeResolver":               "The report upsert and the read of the node's mark run in one fixed batch.",
	"node_decoy.go:UpdateNodeDecoyAgentState":        "A live-node guard precedes the confirmed agent mode and bundle hash update in one batch.",
	"fleet_events.go:RecordDeviceLimitReached":       "A user-history event is inserted only when that user's hourly window has no matching event.",
	"health.go:OpenAlert":                            "A fixed batch reopens a recent alert and upserts through the active-alert unique index.",
	"health.go:PutDoctor":                            "A fixed batch applies the report replacement and its doctor-result upserts.",
	"health.go:RollupDaily":                          "One SQL INSERT SELECT groups finished samples and inserts daily rows idempotently.",
	"node_dns.go:SetNodeOptions":                     "Replaces a node's offered presets with the input rows in one fixed batch.",
	"node_dns.go:SetLinkOptions":                     "Replaces the presets offered for the link apps with the input rows in one fixed batch.",
	"node_dns.go:ResetUserNodeChoices":               "Deletes a person's picks per node and for the link apps in one fixed batch.",
	"rows.go:execRows":                               "The pieces of one insert of many rows run in one fixed batch.",
	"port_check.go:PutTCPChecks":                     "Deletes a node's TCP check rows and inserts the new ones in one fixed batch.",
	"udp_path_loss.go:PutPortChecksAndUDPPathLosses": "Saves per-port verdicts and changes their path-loss rows together in one fixed batch.",
	"udp_path_loss.go:UpdateUDPPathLosses":           "Deletes cleared sender-to-target losses and upserts current path losses in one fixed batch.",
	"path_probe.go:AddNodeTrace":                     "Inserts the trace and drops the pair's traces beyond the newest 20 in one fixed batch.",
	"path_probe.go:AddNodeDNSRun":                    "Inserts the resolver run and drops the node's runs beyond the newest 24 in one fixed batch.",
	"debug_capture.go:BeginDebugCapture":             "A running-capture check precedes one fixed batch: drop the node's oldest captures and their lines, insert the new one.",
	"debug_capture.go:appendDebugLines":              "The capture's lines and counters share one fixed batch; sequenced reports guard the last accepted chunk so retries do not store it twice.",
	"debug_capture.go:PruneDebugCaptures":            "The old captures' lines and the captures themselves are deleted in one fixed batch.",
	"client_debug.go:PruneClientDebug":               "The old and orphaned requests' lines, the rows themselves and the lines left without a row are deleted in one fixed batch.",
	"relay.go:RelaysApplied":                         "The reported forwards of one entry update their rows (switched-on relays of that node only) in one fixed batch.",
	"relay_check.go:SetRelayCounters":                "Stores the current and previous readings plus each day's increments for enabled relays owned by the reporting entry in one fixed batch.",
	"provision.go:FinishCancelledNodeProvisionJob":   "The cancellation event and guarded state transition run in one fixed batch.",
	"provision.go:RequeueNodeProvisionJobs":          "Set-based event inserts and state updates requeue interrupted jobs in one fixed batch.",
	"provision.go:createNodeProvisionJob":            "The job insert and optional queued event run in one fixed batch.",
	"store.go:SetSettingsIfAbsent":                   "Inserts each missing setting and reads the stored values back in one batch.",
	"store.go:SetSettings":                           "Upserts the supplied settings in one fixed batch.",
	"store.go:SwapSetting":                           "A guard on the value read precedes the upsert of one setting in one fixed batch.",
	"store.go:writeSettingChanges":                   "Retention upserts and resets run in the same fixed atomic batch.",
	"network_hour.go:SaveNetworkMode":                "The mode change and any network-row deletion required by it run in one fixed batch.",
	"access_linkmode.go:SaveSubscriptionSettings":    "The settings upserts, the mode and, for STRICT, the revoke of every shared device run in one fixed batch.",
	"user_telegram.go:ClearUserTelegramBot":          "Deletes the chats, the pending link codes, the Telegram channel of the unfinished notices and the bot as one fixed batch.",
	"user_notice.go:LeaseDueUserNotices":             "One UPDATE ... RETURNING picks the due rows and claims them, so two callers never get one row.",
	"user_status.go:ProduceUserStatusNotices":        "One fixed batch of INSERT ... SELECT statements, one per kind; the dedupe key makes each row once, so a repeat or a second worker writes nothing twice.",
	"user_incident.go:ProduceUserIncidents":          "One fixed batch of twelve repeatable statements (resolve, open, notice, link, edit row); the unique open index and the dedupe keys make a repeat or a second worker write nothing twice.",
	"telegram.go:ClearTelegramBot":                   "Deletes links, pending link codes, and the bot as one fixed batch.",
	"telegram.go:UnlinkTelegram":                     "Deletes the chat link and pending link code as one fixed batch.",
	"token.go:RevokeAPIToken":                        "Revokes the token and cancels its open plans in one fixed batch.",
	"assistant.go:DeleteAssistantConversation":       "A fixed batch cancels a conversation's MCP plans and deletes its assistant plans, messages, follow-ups, and parent row together.",
	"assistant.go:DeleteAssistantConversations":      "A fixed batch cancels MCP plans and deletes selected conversations and their plan, message and follow-up rows together.",
	"assistant.go:RetainAssistantConversations":      "A fixed batch cancels expired MCP plans and deletes expired conversations and their plan, message and follow-up rows together.",
	"assistant_follow_up.go:ArmAssistantFollowUps":   "Follow-ups of applied plans get their time and those of plans that ended otherwise go, in one fixed batch.",
	"assistant.go:ReconcileAssistantBudget":          "Usage is added only for a live reservation, then that reservation is deleted in one fixed batch.",
	"assistant.go:SaveAssistantSettings":             "Provider choices and shared assistant settings are saved in one batch.",
	"assistant_memory.go:AddAssistantMemoryCounts":   "Adds to each named counter of one admin's day in one atomic batch of upserts.",
	"assistant_memory.go:MarkAssistantNotesMoved":    "Marks each named old note, if its text is unchanged, in one atomic batch.",
	"assistant_memory.go:ForgetAssistantMemory":      "Deletes the admin's memory record and counters in one fixed batch.",
	"token.go:RevokeAssistantToken":                  "The hidden identity is revoked and its pending MCP plans are cancelled in one fixed batch.",
	"scheduled_task.go:DeleteScheduledTask":          "A task's runs and the task are deleted in one fixed batch.",
	"scheduled_task.go:RecoverScheduledRuns":         "Runs left running are marked interrupted and every lease is given back in one fixed batch.",
	"scheduled_task.go:PruneScheduledTaskRuns":       "Old and surplus runs and the matching messages and plan cards of task conversations are deleted in one fixed batch.",
}

var transactionShape2 = map[string]string{
	"access_user.go:UpdateUser":                      "A guard on the row as it was read (and on the node list when it is replaced) precedes the update, the extra-group deltas and the optional node replacement in one atomic batch.",
	"access_awg.go:AddAWGDevice":                     "A guarded batch retries if the device limit, profile epoch, or candidate peer allocation changed.",
	"access_telegram.go:AddTelegramKey":              "A guarded batch retries if the person got a key, the device limit was reached, or the user changed meanwhile.",
	"access_telegram.go:RotateTelegramKey":           "A guarded batch retries if the live Telegram credential it replaces was revoked or replaced meanwhile.",
	"access_awg.go:RotateAWGDevice":                  "A guarded batch retries if the live credential, selected peer, or profile epoch changed; the device's path credentials are revoked and their peers quarantined in the same batch.",
	"access_awg.go:EnsureKeyPathCred":                "A guarded batch issues one path peer only while the live device key, profile epoch, free peer index, and relay through the entry still match.",
	"access_awg.go:ensureLinkAWGCreds":               "One guarded batch (EnsureLinkAWGCreds and EnsureEnrolledLinkDevice share it) retries when the link device, its adoption, the device ceiling, profile epoch, or candidate peer allocation changed; the enrolled mode guards the live, unblocked device by its key hash and never births one.",
	"access_awg.go:RevokeLinkAWGCreds":               "A link-device and credential-count guard precedes AWG peer quarantine and credential revocation in one atomic batch.",
	"access_awg.go:RevokeOrphanPathCreds":            "One guarded batch quarantines orphan path peers and revokes their credentials.",
	"access_linkdevice.go:ensureLinkDevice":          "One guarded batch (EnsureLinkDevice and EnrolLinkDevice share it) retries when the device appeared, was adopted, was revoked, got its key, or the device ceiling was reached by another writer; an enrolment keeps a keyless row, revokes its credentials and writes the hashes under a key_hash IS NULL guard.",
	"access_user.go:revokeDevice":                    "A live-device guard precedes device, peer, and credential updates plus a returning user lookup.",
	"access_linkmode.go:UnblockDevice":               "A blocked-device guard precedes the unblock and a returning user lookup.",
	"access_profile.go:UpdateProfile":                "A version guard precedes the profile and optional epoch and inbound bumps.",
	"access_profile.go:DeleteProfile":                "A no-inbounds guard precedes device revocation and profile deletion.",
	"access_profile.go:DeleteInbound":                "A snapshot guard protects retained-key insertion and inbound deletion after the callback runs.",
	"access_profile.go:RemoveProfileInbounds":        "Guards pin the profile's inbound set and each kept key before the inbound deletions, retained keys and optional profile deletion run in one batch; inbounds on retired nodes are cleaned with the profile and never block it.",
	"access_profile.go:UpdateGroupWithDisabledNodes": "A group guard precedes optional field, profile, and disabled-node updates.",
	"node_share.go:SetNodeShare":                     "A live-node guard precedes the share flag update and the node's disabled rows in one fixed batch.",
	"access_profile.go:DeleteGroup":                  "A group and user guard or a group guard precedes its optional move and deletion.",
	"admin.go:DeletePasskey":                         "SQL guards the delete against removing an admin's last sign-in method.",
	"session.go:CreatePasswordSession":               "The checked credential and unlocked-login guards protect the session insert; success clears the login's failures in the same batch.",
	"admin.go:createFirstAdmin":                      "A setup-token guard precedes the plain first-admin writes in one atomic batch.",
	"authceremony.go:FailAuthCeremony":               "A fixed batch increments one code failure and deletes the ceremony at the limit atomically.",
	"authceremony.go:PutAuthCeremony":                "One fixed batch prunes expired rows, evicts only the oldest anonymous login ceremony when needed, and inserts under the selected class budget.",
	"authpw.go:AddPassword":                          "A guarded insert checks account and login uniqueness in SQL.",
	"authpw.go:RecordLoginFailure":                   "The upsert computes lockout state in SQL and returns the resulting row.",
	"authpw.go:ReleaseLoginFailure":                  "A fixed batch removes one reserved attempt, preserves earlier failures, and clears the lock when the remaining count drops below the limit.",
	"authpw.go:ResetPasswordLogin":                   "A credential guard precedes the plain credential, lock, session, sign-in, and audit writes.",
	"awg_prepare.go:awgPrepareTx":                    "The exact JSON and backend read by fn guard its update; stale decisions retry.",
	"ipv6_entry.go:UpdateIPv6":                       "The exact entry and document read by fn guard its update; stale decisions retry.",
	"dns.go:Delete":                                  "A preset guard precedes preset deletion and clearing user and group references.",
	"fleet_ca.go:CreateEnrollment":                   "Optional node creation with its share, token replacement, and the current-node read share one batch guarded against missing or retired nodes.",
	"fleet_ca.go:RenewCert":                          "A guard on the presenting certificate (valid for this node, node not retired) and the hourly certificate count precedes the insert and the two updates in one batch.",
	"fleet_ca.go:Enroll":                             "A reader batch loads the token, node, and replay certificate; signing runs outside one guarded consume-and-issue batch.",
	"fleet_node.go:NodeHello":                        "Previous and current node rows bracket the guarded facts update and live-session replacement in one D1 batch.",
	"node_decoy.go:SetNodesDecoyMode":                "Each requested node has a live-state guard and mode update in the same atomic batch.",
	"node_order.go:SetNodeOrder":                     "The saved-order and non-retired fleet membership guards precede the order upsert or reset in the same batch.",
	"profile_order.go:SetProfileOrder":               "The saved-order guard and (for nonempty writes) exact profile membership guard precede the upsert or reset in the same batch.",
	"fleet_node.go:NodeDisconnected":                 "The matching live session guards last-seen/disconnect time and row deletion in one fixed batch.",
	"fleet_node.go:RetireNode":                       "A node-state guard precedes retirement, certificate/token changes, provisioning cancellation, retained-key, mirror-role, relay and inbound deletion, and the inbound tombstones.",
	"fleet_stats.go:IngestEventBounded":              "One batch conditionally inserts an agent event under the daily budget of its class, records the class marker once per day, and advances the node sequence.",
	"fleet_stats.go:IngestStats":                     "Credential and node lookups run in one read batch; an eleven-statement guarded write batch (with connection counters and the node journal) also updates the session-matched live projection.",
	"health.go:InsertProbeCredIdx":                   "A guarded batch retries when the inbound credential or candidate peer allocation changed.",
	"mcpplan.go:BeginApply":                          "A status and hash compare-and-swap lets only one apply proceed.",
	"mcpplan.go:CreateMCPPlan":                       "SQL guards per-token and panel-wide capacity in the atomic insert batch.",
	"mcpplan.go:decideMCPPlan":                       "A status compare-and-swap records one unexpired owner decision.",
	"provision.go:ClaimNodeProvisionJob":             "One ordered queued-state UPDATE RETURNING claims the job and batches its event.",
	"provision.go:CompleteNodeProvisionJob":          "A running-state guard precedes the completion, access, and event writes.",
	"provision.go:RequestCancelNodeProvisionJob":     "A state diagnostic and queued/running compare-and-swap keep cancellation events atomic.",
	"provision.go:updateNodeProvisionJobFromState":   "The expected-state UPDATE is a compare-and-swap; its optional event shares the batch.",
	"proposal.go:insertProposal":                     "A guard on the open proposal of the kind and subject (none, or the awaiting one that is replaced), on a not-snoozed subject, or for a revert on the applied original not yet undone, precedes the stale update and the insert; a lost guard rereads and retries.",
	"proposal.go:transitionProposal":                 "A status compare-and-swap UPDATE decides the one winner of a proposal's state change; the SELECT in the batch reads the state it left or found.",
	"proposal.go:RejectProposal":                     "A still-awaiting guard precedes the rejection and the server's mode off (never) in one atomic batch; without never it is one compare-and-swap.",
	"relay.go:CreateRelay":                           "A guard on a server and an entry that are two enrolled nodes precedes the insert (which also stores the owner's mode); the unique keys refuse a duplicate or a taken port.",
	"telegram.go:BindTelegramChat":                   "SQL checks the admin while replacing both unique link owners.",
	"user_telegram.go:SetUserTelegramBot":            "SQL drops chats, pending link codes and the Telegram channel of the unfinished notices only when the stored bot differs, with the bot upsert in one batch.",
	"user_notice.go:UpdateUserNoticeKind":            "A guard pins the stored value the patch was made from; a concurrent edit fails the guard and the patch is made again from the new value.",
	"user_notice.go:ApplyUserNoticeChanges":          "A guard per setting pins the value the plan saw, then every write of the plan runs in the same batch: all of them, or ErrUserNoticeStale and none.",
	"user_notice.go:OpenUserIncident":                "The insert is guarded by the one-open-incident unique index (a conflict writes nothing) and the open row is read back in the same batch.",
	"user_broadcast.go:SendUserBroadcast":            "A pause guard (no broadcast started within the gap) precedes the one INSERT ... SELECT that writes a notice for every person with a channel, and the stamp of the pause is written only when rows of this broadcast exist: all of it, or ErrUserBroadcastTooSoon and nothing.",
	"user_draft.go:DecideUserDraftBy":                "A pending-rows guard of the same shape as the decision precedes the record of who decided, then the decision of the draft's rows runs in the same atomic batch: the record exists only when the press decided rows.",
	"sub_mirror.go:PutSubMirrorTombstone":            "A guard on the global sequence and a guard that the scope still holds a dead person's or device's snapshot precede the delete of the covered rows and the tombstone insert in one atomic batch.",
	"telegram.go:SetTelegramBot":                     "SQL drops links and pending link codes only when the stored bot differs, with the bot upsert in one batch.",
	"token.go:CreateAPIToken":                        "The insert guard enforces the live-token cap and unique active name in SQL.",
	"update.go:AddNodeToRunningRollout":              "A current-rollout guard precedes stage shifting, insertion, and schedule consumption.",
	"update.go:CancelRollout":                        "An active-rollout guard precedes skipping the queue and writing the status, which SQL picks from the steps.",
	"update.go:createRollout":                        "One SQL guard checks the rollout id, active slot, and optional exact schedule before fixed writes.",
	"os_rollout.go:CreateOsRollout":                  "One SQL guard checks the rollout id and the active slot before fixed writes.",
	"warp.go:ReplaceWarpAccount":                     "An account-exists guard precedes the delete and replacement insert.",
	"scheduled_task.go:ClaimScheduledTask":           "A free-lease (and manual cooldown) compare-and-swap takes the lease; the run row is inserted only if that lease holds.",
	"scheduled_task.go:FinishScheduledRun":           "The run row is updated; the task's outcome update is a compare-and-swap on the run's own lease.",
	"router.go:BindRouter":                           "A guard (the device's live key, no other router under it) precedes the end of the former router's commands and the upsert in one atomic batch; a lost guard rereads the row.",
	"router.go:TakeRouterPoll":                       "A guard (this router key is bound and the poll brings the number of the last answer) precedes the report with the next number, the results, the expiry and the one command that gets the next number in one atomic batch that reads the command back.",
	"router.go:RenewRouterTurn":                      "One UPDATE compare-and-swap sets the first number only while there is none; the read in the same batch gives the one that holds.",
	"router.go:AddRouterCommand":                     "A guard (a bound live router without the same open command) precedes the insert in one atomic batch.",
	"router.go:CancelRouterCommand":                  "One UPDATE compare-and-swap cancels a command only while it was never given.",
	"router.go:WatchRouter":                          "One UPDATE moves the time forward only.",
	"router.go:PruneRouters":                         "The routers of devices that are gone and the old, surplus and orphaned commands are deleted, and the sign-ins that are over are closed or dropped, in one fixed batch.",
	"router_gate.go:SetRouterGate":                   "A live-node guard precedes the end of the sign-ins of another node or domain, or of a gate that asks for the CAA record again, and the upsert of the one gate row in one atomic batch.",
	"router_gate.go:RemoveRouterGate":                "The open sign-ins end and the gate row is deleted in one fixed batch.",
	"router_gate.go:OpenRouterLogin":                 "The router's sign-in that is over is closed, a guard (the router may have one and has none open, the gate is the one that was checked) precedes the insert, in one atomic batch.",
	"router_gate.go:ConfirmRouterLogins":             "The login.open command and the move from preparing to asking are conditional writes in one batch, so a repeat writes nothing.",
	"router_gate.go:CloseRouterLogin":                "The id is read and the sign-in ends (command cancelled or followed by login.close) in one fixed batch.",
	"router_gate.go:EndSession":                      "The admin's open sign-ins are read and end (command cancelled or followed by login.close) and the session is deleted in one fixed batch.",
	"router_gate.go:SweepRouterLogins":               "Closes a sign-in that is over and settles its command in one fixed batch.",
	"client_debug.go:CreateClientDebug":              "A live-keyed-device guard and a no-open-request guard follow the expiry of a request that ran out and precede the insert in one atomic batch.",
	"client_debug.go:DeleteClientDebug":              "A guard (the row exists and is not an open request that has time left) precedes the delete of the lines and of the row in one atomic batch.",
	"client_debug.go:MarkClientDebugRead":            "One UPDATE compare-and-swap sets the read time and reader only while the bundle was never read.",
	"client_debug.go:closeClientDebug":               "A state and deadline compare-and-swap UPDATE closes one open request of the expected device.",
	"client_debug.go:ReceiveClientDebug":             "A guard (the open request of this device, or the device's ten-minute spacing and the panel's ceiling) precedes the lines, the state, and the drop of the device's bundles beyond three in one atomic batch; a lost guard rereads the row.",
}

var transactionShape3 = map[string]string{
	"fleet_node.go:NodeApplied":                           "The node row, guarded live drift update, and json_each inbound results commit in one fixed three-statement batch.",
	"fleet_stats.go:SkipSeq":                              "Writes only inside a transaction; D1 stages the sequence update and commits it as one batch.",
	"scheduled_task_timezone.go:SetPanelTimezone":         "The schedule offset and enabled tasks' next runs change in one batch.",
	"panel_key_rotation.go:StartPanelKeyRotation":         "A guard (no replacement, no installation, the expected key) precedes the copy of the old key, the new key and the list of nodes in one fixed batch.",
	"panel_key_rotation.go:PanelKeyNodeSwitched":          "A guard on the live open node precedes its key and its state in one fixed batch.",
	"panel_key_rotation.go:ResumePanelKeyRotation":        "A guard on the replacement precedes the end of the hold and of the waits in one fixed batch.",
	"panel_key_rotation.go:FinishPanelKeyRotationWithout": "A guard on the exact list of tried open nodes precedes their states and the erasure of the old key in one fixed batch.",
}

func TestTransactionCallSitesClassified(t *testing.T) {
	var sites []string
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			found := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if ok && (selector.Sel.Name == "BeginTx" || selector.Sel.Name == "batch" || selector.Sel.Name == "batchDurable" || selector.Sel.Name == "retryGuarded") {
					found = true
				}
				return true
			})
			if found {
				sites = append(sites, filepath.ToSlash(path)+":"+fn.Name.Name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(sites)
	siteSet := make(map[string]bool, len(sites))
	for _, site := range sites {
		siteSet[site] = true
	}
	for _, list := range []map[string]string{transactionShape1, transactionShape2, transactionShape3} {
		for site := range list {
			if !siteSet[site] {
				t.Errorf("transaction classification %s is stale: no call site found", site)
			}
		}
	}
	var unclassified []string
	for _, site := range sites {
		count := 0
		for _, list := range []map[string]string{transactionShape1, transactionShape2, transactionShape3} {
			if reason, ok := list[site]; ok {
				count++
				if strings.TrimSpace(reason) == "" {
					t.Errorf("%s has an empty shape reason", site)
				}
			}
		}
		if count != 1 {
			unclassified = append(unclassified, fmt.Sprintf("%s (%d classifications)", site, count))
		}
	}
	if len(unclassified) != 0 {
		t.Fatalf("transaction call sites need exactly one shape classification:\n%s", strings.Join(unclassified, "\n"))
	}
}
