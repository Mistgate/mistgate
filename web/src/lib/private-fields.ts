// What "Hide personal info" does with each text of an API answer (lib/private.ts). Every string field of every answer is here,
// by its name or, where one name means different things, as "Message.field"; private-fields.test.ts reads the contract and fails
// for a field that is not. A field nobody listed is hidden as text, so a new screen shows dots, never a name.

/**
 * shown   ids, codes, versions, numbers, words of the panel itself
 * person  "Person N"; node: "Node DE N"; group: "Group N"
 * place   the city of a node: its country
 * any     a name of a node, person or group known by now, or a word of the panel ("panel"); else dots
 * code    a machine word, or "code: k=v"; else dots
 * params  a map or a JSON object of values by key (paramKinds)
 * args    what a model gave a tool: as params, but its own words are dots
 * config  the JSON of a profile: only what looks like an address, a domain or a link is hidden
 * brand   the product's own name; one the owner gave the panel is dots
 * delta   a piece of a text that is still being written: dots once, then nothing
 * text    eight dots
 */
export type Kind = "shown" | "person" | "node" | "group" | "place" | "any" | "code" | "params" | "args" | "config" | "summary" | "networks" | "point" | "brand" | "delta" | "text";

const by = (kind: Kind, names: string): [string, Kind][] => names.trim().split(/\s+/).map((n) => [n, kind]);

export const fieldKinds: ReadonlyMap<string, Kind> = new Map([
  ...by(
    "shown",
    `id groupId knownNodeId fit tableMismatch good act confirm approval accent accountType action actions activeLeg activeMode actorId acts adminId affects agentCap agentVersion algorithm anonymizer apiVersion app
    appNotify appTitle appliedHash appliedSpecHash appliedState apt arch architecture asn assistantMessageId autoUpdates awgBackend awgModuleNext
    awgProfileId awgProfileName awgRoute awgSource awgVersion backend backendVersion blame bootIdHash bottleneck bridgePortProfileId build
    bundleSha256 caaStatus capacitySource captureId ceremonyId cfClientVersion changeId channel channelState check client colo color
    component confidence confirmVerdict consensus consensusCountry container conversationId core countries country countryCode criticalFields
    currentNodeId declaredCountry decoyAgentMode decoyAgentSha256 agentSha256 decoyBundleSha256 decoyMode decoyReasonCode decoySiteId
    defaultDnsPresetId defaultInboundId defaultLevel defaultPresetId defaultSettingsJson dependsOn desiredHash detailCode deviceId diff
    direction disabledNodeIds distribution distroId distroVersion dnsPresetId domainStrategy domesticDnsType downReason downloadPhase downloadSource
    dpi droppedFields edition effectiveDnsPresetId effectiveDnsPresetName effectivePresetId effectivePresetName egress end endReason engines
    errorKey exitCountry exitNodeId expectedAgentVersion extraGroupColors extraGroupIds fakeDns family fixId format forward fromNodeId fromVersion
    gainedNodeIds geo globalProxy group groupColor groupIds headers helloKexNodesWithout inRuBlocklists inboundId inputSchemaJson
    ipType jobId jurisdiction kernel kernelFrom kernelNewest kernelRunning kernelTo key keyDeviceId kind lang language lastApplyStatus lastUpdate
    lastUpdated layer leg level linkViaNodeId listId listNames listedBy liveState logoVersion lostNodeIds madeByVersion matchDeclared metric minChrome
    minOther minVersion mode model module moduleVersion nameEn nameRu namesLanguage needVersion network newCountry nextCursor nextNodeId nextPageToken 
    noProbe nodeId nodeIds nodeProtocols nodesWithoutCounters nodesWithoutJournal noteCode noteEn noteRu notReady notable off offeredReleaseChannel
    oldCountry onlineNodeIds op opKey openPorts operator optionsJson org os osVersion outcome outcomeCode packages page panelSource pauseKey
    phase photos photosSource pinnedOperator planId platform pointer policy ports presetId presetIds presetName previous previousSiteId profile
    profileId profileIds profileName proto protocol protocols providerVariant reached reachState reboot rebootReasons record reference
    region regionCode registeredWith relayId releaseKeyFingerprint remoteDnsType requestId reservedHeaderNames resolverVersion restoreId retryCode role
    route runId runningVersionChannel savedNodeOrder savedProfileOrder scheduledVersion scope scriptSha256 scriptVersion seed senderId
    settingsSchemaJson severity sha256 source sourceUrl sources spendMonth stage state status target taskId tier tlsSpecId
    toNodeId toVersion tokenId tool tosUrl transports trend trigger turnstileSiteKey type unavailable unfit unit units unsupported untrustedParams
    updateBlock rebootBlock updateBlockAll updateChannel updateDownloadSources updatedNodeIds userId userMessageId variant verdict version versions
    viaCountry viaNodeId virt vpn warpFlag whyKey titleKey worstLossGroup zh ipv6Verdict senderVerdict tspuVantageId tspuVerdict 
    unknownRunningInboundIds dns serving dark probeNodeId
    attentionReason resolution followUpCancelled undoId because deviceIds noCause what `,
  ),
  ...by(
    "code",
    `applyError aptLockHolder bindError blocked bridgePortReason certError code error errorCode errorDetail failureCode http3Error lastError lastErrorCode
    lastStatus lastVerdict licenseError modeReason notServed panelKeyError reason reasonCode refusal reverseBlocked runFailures result
    sourcesFailed sshError unavailableReason validationError warnings why held heldReason halfConfigured rebootBlockers securityPending securityStuck `,
  ),
  ...by("person", "userName affectedUserNames keyOwnerNames"),
  ...by("node", "nodeName knownNodeName exitNodeName viaNodeName fromName toName currentNodeName otherName targetName speedTarget"),
  ...by("group", "groupName extraGroupNames sampleGroup"),
  ...by("place", "location"),
  ...by("any", "sender confirmSender senderName by partner takenBy label relayEntries subject realityTarget realityTargetOverride"),
  ...by("params", "params outcomeParams resultParams pauseParams paramsJson attrs dissent"),
  ...by("args", "argsJson"),
  ...by("config", "settingsJson obfuscationJson"),
  ...by("summary", "ProfileSummary.summary PreviewProfileResponse.summary"),
  ...by("brand", "brandHead brandTail"),
  ...by("delta", "textDelta"),
  ...by(
    "text",
    `own acceptedBy acceptedByName accessKeyId accountId actor actorName addLinkTemplate address addressV4 addressV6 adminName adminUrl ageRecipient allow
    announcement arg asked block blockAddress blockedRef bucket caFingerprint caaExtra caaRecord certPinSha256 city clientLabel clientPreview
    command comment conf confFilename conflicts copyCommand createdBy createdByName customName customUrl decidedByName deepLink description detail
    deviceModel displayName distDir dnsExpected dnsFound dnsResolvers dnsZone dohUrl domain domains domesticDns dotHost downloadBase downloadUrl
    effectiveTitle endpoint endpointV4 endpointV6 entry excerpt exitIp expected fallbackUrl fileName filename fingerprint fingerprints foreign
    found gateName geoipAddress geositeAddress hint host hostname html installCommand ip ipv4 ipv6 keyHint last lastUsedIp login matches message name nodes note notes
    nsName oldFingerprint pagePassword pages panelKeyFingerprint panelName panelNotes password path paths peerPublicKey pendingPassword previousSiteName probeName
    problemSummary prompt publicKey publicLabel publicUrl cdnProvider cdnRegion questions range referenceBlocked referenceOpen remoteDns secret
    seen server serverCommand serverDetail serverNameTemplate siteName nextSiteName sourceLabel src sshHost sshProbe storedJson subscriptionBase subscriptionName
    subscriptionUrl suffixes supportUrl tag tcp text texts title titles tlsServerName tlsServerNameOverride to toIp token tokenName tosAcceptedBy
    totpSecret totpUri tspuVantageName uaContains udp unicodeNames updatedBy url userAgent username value vpnKey yaml zone rule devicePlatform summary`,
  ),
  // one name, another meaning
  ...by("person", "User.name"),
  ...by(
    "node",
    `NodeCard.name Node.name ResolverFleetNode.name PathLossTarget.name TspuProbeNode.name TspuNodeVerdict.name NodeUpdate.name NodeOs.name
    SubscriptionHostPendingNode.name SubscriptionHostNodeRef.name ChannelPartner.name NodeProvisionJob.name ServerSample.node UserNoticeHistoryItem.nodes
    ListOutdatedDevicesResponse.helloKexNodesWithout`,
  ),
  ...by("group", "Group.name"),
  ...by("any", "TcpCheck.sender AuditEntry.actorName"),
  ...by(
    "shown",
    `KeptData.name BsbordUnit.name ClientProbeGroup.name MimicryPreset.name DnsPreset.name DnsProvider.name ImpactProfile.name AssistantModel.name
    SilentNetwork.name NetworkHourRow.name ProfileSummary.name TwinProfileResponse.name ProfileRef.name RoutingInfo.name ClientInfo.name PlatformApp.name
    BundleFile.name CheckTool.name ProtocolInfo.displayName ResponseHeader.name SentHeader.name CheckTool.description
    ListMimicryPresetsResponse.domains DnsProviderVariant.ipv4 DnsProviderVariant.ipv6 DnsProviderVariant.dotHost DnsProviderVariant.dohUrl
    ReleaseNote.url PanelUpdate.url ReleaseNote.en ReleaseNote.ru FirewallPlan.tcp FirewallPlan.udp CountryProbe.city Vantage.city DnsTunnelRecord.type
    WarpReachCheck.asked WarpReachCheck.last MeasureBandwidthResponse.server AdminSession.userAgent WarpRegistrationParams.userAgent
    RegionFlag.value Condition.path Condition.op MemoryNote.id UserNoticeEntry.result IntegrationRow.reason OsJob.note RouterState.acts DecoyFileInfo.path`,
  ),
  ...by(
    "shown",
    "TaskRun.provider TrustTunnelLink.via TelegramProxyLink.via RouterState.via Approval.danger PlanCard.danger ProfileFormat.note LeftOutServer.note TrustTunnelLink.note PortSummary.note DpiTarget.note ListOutdatedDevicesResponse.fingerprints OutdatedDevice.fingerprint",
  ),
  ...by("point", "LatencyPoint.name"),
  ...by("config", "RoutingProfile.profile"),
  ...by("text", "provider Approval.reason UserTelegramChat.id Device.model RouterState.model OutdatedDevice.model RouterGateCaa.model BlockedDevice.model RouterGateCaa.record DeviceConfig.confFilename"),
]);

/** A field of a message: its own line first, then its name. Nothing known: hidden. */
export function kindOf(type: string, field: string): Kind {
  return fieldKinds.get(`${type.slice(type.lastIndexOf(".") + 1)}.${field}`) ?? fieldKinds.get(field) ?? "text";
}

/** The values of a params map (events, alerts, the journal, a tool's arguments) by their key, in snake_case as the server writes them. */
export const paramKinds: ReadonlyMap<string, Kind> = new Map([
  ...by("person", "user user_name users"),
  ...by("node", "node node_name nodes exit entry via"),
  ...by("group", "group groups"),
  ...by("networks", "networks"),
  ...by(
    "shown",
    `action after age agent_version algorithm all allowed apps asn at audience awg backend batch before block_added block_removed allow_added allow_removed
    candidates channel check checked client colo control count country crash cur current date days declared detail_code differs direction dpi_hop duration
    effort en enabled error_code evidence failed family fields fix_id flag format from_version from_built from_gen hint hours http_status identity
    ids kernel kind kinds lang latency_ms layer leg level limit list lost lost_networks metric minutes mode ms names_language network new_version note_code off
    old_version op open other_region outcome package page per_day period phase platform policy port ports ports_open preset preset_name prev_version profile
    profile_name profiles protocol protocols proto providers provider reason reasons region resolution result role route runs scope section severity since source
    sources sources_failed sources_used stage state status sync tier to_version to_built to_gen tool tls_mode trend type unit unit_gen used vantage_verdict verdict
    version versions virt votes why window_min model skipped_profiles failed_profiles task_kind handshake telegram sent got noop ru zh port80 confirm confidence variant method armed_until rolled_back`,
  ),
  ...by("any", "name names sender confirm_sender relay relays from to by actor target other vantage partner title"),
]);
