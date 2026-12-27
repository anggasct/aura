package dev.aura.mobile.ui.state

import dev.aura.mobile.crypto.ActionReceiptPayload
import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.AuraLink
import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PairingUri
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.crypto.SetupUri
import dev.aura.mobile.crypto.isWebLoginQrUri
import dev.aura.mobile.crypto.parseWebLoginQrUri
import dev.aura.mobile.crypto.verifyWebLoginServerFingerprint
import dev.aura.mobile.edge.EdgeSlmCoordinator
import dev.aura.mobile.edge.EdgeSlmEngine
import dev.aura.mobile.edge.UnavailableEdgeSlmEngine
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.domain.LlmProviderPreset
import dev.aura.mobile.domain.NoOpPlatformPushBridge
import dev.aura.mobile.domain.OperationCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairPollOutcome
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.PendingPairingRequest
import dev.aura.mobile.domain.PlatformPushBridge
import dev.aura.mobile.domain.PushConsentDisclosure
import dev.aura.mobile.domain.PushCopy
import dev.aura.mobile.domain.PushNotificationsCoordinator
import dev.aura.mobile.domain.PushRegistrationResult
import dev.aura.mobile.domain.PushUiStatus
import dev.aura.mobile.domain.RESTART_LATE_MESSAGE
import dev.aura.mobile.domain.ReviewerCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.domain.ServerQuietHoursSnapshot
import dev.aura.mobile.domain.ServerRestartOutcome
import dev.aura.mobile.domain.VerifiedPairingServer
import dev.aura.mobile.domain.parseServerQuietHoursSnapshot
import dev.aura.mobile.domain.probeServerBootId
import dev.aura.mobile.domain.waitForServerRestart
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.network.ClientRuntimeInfo
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.network.RealtimeEvent
import dev.aura.mobile.protocol.AiCheckRequest
import dev.aura.mobile.protocol.BudgetLimitFailure
import dev.aura.mobile.protocol.SetupFinishRequest
import dev.aura.mobile.protocol.SetupProgressResponse
import dev.aura.mobile.ui.components.resolveBudgetLimitCardPresentation
import dev.aura.mobile.node.NodeApiPort
import dev.aura.mobile.node.NodeRuntimeController
import dev.aura.mobile.node.NoopPlatformNodeExecutor
import dev.aura.mobile.node.PlatformNodeExecutor
import dev.aura.mobile.protocol.ActivityCenterMessagePayload
import dev.aura.mobile.protocol.ActivityCenterSnapshotPayload
import dev.aura.mobile.protocol.ActivityChildUpdatedPayload
import dev.aura.mobile.protocol.ActivityRunItem
import dev.aura.mobile.protocol.ActivityRunsResponse
import dev.aura.mobile.protocol.ActivityStaffClarificationPayload
import dev.aura.mobile.protocol.ActivityWorktreeSummary
import dev.aura.mobile.protocol.AnswerClarificationRequest
import dev.aura.mobile.protocol.AppApiException
import dev.aura.mobile.protocol.AppForegroundPayload
import dev.aura.mobile.protocol.ClientUpgradeRequiredException
import dev.aura.mobile.protocol.ConfigApplyRequest
import dev.aura.mobile.protocol.DevicePushChangedPayload
import dev.aura.mobile.protocol.PushResultPayload
import dev.aura.mobile.protocol.SystemCapabilitiesResponse
import kotlinx.serialization.json.putJsonObject
import dev.aura.mobile.protocol.SystemUpdateStatusResponse
import dev.aura.mobile.protocol.TeamCachedSnapshot
import dev.aura.mobile.protocol.TeamGroup
import dev.aura.mobile.protocol.TeamTask
import dev.aura.mobile.protocol.TeamTaskDetailResponse
import dev.aura.mobile.protocol.WsSystemUpdateCompletedPayload
import dev.aura.mobile.protocol.WsSystemUpdateProgressPayload
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ApprovalSettledPayload
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.BinaryAudioFrame
import dev.aura.mobile.protocol.BinaryVideoFrame
import dev.aura.mobile.protocol.BroadcastDeliveredPayload
import dev.aura.mobile.protocol.BroadcastInboxItem
import dev.aura.mobile.protocol.CanvasActionRequest
import dev.aura.mobile.protocol.CanvasInteractRequest
import dev.aura.mobile.protocol.CanvasInteractionRecordedPayload
import dev.aura.mobile.protocol.CanvasPanel
import dev.aura.mobile.protocol.CanvasPanelDismissedPayload
import dev.aura.mobile.protocol.CanvasPanelUpsertedPayload
import dev.aura.mobile.protocol.ChildDiffOutput
import dev.aura.mobile.protocol.ClarificationAnswerEntry
import dev.aura.mobile.protocol.ClarificationSettledPayload
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.ClientDiagnosticsScrubber
import dev.aura.mobile.protocol.ClientErrorBreadcrumb
import dev.aura.mobile.protocol.ClientErrorIntakeRequest
import dev.aura.mobile.protocol.ClientErrorReport
import dev.aura.mobile.protocol.CommandCatalog
import dev.aura.mobile.protocol.CommandProgressPayload
import dev.aura.mobile.protocol.CommandResponsePayload
import dev.aura.mobile.protocol.CommandWorkerSummary
import dev.aura.mobile.protocol.ConfigSchemaFetchResult
import dev.aura.mobile.protocol.ConfigSchemaParser
import dev.aura.mobile.protocol.CronJobItem
import dev.aura.mobile.protocol.CronRunItem
import dev.aura.mobile.protocol.DesktopSessionStatePayload
import dev.aura.mobile.protocol.DiscoveredModel
import dev.aura.mobile.protocol.PendingCrashStore
import dev.aura.mobile.protocol.SecretMigrateItemRequest
import dev.aura.mobile.protocol.TestConnectionRequest
import dev.aura.mobile.protocol.WebQrLoginApproveRequest
import dev.aura.mobile.relay.ActiveTransportMode
import dev.aura.mobile.relay.RelayTransportManager
import dev.aura.mobile.relay.toRelayRouteConfig
import dev.aura.mobile.protocol.WsConfigRestartRequiredPayload
import dev.aura.mobile.protocol.WsConfigUpdatedPayload
import dev.aura.mobile.protocol.WsDiagnosticsClientErrorPayload
import dev.aura.mobile.protocol.AddProjectFolderRequest
import dev.aura.mobile.protocol.CreateProjectRequest
import dev.aura.mobile.protocol.CreateSessionRequest
import dev.aura.mobile.protocol.FileAttachmentRef
import dev.aura.mobile.protocol.GovernanceParsers
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.InboxCachedSnapshot
import dev.aura.mobile.protocol.InboxChangedPayload
import dev.aura.mobile.protocol.InboxItem
import dev.aura.mobile.protocol.InboxListResponse
import dev.aura.mobile.protocol.InboxParsers
import dev.aura.mobile.protocol.InboxSeenRequest
import dev.aura.mobile.protocol.InboxStandingRule
import dev.aura.mobile.protocol.SendMessageAboutPayload
import dev.aura.mobile.protocol.IssuePairCodeRequest
import dev.aura.mobile.protocol.ListProjectsResponse
import dev.aura.mobile.protocol.NativeSessionId
import dev.aura.mobile.protocol.NodeArtifactUploadResponse
import dev.aura.mobile.protocol.NodeCapabilitiesResponse
import dev.aura.mobile.protocol.NodeCapabilityDisableRequest
import dev.aura.mobile.protocol.NodeCapabilityDisableResponse
import dev.aura.mobile.protocol.NodeCapabilityEnableRequest
import dev.aura.mobile.protocol.NodeCapabilityEnableResponse
import dev.aura.mobile.protocol.NodeCommandFrame
import dev.aura.mobile.protocol.NodeCommandResultFrame
import dev.aura.mobile.protocol.NodeEventAck
import dev.aura.mobile.protocol.NodeEventBatchResponse
import dev.aura.mobile.protocol.NodeEventFrame
import dev.aura.mobile.protocol.NodeForegroundUpdatePayload
import dev.aura.mobile.protocol.NodeManifestPayload
import dev.aura.mobile.protocol.NodePolicyUpdatedPayload
import dev.aura.mobile.protocol.NodePresenceChangedPayload
import dev.aura.mobile.protocol.NodeTargetItem
import dev.aura.mobile.protocol.NodeUsageLogEntry
import dev.aura.mobile.protocol.ProjectChangedPayload
import dev.aura.mobile.protocol.ProjectFolderInput
import dev.aura.mobile.protocol.ProjectFolderSummary
import dev.aura.mobile.protocol.ProjectSummary
import dev.aura.mobile.protocol.StationGrantChallengeRequest
import dev.aura.mobile.protocol.StationGrantFolderSpec
import dev.aura.mobile.protocol.UpdateProjectFolderRequest
import dev.aura.mobile.protocol.UpdateProjectRequest
import dev.aura.mobile.protocol.ValidatePathRequest
import dev.aura.mobile.protocol.OperationDataParser
import dev.aura.mobile.protocol.OperationExecuteOutcome
import dev.aura.mobile.protocol.OperationPreviewStaleException
import dev.aura.mobile.protocol.OperationPreviewView
import dev.aura.mobile.protocol.PersonaCapabilitiesCatalog
import dev.aura.mobile.protocol.PersonaSummary
import dev.aura.mobile.protocol.PluginOAuthCompleteRequest
import dev.aura.mobile.protocol.PushRegistrationRequest
import dev.aura.mobile.protocol.ReviewerSuggestionItem
import dev.aura.mobile.protocol.RewindResult
import dev.aura.mobile.protocol.SendMessageOutcome
import dev.aura.mobile.protocol.SendMessageRequest
import dev.aura.mobile.protocol.SessionDeletedPayload
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.SessionUpdatedPayload
import dev.aura.mobile.protocol.SkillListItem
import dev.aura.mobile.protocol.SmartHomeEntityItem
import dev.aura.mobile.protocol.SovereignParsers
import dev.aura.mobile.protocol.canonicalizeJsonElement
import dev.aura.mobile.protocol.TalkAudioEndPayload
import dev.aura.mobile.protocol.TalkBackend
import dev.aura.mobile.protocol.TalkBargeInAction
import dev.aura.mobile.protocol.TalkBargeInPayload
import dev.aura.mobile.protocol.TalkCaptionEntry
import dev.aura.mobile.protocol.TalkEndPayload
import dev.aura.mobile.protocol.TalkErrorPayload
import dev.aura.mobile.protocol.TalkMode
import dev.aura.mobile.protocol.TalkPhase
import dev.aura.mobile.protocol.TalkPreferences
import dev.aura.mobile.protocol.TalkSessionState
import dev.aura.mobile.protocol.TalkSpeakTextPayload
import dev.aura.mobile.protocol.TalkStartPayload
import dev.aura.mobile.protocol.TalkStartedPayload
import dev.aura.mobile.protocol.TalkStatePayload
import dev.aura.mobile.protocol.TalkTerminatedPayload
import dev.aura.mobile.protocol.TalkTranscriptPayload
import dev.aura.mobile.protocol.TalkTtsMode
import dev.aura.mobile.protocol.TalkUtterancePayload
import dev.aura.mobile.protocol.TalkVisionSource
import dev.aura.mobile.protocol.TalkWorkerCancelPayload
import dev.aura.mobile.protocol.TalkWorkerEntry
import dev.aura.mobile.protocol.TalkWorkerStatusPayload
import dev.aura.mobile.protocol.DiscoverModelsRequest
import dev.aura.mobile.protocol.TranscriptPayload
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.protocol.TurnEventExtractor
import dev.aura.mobile.protocol.VideoFrameRateLimiter
import dev.aura.mobile.protocol.asStringOrNull
import dev.aura.mobile.security.AppLockPolicy
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import dev.aura.mobile.talk.DeviceSpeechSynthesizer
import dev.aura.mobile.talk.NoOpDeviceSpeechSynthesizer
import dev.aura.mobile.talk.TalkGenerationGate
import dev.aura.mobile.talk.WakeWordMatcher
import dev.aura.mobile.ui.components.BoundedByteLruCache
import dev.aura.mobile.ui.components.DEFAULT_IMAGE_CACHE_MAX_BYTES
import dev.aura.mobile.update.AppUpdateManager
import dev.aura.mobile.update.AppUpdatePhase
import dev.aura.mobile.update.AppUpdateProgress
import dev.aura.mobile.update.AppUpdateResult
import dev.aura.mobile.update.AppUpdateUiState
import dev.aura.mobile.update.UnsupportedAppUpdateManager
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.getAndUpdate
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.supervisorScope
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put

enum class AppRoute {
    LOADING,
    ONBOARDING,
    SETUP_WIZARD,
    SIGNED_OUT_REVOKED,
    CHAT,
    WORKSPACE_HUB,
    INBOX,
    TEAM,
    OPERATIONS,
    INTEGRATIONS,
    REVIEWER_SAFETY,
    HEALTH_EVOLUTION,
    SMART_HOME,
    VOICE,
    SETTINGS,
    PROJECTS,
    PLUGINS_HUB,
    CONFIG_CONTROL,
    DEVICES_AND_NODES,
    DEVICE_CAPABILITIES,
    DEVICE_ACTIVITY_LOG,
    FIDUCIARY_CENTER,
    ACTIVE_NODES,
    ASTRAL_REMOTE,
    AMBIENT_FLEET,
    PRIVACY_EDGE,
    MESH_SYNC,
    SERVER_UPDATES,
}

data class ActiveToolActivity(
    val toolName: String,
    val status: String,
    val running: Boolean,
)

data class PendingAttachment(
    val artifactId: String,
    val filename: String,
    val kind: String,
)

data class SharedFileInput(
    val filename: String,
    val mimeType: String,
    val bytes: ByteArray,
)

enum class PushTestPhase {
    IDLE,
    SENDING,
    ARRIVED,
    NOT_ARRIVED,
}

data class PushNotificationsUiState(
    val status: PushUiStatus = PushUiStatus.READY_TO_ASK,
    val busy: Boolean = false,
    val disclosure: PushConsentDisclosure = PushCopy.disclosureFor("gateway"),
    val quietHours: ServerQuietHoursSnapshot = ServerQuietHoursSnapshot(),
    val pairQuietHoursChecked: Boolean = true,
    val testPhase: PushTestPhase = PushTestPhase.IDLE,
    val testDeliveryId: String? = null,
    val testAfterMs: Long? = null,
    val showLearnMore: Boolean = false,
)

data class AuraUiState(
    val route: AppRoute = AppRoute.LOADING,
    val routeBackParents: Map<AppRoute, AppRoute> = emptyMap(),
    val appLocked: Boolean = false,
    val paired: PairedDeviceState? = null,
    val connectionState: RealtimeConnectionState = RealtimeConnectionState.DISCONNECTED,
    val activeTransportMode: ActiveTransportMode = ActiveTransportMode.OFFLINE,
    val palette: AuraPalette = AuraPalette.MONOCHROME,
    val nodeUiState: dev.aura.mobile.node.DeviceCapabilitiesUiState = dev.aura.mobile.node.DeviceCapabilitiesUiState(),
    val setupWizard: SetupWizardUiState = SetupWizardUiState(),
    val configControl: ConfigControlUiState = ConfigControlUiState(),
    val pluginsHub: PluginsHubUiState = PluginsHubUiState(),
    val astralRemote: AstralRemoteUiState = AstralRemoteUiState(),
    val themeMode: AuraThemeMode = AuraThemeMode.SYSTEM,

    val activePersona: String = "main",
    val personas: List<PersonaSummary> = emptyList(),
    val recentPersonaIds: List<String> = emptyList(),
    val activeSessionId: String = "",
    val activeSessionOrigin: String = "app",
    val activeSessionTainted: Boolean = false,
    val deliveryMode: String = "queue",
    val deliveryModeOverride: String? = null,
    val defaultDeliveryMode: String = "queue",
    val runningTurnSessionIds: Set<String> = emptySet(),
    val streamingBuffer: String = "",
    val streamRefreshError: String? = null,
    val activeToolSteps: List<ActiveToolActivity> = emptyList(),
    val loadingSessionId: String? = null,
    val sessionHasMoreBefore: Map<String, Boolean> = emptyMap(),
    val loadingOlderEventsSessionIds: Set<String> = emptySet(),
    val sessionsNextCursor: String? = null,
    val hasMoreSessions: Boolean = false,
    val loadingMoreSessions: Boolean = false,
    val sessionDrafts: Map<String, String> = emptyMap(),
    val pendingCascadeDeleteSessionId: String? = null,
    val deletingSessionId: String? = null,
    val dismissedBudgetCardKeys: Set<String> = emptySet(),
    val busyBudgetCardKeys: Set<String> = emptySet(),

    val sessions: List<SessionSummary> = emptyList(),
    val events: List<TurnEvent> = emptyList(),
    val outbox: List<OutboxMessage> = emptyList(),
    val pendingAttachmentsBySession: Map<String, List<PendingAttachment>> = emptyMap(),
    val uploadingAttachmentCountBySession: Map<String, Int> = emptyMap(),
    val attachmentPreviews: Map<String, ByteArray> = emptyMap(),
    val downloadingArtifactIds: Set<String> = emptySet(),

    val approvals: List<ApprovalCardView> = emptyList(),
    val clarifications: List<ClarificationView> = emptyList(),
    val inspectingApproval: ApprovalCardView? = null,
    val inspectingApprovalLoadError: String? = null,
    val approvalBusy: Boolean = false,

    val canvasPanels: List<CanvasPanel> = emptyList(),
    val inspectingCanvasPanelId: String? = null,
    val canvasBusyPanelId: String? = null,

    val commandCatalog: CommandCatalog? = null,
    val selectedTierHint: String? = null,
    val selectedEffortHint: String? = null,
    val selectedSkill: String? = null,
    val activeProjectId: String? = null,
    val projects: List<ProjectSummary> = emptyList(),
    val generalSessionCount: Int = 0,
    val drawerGroupingModeOverride: SessionDrawerGroupingMode? = null,
    val addProjectSheet: AddProjectSheetState = AddProjectSheetState(),
    val projectsManagement: ProjectsManagementState = ProjectsManagementState(),
    val nodeTargets: List<NodeTargetItem> = emptyList(),
    val nodeTargetsLoading: Boolean = false,
    val nodeTargetsError: String? = null,
    val busyNodeTargetId: String? = null,
    val devicesAndNodesTab: DevicesAndNodesTab = DevicesAndNodesTab.ALL_NODES,
    val activeNodesTab: ActiveNodesTab = ActiveNodesTab.REMOTE_TARGETS,
    val addNodeWizard: AddNodeWizardState = AddNodeWizardState(),
    val availableSkills: List<SkillListItem> = emptyList(),
    val skillsLoading: Boolean = false,
    val commandEntriesBySession: Map<String, List<CommandTimelineEntry>> = emptyMap(),
    val operationsHub: OperationsHubState = OperationsHubState(),
    val inboxTab: InboxTab = InboxTab.NEEDS_YOU,
    val inbox: InboxUiState = InboxUiState(),
    val broadcastInbox: List<BroadcastInboxItem> = emptyList(),
    val broadcastInboxLoading: Boolean = false,
    val integrationsHub: IntegrationsHubState = IntegrationsHubState(),
    val reviewerSafety: ReviewerSafetyState = ReviewerSafetyState(),
    val pairedDevices: PairedDevicesState = PairedDevicesState(),
    val showPairedDevicesSheet: Boolean = false,
    val webSessions: WebSessionsState = WebSessionsState(),
    val linkWebSessionSheet: LinkWebSessionSheetState = LinkWebSessionSheetState(),
    val healthEvolution: HealthEvolutionState = HealthEvolutionState(),
    val smartHome: SmartHomeState = SmartHomeState(),
    val fiduciaryCenter: FiduciaryCenterState = FiduciaryCenterState(),
    val ambientFleet: AmbientFleetState = AmbientFleetState(),
    val privacyEdge: PrivacyEdgeState = PrivacyEdgeState(),
    val meshSync: MeshSyncState = MeshSyncState(),
    val confirmingOperation: OperationConfirmSheetState? = null,
    val operationDetailSheet: OperationDetailSheetState? = null,
    val activity: ActivityUiState = ActivityUiState(),
    val team: TeamUiState = TeamUiState(),
    val rewindSheet: RewindSheetState? = null,

    val onboardingStep: Int = 1,
    val verifiedServer: VerifiedPairingServer? = null,
    val pendingPairing: PendingPairingRequest? = null,
    val onboardingBusy: Boolean = false,
    val onboardingViaRelay: Boolean = false,
    val onboardingError: String? = null,
    val pairingProblem: PairingProblem? = null,
    val pairingShowPasteLink: Boolean = false,
    val pairingLastUri: String = "",
    val disconnectedServerName: String = "",
    val pushNotifications: PushNotificationsUiState = PushNotificationsUiState(),

    val voiceMuted: Boolean = false,
    val voiceTranscriptUser: String = "",
    val voiceTranscriptAura: String = "",
    val talkPreferences: TalkPreferences = TalkPreferences(),
    val talk: TalkSessionState = TalkSessionState(),

    val toastMessage: String? = null,
    val toastIsError: Boolean = false,
    val rotatingCredential: Boolean = false,
    val appUpdate: AppUpdateUiState = AppUpdateUiState(),
    val serverCapabilities: SystemCapabilitiesResponse? = null,
    val serverUpdate: ServerUpdateUiState = ServerUpdateUiState(),
    val clientUpgradeRequired: ClientUpgradeRequiredState? = null,
) {
    val isServerApiTooOld: Boolean
        get() = serverCapabilities?.isServerBelowFloor == true
    val hasApprovalsCapability: Boolean
        get() = paired == null || paired.capabilities.isEmpty() || paired.capabilities.any { it.equals("approvals", ignoreCase = true) }

    val hasChatCapability: Boolean
        get() = paired == null || paired.capabilities.isEmpty() || paired.capabilities.any { it.equals("chat", ignoreCase = true) }

    val openApprovalsCount: Int
        get() = approvals.count { it.state == "opening" || it.state == "pending" }

    val unreadBroadcastCount: Int
        get() = broadcastInbox.count { it.unread }

    val inboxNeedsBadgeCount: Int
        get() = if (!hasApprovalsCapability) {
            0
        } else if (inbox.hasServerCounts) {
            inbox.needsTotal
        } else {
            openApprovalsCount
        }

    val inboxHasUnseenUpdates: Boolean
        get() = if (!hasChatCapability) {
            false
        } else if (inbox.hasServerCounts) {
            inbox.updatesUnseen > 0
        } else {
            unreadBroadcastCount > 0
        }

    val inboxBadgeCount: Int
        get() = if (inbox.hasServerCounts) {
            inboxNeedsBadgeCount
        } else {
            openApprovalsCount + unreadBroadcastCount
        }

    val activeAskAboutDraft: InboxAskAboutDraft?
        get() = inbox.askAboutDraftBySession[activeSessionId]

    val activeSessionInboxItems: List<InboxItem>
        get() = inbox.sessionInboxItems[activeSessionId].orEmpty()

    val activeCanvasCount: Int
        get() {
            val sessionCount = panelsForSession(canvasPanels, activeSessionId).size
            return if (sessionCount > 0) sessionCount else canvasPanels.size
        }

    val isReadOnlyCrossChannel: Boolean
        get() = activeSessionOrigin.isNotBlank() && activeSessionOrigin != "app"

    val activePersonaSummary: PersonaSummary?
        get() = personas.firstOrNull { it.id.equals(activePersona, ignoreCase = true) }

    val activePersonaDisplayName: String
        get() = activePersonaSummary?.displayName() ?: defaultPersonaDisplayName(activePersona)

    val activeDraft: String
        get() = sessionDrafts[activeSessionId].orEmpty()

    val pendingAttachments: List<PendingAttachment>
        get() = pendingAttachmentsBySession[activeSessionId].orEmpty()

    val uploadingAttachmentCount: Int
        get() = uploadingAttachmentCountBySession[activeSessionId] ?: 0

    val activeCommandEntries: List<CommandTimelineEntry>
        get() = commandEntriesBySession[activeSessionId].orEmpty()

    val operationsBadgeCount: Int
        get() = operationsHub.badgeCount

    fun hasOperation(operationId: String): Boolean {
        val cat = commandCatalog ?: return false
        return cat.groups.any { g -> g.operations.any { it.id == operationId } }
    }

    val reviewerAvailable: Boolean get() = hasOperation("reviewer.status")
    val smartHomeAvailable: Boolean get() = hasOperation("home.status")
    val federationAvailable: Boolean get() = hasOperation("federation.peers-list")
    val healthEvolutionAvailable: Boolean
        get() = hasOperation("limitations.list") || hasOperation("improve.status") || hasOperation("evals.list")
    val memoryGraphAvailable: Boolean get() = hasOperation("memory.graph-search")
    val memoryPlaybooksAvailable: Boolean get() = hasOperation("memory.playbooks-list")
    val archiveForgetAvailable: Boolean get() = hasOperation("archive.forget")
    val fiduciaryAvailable: Boolean
        get() = hasOperation("constitution.show") || hasOperation("delegation.grants-list")
    val ambientFleetAvailable: Boolean get() = hasOperation("ambient.nodes-list")
    val privacyAvailable: Boolean get() = hasOperation("privacy.status")
    val meshAvailable: Boolean get() = hasOperation("mesh.status")

    val turnRunning: Boolean
        get() = activeSessionId.isNotBlank() && activeSessionId in runningTurnSessionIds

    val hasMoreBefore: Boolean
        get() = activeSessionId.isNotBlank() && (sessionHasMoreBefore[activeSessionId] == true)

    val loadingOlderEvents: Boolean
        get() = activeSessionId.isNotBlank() && activeSessionId in loadingOlderEventsSessionIds

    fun withTurnRunning(sessionId: String?, running: Boolean): AuraUiState {
        val sid = sessionId?.takeIf { it.isNotBlank() } ?: return this
        val next = if (running) runningTurnSessionIds + sid else runningTurnSessionIds - sid
        return if (next == runningTurnSessionIds) this else copy(runningTurnSessionIds = next)
    }
}

class AuraAppController(
    private val scope: CoroutineScope,
    private val api: AuraApiClient,
    private val realtime: AuraRealtimeClient,
    private val localStore: AuraLocalStore,
    private val credentialStore: SecureCredentialStore,
    private val pairingCoordinator: PairingCoordinator,
    private val outboxCoordinator: OutboxCoordinator,
    private val approvalCoordinator: ApprovalCoordinator,
    private val revocationCoordinator: RevocationCoordinator,
    private val operationCoordinator: OperationCoordinator? = null,
    private val reviewerCoordinator: ReviewerCoordinator? = null,
    private val configControlCoordinator: ConfigControlCoordinator? = null,
    private val platformNodeExecutor: PlatformNodeExecutor = NoopPlatformNodeExecutor(),
    private val serverPubKeyProvider: () -> ByteArray = { ByteArray(0) },
    private val deviceNameProvider: () -> String = { "Android Device" },
    private val platformName: String = "android",
    private val onOutboundAudioFrame: (BinaryAudioFrame) -> Unit = {},
    private val onStopAudioPlayback: () -> Unit = {},
    private val deviceSpeechSynthesizer: DeviceSpeechSynthesizer = NoOpDeviceSpeechSynthesizer,
    private val sendAudioJsonFrame: suspend (type: String, sessionId: String?, payload: JsonElement) -> Boolean = { type, sessionId, payload ->
        realtime.sendJsonFrame(stream = "audio", type = type, sessionId = sessionId, payload = payload)
    },
    private val sendAudioBinaryFrame: suspend (BinaryAudioFrame) -> Boolean = { frame ->
        realtime.sendAudioFrame(frame)
    },
    private val sendVideoBinaryFrame: suspend (BinaryVideoFrame) -> Boolean = { frame ->
        realtime.sendVideoFrame(frame)
    },
    private val nowMs: () -> Long = { 0L },
    private val appLockGraceMs: Long = AppLockPolicy.DEFAULT_BACKGROUND_GRACE_MS,
    private val edgeSlmEngine: EdgeSlmEngine = UnavailableEdgeSlmEngine,
    private val signEdgeTriagePayload: suspend (ByteArray) -> Pair<String, String> = { payload ->
        "ed25519" to PlatformCrypto.base64Encode(PlatformCrypto.sha256(payload))
    },
    private val cronPollIntervalMs: Long = DEFAULT_CRON_POLL_INTERVAL_MS,
    private val cronPollMaxDurationMs: Long = DEFAULT_CRON_POLL_MAX_DURATION_MS,
    private val pendingCrashStore: PendingCrashStore? = null,
    private val appUpdateManager: AppUpdateManager = UnsupportedAppUpdateManager,
    private val relayManager: RelayTransportManager? = null,
    private val platformPush: PlatformPushBridge = NoOpPlatformPushBridge,
) {
    private val pushCoordinator = PushNotificationsCoordinator(
        api = api,
        credentialStore = credentialStore,
        platformPush = platformPush,
        nowMs = nowMs,
    )
    private var pushTestTimeoutJob: Job? = null
    private var pushTestTimeoutMs: Long = 30_000L
    private val pinnedReceiptSigners = mutableMapOf<String, Pair<String, ByteArray>>()
    private val edgeSlmCoordinator = EdgeSlmCoordinator(
        store = localStore,
        engine = edgeSlmEngine,
        signPayload = signEdgeTriagePayload,
        nowMs = nowMs,
    )
    private data class PendingDeepLink(
        val eventType: String,
        val refId: String,
    )

    private data class PendingIncomingShare(
        val text: String?,
        val files: List<SharedFileInput>,
    )

    companion object {
        const val CANVAS_EMPTY_SHEET_ID: String = "__canvas_empty__"
        private const val EVENT_PAGE_LIMIT: Int = 100
        private const val SESSION_PAGE_LIMIT: Int = 50
        private const val MAX_RETAINED_EVENTS: Int = 2_000
        private const val MAX_EVENT_PAGES: Int = 50
        private const val DEFAULT_CRON_POLL_INTERVAL_MS: Long = 2_000L
        private const val DEFAULT_CRON_POLL_MAX_DURATION_MS: Long = 30_000L
        private const val MAX_BROADCAST_INBOX_ITEMS: Int = 100
        private const val MAX_CHAT_SEED_BODY_CHARS: Int = 3_000
        private val NODE_ISO_REGEX = Regex("""^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.(\d+))?Z$""")
    }

    private val _state = MutableStateFlow(
        AuraUiState(
            appUpdate = AppUpdateUiState(
                supported = appUpdateManager.isSupported,
                currentVersionName = appUpdateManager.currentVersionName,
                currentVersionCode = appUpdateManager.currentVersionCode,
            ),
        ),
    )
    val state: StateFlow<AuraUiState> = _state.asStateFlow()
    private val _talkMicRmsFlow = MutableStateFlow(0f)
    val talkMicRmsFlow: StateFlow<Float> = _talkMicRmsFlow.asStateFlow()
    private val _talkPlaybackRmsFlow = MutableStateFlow(0f)
    val talkPlaybackRmsFlow: StateFlow<Float> = _talkPlaybackRmsFlow.asStateFlow()
    private val previewCache = BoundedByteLruCache<String, ByteArray>(
        maxBytes = DEFAULT_IMAGE_CACHE_MAX_BYTES,
        sizeOf = { it.size },
    )
    private val inFlightPreviewIds = mutableSetOf<String>()
    private var hasServerPersonas: Boolean = false
    private val talkGenerationGate = TalkGenerationGate()
    private var captionSeq: Long = 0L
    private var assistantTranscriptGenerationId: Long = -1L
    private var talkStartInFlight: Boolean = false
    private var configRestartWaitJob: Job? = null
    private var setupRestartWaitJob: Job? = null
    private var setupLocalPollJob: Job? = null
    private var setupAiCheckJob: Job? = null
    private var setupRateLimitJob: Job? = null
    private var setupProgressCheckSeq: Long = 0L
    private val resentBudgetCardKeys = mutableSetOf<String>()
    private var hasStarted: Boolean = false
    private var videoFrameSeq: UInt = 0u
    private val videoRateLimiter = VideoFrameRateLimiter(maxFps = 1)
    private var lastBackgroundedAtMs: Long? = null
    private var pendingDeepLink: PendingDeepLink? = null
    private var pendingWebLoginUri: String? = null
    private var pendingShare: PendingIncomingShare? = null
    private var pairingJob: Job? = null
    private var relayMigrationJob: Job? = null
    private val relayMigrationMutex = Mutex()
    private var smartHomeCanvasRefreshJob: Job? = null
    private var cronRunPollJob: Job? = null
    private var appUpdateJob: Job? = null
    private var appInForeground: Boolean = true
    private var lastNodePermissions: Map<String, String> = emptyMap()
    private var nodeRuntimeController: NodeRuntimeController? = null
    private var cachedServerPubKey32: ByteArray? = null
    private var nodeCapabilityGranted: Boolean? = null
    private val sessionEventWindowLimits = mutableMapOf<String, Int>()
    private var sessionsPaginatedBeyondFirstPage: Boolean = false
    private val diagnosticBreadcrumbs = ArrayDeque<ClientErrorBreadcrumb>(16)
    private val diagnosticDedupeWindowMs = mutableMapOf<String, Long>()
    private var activityTraceRequestSeq: Long = 0L
    private var activityDiffRequestSeq: Long = 0L
    private var webQrInspectGen: Long = 0L
    private var webSessionsGen: Long = 0L
    private var webQrLoginJob: Job? = null
    private class CoalescingRefresher(
        private val scope: CoroutineScope,
        private val block: suspend () -> Unit,
    ) {
        private val mutex = Mutex()
        private var pending: Boolean = false
        private var loopJob: Job? = null

        fun trigger() {
            scope.launch {
                mutex.withLock {
                    if (loopJob?.isActive == true) {
                        pending = true
                    } else {
                        pending = false
                        loopJob = scope.launch { runLoop() }
                    }
                }
            }
        }

        private suspend fun runLoop() {
            val selfJob = currentCoroutineContext()[Job]
            try {
                while (true) {
                    block()
                    val rerun = mutex.withLock {
                        if (pending) {
                            pending = false
                            true
                        } else {
                            if (loopJob == selfJob) {
                                loopJob = null
                            }
                            false
                        }
                    }
                    if (!rerun) break
                }
            } finally {
                withContext(NonCancellable) {
                    mutex.withLock {
                        if (loopJob == selfJob) {
                            pending = false
                            loopJob = null
                        }
                    }
                }
            }
        }

        fun cancel() {
            scope.launch {
                mutex.withLock {
                    pending = false
                    loopJob?.cancel()
                    loopJob = null
                }
            }
        }
    }

    private data class PendingDeltaState(
        val sessionId: String? = null,
        val turnId: String? = null,
        val buffer: String = "",
        val generation: Long = 0L,
        val flushJob: Job? = null,
        val lastFlushMs: Long = 0L,
        val hasFlushed: Boolean = false,
    )

    private val approvalsRefresher = CoalescingRefresher(scope) {
        val paired = _state.value.paired ?: return@CoalescingRefresher
        refreshApprovalsOnly(paired)
    }
    private val clarificationsRefresher = CoalescingRefresher(scope) {
        val paired = _state.value.paired ?: return@CoalescingRefresher
        refreshClarificationsOnly(paired)
    }
    private val sessionsRefresher = CoalescingRefresher(scope) {
        val paired = _state.value.paired ?: return@CoalescingRefresher
        refreshSessionsOnly(paired)
    }
    private val inboxRefresher = CoalescingRefresher(scope) {
        val paired = _state.value.paired ?: return@CoalescingRefresher
        refreshInboxCountsAndActiveView(paired)
    }
    private val sessionInboxRefresher = CoalescingRefresher(scope) {
        val paired = _state.value.paired ?: return@CoalescingRefresher
        val sid = _state.value.activeSessionId
        if (sid.isNotBlank()) {
            refreshSessionInboxInternal(paired, sid)
        }
    }
    private val seenSentUpdateIds = mutableSetOf<String>()
    private val pendingDeltaState = MutableStateFlow(PendingDeltaState())

    private fun clearPendingStreamingDelta() {
        val prev = pendingDeltaState.getAndUpdate { cur ->
            PendingDeltaState(generation = cur.generation + 1L)
        }
        prev.flushJob?.cancel()
    }

    private fun flushPendingStreamingDelta(expectedGeneration: Long? = null) {
        var sidToEmit: String? = null
        var chunkToEmit: String? = null
        var jobToCancel: Job? = null
        while (true) {
            val cur = pendingDeltaState.value
            if (expectedGeneration != null && cur.generation != expectedGeneration) {
                return
            }
            if (cur.buffer.isEmpty()) {
                if (expectedGeneration != null && cur.flushJob != null) {
                    val next = cur.copy(flushJob = null)
                    if (!pendingDeltaState.compareAndSet(cur, next)) {
                        continue
                    }
                }
                return
            }
            val next = cur.copy(
                buffer = "",
                generation = cur.generation + 1L,
                flushJob = null,
                lastFlushMs = nowMs(),
                hasFlushed = true,
            )
            if (pendingDeltaState.compareAndSet(cur, next)) {
                sidToEmit = cur.sessionId
                chunkToEmit = cur.buffer
                if (expectedGeneration == null) {
                    jobToCancel = cur.flushJob
                }
                break
            }
        }
        jobToCancel?.cancel()
        val sid = sidToEmit
        val chunk = chunkToEmit
        if (sid.isNullOrBlank() || chunk.isNullOrEmpty()) return
        _state.update { st ->
            if (st.activeSessionId != sid) {
                st
            } else {
                st.withTurnRunning(sid, true).copy(streamingBuffer = st.streamingBuffer + chunk)
            }
        }
    }

    private fun scheduleDeltaFlushJob(targetGeneration: Long, delayMs: Long) {
        val job = scope.launch {
            delay(delayMs)
            flushPendingStreamingDelta(expectedGeneration = targetGeneration)
        }
        while (true) {
            val cur = pendingDeltaState.value
            if (cur.generation != targetGeneration) {
                job.cancel()
                return
            }
            if (pendingDeltaState.compareAndSet(cur, cur.copy(flushJob = job))) {
                return
            }
        }
    }

    private fun enqueueStreamingDelta(sessionId: String, turnId: String?, delta: String) {
        if (delta.isEmpty()) return
        val cleanTurnId = turnId?.takeIf { it.isNotBlank() }
        val now = nowMs()
        while (true) {
            val cur = pendingDeltaState.value
            val sessionChanged = cur.sessionId != null && cur.sessionId != sessionId
            val turnChanged = !sessionChanged &&
                cur.sessionId == sessionId &&
                cur.turnId != null &&
                cleanTurnId != null &&
                cur.turnId != cleanTurnId
            val baseBuffer = if (sessionChanged || turnChanged) "" else cur.buffer
            val activeJob = if (sessionChanged || turnChanged) null else cur.flushJob
            val hasFlushed = if (sessionChanged || turnChanged) false else cur.hasFlushed
            val elapsed = now - cur.lastFlushMs
            val immediate = activeJob == null && (!hasFlushed || elapsed >= 33L)
            if (immediate) {
                val nextGen = cur.generation + 1L
                val next = PendingDeltaState(
                    sessionId = sessionId,
                    turnId = cleanTurnId ?: if (sessionChanged) null else cur.turnId,
                    buffer = "",
                    generation = nextGen,
                    flushJob = null,
                    lastFlushMs = now,
                    hasFlushed = true,
                )
                if (pendingDeltaState.compareAndSet(cur, next)) {
                    if (sessionChanged || turnChanged) {
                        cur.flushJob?.cancel()
                    }
                    val chunk = baseBuffer + delta
                    _state.update { st ->
                        if (st.activeSessionId != sessionId) {
                            st
                        } else {
                            st.withTurnRunning(sessionId, true).copy(streamingBuffer = st.streamingBuffer + chunk)
                        }
                    }
                    scheduleDeltaFlushJob(nextGen, 33L)
                    return
                }
            } else if (activeJob == null) {
                val nextGen = cur.generation + 1L
                val next = cur.copy(
                    sessionId = sessionId,
                    turnId = cleanTurnId ?: if (sessionChanged) null else cur.turnId,
                    buffer = baseBuffer + delta,
                    generation = nextGen,
                    flushJob = null,
                    hasFlushed = hasFlushed,
                )
                if (pendingDeltaState.compareAndSet(cur, next)) {
                    if (sessionChanged || turnChanged) {
                        cur.flushJob?.cancel()
                    }
                    val waitMs = (33L - elapsed).coerceIn(1L, 33L)
                    scheduleDeltaFlushJob(nextGen, waitMs)
                    return
                }
            } else {
                val next = cur.copy(
                    turnId = cleanTurnId ?: cur.turnId,
                    buffer = baseBuffer + delta,
                )
                if (pendingDeltaState.compareAndSet(cur, next)) {
                    return
                }
            }
        }
    }

    private data class SeededEventWindow(
        val events: List<TurnEvent>,
        val hasMoreBefore: Boolean?,
    )

    private var serverUpdatePollJob: Job? = null

    private fun seedCachedEventWindow(sessionId: String, cached: List<TurnEvent>): SeededEventWindow {
        sessionEventWindowLimits[sessionId] = EVENT_PAGE_LIMIT
        if (cached.isEmpty()) {
            return SeededEventWindow(events = emptyList(), hasMoreBefore = null)
        }
        val window = if (cached.size > EVENT_PAGE_LIMIT) {
            cached.takeLast(EVENT_PAGE_LIMIT)
        } else {
            cached
        }
        val hasMore = cached.size > EVENT_PAGE_LIMIT || cached.first().sequence > 1L
        return SeededEventWindow(events = window, hasMoreBefore = hasMore)
    }

    init {
        scope.launch {
            realtime.state.collect { conn ->
                val prev = _state.value.connectionState
                _state.update { it.copy(connectionState = conn) }
                if (conn == RealtimeConnectionState.DISCONNECTED) {
                    talkStartInFlight = false
                }
                if (conn == RealtimeConnectionState.CONNECTED && prev != RealtimeConnectionState.CONNECTED) {
                    recoverTalkSessionAfterReconnect()
                    onNodeRealtimeConnected()
                    refreshServerCapabilitiesAsync()
                    _state.value.paired?.let {
                        checkSetupProgressIfNeeded(it)
                        scheduleRelayAddressMigrationCheck(it)
                    }
                    val currentState = _state.value
                    if (currentState.serverUpdate.isJobActive || currentState.route == AppRoute.SERVER_UPDATES) {
                        refreshServerUpdateState(refresh = false)
                    }
                }
            }
        }
        scope.launch {
            realtime.controlEvents.collect { ev -> handleRealtimeEvent(ev) }
        }
        scope.launch {
            realtime.audioEvents.collect { ev -> handleAudioReceived(ev.frame) }
        }
        relayManager?.let { mgr ->
            scope.launch {
                mgr.activeTransportMode.collect { mode ->
                    _state.update { it.copy(activeTransportMode = mode) }
                }
            }
        }
    }

    fun handleAuraUri(rawUri: String) {
        val trimmed = rawUri.trim()
        if (trimmed.isBlank()) return
        val current = _state.value
        val link = AuraLink.parseOrNull(trimmed)
        if (link == null) {
            if (current.paired == null && !current.appLocked && current.route != AppRoute.LOADING) {
                verifyPairingUri(trimmed)
            }
            return
        }
        when (link) {
            is AuraLink.WebLogin -> {
                if (current.appLocked || current.route == AppRoute.LOADING) {
                    pendingWebLoginUri = trimmed
                    return
                }
                if (current.paired != null) {
                    openLinkWebSessionSheet(trimmed)
                } else {
                    showToast("Pair this device with your Aura first before signing in a browser.", isError = true)
                }
            }
            is AuraLink.Setup -> {
                if (!current.appLocked && current.route != AppRoute.LOADING) {
                    openSetupWizard(trimmed)
                }
            }
            is AuraLink.Pair -> {
                if (current.paired == null && !current.appLocked && current.route != AppRoute.LOADING) {
                    verifyPairingUri(trimmed)
                }
            }
        }
    }

    fun ensureStarted(deepLinkPairUri: String? = null) {
        if (hasStarted && _state.value.route != AppRoute.LOADING) {
            if (!deepLinkPairUri.isNullOrBlank()) {
                handleAuraUri(deepLinkPairUri)
            }
            return
        }
        start(deepLinkPairUri)
    }

    fun start(deepLinkPairUri: String? = null) {
        hasStarted = true
        scope.launch {
            val paired = credentialStore.load()
            if (paired == null) {
                pendingWebLoginUri = null
                _state.update {
                    it.copy(
                        route = AppRoute.ONBOARDING,
                        onboardingStep = 1,
                        paired = null,
                    )
                }
                if (!deepLinkPairUri.isNullOrBlank()) {
                    handleAuraUri(deepLinkPairUri)
                }
                return@launch
            }

            val cachedSessions = localStore.listSessions()
            val firstSession = cachedSessions.firstOrNull()
            val activePersonaId = firstSession?.agentId?.ifBlank { "main" } ?: "main"
            val activeId = firstSession?.id ?: NativeSessionId.generate(activePersonaId)
            val cachedEvents = localStore.listEvents(activeId)
            val seeded = seedCachedEventWindow(activeId, cachedEvents)
            val initialHasMoreBefore = seeded.hasMoreBefore?.let { mapOf(activeId to it) }.orEmpty()
            val cachedOutbox = localStore.listOutboxForSession(activeId)
            val cachedApprovals = localStore.listApprovals()
            val cachedClarifications = localStore.listClarifications()
            val cachedActivity = localStore.loadActivitySnapshot()
            val cachedTeam = localStore.loadTeamSnapshot()
            val cachedProjects = localStore.loadProjectsSnapshot()
            val cachedInboxNeeds = localStore.loadInboxSnapshot("needs")
            val cachedInboxUpdates = localStore.loadInboxSnapshot("updates")
            val cachedInboxDone = localStore.loadInboxSnapshot("done")
            val cachedInboxSyncedMs = maxOf(
                cachedInboxNeeds?.updatedAtMs ?: 0L,
                cachedInboxUpdates?.updatedAtMs ?: 0L,
                cachedInboxDone?.updatedAtMs ?: 0L,
            )
            val seededProjects = cachedProjects?.projects?.let(::sortProjectsForDisplay).orEmpty()
            val seededGeneralCount = cachedProjects?.generalSessionCount ?: 0
            val fallbackPersonas = synthesizeFallbackPersonas(cachedSessions, activePersonaId)
            val hasVisionCap = paired.capabilities.any { it.equals("vision", ignoreCase = true) }

            _state.update {
                it.copy(
                    route = AppRoute.CHAT,
                    appLocked = paired.appLockEnabled,
                    paired = paired,
                    palette = paired.palette,
                    themeMode = paired.themeMode,
                    talkPreferences = paired.talkPreferences,
                    activePersona = activePersonaId,
                    personas = it.personas.ifEmpty { fallbackPersonas },
                    activeSessionId = activeId,
                    activeSessionOrigin = firstSession?.origin?.ifBlank { "app" } ?: "app",
                    activeSessionTainted = firstSession?.tainted ?: false,
                    activeProjectId = firstSession?.projectId?.takeIf { pid -> pid.isNotBlank() },
                    deliveryMode = firstSession?.deliveryMode?.ifBlank { paired.defaultDeliveryMode } ?: paired.defaultDeliveryMode,
                    deliveryModeOverride = firstSession?.deliveryModeOverride?.trim()?.lowercase()?.takeIf { m -> m.isNotBlank() },
                    defaultDeliveryMode = paired.defaultDeliveryMode,
                    sessions = cachedSessions,
                    projects = seededProjects,
                    generalSessionCount = seededGeneralCount,
                    events = seeded.events,
                    sessionHasMoreBefore = it.sessionHasMoreBefore + initialHasMoreBefore,
                    outbox = cachedOutbox,
                    approvals = cachedApprovals,
                    clarifications = cachedClarifications,
                    inbox = if (cachedInboxSyncedMs > 0L) {
                        it.inbox.copy(
                            needsItems = cachedInboxNeeds?.items.orEmpty(),
                            needsTotal = cachedInboxNeeds?.needs ?: 0,
                            updatesItems = cachedInboxUpdates?.items.orEmpty(),
                            updatesUnseen = cachedInboxUpdates?.updatesUnseen ?: cachedInboxNeeds?.updatesUnseen ?: 0,
                            doneItems = cachedInboxDone?.items.orEmpty(),
                            doneSummary = cachedInboxDone?.doneSummary,
                            hasServerCounts = true,
                            lastSyncedAtMs = cachedInboxSyncedMs,
                        )
                    } else {
                        it.inbox
                    },
                    activity = if (cachedActivity != null) {
                        it.activity.copy(
                            runs = cachedActivity.runs,
                            pendingStaffClarifications = cachedActivity.pendingStaffClarifications,
                            showingCachedOffline = true,
                            lastSyncedAt = cachedActivity.generatedAt,
                        )
                    } else {
                        it.activity
                    },
                    team = if (cachedTeam != null) {
                        it.team.copy(
                            groups = sortTeamGroups(cachedTeam.groups),
                            showingCachedOffline = true,
                            lastUpdatedAt = cachedTeam.generatedAt.takeIf { ts -> ts.isNotBlank() },
                            ownerTimezone = cachedTeam.ownerTimezone,
                            recentCapped = cachedTeam.recentCapped,
                        )
                    } else {
                        it.team
                    },
                    talk = it.talk.copy(visionCapabilityGranted = hasVisionCap),
                )
            }

            if (!deepLinkPairUri.isNullOrBlank() && isWebLoginQrUri(deepLinkPairUri)) {
                pendingWebLoginUri = deepLinkPairUri.trim()
            }

            relayManager?.setPersistentRoute(paired.toRelayRouteConfig())
            val syncedPaired = pushCoordinator.syncPermissionOnStart(paired)
            val initialPushStatus = when {
                !syncedPaired.pushProvider.isNullOrBlank() &&
                    !syncedPaired.pushTarget.isNullOrBlank() &&
                    platformPush.hasNotificationPermission() -> PushUiStatus.ACTIVE
                !platformPush.hasNotificationPermission() && syncedPaired.pushConsentGiven ->
                    PushUiStatus.PERMISSION_DENIED
                else -> PushUiStatus.OFF_BY_OWNER
            }
            val initialDisclosure = PushCopy.disclosureFor(
                providerKind = syncedPaired.pushProvider ?: "gateway",
                distributorName = syncedPaired.unifiedPushDistributorName,
            )
            _state.update {
                it.copy(
                    paired = syncedPaired,
                    pushNotifications = it.pushNotifications.copy(
                        status = initialPushStatus,
                        disclosure = initialDisclosure,
                    ),
                )
            }
            connectAndSync(syncedPaired)
            checkSetupProgressIfNeeded(syncedPaired)
            flushPendingCrashReport(syncedPaired)
            if (!syncedPaired.appLockEnabled) {
                flushPendingDeepLink()
                flushPendingShare()
            }
        }
    }

    fun onAppBackgrounded() {
        appInForeground = false
        lastBackgroundedAtMs = nowMs()
        sendAppForegroundFrame(false)
        if (_state.value.talk.active) {
            realtime.flushCursorAsync(scope)
        } else {
            realtime.pauseForBackgroundAsync(scope)
        }
    }

    fun onAppForegrounded() {
        appInForeground = true
        val paired = _state.value.paired
        if (paired != null && AppLockPolicy.shouldRelockOnForeground(
                appLockEnabled = paired.appLockEnabled,
                lastBackgroundedAtMs = lastBackgroundedAtMs,
                nowMs = nowMs(),
                graceMs = appLockGraceMs,
            )
        ) {
            _state.update { it.copy(appLocked = true) }
        }
        lastBackgroundedAtMs = null
        _state.update { st ->
            st.copy(team = st.team.copy(foregroundTick = st.team.foregroundTick + 1L))
        }
        realtime.resumeFromBackground()
        if (paired != null) {
            if (!_state.value.team.ownerTimezoneLoaded) {
                scope.launch { refreshOwnerTimezoneInternal(paired) }
            }
            scope.launch {
                val synced = pushCoordinator.syncPermissionOnStart(paired)
                if (synced != paired) {
                    _state.update {
                        it.copy(
                            paired = synced,
                            pushNotifications = it.pushNotifications.copy(
                                status = if (!platformPush.hasNotificationPermission()) {
                                    PushUiStatus.PERMISSION_DENIED
                                } else {
                                    PushUiStatus.OFF_BY_OWNER
                                },
                            ),
                        )
                    }
                } else if (_state.value.pushNotifications.status == PushUiStatus.PERMISSION_DENIED &&
                    platformPush.hasNotificationPermission()
                ) {
                    if (_state.value.route == AppRoute.ONBOARDING && _state.value.onboardingStep == 3) {
                        onNotificationPermissionResult(true)
                    } else {
                        refreshPushNotificationState(paired)
                    }
                }
            }
        }
        if (paired != null && !_state.value.appLocked) {
            checkSetupProgressIfNeeded(paired)
        }
    }

    fun unlockAppLock() {
        _state.update { it.copy(appLocked = false) }
        _state.value.paired?.let { checkSetupProgressIfNeeded(it) }
        flushPendingDeepLink()
        flushPendingShare()
    }

    private fun updatedBackParents(
        current: Map<AppRoute, AppRoute>,
        route: AppRoute,
        returnTo: AppRoute?,
    ): Map<AppRoute, AppRoute> = if (returnTo != null && returnTo != route) {
        current + (route to returnTo)
    } else {
        current - route
    }

    private var astralRefreshSeq: Long = 0L

    fun navigate(route: AppRoute, returnTo: AppRoute? = null) {
        if (route != AppRoute.OPERATIONS) {
            stopCronRunPolling()
        }
        if (route != AppRoute.SETUP_WIZARD) {
            stopSetupBackgroundJobs()
        }
        _state.update { st ->
            st.copy(
                route = route,
                routeBackParents = updatedBackParents(st.routeBackParents, route, returnTo),
            )
        }
        if (route == AppRoute.INBOX) {
            _state.update { st -> st.copy(inbox = st.inbox.copy(singleItem = null)) }
            refreshInboxTab(_state.value.inboxTab)
        } else if (route == AppRoute.WORKSPACE_HUB) {
            refreshAstralRemote()
        }
    }

    fun navigateBack() {
        val st = _state.value
        if (st.route == AppRoute.INBOX && st.inbox.singleItem != null) {
            closeSingleInboxItem()
            return
        }
        val target = resolveBackRoute(st.route, st.routeBackParents[st.route])
        if (target != AppRoute.OPERATIONS) {
            stopCronRunPolling()
        }
        _state.update {
            it.copy(
                route = target,
                routeBackParents = it.routeBackParents - st.route,
            )
        }
        if (target == AppRoute.INBOX) {
            refreshInboxTab(_state.value.inboxTab)
        }
    }

    fun openInbox(tab: InboxTab = InboxTab.NEEDS_YOU, returnTo: AppRoute? = null) {
        stopCronRunPolling()
        _state.update { st ->
            val items = if (tab == InboxTab.UPDATES) st.broadcastInbox.map { it.copy(unread = false) } else st.broadcastInbox
            st.copy(
                route = AppRoute.INBOX,
                inboxTab = tab,
                inbox = st.inbox.copy(singleItem = null),
                broadcastInbox = items,
                routeBackParents = updatedBackParents(st.routeBackParents, AppRoute.INBOX, returnTo),
            )
        }
        refreshInboxTab(tab)
    }

    fun selectInboxTab(tab: InboxTab) {
        _state.update { st ->
            val items = if (tab == InboxTab.UPDATES) st.broadcastInbox.map { it.copy(unread = false) } else st.broadcastInbox
            st.copy(
                inboxTab = tab,
                inbox = st.inbox.copy(singleItem = null, settledDeepLinkNotice = null),
                broadcastInbox = items,
            )
        }
        refreshInboxTab(tab)
    }

    fun refreshBroadcastInbox() {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(broadcastInboxLoading = true) }
            try {
                when (
                    val res = ops.execute(
                        operationId = "broadcast.status",
                        input = buildJsonObject {
                            put("state", "succeeded")
                            put("show_content", true)
                            put("limit", 50)
                        },
                    )
                ) {
                    is OperationExecuteOutcome.Completed -> {
                        val fetched = OperationDataParser.parseBroadcastItems(res.result.data)
                        _state.update { st ->
                            val viewingUpdates = st.route == AppRoute.INBOX && st.inboxTab == InboxTab.UPDATES
                            val existingById = st.broadcastInbox.associateBy { it.id }
                            val merged = LinkedHashMap<String, BroadcastInboxItem>()
                            for (item in fetched) {
                                val prev = existingById[item.id]
                                merged[item.id] = item.copy(
                                    unread = if (viewingUpdates) false else (prev?.unread ?: false),
                                )
                            }
                            for (existing in st.broadcastInbox) {
                                if (existing.id !in merged) {
                                    merged[existing.id] = if (viewingUpdates) existing.copy(unread = false) else existing
                                }
                            }
                            st.copy(broadcastInbox = merged.values.take(MAX_BROADCAST_INBOX_ITEMS))
                        }
                    }
                    is OperationExecuteOutcome.Async -> Unit
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                Unit
            } finally {
                _state.update { it.copy(broadcastInboxLoading = false) }
            }
        }
    }

    fun continueInChatFromCronRun(job: CronJobItem, run: CronRunItem) {
        val label = job.name.ifBlank { job.id }
        val whenText = run.startedAt.ifBlank { run.finishedAt }.ifBlank { run.id }
        val body = buildString {
            append("Follow up on scheduled job \"")
            append(label)
            append("\" (")
            append(run.status.ifBlank { "completed" })
            if (whenText.isNotBlank()) {
                append(", ")
                append(whenText)
            }
            append("):\n")
            if (run.summary.isNotBlank()) {
                append(run.summary.trim().take(MAX_CHAT_SEED_BODY_CHARS))
            } else if (run.error.isNotBlank()) {
                append("Error: ")
                append(run.error.trim())
            } else {
                append("Please review this scheduled run and summarize any follow-up actions.")
            }
        }
        openChatSeededWithContext(draft = body, toast = "Loaded run into new chat")
    }

    fun continueInChatFromBroadcast(item: BroadcastInboxItem) {
        val source = when {
            item.producer.equals("cron", ignoreCase = true) -> "scheduled update"
            item.producer.isNotBlank() -> item.producer
            else -> "update"
        }
        val body = buildString {
            append("Follow up on Aura ")
            append(source)
            if (item.createdAt.isNotBlank()) {
                append(" (")
                append(item.createdAt)
                append(")")
            }
            append(":\n")
            if (item.text.isNotBlank()) {
                append(item.text.trim().take(MAX_CHAT_SEED_BODY_CHARS))
            } else {
                append("Please help me review this notification.")
            }
        }
        openChatSeededWithContext(draft = body, toast = "Loaded update into new chat")
    }

    private fun openChatSeededWithContext(draft: String, toast: String) {
        stopCronRunPolling()
        clearPendingStreamingDelta()
        val cleanPersona = _state.value.activePersona.trim().ifEmpty { "main" }
        val newSession = NativeSessionId.generate(cleanPersona)
        _state.update { st ->
            val nextDrafts = LinkedHashMap<String, String>(st.sessionDrafts)
            nextDrafts[newSession] = draft
            st.copy(
                route = AppRoute.CHAT,
                activePersona = cleanPersona,
                activeSessionId = newSession,
                activeSessionOrigin = "app",
                activeSessionTainted = false,
                activeProjectId = null,
                deliveryMode = st.defaultDeliveryMode.ifBlank { "queue" },
                deliveryModeOverride = null,
                events = emptyList(),
                outbox = emptyList(),
                streamingBuffer = "",
                streamRefreshError = null,
                loadingSessionId = null,
                activeToolSteps = emptyList(),
                sessionDrafts = nextDrafts,
                toastMessage = toast,
                toastIsError = false,
            )
        }
    }

    fun clearToast() {
        _state.update { it.copy(toastMessage = null, toastIsError = false) }
    }

    fun showToast(message: String, isError: Boolean = false) {
        _state.update { it.copy(toastMessage = message, toastIsError = isError) }
    }

    fun reconnectNow() {
        val paired = _state.value.paired ?: return
        scope.launch {
            relayManager?.resetRelayStickiness()
            relayManager?.setPersistentRoute(paired.toRelayRouteConfig())
            if (_state.value.connectionState == RealtimeConnectionState.DISCONNECTED) {
                connectAndSync(paired)
            } else {
                realtime.reconnectIfNeeded()
            }
        }
        showToast("Reconnecting…")
    }

    fun setPairingShowPasteLink(show: Boolean) {
        _state.update {
            it.copy(
                pairingShowPasteLink = show,
                pairingProblem = if (show && it.pairingProblem is PairingProblem.CameraNotAllowed) null else it.pairingProblem,
            )
        }
    }

    fun openNoAuraYetState() {
        _state.update {
            it.copy(
                pairingProblem = PairingProblem.NoAuraYet,
                pairingShowPasteLink = false,
                onboardingError = null,
            )
        }
    }

    fun setPairingCameraDenied() {
        _state.update {
            it.copy(
                pairingProblem = PairingProblem.CameraNotAllowed,
                onboardingError = null,
            )
        }
    }

    fun clearPairingCameraDenied() {
        _state.update {
            if (it.pairingProblem == PairingProblem.CameraNotAllowed) {
                it.copy(
                    pairingProblem = null,
                    onboardingError = null,
                )
            } else {
                it
            }
        }
    }

    fun reportNonAuraQrCode() {
        _state.update {
            it.copy(
                pairingProblem = PairingProblem.NotAuraCode,
                onboardingBusy = false,
                onboardingError = "This isn't an Aura code",
            )
        }
    }

    fun resetPairingScanState() {
        pairingJob?.cancel()
        pairingJob = null
        scope.launch {
            pairingCoordinator.clearTransientPairingRoute()
        }
        _state.update {
            it.copy(
                onboardingStep = 1,
                verifiedServer = null,
                pendingPairing = null,
                onboardingBusy = false,
                onboardingViaRelay = false,
                onboardingError = null,
                pairingProblem = null,
            )
        }
    }

    fun retryPairingAction() {
        val st = _state.value
        val pending = st.pendingPairing
        if (st.onboardingStep == 2 && pending != null) {
            pairingJob?.cancel()
            pairingJob = scope.launch {
                _state.update { it.copy(pairingProblem = null, onboardingError = null) }
                pollPendingPairing(pending)
            }
            return
        }
        val lastUri = st.pairingLastUri.trim()
        if (lastUri.isNotEmpty()) {
            verifyPairingUri(lastUri)
        } else {
            resetPairingScanState()
        }
    }

    fun verifyPairingUri(rawUri: String) {
        val trimmed = rawUri.trim()
        val parsedLink = try {
            AuraLink.parse(trimmed)
        } catch (_: Exception) {
            _state.update {
                it.copy(
                    onboardingBusy = false,
                    onboardingViaRelay = false,
                    pairingProblem = PairingProblem.NotAuraCode,
                    onboardingError = "This isn't an Aura code",
                )
            }
            return
        }
        when (parsedLink) {
            is AuraLink.WebLogin -> {
                if (_state.value.paired != null) {
                    openLinkWebSessionSheet(trimmed)
                } else {
                    _state.update {
                        it.copy(
                            onboardingBusy = false,
                            pairingProblem = null,
                            onboardingError = "Connect to your Aura on a computer first before signing in a browser.",
                        )
                    }
                }
                return
            }
            is AuraLink.Setup -> {
                openSetupWizard(trimmed)
                return
            }
            is AuraLink.Pair -> Unit
        }
        val pairUri = parsedLink.uri
        pairingJob?.cancel()
        pairingJob = scope.launch {
            _state.update {
                it.copy(
                    onboardingBusy = true,
                    onboardingViaRelay = pairUri.hasRelay,
                    onboardingError = null,
                    pairingProblem = null,
                    pairingShowPasteLink = false,
                    pairingLastUri = trimmed,
                )
            }
            try {
                val verified = pairingCoordinator.verifyServerFromUri(trimmed)
                _state.update {
                    it.copy(
                        verifiedServer = verified,
                        onboardingBusy = false,
                        onboardingViaRelay = verified.uri.hasRelay,
                        onboardingError = null,
                        pairingProblem = null,
                    )
                }
                redeemAndPoll(verified)
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                val problem = classifyPairingError(
                    error = e,
                    duringWait = false,
                    serverName = pairUri.computerName,
                )
                _state.update {
                    it.copy(
                        onboardingBusy = false,
                        onboardingViaRelay = false,
                        pairingProblem = problem,
                        onboardingError = resolvePairingProblemCopy(problem).title,
                    )
                }
            }
        }
    }

    fun cancelPendingPairing() {
        pairingJob?.cancel()
        pairingJob = null
        scope.launch {
            pairingCoordinator.clearTransientPairingRoute()
        }
        _state.update {
            it.copy(
                onboardingStep = 1,
                verifiedServer = null,
                pendingPairing = null,
                onboardingBusy = false,
                onboardingViaRelay = false,
                onboardingError = null,
                pairingProblem = null,
            )
        }
    }

    private suspend fun redeemAndPoll(verified: VerifiedPairingServer) {
        _state.update { it.copy(onboardingBusy = true, onboardingError = null, pairingProblem = null) }
        try {
            val pending = pairingCoordinator.redeem(
                server = verified,
                deviceName = deviceNameProvider(),
                platform = platformName,
            )
            _state.update {
                it.copy(
                    pendingPairing = pending,
                    onboardingStep = 2,
                    onboardingBusy = false,
                    pairingProblem = null,
                )
            }
            pollPendingPairing(pending)
        } catch (c: CancellationException) {
            withContext(NonCancellable) {
                pairingCoordinator.clearTransientPairingRoute()
            }
            throw c
        } catch (e: Exception) {
            pairingCoordinator.clearTransientPairingRoute()
            val problem = classifyPairingError(
                error = e,
                duringWait = false,
                serverName = verified.uri.computerName,
            )
            _state.update {
                it.copy(
                    onboardingStep = 1,
                    pendingPairing = null,
                    onboardingBusy = false,
                    onboardingViaRelay = false,
                    pairingProblem = problem,
                    onboardingError = resolvePairingProblemCopy(problem).title,
                )
            }
        }
    }

    private suspend fun pollPendingPairing(pending: PendingPairingRequest) {
        try {
            val outcome = pairingCoordinator.pollUntilSettled(
                pending = pending,
                onTransientError = { err ->
                    val transient = classifyPairingError(
                        error = err,
                        duringWait = true,
                        serverName = pending.server.uri.computerName,
                    )
                    _state.update { it.copy(pairingProblem = transient) }
                },
                onRecoveredFromError = {
                    _state.update { st ->
                        if (st.pairingProblem != null) st.copy(pairingProblem = null) else st
                    }
                },
            )
            when (outcome) {
                is PairPollOutcome.Approved -> {
                    _state.update {
                        it.copy(
                            paired = outcome.state,
                            onboardingStep = 3,
                            pairingProblem = null,
                            onboardingError = null,
                        )
                    }
                    refreshPushNotificationState(outcome.state)
                }
                PairPollOutcome.Rejected -> {
                    pairingCoordinator.clearTransientPairingRoute()
                    val problem = PairingProblem.RejectedOnComputer
                    _state.update {
                        it.copy(
                            onboardingStep = 1,
                            pendingPairing = null,
                            onboardingViaRelay = false,
                            pairingProblem = problem,
                            onboardingError = resolvePairingProblemCopy(problem).title,
                        )
                    }
                }
                PairPollOutcome.Expired, PairPollOutcome.Pending -> {
                    pairingCoordinator.clearTransientPairingRoute()
                    val problem = PairingProblem.NobodyAnswered
                    _state.update {
                        it.copy(
                            onboardingStep = 1,
                            pendingPairing = null,
                            onboardingViaRelay = false,
                            pairingProblem = problem,
                            onboardingError = resolvePairingProblemCopy(problem).title,
                        )
                    }
                }
            }
        } catch (c: CancellationException) {
            withContext(NonCancellable) {
                pairingCoordinator.clearTransientPairingRoute()
            }
            throw c
        } catch (e: Exception) {
            pairingCoordinator.clearTransientPairingRoute()
            val problem = classifyPairingError(
                error = e,
                duringWait = true,
                serverName = pending.server.uri.computerName,
            )
            _state.update {
                it.copy(
                    onboardingStep = 1,
                    pendingPairing = null,
                    onboardingBusy = false,
                    onboardingViaRelay = false,
                    pairingProblem = problem,
                    onboardingError = resolvePairingProblemCopy(problem).title,
                )
            }
        }
    }

    fun completeOnboarding() {
        val paired = _state.value.paired ?: return
        val sessionId = NativeSessionId.generate("main")
        _state.update {
            it.copy(
                route = AppRoute.CHAT,
                activeSessionId = sessionId,
                activeSessionOrigin = "app",
                activePersona = "main",
                deliveryMode = it.defaultDeliveryMode.ifBlank { "queue" },
                deliveryModeOverride = null,
            )
        }
        connectAndSync(paired)
        checkSetupProgressIfNeeded(paired)
    }

    fun switchPersona(agentId: String) {
        clearPendingStreamingDelta()
        val cleanId = agentId.trim().ifEmpty { "main" }
        val newSession = NativeSessionId.generate(cleanId)
        _state.update { st ->
            val displayName = st.personas
                .firstOrNull { it.id.equals(cleanId, ignoreCase = true) }
                ?.displayName()
                ?: defaultPersonaDisplayName(cleanId)
            st.copy(
                activePersona = cleanId,
                recentPersonaIds = recordRecentPersona(st.recentPersonaIds, cleanId),
                activeSessionId = newSession,
                activeSessionOrigin = "app",
                activeSessionTainted = false,
                activeProjectId = null,
                deliveryMode = st.defaultDeliveryMode.ifBlank { "queue" },
                deliveryModeOverride = null,
                events = emptyList(),
                outbox = emptyList(),
                streamingBuffer = "",
                streamRefreshError = null,
                loadingSessionId = null,
                activeToolSteps = emptyList(),
                toastMessage = "Persona: $displayName",
            )
        }
    }

    fun newSession() {
        switchPersona(_state.value.activePersona)
    }

    fun openSession(sessionId: String) {
        if (sessionId.isBlank()) return
        val existing = _state.value.sessions.firstOrNull { it.id == sessionId } ?: SessionSummary(id = sessionId)
        openSession(existing)
    }

    fun openSession(session: SessionSummary) {
        clearPendingStreamingDelta()
        scope.launch {
            val cached = localStore.listEvents(session.id)
            val queued = localStore.listOutboxForSession(session.id)
            val seeded = seedCachedEventWindow(session.id, cached)
            _state.update {
                val nextHasMore = seeded.hasMoreBefore?.let { hasMore ->
                    it.sessionHasMoreBefore + (session.id to hasMore)
                } ?: it.sessionHasMoreBefore
                it.copy(
                    route = AppRoute.CHAT,
                    activeSessionId = session.id,
                    activePersona = session.agentId.ifBlank { "main" },
                    activeSessionOrigin = session.origin.ifBlank { "app" },
                    activeSessionTainted = session.tainted,
                    activeProjectId = session.projectId?.takeIf { pid -> pid.isNotBlank() },
                    deliveryMode = session.deliveryMode.ifBlank { it.defaultDeliveryMode.ifBlank { "queue" } },
                    deliveryModeOverride = session.deliveryModeOverride?.trim()?.lowercase()?.takeIf { m -> m.isNotBlank() },
                    events = seeded.events,
                    sessionHasMoreBefore = nextHasMore,
                    outbox = queued,
                    streamingBuffer = "",
                    streamRefreshError = null,
                    activeToolSteps = emptyList(),
                    loadingSessionId = if (cached.isEmpty()) session.id else null,
                )
            }
            try {
                refreshSessionEvents(session.id)
                _state.value.paired?.let { p ->
                    refreshSessionInboxInternal(p, session.id)
                    refreshSessionTeamGroupsInternal(p, session.id)
                }
            } finally {
                _state.update { st ->
                    if (st.loadingSessionId == session.id) st.copy(loadingSessionId = null) else st
                }
            }
        }
    }

    fun updateSessionDraft(text: String, sessionId: String = _state.value.activeSessionId) {
        val targetId = sessionId.ifBlank { return }
        _state.update { st ->
            val next = LinkedHashMap<String, String>(st.sessionDrafts)
            if (text.isEmpty()) {
                next.remove(targetId)
            } else {
                next[targetId] = text
            }
            st.copy(sessionDrafts = next)
        }
    }

    fun continueCrossChannelInApp() {
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            val sourceId = _state.value.activeSessionId
            if (sourceId.isBlank()) return@launch
            try {
                val forked = api.continueSession(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    sessionId = sourceId,
                    idempotencyKey = "fork_${HexCodec.encodeLower(PlatformCrypto.randomBytes(8))}",
                )
                refreshSessionsAndApprovals(paired)
                _state.update { st ->
                    val forkedSession = st.sessions.firstOrNull { it.id == forked.sessionId }
                    st.copy(
                        activeSessionId = forked.sessionId,
                        activeSessionOrigin = "app",
                        activeSessionTainted = forked.tainted,
                        deliveryMode = forkedSession?.deliveryMode?.ifBlank { st.defaultDeliveryMode.ifBlank { "queue" } }
                            ?: st.defaultDeliveryMode.ifBlank { "queue" },
                        deliveryModeOverride = forkedSession?.deliveryModeOverride
                            ?.trim()?.lowercase()?.takeIf { it.isNotBlank() },
                        toastMessage = "Continued in App session",
                    )
                }
                refreshSessionEvents(forked.sessionId)
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to fork session")
            }
        }
    }

    fun sendMessage(text: String) {
        val clean = text.trim()
        val sessionId = _state.value.activeSessionId.ifBlank { NativeSessionId.generate(_state.value.activePersona) }
        val attachments = _state.value.pendingAttachmentsBySession[sessionId].orEmpty()
        val activeAbout = _state.value.inbox.askAboutDraftBySession[sessionId]?.about
        if (activeAbout != null && clean.isEmpty()) {
            showToast("Write a short question first.", isError = true)
            return
        }
        if (clean.isEmpty() && attachments.isEmpty()) return
        val tierHint = _state.value.selectedTierHint
        val effortHint = _state.value.selectedEffortHint
        val pinnedSkill = _state.value.selectedSkill
        val activeProjectId = _state.value.activeProjectId?.trim()?.takeIf { it.isNotEmpty() }

        if (activeProjectId != null) {
            val targetState = resolveActiveProjectTargetState(
                activeProjectId = activeProjectId,
                projects = _state.value.projects,
                nodeTargets = _state.value.nodeTargets,
            )
            if (targetState.sendBlocked) {
                showToast(
                    targetState.blockReason ?: "Selected project is unavailable. Switch to General to send.",
                    isError = true,
                )
                return
            }
        }

        if (activeAbout == null && attachments.isEmpty() && pinnedSkill.isNullOrBlank() && clean.equals("/rewind", ignoreCase = true)) {
            _state.update { st ->
                val nextDrafts = LinkedHashMap<String, String>(st.sessionDrafts).apply { remove(sessionId) }
                st.copy(activeSessionId = sessionId, sessionDrafts = nextDrafts)
            }
            openRewindSheet()
            return
        }

        if (activeAbout == null && attachments.isEmpty() && pinnedSkill.isNullOrBlank() && SlashCommandEngine.isRecognizedSlashCommand(clean, _state.value.commandCatalog)) {
            val paired = _state.value.paired
            if (paired != null) {
                scope.launch {
                    _state.update { st ->
                        val nextDrafts = LinkedHashMap<String, String>(st.sessionDrafts).apply { remove(sessionId) }
                        st.copy(activeSessionId = sessionId, sessionDrafts = nextDrafts)
                    }
                    try {
                        val key = "cmd_${HexCodec.encodeLower(PlatformCrypto.randomBytes(12))}"
                        val outcome = api.sendMessageOutcome(
                            baseUrl = paired.baseUrl,
                            credential = paired.credential,
                            sessionId = sessionId,
                            request = SendMessageRequest(
                                text = clean,
                                tierHint = tierHint,
                                effortHint = effortHint,
                                projectId = activeProjectId,
                            ),
                            idempotencyKey = key,
                        )
                        handleSendMessageOutcome(sessionId, outcome)
                    } catch (e: AppApiException) {
                        if (e.isRevokedOrExpired) {
                            handleRevoked()
                            return@launch
                        }
                        appendCommandEntry(
                            CommandTimelineEntry(
                                commandId = "err_${HexCodec.encodeLower(PlatformCrypto.randomBytes(6))}",
                                sessionId = sessionId,
                                command = clean.takeWhile { !it.isWhitespace() },
                                lines = listOf(e.message.ifBlank { "Command failed" }),
                                code = e.errorCode,
                                diagnostic = true,
                                createdAtMs = nowMs(),
                            ),
                        )
                    } catch (e: Exception) {
                        showToast(e.message ?: "Command failed", isError = true)
                    }
                }
                return
            }
        }

        scope.launch {
            outboxCoordinator.enqueue(
                sessionId = sessionId,
                text = clean,
                attachmentIds = attachments.map { it.artifactId },
                tierHint = tierHint,
                effortHint = effortHint,
                skill = pinnedSkill,
                projectId = activeProjectId,
                about = activeAbout,
            )
            val isOnline = _state.value.connectionState != RealtimeConnectionState.DISCONNECTED
            _state.update {
                val nextDrafts = LinkedHashMap<String, String>(it.sessionDrafts).apply { remove(sessionId) }
                val nextPendingAttachments = LinkedHashMap(it.pendingAttachmentsBySession).apply { remove(sessionId) }
                val nextAbout = it.inbox.askAboutDraftBySession - sessionId
                it.copy(
                    activeSessionId = sessionId,
                    pendingAttachmentsBySession = nextPendingAttachments,
                    selectedSkill = null,
                    sessionDrafts = nextDrafts,
                    inbox = it.inbox.copy(askAboutDraftBySession = nextAbout),
                    outbox = localStore.listOutboxForSession(sessionId),
                    streamingBuffer = if (isOnline) "" else it.streamingBuffer,
                    streamRefreshError = null,
                    activeToolSteps = if (isOnline) emptyList() else it.activeToolSteps,
                ).withTurnRunning(sessionId, isOnline || sessionId in it.runningTurnSessionIds)
            }
            flushOutboxSafe(originatingSessionId = sessionId)
        }
    }

    fun retryOutboxItem(idempotencyKey: String) {
        if (idempotencyKey.isBlank()) return
        scope.launch {
            localStore.markOutboxState(idempotencyKey, OutboxState.QUEUED, 0, null)
            val activeSid = _state.value.activeSessionId
            if (activeSid.isNotBlank()) {
                val refreshed = localStore.listOutboxForSession(activeSid)
                _state.update { st ->
                    if (st.activeSessionId == activeSid) st.copy(outbox = refreshed) else st
                }
            }
            flushOutboxSafe(originatingSessionId = activeSid)
        }
    }

    fun discardOutboxItem(idempotencyKey: String) {
        if (idempotencyKey.isBlank()) return
        scope.launch {
            localStore.deleteOutbox(idempotencyKey)
            val activeSid = _state.value.activeSessionId
            if (activeSid.isNotBlank()) {
                val refreshed = localStore.listOutboxForSession(activeSid)
                _state.update { st ->
                    if (st.activeSessionId == activeSid) st.copy(outbox = refreshed) else st
                }
            }
        }
    }

    fun uploadAttachment(filename: String, mimeType: String, bytes: ByteArray) {
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            val sessionId = _state.value.activeSessionId.ifBlank { NativeSessionId.generate(_state.value.activePersona) }
            _state.update { st ->
                val nextActiveSessionId = st.activeSessionId.ifBlank { sessionId }
                val nextCounts = LinkedHashMap(st.uploadingAttachmentCountBySession)
                nextCounts[sessionId] = (nextCounts[sessionId] ?: 0) + 1
                st.copy(
                    activeSessionId = nextActiveSessionId,
                    uploadingAttachmentCountBySession = nextCounts,
                )
            }
            try {
                val uploadKey = "up_${HexCodec.encodeLower(PlatformCrypto.randomBytes(12))}"
                val resp = api.uploadAttachment(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    sessionId = sessionId,
                    uploadKey = uploadKey,
                    filename = filename,
                    mimeType = mimeType,
                    bytes = bytes,
                )
                val uploaded = PendingAttachment(
                    artifactId = resp.primaryArtifactId,
                    filename = filename,
                    kind = resp.kind,
                )
                _state.update { st ->
                    if (sessionId !in st.uploadingAttachmentCountBySession) {
                        return@update st
                    }
                    val nextMap = LinkedHashMap(st.pendingAttachmentsBySession)
                    nextMap[sessionId] = nextMap[sessionId].orEmpty() + uploaded
                    st.copy(
                        pendingAttachmentsBySession = nextMap,
                        toastMessage = if (st.activeSessionId == sessionId) "Attached $filename" else st.toastMessage,
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Attachment upload failed")
            } finally {
                _state.update { st ->
                    val nextCounts = LinkedHashMap(st.uploadingAttachmentCountBySession)
                    val remaining = ((nextCounts[sessionId] ?: 0) - 1).coerceAtLeast(0)
                    if (remaining == 0) {
                        nextCounts.remove(sessionId)
                    } else {
                        nextCounts[sessionId] = remaining
                    }
                    st.copy(uploadingAttachmentCountBySession = nextCounts)
                }
            }
        }
    }

    fun handleIncomingShare(
        text: String? = null,
        files: List<SharedFileInput> = emptyList(),
    ) {
        val cleanText = text?.trim()?.takeIf { it.isNotEmpty() }
        if (cleanText == null && files.isEmpty()) return
        val incoming = PendingIncomingShare(text = cleanText, files = files)
        val current = _state.value
        if (current.appLocked || current.route == AppRoute.LOADING || current.paired == null) {
            pendingShare = incoming
            return
        }
        applyIncomingShare(incoming)
    }

    private fun flushPendingShare() {
        val queued = pendingShare ?: return
        val current = _state.value
        if (current.appLocked || current.route == AppRoute.LOADING || current.paired == null) return
        pendingShare = null
        applyIncomingShare(queued)
    }

    private fun applyIncomingShare(share: PendingIncomingShare) {
        val cur = _state.value
        val needsFreshSession = cur.isReadOnlyCrossChannel || cur.activeSessionId.isBlank()
        val targetSessionId = if (needsFreshSession) {
            NativeSessionId.generate(cur.activePersona.ifBlank { "main" })
        } else {
            cur.activeSessionId
        }
        if (needsFreshSession) {
            clearPendingStreamingDelta()
        }
        _state.update { st ->
            val nextDrafts = LinkedHashMap<String, String>(st.sessionDrafts)
            if (!share.text.isNullOrBlank()) {
                val existing = nextDrafts[targetSessionId].orEmpty()
                nextDrafts[targetSessionId] = if (existing.isBlank()) {
                    share.text
                } else {
                    "$existing\n\n${share.text}"
                }
            }
            st.copy(
                route = AppRoute.CHAT,
                activeSessionId = targetSessionId,
                activeSessionOrigin = if (needsFreshSession) "app" else st.activeSessionOrigin,
                activeSessionTainted = if (needsFreshSession) false else st.activeSessionTainted,
                deliveryMode = if (needsFreshSession) st.defaultDeliveryMode.ifBlank { "queue" } else st.deliveryMode,
                deliveryModeOverride = if (needsFreshSession) null else st.deliveryModeOverride,
                events = if (needsFreshSession) emptyList() else st.events,
                outbox = if (needsFreshSession) emptyList() else st.outbox,
                sessionDrafts = nextDrafts,
            )
        }
        for (file in share.files) {
            uploadAttachment(file.filename, file.mimeType, file.bytes)
        }
    }

    fun removePendingAttachment(artifactId: String) {
        _state.update { st ->
            val sid = st.activeSessionId
            if (sid.isBlank()) return@update st
            val existing = st.pendingAttachmentsBySession[sid].orEmpty()
            val filtered = existing.filterNot { it.artifactId == artifactId }
            if (filtered.size == existing.size) return@update st
            val nextMap = LinkedHashMap(st.pendingAttachmentsBySession)
            if (filtered.isEmpty()) {
                nextMap.remove(sid)
            } else {
                nextMap[sid] = filtered
            }
            st.copy(pendingAttachmentsBySession = nextMap)
        }
    }

    fun setDefaultDeliveryMode(mode: String) {
        val normalized = when (mode.trim().lowercase()) {
            "steer", "queue", "interrupt" -> mode.trim().lowercase()
            else -> "queue"
        }
        scope.launch {
            credentialStore.updateDefaultDeliveryMode(normalized)
            _state.update { st ->
                st.copy(
                    defaultDeliveryMode = normalized,
                    paired = st.paired?.copy(defaultDeliveryMode = normalized),
                )
            }
            showToast("Default mode: $normalized")
        }
    }

    fun selectEffortHint(hint: String?) {
        val normalized = hint?.trim()?.lowercase()?.takeIf {
            it in setOf("off", "low", "medium", "high", "max")
        }
        _state.update { it.copy(selectedEffortHint = normalized) }
    }

    fun setDeliveryMode(mode: String) {
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            val sessionId = _state.value.activeSessionId
            if (sessionId.isBlank()) return@launch
            try {
                val resp = api.setDeliveryMode(paired.baseUrl, paired.credential, sessionId, mode)
                applySessionDeliveryModeUpdate(sessionId, resp.effectiveMode, resp.sessionOverride)
                val normalizedOverride = resp.sessionOverride.trim().lowercase()
                val toast = if (normalizedOverride.isBlank()) {
                    "Follow-up: default (${resp.effectiveMode})"
                } else {
                    "Follow-up: ${resp.effectiveMode}"
                }
                showToast(toast)
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to update mode")
            }
        }
    }

    private suspend fun applySessionDeliveryModeUpdate(
        sessionId: String,
        effectiveMode: String,
        sessionOverride: String,
    ) {
        val normalizedEffective = effectiveMode.trim().lowercase().ifBlank { "queue" }
        val normalizedOverride = sessionOverride.trim().lowercase().takeIf { it.isNotBlank() }
        val existing = _state.value.sessions.firstOrNull { it.id == sessionId }
            ?: localStore.listSessions().firstOrNull { it.id == sessionId }
        val updated = (existing ?: SessionSummary(
            id = sessionId,
            agentId = _state.value.activePersona.ifBlank { "main" },
            origin = _state.value.activeSessionOrigin.ifBlank { "app" },
        )).copy(
            deliveryMode = normalizedEffective,
            deliveryModeOverride = normalizedOverride,
        )
        localStore.upsertSessions(listOf(updated))
        _state.update { st ->
            val foundInState = st.sessions.any { it.id == sessionId }
            val nextSessions = if (foundInState) {
                st.sessions.map { s ->
                    if (s.id == sessionId) {
                        s.copy(
                            deliveryMode = normalizedEffective,
                            deliveryModeOverride = normalizedOverride,
                        )
                    } else {
                        s
                    }
                }
            } else {
                listOf(updated) + st.sessions
            }
            if (st.activeSessionId == sessionId) {
                st.copy(
                    sessions = nextSessions,
                    deliveryMode = normalizedEffective,
                    deliveryModeOverride = normalizedOverride,
                )
            } else {
                st.copy(sessions = nextSessions)
            }
        }
    }

    fun cancelActiveTurn() {
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            val sessionId = _state.value.activeSessionId
            if (sessionId.isBlank()) return@launch
            try {
                api.cancelTurn(paired.baseUrl, paired.credential, sessionId)
                _state.update { it.withTurnRunning(sessionId, false).copy(toastMessage = "Turn stopped") }
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to stop turn")
            }
        }
    }

    fun renameSession(sessionId: String, title: String) {
        val clean = title.trim()
        if (sessionId.isBlank() || clean.isEmpty()) return
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            try {
                val resp = api.setSessionTitle(paired.baseUrl, paired.credential, sessionId, clean)
                applySessionTitleUpdate(resp.sessionId, resp.title, resp.titleLocked)
                showToast("Session renamed")
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to rename session")
            }
        }
    }

    fun forkSession(sessionId: String) {
        if (sessionId.isBlank()) return
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            try {
                val res = api.continueSession(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    sessionId = sessionId,
                    idempotencyKey = "fork_${HexCodec.encodeLower(PlatformCrypto.randomBytes(8))}",
                )
                val targetId = res.sessionId
                if (targetId.isNotBlank()) {
                    refreshSessionsOnly(paired)
                    openSession(targetId)
                    showToast("Forked conversation")
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to fork conversation", isError = true)
            }
        }
    }

    fun deleteSession(sessionId: String, cascadeForks: Boolean = false) {
        if (sessionId.isBlank()) return
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            _state.update { it.copy(deletingSessionId = sessionId) }
            try {
                val resp = api.deleteSession(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    sessionId = sessionId,
                    cascadeForks = cascadeForks,
                )
                val deletedIds = resp.deletedSessionIds.ifEmpty { listOf(sessionId) }
                applyDeletedSessions(deletedIds)
                _state.update {
                    it.copy(
                        deletingSessionId = if (it.deletingSessionId == sessionId) null else it.deletingSessionId,
                        pendingCascadeDeleteSessionId = if (it.pendingCascadeDeleteSessionId == sessionId) null else it.pendingCascadeDeleteSessionId,
                        toastMessage = if (deletedIds.size > 1) "Deleted session and forked chats" else "Session deleted",
                    )
                }
            } catch (e: AppApiException) {
                if (e.statusCode == 409 && e.errorCode == "session_has_forks" && !cascadeForks) {
                    _state.update {
                        it.copy(
                            deletingSessionId = if (it.deletingSessionId == sessionId) null else it.deletingSessionId,
                            pendingCascadeDeleteSessionId = sessionId,
                        )
                    }
                } else {
                    _state.update {
                        it.copy(
                            deletingSessionId = if (it.deletingSessionId == sessionId) null else it.deletingSessionId,
                            toastMessage = e.message.ifBlank { "Failed to delete session" },
                        )
                    }
                }
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        deletingSessionId = if (it.deletingSessionId == sessionId) null else it.deletingSessionId,
                        toastMessage = e.message ?: "Failed to delete session",
                    )
                }
            }
        }
    }

    fun dismissCascadeDeletePrompt() {
        _state.update { it.copy(pendingCascadeDeleteSessionId = null) }
    }

    private suspend fun applyDeletedSessions(deletedIds: List<String>) {
        val removedSet = deletedIds.filter { it.isNotBlank() }.toSet()
        if (removedSet.isEmpty()) return
        for (id in removedSet) {
            localStore.deleteSession(id)
            sessionEventWindowLimits.remove(id)
        }
        val remaining = localStore.listSessions().filterNot { it.id in removedSet }
        val activeDeleted = _state.value.activeSessionId in removedSet
        val nextSession = if (activeDeleted) remaining.firstOrNull() else null
        val nextSeeded = if (activeDeleted && nextSession != null) {
            seedCachedEventWindow(nextSession.id, localStore.listEvents(nextSession.id))
        } else {
            SeededEventWindow(emptyList(), null)
        }
        val nextOutbox = if (activeDeleted && nextSession != null) {
            localStore.listOutboxForSession(nextSession.id)
        } else {
            emptyList()
        }
        if (activeDeleted) {
            clearPendingStreamingDelta()
        }
        _state.update { st ->
            val nextDrafts = LinkedHashMap<String, String>(st.sessionDrafts)
            for (id in removedSet) {
                nextDrafts.remove(id)
            }
            val cleanedHasMore = st.sessionHasMoreBefore - removedSet
            val cleanedLoadingOlder = st.loadingOlderEventsSessionIds - removedSet
            val cleanedCommandEntries = st.commandEntriesBySession - removedSet
            val cleanedPendingAttachments = st.pendingAttachmentsBySession - removedSet
            val cleanedUploadingCounts = st.uploadingAttachmentCountBySession - removedSet
            if (!activeDeleted) {
                st.copy(
                    sessions = remaining,
                    sessionDrafts = nextDrafts,
                    pendingAttachmentsBySession = cleanedPendingAttachments,
                    uploadingAttachmentCountBySession = cleanedUploadingCounts,
                    sessionHasMoreBefore = cleanedHasMore,
                    loadingOlderEventsSessionIds = cleanedLoadingOlder,
                    commandEntriesBySession = cleanedCommandEntries,
                    runningTurnSessionIds = st.runningTurnSessionIds - removedSet,
                    pendingCascadeDeleteSessionId = st.pendingCascadeDeleteSessionId?.takeUnless { it in removedSet },
                )
            } else if (nextSession != null) {
                val updatedHasMore = nextSeeded.hasMoreBefore?.let { hasMore ->
                    cleanedHasMore + (nextSession.id to hasMore)
                } ?: cleanedHasMore
                st.copy(
                    sessions = remaining,
                    sessionDrafts = nextDrafts,
                    pendingAttachmentsBySession = cleanedPendingAttachments,
                    uploadingAttachmentCountBySession = cleanedUploadingCounts,
                    activeSessionId = nextSession.id,
                    activePersona = nextSession.agentId.ifBlank { "main" },
                    activeSessionOrigin = nextSession.origin.ifBlank { "app" },
                    activeSessionTainted = nextSession.tainted,
                    deliveryMode = nextSession.deliveryMode.ifBlank { st.defaultDeliveryMode.ifBlank { "queue" } },
                    deliveryModeOverride = nextSession.deliveryModeOverride?.trim()?.lowercase()?.takeIf { m -> m.isNotBlank() },
                    events = nextSeeded.events,
                    sessionHasMoreBefore = updatedHasMore,
                    loadingOlderEventsSessionIds = cleanedLoadingOlder,
                    commandEntriesBySession = cleanedCommandEntries,
                    outbox = nextOutbox,
                    streamingBuffer = "",
                    streamRefreshError = null,
                    activeToolSteps = emptyList(),
                    runningTurnSessionIds = st.runningTurnSessionIds - removedSet,
                    pendingCascadeDeleteSessionId = null,
                )
            } else {
                val freshId = NativeSessionId.generate(st.activePersona.ifBlank { "main" })
                st.copy(
                    sessions = remaining,
                    sessionDrafts = nextDrafts,
                    pendingAttachmentsBySession = cleanedPendingAttachments,
                    uploadingAttachmentCountBySession = cleanedUploadingCounts,
                    activeSessionId = freshId,
                    activeSessionOrigin = "app",
                    activeSessionTainted = false,
                    deliveryMode = st.defaultDeliveryMode.ifBlank { "queue" },
                    deliveryModeOverride = null,
                    events = emptyList(),
                    sessionHasMoreBefore = cleanedHasMore,
                    loadingOlderEventsSessionIds = cleanedLoadingOlder,
                    commandEntriesBySession = cleanedCommandEntries,
                    outbox = emptyList(),
                    streamingBuffer = "",
                    streamRefreshError = null,
                    activeToolSteps = emptyList(),
                    runningTurnSessionIds = st.runningTurnSessionIds - removedSet,
                    pendingCascadeDeleteSessionId = null,
                )
            }
        }
        if (activeDeleted && nextSession != null) {
            refreshSessionEvents(nextSession.id)
        }
    }

    private suspend fun applySessionTitleUpdate(sessionId: String, title: String, titleLocked: Boolean) {
        val existing = _state.value.sessions.firstOrNull { it.id == sessionId }
        if (existing != null) {
            localStore.upsertSessions(listOf(existing.copy(title = title, titleLocked = titleLocked)))
            val refreshed = localStore.listSessions()
            _state.update { it.copy(sessions = refreshed) }
        } else {
            val paired = _state.value.paired
            if (paired != null) {
                refreshSessionsAndApprovals(paired)
            }
        }
    }

    fun inspectApproval(tokenId: String) {
        scope.launch {
            val existing = _state.value.approvals.firstOrNull { it.tokenId == tokenId }
            _state.update {
                it.copy(
                    inspectingApproval = existing ?: it.inspectingApproval,
                    inspectingApprovalLoadError = null,
                )
            }
            try {
                val full = approvalCoordinator.loadDetail(tokenId)
                _state.update {
                    it.copy(
                        inspectingApproval = full,
                        inspectingApprovalLoadError = null,
                        approvals = localStore.listApprovals(),
                    )
                }
            } catch (e: Exception) {
                val message = e.message ?: "Failed to load approval arguments"
                _state.update { it.copy(inspectingApprovalLoadError = message) }
                showToast(message)
            }
        }
    }

    fun dismissApprovalSheet() {
        _state.update {
            it.copy(
                inspectingApproval = null,
                inspectingApprovalLoadError = null,
                approvalBusy = false,
            )
        }
    }

    fun openCanvasPanel(panelId: String? = null) {
        _state.update { st ->
            val targetId = panelId?.takeIf { id -> st.canvasPanels.any { it.id == id } }
                ?: panelsForSession(st.canvasPanels, st.activeSessionId).firstOrNull()?.id
                ?: st.canvasPanels.firstOrNull()?.id
                ?: CANVAS_EMPTY_SHEET_ID
            st.copy(inspectingCanvasPanelId = targetId)
        }
    }

    fun dismissCanvasSheet() {
        _state.update { it.copy(inspectingCanvasPanelId = null) }
    }

    fun toggleCanvasChecklist(
        panelId: String,
        checklistId: String,
        itemId: String,
        checked: Boolean,
    ) {
        val snapshot = _state.value.canvasPanels
        val existing = snapshot.firstOrNull { it.id == panelId } ?: return
        val optimistic = optimisticallyToggleChecklist(existing, checklistId, itemId, checked)
        _state.update { st ->
            st.copy(
                canvasPanels = st.canvasPanels.map { if (it.id == panelId) optimistic else it },
                canvasBusyPanelId = panelId,
            )
        }
        scope.launch {
            val paired = _state.value.paired
            if (paired == null) {
                _state.update { st ->
                    st.copy(
                        canvasPanels = upsertPanel(st.canvasPanels, existing),
                        canvasBusyPanelId = if (st.canvasBusyPanelId == panelId) null else st.canvasBusyPanelId,
                    )
                }
                return@launch
            }
            try {
                val resp = api.submitCanvasAction(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    panelId = panelId,
                    req = CanvasActionRequest(
                        actionType = "toggle_checklist",
                        checklistId = checklistId,
                        itemId = itemId,
                        checked = checked,
                        sessionId = existing.sessionId.ifBlank { _state.value.activeSessionId.ifBlank { null } },
                    ),
                )
                _state.update { st ->
                    val nextPanels = if (resp.panel != null) {
                        upsertPanel(st.canvasPanels, resp.panel)
                    } else {
                        st.canvasPanels
                    }
                    st.copy(
                        canvasPanels = nextPanels,
                        canvasBusyPanelId = if (st.canvasBusyPanelId == panelId) null else st.canvasBusyPanelId,
                    )
                }
            } catch (e: Exception) {
                _state.update { st ->
                    st.copy(
                        canvasPanels = upsertPanel(st.canvasPanels, existing),
                        canvasBusyPanelId = if (st.canvasBusyPanelId == panelId) null else st.canvasBusyPanelId,
                        toastMessage = e.message ?: "Failed to update checklist",
                    )
                }
            }
        }
    }

    fun triggerCanvasPromptButton(panelId: String, buttonId: String) {
        val existing = _state.value.canvasPanels.firstOrNull { it.id == panelId } ?: return
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            _state.update { it.copy(canvasBusyPanelId = panelId) }
            try {
                val targetSessionId = existing.sessionId.ifBlank { _state.value.activeSessionId.ifBlank { null } }
                val resp = api.submitCanvasAction(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    panelId = panelId,
                    req = CanvasActionRequest(
                        actionType = "prompt",
                        buttonId = buttonId,
                        sessionId = targetSessionId,
                    ),
                )
                _state.update { st ->
                    val nextPanels = if (resp.panel != null) {
                        upsertPanel(st.canvasPanels, resp.panel)
                    } else {
                        st.canvasPanels
                    }
                    val updated = st.copy(
                        canvasPanels = nextPanels,
                        canvasBusyPanelId = if (st.canvasBusyPanelId == panelId) null else st.canvasBusyPanelId,
                        inspectingCanvasPanelId = null,
                        toastMessage = if (resp.submittedTurn) "Action sent to Aura" else "Action completed",
                    )
                    if (resp.submittedTurn) updated.withTurnRunning(resp.sessionId, true) else updated
                }
            } catch (e: Exception) {
                _state.update { st ->
                    st.copy(
                        canvasBusyPanelId = if (st.canvasBusyPanelId == panelId) null else st.canvasBusyPanelId,
                        toastMessage = e.message ?: "Canvas action failed",
                    )
                }
            }
        }
    }

    fun interactCanvasPanel(
        panelId: String,
        panelVersion: Long,
        actionId: String,
        payload: JsonObject,
        bridgeNonce: String? = null,
        idempotencyKey: String? = null,
    ) {
        val existing = _state.value.canvasPanels.firstOrNull { it.id == panelId } ?: return
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            _state.update { it.copy(canvasBusyPanelId = panelId) }
            try {
                val targetSessionId = existing.sessionId.ifBlank { _state.value.activeSessionId.ifBlank { null } }
                val effectiveKey = idempotencyKey ?: "int_${panelId}_${panelVersion}_${actionId}_${nowMs()}"
                val resp = api.interactCanvasPanel(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    panelId = panelId,
                    req = CanvasInteractRequest(
                        panelVersion = panelVersion,
                        actionId = actionId,
                        payload = payload,
                        sessionId = targetSessionId,
                        idempotencyKey = effectiveKey,
                        bridgeNonce = bridgeNonce,
                    ),
                    idempotencyKey = effectiveKey,
                )
                _state.update { st ->
                    val nextPanels = if (resp.panel != null) {
                        upsertPanel(st.canvasPanels, resp.panel)
                    } else {
                        st.canvasPanels
                    }
                    val updated = st.copy(
                        canvasPanels = nextPanels,
                        canvasBusyPanelId = if (st.canvasBusyPanelId == panelId) null else st.canvasBusyPanelId,
                        toastMessage = when {
                            resp.unlockRequired -> "Biometric confirmation required"
                            resp.submittedTurn -> "Interaction sent to Aura"
                            else -> "Interaction recorded"
                        },
                    )
                    if (resp.submittedTurn) updated.withTurnRunning(resp.sessionId, true) else updated
                }
                if (resp.unlockRequired && resp.operationId.isNotBlank()) {
                    openOperationConfirm(
                        operationId = resp.operationId,
                        title = "Confirm ${resp.operationId}",
                        input = resp.operationInput,
                        sessionId = resp.sessionId.ifBlank { targetSessionId },
                    )
                }
            } catch (e: Exception) {
                val isVersionConflict = e.message?.contains("canvas_version_conflict", ignoreCase = true) == true ||
                    e.message?.contains("409", ignoreCase = true) == true
                if (isVersionConflict) {
                    runCatching { api.listCanvasPanels(paired.baseUrl, paired.credential) }
                        .onSuccess { refreshed ->
                            _state.update { st ->
                                st.copy(
                                    canvasPanels = sortCanvasPanels(refreshed.panels),
                                    canvasBusyPanelId = if (st.canvasBusyPanelId == panelId) null else st.canvasBusyPanelId,
                                    toastMessage = "Panel updated; please retry your action",
                                )
                            }
                            return@launch
                        }
                }
                _state.update { st ->
                    st.copy(
                        canvasBusyPanelId = if (st.canvasBusyPanelId == panelId) null else st.canvasBusyPanelId,
                        toastMessage = e.message ?: "Canvas interaction failed",
                    )
                }
            }
        }
    }

    fun dismissCanvasPanel(panelId: String) {
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            _state.update { it.copy(canvasBusyPanelId = panelId) }
            try {
                val dismissed = api.dismissCanvasPanel(paired.baseUrl, paired.credential, panelId)
                _state.update { st ->
                    val nextPanels = dismissPanel(
                        panels = st.canvasPanels,
                        panelId = panelId,
                        version = dismissed?.version ?: 0L,
                    )
                    val nextInspecting = if (st.inspectingCanvasPanelId == panelId) {
                        panelsForSession(nextPanels, st.activeSessionId).firstOrNull()?.id
                    } else {
                        st.inspectingCanvasPanelId
                    }
                    st.copy(
                        canvasPanels = nextPanels,
                        inspectingCanvasPanelId = nextInspecting,
                        canvasBusyPanelId = if (st.canvasBusyPanelId == panelId) null else st.canvasBusyPanelId,
                        toastMessage = "Panel dismissed",
                    )
                }
            } catch (e: Exception) {
                _state.update { st ->
                    st.copy(
                        canvasBusyPanelId = if (st.canvasBusyPanelId == panelId) null else st.canvasBusyPanelId,
                        toastMessage = e.message ?: "Failed to dismiss panel",
                    )
                }
            }
        }
    }

    fun approveInspecting(action: String = "approve") {
        val card = _state.value.inspectingApproval ?: return
        approveInlineApproval(card, action)
    }

    fun approveInlineApproval(card: ApprovalCardView, action: String = "approve") {
        scope.launch {
            _state.update { it.copy(approvalBusy = true) }
            try {
                approvalCoordinator.approve(card, action)
                _state.update {
                    it.copy(
                        inspectingApproval = if (it.inspectingApproval?.tokenId == card.tokenId) null else it.inspectingApproval,
                        approvalBusy = false,
                        approvals = localStore.listApprovals(),
                        toastMessage = "Approved and synced across surfaces",
                    )
                }
                if (isDesktopApprovalCard(card) || _state.value.route == AppRoute.ASTRAL_REMOTE) {
                    refreshAstralRemote()
                }
            } catch (e: Exception) {
                _state.update { it.copy(approvalBusy = false) }
                showToast(e.message ?: "Approval failed")
            }
        }
    }

    fun rejectInspecting() {
        val card = _state.value.inspectingApproval ?: return
        rejectInlineApproval(card)
    }

    fun rejectInlineApproval(card: ApprovalCardView) {
        scope.launch {
            _state.update { it.copy(approvalBusy = true) }
            try {
                approvalCoordinator.reject(card)
                _state.update {
                    it.copy(
                        inspectingApproval = if (it.inspectingApproval?.tokenId == card.tokenId) null else it.inspectingApproval,
                        approvalBusy = false,
                        approvals = localStore.listApprovals(),
                        toastMessage = "Rejected",
                    )
                }
                if (isDesktopApprovalCard(card) || _state.value.route == AppRoute.ASTRAL_REMOTE) {
                    refreshAstralRemote()
                }
            } catch (e: Exception) {
                _state.update { it.copy(approvalBusy = false) }
                showToast(e.message ?: "Reject failed")
            }
        }
    }

    fun answerClarificationOption(card: ClarificationView, questionId: String, prompt: String, optionLabel: String) {
        answerClarificationSelected(card, questionId, prompt, listOf(optionLabel))
    }

    fun answerClarificationSelected(
        card: ClarificationView,
        questionId: String,
        prompt: String,
        selectedLabels: List<String>,
    ) {
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            try {
                val resp = api.answerClarification(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    tokenId = card.tokenId,
                    request = AnswerClarificationRequest(
                        status = "answered",
                        answers = listOf(
                            ClarificationAnswerEntry(
                                id = questionId,
                                prompt = prompt,
                                selected = selectedLabels,
                            ),
                        ),
                    ),
                )
                localStore.upsertClarification(resp.clarification)
                _state.update {
                    it.copy(
                        clarifications = localStore.listClarifications(),
                        toastMessage = "Answered: ${selectedLabels.joinToString(", ")}",
                    )
                }
            } catch (e: Exception) {
                showToast(e.message ?: "Clarification answer failed")
            }
        }
    }

    fun answerClarificationFreeText(card: ClarificationView, text: String) {
        val clean = text.trim()
        if (clean.isEmpty()) return
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            try {
                val resp = api.answerClarification(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    tokenId = card.tokenId,
                    request = AnswerClarificationRequest(
                        status = "free_text",
                        freeText = clean,
                    ),
                )
                localStore.upsertClarification(resp.clarification)
                _state.update {
                    it.copy(
                        clarifications = localStore.listClarifications(),
                        toastMessage = "Clarification reply sent",
                    )
                }
            } catch (e: Exception) {
                showToast(e.message ?: "Clarification reply failed")
            }
        }
    }

    fun loadAttachmentPreview(artifactId: String) {
        if (artifactId.isBlank()) return
        if (previewCache.contains(artifactId) || artifactId in inFlightPreviewIds) return
        inFlightPreviewIds.add(artifactId)
        scope.launch {
            try {
                val paired = _state.value.paired ?: return@launch
                val bytes = api.downloadAttachment(paired.baseUrl, paired.credential, artifactId)
                previewCache.put(artifactId, bytes)
                val snapshot = previewCache.snapshotMap()
                _state.update { st -> st.copy(attachmentPreviews = snapshot) }
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
            } finally {
                inFlightPreviewIds.remove(artifactId)
            }
        }
    }

    fun downloadAttachmentForAction(
        file: FileAttachmentRef,
        onDownloaded: (FileAttachmentRef, ByteArray) -> Unit,
    ) {
        val artifactId = file.artifactId.trim()
        if (artifactId.isBlank()) return
        if (artifactId in _state.value.downloadingArtifactIds) return
        val paired = _state.value.paired ?: return

        _state.update { it.copy(downloadingArtifactIds = it.downloadingArtifactIds + artifactId) }
        scope.launch {
            try {
                val bytes = api.downloadAttachment(paired.baseUrl, paired.credential, artifactId)
                _state.update { it.copy(downloadingArtifactIds = it.downloadingArtifactIds - artifactId) }
                onDownloaded(file, bytes)
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        downloadingArtifactIds = it.downloadingArtifactIds - artifactId,
                        toastMessage = e.message ?: "Failed to download ${file.filename}",
                    )
                }
            } finally {
                _state.update { st ->
                    if (artifactId in st.downloadingArtifactIds) {
                        st.copy(downloadingArtifactIds = st.downloadingArtifactIds - artifactId)
                    } else {
                        st
                    }
                }
            }
        }
    }

    fun handleDeepLink(eventType: String, refId: String) {
        val current = _state.value
        if (current.appLocked || current.route == AppRoute.LOADING) {
            pendingDeepLink = PendingDeepLink(eventType = eventType, refId = refId)
            return
        }
        dispatchDeepLinkNow(PendingDeepLink(eventType = eventType, refId = refId))
    }

    private fun flushPendingDeepLink() {
        if (_state.value.appLocked || _state.value.route == AppRoute.LOADING) return
        val queuedWebLogin = pendingWebLoginUri
        if (queuedWebLogin != null && _state.value.paired != null) {
            pendingWebLoginUri = null
            openLinkWebSessionSheet(queuedWebLogin)
        }
        val queued = pendingDeepLink ?: return
        pendingDeepLink = null
        dispatchDeepLinkNow(queued)
    }

    private fun dispatchDeepLinkNow(deepLink: PendingDeepLink) {
        scope.launch {
            val paired = _state.value.paired ?: credentialStore.load() ?: return@launch
            refreshSessionsAndApprovals(paired)
            if (_state.value.appLocked) {
                pendingDeepLink = deepLink
                return@launch
            }
            when (deepLink.eventType) {
                "incoming_call" -> {
                    enterTalkMode()
                }
                "team", "team_group", "live_agents", "staff_clarification", "child_failed", "worktree_ready" -> {
                    openTeamDeepLinkInternal(paired, deepLink)
                }
                "estate_checkin_challenge" -> {
                    openFiduciaryCenter(FiduciaryTab.ESTATE, openCheckinSheet = true)
                }
                else -> {
                    if (deepLink.eventType == "turn_completed" && deepLink.refId.trim().startsWith("team_group:")) {
                        openTeamDeepLinkInternal(paired, deepLink)
                        return@launch
                    }
                    val inboxTargets = resolveInboxDeepLinkTargets(deepLink.eventType, deepLink.refId)
                    val matchingSession = _state.value.sessions.firstOrNull { it.id == deepLink.refId }
                    when {
                        deepLink.eventType in setOf("turn_completed", "proactive_alert") &&
                            matchingSession != null &&
                            inboxTargets.none { it.first == "team_limit" } -> {
                            openSession(matchingSession)
                        }
                        inboxTargets.isNotEmpty() -> {
                            openInboxDeepLinkInternal(paired, inboxTargets, deepLink)
                            val single = _state.value.inbox.singleItem
                            val settledNotice = _state.value.inbox.settledDeepLinkNotice
                            val shouldFallbackToTeam = settledNotice == null && (
                                single == null || single.notFound || !single.error.isNullOrBlank()
                            )
                            if (deepLink.eventType == "proactive_alert" &&
                                deepLink.refId.trim().startsWith("team_group:") &&
                                shouldFallbackToTeam
                            ) {
                                openTeamDeepLinkInternal(paired, deepLink)
                            }
                        }
                        deepLink.eventType == "approval" -> {
                            openInbox(tab = InboxTab.NEEDS_YOU)
                        }
                        deepLink.eventType == "clarification" -> {
                            if (matchingSession != null) {
                                openSession(matchingSession)
                            } else {
                                openInbox(tab = InboxTab.NEEDS_YOU)
                            }
                        }
                        deepLink.eventType == "turn_completed" -> {
                            _state.update { it.copy(route = AppRoute.CHAT) }
                        }
                        deepLink.eventType in setOf("proactive_alert", "reminder", "update_failed", "job_failed") -> {
                            openInbox(tab = InboxTab.UPDATES)
                        }
                    }
                }
            }
        }
    }

    fun unregisterPush() {
        turnOffNotifications()
    }

    fun enterTalkMode(startInStandby: Boolean = false) {
        val current = _state.value
        val persona = current.activePersona.ifBlank { "main" }
        val sessionId = current.activeSessionId.ifBlank { NativeSessionId.generate(persona) }
        val prefs = current.talkPreferences
        val initialNegotiatedMode = when (prefs.mode) {
            TalkMode.TWO_WAY -> TalkMode.TWO_WAY
            TalkMode.ON_DEVICE, TalkMode.AUTO -> TalkMode.ON_DEVICE
        }
        val initialStt = if (prefs.mode == TalkMode.TWO_WAY) TalkBackend.SERVER else TalkBackend.DEVICE
        val initialTts = if (prefs.ttsMode == TalkTtsMode.SERVER) TalkBackend.SERVER else TalkBackend.DEVICE

        talkGenerationGate.reset(0L)
        assistantTranscriptGenerationId = -1L
        talkStartInFlight = false
        _talkMicRmsFlow.value = 0f
        _talkPlaybackRmsFlow.value = 0f
        _state.update { st ->
            st.copy(
                route = AppRoute.VOICE,
                activeSessionId = sessionId,
                voiceMuted = false,
                voiceTranscriptUser = "",
                voiceTranscriptAura = "",
                talk = TalkSessionState(
                    active = true,
                    talkId = "",
                    sessionId = sessionId,
                    phase = if (startInStandby) TalkPhase.STANDBY else TalkPhase.LISTENING,
                    requestedMode = prefs.mode,
                    negotiatedMode = initialNegotiatedMode,
                    effectiveStt = initialStt,
                    effectiveTts = initialTts,
                    generationId = 0L,
                    standby = startInStandby,
                    muted = false,
                    deviceSpeechAvailable = st.talk.deviceSpeechAvailable,
                    deviceTtsSpeaking = false,
                    serverSpeechDone = false,
                    pendingTtsUtterances = 0,
                    micPermissionGranted = st.talk.micPermissionGranted,
                    cameraPermissionGranted = st.talk.cameraPermissionGranted,
                    visionCapabilityGranted = st.paired?.capabilities?.any { it.equals("vision", ignoreCase = true) } == true,
                    visionActive = false,
                    visionSource = TalkVisionSource.NONE,
                    visionTainted = st.activeSessionTainted,
                ),
            )
        }
        videoFrameSeq = 0u
        videoRateLimiter.reset()
        scope.launch {
            sendTalkStartFrame(sessionId, persona, prefs)
        }
    }

    fun endTalkMode(returnTo: AppRoute = AppRoute.CHAT) {
        stopLocalSpeechPlayback()
        _talkMicRmsFlow.value = 0f
        _talkPlaybackRmsFlow.value = 0f
        val currentTalk = _state.value.talk
        val talkId = currentTalk.talkId
        val sessionId = currentTalk.sessionId.ifBlank { _state.value.activeSessionId }
        talkGenerationGate.reset(0L)
        assistantTranscriptGenerationId = -1L
        talkStartInFlight = false
        _talkMicRmsFlow.value = 0f
        _talkPlaybackRmsFlow.value = 0f
        _state.update { st ->
            st.copy(
                route = returnTo,
                voiceMuted = false,
                talk = TalkSessionState(
                    active = false,
                    phase = TalkPhase.ENDED,
                    deviceSpeechAvailable = st.talk.deviceSpeechAvailable,
                    deviceTtsSpeaking = false,
                    serverSpeechDone = false,
                    pendingTtsUtterances = 0,
                    micPermissionGranted = st.talk.micPermissionGranted,
                    cameraPermissionGranted = st.talk.cameraPermissionGranted,
                    visionCapabilityGranted = st.paired?.capabilities?.any { it.equals("vision", ignoreCase = true) } == true,
                    visionActive = false,
                    visionSource = TalkVisionSource.NONE,
                ),
            )
        }
        videoRateLimiter.reset()
        if (talkId.isNotBlank()) {
            scope.launch {
                val payload = AuraWireJson.encodeToJsonElement(
                    TalkEndPayload.serializer(),
                    TalkEndPayload(talkId = talkId),
                )
                sendAudioJsonFrame("talk.end", sessionId.ifBlank { null }, payload)
                if (!appInForeground) {
                    realtime.pauseForBackgroundAsync(scope)
                }
            }
        } else if (!appInForeground) {
            realtime.pauseForBackgroundAsync(scope)
        }
    }

    fun toggleVoiceMute() {
        val nextMuted = !_state.value.talk.muted
        if (nextMuted) {
            _talkMicRmsFlow.value = 0f
        }
        _state.update { st ->
            val nextPhase = if (nextMuted) {
                TalkPhase.MUTED
            } else {
                resolveIdleOrActivePhase(st.talk.copy(muted = false))
            }
            st.copy(
                voiceMuted = nextMuted,
                talk = st.talk.copy(
                    muted = nextMuted,
                    phase = if (st.talk.active) nextPhase else st.talk.phase,
                    micRms = if (nextMuted) 0f else st.talk.micRms,
                ),
            )
        }
    }

    fun toggleTalkStandby() {
        val enteringStandby = !_state.value.talk.standby
        if (enteringStandby && !_state.value.talkPreferences.wakeWordEnabled) {
            showToast("Enable Wake Word in Talk settings to use Standby", isError = false)
            return
        }
        if (enteringStandby) {
            stopLocalSpeechPlayback()
            _talkPlaybackRmsFlow.value = 0f
            if (_state.value.talk.isSpeaking) {
                talkGenerationGate.invalidateOnBargeIn(_state.value.talk.generationId)
            }
        }
        _state.update { st ->
            val nextStandby = !st.talk.standby
            val nextPhase = if (nextStandby) {
                TalkPhase.STANDBY
            } else {
                resolveIdleOrActivePhase(st.talk.copy(standby = false, muted = false, deviceTtsSpeaking = false))
            }
            st.copy(
                voiceMuted = if (nextStandby) false else st.voiceMuted,
                talk = st.talk.copy(
                    standby = nextStandby,
                    muted = if (nextStandby) false else st.talk.muted,
                    phase = if (st.talk.active) nextPhase else st.talk.phase,
                    deviceTtsSpeaking = if (nextStandby) false else st.talk.deviceTtsSpeaking,
                    serverSpeechDone = if (nextStandby) false else st.talk.serverSpeechDone,
                    pendingTtsUtterances = if (nextStandby) 0 else st.talk.pendingTtsUtterances,
                    playbackRms = if (nextStandby) 0f else st.talk.playbackRms,
                    partialUserText = "",
                ),
            )
        }
    }

    fun handleTalkPrimaryAction() {
        val cur = _state.value
        val talk = cur.talk
        if (!talk.active) return
        when {
            talk.isSpeaking -> triggerBargeIn(TalkBargeInAction.INTERRUPT_SPEECH)
            talk.phase == TalkPhase.THINKING || talk.phase == TalkPhase.WORKING || talk.workRunning ->
                triggerBargeIn(TalkBargeInAction.CANCEL_TURN)
            talk.standby -> toggleTalkStandby()
            talk.muted -> toggleVoiceMute()
            else -> toggleVoiceMute()
        }
    }

    fun openApprovalsFromTalk() {
        val firstOpen = _state.value.approvals.firstOrNull {
            it.state == "opening" || it.state == "pending"
        }
        if (firstOpen != null) {
            inspectApproval(firstOpen.tokenId)
        } else {
            endTalkMode(returnTo = AppRoute.INBOX)
        }
    }

    fun switchTalkMode(mode: TalkMode) {
        updateTalkPreferences { it.copy(mode = mode) }
    }

    fun updateTalkPreferences(transform: (TalkPreferences) -> TalkPreferences) {
        val prev = _state.value.talkPreferences
        val updated = transform(prev).let {
            it.copy(wakePhrase = it.wakePhrase.trim().ifEmpty { "Hey Aura" })
        }
        val needsRenegotiate = _state.value.talk.active && (
            prev.mode != updated.mode ||
                prev.ttsMode != updated.ttsMode ||
                prev.language != updated.language ||
                prev.voice != updated.voice
            )

        _state.update { st ->
            val exitStandby = !updated.wakeWordEnabled && st.talk.standby
            val baseTalk = if (exitStandby) {
                val resumed = st.talk.copy(standby = false)
                resumed.copy(phase = resolveIdleOrActivePhase(resumed))
            } else {
                st.talk
            }
            st.copy(
                talkPreferences = updated,
                paired = st.paired?.copy(talkPreferences = updated),
                talk = if (needsRenegotiate) {
                    baseTalk.copy(
                        requestedMode = updated.mode,
                        fallbackNotice = null,
                        lastError = null,
                    )
                } else {
                    baseTalk
                },
            )
        }

        scope.launch {
            credentialStore.updateTalkPreferences(updated)
            if (needsRenegotiate) {
                val cur = _state.value
                val oldTalkId = cur.talk.talkId
                val sid = cur.talk.sessionId.ifBlank { cur.activeSessionId }
                if (oldTalkId.isNotBlank()) {
                    stopLocalSpeechPlayback()
                    val endPayload = AuraWireJson.encodeToJsonElement(
                        TalkEndPayload.serializer(),
                        TalkEndPayload(talkId = oldTalkId),
                    )
                    sendAudioJsonFrame("talk.end", sid.ifBlank { null }, endPayload)
                }
                talkGenerationGate.reset(0L)
                sendTalkStartFrame(sid, cur.activePersona.ifBlank { "main" }, updated)
            }
        }
    }

    fun onMicRmsUpdated(level: Float) {
        val clamped = level.coerceIn(0f, 1f)
        val talk = _state.value.talk
        _talkMicRmsFlow.value = if (!talk.active || talk.muted) 0f else clamped
    }

    fun onPlaybackRmsUpdated(level: Float) {
        _talkPlaybackRmsFlow.value = level.coerceIn(0f, 1f)
    }

    fun onDeviceSpeechAvailabilityChanged(available: Boolean) {
        _state.update { st ->
            st.copy(talk = st.talk.copy(deviceSpeechAvailable = available))
        }
    }

    fun onMicPermissionChanged(granted: Boolean) {
        _state.update { st ->
            st.copy(talk = st.talk.copy(micPermissionGranted = granted))
        }
    }

    fun onOnDeviceSpeechPartial(text: String) {
        val clean = text.trim()
        val cur = _state.value.talk
        if (!cur.active || cur.muted || cur.standby) return
        if (clean.isEmpty()) return
        _state.update { st ->
            st.copy(
                voiceTranscriptUser = clean,
                talk = st.talk.copy(partialUserText = clean),
            )
        }
    }

    fun onOnDeviceSpeechFinal(text: String) {
        val clean = text.trim()
        val st = _state.value
        if (clean.isEmpty() || !st.talk.active || st.talk.muted) return

        if (st.talk.standby) {
            val match = WakeWordMatcher.match(clean, st.talkPreferences.normalizedWakePhrase())
            if (!match.matched) return
            _state.update { cur ->
                cur.copy(
                    talk = cur.talk.copy(
                        standby = false,
                        phase = if (cur.talk.workRunning) TalkPhase.WORKING else TalkPhase.LISTENING,
                        partialUserText = "",
                        lastError = null,
                    ),
                )
            }
            if (match.remainder.isNotBlank()) {
                submitTalkUtterance(match.remainder)
            }
            return
        }

        submitTalkUtterance(clean)
    }

    fun submitTalkUtterance(text: String, deliveryModeOverride: String? = null) {
        val clean = text.trim()
        if (clean.isEmpty()) return
        val cur = _state.value
        val talk = cur.talk
        if (!talk.active) return

        val deliveryMode = deliveryModeOverride ?: if (talk.workRunning || cur.turnRunning) "steer" else "queue"
        val lang = cur.talkPreferences.language.trim().let { if (it.equals("auto", ignoreCase = true)) "" else it }
        val entry = TalkCaptionEntry(
            id = "cap_${++captionSeq}",
            role = "user",
            text = clean,
            final = true,
            generationId = talk.generationId,
        )

        _state.update { st ->
            st.copy(
                voiceTranscriptUser = clean,
                talk = st.talk.copy(
                    partialUserText = "",
                    phase = when {
                        st.talk.muted -> TalkPhase.MUTED
                        st.talk.workRunning -> TalkPhase.WORKING
                        else -> TalkPhase.THINKING
                    },
                    captions = appendCaptionBounded(st.talk.captions, entry),
                    lastError = null,
                ),
            )
        }

        val talkId = talk.talkId
        val sid = talk.sessionId.ifBlank { cur.activeSessionId }
        scope.launch {
            val payload = AuraWireJson.encodeToJsonElement(
                TalkUtterancePayload.serializer(),
                TalkUtterancePayload(
                    talkId = talkId,
                    text = clean,
                    language = lang,
                    final = true,
                    deliveryMode = deliveryMode,
                ),
            )
            sendAudioJsonFrame("talk.utterance", sid.ifBlank { null }, payload)
        }
    }

    fun triggerBargeIn(action: TalkBargeInAction = TalkBargeInAction.INTERRUPT_SPEECH) {
        stopLocalSpeechPlayback()
        _talkPlaybackRmsFlow.value = 0f
        val cur = _state.value
        val talk = cur.talk
        val invalidatedGen = talkGenerationGate.invalidateOnBargeIn(talk.generationId)

        _state.update { st ->
            val preserveWork = action == TalkBargeInAction.INTERRUPT_SPEECH
            val nextWorkRunning = if (preserveWork) st.talk.workRunning else false
            val nextActiveTool = if (preserveWork) st.talk.activeTool else ""
            val nextPhase = when {
                !st.talk.active -> TalkPhase.ENDED
                st.talk.muted -> TalkPhase.MUTED
                st.talk.standby -> TalkPhase.STANDBY
                nextWorkRunning -> TalkPhase.WORKING
                else -> TalkPhase.LISTENING
            }
            val base = if (preserveWork) st else st.withTurnRunning(st.talk.sessionId.ifBlank { st.activeSessionId }, false)
            base.copy(
                talk = st.talk.copy(
                    phase = nextPhase,
                    workRunning = nextWorkRunning,
                    activeTool = nextActiveTool,
                    deviceTtsSpeaking = false,
                    serverSpeechDone = false,
                    pendingTtsUtterances = 0,
                    playbackRms = 0f,
                    partialAssistantText = "",
                ),
            )
        }

        val talkId = talk.talkId
        val sid = talk.sessionId.ifBlank { cur.activeSessionId }
        if (talkId.isNotBlank()) {
            scope.launch {
                val payload = AuraWireJson.encodeToJsonElement(
                    TalkBargeInPayload.serializer(),
                    TalkBargeInPayload(
                        talkId = talkId,
                        generationId = invalidatedGen,
                        action = action.wireValue,
                    ),
                )
                sendAudioJsonFrame("talk.barge_in", sid.ifBlank { null }, payload)
            }
        } else if (action == TalkBargeInAction.CANCEL_TURN) {
            cancelActiveTurn()
        }
    }

    fun sendPcmAudioChunk(seq: UInt, pcmBytes: ByteArray, endOfUtterance: Boolean = false) {
        scope.launch {
            val flags = if (endOfUtterance) BinaryAudioFrame.FLAG_END_OF_UTTERANCE else 0
            sendAudioBinaryFrame(
                BinaryAudioFrame(
                    tag = BinaryAudioFrame.TAG_IN,
                    flags = flags,
                    seq = seq,
                    codecId = BinaryAudioFrame.CODEC_PCM16_16K_MONO,
                    payload = pcmBytes,
                ),
            )
        }
    }

    internal fun handleAudioReceived(frame: BinaryAudioFrame) {
        val talk = _state.value.talk
        if (!talk.active || talk.standby) return
        if (!talkGenerationGate.isBinaryPlaybackAllowed()) return
        onOutboundAudioFrame(frame)
    }

    private fun stopLocalSpeechPlayback() {
        runCatching { onStopAudioPlayback() }
        runCatching { deviceSpeechSynthesizer.stop() }
    }

    private suspend fun sendTalkStartFrame(
        sessionId: String,
        agentId: String,
        prefs: TalkPreferences,
        visionEnabledOverride: Boolean? = null,
    ): Boolean {
        val hasVisionCap = _state.value.paired?.capabilities?.any { it.equals("vision", ignoreCase = true) } == true
        val requestVision = hasVisionCap && (visionEnabledOverride ?: prefs.visionEnabled)
        val payload = AuraWireJson.encodeToJsonElement(
            TalkStartPayload.serializer(),
            TalkStartPayload(
                sessionId = sessionId,
                agentId = agentId.ifBlank { "main" },
                mode = prefs.mode.wireValue,
                ttsMode = prefs.ttsMode.wireValue,
                language = prefs.language.ifBlank { "auto" },
                voice = prefs.voice,
                visionEnabled = requestVision,
            ),
        )
        talkStartInFlight = true
        val sent = sendAudioJsonFrame("talk.start", sessionId.ifBlank { null }, payload)
        if (!sent) {
            talkStartInFlight = false
        }
        return sent
    }

    private suspend fun recoverTalkSessionAfterReconnect() {
        val cur = _state.value
        if (!cur.talk.active) return
        if (cur.talk.talkId.isBlank() && talkStartInFlight) return
        val sid = cur.talk.sessionId.ifBlank { cur.activeSessionId }
        if (sid.isBlank()) return
        stopLocalSpeechPlayback()
        talkGenerationGate.reset(0L)
        assistantTranscriptGenerationId = -1L
        _state.update { st ->
            if (!st.talk.active) {
                st
            } else {
                st.copy(
                    talk = st.talk.copy(
                        talkId = "",
                        deviceTtsSpeaking = false,
                        serverSpeechDone = false,
                        pendingTtsUtterances = 0,
                        playbackRms = 0f,
                    ),
                )
            }
        }
        sendTalkStartFrame(sid, cur.activePersona.ifBlank { "main" }, cur.talkPreferences)
    }

    private fun resolveIdleOrActivePhase(talk: TalkSessionState): TalkPhase = when {
        !talk.active -> TalkPhase.ENDED
        talk.muted -> TalkPhase.MUTED
        talk.standby -> TalkPhase.STANDBY
        talk.deviceTtsSpeaking -> TalkPhase.SPEAKING
        talk.workRunning -> TalkPhase.WORKING
        else -> TalkPhase.LISTENING
    }

    private fun appendCaptionBounded(
        existing: List<TalkCaptionEntry>,
        entry: TalkCaptionEntry,
        maxEntries: Int = 40,
    ): List<TalkCaptionEntry> {
        val last = existing.lastOrNull()
        if (last != null && last.role == entry.role && last.final && entry.final && last.text.trim() == entry.text.trim()) {
            return existing
        }
        val combined = existing + entry
        return if (combined.size > maxEntries) combined.takeLast(maxEntries) else combined
    }

    fun updatePalette(palette: AuraPalette) {
        scope.launch {
            credentialStore.updatePreferences(palette = palette)
            _state.update { it.copy(palette = palette, paired = it.paired?.copy(palette = palette)) }
        }
    }

    fun updateThemeMode(mode: AuraThemeMode) {
        scope.launch {
            credentialStore.updatePreferences(themeMode = mode)
            _state.update { it.copy(themeMode = mode, paired = it.paired?.copy(themeMode = mode)) }
        }
    }

    fun setAppLockEnabled(enabled: Boolean) {
        scope.launch {
            credentialStore.updatePreferences(appLockEnabled = enabled)
            _state.update { it.copy(paired = it.paired?.copy(appLockEnabled = enabled)) }
        }
    }

    fun setPairNotifyQuietHoursChecked(checked: Boolean) {
        _state.update {
            it.copy(pushNotifications = it.pushNotifications.copy(pairQuietHoursChecked = checked))
        }
    }

    fun togglePushLearnMore() {
        _state.update {
            it.copy(
                pushNotifications = it.pushNotifications.copy(
                    showLearnMore = !it.pushNotifications.showLearnMore,
                ),
            )
        }
    }

    internal fun setPushTestTimeoutForTest(timeoutMs: Long) {
        pushTestTimeoutMs = timeoutMs
    }

    internal fun openOnboardingStep3ForTest() {
        _state.update { it.copy(route = AppRoute.ONBOARDING, onboardingStep = 3) }
    }

    fun refreshPushNotificationState(targetPaired: PairedDeviceState? = null) {
        scope.launch {
            val paired = targetPaired ?: _state.value.paired ?: return@launch
            val synced = pushCoordinator.syncPermissionOnStart(paired)
            if (synced != paired) {
                _state.update { it.copy(paired = synced) }
            }
            val avail = pushCoordinator.inspectAvailability(synced)
            val hasConfigAdmin = "config_admin" in synced.capabilities
            val quietSnapshot = if (hasConfigAdmin) {
                val doc = try {
                    api.getConfig(synced.baseUrl, synced.credential)
                } catch (c: CancellationException) {
                    throw c
                } catch (_: Exception) {
                    _state.value.configControl.document
                }
                parseServerQuietHoursSnapshot(doc, hasConfigAdmin = true)
            } else {
                ServerQuietHoursSnapshot(loaded = false, canEdit = false)
            }
            val resolvedStatus = when {
                !platformPush.hasNotificationPermission() && synced.pushConsentGiven -> PushUiStatus.PERMISSION_DENIED
                !synced.pushProvider.isNullOrBlank() && !synced.pushTarget.isNullOrBlank() -> PushUiStatus.ACTIVE
                _state.value.pushNotifications.status == PushUiStatus.REGISTRATION_LOST -> PushUiStatus.REGISTRATION_LOST
                !synced.pushConsentGiven && _state.value.route != AppRoute.ONBOARDING &&
                    avail.status == PushUiStatus.READY_TO_ASK -> PushUiStatus.OFF_BY_OWNER
                else -> avail.status
            }
            val resolvedDisclosure = when {
                !synced.pushProvider.isNullOrBlank() -> PushCopy.disclosureFor(
                    synced.pushProvider,
                    synced.unifiedPushDistributorName ?: avail.distributor?.displayName,
                )
                else -> avail.disclosure
            }
            _state.update { st ->
                st.copy(
                    pushNotifications = st.pushNotifications.copy(
                        status = resolvedStatus,
                        disclosure = resolvedDisclosure,
                        quietHours = quietSnapshot,
                    ),
                )
            }
        }
    }

    fun onNotificationPermissionResult(granted: Boolean) {
        val paired = _state.value.paired ?: return
        if (!granted) {
            _state.update {
                it.copy(
                    pushNotifications = it.pushNotifications.copy(
                        status = PushUiStatus.PERMISSION_DENIED,
                        busy = false,
                    ),
                )
            }
            return
        }
        scope.launch {
            _state.update {
                it.copy(pushNotifications = it.pushNotifications.copy(busy = true))
            }
            val pn = _state.value.pushNotifications
            if (_state.value.route == AppRoute.ONBOARDING &&
                _state.value.onboardingStep == 3 &&
                pn.quietHours.canEdit &&
                pn.quietHours.isFromDefault
            ) {
                applyDefaultServerQuietHours(paired, enabled = pn.pairQuietHoursChecked)
            }
            when (val result = pushCoordinator.register(paired, markConsent = true)) {
                is PushRegistrationResult.Registered -> {
                    val disclosure = PushCopy.disclosureFor(result.provider, result.distributorName)
                    _state.update {
                        it.copy(
                            paired = result.updatedState,
                            pushNotifications = it.pushNotifications.copy(
                                status = PushUiStatus.ACTIVE,
                                busy = false,
                                disclosure = disclosure,
                            ),
                        )
                    }
                    if (_state.value.route == AppRoute.ONBOARDING && _state.value.onboardingStep == 3) {
                        completeOnboarding()
                    } else {
                        showToast("Notifications turned on")
                    }
                }
                PushRegistrationResult.PermissionDenied -> {
                    _state.update {
                        it.copy(
                            pushNotifications = it.pushNotifications.copy(
                                status = PushUiStatus.PERMISSION_DENIED,
                                busy = false,
                            ),
                        )
                    }
                }
                PushRegistrationResult.ServiceUnreachable -> {
                    _state.update {
                        it.copy(
                            pushNotifications = it.pushNotifications.copy(
                                status = PushUiStatus.SERVICE_UNREACHABLE,
                                busy = false,
                            ),
                        )
                    }
                }
                PushRegistrationResult.GatewayForbidden -> {
                    _state.update {
                        it.copy(
                            pushNotifications = it.pushNotifications.copy(
                                status = PushUiStatus.GATEWAY_FORBIDDEN,
                                busy = false,
                            ),
                        )
                    }
                }
                PushRegistrationResult.Unavailable -> {
                    _state.update {
                        it.copy(
                            pushNotifications = it.pushNotifications.copy(
                                status = PushUiStatus.UNAVAILABLE,
                                busy = false,
                            ),
                        )
                    }
                }
            }
        }
    }

    private suspend fun applyDefaultServerQuietHours(paired: PairedDeviceState, enabled: Boolean) {
        try {
            val doc = api.getConfig(paired.baseUrl, paired.credential)
            val snap = parseServerQuietHoursSnapshot(doc, hasConfigAdmin = "config_admin" in paired.capabilities)
            if (!snap.canEdit || !snap.isFromDefault) return
            val patch = buildJsonObject {
                putJsonObject("broadcast") {
                    putJsonObject("quiet_hours") {
                        put("enabled", enabled)
                        if (enabled) {
                            put("start", "22:00")
                            put("end", "07:00")
                        }
                    }
                }
            }
            api.applyConfig(
                baseUrl = paired.baseUrl,
                credential = paired.credential,
                request = ConfigApplyRequest(
                    baseRevision = doc.activeRevision,
                    patch = patch,
                    reason = if (enabled) {
                        "Enable default quiet hours from phone onboarding"
                    } else {
                        "Disable default quiet hours from phone onboarding"
                    },
                ),
            )
            _state.update {
                it.copy(
                    pushNotifications = it.pushNotifications.copy(
                        quietHours = snap.copy(
                            enabled = enabled,
                            start = if (enabled) "22:00" else snap.start,
                            end = if (enabled) "07:00" else snap.end,
                            isFromDefault = false,
                        ),
                    ),
                )
            }
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
        }
    }

    fun toggleServerQuietHours(enabled: Boolean) {
        val paired = _state.value.paired ?: return
        if ("config_admin" !in paired.capabilities) return
        scope.launch {
            try {
                val doc = api.getConfig(paired.baseUrl, paired.credential)
                val snap = parseServerQuietHoursSnapshot(doc, hasConfigAdmin = true)
                if (!snap.canEdit) return@launch
                val patch = buildJsonObject {
                    putJsonObject("broadcast") {
                        putJsonObject("quiet_hours") {
                            put("enabled", enabled)
                        }
                    }
                }
                api.applyConfig(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    request = ConfigApplyRequest(
                        baseRevision = doc.activeRevision,
                        patch = patch,
                        reason = if (enabled) "Enable quiet hours" else "Disable quiet hours",
                    ),
                )
                _state.update {
                    it.copy(
                        pushNotifications = it.pushNotifications.copy(
                            quietHours = snap.copy(enabled = enabled, isFromDefault = false),
                        ),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Couldn't update quiet hours", isError = true)
            }
        }
    }

    fun turnOffNotifications() {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(pushNotifications = it.pushNotifications.copy(busy = true)) }
            try {
                val updated = pushCoordinator.turnOff(paired)
                pushTestTimeoutJob?.cancel()
                pushTestTimeoutJob = null
                _state.update {
                    it.copy(
                        paired = updated,
                        pushNotifications = it.pushNotifications.copy(
                            status = PushUiStatus.OFF_BY_OWNER,
                            busy = false,
                            testPhase = PushTestPhase.IDLE,
                            testDeliveryId = null,
                            testAfterMs = null,
                        ),
                        toastMessage = "Notifications turned off",
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                _state.update { it.copy(pushNotifications = it.pushNotifications.copy(busy = false)) }
                showToast(e.message ?: "Failed to turn off notifications", isError = true)
            }
        }
    }

    fun sendSelfPushTest() {
        val paired = _state.value.paired ?: return
        scope.launch {
            pushTestTimeoutJob?.cancel()
            _state.update {
                it.copy(
                    pushNotifications = it.pushNotifications.copy(
                        testPhase = PushTestPhase.SENDING,
                        testDeliveryId = null,
                        testAfterMs = null,
                    ),
                )
            }
            try {
                val res = api.sendPushTest(paired.baseUrl, paired.credential, paired.deviceId)
                val deliveryId = res.deliveryId.trim()
                _state.update {
                    it.copy(
                        pushNotifications = it.pushNotifications.copy(
                            testPhase = PushTestPhase.SENDING,
                            testDeliveryId = deliveryId,
                        ),
                    )
                }
                pushTestTimeoutJob = scope.launch {
                    delay(pushTestTimeoutMs)
                    _state.update { st ->
                        if (st.pushNotifications.testPhase == PushTestPhase.SENDING &&
                            st.pushNotifications.testDeliveryId == deliveryId
                        ) {
                            st.copy(
                                pushNotifications = st.pushNotifications.copy(
                                    testPhase = PushTestPhase.NOT_ARRIVED,
                                ),
                            )
                        } else {
                            st
                        }
                    }
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        pushNotifications = it.pushNotifications.copy(
                            testPhase = PushTestPhase.NOT_ARRIVED,
                        ),
                    )
                }
                showToast(e.message ?: "Couldn't send test notification", isError = true)
            }
        }
    }

    fun onLocalPushTestShown(deliveryId: String) {
        val clean = deliveryId.trim()
        if (clean.isEmpty()) return
        _state.update { st ->
            val currentId = st.pushNotifications.testDeliveryId
            if (currentId == null || currentId == clean) {
                pushTestTimeoutJob?.cancel()
                pushTestTimeoutJob = null
                st.copy(
                    pushNotifications = st.pushNotifications.copy(
                        testPhase = PushTestPhase.ARRIVED,
                        testDeliveryId = clean,
                    ),
                )
            } else {
                st
            }
        }
    }

    fun registerPushTarget(provider: String, target: String) {
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            try {
                val keys = dev.aura.mobile.crypto.WebPushCrypto.generateKeyMaterial()
                api.registerPush(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    request = PushRegistrationRequest(
                        pushProvider = provider,
                        pushTarget = target,
                        p256dh = keys.publicKeyB64Url,
                        auth = keys.authSecretB64Url,
                    ),
                )
                val updated = paired.copy(
                    pushProvider = provider,
                    pushTarget = target,
                    pushP256PubKeyB64Url = keys.publicKeyB64Url,
                    pushP256PrivKeyB64Url = keys.privateKeyB64Url,
                    pushAuthSecretB64Url = keys.authSecretB64Url,
                    pushConsentGiven = true,
                )
                credentialStore.save(updated)
                _state.update {
                    it.copy(
                        paired = updated,
                        pushNotifications = it.pushNotifications.copy(status = PushUiStatus.ACTIVE),
                        toastMessage = "Push notifications registered",
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Push registration failed", isError = true)
            }
        }
    }

    fun rotateCredentialNow() {
        if (_state.value.rotatingCredential) return
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            _state.update { it.copy(rotatingCredential = true) }
            try {
                val rotated = api.rotateCredential(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    idempotencyKey = "rot_${HexCodec.encodeLower(PlatformCrypto.randomBytes(8))}",
                )
                val updated = paired.copy(credential = rotated.credential)
                credentialStore.save(updated)
                _state.update {
                    it.copy(
                        paired = updated,
                        rotatingCredential = false,
                        toastMessage = "Device credential rotated",
                        toastIsError = false,
                    )
                }
                connectAndSync(updated)
            } catch (e: Exception) {
                _state.update { it.copy(rotatingCredential = false) }
                showToast(e.message ?: "Credential rotation failed", isError = true)
            }
        }
    }

    fun handleRevoked() {
        val lastServerName = _state.value.paired?.serverName?.trim()?.takeIf { it.isNotEmpty() } ?: ""
        scope.launch {
            stopLocalSpeechPlayback()
            talkGenerationGate.reset(0L)
            assistantTranscriptGenerationId = -1L
            talkStartInFlight = false
            pendingDeepLink = null
            pendingWebLoginUri = null
            pendingShare = null
            pairingJob?.cancel()
            pairingJob = null
            relayMigrationJob?.cancel()
            relayMigrationJob = null
            webQrLoginJob?.cancel()
            webQrLoginJob = null
            configRestartWaitJob?.cancel()
            configRestartWaitJob = null
            setupRestartWaitJob?.cancel()
            setupRestartWaitJob = null
            pushTestTimeoutJob?.cancel()
            pushTestTimeoutJob = null
            stopSetupBackgroundJobs()
            pushCoordinator.cleanupOnDisconnect()
            resentBudgetCardKeys.clear()
            webQrInspectGen++
            webSessionsGen++
            stopCronRunPolling()
            stopServerUpdatePolling()
            clearPendingStreamingDelta()
            approvalsRefresher.cancel()
            clarificationsRefresher.cancel()
            sessionsRefresher.cancel()
            inboxRefresher.cancel()
            sessionInboxRefresher.cancel()
            seenSentUpdateIds.clear()
            lastBackgroundedAtMs = null
            _talkMicRmsFlow.value = 0f
            _talkPlaybackRmsFlow.value = 0f
            previewCache.clear()
            inFlightPreviewIds.clear()
            revocationCoordinator.wipeOnRevocation()
            relayManager?.clearAllRoutes()
            nodeRuntimeController = null
            cachedServerPubKey32 = null
            nodeCapabilityGranted = null
            hasServerPersonas = false
            _state.update {
                AuraUiState(
                    route = AppRoute.SIGNED_OUT_REVOKED,
                    palette = it.palette,
                    themeMode = it.themeMode,
                    disconnectedServerName = lastServerName,
                )
            }
        }
    }

    private fun scheduleRelayAddressMigrationCheck(paired: PairedDeviceState) {
        if (paired.relayUrl.isNullOrBlank() || paired.relayRouteId.isNullOrBlank() || paired.relayStaticPubKeyB64.isNullOrBlank()) {
            return
        }
        if (relayMigrationJob?.isActive == true) {
            return
        }
        relayMigrationJob = scope.launch {
            relayMigrationMutex.withLock {
                val currentPaired = _state.value.paired ?: return@withLock
                if (currentPaired.deviceId != paired.deviceId) return@withLock
                val updated = pairingCoordinator.checkAndMigrateRelayAddress(currentPaired)
                if (updated != null) {
                    _state.update { st ->
                        if (st.paired?.deviceId == updated.deviceId) st.copy(paired = updated) else st
                    }
                }
            }
        }
    }

    private fun connectAndSync(paired: PairedDeviceState) {
        realtime.connect(
            scope = scope,
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            initialHubEpoch = paired.hubEpoch,
            initialLastWsSeq = paired.lastWsSeq,
        )
        scheduleRelayAddressMigrationCheck(paired)
        scope.launch {
            val active = _state.value.activeSessionId
            coroutineScope {
                launch { refreshSessionsAndApprovals(paired) }
                if (active.isNotBlank()) {
                    launch { refreshSessionEvents(active) }
                }
            }
            val currentActive = _state.value.activeSessionId
            if (currentActive.isNotBlank() && currentActive != active) {
                refreshSessionEvents(currentActive)
            }
            flushOutboxSafe(originatingSessionId = currentActive)
        }
    }

    private suspend fun flushOutboxSafe(originatingSessionId: String? = null) {
        val targetSid = originatingSessionId?.takeIf { it.isNotBlank() } ?: _state.value.activeSessionId
        try {
            val flushed = outboxCoordinator.flushAllDetailed()
            val sessionsWithTurn = mutableSetOf<String>()
            val sessionsWithCommandOnly = mutableSetOf<String>()
            for (item in flushed) {
                when (val outcome = item.outcome) {
                    is SendMessageOutcome.Turn -> {
                        val sid = outcome.response.sessionId.ifBlank { item.sessionId }
                        sessionsWithTurn.add(sid)
                        sessionsWithCommandOnly.remove(sid)
                    }
                    is SendMessageOutcome.Command -> {
                        handleSendMessageOutcome(item.sessionId, outcome)
                        val sid = outcome.response.sessionId.ifBlank { item.sessionId }
                        if (sid !in sessionsWithTurn) {
                            sessionsWithCommandOnly.add(sid)
                        }
                    }
                    is SendMessageOutcome.CommandAsync -> {
                        handleSendMessageOutcome(item.sessionId, outcome)
                        val sid = outcome.response.sessionId.ifBlank { item.sessionId }
                        if (sid !in sessionsWithTurn) {
                            sessionsWithCommandOnly.add(sid)
                        }
                    }
                }
            }
            if (sessionsWithCommandOnly.isNotEmpty()) {
                _state.update { st ->
                    var next = st
                    for (sid in sessionsWithCommandOnly) {
                        next = next.withTurnRunning(sid, false)
                    }
                    next
                }
            }
            if (targetSid.isNotBlank()) {
                val remaining = localStore.listOutboxForSession(targetSid)
                val hasError = remaining.any { !it.lastError.isNullOrBlank() }
                _state.update {
                    val tracked = if (hasError) it.withTurnRunning(targetSid, false) else it
                    if (tracked.activeSessionId != targetSid) tracked else tracked.copy(outbox = remaining)
                }
                if (remaining.isEmpty()) {
                    refreshSessionEvents(targetSid)
                }
            }
            val needsSessionRefresh = sessionsWithTurn.any { sid -> _state.value.sessions.none { it.id == sid } }
            if (needsSessionRefresh) {
                val paired = _state.value.paired
                if (paired != null) {
                    try {
                        val sessionsResp = api.listSessions(paired.baseUrl, paired.credential, limit = SESSION_PAGE_LIMIT)
                        localStore.upsertSessions(sessionsResp.sessions)
                        val storedSessions = localStore.listSessions()
                        _state.update { st ->
                            val activeMatch = storedSessions.firstOrNull { it.id == st.activeSessionId }
                            st.copy(
                                sessions = storedSessions,
                                activeProjectId = if (activeMatch != null) {
                                    activeMatch.projectId?.takeIf { it.isNotBlank() }
                                } else {
                                    st.activeProjectId
                                },
                                deliveryMode = activeMatch?.deliveryMode?.ifBlank { st.defaultDeliveryMode.ifBlank { "queue" } } ?: st.deliveryMode,
                                deliveryModeOverride = if (activeMatch != null) {
                                    activeMatch.deliveryModeOverride?.trim()?.lowercase()?.takeIf { it.isNotBlank() }
                                } else {
                                    st.deliveryModeOverride
                                },
                            )
                        }
                    } catch (c: CancellationException) {
                        throw c
                    } catch (_: Exception) {
                    }
                }
            }
        } catch (c: CancellationException) {
            throw c
        } catch (e: AppApiException) {
            val remaining = if (targetSid.isNotBlank()) localStore.listOutboxForSession(targetSid) else emptyList()
            _state.update { st ->
                val activeProj = st.activeProjectId?.let { pid -> st.projects.firstOrNull { it.id == pid } }
                val targetId = activeProj?.deviceId
                val updatedTargets = if (e.statusCode == 409 && !targetId.isNullOrBlank()) {
                    st.nodeTargets.map { node ->
                        if (node.deviceId != targetId) {
                            node
                        } else if (e.errorCode == "remote_node_halted") {
                            node.copy(panicHalted = true)
                        } else if (e.errorCode == "remote_node_offline") {
                            node.copy(online = false)
                        } else if (e.errorCode == "remote_node_manifest_drift") {
                            node.copy(manifestDrift = true)
                        } else {
                            node
                        }
                    }
                } else {
                    st.nodeTargets
                }
                val tracked = st.withTurnRunning(targetSid.ifBlank { st.activeSessionId }, false)
                val withTargets = tracked.copy(nodeTargets = updatedTargets)
                if (withTargets.activeSessionId != targetSid) withTargets else withTargets.copy(outbox = remaining)
            }
            if (e.statusCode == 409 && (
                e.errorCode == "project_archived" ||
                    e.errorCode == "project_root_unavailable" ||
                    e.errorCode == "remote_node_offline" ||
                    e.errorCode == "remote_node_halted" ||
                    e.errorCode == "remote_node_manifest_drift"
                )
            ) {
                showToast(
                    when (e.errorCode) {
                        "project_archived" -> "Project is archived. Switch to General or unarchive it."
                        "project_root_unavailable" -> "Project folder is unavailable on Station."
                        "remote_node_halted" -> "Target node is halted. Resume it or switch to General."
                        "remote_node_manifest_drift" -> "Target node folders drifted. Re-approve in Devices & Nodes."
                        else -> "Target node went offline. Switch to General or check the node."
                    },
                    isError = true,
                )
                refreshNodeTargets()
                refreshProjects()
            }
        } catch (_: Exception) {
            _state.update { it.withTurnRunning(targetSid.ifBlank { it.activeSessionId }, false) }
        }
    }

    private fun scheduleApprovalsRefresh(@Suppress("UNUSED_PARAMETER") paired: PairedDeviceState) {
        approvalsRefresher.trigger()
    }

    private suspend fun refreshApprovalsOnly(paired: PairedDeviceState) {
        try {
            val approvals = api.listApprovals(paired.baseUrl, paired.credential).approvals
            localStore.replaceOpenApprovals(approvals)
            val stored = localStore.listApprovals()
            _state.update { st ->
                st.copy(
                    approvals = stored,
                    inspectingApproval = st.inspectingApproval?.let { cur ->
                        stored.firstOrNull { it.tokenId == cur.tokenId } ?: cur
                    },
                )
            }
            prefetchApprovalPreviewArtifacts(stored)
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
        }
    }

    private fun scheduleClarificationsRefresh(@Suppress("UNUSED_PARAMETER") paired: PairedDeviceState) {
        clarificationsRefresher.trigger()
    }

    private suspend fun refreshClarificationsOnly(paired: PairedDeviceState) {
        try {
            val clarifications = api.listClarifications(paired.baseUrl, paired.credential).clarifications
            localStore.replaceOpenClarifications(clarifications)
            val stored = localStore.listClarifications()
            _state.update { it.copy(clarifications = stored) }
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
        }
    }

    private fun scheduleSessionsRefresh(@Suppress("UNUSED_PARAMETER") paired: PairedDeviceState) {
        sessionsRefresher.trigger()
    }

    private suspend fun refreshSessionsOnly(paired: PairedDeviceState) {
        try {
            val sessionsResp = api.listSessions(paired.baseUrl, paired.credential, limit = SESSION_PAGE_LIMIT)
            localStore.upsertSessions(sessionsResp.sessions)
            val storedSessions = localStore.listSessions()
            val page1NextCursor = sessionsResp.nextCursor?.takeIf { it.isNotBlank() }
            val page1HasMore = sessionsResp.hasMore || page1NextCursor != null
            if (!page1HasMore) {
                sessionsPaginatedBeyondFirstPage = false
            }
            _state.update { st ->
                val preservePaginatedCursor = sessionsPaginatedBeyondFirstPage && page1HasMore
                val activeMatch = storedSessions.firstOrNull { it.id == st.activeSessionId }
                st.copy(
                    sessions = storedSessions,
                    sessionsNextCursor = if (preservePaginatedCursor) st.sessionsNextCursor else page1NextCursor,
                    hasMoreSessions = if (preservePaginatedCursor) st.hasMoreSessions else page1HasMore,
                    activeProjectId = if (activeMatch != null) {
                        activeMatch.projectId?.takeIf { it.isNotBlank() }
                    } else {
                        st.activeProjectId
                    },
                    deliveryMode = activeMatch?.deliveryMode?.ifBlank { st.defaultDeliveryMode.ifBlank { "queue" } } ?: st.deliveryMode,
                    deliveryModeOverride = if (activeMatch != null) {
                        activeMatch.deliveryModeOverride?.trim()?.lowercase()?.takeIf { it.isNotBlank() }
                    } else {
                        st.deliveryModeOverride
                    },
                )
            }
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
        }
    }

    private suspend fun refreshSessionsAndApprovals(paired: PairedDeviceState) {
        try {
            val snapshot = supervisorScope {
                val sessionsDeferred = async {
                    try {
                        api.listSessions(paired.baseUrl, paired.credential, limit = SESSION_PAGE_LIMIT)
                    } catch (c: CancellationException) {
                        throw c
                    } catch (_: Exception) {
                        null
                    }
                }
                val approvalsDeferred = async {
                    try {
                        api.listApprovals(paired.baseUrl, paired.credential).approvals
                    } catch (c: CancellationException) {
                        throw c
                    } catch (_: Exception) {
                        null
                    }
                }
                val clarificationsDeferred = async {
                    try {
                        api.listClarifications(paired.baseUrl, paired.credential).clarifications
                    } catch (c: CancellationException) {
                        throw c
                    } catch (_: Exception) {
                        null
                    }
                }
                val personasDeferred = async {
                    try {
                        api.listPersonas(paired.baseUrl, paired.credential)
                    } catch (c: CancellationException) {
                        throw c
                    } catch (_: Exception) {
                        null
                    }
                }
                val canvasDeferred = async {
                    try {
                        api.listCanvasPanels(paired.baseUrl, paired.credential)
                    } catch (c: CancellationException) {
                        throw c
                    } catch (_: Exception) {
                        null
                    }
                }
                val activityDeferred = async {
                    try {
                        api.listActivityRuns(paired.baseUrl, paired.credential)
                    } catch (c: CancellationException) {
                        throw c
                    } catch (_: Exception) {
                        null
                    }
                }
                val nodeTargetsDeferred = async {
                    try {
                        api.listNodeTargets(paired.baseUrl, paired.credential)
                    } catch (c: CancellationException) {
                        throw c
                    } catch (_: Exception) {
                        null
                    }
                }
                val projectsDeferred = async {
                    try {
                        api.listProjects(paired.baseUrl, paired.credential, includeArchived = _state.value.projectsManagement.showArchived) to null
                    } catch (c: CancellationException) {
                        throw c
                    } catch (e: Exception) {
                        null to (e.message?.takeIf { it.isNotBlank() } ?: "Failed to load projects")
                    }
                }
                val inboxDeferred = async {
                    refreshInboxCountsAndActiveView(paired)
                }
                val activeSidForInbox = _state.value.activeSessionId
                val sessionInboxDeferred = async {
                    if (activeSidForInbox.isNotBlank()) {
                        refreshSessionInboxInternal(paired, activeSidForInbox)
                    }
                }
                val teamDeferred = async {
                    refreshTeamGroupsInternal(
                        paired = paired,
                        activeSessionId = activeSidForInbox.takeIf { it.isNotBlank() },
                        silent = true,
                    )
                }
                val ownerTzDeferred = async {
                    if (!_state.value.team.ownerTimezoneLoaded) {
                        refreshOwnerTimezoneInternal(paired)
                    }
                }
                val sessionsResp = sessionsDeferred.await()
                val approvals = approvalsDeferred.await()
                val clarifications = clarificationsDeferred.await()
                val personasResp = personasDeferred.await()
                val canvasResp = canvasDeferred.await()
                val activityResp = activityDeferred.await()
                val nodeTargetsResp = nodeTargetsDeferred.await()
                val (projectsResp, projectsErr) = projectsDeferred.await()
                inboxDeferred.await()
                sessionInboxDeferred.await()
                teamDeferred.await()
                ownerTzDeferred.await()
                if (projectsResp != null) {
                    val sortedProjects = sortProjectsForDisplay(projectsResp.projects)
                    persistProjectsSnapshot(sortedProjects, projectsResp.generalSessionCount)
                    _state.update { st ->
                        st.copy(
                            projects = sortedProjects,
                            generalSessionCount = projectsResp.generalSessionCount,
                            projectsManagement = st.projectsManagement.copy(loading = false, error = null),
                        )
                    }
                } else if (projectsErr != null) {
                    _state.update { st ->
                        st.copy(
                            projectsManagement = st.projectsManagement.copy(
                                loading = false,
                                error = if (st.projects.isEmpty()) projectsErr else st.projectsManagement.error,
                            ),
                        )
                    }
                }
                if (nodeTargetsResp != null) {
                    _state.update { st ->
                        st.copy(
                            nodeTargets = nodeTargetsResp.targets,
                            nodeTargetsLoading = false,
                            nodeTargetsError = null,
                        )
                    }
                }
                if (activityResp != null) {
                    localStore.saveActivitySnapshot(activityResp, nowMs())
                    _state.update { st ->
                        val nextDetail = st.activity.detail?.let { d ->
                            val refreshed = activityResp.runs.firstOrNull { it.stableKey == d.run.stableKey }
                            if (refreshed != null) d.copy(run = refreshed) else d
                        }
                        st.copy(
                            activity = st.activity.copy(
                                runs = activityResp.runs,
                                pendingStaffClarifications = activityResp.pendingStaffClarifications,
                                loading = false,
                                showingCachedOffline = false,
                                lastSyncedAt = activityResp.generatedAt,
                                error = null,
                                detail = nextDetail,
                            ),
                        )
                    }
                }
                SyncSnapshot(sessionsResp, approvals, clarifications, personasResp, canvasResp)
            }
            val storedSessions = if (snapshot.sessionsResp != null) {
                localStore.upsertSessions(snapshot.sessionsResp.sessions)
                localStore.listSessions()
            } else {
                _state.value.sessions
            }
            if (snapshot.approvals != null) {
                localStore.replaceOpenApprovals(snapshot.approvals)
            }
            if (snapshot.clarifications != null) {
                localStore.replaceOpenClarifications(snapshot.clarifications)
            }
            val page1NextCursor = snapshot.sessionsResp?.nextCursor?.takeIf { it.isNotBlank() }
            val page1HasMore = if (snapshot.sessionsResp != null) {
                snapshot.sessionsResp.hasMore || page1NextCursor != null
            } else {
                _state.value.hasMoreSessions
            }
            if (snapshot.sessionsResp != null && !page1HasMore) {
                sessionsPaginatedBeyondFirstPage = false
            }
            val storedApprovals = if (snapshot.approvals != null) localStore.listApprovals() else _state.value.approvals
            if (snapshot.approvals != null) {
                prefetchApprovalPreviewArtifacts(storedApprovals)
            }
            val storedClarifications = if (snapshot.clarifications != null) localStore.listClarifications() else _state.value.clarifications
            val resolvedPersonas = if (snapshot.personasResp != null && snapshot.personasResp.personas.isNotEmpty()) {
                hasServerPersonas = true
                normalizeServerPersonas(
                    personas = snapshot.personasResp.personas,
                    defaultAgentId = snapshot.personasResp.defaultAgentId,
                    sessions = storedSessions,
                    activePersona = _state.value.activePersona,
                )
            } else if (hasServerPersonas && _state.value.personas.isNotEmpty()) {
                _state.value.personas
            } else {
                synthesizeFallbackPersonas(storedSessions, _state.value.activePersona)
            }
            _state.update { st ->
                val resolvedCanvas = if (snapshot.canvasResp != null) {
                    sortCanvasPanels(
                        snapshot.canvasResp.panels.filterNot { p -> p.status.equals("dismissed", ignoreCase = true) },
                    )
                } else {
                    st.canvasPanels
                }
                val resolvedInspectingCanvas = st.inspectingCanvasPanelId?.takeIf { id ->
                    resolvedCanvas.any { it.id == id }
                }
                val preservePaginatedCursor = sessionsPaginatedBeyondFirstPage && page1HasMore
                val activeMatch = if (snapshot.sessionsResp != null) {
                    storedSessions.firstOrNull { it.id == st.activeSessionId }
                } else {
                    null
                }
                st.copy(
                    sessions = storedSessions,
                    sessionsNextCursor = if (snapshot.sessionsResp == null || preservePaginatedCursor) st.sessionsNextCursor else page1NextCursor,
                    hasMoreSessions = if (snapshot.sessionsResp == null || preservePaginatedCursor) st.hasMoreSessions else page1HasMore,
                    activeProjectId = if (activeMatch != null) {
                        activeMatch.projectId?.takeIf { it.isNotBlank() }
                    } else {
                        st.activeProjectId
                    },
                    deliveryMode = activeMatch?.deliveryMode?.ifBlank { st.defaultDeliveryMode.ifBlank { "queue" } } ?: st.deliveryMode,
                    deliveryModeOverride = if (activeMatch != null) {
                        activeMatch.deliveryModeOverride?.trim()?.lowercase()?.takeIf { it.isNotBlank() }
                    } else {
                        st.deliveryModeOverride
                    },
                    personas = resolvedPersonas,
                    approvals = storedApprovals,
                    clarifications = storedClarifications,
                    canvasPanels = resolvedCanvas,
                    inspectingCanvasPanelId = resolvedInspectingCanvas,
                )
            }
            refreshCommandCatalogSafe()
            refreshOperationsBadgeSummarySafe()
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
        }
    }

    private data class SyncSnapshot(
        val sessionsResp: dev.aura.mobile.protocol.ListSessionsResponse?,
        val approvals: List<ApprovalCardView>?,
        val clarifications: List<ClarificationView>?,
        val personasResp: dev.aura.mobile.protocol.PersonasResponse?,
        val canvasResp: dev.aura.mobile.protocol.CanvasPanelsResponse?,
    )

    fun loadMoreSessions() {
        scope.launch {
            loadMoreSessionsInternal()
        }
    }

    internal suspend fun loadMoreSessionsInternal(): Boolean {
        var pairedRef: PairedDeviceState? = null
        var claimedCursor: String? = null
        _state.update { st ->
            val p = st.paired
            val cur = st.sessionsNextCursor?.takeIf { it.isNotBlank() }
            if (p == null || cur == null || !st.hasMoreSessions || st.loadingMoreSessions) {
                st
            } else {
                pairedRef = p
                claimedCursor = cur
                st.copy(loadingMoreSessions = true)
            }
        }
        val paired = pairedRef ?: return false
        val cursor = claimedCursor ?: return false
        return try {
            val resp = api.listSessions(
                baseUrl = paired.baseUrl,
                credential = paired.credential,
                limit = SESSION_PAGE_LIMIT,
                cursor = cursor,
            )
            if (resp.sessions.isNotEmpty()) {
                localStore.upsertSessions(resp.sessions)
            }
            sessionsPaginatedBeyondFirstPage = true
            val nextCursor = resp.nextCursor?.takeIf { it.isNotBlank() }
            val hasMore = (resp.hasMore || nextCursor != null) && resp.sessions.isNotEmpty()
            _state.update { st ->
                val merged = mergeSessionsPreservingOrder(st.sessions, resp.sessions)
                val activeMatch = merged.firstOrNull { it.id == st.activeSessionId }
                st.copy(
                    sessions = merged,
                    sessionsNextCursor = nextCursor,
                    hasMoreSessions = hasMore,
                    deliveryMode = activeMatch?.deliveryMode?.ifBlank { st.defaultDeliveryMode.ifBlank { "queue" } } ?: st.deliveryMode,
                    deliveryModeOverride = if (activeMatch != null) {
                        activeMatch.deliveryModeOverride?.trim()?.lowercase()?.takeIf { it.isNotBlank() }
                    } else {
                        st.deliveryModeOverride
                    },
                    loadingMoreSessions = false,
                )
            }
            true
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            _state.update { it.copy(loadingMoreSessions = false) }
            false
        }
    }

    fun loadOlderEvents(sessionId: String = _state.value.activeSessionId) {
        if (sessionId.isBlank()) return
        scope.launch {
            loadOlderEventsInternal(sessionId)
        }
    }

    internal suspend fun loadOlderEventsInternal(sessionId: String): Boolean {
        if (sessionId.isBlank()) return false
        var claimed = false
        _state.update { st ->
            if (sessionId in st.loadingOlderEventsSessionIds || st.sessionHasMoreBefore[sessionId] == false) {
                st
            } else {
                claimed = true
                st.copy(loadingOlderEventsSessionIds = st.loadingOlderEventsSessionIds + sessionId)
            }
        }
        if (!claimed) return false

        return try {
            val allStored = localStore.listEvents(sessionId)
            val initialDisplayed = if (_state.value.activeSessionId == sessionId && _state.value.events.isNotEmpty()) {
                _state.value.events
            } else {
                val limit = sessionEventWindowLimits[sessionId] ?: EVENT_PAGE_LIMIT
                if (allStored.size > limit) allStored.takeLast(limit) else allStored
            }
            val oldestLoadedSeq = initialDisplayed.firstOrNull()?.sequence ?: return false

            val olderCached = allStored.filter { it.sequence < oldestLoadedSeq }
            if (olderCached.isNotEmpty()) {
                val page = olderCached.takeLast(EVENT_PAGE_LIMIT)
                val stillHasMore = olderCached.size > page.size || page.first().sequence > 1L
                _state.update { st ->
                    val nextEvents = if (st.activeSessionId == sessionId) {
                        val merged = mergeEventsAscending(page, st.events)
                        sessionEventWindowLimits[sessionId] = maxOf(
                            sessionEventWindowLimits[sessionId] ?: EVENT_PAGE_LIMIT,
                            merged.size,
                        )
                        merged
                    } else {
                        st.events
                    }
                    st.copy(
                        events = nextEvents,
                        sessionHasMoreBefore = st.sessionHasMoreBefore + (sessionId to stillHasMore),
                    )
                }
                return true
            }

            val paired = _state.value.paired ?: return false
            val resp = api.listSessionEvents(
                baseUrl = paired.baseUrl,
                credential = paired.credential,
                sessionId = sessionId,
                limit = EVENT_PAGE_LIMIT,
                beforeSeq = oldestLoadedSeq,
            )
            if (resp.events.isNotEmpty()) {
                localStore.upsertEvents(sessionId, resp.events)
            }
            val nextHasMore = resp.hasMoreBefore && resp.events.isNotEmpty()
            _state.update { st ->
                val nextEvents = if (st.activeSessionId == sessionId) {
                    val merged = mergeEventsAscending(resp.events, st.events)
                    sessionEventWindowLimits[sessionId] = maxOf(
                        sessionEventWindowLimits[sessionId] ?: EVENT_PAGE_LIMIT,
                        merged.size,
                    )
                    merged
                } else {
                    st.events
                }
                st.copy(
                    events = nextEvents,
                    sessionHasMoreBefore = st.sessionHasMoreBefore + (sessionId to nextHasMore),
                )
            }
            true
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            false
        } finally {
            _state.update { st ->
                if (sessionId in st.loadingOlderEventsSessionIds) {
                    st.copy(loadingOlderEventsSessionIds = st.loadingOlderEventsSessionIds - sessionId)
                } else {
                    st
                }
            }
        }
    }

    internal suspend fun refreshSessionEvents(sessionId: String): Boolean {
        val paired = _state.value.paired ?: return false
        return try {
            val latestLocalSeq = localStore.latestEventSequence(sessionId)
            if (latestLocalSeq == 0L) {
                val resp = api.listSessionEvents(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    sessionId = sessionId,
                    limit = EVENT_PAGE_LIMIT,
                    tail = true,
                )
                val tailEvents = resp.events.sortedBy { it.sequence }
                if (tailEvents.isNotEmpty()) {
                    localStore.upsertEvents(sessionId, tailEvents)
                }
                sessionEventWindowLimits[sessionId] = maxOf(EVENT_PAGE_LIMIT, tailEvents.size)
                val latestTailSeq = tailEvents.maxOfOrNull { it.sequence } ?: 0L
                _state.update { st ->
                    val nextHasMore = st.sessionHasMoreBefore + (sessionId to resp.hasMoreBefore)
                    val nextCommands = anchorUnpositionedCommands(st.commandEntriesBySession, sessionId, latestTailSeq)
                    if (st.activeSessionId == sessionId) {
                        val isRunning = sessionId in st.runningTurnSessionIds
                        if (isRunning) {
                            val preservedLive = st.events.filter { it.sequence > latestTailSeq }
                            val merged = mergeEventsAscending(tailEvents, preservedLive)
                            val reconciled = reconcileActiveTurnAfterRefresh(
                                sessionId = sessionId,
                                prevState = st,
                                mergedEvents = merged,
                                fetchedEvents = tailEvents,
                            )
                            reconciled.copy(
                                events = merged,
                                sessionHasMoreBefore = nextHasMore,
                                commandEntriesBySession = nextCommands,
                            )
                        } else {
                            st.copy(
                                events = tailEvents,
                                sessionHasMoreBefore = nextHasMore,
                                commandEntriesBySession = nextCommands,
                            )
                        }
                    } else {
                        val base = if (sessionId in st.runningTurnSessionIds && hasTurnEndedInRefresh(tailEvents, tailEvents)) {
                            st.withTurnRunning(sessionId, false)
                        } else {
                            st
                        }
                        base.copy(
                            sessionHasMoreBefore = nextHasMore,
                            commandEntriesBySession = nextCommands,
                        )
                    }
                }
                return true
            }

            var cursor = latestLocalSeq
            var fetchedCount = 0
            val newlyFetchedEvents = mutableListOf<TurnEvent>()
            var pages = 0
            while (pages < MAX_EVENT_PAGES) {
                pages++
                val resp = api.listSessionEvents(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    sessionId = sessionId,
                    afterSeq = cursor,
                    limit = EVENT_PAGE_LIMIT,
                )
                val page = resp.events
                if (page.isEmpty()) break
                localStore.upsertEvents(sessionId, page)
                newlyFetchedEvents.addAll(page)
                fetchedCount += page.size
                val maxSeq = page.maxOf { it.sequence }
                if (page.size < EVENT_PAGE_LIMIT || maxSeq <= cursor) break
                cursor = maxSeq
            }
            val allStored = localStore.listEvents(sessionId)
            if (fetchedCount > 0) {
                val currentWindow = sessionEventWindowLimits[sessionId] ?: EVENT_PAGE_LIMIT
                val targetWindow = (currentWindow + fetchedCount).coerceAtMost(MAX_RETAINED_EVENTS)
                sessionEventWindowLimits[sessionId] = targetWindow
                val bounded = if (allStored.size > targetWindow) {
                    allStored.takeLast(targetWindow)
                } else {
                    allStored
                }
                val hasMore = allStored.size > bounded.size ||
                    (_state.value.sessionHasMoreBefore[sessionId] == true) ||
                    (bounded.firstOrNull()?.sequence?.let { it > 1L } == true)
                val latestStoredSeq = allStored.maxOfOrNull { it.sequence } ?: latestLocalSeq
                _state.update { st ->
                    val nextHasMore = st.sessionHasMoreBefore + (sessionId to hasMore)
                    val nextCommands = anchorUnpositionedCommands(st.commandEntriesBySession, sessionId, latestStoredSeq)
                    if (st.activeSessionId == sessionId) {
                        val isRunning = sessionId in st.runningTurnSessionIds
                        if (isRunning) {
                            val preservedLive = st.events.filter { it.sequence > latestStoredSeq }
                            val merged = mergeEventsAscending(bounded, preservedLive)
                            val reconciled = reconcileActiveTurnAfterRefresh(
                                sessionId = sessionId,
                                prevState = st,
                                mergedEvents = merged,
                                fetchedEvents = newlyFetchedEvents,
                            )
                            reconciled.copy(
                                events = merged,
                                sessionHasMoreBefore = nextHasMore,
                                commandEntriesBySession = nextCommands,
                            )
                        } else {
                            st.copy(
                                events = bounded,
                                sessionHasMoreBefore = nextHasMore,
                                commandEntriesBySession = nextCommands,
                            )
                        }
                    } else {
                        val base = if (sessionId in st.runningTurnSessionIds && hasTurnEndedInRefresh(allStored, newlyFetchedEvents)) {
                            st.withTurnRunning(sessionId, false)
                        } else {
                            st
                        }
                        base.copy(
                            sessionHasMoreBefore = nextHasMore,
                            commandEntriesBySession = nextCommands,
                        )
                    }
                }
            } else if (sessionId !in _state.value.sessionHasMoreBefore && allStored.isNotEmpty()) {
                val window = sessionEventWindowLimits[sessionId] ?: EVENT_PAGE_LIMIT
                val hasMore = allStored.size > window || allStored.first().sequence > 1L
                _state.update { st ->
                    if (sessionId in st.sessionHasMoreBefore) {
                        st
                    } else {
                        st.copy(sessionHasMoreBefore = st.sessionHasMoreBefore + (sessionId to hasMore))
                    }
                }
            }
            true
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            false
        }
    }

    private fun mergeEventsAscending(older: List<TurnEvent>, current: List<TurnEvent>): List<TurnEvent> {
        if (older.isEmpty()) return current
        val bySeq = LinkedHashMap<Long, TurnEvent>(older.size + current.size)
        val unsequenced = ArrayList<TurnEvent>()
        for (ev in older) {
            if (ev.sequence > 0L) bySeq[ev.sequence] = ev else unsequenced.add(ev)
        }
        for (ev in current) {
            if (ev.sequence > 0L) bySeq[ev.sequence] = ev else unsequenced.add(ev)
        }
        return bySeq.values.sortedBy { it.sequence } + unsequenced
    }

    private fun mergeLiveTurnEvent(existing: List<TurnEvent>, incoming: TurnEvent): List<TurnEvent> {
        if (incoming.sequence > 0L) {
            val bySeq = LinkedHashMap<Long, TurnEvent>(existing.size + 1)
            val unsequenced = ArrayList<TurnEvent>()
            for (ev in existing) {
                if (ev.sequence > 0L) bySeq[ev.sequence] = ev else unsequenced.add(ev)
            }
            bySeq[incoming.sequence] = incoming
            return bySeq.values.sortedBy { it.sequence } + unsequenced
        }
        if (incoming.id.isNotBlank()) {
            val idx = existing.indexOfFirst { it.id == incoming.id }
            if (idx >= 0) {
                return existing.toMutableList().apply { set(idx, incoming) }
            }
        }
        return existing + incoming
    }

    private fun trailingActiveTurnEvents(events: List<TurnEvent>): List<TurnEvent> {
        var startIdx = 0
        events.forEachIndexed { idx, ev ->
            if (ev.kind == "turn.completed" || ev.kind == "turn.cancelled" || TurnEventExtractor.isTurnFailed(ev)) {
                startIdx = idx + 1
            } else if (TurnEventExtractor.extractWakeup(ev) != null) {
                startIdx = idx + 1
            } else if (TurnEventExtractor.isUser(ev)) {
                val hasUserContent = TurnEventExtractor.extractText(ev).isNotBlank() ||
                    TurnEventExtractor.extractImageArtifactIds(ev).isNotEmpty() ||
                    TurnEventExtractor.extractFileAttachments(ev).isNotEmpty()
                if (hasUserContent) {
                    startIdx = idx + 1
                }
            }
        }
        return if (startIdx >= events.size) emptyList() else events.subList(startIdx, events.size)
    }

    private fun isCommittedModelMessage(ev: TurnEvent): Boolean {
        if (TurnEventExtractor.isUser(ev) || TurnEventExtractor.extractWakeup(ev) != null) return false
        if (ev.kind != "turn.message" && ev.kind != "adk_event" && ev.kind != "message.completed") return false
        return TurnEventExtractor.extractText(ev).isNotBlank() ||
            TurnEventExtractor.extractToolCalls(ev).isNotEmpty() ||
            TurnEventExtractor.extractImageArtifactIds(ev).isNotEmpty() ||
            TurnEventExtractor.extractFileAttachments(ev).isNotEmpty()
    }

    private fun isTerminalTurnEvent(ev: TurnEvent): Boolean =
        ev.kind == "turn.completed" || ev.kind == "turn.cancelled" || TurnEventExtractor.isTurnFailed(ev)

    private fun isTurnStartEvent(ev: TurnEvent): Boolean {
        if (ev.kind == "turn.accepted" || ev.kind == "turn.started") return true
        if (TurnEventExtractor.extractWakeup(ev) != null) return true
        if (!TurnEventExtractor.isUser(ev)) return false
        return TurnEventExtractor.extractText(ev).isNotBlank() ||
            TurnEventExtractor.extractImageArtifactIds(ev).isNotEmpty() ||
            TurnEventExtractor.extractFileAttachments(ev).isNotEmpty()
    }

    private fun hasTurnEndedInRefresh(
        mergedEvents: List<TurnEvent>,
        fetchedEvents: List<TurnEvent>,
    ): Boolean {
        if (fetchedEvents.none { isTerminalTurnEvent(it) }) return false
        val lastTerminalIdx = mergedEvents.indexOfLast { isTerminalTurnEvent(it) }
        if (lastTerminalIdx < 0) return false
        return mergedEvents.subList(lastTerminalIdx + 1, mergedEvents.size).none { isTurnStartEvent(it) }
    }

    private fun reconcileActiveTurnAfterRefresh(
        sessionId: String,
        prevState: AuraUiState,
        mergedEvents: List<TurnEvent>,
        fetchedEvents: List<TurnEvent>,
    ): AuraUiState {
        if (fetchedEvents.isEmpty()) return prevState
        val hasFetchedTerminal = fetchedEvents.any { isTerminalTurnEvent(it) }
        if (hasTurnEndedInRefresh(mergedEvents, fetchedEvents)) {
            return prevState.copy(
                streamingBuffer = "",
                activeToolSteps = emptyList(),
            ).withTurnRunning(sessionId, false)
        }
        val existingSeqs = prevState.events.mapNotNull { it.sequence.takeIf { s -> s > 0L } }.toHashSet()
        val fetchedSeqs = fetchedEvents.mapNotNull { it.sequence.takeIf { s -> s > 0L } }.toHashSet()
        val activeTurnTail = trailingActiveTurnEvents(mergedEvents)

        val fetchedNewModelEvent = activeTurnTail.any { ev ->
            ev.sequence > 0L &&
                ev.sequence in fetchedSeqs &&
                ev.sequence !in existingSeqs &&
                isCommittedModelMessage(ev)
        }
        val nextBuffer = if (fetchedNewModelEvent || hasFetchedTerminal) "" else prevState.streamingBuffer

        val unmatchedTools = mutableListOf<String>()
        for (ev in activeTurnTail) {
            for (callName in TurnEventExtractor.extractToolCalls(ev)) {
                unmatchedTools.add(callName)
            }
            for (respName in TurnEventExtractor.extractToolResponses(ev)) {
                val idx = unmatchedTools.indexOfFirst { it.equals(respName, ignoreCase = true) }
                if (idx >= 0) {
                    unmatchedTools.removeAt(idx)
                }
            }
        }
        val remainingUnmatched = unmatchedTools.toMutableList()
        val keptTools = mutableListOf<ActiveToolActivity>()
        for (step in prevState.activeToolSteps) {
            val matchIdx = remainingUnmatched.indexOfFirst { it.equals(step.toolName, ignoreCase = true) }
            if (matchIdx >= 0) {
                remainingUnmatched.removeAt(matchIdx)
                keptTools.add(step.copy(status = "running", running = true))
            }
        }
        for (missingName in remainingUnmatched) {
            keptTools.add(ActiveToolActivity(missingName, "running", true))
        }

        return prevState.copy(
            streamingBuffer = nextBuffer,
            activeToolSteps = keptTools,
        )
    }

    private fun mergeLiveToolCalls(
        current: List<ActiveToolActivity>,
        toolCalls: List<String>,
    ): List<ActiveToolActivity> {
        if (toolCalls.isEmpty()) return current
        val next = current.toMutableList()
        val requiredCounts = LinkedHashMap<String, Pair<String, Int>>()
        for (name in toolCalls) {
            val key = name.lowercase()
            val prev = requiredCounts[key]
            requiredCounts[key] = (prev?.first ?: name) to ((prev?.second ?: 0) + 1)
        }
        for ((key, entry) in requiredCounts) {
            val (displayName, needed) = entry
            val alreadyRunning = next.count { it.toolName.equals(key, ignoreCase = true) && it.running }
            val toAdd = needed - alreadyRunning
            repeat(toAdd.coerceAtLeast(0)) {
                next.add(ActiveToolActivity(displayName, "running", true))
            }
        }
        return next
    }

    private fun pruneCompletedTools(
        current: List<ActiveToolActivity>,
        toolResponses: List<String>,
    ): List<ActiveToolActivity> {
        if (toolResponses.isEmpty() || current.isEmpty()) return current
        val next = current.toMutableList()
        for (respName in toolResponses) {
            val doneIdx = next.indexOfFirst { it.toolName.equals(respName, ignoreCase = true) && !it.running }
            if (doneIdx >= 0) {
                next.removeAt(doneIdx)
                continue
            }
            val runningIdx = next.indexOfFirst { it.toolName.equals(respName, ignoreCase = true) }
            if (runningIdx >= 0) {
                next.removeAt(runningIdx)
            }
        }
        return next
    }

    private fun mergeSessionsPreservingOrder(
        existing: List<SessionSummary>,
        incoming: List<SessionSummary>,
    ): List<SessionSummary> {
        if (incoming.isEmpty()) return existing
        val byId = LinkedHashMap<String, SessionSummary>(existing.size + incoming.size)
        for (s in existing) {
            byId[s.id] = s
        }
        for (s in incoming) {
            byId[s.id] = s
        }
        return byId.values.toList()
    }

    fun retryRefreshActiveSession() {
        val activeSid = _state.value.activeSessionId
        if (activeSid.isBlank()) return
        scope.launch {
            _state.update { it.copy(streamRefreshError = null) }
            val ok = refreshSessionEvents(activeSid)
            if (ok) {
                _state.update { st ->
                    if (st.activeSessionId != activeSid) {
                        st
                    } else {
                        st.copy(
                            streamingBuffer = "",
                            activeToolSteps = emptyList(),
                            streamRefreshError = null,
                        )
                    }
                }
            } else {
                _state.update { st ->
                    if (st.activeSessionId != activeSid) {
                        st
                    } else {
                        st.copy(streamRefreshError = "Unable to sync latest messages. Tap to retry.")
                    }
                }
            }
        }
    }

    internal suspend fun handleRealtimeEvent(event: RealtimeEvent) {
        val paired = _state.value.paired
        when (event) {
            is RealtimeEvent.DeviceRevoked -> handleRevoked()
            is RealtimeEvent.UpgradeRequired -> handleClientUpgradeRequired(
                minVersion = event.minVersion,
                currentVersion = event.currentVersion,
                platform = event.platform,
                downloadUrl = event.downloadUrl,
                message = event.message,
            )
            is RealtimeEvent.ConnectionLimited -> {
                showToast(
                    "Too many open connections to your Aura station. Close another client or reconnect.",
                    isError = true,
                )
            }
            is RealtimeEvent.Resumed -> {
                scope.launch {
                    sendAppForegroundFrame(appInForeground)
                    if (paired != null) {
                        flushOutboxSafe()
                        inboxRefresher.trigger()
                        sessionInboxRefresher.trigger()
                        sessionsRefresher.trigger()
                        refreshTeamGroupsInternal(
                            paired = paired,
                            activeSessionId = _state.value.activeSessionId.takeIf { it.isNotBlank() },
                            silent = true,
                        )
                    }
                    recoverTalkSessionAfterReconnect()
                }
            }
            is RealtimeEvent.SyncRequired -> {
                scope.launch {
                    sendAppForegroundFrame(appInForeground)
                    if (paired != null) {
                        refreshSessionsAndApprovals(paired)
                        val sid = _state.value.activeSessionId
                        if (sid.isNotBlank()) refreshSessionEvents(sid)
                        flushOutboxSafe(originatingSessionId = sid)
                    }
                    recoverTalkSessionAfterReconnect()
                }
            }
            is RealtimeEvent.FrameReceived -> handleHubFrame(event.frame)
            is RealtimeEvent.AudioReceived -> handleAudioReceived(event.frame)
        }
    }

    internal suspend fun handleHubFrame(frame: HubFrame) {
        val paired = _state.value.paired ?: return
        when (frame.stream) {
            "system" -> {
                when (frame.type) {
                    "inbox.changed" -> handleInboxChangedRawFrame(frame)
                    "config.updated" -> {
                        val payload = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement(WsConfigUpdatedPayload.serializer(), it) }.getOrNull()
                        }
                        if (payload != null) {
                            _state.update { st ->
                                val doc = st.configControl.document
                                st.copy(
                                    configControl = st.configControl.copy(
                                        document = doc?.copy(
                                            activeRevision = payload.activeRevision,
                                            globalRevision = payload.globalRevision,
                                            nodeLocalRevision = payload.nodeLocalRevision,
                                        ),
                                        statusNotice = "Synced config revision #${payload.revision}",
                                    ),
                                )
                            }
                            refreshPersonasAsync()
                            scope.launch { refreshOwnerTimezoneInternal(paired) }
                            if (_state.value.route == AppRoute.SETTINGS) {
                                refreshPushNotificationState()
                            }
                        }
                    }
                    "memory.changed" -> {
                        scope.launch { refreshOwnerTimezoneInternal(paired) }
                    }
                    "device.push.changed" -> {
                        val payload = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement(DevicePushChangedPayload.serializer(), it) }.getOrNull()
                        }
                        if (payload != null && payload.deviceId == paired.deviceId) {
                            when (payload.state.trim().lowercase()) {
                                "unreachable" -> {
                                    val cleared = paired.copy(pushProvider = null, pushTarget = null)
                                    credentialStore.save(cleared)
                                    _state.update {
                                        it.copy(
                                            paired = cleared,
                                            pushNotifications = it.pushNotifications.copy(
                                                status = PushUiStatus.REGISTRATION_LOST,
                                            ),
                                        )
                                    }
                                }
                                "off" -> {
                                    val cleared = paired.copy(pushProvider = null, pushTarget = null, pushConsentGiven = false)
                                    credentialStore.save(cleared)
                                    _state.update {
                                        it.copy(
                                            paired = cleared,
                                            pushNotifications = it.pushNotifications.copy(
                                                status = PushUiStatus.OFF_BY_OWNER,
                                                testPhase = PushTestPhase.IDLE,
                                            ),
                                        )
                                    }
                                }
                                "on" -> {
                                    _state.update {
                                        it.copy(
                                            pushNotifications = it.pushNotifications.copy(
                                                status = PushUiStatus.ACTIVE,
                                                disclosure = if (payload.provider.isNotBlank()) {
                                                    PushCopy.disclosureFor(payload.provider, paired.unifiedPushDistributorName)
                                                } else {
                                                    it.pushNotifications.disclosure
                                                },
                                            ),
                                        )
                                    }
                                }
                            }
                        }
                    }
                    "push.result" -> {
                        val payload = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement(PushResultPayload.serializer(), it) }.getOrNull()
                        }
                        if (payload != null && payload.deviceId == paired.deviceId) {
                            pushTestTimeoutJob?.cancel()
                            pushTestTimeoutJob = null
                            val nextPhase = if (payload.result.equals("arrived", ignoreCase = true)) {
                                PushTestPhase.ARRIVED
                            } else {
                                PushTestPhase.NOT_ARRIVED
                            }
                            _state.update {
                                it.copy(
                                    pushNotifications = it.pushNotifications.copy(
                                        testPhase = nextPhase,
                                        testDeliveryId = payload.deliveryId.ifBlank { it.pushNotifications.testDeliveryId },
                                        testAfterMs = payload.afterMs,
                                    ),
                                )
                            }
                        }
                    }
                    "system.update.progress" -> {
                        val payload = frame.payload?.let {
                            runCatching {
                                AuraWireJson.decodeFromJsonElement(WsSystemUpdateProgressPayload.serializer(), it)
                            }.getOrNull()
                        }
                        if (payload != null) {
                            _state.update { st ->
                                val prev = st.serverUpdate.jobStatus
                                st.copy(
                                    serverUpdate = st.serverUpdate.copy(
                                        jobStatus = SystemUpdateStatusResponse(
                                            jobId = payload.jobId.ifBlank { prev?.jobId },
                                            action = payload.action.ifBlank { prev?.action },
                                            state = payload.state,
                                            previousVersion = payload.previousVersion.ifBlank { prev?.previousVersion },
                                            targetVersion = payload.targetVersion.ifBlank { prev?.targetVersion },
                                            progressPct = payload.progressPct,
                                            rollbackAvailable = prev?.rollbackAvailable ?: false,
                                            rollbackTargetVersion = prev?.rollbackTargetVersion,
                                            rollbackTargetSha256 = prev?.rollbackTargetSha256,
                                        ),
                                    ),
                                )
                            }
                            if (payload.state in ACTIVE_SERVER_UPDATE_PHASES) {
                                ensureServerUpdatePolling()
                            }
                        }
                    }
                    "system.update.completed" -> {
                        val payload = frame.payload?.let {
                            runCatching {
                                AuraWireJson.decodeFromJsonElement(WsSystemUpdateCompletedPayload.serializer(), it)
                            }.getOrNull()
                        }
                        if (payload != null) {
                            stopServerUpdatePolling()
                            _state.update { st ->
                                val prev = st.serverUpdate.jobStatus
                                st.copy(
                                    serverUpdate = st.serverUpdate.copy(
                                        submitting = false,
                                        jobStatus = SystemUpdateStatusResponse(
                                            jobId = payload.jobId.ifBlank { prev?.jobId },
                                            action = payload.action.ifBlank { prev?.action },
                                            state = payload.state,
                                            previousVersion = payload.previousVersion.ifBlank { prev?.previousVersion },
                                            targetVersion = payload.currentVersion.ifBlank { prev?.targetVersion },
                                            progressPct = 100,
                                            failureCode = payload.failureCode,
                                            failureReason = payload.failureReason,
                                            rollbackAvailable = prev?.rollbackAvailable ?: false,
                                            rollbackTargetVersion = prev?.rollbackTargetVersion,
                                            rollbackTargetSha256 = prev?.rollbackTargetSha256,
                                        ),
                                    ),
                                )
                            }
                            if (payload.state == "succeeded") {
                                showToast("Aura Server updated to ${payload.currentVersion}")
                            } else if (payload.state == "rolled_back") {
                                showToast(
                                    payload.failureReason?.ifBlank { null }
                                        ?: "Aura Server rolled back to the previous version.",
                                    isError = true,
                                )
                            }
                            refreshServerCapabilitiesAsync()
                            refreshServerUpdateState(refresh = false)
                        }
                    }
                    "diagnostics.client_error" -> {
                        val payload = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement(WsDiagnosticsClientErrorPayload.serializer(), it) }.getOrNull()
                        }
                        if (payload != null) {
                            _state.update { st ->
                                val cur = st.healthEvolution
                                st.copy(
                                    healthEvolution = cur.copy(
                                        clientErrorSummary = cur.clientErrorSummary.copy(
                                            openGroups = payload.openGroupsCount,
                                        ),
                                    ),
                                )
                            }
                            if (_state.value.route == AppRoute.HEALTH_EVOLUTION &&
                                _state.value.healthEvolution.activeTab == HealthEvolutionTab.CLIENT_ERRORS
                            ) {
                                refreshHealthEvolution(HealthEvolutionTab.CLIENT_ERRORS)
                            }
                        }
                    }
                    "node.presence.changed" -> {
                        val payload = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement(NodePresenceChangedPayload.serializer(), it) }.getOrNull()
                        }
                        if (payload != null) {
                            _state.update { st ->
                                st.copy(nodeTargets = applyNodePresenceChanged(st.nodeTargets, payload))
                            }
                        }
                    }
                    "security.changed" -> {
                        val sec = GovernanceParsers.parseSecurityStatus(frame.payload)
                        _state.update { st ->
                            st.copy(reviewerSafety = st.reviewerSafety.copy(securityStatus = sec))
                        }
                        val pairedNow = _state.value.paired
                        if (pairedNow != null) {
                            scheduleSessionsRefresh(pairedNow)
                        }
                    }
                    "project.changed" -> {
                        val payload = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement(ProjectChangedPayload.serializer(), it) }.getOrNull()
                        }
                        if (payload != null) {
                            val deletedId = if (payload.action.equals("deleted", ignoreCase = true)) {
                                payload.projectId.ifBlank { payload.project?.id.orEmpty() }
                            } else {
                                ""
                            }
                            val updatedProject = if (deletedId.isBlank()) payload.project else null
                            _state.update { st ->
                                val nextProjects = applyProjectChanged(st.projects, payload)
                                val nextSessions = when {
                                    deletedId.isNotBlank() -> st.sessions.map { s ->
                                        if (s.projectId == deletedId) {
                                            s.copy(
                                                projectId = null,
                                                projectSlug = null,
                                                projectName = null,
                                                projectHostKind = null,
                                                projectFolderCount = 0,
                                            )
                                        } else {
                                            s
                                        }
                                    }
                                    updatedProject != null -> st.sessions.map { s ->
                                        if (s.projectId == updatedProject.id) {
                                            val globalSec = st.reviewerSafety.securityStatus
                                            val hasSessApproval = !s.approvalModeOverride.isNullOrBlank()
                                            val hasSessSandbox = !s.sandboxModeOverride.isNullOrBlank()
                                            val nextApprovalMode = when {
                                                hasSessApproval -> s.approvalMode
                                                !updatedProject.archived && !updatedProject.defaultApprovalMode.isNullOrBlank() -> updatedProject.defaultApprovalMode
                                                else -> globalSec.approvalMode
                                            }
                                            val nextApprovalSource = when {
                                                hasSessApproval -> s.approvalSource
                                                !updatedProject.archived && !updatedProject.defaultApprovalMode.isNullOrBlank() -> "project"
                                                else -> globalSec.approvalSource
                                            }
                                            val nextSandboxMode = when {
                                                hasSessSandbox -> s.sandboxMode
                                                !updatedProject.archived && !updatedProject.defaultSandboxMode.isNullOrBlank() -> updatedProject.defaultSandboxMode
                                                else -> globalSec.sandboxMode
                                            }
                                            val nextSandboxSource = when {
                                                hasSessSandbox -> s.sandboxSource
                                                !updatedProject.archived && !updatedProject.defaultSandboxMode.isNullOrBlank() -> "project"
                                                else -> globalSec.sandboxSource
                                            }
                                            s.copy(
                                                projectSlug = updatedProject.slug,
                                                projectName = updatedProject.name,
                                                projectHostKind = updatedProject.hostKind,
                                                projectFolderCount = updatedProject.folders.size,
                                                approvalMode = nextApprovalMode,
                                                approvalSource = nextApprovalSource,
                                                sandboxMode = nextSandboxMode,
                                                sandboxSource = nextSandboxSource,
                                            )
                                        } else {
                                            s
                                        }
                                    }
                                    else -> st.sessions
                                }
                                val nextActiveProjectId = if (deletedId.isNotBlank() && st.activeProjectId == deletedId) {
                                    null
                                } else {
                                    st.activeProjectId
                                }
                                st.copy(
                                    projects = nextProjects,
                                    sessions = nextSessions,
                                    activeProjectId = nextActiveProjectId,
                                )
                            }
                            val snap = _state.value
                            scope.launch {
                                persistProjectsSnapshot(snap.projects, snap.generalSessionCount)
                            }
                        }
                    }
                    "config.restart_required" -> {
                        val payload = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement(WsConfigRestartRequiredPayload.serializer(), it) }.getOrNull()
                        }
                        if (payload != null) {
                            _state.update { st ->
                                val doc = st.configControl.document
                                st.copy(
                                    configControl = st.configControl.copy(
                                        document = doc?.copy(
                                            pendingRestart = payload.pendingRestart,
                                            pendingRestartFields = payload.pendingRestartFields,
                                        ),
                                    ),
                                )
                            }
                        }
                    }
                }
            }
            "chat" -> {
                val isCurrent = frame.sessionId == _state.value.activeSessionId
                when (frame.type) {
                    "turn.accepted", "message.accepted", "model.started" -> {
                        if (isCurrent) {
                            clearPendingStreamingDelta()
                        }
                        _state.update {
                            val tracked = it.withTurnRunning(frame.sessionId, true)
                            if (isCurrent) tracked.copy(streamingBuffer = "", streamRefreshError = null) else tracked
                        }
                    }
                    "model.delta" -> if (!isCurrent) {
                        _state.update { it.withTurnRunning(frame.sessionId, true) }
                    } else {
                        val delta = (frame.payload as? JsonObject)?.get("text").asStringOrNull()
                            ?: (frame.payload as? JsonObject)?.get("delta").asStringOrNull()
                            ?: ""
                        val sid = frame.sessionId.orEmpty()
                        if (delta.isNotEmpty() && sid.isNotBlank()) {
                            enqueueStreamingDelta(sid, frame.turnId, delta)
                        }
                    }
                    "tool.started", "tool.requested" -> if (!isCurrent) {
                        _state.update { it.withTurnRunning(frame.sessionId, true) }
                    } else {
                        val obj = frame.payload as? JsonObject
                        val name = obj?.get("tool_name").asStringOrNull()
                            ?: obj?.get("operation").asStringOrNull()
                            ?: obj?.get("name").asStringOrNull()
                            ?: "tool"
                        _state.update { st ->
                            val tracked = st.withTurnRunning(frame.sessionId, true)
                            val alreadyRunning = st.activeToolSteps.any {
                                it.toolName.equals(name, ignoreCase = true) && it.running
                            }
                            if (alreadyRunning) {
                                tracked
                            } else {
                                tracked.copy(
                                    activeToolSteps = st.activeToolSteps + ActiveToolActivity(name, "running", true),
                                )
                            }
                        }
                    }
                    "tool.completed" -> if (isCurrent) {
                        val obj = frame.payload as? JsonObject
                        val name = obj?.get("tool_name").asStringOrNull()
                            ?: obj?.get("operation").asStringOrNull()
                            ?: obj?.get("name").asStringOrNull()
                            ?: "tool"
                        _state.update { st ->
                            st.copy(
                                activeToolSteps = st.activeToolSteps.map {
                                    if (it.toolName.equals(name, ignoreCase = true) && it.running) {
                                        it.copy(status = "done", running = false)
                                    } else {
                                        it
                                    }
                                },
                            )
                        }
                    }
                    "adk_event", "turn.message" -> if (isCurrent) {
                        val payloadObj = frame.payload as? JsonObject
                        val isPartial = (payloadObj?.get("partial") as? JsonPrimitive)?.booleanOrNull == true
                        if (payloadObj != null && !isPartial) {
                            val seq = frame.sessionSeq ?: 0L
                            val liveEvent = TurnEvent(
                                id = if (seq > 0L) "ws:$seq" else "ws:${frame.wsSeq}",
                                sessionId = frame.sessionId.orEmpty(),
                                sequence = seq,
                                turnId = frame.turnId.orEmpty(),
                                author = payloadObj["author"].asStringOrNull().orEmpty(),
                                kind = frame.type,
                                payload = payloadObj,
                            )
                            val isWakeupMessage = TurnEventExtractor.extractWakeup(liveEvent) != null
                            val isModelMessage = !TurnEventExtractor.isUser(liveEvent) && !isWakeupMessage
                            if (isModelMessage) {
                                clearPendingStreamingDelta()
                            } else {
                                flushPendingStreamingDelta()
                            }
                            val toolCalls = TurnEventExtractor.extractToolCalls(liveEvent)
                            val toolResponses = TurnEventExtractor.extractToolResponses(liveEvent)
                            _state.update { st ->
                                if (st.activeSessionId != frame.sessionId) {
                                    st
                                } else {
                                    val nextEvents = mergeLiveTurnEvent(st.events, liveEvent)
                                    val nextBuffer = if (isModelMessage) "" else st.streamingBuffer
                                    val withCalls = mergeLiveToolCalls(st.activeToolSteps, toolCalls)
                                    val nextTools = pruneCompletedTools(withCalls, toolResponses)
                                    val tracked = if (isModelMessage || toolCalls.isNotEmpty() || toolResponses.isNotEmpty()) {
                                        st.withTurnRunning(frame.sessionId, true)
                                    } else {
                                        st
                                    }
                                    tracked.copy(
                                        events = nextEvents,
                                        streamingBuffer = nextBuffer,
                                        activeToolSteps = nextTools,
                                    )
                                }
                            }
                        }
                    }
                    "file.shared" -> if (isCurrent) {
                        val sid = _state.value.activeSessionId
                        scope.launch { refreshSessionEvents(sid) }
                    }
                    "session.tainted.v1" -> if (isCurrent) {
                        _state.update { it.copy(activeSessionTainted = true) }
                    }
                    "session.updated" -> {
                        val payloadObj = frame.payload as? JsonObject
                        val hasProjectIdField = payloadObj?.containsKey("project_id") == true
                        val upd = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement<SessionUpdatedPayload>(it) }.getOrNull()
                        }
                        if (upd != null && upd.sessionId.isNotBlank()) {
                            if (upd.title.isNotBlank()) {
                                scope.launch { applySessionTitleUpdate(upd.sessionId, upd.title, upd.titleLocked) }
                            }
                            if (hasProjectIdField || upd.approvalMode != null || upd.sandboxMode != null) {
                                val cleanProjectId = upd.projectId?.trim()?.takeIf { it.isNotEmpty() }
                                _state.update { st ->
                                    val targetProj = if (hasProjectIdField) {
                                        cleanProjectId?.let { pid -> st.projects.firstOrNull { it.id == pid } }
                                    } else {
                                        null
                                    }
                                    val nextActiveProjectId = if (hasProjectIdField && st.activeSessionId == upd.sessionId) {
                                        cleanProjectId
                                    } else {
                                        st.activeProjectId
                                    }
                                    st.copy(
                                        activeProjectId = nextActiveProjectId,
                                        sessions = st.sessions.map { sess ->
                                            if (sess.id == upd.sessionId) {
                                                val withProject = if (hasProjectIdField) {
                                                    if (cleanProjectId == null) {
                                                        sess.copy(
                                                            projectId = null,
                                                            projectSlug = null,
                                                            projectName = null,
                                                            projectHostKind = null,
                                                            projectFolderCount = 0,
                                                        )
                                                    } else {
                                                        val sameProject = sess.projectId == cleanProjectId
                                                        val nextSlug = upd.projectSlug?.trim()?.takeIf { it.isNotEmpty() }
                                                            ?: targetProj?.slug?.takeIf { it.isNotBlank() }
                                                            ?: if (sameProject) sess.projectSlug else null
                                                        val nextName = upd.projectName?.trim()?.takeIf { it.isNotEmpty() }
                                                            ?: targetProj?.name?.takeIf { it.isNotBlank() }
                                                            ?: if (sameProject) sess.projectName else null
                                                        val nextHostKind = upd.projectHostKind?.trim()?.takeIf { it.isNotEmpty() }
                                                            ?: targetProj?.hostKind?.takeIf { it.isNotBlank() }
                                                            ?: if (sameProject) sess.projectHostKind else null
                                                        val nextFolderCount = when {
                                                            upd.projectFolderCount > 0 -> upd.projectFolderCount
                                                            targetProj != null -> targetProj.folders.size
                                                            nextHostKind == ProjectSummary.HOST_NONE -> 0
                                                            sameProject -> sess.projectFolderCount
                                                            else -> 0
                                                        }
                                                        sess.copy(
                                                            projectId = cleanProjectId,
                                                            projectSlug = nextSlug,
                                                            projectName = nextName,
                                                            projectHostKind = nextHostKind,
                                                            projectFolderCount = nextFolderCount,
                                                        )
                                                    }
                                                } else {
                                                    sess
                                                }
                                                if (upd.approvalMode != null || upd.sandboxMode != null) {
                                                    withProject.copy(
                                                        approvalMode = upd.approvalMode ?: withProject.approvalMode,
                                                        approvalSource = upd.approvalSource ?: withProject.approvalSource,
                                                        approvalModeOverride = upd.approvalModeOverride,
                                                        sandboxMode = upd.sandboxMode ?: withProject.sandboxMode,
                                                        sandboxSource = upd.sandboxSource ?: withProject.sandboxSource,
                                                        sandboxModeOverride = upd.sandboxModeOverride,
                                                        sandboxExpiresAt = upd.sandboxExpiresAt,
                                                    )
                                                } else {
                                                    withProject
                                                }
                                            } else {
                                                sess
                                            }
                                        },
                                    )
                                }
                                val updatedSnap = _state.value
                                updatedSnap.sessions.firstOrNull { it.id == upd.sessionId }?.let { persisted ->
                                    scope.launch { localStore.upsertSessions(listOf(persisted)) }
                                }
                                if (hasProjectIdField && cleanProjectId != null && updatedSnap.projects.none { it.id == cleanProjectId }) {
                                    refreshProjects()
                                }
                            }
                        }
                    }
                    "session.deleted" -> {
                        val del = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement<SessionDeletedPayload>(it) }.getOrNull()
                        }
                        val deletedIds = del?.deletedSessionIds?.ifEmpty {
                            listOfNotNull(del.sessionId.takeIf { it.isNotBlank() })
                        } ?: listOfNotNull(frame.sessionId?.takeIf { it.isNotBlank() })
                        if (deletedIds.isNotEmpty()) {
                            scope.launch { applyDeletedSessions(deletedIds) }
                        }
                    }
                    "command.progress" -> {
                        val prog = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement<CommandProgressPayload>(it) }.getOrNull()
                        }
                        if (prog != null && prog.commandId.isNotBlank()) {
                            val targetSid = prog.sessionId.ifBlank { frame.sessionId.orEmpty() }
                            upsertCommandEntry(
                                CommandTimelineEntry(
                                    commandId = prog.commandId,
                                    sessionId = targetSid,
                                    command = prog.command,
                                    operationId = prog.operationId,
                                    inProgress = true,
                                    progressMessage = prog.message,
                                    createdAtMs = nowMs(),
                                ),
                            )
                        }
                    }
                    "command.result" -> {
                        val res = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement<CommandResponsePayload>(it) }.getOrNull()
                        }
                        if (res != null && res.commandId.isNotBlank()) {
                            val targetSid = res.sessionId.ifBlank { frame.sessionId.orEmpty() }
                            upsertCommandEntry(res.toTimelineEntry(targetSid, inProgress = false, createdAtMs = nowMs()))
                            if (isStaffCommandPayload(res)) {
                                refreshTeamGroups()
                            }
                            val switchId = res.switchSessionId?.takeIf { it.isNotBlank() }
                            if (switchId != null && isCurrent) {
                                switchToSessionId(switchId)
                            }
                        }
                    }
                    "message.completed", "turn.completed", "turn.failed", "turn.cancelled" -> {
                        if (isCurrent) {
                            flushPendingStreamingDelta()
                        }
                        realtime.flushCursorAsync(scope)
                        val completedSessionId = frame.sessionId?.takeIf { it.isNotBlank() } ?: _state.value.activeSessionId
                        val sessionMissingFromDrawer = completedSessionId.isNotBlank() &&
                            _state.value.sessions.none { it.id == completedSessionId }
                        if (!isCurrent) {
                            _state.update { it.withTurnRunning(completedSessionId, false) }
                        }
                        if (isCurrent) {
                            val activeSid = _state.value.activeSessionId
                            _state.update {
                                it.withTurnRunning(activeSid, false).copy(streamRefreshError = null)
                            }
                            scope.launch {
                                val ok = refreshSessionEvents(activeSid)
                                if (ok) {
                                    _state.update { st ->
                                        if (st.activeSessionId != activeSid || st.turnRunning) {
                                            st
                                        } else {
                                            st.copy(
                                                streamingBuffer = "",
                                                activeToolSteps = emptyList(),
                                                streamRefreshError = null,
                                            )
                                        }
                                    }
                                } else {
                                    _state.update { st ->
                                        if (st.activeSessionId != activeSid || st.turnRunning) {
                                            st
                                        } else {
                                            st.copy(
                                                streamRefreshError = "Unable to sync latest messages. Tap to retry.",
                                            )
                                        }
                                    }
                                }
                                if (sessionMissingFromDrawer) {
                                    scheduleSessionsRefresh(paired)
                                }
                            }
                        } else if (sessionMissingFromDrawer) {
                            scheduleSessionsRefresh(paired)
                        }
                    }
                }
            }
            "approval" -> {
                handleApprovalHubFrame(paired, frame)
            }
            "audio" -> {
                handleAudioHubFrame(frame)
            }
            "activity" -> {
                handleActivityHubFrame(frame)
            }
            "node" -> {
                handleNodeHubFrame(paired, frame)
            }
            "canvas" -> {
                when (frame.type) {
                    "canvas.panel.upserted" -> {
                        val payload = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement<CanvasPanelUpsertedPayload>(it) }.getOrNull()
                        }
                        if (payload != null) {
                            _state.update { st ->
                                val nextPanels = upsertPanel(st.canvasPanels, payload.panel)
                                val nextInspecting = if (
                                    st.inspectingCanvasPanelId == payload.panel.id &&
                                    payload.panel.status.equals("dismissed", ignoreCase = true)
                                ) {
                                    null
                                } else {
                                    st.inspectingCanvasPanelId
                                }
                                st.copy(
                                    canvasPanels = nextPanels,
                                    inspectingCanvasPanelId = nextInspecting,
                                )
                            }
                            if (payload.panel.id == "pnl_smarthome_status") {
                                scheduleSmartHomeCanvasRefresh()
                            }
                        }
                    }
                    "canvas.interaction.recorded" -> {
                        val payload = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement<CanvasInteractionRecordedPayload>(it) }.getOrNull()
                        }
                        if (payload != null && payload.submittedTurn && payload.sessionId.isNotBlank()) {
                            _state.update { st -> st.withTurnRunning(payload.sessionId, true) }
                        }
                    }
                    "canvas.panel.dismissed" -> {
                        val payload = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement<CanvasPanelDismissedPayload>(it) }.getOrNull()
                        }
                        if (payload != null && payload.panelId.isNotBlank()) {
                            _state.update { st ->
                                val nextPanels = dismissPanel(st.canvasPanels, payload.panelId, payload.version)
                                val removed = nextPanels.none { it.id == payload.panelId }
                                val nextInspecting = if (removed && st.inspectingCanvasPanelId == payload.panelId) {
                                    null
                                } else {
                                    st.inspectingCanvasPanelId
                                }
                                st.copy(
                                    canvasPanels = nextPanels,
                                    inspectingCanvasPanelId = nextInspecting,
                                )
                            }
                        }
                    }
                }
            }
            "desktop" -> {
                when (frame.type) {
                    "desktop.preview.frame" -> {
                        val preview = parseDesktopPreviewFrame(frame.payload)
                        if (preview != null) {
                            _state.update { st ->
                                st.copy(astralRemote = st.astralRemote.copy(latestPreview = preview))
                            }
                        }
                    }
                    "desktop.session.state" -> {
                        val payload = frame.payload?.let {
                            runCatching {
                                AuraWireJson.decodeFromJsonElement(DesktopSessionStatePayload.serializer(), it)
                            }.getOrNull()
                        }
                        if (payload != null && payload.sessionId.isNotBlank()) {
                            _state.update { st ->
                                val updatedSessions = st.astralRemote.sessions.map { sess ->
                                    if (sess.id == payload.sessionId) sess.copy(state = payload.state) else sess
                                }
                                st.copy(astralRemote = st.astralRemote.copy(sessions = updatedSessions))
                            }
                            if (_state.value.route == AppRoute.ASTRAL_REMOTE || _state.value.route == AppRoute.WORKSPACE_HUB) {
                                refreshAstralRemote()
                            }
                        }
                    }
                }
            }
        }
    }

    private fun handleAudioHubFrame(frame: HubFrame) {
        when (frame.type) {
            "talk.started" -> {
                val payload = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<TalkStartedPayload>(it) }.getOrNull()
                } ?: return
                talkStartInFlight = false
                assistantTranscriptGenerationId = -1L
                talkGenerationGate.onSessionStarted(payload.generationId)
                val negotiatedMode = when (payload.mode.trim().lowercase()) {
                    "two_way" -> TalkMode.TWO_WAY
                    else -> TalkMode.ON_DEVICE
                }
                val effStt = TalkBackend.fromWire(payload.effectiveStt)
                val effTts = TalkBackend.fromWire(payload.effectiveTts)

                _state.update { st ->
                    val notice = when {
                        st.talk.requestedMode == TalkMode.TWO_WAY && effStt == TalkBackend.DEVICE ->
                            "Server speech unavailable — using on-device recognition"
                        st.talkPreferences.ttsMode == TalkTtsMode.SERVER && effTts == TalkBackend.DEVICE ->
                            "Server voice unavailable — using device voice"
                        else -> null
                    }
                    val nextPhase = when {
                        st.talk.muted -> TalkPhase.MUTED
                        st.talk.standby -> TalkPhase.STANDBY
                        else -> TalkPhase.LISTENING
                    }
                    st.copy(
                        talk = st.talk.copy(
                            active = true,
                            talkId = payload.talkId,
                            sessionId = payload.sessionId.ifBlank { st.talk.sessionId.ifBlank { st.activeSessionId } },
                            negotiatedMode = negotiatedMode,
                            effectiveStt = effStt,
                            effectiveTts = effTts,
                            generationId = payload.generationId.coerceAtLeast(1L),
                            phase = nextPhase,
                            deviceTtsSpeaking = false,
                            serverSpeechDone = false,
                            pendingTtsUtterances = 0,
                            lastError = null,
                            fallbackNotice = notice,
                            visionActive = payload.visionActive,
                            visionSource = if (payload.visionActive) st.talk.visionSource else TalkVisionSource.NONE,
                            visionTainted = st.talk.visionTainted || payload.visionActive,
                            terminatedReason = null,
                            terminatedMessage = null,
                        ),
                    )
                }
            }

            "talk.state" -> {
                val payload = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<TalkStatePayload>(it) }.getOrNull()
                } ?: return
                val curTalk = _state.value.talk
                if (curTalk.talkId.isNotBlank() && payload.talkId.isNotBlank() && payload.talkId != curTalk.talkId) {
                    return
                }
                if (payload.generationId > 0L && !talkGenerationGate.accept(payload.generationId)) {
                    return
                }
                val serverPhase = TalkPhase.fromWire(payload.state)
                if (serverPhase == TalkPhase.ENDED) {
                    stopLocalSpeechPlayback()
                    _talkMicRmsFlow.value = 0f
                    _talkPlaybackRmsFlow.value = 0f
                    talkGenerationGate.reset(0L)
                    talkStartInFlight = false
                    assistantTranscriptGenerationId = -1L
                    _state.update { st ->
                        st.copy(
                            talk = st.talk.copy(
                                active = false,
                                phase = TalkPhase.ENDED,
                                workRunning = false,
                                activeTool = "",
                                deviceTtsSpeaking = false,
                                serverSpeechDone = false,
                                pendingTtsUtterances = 0,
                                playbackRms = 0f,
                            ),
                        )
                    }
                    return
                }

                _state.update { st ->
                    val isNewGeneration = payload.generationId > st.talk.generationId
                    val resetTtsTracking = isNewGeneration && st.talk.pendingTtsUtterances == 0
                    val nextServerSpeechDone = if (resetTtsTracking) false else st.talk.serverSpeechDone
                    val nextDeviceTtsSpeaking = if (resetTtsTracking) false else st.talk.deviceTtsSpeaking
                    val effectivePhase = when {
                        st.talk.muted && serverPhase != TalkPhase.SPEAKING -> TalkPhase.MUTED
                        st.talk.standby && serverPhase == TalkPhase.LISTENING -> TalkPhase.STANDBY
                        serverPhase == TalkPhase.LISTENING && nextDeviceTtsSpeaking -> TalkPhase.SPEAKING
                        else -> serverPhase
                    }
                    st.copy(
                        talk = st.talk.copy(
                            generationId = if (payload.generationId > 0L) payload.generationId else st.talk.generationId,
                            phase = effectivePhase,
                            activeTool = payload.activeTool,
                            workRunning = payload.workRunning,
                            deviceTtsSpeaking = nextDeviceTtsSpeaking,
                            serverSpeechDone = nextServerSpeechDone,
                            playbackRms = if (effectivePhase != TalkPhase.SPEAKING) 0f else st.talk.playbackRms,
                        ),
                    )
                }
            }

            "talk.transcript" -> {
                val payload = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<TalkTranscriptPayload>(it) }.getOrNull()
                } ?: return
                val curTalk = _state.value.talk
                if (curTalk.talkId.isNotBlank() && payload.talkId.isNotBlank() && payload.talkId != curTalk.talkId) {
                    return
                }
                val role = payload.role.trim().lowercase()
                if (role == "assistant" && payload.generationId > 0L && !talkGenerationGate.accept(payload.generationId)) {
                    return
                }
                val cleanText = payload.text.trim()
                if (cleanText.isEmpty()) return

                if (role == "assistant" && payload.generationId > 0L) {
                    assistantTranscriptGenerationId = payload.generationId
                }

                _state.update { st ->
                    if (role == "assistant") {
                        if (payload.final) {
                            val entry = TalkCaptionEntry(
                                id = "cap_${++captionSeq}",
                                role = "assistant",
                                text = cleanText,
                                final = true,
                                generationId = payload.generationId,
                            )
                            st.copy(
                                voiceTranscriptAura = cleanText,
                                talk = st.talk.copy(
                                    partialAssistantText = "",
                                    captions = appendCaptionBounded(st.talk.captions, entry),
                                ),
                            )
                        } else {
                            st.copy(
                                voiceTranscriptAura = cleanText,
                                talk = st.talk.copy(partialAssistantText = cleanText),
                            )
                        }
                    } else {
                        if (payload.final) {
                            val entry = TalkCaptionEntry(
                                id = "cap_${++captionSeq}",
                                role = "user",
                                text = cleanText,
                                final = true,
                                generationId = payload.generationId,
                            )
                            st.copy(
                                voiceTranscriptUser = cleanText,
                                talk = st.talk.copy(
                                    partialUserText = "",
                                    captions = appendCaptionBounded(st.talk.captions, entry),
                                ),
                            )
                        } else {
                            st.copy(
                                voiceTranscriptUser = cleanText,
                                talk = st.talk.copy(partialUserText = cleanText),
                            )
                        }
                    }
                }
            }

            "talk.speak_text" -> {
                val payload = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<TalkSpeakTextPayload>(it) }.getOrNull()
                } ?: return
                val curTalk = _state.value.talk
                if (!curTalk.active || curTalk.standby) return
                if (curTalk.talkId.isNotBlank() && payload.talkId.isNotBlank() && payload.talkId != curTalk.talkId) {
                    return
                }
                if (!talkGenerationGate.accept(payload.generationId)) {
                    return
                }
                val chunkText = payload.text.trim()
                val genId = payload.generationId
                val hasCanonicalTranscript = assistantTranscriptGenerationId == genId && genId > 0L
                if (chunkText.isNotEmpty()) {
                    _state.update { st ->
                        val isNewGen = genId > st.talk.generationId
                        val basePending = if (isNewGen) 0 else st.talk.pendingTtsUtterances
                        val baseServerDone = if (isNewGen) false else st.talk.serverSpeechDone
                        val nextPending = basePending + 1
                        val nextServerDone = baseServerDone || payload.final
                        val nextPartial = if (hasCanonicalTranscript) {
                            st.talk.partialAssistantText
                        } else if (st.talk.partialAssistantText.isBlank() || isNewGen) {
                            chunkText
                        } else {
                            "${st.talk.partialAssistantText} $chunkText"
                        }
                        val nextVoiceTranscript = if (hasCanonicalTranscript) st.voiceTranscriptAura else nextPartial
                        st.copy(
                            voiceTranscriptAura = nextVoiceTranscript,
                            talk = st.talk.copy(
                                generationId = maxOf(st.talk.generationId, genId),
                                phase = TalkPhase.SPEAKING,
                                deviceTtsSpeaking = true,
                                serverSpeechDone = nextServerDone,
                                pendingTtsUtterances = nextPending,
                                partialAssistantText = nextPartial,
                            ),
                        )
                    }
                    deviceSpeechSynthesizer.enqueueChunk(
                        generationId = genId,
                        seq = payload.seq,
                        text = chunkText,
                        languageHint = _state.value.talkPreferences.language,
                        final = payload.final,
                        onStart = {
                            if (talkGenerationGate.currentGenerationId == genId && talkGenerationGate.isBinaryPlaybackAllowed()) {
                                _state.update { st ->
                                    if (!st.talk.active || st.talk.generationId != genId) {
                                        st
                                    } else {
                                        st.copy(
                                            talk = st.talk.copy(
                                                phase = TalkPhase.SPEAKING,
                                                deviceTtsSpeaking = true,
                                            ),
                                        )
                                    }
                                }
                            }
                        },
                        onDone = { _ ->
                            if (talkGenerationGate.currentGenerationId == genId) {
                                _state.update { st ->
                                    if (!st.talk.active || st.talk.generationId != genId) {
                                        st
                                    } else {
                                        val remaining = (st.talk.pendingTtsUtterances - 1).coerceAtLeast(0)
                                        val finished = st.talk.serverSpeechDone && remaining == 0
                                        val nextTalk = st.talk.copy(
                                            pendingTtsUtterances = remaining,
                                            deviceTtsSpeaking = !finished,
                                            playbackRms = if (finished) 0f else st.talk.playbackRms,
                                        )
                                        st.copy(
                                            talk = if (finished) {
                                                nextTalk.copy(phase = resolveIdleOrActivePhase(nextTalk))
                                            } else {
                                                nextTalk
                                            },
                                        )
                                    }
                                }
                            }
                        },
                    )
                } else if (payload.final) {
                    _state.update { st ->
                        if (!st.talk.active) return@update st
                        val isNewGen = genId > st.talk.generationId
                        val currentPending = if (isNewGen) 0 else st.talk.pendingTtsUtterances
                        val finished = currentPending == 0
                        val nextTalk = st.talk.copy(
                            generationId = maxOf(st.talk.generationId, genId),
                            serverSpeechDone = true,
                            pendingTtsUtterances = currentPending,
                            deviceTtsSpeaking = !finished,
                            playbackRms = if (finished) 0f else st.talk.playbackRms,
                        )
                        st.copy(
                            talk = if (finished) {
                                nextTalk.copy(phase = resolveIdleOrActivePhase(nextTalk))
                            } else {
                                nextTalk
                            },
                        )
                    }
                }
            }

            "talk.audio_end" -> {
                val payload = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<TalkAudioEndPayload>(it) }.getOrNull()
                } ?: return
                val curTalk = _state.value.talk
                if (curTalk.talkId.isNotBlank() && payload.talkId.isNotBlank() && payload.talkId != curTalk.talkId) {
                    return
                }
                if (payload.generationId > 0L && !talkGenerationGate.accept(payload.generationId)) {
                    return
                }
                _talkPlaybackRmsFlow.value = 0f
                _state.update { st ->
                    if (!st.talk.active) return@update st
                    val finished = st.talk.pendingTtsUtterances == 0
                    val nextTalk = st.talk.copy(
                        serverSpeechDone = true,
                        deviceTtsSpeaking = !finished,
                        playbackRms = 0f,
                    )
                    st.copy(
                        talk = if (finished) {
                            nextTalk.copy(phase = resolveIdleOrActivePhase(nextTalk))
                        } else {
                            nextTalk
                        },
                    )
                }
            }

            "talk.worker_status" -> {
                val payload = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<TalkWorkerStatusPayload>(it) }.getOrNull()
                } ?: return
                val curTalk = _state.value.talk
                if (curTalk.talkId.isNotBlank() && payload.talkId.isNotBlank() && payload.talkId != curTalk.talkId) {
                    return
                }
                if (payload.callId.isBlank()) return
                val terminal = payload.state.lowercase() in setOf("completed", "failed", "cancelled")
                _state.update { st ->
                    val existing = st.talk.activeWorkers.filterNot { it.callId == payload.callId }
                    val nextWorkers = if (terminal) {
                        existing
                    } else {
                        existing + TalkWorkerEntry(
                            callId = payload.callId,
                            generationId = payload.generationId,
                            toolName = payload.toolName,
                            state = payload.state,
                            summary = payload.summary,
                        )
                    }
                    st.copy(
                        talk = st.talk.copy(
                            activeWorkers = nextWorkers,
                            workRunning = nextWorkers.isNotEmpty() || st.talk.workRunning && !terminal,
                        ),
                    )
                }
            }

            "talk.terminated" -> {
                val payload = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<TalkTerminatedPayload>(it) }.getOrNull()
                } ?: return
                val curTalk = _state.value.talk
                if (curTalk.talkId.isNotBlank() && payload.talkId.isNotBlank() && payload.talkId != curTalk.talkId) {
                    return
                }
                stopLocalSpeechPlayback()
                val msg = payload.message.ifBlank {
                    when (payload.reason.lowercase()) {
                        "budget_exceeded" -> "Talk session ended: budget limit reached."
                        "session_duration_exceeded" -> "Talk session ended: maximum session duration reached."
                        else -> "Talk session terminated (${payload.reason})."
                    }
                }
                _state.update { st ->
                    st.copy(
                        talk = st.talk.copy(
                            active = false,
                            phase = TalkPhase.ENDED,
                            visionActive = false,
                            visionSource = TalkVisionSource.NONE,
                            activeWorkers = emptyList(),
                            terminatedReason = payload.reason,
                            terminatedMessage = msg,
                            lastError = msg,
                        ),
                    )
                }
            }

            "talk.error" -> {
                val payload = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<TalkErrorPayload>(it) }.getOrNull()
                } ?: return
                val curTalk = _state.value.talk
                if (curTalk.talkId.isNotBlank() && payload.talkId.isNotBlank() && payload.talkId != curTalk.talkId) {
                    return
                }
                val errorCode = payload.code.trim().lowercase()
                if (errorCode in setOf("vision_not_enabled", "capability_denied", "vision_rate_limited", "vision_invalid")) {
                    videoRateLimiter.reset()
                    val msg = payload.message.ifBlank { "Live vision is unavailable on this server." }
                    _state.update { st ->
                        st.copy(
                            talk = st.talk.copy(
                                visionActive = false,
                                visionSource = TalkVisionSource.NONE,
                                lastError = msg,
                            ),
                            toastMessage = msg,
                            toastIsError = true,
                        )
                    }
                    return
                }
                when (payload.fallback.trim().lowercase()) {
                    "device_tts" -> {
                        _state.update { st ->
                            st.copy(
                                talk = st.talk.copy(
                                    effectiveTts = TalkBackend.DEVICE,
                                    fallbackNotice = payload.message.ifBlank { "Switched to device voice" },
                                    lastError = null,
                                ),
                            )
                        }
                    }
                    "on_device" -> {
                        _state.update { st ->
                            st.copy(
                                talk = st.talk.copy(
                                    negotiatedMode = TalkMode.ON_DEVICE,
                                    effectiveStt = TalkBackend.DEVICE,
                                    fallbackNotice = payload.message.ifBlank { "Switched to on-device recognition" },
                                    lastError = null,
                                ),
                            )
                        }
                    }
                    "text_only" -> {
                        _state.update { st ->
                            st.copy(
                                talk = st.talk.copy(
                                    fallbackNotice = payload.message.ifBlank { "Audio output unavailable — captions only" },
                                    lastError = null,
                                ),
                            )
                        }
                    }
                    else -> {
                        val msg = payload.message.ifBlank { payload.code.ifBlank { "Talk error" } }
                        _state.update { st ->
                            st.copy(
                                talk = st.talk.copy(lastError = msg),
                                toastMessage = msg,
                            )
                        }
                    }
                }
            }

            "transcript" -> {
                val tr = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<TranscriptPayload>(it) }.getOrNull()
                }
                if (tr != null && tr.text.isNotBlank()) {
                    _state.update { st ->
                        st.copy(
                            voiceTranscriptUser = tr.text,
                            talk = if (st.talk.active) st.talk.copy(partialUserText = tr.text) else st.talk,
                        )
                    }
                }
            }
        }
    }

    fun refreshNodeCapabilities() {
        val paired = _state.value.paired ?: return
        scope.launch {
            runCatching {
                api.getNodeCapabilities(paired.baseUrl, paired.credential)
            }.onSuccess { resp ->
                _state.update { st ->
                    st.copy(nodeUiState = st.nodeUiState.copy(deviceId = resp.deviceId, capabilities = resp.capabilities, errorMessage = null))
                }
            }.onFailure { err ->
                if (err is CancellationException) throw err
                _state.update { st ->
                    st.copy(nodeUiState = st.nodeUiState.copy(errorMessage = err.message ?: "Failed to load capabilities"))
                }
            }
        }
    }

    fun refreshNodeAudit(limit: Int = 50) {
        val paired = _state.value.paired ?: return
        scope.launch {
            runCatching {
                api.getNodeAudit(paired.baseUrl, paired.credential, limit = limit)
            }.onSuccess { resp ->
                _state.update { st ->
                    st.copy(nodeUiState = st.nodeUiState.copy(auditEntries = resp.entries, errorMessage = null))
                }
            }.onFailure { err ->
                if (err is CancellationException) throw err
                val message = err.message ?: "Failed to load device audit log"
                _state.update { st ->
                    st.copy(nodeUiState = st.nodeUiState.copy(errorMessage = message))
                }
                showToast(message, isError = true)
            }
        }
    }

    fun requestEnableNodeCapability(capabilityId: String, policy: String?) {
        val paired = _state.value.paired ?: return
        val effectivePolicy = if (capabilityId == "messages.send") "ask_each_time" else policy
        scope.launch {
            runCatching {
                api.enableNodeCapability(
                    paired.baseUrl,
                    paired.credential,
                    capabilityId,
                    dev.aura.mobile.protocol.NodeCapabilityEnableRequest(policy = effectivePolicy),
                )
            }.onSuccess { resp ->
                _state.update { st ->
                    val updated = st.nodeUiState.capabilities.map { cap ->
                        if (cap.capabilityId == capabilityId) {
                            cap.copy(policy = resp.policy, pendingApprovalTokenId = resp.approvalTokenId)
                        } else {
                            cap
                        }
                    }
                    st.copy(nodeUiState = st.nodeUiState.copy(capabilities = updated, pendingBiometricTokenId = resp.approvalTokenId, errorMessage = null))
                }
            }.onFailure { err ->
                if (err is CancellationException) throw err
                val message = err.message ?: "Failed to enable capability"
                _state.update { st ->
                    st.copy(nodeUiState = st.nodeUiState.copy(errorMessage = message))
                }
                showToast(message, isError = true)
            }
        }
    }

    fun disableNodeCapability(capabilityId: String) {
        val paired = _state.value.paired ?: return
        scope.launch {
            runCatching {
                api.disableNodeCapability(paired.baseUrl, paired.credential, capabilityId)
            }.onSuccess {
                _state.update { st ->
                    val updated = st.nodeUiState.capabilities.map { cap ->
                        if (cap.capabilityId == capabilityId) {
                            cap.copy(ownerEnabled = false, pendingApprovalTokenId = "")
                        } else {
                            cap
                        }
                    }
                    st.copy(nodeUiState = st.nodeUiState.copy(capabilities = updated, errorMessage = null))
                }
            }.onFailure { err ->
                if (err is CancellationException) throw err
                val message = err.message ?: "Failed to disable capability"
                _state.update { st ->
                    st.copy(nodeUiState = st.nodeUiState.copy(errorMessage = message))
                }
                showToast(message, isError = true)
            }
        }
    }

    fun setTierHint(tierHint: String?) {
        val normalized = tierHint?.trim()?.lowercase()?.takeIf { it == "fast" || it == "deep" }
        _state.update { it.copy(selectedTierHint = normalized) }
    }

    fun selectSkill(skillName: String?) {
        val normalized = skillName?.trim()?.takeIf { it.isNotEmpty() }
        _state.update { it.copy(selectedSkill = normalized) }
    }

    fun loadAvailableSkills() {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(skillsLoading = true) }
            try {
                val input = buildJsonObject { put("state", "active") }
                when (val outcome = ops.execute("skills.list", input = input, sessionId = _state.value.activeSessionId)) {
                    is OperationExecuteOutcome.Completed -> {
                        val skills = OperationDataParser.parseSkills(outcome.result.data)
                        _state.update { it.copy(availableSkills = skills, skillsLoading = false) }
                    }
                    is OperationExecuteOutcome.Async -> {
                        _state.update { it.copy(skillsLoading = false) }
                    }
                }
            } catch (e: Exception) {
                _state.update { it.copy(skillsLoading = false) }
                showToast(e.message ?: "Failed to load skills", isError = true)
            }
        }
    }

    internal suspend fun refreshOperationsBadgeSummarySafe() {
        val ops = operationCoordinator ?: return
        try {
            val (handoffs, proposals, facts) = coroutineScope {
                val hDef = async { runCatching { ops.execute("handoff.list") }.getOrNull() }
                val pDef = async { runCatching { ops.execute("workflow.proposals") }.getOrNull() }
                val fDef = async {
                    runCatching { ops.execute("profile.review") }.getOrNull()
                }
                val h = (hDef.await() as? OperationExecuteOutcome.Completed)?.result?.data
                val p = (pDef.await() as? OperationExecuteOutcome.Completed)?.result?.data
                val f = (fDef.await() as? OperationExecuteOutcome.Completed)?.result?.data
                Triple(
                    OperationDataParser.parseHandoffs(h),
                    OperationDataParser.parseWorkflowProposals(p),
                    OperationDataParser.parseProfileFacts(f),
                )
            }
            _state.update { st ->
                st.copy(
                    operationsHub = st.operationsHub.copy(
                        handoffs = handoffs,
                        workflowProposals = proposals,
                        profileFacts = facts,
                    ),
                )
            }
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
        }
    }

    fun refreshCommandCatalog() {
        scope.launch { refreshCommandCatalogSafe() }
    }

    internal suspend fun refreshCommandCatalogSafe() {
        val ops = operationCoordinator
        val cached = localStore.loadCommandCatalog()
        if (cached != null && _state.value.commandCatalog == null) {
            _state.update { it.copy(commandCatalog = cached.catalog) }
        }
        val paired = _state.value.paired ?: return
        try {
            val catalog = if (ops != null) {
                ops.refreshCommandCatalog()
            } else {
                when (val res = api.getCommandCatalog(paired.baseUrl, paired.credential, cached?.etag)) {
                    dev.aura.mobile.protocol.CommandCatalogFetchResult.NotModified -> cached?.catalog
                    is dev.aura.mobile.protocol.CommandCatalogFetchResult.Updated -> {
                        localStore.saveCommandCatalog(
                            dev.aura.mobile.protocol.CommandCatalogSnapshot(
                                etag = res.etag,
                                catalog = res.catalog,
                                updatedAtMs = nowMs(),
                            ),
                        )
                        res.catalog
                    }
                }
            }
            if (catalog != null) {
                _state.update { it.copy(commandCatalog = catalog) }
            }
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
        }
    }

    private suspend fun handleSendMessageOutcome(sessionId: String, outcome: SendMessageOutcome) {
        when (outcome) {
            is SendMessageOutcome.Turn -> {
                val targetSid = outcome.response.sessionId.ifBlank { sessionId }
                clearPendingStreamingDelta()
                _state.update {
                    it.copy(
                        activeSessionId = targetSid,
                        streamingBuffer = "",
                        streamRefreshError = null,
                        activeToolSteps = emptyList(),
                    ).withTurnRunning(targetSid, true)
                }
            }
            is SendMessageOutcome.Command -> {
                val targetSid = outcome.response.sessionId.ifBlank { sessionId }
                upsertCommandEntry(outcome.response.toTimelineEntry(targetSid, inProgress = false, createdAtMs = nowMs()))
                val switchId = outcome.response.switchSessionId?.takeIf { it.isNotBlank() }
                if (switchId != null) {
                    switchToSessionId(switchId)
                }
            }
            is SendMessageOutcome.CommandAsync -> {
                val targetSid = outcome.response.sessionId.ifBlank { sessionId }
                upsertCommandEntry(
                    outcome.response.toTimelineEntry(targetSid, inProgress = true, createdAtMs = nowMs())
                        .copy(progressMessage = "Running…"),
                )
            }
        }
    }

    private fun switchToSessionId(targetSessionId: String) {
        clearPendingStreamingDelta()
        scope.launch {
            val existing = _state.value.sessions.firstOrNull { it.id == targetSessionId }
            val cached = localStore.listEvents(targetSessionId)
            val queued = localStore.listOutboxForSession(targetSessionId)
            val seeded = seedCachedEventWindow(targetSessionId, cached)
            _state.update {
                val nextHasMore = seeded.hasMoreBefore?.let { hasMore ->
                    it.sessionHasMoreBefore + (targetSessionId to hasMore)
                } ?: it.sessionHasMoreBefore
                it.copy(
                    route = AppRoute.CHAT,
                    activeSessionId = targetSessionId,
                    activePersona = existing?.agentId?.ifBlank { it.activePersona } ?: it.activePersona,
                    activeSessionOrigin = existing?.origin?.ifBlank { "app" } ?: "app",
                    activeSessionTainted = existing?.tainted ?: false,
                    deliveryMode = existing?.deliveryMode?.ifBlank { it.defaultDeliveryMode.ifBlank { "queue" } }
                        ?: it.defaultDeliveryMode.ifBlank { "queue" },
                    deliveryModeOverride = existing?.deliveryModeOverride?.trim()?.lowercase()?.takeIf { m -> m.isNotBlank() },
                    events = seeded.events,
                    sessionHasMoreBefore = nextHasMore,
                    outbox = queued,
                    streamingBuffer = "",
                    streamRefreshError = null,
                    activeToolSteps = emptyList(),
                    toastMessage = "Switched session",
                )
            }
            refreshSessionEvents(targetSessionId)
            _state.value.paired?.let { refreshSessionsAndApprovals(it) }
        }
    }

    private suspend fun appendCommandEntry(entry: CommandTimelineEntry) = upsertCommandEntry(entry)

    private suspend fun resolveCommandAnchorSequence(sessionId: String): Long? {
        val localMax = localStore.latestEventSequence(sessionId)
        val st = _state.value
        val activeMax = if (st.activeSessionId == sessionId) {
            st.events.maxOfOrNull { it.sequence } ?: 0L
        } else {
            0L
        }
        val knownMax = maxOf(localMax, activeMax)
        if (knownMax > 0L) return knownMax
        return if (st.activeSessionId == sessionId && st.loadingSessionId != sessionId) {
            0L
        } else {
            null
        }
    }

    private fun anchorUnpositionedCommands(
        entriesBySession: Map<String, List<CommandTimelineEntry>>,
        sessionId: String,
        anchorSequence: Long,
    ): Map<String, List<CommandTimelineEntry>> {
        val entries = entriesBySession[sessionId] ?: return entriesBySession
        if (entries.none { it.afterSequence == null }) return entriesBySession
        val nextMap = LinkedHashMap<String, List<CommandTimelineEntry>>(entriesBySession)
        nextMap[sessionId] = entries.map { entry ->
            if (entry.afterSequence == null) entry.copy(afterSequence = anchorSequence) else entry
        }
        return nextMap
    }

    private suspend fun upsertCommandEntry(entry: CommandTimelineEntry) {
        val sid = entry.sessionId.ifBlank { _state.value.activeSessionId }
        if (sid.isBlank()) return
        val existingAnchor = _state.value.commandEntriesBySession[sid]
            ?.firstOrNull { it.commandId == entry.commandId }
            ?.afterSequence
        val resolvedAnchor = existingAnchor ?: entry.afterSequence ?: resolveCommandAnchorSequence(sid)
        _state.update { st ->
            val current = st.commandEntriesBySession[sid].orEmpty().toMutableList()
            val idx = current.indexOfFirst { it.commandId == entry.commandId }
            if (idx >= 0) {
                val prev = current[idx]
                val anchor = prev.afterSequence ?: resolvedAnchor
                current[idx] = if (entry.inProgress && !prev.inProgress) {
                    prev.copy(afterSequence = anchor)
                } else {
                    entry.copy(
                        createdAtMs = if (prev.createdAtMs > 0L) prev.createdAtMs else entry.createdAtMs,
                        afterSequence = anchor,
                    )
                }
            } else {
                current.add(entry.copy(afterSequence = resolvedAnchor))
            }
            val bounded = if (current.size > 50) current.takeLast(50) else current
            val nextMap = LinkedHashMap<String, List<CommandTimelineEntry>>(st.commandEntriesBySession)
            nextMap[sid] = bounded
            st.copy(commandEntriesBySession = nextMap)
        }
    }

    private fun CommandResponsePayload.toTimelineEntry(
        targetSessionId: String,
        inProgress: Boolean,
        createdAtMs: Long,
    ): CommandTimelineEntry = CommandTimelineEntry(
        commandId = commandId.ifBlank { "cmd_$createdAtMs" },
        sessionId = targetSessionId,
        command = command,
        operationId = operationId,
        lines = lines,
        code = code,
        diagnostic = diagnostic,
        inProgress = inProgress,
        confirmationRequired = confirmationRequired,
        unlockRequired = unlockRequired,
        requestDigest = requestDigest,
        previewDigest = previewDigest,
        operationInput = operationInput,
        untrustedOutput = untrustedOutput,
        teamGroupId = extractCommandDelegatedGroupId(this),
        createdAtMs = createdAtMs,
    )

    fun openOperationsHub(tab: OperationsHubTab = _state.value.operationsHub.activeTab) {
        _state.update {
            it.copy(
                route = AppRoute.OPERATIONS,
                operationsHub = it.operationsHub.copy(activeTab = tab),
            )
        }
        refreshOperationsHub(tab)
    }

    fun selectOperationsTab(tab: OperationsHubTab) {
        if (tab != OperationsHubTab.SCHEDULES) {
            stopCronRunPolling()
        }
        _state.update { it.copy(operationsHub = it.operationsHub.copy(activeTab = tab)) }
        refreshOperationsHub(tab)
    }

    private fun asyncOutcomeMessage(outcome: OperationExecuteOutcome.Async, fallback: String): String =
        outcome.accepted.lines.firstOrNull { it.isNotBlank() }?.trim() ?: fallback

    fun refreshOperationsHub(tab: OperationsHubTab = _state.value.operationsHub.activeTab) {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(operationsHub = it.operationsHub.copy(loading = true, error = null)) }
            try {
                when (tab) {
                    OperationsHubTab.HANDOFFS -> {
                        when (val res = ops.execute("handoff.list")) {
                            is OperationExecuteOutcome.Completed -> {
                                val items = OperationDataParser.parseHandoffs(res.result.data)
                                _state.update { it.copy(operationsHub = it.operationsHub.copy(handoffs = items)) }
                            }
                            is OperationExecuteOutcome.Async -> {
                                showToast(asyncOutcomeMessage(res, "Handoff list request queued in background"))
                            }
                        }
                    }
                    OperationsHubTab.WORKFLOWS -> {
                        val (runs, proposals) = coroutineScope {
                            val rDef = async {
                                runCatching { ops.execute("workflow.runs") }.getOrNull()
                            }
                            val pDef = async {
                                runCatching { ops.execute("workflow.proposals") }.getOrNull()
                            }
                            val r = (rDef.await() as? OperationExecuteOutcome.Completed)?.result?.data
                            val p = (pDef.await() as? OperationExecuteOutcome.Completed)?.result?.data
                            OperationDataParser.parseWorkflowRuns(r) to OperationDataParser.parseWorkflowProposals(p)
                        }
                        _state.update {
                            it.copy(
                                operationsHub = it.operationsHub.copy(
                                    workflowRuns = runs,
                                    workflowProposals = proposals,
                                ),
                            )
                        }
                    }
                    OperationsHubTab.SCHEDULES -> {
                        when (val res = ops.execute("cron.list")) {
                            is OperationExecuteOutcome.Completed -> {
                                val jobs = OperationDataParser.parseCronJobs(res.result.data)
                                val validIds = jobs.map { it.id }.toSet()
                                val expandedIds = _state.value.operationsHub.expandedCronJobIds.intersect(validIds)
                                _state.update {
                                    it.copy(
                                        operationsHub = it.operationsHub.copy(
                                            cronJobs = jobs,
                                            expandedCronJobIds = expandedIds,
                                        ),
                                    )
                                }
                                coroutineScope {
                                    expandedIds.map { expandedJobId ->
                                        async { fetchCronRunsSnapshot(ops, expandedJobId) }
                                    }.awaitAll()
                                }
                            }
                            is OperationExecuteOutcome.Async -> {
                                showToast(asyncOutcomeMessage(res, "Schedule list request queued in background"))
                            }
                        }
                    }
                    OperationsHubTab.GOALS -> {
                        when (val res = ops.execute("goals.list")) {
                            is OperationExecuteOutcome.Completed -> {
                                val items = OperationDataParser.parseGoals(res.result.data)
                                _state.update { it.copy(operationsHub = it.operationsHub.copy(goals = items)) }
                            }
                            is OperationExecuteOutcome.Async -> {
                                showToast(asyncOutcomeMessage(res, "Goals list request queued in background"))
                            }
                        }
                    }
                    OperationsHubTab.MEMORY_VAULT -> {
                        val res = runCatching { ops.execute("profile.review") }.getOrElse { ops.execute("profile.list") }
                        val facts = when (res) {
                            is OperationExecuteOutcome.Completed -> OperationDataParser.parseProfileFacts(res.result.data)
                            is OperationExecuteOutcome.Async -> {
                                showToast(asyncOutcomeMessage(res, "Profile refresh queued in background"))
                                _state.value.operationsHub.profileFacts
                            }
                        }
                        _state.update { it.copy(operationsHub = it.operationsHub.copy(profileFacts = facts)) }
                    }
                    OperationsHubTab.ACTIVE_NODES -> {
                        refreshNodeTargets()
                    }
                    OperationsHubTab.HEALTH_EVOLUTION -> {
                        Unit
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _state.update {
                    it.copy(operationsHub = it.operationsHub.copy(error = e.message ?: "Failed to load"))
                }
            } finally {
                _state.update { it.copy(operationsHub = it.operationsHub.copy(loading = false)) }
            }
        }
    }

    fun replyHandoff(session: String, message: String, onSuccess: () -> Unit = {}) {
        val clean = message.trim()
        if (session.isBlank() || clean.isEmpty()) return
        runSimpleHubAction(
            busyId = "handoff:$session",
            operationId = "handoff.reply",
            input = buildJsonObject {
                put("session", session)
                put("text", clean)
            },
            successToast = "Reply sent to handoff",
            refreshTarget = "operations:${OperationsHubTab.HANDOFFS.name}",
            onSuccess = onSuccess,
        )
    }

    fun releaseHandoff(session: String) {
        if (session.isBlank()) return
        runSimpleHubAction(
            busyId = "handoff:$session",
            operationId = "handoff.release",
            input = buildJsonObject { put("session", session) },
            successToast = "Handoff released",
            refreshTarget = "operations:${OperationsHubTab.HANDOFFS.name}",
        )
    }

    fun inspectWorkflowRun(runId: String) {
        loadOperationDetail(
            title = "Workflow Run",
            subtitle = runId,
            operationId = "workflow.inspect",
            input = buildJsonObject { put("run_id", runId) },
        )
    }

    fun cancelWorkflowRun(runId: String) {
        runSimpleHubAction(
            busyId = "wf:$runId",
            operationId = "workflow.cancel",
            input = buildJsonObject { put("run_id", runId) },
            successToast = "Workflow cancelled",
            refreshTarget = "operations:${OperationsHubTab.WORKFLOWS.name}",
        )
    }

    fun approveWorkflowRun(runId: String, stepHint: String = "") {
        val ops = operationCoordinator ?: return
        val knownStep = stepHint.trim()
        if (knownStep.isNotEmpty()) {
            openOperationConfirm(
                operationId = "workflow.approve",
                title = "Approve workflow step",
                input = buildJsonObject {
                    put("run_id", runId)
                    put("step", knownStep)
                },
                refreshTarget = "operations:${OperationsHubTab.WORKFLOWS.name}",
            )
            return
        }
        scope.launch {
            try {
                val inspected = ops.execute("workflow.inspect", input = buildJsonObject { put("run_id", runId) })
                val stepId = (inspected as? OperationExecuteOutcome.Completed)
                    ?.let { OperationDataParser.parseWaitingWorkflowStep(it.result.data) }
                    ?.takeIf { it.isNotBlank() }
                if (stepId == null) {
                    showToast("No waiting approval step found for run $runId", isError = true)
                    return@launch
                }
                openOperationConfirm(
                    operationId = "workflow.approve",
                    title = "Approve workflow step $stepId",
                    input = buildJsonObject {
                        put("run_id", runId)
                        put("step", stepId)
                    },
                    refreshTarget = "operations:${OperationsHubTab.WORKFLOWS.name}",
                )
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to inspect workflow run", isError = true)
            }
        }
    }

    fun showWorkflowProposal(proposalId: String) {
        loadOperationDetail(
            title = "Workflow Proposal",
            subtitle = proposalId,
            operationId = "workflow.proposal.show",
            input = buildJsonObject { put("id", proposalId) },
        )
    }

    fun approveWorkflowProposal(proposalId: String) {
        openOperationConfirm(
            operationId = "workflow.proposal.approve",
            title = "Approve workflow proposal",
            input = buildJsonObject { put("id", proposalId) },
            refreshTarget = "operations:${OperationsHubTab.WORKFLOWS.name}",
        )
    }

    fun rejectWorkflowProposal(proposalId: String) {
        runSimpleHubAction(
            busyId = "prop:$proposalId",
            operationId = "workflow.proposal.reject",
            input = buildJsonObject { put("id", proposalId) },
            successToast = "Proposal rejected",
            refreshTarget = "operations:${OperationsHubTab.WORKFLOWS.name}",
        )
    }

    fun toggleCronJobExpanded(jobId: String) {
        val trimmed = jobId.trim()
        if (trimmed.isEmpty()) return
        var expanding = false
        _state.update { st ->
            val current = st.operationsHub.expandedCronJobIds
            val next = if (trimmed in current) {
                current - trimmed
            } else {
                expanding = true
                current + trimmed
            }
            st.copy(operationsHub = st.operationsHub.copy(expandedCronJobIds = next))
        }
        if (expanding) {
            loadCronRuns(trimmed)
        } else if (_state.value.operationsHub.pollingCronJobId == trimmed) {
            stopCronRunPolling()
        }
    }

    fun loadCronRuns(jobId: String) {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(operationsHub = it.operationsHub.copy(loadingCronRunsJobId = jobId)) }
            try {
                when (val res = ops.execute("cron.runs", input = buildJsonObject { put("id", jobId) })) {
                    is OperationExecuteOutcome.Completed -> {
                        val runs = OperationDataParser.parseCronRuns(res.result.data)
                        _state.update { st ->
                            val next = LinkedHashMap(st.operationsHub.cronRunsByJobId)
                            next[jobId] = runs
                            st.copy(operationsHub = st.operationsHub.copy(cronRunsByJobId = next))
                        }
                    }
                    is OperationExecuteOutcome.Async -> {
                        showToast(asyncOutcomeMessage(res, "Run history request queued in background"))
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to load run history", isError = true)
            } finally {
                _state.update { st ->
                    if (st.operationsHub.loadingCronRunsJobId == jobId) {
                        st.copy(operationsHub = st.operationsHub.copy(loadingCronRunsJobId = null))
                    } else {
                        st
                    }
                }
            }
        }
    }

    private suspend fun fetchCronRunsSnapshot(ops: OperationCoordinator, jobId: String): List<CronRunItem>? {
        return when (val res = ops.execute("cron.runs", input = buildJsonObject { put("id", jobId) })) {
            is OperationExecuteOutcome.Completed -> {
                val runs = OperationDataParser.parseCronRuns(res.result.data)
                _state.update { st ->
                    val next = LinkedHashMap(st.operationsHub.cronRunsByJobId)
                    next[jobId] = runs
                    st.copy(operationsHub = st.operationsHub.copy(cronRunsByJobId = next))
                }
                runs
            }
            is OperationExecuteOutcome.Async -> null
        }
    }

    private fun stopCronRunPolling() {
        cronRunPollJob?.cancel()
        cronRunPollJob = null
        _state.update { st ->
            if (st.operationsHub.pollingCronJobId != null) {
                st.copy(operationsHub = st.operationsHub.copy(pollingCronJobId = null))
            } else {
                st
            }
        }
    }

    private fun startCronRunPolling(
        jobId: String,
        triggeredOccurrenceId: String?,
        previousRunIds: Set<String>,
    ) {
        val ops = operationCoordinator ?: return
        cronRunPollJob?.cancel()
        cronRunPollJob = scope.launch {
            _state.update { it.copy(operationsHub = it.operationsHub.copy(pollingCronJobId = jobId)) }
            try {
                val intervalMs = cronPollIntervalMs.coerceAtLeast(1L)
                val maxAttempts = (cronPollMaxDurationMs / intervalMs).coerceAtLeast(1L).toInt()
                for (attempt in 0..maxAttempts) {
                    val snap = _state.value
                    if (
                        snap.route != AppRoute.OPERATIONS ||
                        snap.operationsHub.activeTab != OperationsHubTab.SCHEDULES ||
                        jobId !in snap.operationsHub.expandedCronJobIds
                    ) {
                        break
                    }
                    val runs = try {
                        fetchCronRunsSnapshot(ops, jobId)
                    } catch (e: CancellationException) {
                        throw e
                    } catch (_: Exception) {
                        null
                    }
                    val targetRun = when {
                        runs == null -> null
                        !triggeredOccurrenceId.isNullOrBlank() -> runs.firstOrNull { it.id == triggeredOccurrenceId }
                        else -> runs.firstOrNull { it.id !in previousRunIds } ?: runs.firstOrNull()
                    }
                    if (targetRun != null && !targetRun.isInFlight) {
                        try {
                            val listRes = ops.execute("cron.list")
                            if (listRes is OperationExecuteOutcome.Completed) {
                                val jobs = OperationDataParser.parseCronJobs(listRes.result.data)
                                _state.update { st ->
                                    st.copy(operationsHub = st.operationsHub.copy(cronJobs = jobs))
                                }
                            }
                        } catch (e: CancellationException) {
                            throw e
                        } catch (_: Exception) {
                            Unit
                        }
                        break
                    }
                    if (attempt < maxAttempts) {
                        delay(intervalMs)
                    }
                }
            } finally {
                _state.update { st ->
                    if (st.operationsHub.pollingCronJobId == jobId) {
                        st.copy(operationsHub = st.operationsHub.copy(pollingCronJobId = null))
                    } else {
                        st
                    }
                }
            }
        }
    }

    fun pauseCronJob(jobId: String) {
        runSimpleHubAction(
            busyId = "cron:$jobId",
            operationId = "cron.pause",
            input = buildJsonObject { put("id", jobId) },
            successToast = "Schedule paused",
            refreshTarget = "operations:${OperationsHubTab.SCHEDULES.name}",
        )
    }

    fun resumeCronJob(jobId: String) {
        runSimpleHubAction(
            busyId = "cron:$jobId",
            operationId = "cron.resume",
            input = buildJsonObject { put("id", jobId) },
            successToast = "Schedule resumed",
            refreshTarget = "operations:${OperationsHubTab.SCHEDULES.name}",
        )
    }

    fun runCronJobNow(jobId: String) {
        val ops = operationCoordinator ?: return
        val previousRunIds = _state.value.operationsHub.cronRunsByJobId[jobId]?.map { it.id }?.toSet().orEmpty()
        scope.launch {
            _state.update {
                it.copy(
                    operationsHub = it.operationsHub.copy(
                        busyActionId = "cron:$jobId",
                        expandedCronJobIds = it.operationsHub.expandedCronJobIds + jobId,
                    ),
                )
            }
            var triggeredOccurrenceId: String? = null
            var triggered = false
            try {
                val res = ops.execute(
                    operationId = "cron.run-now",
                    input = buildJsonObject { put("id", jobId) },
                )
                if (res is OperationExecuteOutcome.Completed) {
                    triggeredOccurrenceId = OperationDataParser.parseTriggeredCronOccurrenceId(res.result.data)
                }
                triggered = true
                showToast("Schedule triggered")
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                showToast(e.message ?: "Action failed", isError = true)
            } finally {
                _state.update {
                    it.copy(operationsHub = it.operationsHub.copy(busyActionId = null))
                }
            }
            if (triggered) {
                startCronRunPolling(
                    jobId = jobId,
                    triggeredOccurrenceId = triggeredOccurrenceId,
                    previousRunIds = previousRunIds,
                )
            }
        }
    }

    fun confirmCronJob(jobId: String) {
        openOperationConfirm(
            operationId = "cron.confirm",
            title = "Confirm tainted schedule",
            input = buildJsonObject { put("id", jobId) },
            refreshTarget = "operations:${OperationsHubTab.SCHEDULES.name}",
        )
    }

    fun updateMemoryQuery(query: String) {
        _state.update { it.copy(operationsHub = it.operationsHub.copy(memoryQuery = query)) }
    }

    fun searchMemory(query: String = _state.value.operationsHub.memoryQuery) {
        val ops = operationCoordinator ?: return
        val clean = query.trim()
        scope.launch {
            _state.update { it.copy(operationsHub = it.operationsHub.copy(memoryQuery = query, memorySearching = true)) }
            try {
                val res = if (clean.isEmpty()) {
                    ops.execute("memory.inspect")
                } else {
                    ops.execute("memory.search", input = buildJsonObject { put("query", clean) })
                }
                when (res) {
                    is OperationExecuteOutcome.Completed -> {
                        val entries = OperationDataParser.parseMemoryEntries(res.result.data)
                        _state.update {
                            it.copy(operationsHub = it.operationsHub.copy(memoryEntries = entries))
                        }
                    }
                    is OperationExecuteOutcome.Async -> {
                        showToast(asyncOutcomeMessage(res, "Memory search queued in background"))
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                showToast(e.message ?: "Memory search failed", isError = true)
            } finally {
                _state.update { it.copy(operationsHub = it.operationsHub.copy(memorySearching = false)) }
            }
        }
    }

    fun forgetMemory(memoryId: String) {
        openOperationConfirm(
            operationId = "memory.forget",
            title = "Forget memory",
            input = buildJsonObject { put("id", memoryId) },
            refreshTarget = "memory_search",
        )
    }

    fun acceptProfileFact(factId: String) {
        openOperationConfirm(
            operationId = "profile.accept",
            title = "Accept profile fact",
            input = buildJsonObject { put("id", factId) },
            refreshTarget = "operations:${OperationsHubTab.MEMORY_VAULT.name}",
        )
    }

    fun rejectProfileFact(factId: String) {
        runSimpleHubAction(
            busyId = "prof:$factId",
            operationId = "profile.reject",
            input = buildJsonObject { put("id", factId) },
            successToast = "Profile fact rejected",
            refreshTarget = "operations:${OperationsHubTab.MEMORY_VAULT.name}",
        )
    }

    fun forgetProfileFact(factId: String) {
        openOperationConfirm(
            operationId = "profile.forget",
            title = "Forget profile fact",
            input = buildJsonObject { put("id", factId) },
            refreshTarget = "operations:${OperationsHubTab.MEMORY_VAULT.name}",
        )
    }

    fun pauseGoal(goalId: String) {
        runSimpleHubAction(
            busyId = "goal:$goalId",
            operationId = "goals.pause",
            input = buildJsonObject { put("id", goalId) },
            successToast = "Goal paused",
            refreshTarget = "operations:${OperationsHubTab.GOALS.name}",
        )
    }

    fun resumeGoal(goalId: String) {
        runSimpleHubAction(
            busyId = "goal:$goalId",
            operationId = "goals.resume",
            input = buildJsonObject { put("id", goalId) },
            successToast = "Goal resumed",
            refreshTarget = "operations:${OperationsHubTab.GOALS.name}",
        )
    }

    fun checkGoal(goalId: String) {
        runSimpleHubAction(
            busyId = "goal:$goalId",
            operationId = "goals.check",
            input = buildJsonObject { put("id", goalId) },
            successToast = "Goal progress check triggered",
            refreshTarget = "operations:${OperationsHubTab.GOALS.name}",
        )
    }

    fun continueGoalInChat(goal: dev.aura.mobile.protocol.GoalItem) {
        val label = goal.title.ifBlank { goal.id }
        openChatSeededWithContext(
            draft = "Let's review progress on my goal \"$label\".",
            toast = "Loaded goal into new chat",
        )
    }

    fun openIntegrationsHub(
        tab: IntegrationsTab = _state.value.integrationsHub.activeTab,
        returnTo: AppRoute? = AppRoute.SETTINGS,
    ) {
        val fedAvail = _state.value.federationAvailable
        val effectiveTab = if (tab == IntegrationsTab.FEDERATION && !fedAvail) IntegrationsTab.PLUGINS else tab
        _state.update {
            it.copy(
                route = AppRoute.INTEGRATIONS,
                routeBackParents = updatedBackParents(it.routeBackParents, AppRoute.INTEGRATIONS, returnTo),
                integrationsHub = it.integrationsHub.copy(
                    activeTab = effectiveTab,
                    federationAvailable = fedAvail,
                ),
            )
        }
        refreshIntegrationsHub(effectiveTab)
    }

    fun selectIntegrationsTab(tab: IntegrationsTab) {
        _state.update { it.copy(integrationsHub = it.integrationsHub.copy(activeTab = tab)) }
        refreshIntegrationsHub(tab)
    }

    fun refreshIntegrationsHub(tab: IntegrationsTab = _state.value.integrationsHub.activeTab) {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update {
                it.copy(
                    integrationsHub = it.integrationsHub.copy(
                        loading = true,
                        error = null,
                        federationAvailable = it.federationAvailable,
                    ),
                )
            }
            try {
                when (tab) {
                    IntegrationsTab.PLUGINS -> {
                        when (val res = ops.execute("plugin.list")) {
                            is OperationExecuteOutcome.Completed -> {
                                val plugins = OperationDataParser.parsePlugins(res.result.data)
                                _state.update { it.copy(integrationsHub = it.integrationsHub.copy(plugins = plugins)) }
                            }
                            is OperationExecuteOutcome.Async -> {
                                showToast(asyncOutcomeMessage(res, "Plugin list request queued in background"))
                            }
                        }
                    }
                    IntegrationsTab.MCP -> {
                        when (val res = ops.execute("mcp.list")) {
                            is OperationExecuteOutcome.Completed -> {
                                val servers = OperationDataParser.parseMcpServers(res.result.data)
                                _state.update { it.copy(integrationsHub = it.integrationsHub.copy(mcpServers = servers)) }
                            }
                            is OperationExecuteOutcome.Async -> {
                                showToast(asyncOutcomeMessage(res, "MCP server list request queued in background"))
                            }
                        }
                    }
                    IntegrationsTab.FEDERATION -> {
                        val peersOutcome = ops.execute("federation.peers-list")
                        val tasksOutcome = ops.execute("federation.tasks-list")
                        val peers = (peersOutcome as? OperationExecuteOutcome.Completed)
                            ?.let { GovernanceParsers.parseFederationPeers(it.result.data) } ?: emptyList()
                        val tasks = (tasksOutcome as? OperationExecuteOutcome.Completed)
                            ?.let { GovernanceParsers.parseFederationTasks(it.result.data) } ?: emptyList()
                        _state.update {
                            it.copy(
                                integrationsHub = it.integrationsHub.copy(
                                    federationPeers = peers,
                                    federationTasks = tasks,
                                ),
                            )
                        }
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _state.update {
                    it.copy(integrationsHub = it.integrationsHub.copy(error = e.message ?: "Failed to load"))
                }
            } finally {
                _state.update { it.copy(integrationsHub = it.integrationsHub.copy(loading = false)) }
            }
        }
    }

    fun reviewPlugin(pluginId: String) {
        loadOperationDetail(
            title = "Plugin Review",
            subtitle = pluginId,
            operationId = "plugin.review",
            input = buildJsonObject { put("id", pluginId) },
        )
    }

    fun openPluginsHub(returnTo: AppRoute = AppRoute.WORKSPACE_HUB) {
        navigate(AppRoute.PLUGINS_HUB, returnTo = returnTo)
        refreshPluginsHub()
    }

    fun setPluginsHubSearch(query: String) {
        _state.update { it.copy(pluginsHub = it.pluginsHub.copy(searchQuery = query)) }
    }

    fun setPluginsHubFilter(filter: PluginsHubFilter) {
        _state.update { it.copy(pluginsHub = it.pluginsHub.copy(filter = filter)) }
    }

    fun dismissPluginsHubNotice() {
        _state.update { it.copy(pluginsHub = it.pluginsHub.copy(notice = null)) }
    }

    fun refreshPluginsHub() {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(pluginsHub = it.pluginsHub.copy(loading = true, error = null)) }
            try {
                val catalog = api.getPluginsCatalog(paired.baseUrl, paired.credential)
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            catalog = catalog,
                            loading = false,
                            error = null,
                        ),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            loading = false,
                            error = e.message ?: "Failed to load Plugins catalog.",
                        ),
                    )
                }
            }
        }
    }

    fun installPluginFromHub(ref: String) {
        val ops = operationCoordinator ?: return
        val cleanRef = ref.trim()
        if (cleanRef.isEmpty()) return
        scope.launch {
            _state.update { it.copy(pluginsHub = it.pluginsHub.copy(busyId = "discover:$cleanRef", error = null, notice = null)) }
            try {
                ops.execute("plugin.install", input = buildJsonObject { put("ref", cleanRef) })
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            busyId = null,
                            notice = "Installed $cleanRef into quarantine. Open Details to review and approve.",
                        ),
                    )
                }
                refreshPluginsHub()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            busyId = null,
                            error = e.message ?: "Failed to install $cleanRef.",
                        ),
                    )
                }
            }
        }
    }

    fun installSkillFromHub(ref: String) {
        val ops = operationCoordinator ?: return
        val cleanRef = ref.trim()
        if (cleanRef.isEmpty()) return
        scope.launch {
            _state.update { it.copy(pluginsHub = it.pluginsHub.copy(busyId = "discover:$cleanRef", error = null, notice = null)) }
            try {
                ops.execute("skills.install", input = buildJsonObject { put("ref", cleanRef) })
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            busyId = null,
                            notice = "Installed skill $cleanRef into quarantine. Review and approve it in Settings.",
                        ),
                    )
                }
                refreshPluginsHub()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            busyId = null,
                            error = e.message ?: "Failed to install skill $cleanRef.",
                        ),
                    )
                }
            }
        }
    }

    fun approvePluginFromHub(pluginId: String, digestPrefix: String, enableForAura: Boolean) {
        val target = if (enableForAura) "plugins_hub:bind_main:$pluginId" else "plugins_hub"
        approvePlugin(pluginId, digestPrefix, refreshTargetOverride = target)
    }

    fun togglePluginPersonaFromHub(pluginId: String, personaId: String, enable: Boolean) {
        val coord = configControlCoordinator ?: return
        scope.launch {
            _state.update { it.copy(pluginsHub = it.pluginsHub.copy(busyId = "persona:$pluginId:$personaId", error = null)) }
            try {
                val doc = coord.fetchConfig()
                val patch = buildMobilePersonaPluginPatch(
                    configRoot = doc.config as? JsonObject,
                    personaId = personaId,
                    pluginId = pluginId,
                    enable = enable,
                )
                val plan = coord.validatePatch(doc.activeRevision, patch)
                if (!plan.valid) {
                    throw IllegalStateException(plan.errors.firstOrNull()?.message ?: "Validation failed")
                }
                coord.applyPatch(
                    baseRevision = doc.activeRevision,
                    patch = patch,
                    reason = "${if (enable) "Enable" else "Disable"} plugin $pluginId for $personaId",
                    knownPlan = plan,
                )
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            busyId = null,
                            notice = "Updated plugin binding for $personaId.",
                        ),
                    )
                }
                refreshPluginsHub()
                refreshPersonasAsync()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            busyId = null,
                            error = e.message ?: "Failed to update plugin binding.",
                        ),
                    )
                }
            }
        }
    }

    fun toggleMcpPersonaFromHub(mcpEntry: String, personaId: String, enable: Boolean) {
        val coord = configControlCoordinator ?: return
        scope.launch {
            _state.update { it.copy(pluginsHub = it.pluginsHub.copy(busyId = "mcp:$mcpEntry:$personaId", error = null)) }
            try {
                val doc = coord.fetchConfig()
                val patch = buildMobilePersonaMcpPatch(
                    configRoot = doc.config as? JsonObject,
                    personaId = personaId,
                    mcpEntry = mcpEntry,
                    enable = enable,
                    personas = _state.value.personas,
                )
                val plan = coord.validatePatch(doc.activeRevision, patch)
                if (!plan.valid) {
                    throw IllegalStateException(plan.errors.firstOrNull()?.message ?: "Validation failed")
                }
                coord.applyPatch(
                    baseRevision = doc.activeRevision,
                    patch = patch,
                    reason = "${if (enable) "Enable" else "Disable"} $mcpEntry for $personaId",
                    knownPlan = plan,
                )
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            busyId = null,
                            notice = "Updated MCP server binding for $personaId.",
                        ),
                    )
                }
                refreshPluginsHub()
                refreshPersonasAsync()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            busyId = null,
                            error = e.message ?: "Failed to update MCP binding.",
                        ),
                    )
                }
            }
        }
    }

    fun addMcpServerFromHub(
        name: String,
        transport: String,
        command: String,
        args: List<String>,
        url: String,
        secretEnvKey: String?,
        secretVaultName: String?,
        secretValue: String?,
        compatibilityAck: Boolean,
        enableForAura: Boolean,
        onSuccess: () -> Unit = {},
    ) {
        val coord = configControlCoordinator ?: return
        scope.launch {
            _state.update { it.copy(pluginsHub = it.pluginsHub.copy(busyId = "add_mcp:$name", error = null, notice = null)) }
            try {
                val doc = coord.fetchConfig()
                var vaultNameUsed: String? = null
                val envSecrets = mutableMapOf<String, String>()
                if (!secretVaultName.isNullOrBlank() && !secretValue.isNullOrBlank()) {
                    coord.putSecret(secretVaultName, secretValue, "global", doc.activeRevision)
                    vaultNameUsed = secretVaultName
                    if (!secretEnvKey.isNullOrBlank()) {
                        envSecrets[secretEnvKey] = "vault://$secretVaultName"
                    }
                }
                val freshDoc = if (vaultNameUsed != null) coord.fetchConfig() else doc
                val patch = buildMobileAddMcpPatch(
                    configRoot = freshDoc.config as? JsonObject,
                    name = name,
                    transport = transport,
                    command = command,
                    args = args,
                    url = url,
                    staticCredentialVaultName = if (transport != "stdio") vaultNameUsed else null,
                    environmentSecrets = if (transport == "stdio") envSecrets else emptyMap(),
                    compatibilityAck = compatibilityAck,
                    enableForAura = enableForAura,
                    personas = _state.value.personas,
                )
                val plan = coord.validatePatch(freshDoc.activeRevision, patch)
                if (!plan.valid) {
                    throw IllegalStateException(plan.errors.firstOrNull()?.message ?: "Invalid MCP server settings")
                }
                val applied = coord.applyPatch(
                    baseRevision = freshDoc.activeRevision,
                    patch = patch,
                    reason = "Add MCP server $name",
                    knownPlan = plan,
                )
                val restartHint = if (plan.restartRequired || applied.restarting) {
                    " Restart Aura from Settings to start the server, then approve trust."
                } else {
                    " Approve trust in Details to pin tools."
                }
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            busyId = null,
                            notice = "Added MCP server $name.$restartHint",
                        ),
                    )
                }
                onSuccess()
                refreshPluginsHub()
                refreshPersonasAsync()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            busyId = null,
                            error = e.message ?: "Failed to add MCP server.",
                        ),
                    )
                }
            }
        }
    }

    fun savePluginSecretsFromHub(
        pluginId: String?,
        isOAuth: Boolean,
        secrets: Map<String, String>,
        onSuccess: () -> Unit = {},
    ) {
        val coord = configControlCoordinator ?: return
        if (secrets.isEmpty()) return
        scope.launch {
            _state.update { it.copy(pluginsHub = it.pluginsHub.copy(busyId = "secret:${pluginId ?: "google"}", error = null, notice = null)) }
            try {
                val doc = coord.fetchConfig()
                for ((vaultName, value) in secrets) {
                    coord.putSecret(vaultName, value, "global", doc.activeRevision)
                }
                if (!isOAuth && pluginId != null) {
                    try {
                        operationCoordinator?.execute("plugin.reload")
                    } catch (c: CancellationException) {
                        throw c
                    } catch (_: Exception) {
                    }
                    _state.update {
                        it.copy(
                            pluginsHub = it.pluginsHub.copy(
                                busyId = null,
                                notice = "Saved credentials and reloaded $pluginId.",
                            ),
                        )
                    }
                    onSuccess()
                    refreshPluginsHub()
                } else if (pluginId != null) {
                    _state.update { it.copy(pluginsHub = it.pluginsHub.copy(busyId = null)) }
                    onSuccess()
                    refreshPluginsHub()
                    startPluginOAuthFromHub(pluginId)
                } else {
                    _state.update {
                        it.copy(
                            pluginsHub = it.pluginsHub.copy(
                                busyId = null,
                                notice = "Saved shared Google Workspace OAuth credentials in Aura Vault.",
                            ),
                        )
                    }
                    onSuccess()
                    refreshPluginsHub()
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            busyId = null,
                            error = e.message ?: "Failed to store plugin credentials.",
                        ),
                    )
                }
            }
        }
    }

    fun startPluginOAuthFromHub(pluginId: String, preferPaste: Boolean = false) {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(pluginsHub = it.pluginsHub.copy(busyId = "oauth:$pluginId", error = null)) }
            try {
                val started = api.startPluginOAuth(paired.baseUrl, paired.credential, pluginId, preferPaste = preferPaste)
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            busyId = null,
                            activeOAuthPluginId = pluginId,
                            oauthStart = started,
                        ),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            busyId = null,
                            error = e.message ?: "Failed to start OAuth flow.",
                        ),
                    )
                }
            }
        }
    }

    fun completePluginOAuthPasteFromHub(
        pluginId: String,
        state: String,
        callbackUrl: String,
        onSuccess: () -> Unit = {},
    ) {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(pluginsHub = it.pluginsHub.copy(busyId = "oauth_complete:$pluginId", error = null)) }
            try {
                api.completePluginOAuth(
                    paired.baseUrl,
                    paired.credential,
                    pluginId,
                    PluginOAuthCompleteRequest(state = state, callbackUrl = callbackUrl),
                )
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            busyId = null,
                            activeOAuthPluginId = null,
                            oauthStart = null,
                            notice = "Connected $pluginId.",
                        ),
                    )
                }
                onSuccess()
                refreshPluginsHub()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        pluginsHub = it.pluginsHub.copy(
                            busyId = null,
                            error = e.message ?: "Failed to complete OAuth connection.",
                        ),
                    )
                }
            }
        }
    }

    fun approvePlugin(pluginId: String, digestPrefix: String = "", refreshTargetOverride: String? = null) {
        val target = refreshTargetOverride ?: "integrations:${IntegrationsTab.PLUGINS.name}"
        val cleanDigest = digestPrefix.trim()
        if (cleanDigest.length >= 12) {
            openOperationConfirm(
                operationId = "plugin.approve",
                title = "Approve plugin $pluginId",
                input = buildJsonObject {
                    put("id", pluginId)
                    put("digest", cleanDigest)
                },
                refreshTarget = target,
            )
            return
        }
        val ops = operationCoordinator ?: return
        scope.launch {
            try {
                val reviewed = ops.execute("plugin.review", input = buildJsonObject { put("id", pluginId) })
                val obj = (reviewed as? OperationExecuteOutcome.Completed)?.result?.data as? JsonObject
                val resolvedDigest = (obj?.get("digest") as? JsonPrimitive)?.content
                    ?: (obj?.get("digest_prefix") as? JsonPrimitive)?.content
                    ?: cleanDigest
                if (resolvedDigest.length < 12) {
                    showToast("Plugin digest unavailable for $pluginId", isError = true)
                    return@launch
                }
                openOperationConfirm(
                    operationId = "plugin.approve",
                    title = "Approve plugin $pluginId",
                    input = buildJsonObject {
                        put("id", pluginId)
                        put("digest", resolvedDigest)
                    },
                    refreshTarget = target,
                )
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to load plugin digest", isError = true)
            }
        }
    }

    fun disablePlugin(pluginId: String) {
        runSimpleHubAction(
            busyId = "plugin:$pluginId",
            operationId = "plugin.disable",
            input = buildJsonObject { put("id", pluginId) },
            successToast = "Plugin disabled",
            refreshTarget = "integrations:${IntegrationsTab.PLUGINS.name}",
        )
    }

    fun removePlugin(pluginId: String) {
        openOperationConfirm(
            operationId = "plugin.remove",
            title = "Remove plugin $pluginId",
            input = buildJsonObject { put("id", pluginId) },
            refreshTarget = "integrations:${IntegrationsTab.PLUGINS.name}",
        )
    }

    fun approveMcpTrust(server: String) {
        openOperationConfirm(
            operationId = "mcp.trust.approve",
            title = "Approve MCP trust for $server",
            input = buildJsonObject { put("server", server) },
            refreshTarget = "integrations:${IntegrationsTab.MCP.name}",
        )
    }

    fun revokeMcpTrust(server: String) {
        runSimpleHubAction(
            busyId = "mcp:$server",
            operationId = "mcp.trust.revoke",
            input = buildJsonObject { put("server", server) },
            successToast = "MCP trust revoked",
            refreshTarget = "integrations:${IntegrationsTab.MCP.name}",
        )
    }

    fun openOperationConfirmFromCommand(entry: CommandTimelineEntry) {
        val opId = entry.operationId?.takeIf { it.isNotBlank() } ?: return
        openOperationConfirm(
            operationId = opId,
            title = "Confirm $opId",
            input = entry.operationInput,
            sessionId = entry.sessionId,
        )
    }

    fun openOperationConfirm(
        operationId: String,
        title: String = "Confirm $operationId",
        input: JsonElement? = null,
        sessionId: String? = _state.value.activeSessionId.ifBlank { null },
        refreshTarget: String? = null,
    ) {
        val ops = operationCoordinator ?: return
        _state.update {
            it.copy(
                confirmingOperation = OperationConfirmSheetState(
                    operationId = operationId,
                    title = title,
                    loadingPreview = true,
                    input = input,
                    sessionId = sessionId,
                    onSuccessRefreshTarget = refreshTarget,
                ),
            )
        }
        scope.launch {
            try {
                val preview = ops.preview(operationId = operationId, input = input, sessionId = sessionId)
                _state.update { st ->
                    val cur = st.confirmingOperation ?: return@update st
                    if (cur.operationId != operationId) return@update st
                    st.copy(confirmingOperation = cur.copy(preview = preview, loadingPreview = false, error = null))
                }
            } catch (e: Exception) {
                _state.update { st ->
                    val cur = st.confirmingOperation ?: return@update st
                    st.copy(confirmingOperation = cur.copy(loadingPreview = false, error = e.message ?: "Preview failed"))
                }
            }
        }
    }

    fun confirmOperationWithBiometrics() {
        val ops = operationCoordinator ?: return
        val sheet = _state.value.confirmingOperation ?: return
        val preview = sheet.preview ?: return
        if (sheet.submitting) return
        _state.update { st ->
            st.copy(confirmingOperation = st.confirmingOperation?.copy(submitting = true, error = null))
        }
        scope.launch {
            try {
                val outcome = ops.confirmAndExecute(
                    preview = preview,
                    sessionId = sheet.sessionId,
                    forceRefreshChallenge = sheet.forceRefreshChallenge,
                )
                _state.update { it.copy(confirmingOperation = null) }
                when (outcome) {
                    is OperationExecuteOutcome.Completed -> {
                        val opId = preview.operationId
                        if (opId == "archive.forget" && outcome.result.data != null) {
                            val receipt = SovereignParsers.parseTombstoneReceipt(outcome.result.data)
                            _state.update { st ->
                                st.copy(
                                    operationsHub = st.operationsHub.copy(
                                        memorySovereign = st.operationsHub.memorySovereign.copy(
                                            lastTombstoneReceipt = receipt,
                                        ),
                                    ),
                                )
                            }
                            showToast("Tombstone #${receipt.seq} recorded")
                        } else if (opId == "constitution.resume") {
                            _state.update { st ->
                                st.copy(
                                    fiduciaryCenter = st.fiduciaryCenter.copy(
                                        constitution = st.fiduciaryCenter.constitution.copy(halted = false, haltEventId = ""),
                                    ),
                                )
                            }
                            showToast("Operations resumed")
                        } else if (opId == "constitution.estate-checkin") {
                            _state.update { st ->
                                st.copy(
                                    fiduciaryCenter = st.fiduciaryCenter.copy(
                                        showEstateCheckinSheet = false,
                                        constitution = st.fiduciaryCenter.constitution.copy(
                                            estate = st.fiduciaryCenter.constitution.estate?.copy(
                                                deadManState = "idle",
                                                challengeNonce = "",
                                            ),
                                        ),
                                    ),
                                )
                            }
                            showToast("Estate check-in confirmed")
                        } else if (opId == "sessions.rewind" && outcome.result.data != null) {
                            val rewound = runCatching {
                                AuraWireJson.decodeFromJsonElement<RewindResult>(outcome.result.data)
                            }.getOrNull()
                            val newSid = rewound?.newSessionId?.trim().orEmpty()
                            _state.update { it.copy(rewindSheet = null) }
                            if (newSid.isNotBlank()) {
                                openSession(newSid)
                            }
                            showToast(outcome.result.lines.firstOrNull()?.takeIf { it.isNotBlank() } ?: "Session rewound")
                        } else {
                            showToast(outcome.result.lines.firstOrNull()?.takeIf { it.isNotBlank() } ?: "Operation completed")
                        }
                    }
                    is OperationExecuteOutcome.Async -> {
                        showToast("Operation started in background")
                    }
                }
                applyRefreshTarget(sheet.onSuccessRefreshTarget)
            } catch (stale: OperationPreviewStaleException) {
                _state.update { st ->
                    val cur = st.confirmingOperation ?: return@update st
                    st.copy(
                        confirmingOperation = cur.copy(
                            preview = stale.refreshedPreview,
                            submitting = false,
                            forceRefreshChallenge = false,
                            staleWarning = stale.message.ifBlank { "The preview changed. Review the updated details before confirming." },
                            error = null,
                        ),
                    )
                }
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                val expiredChallenge = e.errorCode == "unlock_proof_invalid"
                _state.update { st ->
                    val cur = st.confirmingOperation ?: return@update st
                    st.copy(
                        confirmingOperation = cur.copy(
                            submitting = false,
                            forceRefreshChallenge = expiredChallenge,
                            error = if (expiredChallenge) {
                                "Unlock challenge expired. Tap Confirm with Biometrics to issue a fresh challenge."
                            } else {
                                e.message ?: "Operation failed"
                            },
                        ),
                    )
                }
            } catch (e: Exception) {
                _state.update { st ->
                    val cur = st.confirmingOperation ?: return@update st
                    st.copy(confirmingOperation = cur.copy(submitting = false, error = e.message ?: "Confirmation cancelled"))
                }
            }
        }
    }

    fun dismissOperationConfirm() {
        _state.update { it.copy(confirmingOperation = null) }
    }

    fun dismissOperationDetail() {
        _state.update { it.copy(operationDetailSheet = null) }
    }

    private fun loadOperationDetail(
        title: String,
        subtitle: String,
        operationId: String,
        input: JsonElement? = null,
    ) {
        val ops = operationCoordinator ?: return
        _state.update {
            it.copy(operationDetailSheet = OperationDetailSheetState(title = title, subtitle = subtitle, loading = true))
        }
        scope.launch {
            try {
                val outcome = ops.execute(operationId = operationId, input = input)
                val lines = when (outcome) {
                    is OperationExecuteOutcome.Completed -> outcome.result.lines
                    is OperationExecuteOutcome.Async -> outcome.accepted.lines
                }
                val untrusted = (outcome as? OperationExecuteOutcome.Completed)?.result?.untrustedOutput ?: false
                _state.update {
                    it.copy(
                        operationDetailSheet = OperationDetailSheetState(
                            title = title,
                            subtitle = subtitle,
                            lines = lines.ifEmpty { listOf("No details returned.") },
                            untrusted = untrusted,
                            loading = false,
                        ),
                    )
                }
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        operationDetailSheet = OperationDetailSheetState(
                            title = title,
                            subtitle = subtitle,
                            lines = listOf(e.message ?: "Failed to load details"),
                            loading = false,
                        ),
                    )
                }
            }
        }
    }

    private fun runSimpleHubAction(
        busyId: String,
        operationId: String,
        input: JsonElement? = null,
        successToast: String,
        refreshTarget: String? = null,
        onSuccess: () -> Unit = {},
    ) {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update {
                it.copy(
                    operationsHub = it.operationsHub.copy(busyActionId = busyId),
                    integrationsHub = it.integrationsHub.copy(busyItemId = busyId),
                )
            }
            try {
                ops.execute(operationId = operationId, input = input)
                onSuccess()
                showToast(successToast)
                applyRefreshTarget(refreshTarget)
            } catch (e: Exception) {
                showToast(e.message ?: "Action failed", isError = true)
            } finally {
                _state.update {
                    it.copy(
                        operationsHub = it.operationsHub.copy(busyActionId = null),
                        integrationsHub = it.integrationsHub.copy(busyItemId = null),
                    )
                }
            }
        }
    }

    private fun applyRefreshTarget(target: String?) {
        if (target.isNullOrBlank()) return
        when {
            target == "memory_search" -> searchMemory()
            target == "activity" -> refreshActivityRuns()
            target.startsWith("operations:") -> {
                val tabName = target.removePrefix("operations:")
                val tab = OperationsHubTab.entries.firstOrNull { it.name == tabName } ?: _state.value.operationsHub.activeTab
                refreshOperationsHub(tab)
            }
            target == "plugins_hub" -> refreshPluginsHub()
            target.startsWith("plugins_hub:bind_main:") -> {
                val pluginId = target.removePrefix("plugins_hub:bind_main:")
                if (pluginId.isNotBlank()) {
                    togglePluginPersonaFromHub(pluginId, "main", true)
                } else {
                    refreshPluginsHub()
                }
            }
            target.startsWith("integrations:") -> {
                val tabName = target.removePrefix("integrations:")
                val tab = IntegrationsTab.entries.firstOrNull { it.name == tabName } ?: _state.value.integrationsHub.activeTab
                refreshIntegrationsHub(tab)
                if (_state.value.pluginsHub.catalog != null || _state.value.route == AppRoute.PLUGINS_HUB) {
                    refreshPluginsHub()
                }
            }
            target == "reviewer" -> refreshReviewerSafety()
            target == "paired_devices" -> {
                refreshPairedDevices()
                refreshNodeTargets()
            }
            target.startsWith("health:") -> {
                val tabName = target.removePrefix("health:")
                val tab = HealthEvolutionTab.entries.firstOrNull { it.name == tabName } ?: _state.value.healthEvolution.activeTab
                refreshHealthEvolution(tab)
            }
            target.startsWith("smarthome:") -> {
                val tabName = target.removePrefix("smarthome:")
                val tab = SmartHomeTab.entries.firstOrNull { it.name == tabName } ?: _state.value.smartHome.activeTab
                refreshSmartHome(tab)
            }
            target == "fiduciary" -> refreshFiduciaryCenter()
            target == "ambient" -> refreshAmbientFleet()
            target == "privacy" -> refreshPrivacyEdge()
            target == "mesh" -> refreshMeshSync()
            target == "memory_graph" -> searchMemoryGraph()
            target == "memory_playbooks" -> refreshMemoryPlaybooks()
        }
    }

    fun openReviewerSafety(
        tab: ReviewerSafetyTab = _state.value.reviewerSafety.activeTab,
        returnTo: AppRoute? = null,
    ) {
        val avail = _state.value.reviewerAvailable
        val effectiveTab = if (avail) tab else ReviewerSafetyTab.SECURITY_BUDGET
        _state.update { st ->
            st.copy(
                route = AppRoute.REVIEWER_SAFETY,
                routeBackParents = updatedBackParents(st.routeBackParents, AppRoute.REVIEWER_SAFETY, returnTo),
                reviewerSafety = st.reviewerSafety.copy(
                    activeTab = effectiveTab,
                    reviewerAvailable = avail,
                ),
            )
        }
        refreshReviewerSafety(effectiveTab)
    }

    fun selectReviewerSafetyTab(tab: ReviewerSafetyTab) {
        _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(activeTab = tab)) }
        refreshReviewerSafety(tab)
    }

    fun refreshReviewerSafety(tab: ReviewerSafetyTab = _state.value.reviewerSafety.activeTab) {
        val ops = operationCoordinator ?: return
        scope.launch {
            val avail = _state.value.reviewerAvailable
            _state.update {
                it.copy(
                    reviewerSafety = it.reviewerSafety.copy(
                        loading = true,
                        error = null,
                        reviewerAvailable = avail,
                    ),
                )
            }
            try {
                coroutineScope {
                    val statusJob = if (avail) {
                        async {
                            val statusOutcome = ops.execute("reviewer.status")
                            if (statusOutcome is OperationExecuteOutcome.Completed) {
                                val st = GovernanceParsers.parseReviewerStatus(statusOutcome.result.data)
                                _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(status = st)) }
                            }
                        }
                    } else {
                        null
                    }
                    val tabJob = async {
                        when (tab) {
                            ReviewerSafetyTab.RULES -> if (avail) {
                                val filter = _state.value.reviewerSafety
                                val input = buildJsonObject {
                                    if (filter.ruleEffectFilter != "all") put("effect", filter.ruleEffectFilter)
                                    if (filter.ruleEnabledOnly) put("enabled_only", true)
                                }
                                when (val out = ops.execute("reviewer.rule.list", input = input)) {
                                    is OperationExecuteOutcome.Completed -> {
                                        val rules = GovernanceParsers.parseReviewerRules(out.result.data)
                                        _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(rules = rules)) }
                                    }
                                    is OperationExecuteOutcome.Async -> {
                                        showToast(asyncOutcomeMessage(out, "Reviewer rules request queued in background"))
                                    }
                                }
                            } else {
                                loadSecurityAndUsage(ops)
                            }
                            ReviewerSafetyTab.SUGGESTIONS -> if (avail) {
                                when (val out = ops.execute("reviewer.suggestions")) {
                                    is OperationExecuteOutcome.Completed -> {
                                        val sugs = GovernanceParsers.parseReviewerSuggestions(out.result.data)
                                        _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(suggestions = sugs)) }
                                    }
                                    is OperationExecuteOutcome.Async -> {
                                        showToast(asyncOutcomeMessage(out, "Reviewer suggestions request queued in background"))
                                    }
                                }
                            } else {
                                loadSecurityAndUsage(ops)
                            }
                            ReviewerSafetyTab.DECISIONS -> if (avail) {
                                val decDeferred = async { ops.execute("reviewer.decisions", input = buildJsonObject { put("limit", 30) }) }
                                val digDeferred = async { ops.execute("reviewer.digest.show") }
                                val decOut = decDeferred.await()
                                val digOut = digDeferred.await()
                                val decisions = (decOut as? OperationExecuteOutcome.Completed)
                                    ?.let { GovernanceParsers.parseReviewerDecisions(it.result.data) } ?: emptyList()
                                val digest = (digOut as? OperationExecuteOutcome.Completed)
                                    ?.let { GovernanceParsers.parseReviewerDigest(it.result.data) }
                                    ?: _state.value.reviewerSafety.digest
                                _state.update {
                                    it.copy(reviewerSafety = it.reviewerSafety.copy(decisions = decisions, digest = digest))
                                }
                            } else {
                                loadSecurityAndUsage(ops)
                            }
                            ReviewerSafetyTab.SECURITY_BUDGET -> loadSecurityAndUsage(ops)
                        }
                    }
                    statusJob?.await()
                    tabJob.await()
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _state.update {
                    it.copy(reviewerSafety = it.reviewerSafety.copy(error = e.message ?: "Failed to load"))
                }
            } finally {
                _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(loading = false)) }
            }
        }
    }

    private suspend fun loadSecurityAndUsage(ops: OperationCoordinator) {
        val (secOut, usageOut) = coroutineScope {
            val secDeferred = async { ops.execute("security.status") }
            val usageDeferred = async { ops.execute("usage.status") }
            secDeferred.await() to usageDeferred.await()
        }
        val sec = (secOut as? OperationExecuteOutcome.Completed)
            ?.let { GovernanceParsers.parseSecurityStatus(it.result.data) }
            ?: _state.value.reviewerSafety.securityStatus
        val usage = (usageOut as? OperationExecuteOutcome.Completed)
            ?.let { GovernanceParsers.parseUsageStatus(it.result.data) }
            ?: _state.value.reviewerSafety.usageStatus
        _state.update {
            it.copy(reviewerSafety = it.reviewerSafety.copy(securityStatus = sec, usageStatus = usage))
        }
    }

    fun pauseReviewer() {
        val rev = reviewerCoordinator ?: return
        scope.launch {
            _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(busyAction = "pause", error = null)) }
            try {
                val res = rev.pause()
                _state.update {
                    it.copy(
                        reviewerSafety = it.reviewerSafety.copy(
                            busyAction = null,
                            status = it.reviewerSafety.status.copy(paused = res.paused, pausedAt = res.pausedAt),
                        ),
                    )
                }
                showToast("Action Reviewer paused")
            } catch (e: Exception) {
                _state.update {
                    it.copy(reviewerSafety = it.reviewerSafety.copy(busyAction = null, error = e.message ?: "Pause failed"))
                }
            }
        }
    }

    fun resumeReviewerWithBiometric() {
        val rev = reviewerCoordinator ?: return
        scope.launch {
            _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(busyAction = "resume", error = null)) }
            try {
                val res = rev.resumeWithBiometric()
                _state.update {
                    it.copy(
                        reviewerSafety = it.reviewerSafety.copy(
                            busyAction = null,
                            status = it.reviewerSafety.status.copy(paused = res.paused, pausedAt = res.pausedAt),
                        ),
                    )
                }
                showToast("Action Reviewer resumed")
            } catch (e: Exception) {
                _state.update {
                    it.copy(reviewerSafety = it.reviewerSafety.copy(busyAction = null, error = e.message ?: "Biometric resume failed"))
                }
            }
        }
    }

    fun undoReviewerRule(ruleId: String, reason: String = "") {
        val rev = reviewerCoordinator ?: return
        scope.launch {
            _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(busyAction = "undo:$ruleId", error = null)) }
            try {
                rev.undoRule(ruleId, reason)
                _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(busyAction = null, selectedRuleDetail = null)) }
                showToast("Rule disabled")
                refreshReviewerSafety()
            } catch (e: Exception) {
                _state.update {
                    it.copy(reviewerSafety = it.reviewerSafety.copy(busyAction = null, error = e.message ?: "Undo failed"))
                }
            }
        }
    }

    fun filterReviewerRulesEffect(effect: String) {
        _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(ruleEffectFilter = effect)) }
        refreshReviewerSafety(ReviewerSafetyTab.RULES)
    }

    fun toggleReviewerRulesEnabledOnly(enabledOnly: Boolean) {
        _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(ruleEnabledOnly = enabledOnly)) }
        refreshReviewerSafety(ReviewerSafetyTab.RULES)
    }

    fun inspectReviewerRule(ruleId: String) {
        val ops = operationCoordinator ?: return
        scope.launch {
            try {
                val out = ops.execute("reviewer.rule.show", input = buildJsonObject { put("id", ruleId) })
                if (out is OperationExecuteOutcome.Completed) {
                    val detail = GovernanceParsers.parseReviewerRuleDetail(out.result.data)
                    _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(selectedRuleDetail = detail)) }
                }
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to load rule", isError = true)
            }
        }
    }

    fun dismissReviewerRuleDetail() {
        _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(selectedRuleDetail = null)) }
    }

    fun deleteReviewerRule(ruleId: String) {
        dismissReviewerRuleDetail()
        openOperationConfirm(
            operationId = "reviewer.rule.delete",
            title = "Delete reviewer rule $ruleId",
            input = buildJsonObject { put("id", ruleId) },
            refreshTarget = "reviewer",
        )
    }

    fun acceptReviewerSuggestion(suggestion: ReviewerSuggestionItem) {
        val ops = operationCoordinator ?: return
        scope.launch {
            val rawRow = try {
                val out = ops.execute("reviewer.suggestions")
                if (out is OperationExecuteOutcome.Completed) {
                    val data = out.result.data
                    val rows = when (data) {
                        is JsonArray -> data
                        is JsonObject -> (data["rows"] as? JsonArray) ?: (data["suggestions"] as? JsonArray)
                        else -> null
                    }
                    rows?.firstNotNullOfOrNull { elem ->
                        val obj = elem as? JsonObject ?: return@firstNotNullOfOrNull null
                        val id = (obj["id"] as? JsonPrimitive)?.content
                        if (id == suggestion.id) obj else null
                    }
                } else {
                    null
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to load suggestion details", isError = true)
                return@launch
            }
            val input = buildReviewerSuggestionRuleInput(suggestion, rawRow)
            openOperationConfirm(
                operationId = "reviewer.rule.add",
                title = "Create rule from suggestion",
                input = input,
                refreshTarget = "reviewer",
            )
        }
    }

    internal fun buildReviewerSuggestionRuleInput(
        suggestion: ReviewerSuggestionItem,
        rawRow: JsonObject?,
    ): JsonObject {
        fun jsonObjOrParsed(key: String, jsonKey: String): JsonObject? {
            (rawRow?.get(key) as? JsonObject)?.let { return it }
            val rawStr = (rawRow?.get(jsonKey) as? JsonPrimitive)?.content?.trim().orEmpty()
            if (rawStr.isEmpty()) return null
            return runCatching { AuraWireJson.parseToJsonElement(rawStr) as? JsonObject }.getOrNull()
        }
        val draftName = (rawRow?.get("draft_name") as? JsonPrimitive)?.content?.trim()
            ?.takeIf { it.isNotEmpty() && it != "null" }
            ?: suggestion.draftName.trim().ifBlank { suggestion.id }
        val draftDescription = (rawRow?.get("draft_description") as? JsonPrimitive)?.content?.trim()
            ?.takeIf { it.isNotEmpty() && it != "null" }
            ?: "Accepted from suggestion ${suggestion.id}"
        val rawScope = jsonObjOrParsed("draft_scope", "draft_scope_json")
        val rawTargets = (rawScope?.get("targets") as? JsonArray)
            ?.mapNotNull { (it as? JsonPrimitive)?.content?.trim()?.takeIf { t -> t.isNotEmpty() && t != "null" } }
            .orEmpty()
        val fallbackTarget = draftName
            .let { if (it.startsWith("Allow ", ignoreCase = true)) it.substring(6).trim() else it }
            .takeIf { it.isNotEmpty() }
        val resolvedTargets = if (rawTargets.isNotEmpty()) rawTargets else listOfNotNull(fallbackTarget)
        val scope = buildJsonObject {
            put("targets", buildJsonArray { resolvedTargets.forEach { add(JsonPrimitive(it)) } })
            (rawScope?.get("argument_constraints") as? JsonArray)?.let { put("argument_constraints", it) }
            (rawScope?.get("domain_keywords") as? JsonArray)?.let { put("domain_keywords", it) }
            (rawScope?.get("semantic_condition") as? JsonPrimitive)?.let { put("semantic_condition", it) }
            (rawScope?.get("allow_when_tainted") as? JsonPrimitive)?.let { put("allow_when_tainted", it) }
        }
        val rawLimits = jsonObjOrParsed("draft_limits", "draft_limits_json")
        val maxDay = (rawLimits?.get("max_approvals_per_day") as? JsonPrimitive)?.content?.toIntOrNull()?.takeIf { it > 0 } ?: 20
        val maxSession = (rawLimits?.get("max_approvals_per_session") as? JsonPrimitive)?.content?.toIntOrNull()?.takeIf { it > 0 } ?: 5
        val origins = (rawLimits?.get("allowed_origins") as? JsonArray)
            ?.mapNotNull { (it as? JsonPrimitive)?.content?.trim()?.takeIf { o -> o.isNotEmpty() && o != "null" } }
            .orEmpty()
            .ifEmpty { listOf("app") }
        val limits = buildJsonObject {
            put("max_approvals_per_day", maxDay)
            put("max_approvals_per_session", maxSession)
            put("allowed_origins", buildJsonArray { origins.forEach { add(JsonPrimitive(it)) } })
            (rawLimits?.get("expires_at") as? JsonPrimitive)?.let { put("expires_at", it) }
        }
        return buildJsonObject {
            put("name", draftName)
            put("description", draftDescription)
            put("effect", "allow")
            put("scope", scope)
            put("limits", limits)
        }
    }

    fun dismissReviewerSuggestion(id: String) {
        runSimpleHubAction(
            busyId = "sug:$id",
            operationId = "reviewer.suggestion.dismiss",
            input = buildJsonObject { put("id", id) },
            successToast = "Suggestion dismissed (90-day cooldown)",
            refreshTarget = "reviewer",
        )
    }

    fun sendReviewerDigestNow() {
        runSimpleHubAction(
            busyId = "digest_send",
            operationId = "reviewer.digest.send",
            successToast = "Digest delivered",
            refreshTarget = "reviewer",
        )
    }

    fun requestApprovalModeChange(targetMode: String) {
        val current = _state.value.reviewerSafety.securityStatus.approvalMode
        if (GovernanceParsers.isApprovalModeDowngrade(current, targetMode)) {
            _state.update {
                it.copy(
                    reviewerSafety = it.reviewerSafety.copy(
                        pendingDowngradePrompt = SecurityDowngradePrompt(
                            kind = "approval",
                            currentMode = current,
                            targetMode = targetMode,
                            summary = "Lowering approval mode from $current to $targetMode reduces manual confirmation prompts for owner tool calls.",
                        ),
                    ),
                )
            }
            return
        }
        applySecurityMode("security.approval", targetMode)
    }

    fun requestSandboxModeChange(targetMode: String) {
        val current = _state.value.reviewerSafety.securityStatus.sandboxMode
        if (GovernanceParsers.isSandboxModeDowngrade(current, targetMode)) {
            _state.update {
                it.copy(
                    reviewerSafety = it.reviewerSafety.copy(
                        pendingDowngradePrompt = SecurityDowngradePrompt(
                            kind = "sandbox",
                            currentMode = current,
                            targetMode = targetMode,
                            summary = "Disabling sandbox enforcement ($current -> $targetMode) lets owner tool calls execute without container isolation.",
                        ),
                    ),
                )
            }
            return
        }
        applySecurityMode("security.sandbox", targetMode)
    }

    fun confirmSecurityDowngrade() {
        val prompt = _state.value.reviewerSafety.pendingDowngradePrompt ?: return
        _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(pendingDowngradePrompt = null)) }
        val opId = if (prompt.kind == "sandbox") "security.sandbox" else "security.approval"
        applySecurityMode(opId, prompt.targetMode)
    }

    fun dismissSecurityDowngrade() {
        _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(pendingDowngradePrompt = null)) }
    }

    fun enableAdminModeWithTtl(ttl: String) {
        applySecurityMode("security.sandbox", "none", ttl = ttl)
    }

    fun lockAdminMode() {
        applySecurityMode("security.sandbox", "enforce")
    }

    fun refreshSecurityAndSessionsOnExpiry() {
        val paired = _state.value.paired ?: return
        scope.launch {
            refreshSessionsAndApprovals(paired)
            if (_state.value.hasOperation("security.status")) {
                val ops = operationCoordinator ?: return@launch
                try {
                    val out = ops.execute("security.status", buildJsonObject {})
                    if (out is OperationExecuteOutcome.Completed) {
                        val sec = GovernanceParsers.parseSecurityStatus(out.result.data)
                        _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(securityStatus = sec)) }
                    }
                } catch (c: CancellationException) {
                    throw c
                } catch (_: Exception) {
                }
            }
        }
    }

    fun updateActiveSessionSecurity(
        approvalModePresent: Boolean = false,
        approvalMode: String? = null,
        sandboxModePresent: Boolean = false,
        sandboxMode: String? = null,
        sandboxTtl: String? = null,
    ) {
        val paired = _state.value.paired ?: return
        val sid = _state.value.activeSessionId.trim()
        if (sid.isEmpty()) return
        scope.launch {
            try {
                val res = api.updateSessionSecurity(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    sessionId = sid,
                    approvalModePresent = approvalModePresent,
                    approvalMode = approvalMode,
                    sandboxModePresent = sandboxModePresent,
                    sandboxMode = sandboxMode,
                    sandboxTtl = sandboxTtl,
                )
                _state.update { st ->
                    st.copy(
                        sessions = st.sessions.map { sess ->
                            if (sess.id == sid) {
                                sess.copy(
                                    approvalMode = res.approvalMode,
                                    approvalSource = res.approvalSource,
                                    approvalModeOverride = res.approvalModeOverride,
                                    sandboxMode = res.sandboxMode,
                                    sandboxSource = res.sandboxSource,
                                    sandboxModeOverride = res.sandboxModeOverride,
                                    sandboxExpiresAt = res.sandboxExpiresAt,
                                )
                            } else {
                                sess
                            }
                        },
                    )
                }
                showToast("Session security updated")
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to update session security", isError = true)
            }
        }
    }

    private fun applySecurityMode(operationId: String, mode: String, ttl: String? = null) {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(busyAction = operationId, error = null)) }
            val input = buildJsonObject {
                put("mode", mode)
                if (!ttl.isNullOrBlank() && mode == "none") {
                    put("ttl", ttl)
                }
            }
            try {
                when (val out = ops.execute(operationId, input = input)) {
                    is OperationExecuteOutcome.Completed -> {
                        val sec = GovernanceParsers.parseSecurityStatus(out.result.data)
                        _state.update {
                            it.copy(reviewerSafety = it.reviewerSafety.copy(securityStatus = sec))
                        }
                        showToast("Security mode updated")
                    }
                    is OperationExecuteOutcome.Async -> {
                        showToast(asyncOutcomeMessage(out, "Security mode update queued in background"))
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: AppApiException) {
                if (e.errorCode == "unlock_proof_required") {
                    openOperationConfirm(
                        operationId = operationId,
                        title = "Confirm $operationId",
                        input = input,
                        refreshTarget = "reviewer",
                    )
                } else {
                    showToast(e.message ?: "Failed to update security mode", isError = true)
                }
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to update security mode", isError = true)
            } finally {
                _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(busyAction = null)) }
            }
        }
    }

    fun resetSecurityModes() {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(busyAction = "security.reset", error = null)) }
            val input = buildJsonObject {}
            try {
                when (val out = ops.execute("security.reset", input = input)) {
                    is OperationExecuteOutcome.Completed -> {
                        val sec = GovernanceParsers.parseSecurityStatus(out.result.data)
                        _state.update {
                            it.copy(reviewerSafety = it.reviewerSafety.copy(securityStatus = sec))
                        }
                        showToast("Security modes reset to config defaults")
                    }
                    is OperationExecuteOutcome.Async -> {
                        showToast(asyncOutcomeMessage(out, "Security reset queued in background"))
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: AppApiException) {
                if (e.errorCode == "unlock_proof_required") {
                    openOperationConfirm(
                        operationId = "security.reset",
                        title = "Confirm security.reset",
                        input = input,
                        refreshTarget = "reviewer",
                    )
                } else {
                    showToast(e.message ?: "Failed to reset security modes", isError = true)
                }
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to reset security modes", isError = true)
            } finally {
                _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(busyAction = null)) }
            }
        }
    }

    fun toggleUsageEntries() {
        val next = !_state.value.reviewerSafety.showUsageEntries
        _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(showUsageEntries = next)) }
        if (next && _state.value.reviewerSafety.usageEntries.isEmpty()) {
            val ops = operationCoordinator ?: return
            scope.launch {
                try {
                    val out = ops.execute("usage.entries", input = buildJsonObject { put("limit", 30) })
                    if (out is OperationExecuteOutcome.Completed) {
                        val entries = GovernanceParsers.parseUsageEntries(out.result.data)
                        _state.update { it.copy(reviewerSafety = it.reviewerSafety.copy(usageEntries = entries)) }
                    }
                } catch (e: Exception) {
                    showToast(e.message ?: "Failed to load spend entries", isError = true)
                }
            }
        }
    }

    fun openPairedDevicesSheet() {
        _state.update { it.copy(showPairedDevicesSheet = true) }
        refreshPairedDevices()
    }

    fun dismissPairedDevicesSheet() {
        _state.update { it.copy(showPairedDevicesSheet = false) }
    }

    fun refreshPairedDevices() {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(pairedDevices = it.pairedDevices.copy(loading = true, error = null)) }
            try {
                when (val out = ops.execute("devices.list")) {
                    is OperationExecuteOutcome.Completed -> {
                        val list = GovernanceParsers.parsePairedDevices(out.result.data)
                        _state.update { it.copy(pairedDevices = it.pairedDevices.copy(devices = list)) }
                    }
                    is OperationExecuteOutcome.Async -> {
                        showToast(asyncOutcomeMessage(out, "Device list request queued in background"))
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _state.update {
                    it.copy(pairedDevices = it.pairedDevices.copy(error = e.message ?: "Failed to load devices"))
                }
            } finally {
                _state.update { it.copy(pairedDevices = it.pairedDevices.copy(loading = false)) }
            }
        }
    }

    fun renamePairedDevice(deviceId: String, newName: String) {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(pairedDevices = it.pairedDevices.copy(busyDeviceId = deviceId)) }
            try {
                ops.execute("devices.rename", input = buildJsonObject { put("id", deviceId); put("name", newName) })
                showToast("Device renamed")
                refreshPairedDevices()
            } catch (e: Exception) {
                showToast(e.message ?: "Rename failed", isError = true)
            } finally {
                _state.update { it.copy(pairedDevices = it.pairedDevices.copy(busyDeviceId = null)) }
            }
        }
    }

    fun revokePairedDevice(deviceId: String) {
        val ops = operationCoordinator ?: return
        val isSelf = _state.value.paired?.deviceId == deviceId
        scope.launch {
            _state.update { it.copy(pairedDevices = it.pairedDevices.copy(busyDeviceId = deviceId)) }
            try {
                ops.execute("devices.revoke", input = buildJsonObject { put("id", deviceId) })
                if (isSelf) {
                    _state.update { it.copy(showPairedDevicesSheet = false) }
                    handleRevoked()
                } else {
                    showToast("Device revoked")
                    refreshPairedDevices()
                }
            } catch (e: Exception) {
                showToast(e.message ?: "Revoke failed", isError = true)
            } finally {
                _state.update { it.copy(pairedDevices = it.pairedDevices.copy(busyDeviceId = null)) }
            }
        }
    }

    fun grantPairedDeviceCapabilities(deviceId: String, capabilitiesCsv: String) {
        openOperationConfirm(
            operationId = "devices.grant",
            title = "Grant capabilities to $deviceId",
            input = buildJsonObject {
                put("id", deviceId)
                put("capabilities", capabilitiesCsv)
            },
            refreshTarget = "paired_devices",
        )
    }

    fun addFederationPeer(name: String, cardUrl: String) {
        runSimpleHubAction(
            busyId = "fed:$name",
            operationId = "federation.peers-add",
            input = buildJsonObject {
                put("name", name)
                put("card_url", cardUrl)
            },
            successToast = "A2A peer added (quarantined)",
            refreshTarget = "integrations:${IntegrationsTab.FEDERATION.name}",
        )
    }

    fun approveFederationPeer(name: String, scopes: List<String>) {
        openOperationConfirm(
            operationId = "federation.peers-approve",
            title = "Approve A2A peer $name",
            input = buildJsonObject {
                put("name", name)
                put("scopes", buildJsonArray { scopes.forEach { add(JsonPrimitive(it)) } })
            },
            refreshTarget = "integrations:${IntegrationsTab.FEDERATION.name}",
        )
    }

    fun revokeFederationPeer(name: String) {
        runSimpleHubAction(
            busyId = "fed:$name",
            operationId = "federation.peers-revoke",
            input = buildJsonObject { put("name", name) },
            successToast = "A2A peer revoked",
            refreshTarget = "integrations:${IntegrationsTab.FEDERATION.name}",
        )
    }

    fun cancelFederationTask(taskId: String) {
        runSimpleHubAction(
            busyId = "fedtask:$taskId",
            operationId = "federation.tasks-cancel",
            input = buildJsonObject { put("task_id", taskId) },
            successToast = "A2A task canceled",
            refreshTarget = "integrations:${IntegrationsTab.FEDERATION.name}",
        )
    }

    fun openHealthEvolution(tab: HealthEvolutionTab = _state.value.healthEvolution.activeTab) {
        _state.update {
            it.copy(
                route = AppRoute.HEALTH_EVOLUTION,
                healthEvolution = it.healthEvolution.copy(activeTab = tab),
            )
        }
        refreshHealthEvolution(tab)
    }

    fun selectHealthEvolutionTab(tab: HealthEvolutionTab) {
        _state.update { it.copy(healthEvolution = it.healthEvolution.copy(activeTab = tab)) }
        refreshHealthEvolution(tab)
    }

    fun refreshHealthEvolution(tab: HealthEvolutionTab = _state.value.healthEvolution.activeTab) {
        if (tab == HealthEvolutionTab.CLIENT_ERRORS) {
            refreshDiagnosticsClientErrors()
            return
        }
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(healthEvolution = it.healthEvolution.copy(loading = true, error = null)) }
            try {
                when (tab) {
                    HealthEvolutionTab.CLIENT_ERRORS -> Unit
                    HealthEvolutionTab.LIMITATIONS -> {
                        val statusFilter = _state.value.healthEvolution.limitationStatusFilter
                        val (sumOut, listOut) = coroutineScope {
                            val sumDeferred = async { ops.execute("limitations.summary") }
                            val listDeferred = async {
                                ops.execute(
                                    "limitations.list",
                                    input = buildJsonObject { put("status", statusFilter) },
                                )
                            }
                            sumDeferred.await() to listDeferred.await()
                        }
                        val summary = (sumOut as? OperationExecuteOutcome.Completed)
                            ?.let { GovernanceParsers.parseLimitationSummary(it.result.data) }
                            ?: _state.value.healthEvolution.limitationSummary
                        val list = (listOut as? OperationExecuteOutcome.Completed)
                            ?.let { GovernanceParsers.parseLimitations(it.result.data) } ?: emptyList()
                        _state.update {
                            it.copy(
                                healthEvolution = it.healthEvolution.copy(
                                    limitationSummary = summary,
                                    limitations = list,
                                    loading = false,
                                ),
                            )
                        }
                    }
                    HealthEvolutionTab.SELF_IMPROVEMENT -> {
                        val (stOut, listOut, runsOut) = coroutineScope {
                            val stDeferred = async { ops.execute("improve.status") }
                            val listDeferred = async { ops.execute("improve.list", input = buildJsonObject { put("status", "all") }) }
                            val runsDeferred = async { ops.execute("improve.runs", input = buildJsonObject { put("limit", 10) }) }
                            Triple(stDeferred.await(), listDeferred.await(), runsDeferred.await())
                        }
                        val status = (stOut as? OperationExecuteOutcome.Completed)
                            ?.let { GovernanceParsers.parseImproveStatus(it.result.data) }
                            ?: _state.value.healthEvolution.improveStatus
                        val proposals = (listOut as? OperationExecuteOutcome.Completed)
                            ?.let { GovernanceParsers.parseImproveProposals(it.result.data) } ?: emptyList()
                        val runs = (runsOut as? OperationExecuteOutcome.Completed)
                            ?.let { GovernanceParsers.parseImproveRuns(it.result.data) } ?: emptyList()
                        _state.update {
                            it.copy(
                                healthEvolution = it.healthEvolution.copy(
                                    improveStatus = status,
                                    improveProposals = proposals,
                                    improveRuns = runs,
                                    loading = false,
                                ),
                            )
                        }
                    }
                    HealthEvolutionTab.EVALS -> {
                        val evalFilter = _state.value.healthEvolution.evalStatusFilter
                        val (listOut, runsOut) = coroutineScope {
                            val listDeferred = async {
                                ops.execute(
                                    "evals.list",
                                    input = buildJsonObject { put("status", evalFilter) },
                                )
                            }
                            val runsDeferred = async { ops.execute("evals.results", input = buildJsonObject { put("limit", 10) }) }
                            listDeferred.await() to runsDeferred.await()
                        }
                        val cases = (listOut as? OperationExecuteOutcome.Completed)
                            ?.let { GovernanceParsers.parseEvalCases(it.result.data) } ?: emptyList()
                        val runs = (runsOut as? OperationExecuteOutcome.Completed)
                            ?.let { GovernanceParsers.parseEvalRuns(it.result.data) } ?: emptyList()
                        _state.update {
                            it.copy(
                                healthEvolution = it.healthEvolution.copy(
                                    evalCases = cases,
                                    evalRuns = runs,
                                    loading = false,
                                ),
                            )
                        }
                    }
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                _state.update {
                    it.copy(healthEvolution = it.healthEvolution.copy(loading = false, error = e.message ?: "Failed to load"))
                }
            }
        }
    }

    fun filterLimitationsStatus(status: String) {
        _state.update { it.copy(healthEvolution = it.healthEvolution.copy(limitationStatusFilter = status)) }
        refreshHealthEvolution(HealthEvolutionTab.LIMITATIONS)
    }

    fun recordDiagnosticBreadcrumb(category: String, message: String) {
        if (diagnosticBreadcrumbs.size >= 15) {
            diagnosticBreadcrumbs.removeFirst()
        }
        diagnosticBreadcrumbs.addLast(
            ClientErrorBreadcrumb(
                ts = nowMs().toString(),
                category = ClientDiagnosticsScrubber.scrubText(category, 48),
                message = ClientDiagnosticsScrubber.scrubText(message, 200),
            ),
        )
    }

    private fun flushPendingCrashReport(paired: PairedDeviceState) {
        val store = pendingCrashStore ?: return
        val pending = runCatching { store.readPendingCrash() }.getOrNull() ?: return
        scope.launch {
            try {
                val scrubbed = ClientDiagnosticsScrubber.scrubReport(pending)
                api.reportClientErrors(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    request = ClientErrorIntakeRequest(events = listOf(scrubbed)),
                )
                runCatching { store.clearPendingCrash() }
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
            }
        }
    }

    fun reportClientApiError(
        statusCode: Int,
        errorCode: String,
        path: String,
        message: String,
    ) {
        reportClientDiagnostic(
            kind = "api_error",
            severity = "error",
            title = "HTTP $statusCode $errorCode",
            message = message,
            component = "AuraApiClient",
            errorCode = errorCode,
            routeOrScreen = path,
            httpStatus = statusCode,
        )
    }

    fun reportClientDiagnostic(
        kind: String,
        severity: String = "error",
        title: String,
        message: String,
        component: String? = null,
        errorCode: String? = null,
        routeOrScreen: String? = null,
        httpStatus: Int? = null,
        operationId: String? = null,
        stackTrace: String? = null,
    ) {
        val paired = _state.value.paired ?: return
        val dedupeKey = "$kind|${errorCode.orEmpty()}|${component.orEmpty()}|${title.take(80)}"
        val now = nowMs()
        val lastSent = diagnosticDedupeWindowMs[dedupeKey]
        if (lastSent != null && now > 0L && (now - lastSent) < 10_000L) {
            return
        }
        if (now > 0L) {
            diagnosticDedupeWindowMs[dedupeKey] = now
            if (diagnosticDedupeWindowMs.size > 64) {
                diagnosticDedupeWindowMs.clear()
                diagnosticDedupeWindowMs[dedupeKey] = now
            }
        }
        val scrubbed = ClientDiagnosticsScrubber.scrubReport(
            ClientErrorReport(
                clientPlatform = platformName.trim().lowercase().ifBlank { "android" },
                kind = kind,
                severity = severity,
                title = title,
                message = message,
                component = component,
                errorCode = errorCode,
                routeOrScreen = routeOrScreen ?: _state.value.route.name.lowercase(),
                httpStatus = httpStatus,
                operationId = operationId,
                stackTrace = stackTrace,
                breadcrumbs = diagnosticBreadcrumbs.toList(),
            ),
        )
        scope.launch {
            try {
                api.reportClientErrors(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    request = ClientErrorIntakeRequest(events = listOf(scrubbed)),
                )
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
            }
        }
    }

    fun refreshDiagnosticsClientErrors() {
        val paired = _state.value.paired ?: return
        val ops = operationCoordinator
        val cur = _state.value.healthEvolution
        scope.launch {
            _state.update { it.copy(healthEvolution = it.healthEvolution.copy(loading = true, error = null)) }
            try {
                val (res, browserOut, interpOut) = coroutineScope {
                    val errDeferred = async {
                        api.listClientErrors(
                            baseUrl = paired.baseUrl,
                            credential = paired.credential,
                            status = cur.clientErrorStatusFilter,
                            platform = cur.clientErrorPlatformFilter.takeIf { it != "all" },
                        )
                    }
                    val browserDeferred = async {
                        if (ops == null) {
                            null
                        } else {
                            try {
                                ops.execute("browser.status")
                            } catch (c: CancellationException) {
                                throw c
                            } catch (_: Exception) {
                                null
                            }
                        }
                    }
                    val interpDeferred = async {
                        if (ops == null) {
                            null
                        } else {
                            try {
                                ops.execute("interpreter.list")
                            } catch (c: CancellationException) {
                                throw c
                            } catch (_: Exception) {
                                null
                            }
                        }
                    }
                    Triple(errDeferred.await(), browserDeferred.await(), interpDeferred.await())
                }
                val browserData = (browserOut as? OperationExecuteOutcome.Completed)?.result?.data as? JsonObject
                val browserActive = (browserData?.get("capability_active") as? JsonPrimitive)?.booleanOrNull
                val browserVerified = (browserData?.get("verified") as? JsonPrimitive)?.booleanOrNull ?: false
                val browserVer = browserData?.get("installed_version")?.asStringOrNull().orEmpty()
                val interpRows = ((interpOut as? OperationExecuteOutcome.Completed)?.result?.data as? JsonObject)
                    ?.get("rows") as? JsonArray
                val interpTotal = interpRows?.size ?: 0
                val interpReady = interpRows?.count { el ->
                    (el as? JsonObject)?.get("state")?.asStringOrNull() == "installed"
                } ?: 0
                _state.update {
                    it.copy(
                        healthEvolution = it.healthEvolution.copy(
                            clientErrorSummary = res.summary,
                            diagnosticsHealthFindings = res.healthFindings,
                            browserRuntimeActive = browserActive,
                            browserRuntimeVerified = browserVerified,
                            browserRuntimeVersion = browserVer,
                            interpreterReadyCount = interpReady,
                            interpreterTotalCount = interpTotal,
                            clientErrorGroups = res.groups,
                            error = null,
                        ),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (err: Exception) {
                _state.update {
                    it.copy(
                        healthEvolution = it.healthEvolution.copy(
                            error = err.message ?: "Failed to load client diagnostics",
                        ),
                    )
                }
            } finally {
                _state.update { it.copy(healthEvolution = it.healthEvolution.copy(loading = false)) }
            }
        }
    }

    fun installBrowserRuntime() {
        runStationMaintenanceAction(
            busyKey = "runtime.browser.install",
            operationId = "browser.install",
            input = buildJsonObject {},
            successMessage = "Browser Automation runtime installed and verified.",
            failureFallback = "Failed to install Browser Automation runtime",
        )
    }

    fun installCodeRuntimes() {
        runStationMaintenanceAction(
            busyKey = "runtime.interpreter.install",
            operationId = "interpreter.install",
            input = buildJsonObject { put("runtime", "all") },
            successMessage = "Code Interpreter runtimes (Python, JavaScript, Go) installed.",
            failureFallback = "Failed to install Code Interpreter runtimes",
        )
    }

    fun createStationBackup() {
        runStationMaintenanceAction(
            busyKey = "storage.backup",
            operationId = "storage.backup",
            input = buildJsonObject {},
            successMessage = "Verified Station backup created.",
            failureFallback = "Failed to create Station backup",
        )
    }

    private fun runStationMaintenanceAction(
        busyKey: String,
        operationId: String,
        input: JsonObject,
        successMessage: String,
        failureFallback: String,
    ) {
        if (_state.value.paired == null) return
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(healthEvolution = it.healthEvolution.copy(busyAction = busyKey, error = null)) }
            try {
                when (ops.execute(operationId, input = input)) {
                    is OperationExecuteOutcome.Completed -> {
                        showToast(successMessage, isError = false)
                        refreshDiagnosticsClientErrors()
                    }
                    is OperationExecuteOutcome.Async -> {
                        showToast("Action started in background…", isError = false)
                        refreshDiagnosticsClientErrors()
                    }
                }
            } catch (c: CancellationException) {
                throw c
            } catch (err: Exception) {
                showToast(err.message ?: failureFallback, isError = true)
            } finally {
                _state.update { it.copy(healthEvolution = it.healthEvolution.copy(busyAction = null)) }
            }
        }
    }

    fun filterClientErrorsStatus(status: String) {
        _state.update { it.copy(healthEvolution = it.healthEvolution.copy(clientErrorStatusFilter = status)) }
        refreshDiagnosticsClientErrors()
    }

    fun filterClientErrorsPlatform(platform: String) {
        _state.update { it.copy(healthEvolution = it.healthEvolution.copy(clientErrorPlatformFilter = platform)) }
        refreshDiagnosticsClientErrors()
    }

    fun inspectClientError(groupId: String) {
        val paired = _state.value.paired ?: return
        scope.launch {
            try {
                val detail = api.getClientErrorDetail(paired.baseUrl, paired.credential, groupId)
                _state.update { it.copy(healthEvolution = it.healthEvolution.copy(selectedClientErrorDetail = detail)) }
            } catch (c: CancellationException) {
                throw c
            } catch (err: Exception) {
                showToast(err.message ?: "Failed to load error details", isError = true)
            }
        }
    }

    fun dismissClientErrorDetail() {
        _state.update { it.copy(healthEvolution = it.healthEvolution.copy(selectedClientErrorDetail = null)) }
    }

    fun updateClientErrorStatus(groupId: String, status: String) {
        val paired = _state.value.paired ?: return
        val busyKey = "diag.status.$groupId"
        scope.launch {
            _state.update { it.copy(healthEvolution = it.healthEvolution.copy(busyAction = busyKey)) }
            var succeeded = false
            try {
                val res = api.updateClientErrorStatus(paired.baseUrl, paired.credential, groupId, status)
                _state.update { st ->
                    val cur = st.healthEvolution
                    st.copy(
                        healthEvolution = cur.copy(
                            selectedClientErrorDetail = cur.selectedClientErrorDetail?.takeIf { it.group.id == groupId }
                                ?.copy(group = res.group),
                            asyncNotice = "Marked ${status.replace('_', ' ')}",
                        ),
                    )
                }
                succeeded = true
            } catch (c: CancellationException) {
                throw c
            } catch (err: Exception) {
                _state.update {
                    it.copy(healthEvolution = it.healthEvolution.copy(error = err.message ?: "Update failed"))
                }
            } finally {
                _state.update { st ->
                    if (st.healthEvolution.busyAction == busyKey) {
                        st.copy(healthEvolution = st.healthEvolution.copy(busyAction = null))
                    } else {
                        st
                    }
                }
            }
            if (succeeded) {
                refreshDiagnosticsClientErrors()
            }
        }
    }

    fun promoteClientErrorToLimitation(groupId: String, note: String? = null) {
        val paired = _state.value.paired ?: return
        val busyKey = "diag.promote.$groupId"
        scope.launch {
            _state.update { it.copy(healthEvolution = it.healthEvolution.copy(busyAction = busyKey)) }
            var succeeded = false
            try {
                val res = api.promoteClientErrorToLimitation(paired.baseUrl, paired.credential, groupId, note)
                _state.update { st ->
                    val cur = st.healthEvolution
                    st.copy(
                        healthEvolution = cur.copy(
                            selectedClientErrorDetail = cur.selectedClientErrorDetail?.takeIf { it.group.id == groupId }
                                ?.copy(group = res.group),
                            asyncNotice = "Promoted to Limitation ${res.limitationEntryId}",
                        ),
                    )
                }
                succeeded = true
            } catch (c: CancellationException) {
                throw c
            } catch (err: Exception) {
                _state.update {
                    it.copy(healthEvolution = it.healthEvolution.copy(error = err.message ?: "Promotion failed"))
                }
            } finally {
                _state.update { st ->
                    if (st.healthEvolution.busyAction == busyKey) {
                        st.copy(healthEvolution = st.healthEvolution.copy(busyAction = null))
                    } else {
                        st
                    }
                }
            }
            if (succeeded) {
                refreshDiagnosticsClientErrors()
            }
        }
    }

    fun deleteClientError(groupId: String) {
        val paired = _state.value.paired ?: return
        val busyKey = "diag.delete.$groupId"
        scope.launch {
            _state.update { it.copy(healthEvolution = it.healthEvolution.copy(busyAction = busyKey)) }
            var succeeded = false
            try {
                api.deleteClientError(paired.baseUrl, paired.credential, groupId)
                _state.update { st ->
                    val cur = st.healthEvolution
                    st.copy(
                        healthEvolution = cur.copy(
                            selectedClientErrorDetail = if (cur.selectedClientErrorDetail?.group?.id == groupId) null else cur.selectedClientErrorDetail,
                            asyncNotice = "Deleted error group",
                        ),
                    )
                }
                succeeded = true
            } catch (c: CancellationException) {
                throw c
            } catch (err: Exception) {
                _state.update {
                    it.copy(healthEvolution = it.healthEvolution.copy(error = err.message ?: "Delete failed"))
                }
            } finally {
                _state.update { st ->
                    if (st.healthEvolution.busyAction == busyKey) {
                        st.copy(healthEvolution = st.healthEvolution.copy(busyAction = null))
                    } else {
                        st
                    }
                }
            }
            if (succeeded) {
                refreshDiagnosticsClientErrors()
            }
        }
    }

    fun inspectLimitation(id: String) {
        val ops = operationCoordinator ?: return
        scope.launch {
            try {
                val out = ops.execute("limitations.show", input = buildJsonObject { put("id", id) })
                if (out is OperationExecuteOutcome.Completed) {
                    val detail = GovernanceParsers.parseLimitationDetail(out.result.data)
                    _state.update { it.copy(healthEvolution = it.healthEvolution.copy(selectedLimitation = detail)) }
                }
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to load limitation", isError = true)
            }
        }
    }

    fun dismissLimitationDetail() {
        _state.update { it.copy(healthEvolution = it.healthEvolution.copy(selectedLimitation = null)) }
    }

    fun addLimitation(summary: String, category: String, severity: String) {
        runSimpleHubAction(
            busyId = "lim.add",
            operationId = "limitations.add",
            input = buildJsonObject {
                put("summary", summary)
                put("category", category)
                put("severity", severity)
            },
            successToast = "Limitation logged",
            refreshTarget = "health:${HealthEvolutionTab.LIMITATIONS.name}",
        )
    }

    fun triageLimitation(id: String, status: String, note: String) {
        dismissLimitationDetail()
        runSimpleHubAction(
            busyId = "lim.triage:$id",
            operationId = "limitations.triage",
            input = buildJsonObject {
                put("id", id)
                put("status", status)
                if (note.isNotBlank()) put("note", note)
            },
            successToast = "Limitation updated",
            refreshTarget = "health:${HealthEvolutionTab.LIMITATIONS.name}",
        )
    }

    fun promoteLimitationToEval(
        id: String,
        slug: String,
        check: String = "operation_available",
        targetOperationId: String = "limitations.list",
    ) {
        dismissLimitationDetail()
        openOperationConfirm(
            operationId = "limitations.promote-eval",
            title = "Promote limitation to eval",
            input = buildJsonObject {
                put("id", id)
                put("slug", slug)
                put("kind", "deterministic")
                put("spec", buildJsonObject {
                    put("check", check)
                    put("operation_id", targetOperationId)
                })
            },
            refreshTarget = "health:${HealthEvolutionTab.LIMITATIONS.name}",
        )
    }

    fun inspectImproveProposal(id: String) {
        val ops = operationCoordinator ?: return
        scope.launch {
            try {
                val out = ops.execute("improve.show", input = buildJsonObject { put("id", id) })
                if (out is OperationExecuteOutcome.Completed) {
                    val detail = GovernanceParsers.parseImproveProposalDetail(out.result.data)
                    _state.update { it.copy(healthEvolution = it.healthEvolution.copy(selectedProposal = detail)) }
                }
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to load proposal", isError = true)
            }
        }
    }

    fun dismissProposalDetail() {
        _state.update { it.copy(healthEvolution = it.healthEvolution.copy(selectedProposal = null)) }
    }

    fun decideImproveProposal(id: String, decision: String) {
        dismissProposalDetail()
        openOperationConfirm(
            operationId = "improve.decide",
            title = "${decision.replaceFirstChar { it.uppercase() }} proposal $id",
            input = buildJsonObject {
                put("id", id)
                put("decision", decision)
            },
            refreshTarget = "health:${HealthEvolutionTab.SELF_IMPROVEMENT.name}",
        )
    }

    fun undoImproveProposal(id: String, reason: String) {
        dismissProposalDetail()
        openOperationConfirm(
            operationId = "improve.undo",
            title = "Undo improvement $id",
            input = buildJsonObject {
                put("id", id)
                put("reason", reason)
            },
            refreshTarget = "health:${HealthEvolutionTab.SELF_IMPROVEMENT.name}",
        )
    }

    fun changeImproveZoneLevel(zone: String, level: String) {
        openOperationConfirm(
            operationId = "improve.zone",
            title = "Set $zone autonomy to $level",
            input = buildJsonObject {
                put("zone", zone)
                put("level", level)
            },
            refreshTarget = "health:${HealthEvolutionTab.SELF_IMPROVEMENT.name}",
        )
    }

    fun controlImproveLoop(action: String) {
        runSimpleHubAction(
            busyId = "improve.control:$action",
            operationId = "improve.control",
            input = buildJsonObject { put("action", action) },
            successToast = "Self-improvement loop $action",
            refreshTarget = "health:${HealthEvolutionTab.SELF_IMPROVEMENT.name}",
        )
    }

    fun runImproveCycleNow() {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(healthEvolution = it.healthEvolution.copy(busyAction = "improve.run")) }
            try {
                val out = ops.execute("improve.run", input = buildJsonObject { put("mode", "propose") })
                val notice = when (out) {
                    is OperationExecuteOutcome.Async -> "Self-improvement cycle running in background"
                    is OperationExecuteOutcome.Completed -> "Self-improvement cycle completed"
                }
                _state.update { it.copy(healthEvolution = it.healthEvolution.copy(asyncNotice = notice, busyAction = null)) }
                refreshHealthEvolution(HealthEvolutionTab.SELF_IMPROVEMENT)
            } catch (e: Exception) {
                _state.update { it.copy(healthEvolution = it.healthEvolution.copy(busyAction = null)) }
                showToast(e.message ?: "Run failed", isError = true)
            }
        }
    }

    fun filterEvalsStatus(status: String) {
        _state.update { it.copy(healthEvolution = it.healthEvolution.copy(evalStatusFilter = status)) }
        refreshHealthEvolution(HealthEvolutionTab.EVALS)
    }

    fun runEvalsNow(mode: String) {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(healthEvolution = it.healthEvolution.copy(busyAction = "evals.run")) }
            try {
                val out = ops.execute("evals.run", input = buildJsonObject { put("mode", mode) })
                val notice = when (out) {
                    is OperationExecuteOutcome.Async -> "Benchmark run started in background"
                    is OperationExecuteOutcome.Completed -> "Benchmark run completed"
                }
                _state.update { it.copy(healthEvolution = it.healthEvolution.copy(asyncNotice = notice, busyAction = null)) }
                refreshHealthEvolution(HealthEvolutionTab.EVALS)
            } catch (e: Exception) {
                _state.update { it.copy(healthEvolution = it.healthEvolution.copy(busyAction = null)) }
                showToast(e.message ?: "Eval run failed", isError = true)
            }
        }
    }

    fun activateEvalCase(id: String) {
        openOperationConfirm(
            operationId = "evals.activate",
            title = "Activate eval $id",
            input = buildJsonObject { put("id", id) },
            refreshTarget = "health:${HealthEvolutionTab.EVALS.name}",
        )
    }

    fun retireEvalCase(id: String, reason: String) {
        openOperationConfirm(
            operationId = "evals.retire",
            title = "Retire eval $id",
            input = buildJsonObject {
                put("id", id)
                put("reason", reason)
            },
            refreshTarget = "health:${HealthEvolutionTab.EVALS.name}",
        )
    }

    fun compareEvalRuns(baselineId: String, candidateId: String) {
        val ops = operationCoordinator ?: return
        scope.launch {
            try {
                val out = ops.execute(
                    "evals.compare",
                    input = buildJsonObject {
                        put("baseline", baselineId)
                        put("candidate", candidateId)
                    },
                )
                if (out is OperationExecuteOutcome.Completed) {
                    val cmp = GovernanceParsers.parseEvalCompare(out.result.data)
                    _state.update { it.copy(healthEvolution = it.healthEvolution.copy(evalCompare = cmp)) }
                }
            } catch (e: Exception) {
                showToast(e.message ?: "Compare failed", isError = true)
            }
        }
    }

    fun openSmartHome(tab: SmartHomeTab = _state.value.smartHome.activeTab) {
        _state.update {
            it.copy(
                route = AppRoute.SMART_HOME,
                smartHome = it.smartHome.copy(activeTab = tab),
            )
        }
        refreshSmartHome(tab)
    }

    fun selectSmartHomeTab(tab: SmartHomeTab) {
        _state.update { it.copy(smartHome = it.smartHome.copy(activeTab = tab)) }
        refreshSmartHome(tab)
    }

    fun refreshSmartHome(tab: SmartHomeTab = _state.value.smartHome.activeTab, silent: Boolean = false) {
        val ops = operationCoordinator ?: return
        scope.launch {
            if (!silent) {
                _state.update { it.copy(smartHome = it.smartHome.copy(loading = true, error = null)) }
            }
            try {
                val stOut = ops.execute("home.status")
                val status = (stOut as? OperationExecuteOutcome.Completed)
                    ?.let { GovernanceParsers.parseSmartHomeStatus(it.result.data) }
                    ?: _state.value.smartHome.status
                val listOut = ops.execute("home.list", input = buildJsonObject { put("include_pending", false) })
                val entities = (listOut as? OperationExecuteOutcome.Completed)
                    ?.let { GovernanceParsers.parseSmartHomeEntities(it.result.data) } ?: emptyList()

                var allEntities = _state.value.smartHome.allEntities
                if (tab == SmartHomeTab.ALLOWLIST || allEntities.isEmpty()) {
                    val allOut = ops.execute("home.list", input = buildJsonObject { put("include_pending", true) })
                    allEntities = (allOut as? OperationExecuteOutcome.Completed)
                        ?.let { GovernanceParsers.parseSmartHomeEntities(it.result.data) } ?: entities
                }
                var rules = _state.value.smartHome.rules
                var overrides = _state.value.smartHome.overrides
                if (tab == SmartHomeTab.RULES) {
                    val rulesOut = ops.execute("home.rules-list")
                    if (rulesOut is OperationExecuteOutcome.Completed) {
                        val parsed = GovernanceParsers.parseSmartHomeRules(rulesOut.result.data)
                        rules = parsed.first
                        overrides = parsed.second
                    }
                }
                _state.update {
                    it.copy(
                        smartHome = it.smartHome.copy(
                            status = status,
                            entities = entities,
                            allEntities = allEntities,
                            rules = rules,
                            overrides = overrides,
                            loading = false,
                        ),
                    )
                }
            } catch (e: Exception) {
                _state.update {
                    it.copy(smartHome = it.smartHome.copy(loading = false, error = e.message ?: "Smart Home unavailable"))
                }
            }
        }
    }

    fun actuateSmartHomeReversible(entity: SmartHomeEntityItem, service: String, data: Map<String, Any>? = null) {
        if (!_state.value.smartHome.status.online) {
            showToast("Home Assistant is offline", isError = true)
            return
        }
        if (entity.isHighHazard) {
            securityActuateSmartHome(entity, service)
            return
        }
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(smartHome = it.smartHome.copy(busyEntityId = entity.entityId)) }
            try {
                val input = buildJsonObject {
                    put("entity_id", entity.entityId)
                    put("domain", entity.domain)
                    put("service", service)
                    if (!data.isNullOrEmpty()) {
                        put("data", buildJsonObject {
                            data.forEach { (k, v) ->
                                when (v) {
                                    is Number -> put(k, JsonPrimitive(v))
                                    is Boolean -> put(k, JsonPrimitive(v))
                                    else -> put(k, JsonPrimitive(v.toString()))
                                }
                            }
                        })
                    }
                }
                when (val out = ops.execute("home.actuate", input = input)) {
                    is OperationExecuteOutcome.Completed -> {
                        val result = GovernanceParsers.parseSmartHomeActuateResult(out.result.data)
                        _state.update {
                            it.copy(
                                smartHome = it.smartHome.copy(
                                    recentOverriddenRules = result.overriddenRules,
                                ),
                            )
                        }
                        refreshSmartHome(silent = true)
                    }
                    is OperationExecuteOutcome.Async -> {
                        showToast(asyncOutcomeMessage(out, "Smart home command queued in background"))
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                showToast(e.message ?: "Actuation failed", isError = true)
            } finally {
                _state.update { it.copy(smartHome = it.smartHome.copy(busyEntityId = null)) }
            }
        }
    }

    fun securityActuateSmartHome(entity: SmartHomeEntityItem, service: String) {
        if (!_state.value.smartHome.status.online) {
            showToast("Home Assistant is offline", isError = true)
            return
        }
        openOperationConfirm(
            operationId = "home.security-actuate",
            title = "Confirm ${service.replace("_", " ")} on ${entity.friendlyName}",
            input = buildJsonObject {
                put("entity_id", entity.entityId)
                put("domain", entity.domain)
                put("service", service)
            },
            refreshTarget = "smarthome:${SmartHomeTab.CONTROLS.name}",
        )
    }

    fun dismissSmartHomeOverriddenBanner() {
        _state.update { it.copy(smartHome = it.smartHome.copy(recentOverriddenRules = emptyList())) }
    }

    fun syncSmartHomeDevices() {
        runSimpleHubAction(
            busyId = "home.sync",
            operationId = "home.devices-sync",
            successToast = "Home Assistant devices synced",
            refreshTarget = "smarthome:${SmartHomeTab.ALLOWLIST.name}",
        )
    }

    fun allowSmartHomeDevice(entityId: String, accessMode: String, hazardClass: String) {
        val existing = _state.value.smartHome.allEntities.firstOrNull { it.entityId == entityId }
        val safeHazard = if (existing != null && !GovernanceParsers.isHazardAllowedForFloor(existing.hazardFloor, hazardClass)) {
            existing.hazardFloor
        } else {
            hazardClass
        }
        openOperationConfirm(
            operationId = "home.devices-allow",
            title = "Allow $entityId ($accessMode)",
            input = buildJsonObject {
                put("entity_id", entityId)
                put("access_mode", accessMode)
                put("hazard_class", safeHazard)
            },
            refreshTarget = "smarthome:${SmartHomeTab.ALLOWLIST.name}",
        )
    }

    fun revokeSmartHomeDevice(entityId: String) {
        runSimpleHubAction(
            busyId = "home.revoke:$entityId",
            operationId = "home.devices-revoke",
            input = buildJsonObject { put("entity_id", entityId) },
            successToast = "Entity revoked",
            refreshTarget = "smarthome:${SmartHomeTab.ALLOWLIST.name}",
        )
    }

    fun upsertSmartHomeRule(name: String, targetEntityId: String, actionKind: String, enabled: Boolean) {
        val st = _state.value.smartHome
        val target = st.entities.firstOrNull { it.entityId == targetEntityId }
            ?: st.allEntities.firstOrNull { it.entityId == targetEntityId }
        val safeActionKind = if (target?.isHighHazard == true && actionKind == "direct_actuate") {
            "direct_notify"
        } else {
            actionKind
        }
        val domain = targetEntityId.substringBefore('.', "")
        val actionConfig = buildJsonObject {
            put("target_entity_id", targetEntityId)
            if (safeActionKind == "direct_actuate" && domain.isNotBlank()) {
                put("domain", domain)
                put("service", "turn_off")
            }
        }
        runSimpleHubAction(
            busyId = "home.rule:$name",
            operationId = "home.rules-upsert",
            input = buildJsonObject {
                put("name", name)
                put("priority", 10)
                put("trigger_kind", "state_changed")
                put(
                    "trigger_config",
                    buildJsonObject {
                        put("event_kind", "state_changed")
                        put("entity_filter", buildJsonObject { put("entity_ids", buildJsonArray { add(JsonPrimitive(targetEntityId)) }) })
                    },
                )
                put("action_kind", safeActionKind)
                put("action_config", actionConfig)
                put("cooldown_seconds", 60)
                put("enabled", enabled)
            },
            successToast = "Smart Home rule saved",
            refreshTarget = "smarthome:${SmartHomeTab.RULES.name}",
        )
    }

    fun deleteSmartHomeRule(ruleId: String) {
        openOperationConfirm(
            operationId = "home.rules-delete",
            title = "Delete Smart Home rule $ruleId",
            input = buildJsonObject { put("id", ruleId) },
            refreshTarget = "smarthome:${SmartHomeTab.RULES.name}",
        )
    }

    private fun scheduleSmartHomeCanvasRefresh() {
        smartHomeCanvasRefreshJob?.cancel()
        smartHomeCanvasRefreshJob = scope.launch {
            delay(250L)
            if (_state.value.route == AppRoute.SMART_HOME || _state.value.smartHomeAvailable) {
                refreshSmartHome(silent = true)
            }
        }
    }

    private suspend fun resolveVerifiedServerPubKey(paired: PairedDeviceState): ByteArray {
        val injected = serverPubKeyProvider()
        if (injected.size == 32) return injected
        cachedServerPubKey32?.takeIf { it.size == 32 }?.let { return it }
        val storedB64 = paired.serverPublicKeyB64
        if (!storedB64.isNullOrBlank()) {
            val decoded = runCatching { PlatformCrypto.base64Decode(storedB64) }.getOrNull()
            if (decoded != null && decoded.size == 32 &&
                AuraCrypto.computeFingerprint(decoded).equals(paired.serverFingerprint.trim(), ignoreCase = true)
            ) {
                cachedServerPubKey32 = decoded
                return decoded
            }
        }
        val nonce = AuraCrypto.generateChallengeNonceHex()
        val proof = api.getIdentity(paired.baseUrl, nonce)
        AuraCrypto.verifyIdentityProof(
            proof = proof,
            expectedNonceHex = nonce,
            expectedFingerprint = paired.serverFingerprint,
            expectedBaseUrl = paired.baseUrl,
        )
        val pubBytes = PlatformCrypto.base64Decode(proof.publicKeyEd25519)
        cachedServerPubKey32 = pubBytes
        val updated = paired.copy(serverPublicKeyB64 = proof.publicKeyEd25519)
        runCatching { credentialStore.save(updated) }
        _state.update { st -> if (st.paired?.deviceId == paired.deviceId) st.copy(paired = updated) else st }
        return pubBytes
    }

    private suspend fun hasNodesCapability(paired: PairedDeviceState): Boolean {
        if ("nodes" in paired.capabilities) {
            nodeCapabilityGranted = true
            return true
        }
        nodeCapabilityGranted?.let { return it }
        return try {
            api.getNodeCapabilities(paired.baseUrl, paired.credential)
            nodeCapabilityGranted = true
            val updated = paired.copy(capabilities = (paired.capabilities + "nodes").distinct())
            runCatching { credentialStore.save(updated) }
            _state.update { st -> if (st.paired?.deviceId == paired.deviceId) st.copy(paired = updated) else st }
            true
        } catch (e: AppApiException) {
            if (e.statusCode == 403 || e.statusCode == 404 || e.statusCode == 503) {
                nodeCapabilityGranted = false
            }
            false
        } catch (_: Exception) {
            false
        }
    }

    private suspend fun ensureNodeRuntime(paired: PairedDeviceState): NodeRuntimeController? {
        if (!hasNodesCapability(paired)) return null
        val existing = nodeRuntimeController
        if (existing != null) return existing
        val serverPubKey = runCatching { resolveVerifiedServerPubKey(paired) }.getOrNull() ?: return null
        if (serverPubKey.size != 32) return null
        val port = createNodeApiPort(paired)
        val created = NodeRuntimeController(
            api = port,
            localStore = localStore,
            deviceId = paired.deviceId,
            serverPubKey32 = serverPubKey,
            clockEpochMs = nowMs,
        )
        nodeRuntimeController = created
        scope.launch {
            created.state.collect { nst ->
                _state.update { st ->
                    st.copy(
                        nodeUiState = st.nodeUiState.copy(
                            visibleUse = nst.visibleUse,
                            capabilities = if (nst.capabilities.isNotEmpty()) nst.capabilities else st.nodeUiState.capabilities,
                            errorMessage = nst.errorMessage,
                        ),
                    )
                }
            }
        }
        return created
    }

    private fun createNodeApiPort(paired: PairedDeviceState): NodeApiPort = object : NodeApiPort {
        override suspend fun getCapabilities(deviceId: String?): NodeCapabilitiesResponse =
            api.getNodeCapabilities(paired.baseUrl, paired.credential, deviceId)

        override suspend fun enableCapability(
            capabilityId: String,
            policy: String?,
            config: JsonObject?,
        ): NodeCapabilityEnableResponse = api.enableNodeCapability(
            paired.baseUrl,
            paired.credential,
            capabilityId,
            NodeCapabilityEnableRequest(policy = policy, config = config),
        )

        override suspend fun disableCapability(capabilityId: String): NodeCapabilityDisableResponse =
            api.disableNodeCapability(paired.baseUrl, paired.credential, capabilityId, NodeCapabilityDisableRequest())

        override suspend fun getAudit(deviceId: String?, capability: String?, limit: Int): List<NodeUsageLogEntry> =
            api.getNodeAudit(paired.baseUrl, paired.credential, deviceId, capability, limit).entries

        override suspend fun uploadArtifact(
            intentId: String,
            commandId: String,
            mediaType: String,
            bytes: ByteArray,
        ): NodeArtifactUploadResponse = api.uploadNodeArtifact(
            paired.baseUrl,
            paired.credential,
            intentId,
            commandId,
            mediaType,
            bytes,
        )

        override suspend fun postEvents(events: List<NodeEventFrame>): NodeEventBatchResponse =
            api.postNodeEvents(paired.baseUrl, paired.credential, events)
    }

    internal suspend fun onNodeRealtimeConnected() {
        val paired = _state.value.paired ?: return
        val runtime = ensureNodeRuntime(paired) ?: return
        val edgeFeatures = edgeSlmCoordinator.advertisedEdgeFeatures()
        val manifest = platformNodeExecutor.buildManifest(appInForeground).copy(edgeFeatures = edgeFeatures)
        lastNodePermissions = platformNodeExecutor.inspectPermissions()
        realtime.sendNodeFrame(
            type = "node.hello",
            payload = AuraWireJson.encodeToJsonElement(NodeManifestPayload.serializer(), manifest),
        )
        runCatching { runtime.flushOfflineEvents() }
        runCatching { flushEdgeTriageOutboxIfOnline() }
    }

    private suspend fun pushNodeEdgeFeaturesUpdate() {
        val paired = _state.value.paired ?: return
        if (_state.value.connectionState != RealtimeConnectionState.CONNECTED) return
        if (nodeCapabilityGranted != true && "nodes" !in paired.capabilities) return
        val edgeFeatures = edgeSlmCoordinator.advertisedEdgeFeatures()
        val manifest = platformNodeExecutor.buildManifest(appInForeground).copy(edgeFeatures = edgeFeatures)
        realtime.sendNodeFrame(
            type = "node.capabilities.update",
            payload = AuraWireJson.encodeToJsonElement(NodeManifestPayload.serializer(), manifest),
        )
    }

    private suspend fun flushEdgeTriageOutboxIfOnline(): Int {
        if (_state.value.connectionState != RealtimeConnectionState.CONNECTED) return 0
        val flushed = edgeSlmCoordinator.flushOutbox { frame ->
            realtime.sendNodeFrame(
                type = "device.edge_triage_result",
                payload = AuraWireJson.encodeToJsonElement(
                    dev.aura.mobile.protocol.EdgeTriageResultFrame.serializer(),
                    frame,
                ),
            )
            true
        }
        val remaining = edgeSlmCoordinator.pendingOutboxCount()
        _state.update { st ->
            st.copy(privacyEdge = st.privacyEdge.copy(pendingEdgeTriageCount = remaining))
        }
        return flushed
    }

    suspend fun flushNodeEventsIfOnline() {
        val paired = _state.value.paired ?: return
        if (_state.value.connectionState != RealtimeConnectionState.CONNECTED) return
        val runtime = ensureNodeRuntime(paired) ?: return
        runCatching { runtime.flushOfflineEvents() }
    }

    private fun sendAppForegroundFrame(active: Boolean) {
        if (_state.value.paired == null) return
        scope.launch {
            realtime.sendJsonFrame(
                stream = "system",
                type = "app.foreground",
                payload = AuraWireJson.encodeToJsonElement(
                    AppForegroundPayload.serializer(),
                    AppForegroundPayload(active = active),
                ),
            )
        }
    }

    fun onAppForegroundChanged(foreground: Boolean) {
        appInForeground = foreground
        val paired = _state.value.paired ?: return
        sendAppForegroundFrame(foreground)
        if (nodeCapabilityGranted != true && "nodes" !in paired.capabilities) return
        scope.launch {
            realtime.sendNodeFrame(
                type = "node.foreground.update",
                payload = AuraWireJson.encodeToJsonElement(
                    NodeForegroundUpdatePayload.serializer(),
                    NodeForegroundUpdatePayload(appForeground = foreground),
                ),
            )
        }
    }

    fun refreshNodePermissions() {
        val paired = _state.value.paired ?: return
        if (nodeCapabilityGranted != true && "nodes" !in paired.capabilities) return
        val current = platformNodeExecutor.inspectPermissions()
        if (current != lastNodePermissions) {
            lastNodePermissions = current
            val manifest = platformNodeExecutor.buildManifest(appInForeground)
            scope.launch {
                realtime.sendNodeFrame(
                    type = "node.capabilities.update",
                    payload = AuraWireJson.encodeToJsonElement(NodeManifestPayload.serializer(), manifest),
                )
                refreshNodeCapabilities()
            }
        }
    }

    private suspend fun handleNodeHubFrame(paired: PairedDeviceState, frame: HubFrame) {
        val runtime = ensureNodeRuntime(paired) ?: return
        when (frame.type) {
            "node.cmd.v1" -> {
                val cmd = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<NodeCommandFrame>(it) }.getOrNull()
                } ?: return
                val canonicalParams = canonicalizeJsonElement(cmd.params)
                val issuedMs = parseIso8601Millis(cmd.issuedAt) ?: 0L
                val expiresMs = parseIso8601Millis(cmd.expiresAt) ?: 0L
                val port = createNodeApiPort(paired)
                val result = runtime.handleIncomingCommandSuspend(
                    cmd = cmd,
                    canonicalParamsJson = canonicalParams,
                    issuedAtEpochMs = issuedMs,
                    expiresAtEpochMs = expiresMs,
                    appForeground = appInForeground,
                ) { verifiedCmd ->
                    val remainingMs = (expiresMs - nowMs()).coerceIn(1_000L, 60_000L)
                    withContext(Dispatchers.Default) {
                        withTimeoutOrNull(remainingMs) {
                            platformNodeExecutor.execute(verifiedCmd, port)
                        } ?: NodeCommandResultFrame(
                            commandId = verifiedCmd.commandId,
                            intentId = verifiedCmd.intentId,
                            status = "timed_out",
                            errorCode = "lease_expired",
                            errorMessage = "execution exceeded remaining lease TTL",
                        )
                    }
                }
                realtime.sendNodeFrame(
                    type = "node.cmd.result",
                    payload = AuraWireJson.encodeToJsonElement(NodeCommandResultFrame.serializer(), result),
                )
            }
            "node.policy.updated" -> {
                val payload = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<NodePolicyUpdatedPayload>(it) }.getOrNull()
                }
                if (payload != null) {
                    val drift = runtime.applyPolicyUpdate(payload)
                    if (drift) {
                        showToast("Device capability manifest drifted — re-approval required", isError = true)
                    }
                }
                refreshNodeCapabilities()
            }
            "node.event.ack" -> {
                val ack = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<NodeEventAck>(it) }.getOrNull()
                }
                if (ack != null && ack.accepted) {
                    runtime.acknowledgeEvent(ack.dedupeKey)
                }
            }
        }
    }

    private fun parseIso8601Millis(raw: String): Long? {
        val m = NODE_ISO_REGEX.matchEntire(raw.trim()) ?: return null
        val year = m.groupValues[1].toIntOrNull() ?: return null
        val month = m.groupValues[2].toIntOrNull() ?: return null
        val day = m.groupValues[3].toIntOrNull() ?: return null
        val hour = m.groupValues[4].toIntOrNull() ?: return null
        val minute = m.groupValues[5].toIntOrNull() ?: return null
        val second = m.groupValues[6].toIntOrNull() ?: return null
        val frac = m.groupValues[7].padEnd(3, '0').take(3).toLongOrNull() ?: 0L
        if (month !in 1..12 || day !in 1..31 || hour !in 0..23 || minute !in 0..59 || second !in 0..59) return null
        val y = if (month <= 2) year - 1 else year
        val era = if (y >= 0) y / 400 else (y - 399) / 400
        val yoe = y - era * 400
        val doy = (153 * (month + if (month > 2) -3 else 9) + 2) / 5 + day - 1
        val doe = yoe * 365 + yoe / 4 - yoe / 100 + doy
        val days = era * 146_097L + doe - 719_468L
        return ((days * 86_400L) + (hour * 3_600L) + (minute * 60L) + second) * 1_000L + frac
    }

    private suspend fun handleActivityHubFrame(frame: HubFrame) {
        when (frame.type) {
            "team.group.updated" -> {
                val incoming = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<TeamGroup>(it) }.getOrNull()
                } ?: return
                if (incoming.id.isBlank()) return
                var shouldReloadDetail: Pair<String, Int>? = null
                _state.update { st ->
                    val nextGroups = mergeTeamGroup(st.team.groups, incoming)
                    val prevLast = st.team.lastUpdatedAt
                    val nextLast = if (prevLast.isNullOrBlank() || compareTeamRfc3339(incoming.updatedAt, prevLast) >= 0) {
                        incoming.updatedAt.takeIf { it.isNotBlank() } ?: prevLast
                    } else {
                        prevLast
                    }
                    val sel = st.team.selectedTask
                    if (sel != null && sel.groupId == incoming.id) {
                        shouldReloadDetail = sel.groupId to sel.position
                    }
                    st.copy(
                        team = st.team.copy(
                            groups = nextGroups,
                            lastUpdatedAt = nextLast,
                            showingCachedOffline = false,
                            loadError = null,
                        ),
                    )
                }
                persistTeamCache()
                val reloadTarget = shouldReloadDetail
                val paired = _state.value.paired
                if (reloadTarget != null && paired != null) {
                    scope.launch {
                        loadTeamTaskDetailInternal(paired, reloadTarget.first, reloadTarget.second, silent = true)
                    }
                }
            }
            "activity.child.updated" -> {
                val payload = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<ActivityChildUpdatedPayload>(it) }.getOrNull()
                } ?: return
                _state.update { st ->
                    val nextRuns = applyChildUpdated(st.activity.runs, payload)
                    val nextDetail = st.activity.detail?.let { d ->
                        val updated = nextRuns.firstOrNull { it.stableKey == d.run.stableKey }
                        if (updated != null) d.copy(run = updated) else d
                    }
                    st.copy(
                        activity = st.activity.copy(
                            runs = nextRuns,
                            showingCachedOffline = false,
                            detail = nextDetail,
                        ),
                    )
                }
                persistActivityCache()
            }
            "activity.center.snapshot" -> {
                val payload = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<ActivityCenterSnapshotPayload>(it) }.getOrNull()
                } ?: return
                _state.update { st ->
                    val nextRuns = applyCenterSnapshot(st.activity.runs, payload)
                    val nextDetail = st.activity.detail?.let { d ->
                        val updated = nextRuns.firstOrNull { it.stableKey == d.run.stableKey }
                        if (updated != null) d.copy(run = updated) else d
                    }
                    st.copy(
                        activity = st.activity.copy(
                            runs = nextRuns,
                            showingCachedOffline = false,
                            detail = nextDetail,
                        ),
                    )
                }
                persistActivityCache()
            }
            "activity.center.message" -> {
                val payload = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<ActivityCenterMessagePayload>(it) }.getOrNull()
                } ?: return
                _state.update { st ->
                    val detail = st.activity.detail ?: return@update st
                    if (!detail.run.kind.equals("center", ignoreCase = true) || detail.run.id != payload.runId) {
                        return@update st
                    }
                    st.copy(
                        activity = st.activity.copy(
                            detail = detail.copy(
                                boardMessages = appendBoardMessage(detail.boardMessages, payload),
                            ),
                        ),
                    )
                }
            }
            "activity.staff.clarification" -> {
                val payload = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<ActivityStaffClarificationPayload>(it) }.getOrNull()
                } ?: return
                _state.update { st ->
                    val nextClarifications = applyStaffClarification(st.activity.pendingStaffClarifications, payload)
                    st.copy(
                        activity = st.activity.copy(
                            pendingStaffClarifications = nextClarifications,
                            showingCachedOffline = false,
                        ),
                    )
                }
                persistActivityCache()
            }
            "broadcast.delivered" -> {
                val payload = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<BroadcastDeliveredPayload>(it) }.getOrNull()
                } ?: return
                if (payload.id.isBlank() && payload.text.isBlank()) return
                val itemId = payload.id.ifBlank { "bcst_live_${nowMs()}" }
                _state.update { st ->
                    val viewingUpdates = st.route == AppRoute.INBOX && st.inboxTab == InboxTab.UPDATES
                    val incoming = BroadcastInboxItem(
                        id = itemId,
                        producer = payload.producer,
                        priority = payload.priority.ifBlank { "info" },
                        destination = payload.destinationAlias,
                        state = "succeeded",
                        text = payload.text,
                        tainted = payload.tainted,
                        createdAt = payload.deliveredAt,
                        unread = !viewingUpdates,
                    )
                    val next = listOf(incoming) + st.broadcastInbox.filterNot { it.id == itemId }
                    val notice = if (payload.producer.equals("cron", ignoreCase = true)) {
                        "Scheduled update delivered to Inbox"
                    } else {
                        "New Aura update in Inbox"
                    }
                    st.copy(
                        broadcastInbox = next.take(MAX_BROADCAST_INBOX_ITEMS),
                        toastMessage = notice,
                        toastIsError = false,
                    )
                }
                if (
                    payload.producer.equals("cron", ignoreCase = true) &&
                    _state.value.route == AppRoute.OPERATIONS &&
                    _state.value.operationsHub.activeTab == OperationsHubTab.SCHEDULES
                ) {
                    val ops = operationCoordinator
                    if (ops != null) {
                        for (expandedJobId in _state.value.operationsHub.expandedCronJobIds) {
                            scope.launch {
                                try {
                                    fetchCronRunsSnapshot(ops, expandedJobId)
                                } catch (e: CancellationException) {
                                    throw e
                                } catch (_: Exception) {
                                    Unit
                                }
                            }
                        }
                    }
                }
            }
        }
    }

    private suspend fun persistActivityCache() {
        val act = _state.value.activity
        localStore.saveActivitySnapshot(
            ActivityRunsResponse(
                generatedAt = act.lastSyncedAt,
                runs = act.runs,
                pendingStaffClarifications = act.pendingStaffClarifications,
            ),
            nowMs(),
        )
    }

    fun openLiveAgents(returnTo: AppRoute? = null) {
        openTeam(returnTo = returnTo)
    }

    fun refreshActivityRuns() {
        val paired = _state.value.paired ?: return
        scope.launch {
            fetchActivityRunsInternal(paired)
        }
    }

    private suspend fun fetchActivityRunsInternal(paired: PairedDeviceState) {
        _state.update { it.copy(activity = it.activity.copy(loading = true, error = null)) }
        try {
            val resp = api.listActivityRuns(paired.baseUrl, paired.credential)
            localStore.saveActivitySnapshot(resp, nowMs())
            _state.update { st ->
                val nextDetail = st.activity.detail?.let { d ->
                    val refreshed = resp.runs.firstOrNull { it.stableKey == d.run.stableKey }
                    val refreshedParent = d.parentRun?.let { p ->
                        resp.runs.firstOrNull { it.stableKey == p.stableKey } ?: p
                    }
                    d.copy(
                        run = refreshed ?: d.run,
                        parentRun = refreshedParent,
                    )
                }
                st.copy(
                    activity = st.activity.copy(
                        runs = resp.runs,
                        pendingStaffClarifications = resp.pendingStaffClarifications,
                        loading = false,
                        showingCachedOffline = false,
                        lastSyncedAt = resp.generatedAt,
                        error = null,
                        detail = nextDetail,
                    ),
                )
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: AppApiException) {
            if (e.isRevokedOrExpired) {
                handleRevoked()
                return
            }
            val cached = localStore.loadActivitySnapshot()
            _state.update { st ->
                st.copy(
                    activity = st.activity.copy(
                        runs = cached?.runs ?: st.activity.runs,
                        pendingStaffClarifications = cached?.pendingStaffClarifications ?: st.activity.pendingStaffClarifications,
                        loading = false,
                        showingCachedOffline = cached != null,
                        error = e.message,
                    ),
                )
            }
        } catch (e: Exception) {
            val cached = localStore.loadActivitySnapshot()
            _state.update { st ->
                st.copy(
                    activity = st.activity.copy(
                        runs = cached?.runs ?: st.activity.runs,
                        pendingStaffClarifications = cached?.pendingStaffClarifications ?: st.activity.pendingStaffClarifications,
                        loading = false,
                        showingCachedOffline = cached != null,
                        error = e.message ?: "Offline",
                    ),
                )
            }
        }
    }

    fun setActivityFilterKind(kind: ActivityFilterKind) {
        _state.update { it.copy(activity = it.activity.copy(filterKind = kind)) }
    }

    fun setActivityScopeFilter(scopeFilter: ActivityScopeFilter) {
        _state.update { it.copy(activity = it.activity.copy(scopeFilter = scopeFilter)) }
    }

    fun setActivityShowTerminal(show: Boolean) {
        _state.update { it.copy(activity = it.activity.copy(showTerminal = show)) }
    }

    fun openRunDetail(
        run: ActivityRunItem,
        initialTab: RunDetailTab = RunDetailTab.TIMELINE,
        parentRun: ActivityRunItem? = null,
    ) {
        val nextTraceSeq = ++activityTraceRequestSeq
        val nextDiffSeq = ++activityDiffRequestSeq
        _state.update { st ->
            st.copy(
                activity = st.activity.copy(
                    detail = RunDetailSheetState(
                        run = run,
                        selectedTab = initialTab,
                        parentRun = parentRun,
                        traceLoading = true,
                        traceRequestSeq = nextTraceSeq,
                        diffRequestSeq = nextDiffSeq,
                    ),
                ),
            )
        }
        refreshRunTrace(run.kind, run.id)
        if (initialTab == RunDetailTab.OUTPUT && run.worktreeSummary != null) {
            loadRunDiff(run.id)
        }
    }

    fun openWorkerDetail(parentRun: ActivityRunItem, worker: CommandWorkerSummary) {
        val workerId = worker.childId.ifBlank { worker.name }
        if (workerId.isBlank()) return
        val existing = _state.value.activity.runs.firstOrNull {
            it.id == workerId && (it.kind.equals("worker", ignoreCase = true) || it.kind.equals("child", ignoreCase = true))
        }
        val workerRun = existing ?: ActivityRunItem(
            kind = "worker",
            id = workerId,
            childSessionId = worker.childSessionId,
            parentSessionId = parentRun.parentSessionId,
            parentRunId = parentRun.id,
            agentId = worker.agentId,
            name = worker.name,
            title = worker.name,
            state = worker.state,
            tainted = worker.tainted,
            tokensUsed = worker.tokensUsed,
            costMicros = worker.costMicros,
            errorCode = worker.errorCode,
            errorMessage = worker.errorMessage,
            failedTool = worker.failedTool,
            worktreeSummary = if (worker.worktreeBranch.isNotBlank()) {
                ActivityWorktreeSummary(branch = worker.worktreeBranch)
            } else {
                null
            },
            updatedAt = worker.updatedAt,
        )
        openRunDetail(run = workerRun, initialTab = RunDetailTab.TIMELINE, parentRun = parentRun)
    }

    fun backToParentRun() {
        val parent = _state.value.activity.detail?.parentRun ?: return
        openRunDetail(run = parent, initialTab = RunDetailTab.WORKERS)
    }

    fun selectSteerTarget(target: String, switchToBoard: Boolean = false) {
        _state.update { st ->
            val cur = st.activity.detail ?: return@update st
            st.copy(
                activity = st.activity.copy(
                    detail = cur.copy(
                        selectedSteerTarget = target.trim(),
                        selectedTab = if (switchToBoard) RunDetailTab.BOARD else cur.selectedTab,
                    ),
                ),
            )
        }
    }

    fun clearRunDetailActionMessage() {
        _state.update { st ->
            val cur = st.activity.detail ?: return@update st
            st.copy(
                activity = st.activity.copy(
                    detail = cur.copy(actionMessage = null, actionIsError = false),
                ),
            )
        }
    }

    fun dismissRunDetail() {
        _state.update { it.copy(activity = it.activity.copy(detail = null)) }
    }

    fun selectRunDetailTab(tab: RunDetailTab) {
        val current = _state.value.activity.detail ?: return
        _state.update { st ->
            val cur = st.activity.detail ?: return@update st
            st.copy(activity = st.activity.copy(detail = cur.copy(selectedTab = tab)))
        }
        if (tab == RunDetailTab.OUTPUT && current.diff == null && !current.diffLoading && current.run.worktreeSummary != null) {
            loadRunDiff(current.run.id)
        }
    }

    fun selectHarvestStrategy(strategy: String) {
        val normalized = when (strategy.trim().lowercase()) {
            "squash", "ff", "merge", "cherry-pick" -> strategy.trim().lowercase()
            else -> "squash"
        }
        _state.update { st ->
            val cur = st.activity.detail ?: return@update st
            st.copy(activity = st.activity.copy(detail = cur.copy(selectedHarvestStrategy = normalized)))
        }
    }

    fun refreshRunTrace(kind: String, id: String) {
        val paired = _state.value.paired ?: return
        val reqSeq = ++activityTraceRequestSeq
        scope.launch {
            _state.update { st ->
                val cur = st.activity.detail ?: return@update st
                if (cur.run.id != id) return@update st
                st.copy(
                    activity = st.activity.copy(
                        detail = cur.copy(
                            traceLoading = true,
                            traceError = null,
                            traceRequestSeq = reqSeq,
                        ),
                    ),
                )
            }
            try {
                val trace = api.getActivityTrace(paired.baseUrl, paired.credential, kind, id, limit = 80)
                _state.update { st ->
                    val cur = st.activity.detail ?: return@update st
                    if (cur.run.id != id || reqSeq != activityTraceRequestSeq) return@update st
                    st.copy(
                        activity = st.activity.copy(
                            detail = cur.copy(
                                trace = trace,
                                traceLoading = false,
                                traceError = null,
                                boardMessages = mergeBoardMessages(cur.boardMessages, trace.boardMessages),
                            ),
                        ),
                    )
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _state.update { st ->
                    val cur = st.activity.detail ?: return@update st
                    if (cur.run.id != id || reqSeq != activityTraceRequestSeq) return@update st
                    st.copy(
                        activity = st.activity.copy(
                            detail = cur.copy(
                                traceLoading = false,
                                traceError = e.message ?: "Failed to load trace",
                            ),
                        ),
                    )
                }
            }
        }
    }

    fun loadRunDiff(childId: String) {
        val ops = operationCoordinator ?: return
        val reqSeq = ++activityDiffRequestSeq
        scope.launch {
            _state.update { st ->
                val cur = st.activity.detail ?: return@update st
                st.copy(
                    activity = st.activity.copy(
                        detail = cur.copy(
                            diffLoading = true,
                            diffError = null,
                            diffRequestSeq = reqSeq,
                        ),
                    ),
                )
            }
            try {
                val outcome = ops.execute(
                    "children.diff",
                    input = buildJsonObject { put("id", childId) },
                    sessionId = _state.value.activeSessionId.ifBlank { null },
                )
                val data = (outcome as? OperationExecuteOutcome.Completed)?.result?.data
                val parsed = data?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<ChildDiffOutput>(it) }.getOrNull()
                }
                _state.update { st ->
                    val cur = st.activity.detail ?: return@update st
                    if (reqSeq != activityDiffRequestSeq) return@update st
                    st.copy(
                        activity = st.activity.copy(
                            detail = cur.copy(
                                diff = parsed,
                                diffLoading = false,
                                diffError = if (parsed == null) "No diff data returned" else null,
                            ),
                        ),
                    )
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _state.update { st ->
                    val cur = st.activity.detail ?: return@update st
                    if (reqSeq != activityDiffRequestSeq) return@update st
                    st.copy(
                        activity = st.activity.copy(
                            detail = cur.copy(
                                diffLoading = false,
                                diffError = e.message ?: "Failed to load diff",
                            ),
                        ),
                    )
                }
            }
        }
    }

    fun steerCommandRun(runId: String, message: String, target: String = "") {
        val clean = message.trim()
        val cleanTarget = target.trim()
        val ops = operationCoordinator ?: return
        if (runId.isBlank() || clean.isEmpty()) return
        scope.launch {
            _state.update { st ->
                val cur = st.activity.detail ?: return@update st
                st.copy(
                    activity = st.activity.copy(
                        detail = cur.copy(
                            busyAction = true,
                            actionMessage = null,
                            actionIsError = false,
                        ),
                    ),
                )
            }
            try {
                ops.execute(
                    "center.steer",
                    input = buildJsonObject {
                        put("run_id", runId)
                        put("message", clean)
                        if (cleanTarget.isNotBlank()) put("target", cleanTarget)
                    },
                    sessionId = _state.value.activeSessionId.ifBlank { null },
                )
                _state.update { st ->
                    val cur = st.activity.detail ?: return@update st
                    if (cur.run.id != runId) return@update st
                    st.copy(
                        activity = st.activity.copy(
                            detail = cur.copy(
                                busyAction = false,
                                actionMessage = if (cleanTarget.isNotBlank()) "Steer sent to $cleanTarget" else "Steer sent",
                                actionIsError = false,
                                steerSuccessSeq = cur.steerSuccessSeq + 1L,
                            ),
                        ),
                    )
                }
                refreshRunTrace("center", runId)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _state.update { st ->
                    val cur = st.activity.detail ?: return@update st
                    st.copy(
                        activity = st.activity.copy(
                            detail = cur.copy(
                                busyAction = false,
                                actionMessage = e.message ?: "Steer failed",
                                actionIsError = true,
                            ),
                        ),
                    )
                }
            }
        }
    }

    fun steerDelegatedRun(childId: String, message: String, interrupt: Boolean = false) {
        val clean = message.trim()
        val ops = operationCoordinator ?: return
        if (childId.isBlank() || clean.isEmpty()) return
        scope.launch {
            _state.update { st ->
                val cur = st.activity.detail ?: return@update st
                st.copy(
                    activity = st.activity.copy(
                        detail = cur.copy(
                            busyAction = true,
                            actionMessage = null,
                            actionIsError = false,
                        ),
                    ),
                )
            }
            val runKind = _state.value.activity.detail?.run?.kind?.ifBlank { "staff" } ?: "staff"
            try {
                val parentSession = _state.value.activity.detail?.run?.parentSessionId?.ifBlank { null }
                ops.execute(
                    "staff.message",
                    input = buildJsonObject {
                        put("child_id", childId)
                        put("message", clean)
                        put("interrupt", interrupt)
                        put("background", true)
                    },
                    sessionId = parentSession,
                )
                _state.update { st ->
                    val cur = st.activity.detail ?: return@update st
                    if (cur.run.id != childId) return@update st
                    st.copy(
                        activity = st.activity.copy(
                            detail = cur.copy(
                                busyAction = false,
                                actionMessage = if (interrupt) "Interrupted and steered persona" else "Follow-up sent",
                                actionIsError = false,
                                steerSuccessSeq = cur.steerSuccessSeq + 1L,
                            ),
                        ),
                    )
                }
                if (_state.value.activity.detail?.run?.id == childId) {
                    refreshRunTrace(runKind, childId)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _state.update { st ->
                    val cur = st.activity.detail ?: return@update st
                    if (cur.run.id != childId) return@update st
                    st.copy(
                        activity = st.activity.copy(
                            detail = cur.copy(
                                busyAction = false,
                                actionMessage = e.message ?: "Follow-up failed",
                                actionIsError = true,
                            ),
                        ),
                    )
                }
            }
        }
    }

    fun cancelActivityRun(kind: String, id: String, worker: String = "") {
        val ops = operationCoordinator ?: return
        val cleanWorker = worker.trim()
        scope.launch {
            _state.update { st ->
                val cur = st.activity.detail ?: return@update st
                st.copy(
                    activity = st.activity.copy(
                        detail = cur.copy(busyAction = true, actionMessage = null, actionIsError = false),
                    ),
                )
            }
            try {
                if (kind.equals("center", ignoreCase = true)) {
                    ops.execute(
                        "center.cancel",
                        input = buildJsonObject {
                            put("run_id", id)
                            if (cleanWorker.isNotBlank()) put("worker", cleanWorker)
                        },
                        sessionId = _state.value.activeSessionId.ifBlank { null },
                    )
                } else {
                    ops.execute(
                        "children.cancel",
                        input = buildJsonObject { put("id", id) },
                        sessionId = _state.value.activeSessionId.ifBlank { null },
                    )
                }
                val notice = if (cleanWorker.isNotBlank()) "Worker $cleanWorker cancelled" else "Run cancelled"
                _state.update { st ->
                    val cur = st.activity.detail ?: return@update st
                    st.copy(
                        activity = st.activity.copy(
                            detail = cur.copy(busyAction = false, actionMessage = notice, actionIsError = false),
                        ),
                    )
                }
                showToast(notice)
                refreshActivityRuns()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                val errMsg = e.message ?: "Failed to cancel run"
                _state.update { st ->
                    val cur = st.activity.detail ?: return@update st
                    st.copy(
                        activity = st.activity.copy(
                            detail = cur.copy(busyAction = false, actionMessage = errMsg, actionIsError = true),
                        ),
                    )
                }
                showToast(errMsg, isError = true)
            }
        }
    }

    fun retryFailedRun(run: ActivityRunItem, higherBudget: Boolean = false) {
        val ops = operationCoordinator
        if (run.kind.equals("staff", ignoreCase = true) && ops != null && run.agentId.isNotBlank()) {
            val nextBudget = if (higherBudget) {
                maxOf(run.budgetTokens * 2L, 128_000L).coerceAtMost(500_000L)
            } else {
                maxOf(run.budgetTokens, 64_000L)
            }
            scope.launch {
                try {
                    ops.execute(
                        "staff.delegate",
                        input = buildJsonObject {
                            put("agent_id", run.agentId)
                            put("task", run.taskSummary.ifBlank { "Retry previous task" })
                            put("background", true)
                            put("budget_tokens", nextBudget)
                        },
                        sessionId = run.parentSessionId.ifBlank { _state.value.activeSessionId.ifBlank { null } },
                    )
                    showToast("Delegated retry to ${run.displayName}")
                    refreshActivityRuns()
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    showToast(e.message ?: "Retry failed", isError = true)
                }
            }
        } else {
            val prompt = buildString {
                append("Retry the failed ")
                append(run.displayName)
                append(" task")
                if (higherBudget) append(" with a higher token budget")
                if (run.taskSummary.isNotBlank()) {
                    append(": ")
                    append(run.taskSummary)
                }
            }
            val targetSessionId = run.parentSessionId.ifBlank { _state.value.activeSessionId }
            dismissRunDetail()
            if (targetSessionId.isNotBlank() && targetSessionId != _state.value.activeSessionId) {
                val targetSession = _state.value.sessions.firstOrNull { it.id == targetSessionId }
                    ?: SessionSummary(id = targetSessionId)
                _state.update { st ->
                    st.copy(
                        route = AppRoute.CHAT,
                        activeSessionId = targetSession.id,
                        activePersona = targetSession.agentId.ifBlank { st.activePersona },
                        activeProjectId = targetSession.projectId?.takeIf { pid -> pid.isNotBlank() },
                    )
                }
                openSession(targetSession)
            } else if (_state.value.route != AppRoute.CHAT) {
                _state.update { it.copy(route = AppRoute.CHAT) }
            }
            sendMessage(prompt)
            showToast("Sent retry request")
        }
    }

    fun answerStaffClarification(
        tokenId: String,
        answer: String,
        onSuccess: () -> Unit = {},
    ) {
        val paired = _state.value.paired ?: return
        val clean = answer.trim()
        if (tokenId.isBlank() || clean.isEmpty()) return
        scope.launch {
            try {
                api.answerClarification(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    tokenId = tokenId,
                    request = AnswerClarificationRequest(freeText = clean),
                )
                _state.update { st ->
                    st.copy(
                        activity = st.activity.copy(
                            pendingStaffClarifications = st.activity.pendingStaffClarifications.filterNot { it.tokenId == tokenId },
                        ),
                    )
                }
                onSuccess()
                showToast("Answer sent to specialist")
                refreshActivityRuns()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to answer clarification", isError = true)
            }
        }
    }

    fun requestMergeWorktree(childId: String, strategy: String = "squash") {
        dismissRunDetail()
        val input = buildJsonObject {
            put("id", childId)
            put("strategy", strategy.ifBlank { "squash" })
        }
        openOperationConfirm(
            operationId = "children.merge",
            title = "Merge Worktree ($strategy)",
            input = input,
            sessionId = _state.value.activeSessionId.ifBlank { null },
            refreshTarget = "activity",
        )
    }

    fun requestDiscardWorktree(childId: String, force: Boolean = true) {
        dismissRunDetail()
        val input = buildJsonObject {
            put("id", childId)
            put("force", force)
        }
        openOperationConfirm(
            operationId = "children.discard",
            title = "Discard Worktree",
            input = input,
            sessionId = _state.value.activeSessionId.ifBlank { null },
            refreshTarget = "activity",
        )
    }

    fun openRewindSheet() {
        val sessionId = _state.value.activeSessionId
        if (sessionId.isBlank()) {
            showToast("No active session to rewind")
            return
        }
        val ops = operationCoordinator ?: run {
            showToast("Operations unavailable", isError = true)
            return
        }
        _state.update {
            it.copy(rewindSheet = RewindSheetState(sessionId = sessionId, loading = true))
        }
        scope.launch {
            try {
                val input = buildJsonObject { put("session", sessionId) }
                val outcome = ops.execute("sessions.rewind", input = input, sessionId = sessionId)
                val data = (outcome as? OperationExecuteOutcome.Completed)?.result?.data
                val parsed = data?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<RewindResult>(it) }.getOrNull()
                }
                val checkpoints = parsed?.checkpoints.orEmpty()
                _state.update { st ->
                    val cur = st.rewindSheet ?: return@update st
                    st.copy(
                        rewindSheet = cur.copy(
                            checkpoints = checkpoints,
                            loading = false,
                            error = null,
                        ),
                    )
                }
            } catch (e: Exception) {
                _state.update { st ->
                    val cur = st.rewindSheet ?: return@update st
                    st.copy(rewindSheet = cur.copy(loading = false, error = e.message ?: "Failed to load checkpoints"))
                }
            }
        }
    }

    fun dismissRewindSheet() {
        _state.update { it.copy(rewindSheet = null) }
    }

    fun selectRewindCheckpoint(checkpointId: String, mode: String? = null) {
        val cur = _state.value.rewindSheet ?: return
        val nextMode = (mode ?: cur.mode).trim().lowercase().takeIf { it in setOf("both", "chat", "workspace") } ?: "both"
        val ops = operationCoordinator ?: return
        _state.update { st ->
            val sheet = st.rewindSheet ?: return@update st
            st.copy(
                rewindSheet = sheet.copy(
                    selectedCheckpointId = checkpointId,
                    mode = nextMode,
                    previewLoading = true,
                    previewDiff = null,
                    previewError = null,
                ),
            )
        }
        scope.launch {
            try {
                val input = buildJsonObject {
                    put("session", cur.sessionId)
                    put("target", checkpointId)
                    put("mode", nextMode)
                    put("dry_run", true)
                }
                val outcome = ops.execute("sessions.rewind", input = input, sessionId = cur.sessionId)
                val data = (outcome as? OperationExecuteOutcome.Completed)?.result?.data
                val parsed = data?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<RewindResult>(it) }.getOrNull()
                }
                _state.update { st ->
                    val sheet = st.rewindSheet ?: return@update st
                    st.copy(
                        rewindSheet = sheet.copy(
                            previewLoading = false,
                            previewDiff = parsed?.workspaceDiff,
                            previewError = null,
                        ),
                    )
                }
            } catch (e: Exception) {
                _state.update { st ->
                    val sheet = st.rewindSheet ?: return@update st
                    st.copy(rewindSheet = sheet.copy(previewLoading = false, previewError = e.message ?: "Preview failed"))
                }
            }
        }
    }

    fun selectRewindMode(mode: String) {
        val cur = _state.value.rewindSheet ?: return
        val normalized = mode.trim().lowercase().takeIf { it in setOf("both", "chat", "workspace") } ?: "both"
        val selected = cur.selectedCheckpointId
        if (selected != null) {
            selectRewindCheckpoint(selected, normalized)
        } else {
            _state.update { st ->
                val sheet = st.rewindSheet ?: return@update st
                st.copy(rewindSheet = sheet.copy(mode = normalized))
            }
        }
    }

    fun confirmRewindWithBiometrics() {
        val cur = _state.value.rewindSheet ?: return
        val target = cur.selectedCheckpointId ?: return
        val input = buildJsonObject {
            put("session", cur.sessionId)
            put("target", target)
            put("mode", cur.mode)
            put("dry_run", false)
        }
        openOperationConfirm(
            operationId = "sessions.rewind",
            title = "Rewind Session",
            input = input,
            sessionId = cur.sessionId,
        )
    }

    fun onCameraPermissionChanged(granted: Boolean) {
        _state.update { st ->
            st.copy(talk = st.talk.copy(cameraPermissionGranted = granted))
        }
    }

    fun toggleTalkCamera() {
        val cur = _state.value.talk
        if (!cur.visionCapabilityGranted) {
            showToast("Live vision requires the vision capability on this device", isError = true)
            return
        }
        if (cur.visionSource == TalkVisionSource.CAMERA_BACK || cur.visionSource == TalkVisionSource.CAMERA_FRONT) {
            stopTalkVision()
            return
        }
        activateTalkVision(TalkVisionSource.CAMERA_BACK)
    }

    fun flipTalkCamera() {
        val cur = _state.value.talk
        val next = when (cur.visionSource) {
            TalkVisionSource.CAMERA_BACK -> TalkVisionSource.CAMERA_FRONT
            TalkVisionSource.CAMERA_FRONT -> TalkVisionSource.CAMERA_BACK
            else -> return
        }
        _state.update { st -> st.copy(talk = st.talk.copy(visionSource = next)) }
    }

    fun startTalkScreenShare() {
        val cur = _state.value.talk
        if (!cur.visionCapabilityGranted) {
            showToast("Screen share requires the vision capability on this device", isError = true)
            return
        }
        activateTalkVision(TalkVisionSource.SCREEN)
    }

    fun toggleTalkScreenShare() {
        val cur = _state.value.talk
        if (!cur.visionCapabilityGranted) {
            showToast("Screen share requires the vision capability on this device", isError = true)
            return
        }
        if (cur.visionSource == TalkVisionSource.SCREEN) {
            stopTalkVision()
            return
        }
        activateTalkVision(TalkVisionSource.SCREEN)
    }

    fun stopTalkVision() {
        videoRateLimiter.reset()
        _state.update { st ->
            st.copy(
                talk = st.talk.copy(
                    visionSource = TalkVisionSource.NONE,
                ),
            )
        }
    }

    private fun activateTalkVision(source: TalkVisionSource) {
        val cur = _state.value
        if (!cur.talk.visionCapabilityGranted) return
        val needsRestartForVision = cur.talk.active && !cur.talk.visionActive
        _state.update { st ->
            st.copy(
                talk = st.talk.copy(
                    visionSource = source,
                    visionTainted = st.talk.visionTainted || st.talk.visionActive,
                ),
            )
        }
        if (needsRestartForVision) {
            val sid = cur.talk.sessionId.ifBlank { cur.activeSessionId }
            val persona = cur.activePersona.ifBlank { "main" }
            scope.launch {
                sendTalkStartFrame(sid, persona, cur.talkPreferences, visionEnabledOverride = true)
            }
        }
    }

    fun onTalkVideoFrameCaptured(
        jpegBytes: ByteArray,
        width: Int,
        height: Int,
        flags: Byte = 0,
    ) {
        val cur = _state.value.talk
        if (!cur.active || !cur.visionCapabilityGranted || !cur.visionActive || cur.visionSource == TalkVisionSource.NONE) return
        val isSnapshot = (flags.toInt() and BinaryVideoFrame.FLAG_SNAPSHOT.toInt()) != 0
        if (!videoRateLimiter.tryAcquire(nowMs(), force = isSnapshot)) return
        if (jpegBytes.isEmpty() || jpegBytes.size > BinaryVideoFrame.MAX_PAYLOAD_BYTES) return
        if (width !in 1..BinaryVideoFrame.MAX_DIMENSION || height !in 1..BinaryVideoFrame.MAX_DIMENSION) return
        val seq = ++videoFrameSeq
        val frame = BinaryVideoFrame(
            tag = BinaryVideoFrame.TAG_IN,
            flags = flags,
            seq = seq,
            codecId = BinaryVideoFrame.CODEC_JPEG,
            width = width.toUShort(),
            height = height.toUShort(),
            payload = jpegBytes,
        )
        _state.update { st ->
            if (st.talk.visionTainted) st else st.copy(talk = st.talk.copy(visionTainted = true))
        }
        scope.launch {
            sendVideoBinaryFrame(frame)
        }
    }

    fun cancelTalkWorker(callId: String) {
        val talk = _state.value.talk
        if (talk.talkId.isBlank() || callId.isBlank()) return
        scope.launch {
            val payload = AuraWireJson.encodeToJsonElement(
                TalkWorkerCancelPayload.serializer(),
                TalkWorkerCancelPayload(talkId = talk.talkId, callId = callId),
            )
            sendAudioJsonFrame("talk.worker_cancel", talk.sessionId.ifBlank { null }, payload)
        }
    }

    private fun stopSetupBackgroundJobs() {
        setupLocalPollJob?.cancel()
        setupLocalPollJob = null
        setupAiCheckJob?.cancel()
        setupAiCheckJob = null
        setupRateLimitJob?.cancel()
        setupRateLimitJob = null
    }

    fun checkSetupProgressIfNeeded(paired: PairedDeviceState) {
        if (!paired.capabilities.any { it.equals("config_admin", ignoreCase = true) }) {
            return
        }
        val reqSeq = ++setupProgressCheckSeq
        scope.launch {
            try {
                val progress = api.getSetupProgress(paired.baseUrl, paired.credential)
                if (reqSeq != setupProgressCheckSeq) return@launch
                if (progress.needsAi) {
                    applySetupProgressForStep2(paired, progress, routeToWizard = true)
                }
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
            }
        }
    }

    private fun applySetupProgressForStep2(
        paired: PairedDeviceState,
        progress: SetupProgressResponse,
        routeToWizard: Boolean,
    ) {
        val current = _state.value
        val curWiz = current.setupWizard
        val keepCurrentStep = current.route == AppRoute.SETUP_WIZARD && (
            curWiz.step == SetupWizardStep.AI_WORKS ||
                curWiz.step == SetupWizardStep.BASICS ||
                curWiz.step == SetupWizardStep.RESTARTING ||
                curWiz.step == SetupWizardStep.READY
            )
        val defaultTz = ClientRuntimeInfo.defaultTimeZoneId
        val resolvedTz = progress.timeZone.trim().ifBlank {
            curWiz.timeZoneId.ifBlank { defaultTz }
        }
        val resolvedApproval = progress.approvalMode.trim().ifBlank { "auto_safe" }
        val resolvedOwnerName = when {
            "owner.name" in progress.locked -> progress.ownerName
            curWiz.ownerName.isNotBlank() -> curWiz.ownerName
            else -> progress.ownerName
        }
        val managedFile = progress.configFile.trim().ifBlank { null }
        val lockedSet = progress.locked.map { it.trim() }.filter { it.isNotEmpty() }.toSet()
        val nextStep = if (keepCurrentStep) curWiz.step else SetupWizardStep.CHOOSE_AI
        val blocked = managedFile != null || hasLockedModelFields(lockedSet)

        _state.update { st ->
            st.copy(
                route = if (routeToWizard) AppRoute.SETUP_WIZARD else st.route,
                setupWizard = st.setupWizard.copy(
                    step = nextStep,
                    claimedDeviceId = paired.deviceId,
                    serverFingerprint = paired.serverFingerprint,
                    managedConfigFile = managedFile,
                    lockedFields = lockedSet,
                    ownerName = resolvedOwnerName,
                    timeZoneId = resolvedTz,
                    localTimeFormatted = ClientRuntimeInfo.formatLocalTime(resolvedTz),
                    approvalMode = resolvedApproval,
                    connectionLost = false,
                    error = null,
                ),
            )
        }
        if (!blocked && nextStep == SetupWizardStep.CHOOSE_AI) {
            startSetupLocalAiPolling()
        }
    }

    fun openSetupWizard(prefillUri: String = "") {
        stopSetupBackgroundJobs()
        val paired = _state.value.paired
        if (paired != null) {
            if (!paired.capabilities.any { it.equals("config_admin", ignoreCase = true) }) {
                _state.update { st ->
                    st.copy(
                        route = AppRoute.SETUP_WIZARD,
                        setupWizard = SetupWizardUiState(
                            step = SetupWizardStep.START,
                            startMode = SetupStartMode.NO_AI_NON_OWNER,
                            claimedDeviceId = paired.deviceId,
                            serverFingerprint = paired.serverFingerprint,
                            deviceName = deviceNameProvider(),
                        ),
                    )
                }
                return
            }
            _state.update { st ->
                st.copy(
                    route = AppRoute.SETUP_WIZARD,
                    setupWizard = st.setupWizard.copy(
                        step = SetupWizardStep.START,
                        startMode = SetupStartMode.LOADING_STATUS,
                        claimedDeviceId = paired.deviceId,
                        serverFingerprint = paired.serverFingerprint,
                        deviceName = st.setupWizard.deviceName.ifBlank { deviceNameProvider() },
                        error = null,
                        notice = null,
                        connectionLost = false,
                    ),
                )
            }
            scope.launch {
                try {
                    val progress = api.getSetupProgress(paired.baseUrl, paired.credential)
                    if (progress.needsAi) {
                        applySetupProgressForStep2(paired, progress, routeToWizard = true)
                    } else {
                        enterSetupReadyAndBootstrap(paired)
                    }
                } catch (c: CancellationException) {
                    throw c
                } catch (e: AppApiException) {
                    if (e.statusCode == 403) {
                        _state.update { st ->
                            st.copy(
                                setupWizard = st.setupWizard.copy(
                                    step = SetupWizardStep.START,
                                    startMode = SetupStartMode.NO_AI_NON_OWNER,
                                    error = null,
                                ),
                            )
                        }
                    } else {
                        _state.update { st ->
                            st.copy(
                                setupWizard = st.setupWizard.copy(
                                    connectionLost = true,
                                    error = e.message.ifBlank { "Can't reach Aura. What you typed is still here." },
                                ),
                            )
                        }
                    }
                } catch (_: Exception) {
                    _state.update { st ->
                        st.copy(
                            setupWizard = st.setupWizard.copy(
                                connectionLost = true,
                                error = null,
                            ),
                        )
                    }
                }
            }
            return
        }

        val candidateUri = prefillUri.trim().ifBlank { _state.value.setupWizard.setupUriInput.trim() }
        val parsed = runCatching { SetupUri.parse(candidateUri) }.getOrNull()
        if (parsed == null) {
            _state.update { st ->
                st.copy(
                    route = AppRoute.SETUP_WIZARD,
                    setupWizard = SetupWizardUiState(
                        step = SetupWizardStep.START,
                        startMode = SetupStartMode.LINK_MISSING_OR_EXPIRED,
                        setupUriInput = candidateUri,
                        showPasteLinkField = candidateUri.isNotBlank(),
                        deviceName = deviceNameProvider(),
                    ),
                )
            }
            return
        }

        _state.update { st ->
            st.copy(
                route = AppRoute.SETUP_WIZARD,
                setupWizard = SetupWizardUiState(
                    step = SetupWizardStep.START,
                    startMode = SetupStartMode.LOADING_STATUS,
                    setupUriInput = candidateUri,
                    serverFingerprint = parsed.serverFingerprint,
                    deviceName = deviceNameProvider(),
                ),
            )
        }
        probeSetupStartStatus(parsed.serverUrl, parsed.serverFingerprint)
    }

    private fun probeSetupStartStatus(serverUrl: String, expectedFingerprint: String) {
        scope.launch {
            try {
                val status = api.getSetupStatus(serverUrl)
                val fp = status.serverFingerprint.trim().lowercase().ifBlank { expectedFingerprint }
                _state.update { st ->
                    st.copy(
                        setupWizard = st.setupWizard.copy(
                            startMode = if (status.unclaimed) {
                                SetupStartMode.READY_TO_CLAIM
                            } else {
                                SetupStartMode.ALREADY_CLAIMED
                            },
                            serverFingerprint = fp,
                            connectionLost = false,
                            error = null,
                        ),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                when {
                    e.statusCode == 410 || e.errorCode == "setup_already_claimed" -> {
                        _state.update { st ->
                            st.copy(
                                setupWizard = st.setupWizard.copy(
                                    startMode = SetupStartMode.ALREADY_CLAIMED,
                                    connectionLost = false,
                                    error = null,
                                ),
                            )
                        }
                    }
                    e.statusCode == 429 || e.errorCode == "rate_limited" -> {
                        startSetupRateLimitCountdown()
                    }
                    else -> {
                        _state.update { st ->
                            st.copy(
                                setupWizard = st.setupWizard.copy(
                                    startMode = SetupStartMode.READY_TO_CLAIM,
                                    connectionLost = true,
                                    error = null,
                                ),
                            )
                        }
                    }
                }
            } catch (_: Exception) {
                _state.update { st ->
                    st.copy(
                        setupWizard = st.setupWizard.copy(
                            startMode = SetupStartMode.READY_TO_CLAIM,
                            connectionLost = true,
                            error = null,
                        ),
                    )
                }
            }
        }
    }

    private fun startSetupRateLimitCountdown(seconds: Int = 60) {
        setupRateLimitJob?.cancel()
        _state.update { st ->
            st.copy(
                setupWizard = st.setupWizard.copy(
                    rateLimitSecondsRemaining = seconds,
                    claimBusy = false,
                    error = null,
                ),
            )
        }
        setupRateLimitJob = scope.launch {
            var remaining = seconds
            while (remaining > 0) {
                delay(1_000L)
                remaining--
                _state.update { st ->
                    st.copy(setupWizard = st.setupWizard.copy(rateLimitSecondsRemaining = remaining))
                }
            }
        }
    }

    fun updateSetupWizardUri(uri: String) {
        val trimmed = uri.trim()
        val parsed = runCatching { SetupUri.parse(trimmed) }.getOrNull()
        _state.update { st ->
            val cur = st.setupWizard
            st.copy(
                setupWizard = cur.copy(
                    setupUriInput = uri,
                    serverFingerprint = parsed?.serverFingerprint ?: cur.serverFingerprint,
                    startMode = if (parsed != null && cur.startMode == SetupStartMode.LINK_MISSING_OR_EXPIRED) {
                        SetupStartMode.READY_TO_CLAIM
                    } else {
                        cur.startMode
                    },
                    connectionLost = false,
                    error = null,
                ),
            )
        }
    }

    fun toggleSetupPasteLinkField(show: Boolean) {
        _state.update { st ->
            st.copy(setupWizard = st.setupWizard.copy(showPasteLinkField = show, error = null))
        }
    }

    fun toggleSetupTechnicalDetails(show: Boolean) {
        _state.update { st ->
            st.copy(setupWizard = st.setupWizard.copy(showTechnicalDetails = show))
        }
    }

    fun claimSetupOwnerDevice() {
        val coord = configControlCoordinator ?: return
        val wiz = _state.value.setupWizard
        val parsed = runCatching { SetupUri.parse(wiz.setupUriInput) }.getOrNull()
        if (parsed == null) {
            _state.update { st ->
                st.copy(
                    setupWizard = st.setupWizard.copy(
                        startMode = SetupStartMode.LINK_MISSING_OR_EXPIRED,
                        showPasteLinkField = true,
                        claimBusy = false,
                        error = "This doesn't look like a valid setup link. Copy the full link from your computer and paste it here.",
                    ),
                )
            }
            return
        }
        scope.launch {
            _state.update { st ->
                st.copy(
                    setupWizard = st.setupWizard.copy(
                        claimBusy = true,
                        connectionLost = false,
                        error = null,
                        notice = null,
                    ),
                )
            }
            try {
                val paired = coord.claimSetupOwner(
                    rawSetupUri = wiz.setupUriInput,
                    deviceName = wiz.deviceName.ifBlank { deviceNameProvider() },
                    platform = platformName,
                )
                _state.update { st ->
                    st.copy(
                        paired = paired,
                        setupWizard = st.setupWizard.copy(
                            claimedDeviceId = paired.deviceId,
                            serverFingerprint = paired.serverFingerprint,
                            claimBusy = false,
                            connectionLost = false,
                            error = null,
                        ),
                    )
                }
                val progress = try {
                    api.getSetupProgress(paired.baseUrl, paired.credential)
                } catch (c: CancellationException) {
                    throw c
                } catch (_: Exception) {
                    SetupProgressResponse(needsAi = true, approvalMode = "auto_safe")
                }
                if (progress.needsAi) {
                    applySetupProgressForStep2(paired, progress, routeToWizard = true)
                } else {
                    enterSetupReadyAndBootstrap(paired)
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                when {
                    e.statusCode == 410 || e.errorCode == "setup_already_claimed" -> {
                        _state.update { st ->
                            st.copy(
                                setupWizard = st.setupWizard.copy(
                                    startMode = SetupStartMode.ALREADY_CLAIMED,
                                    claimBusy = false,
                                    error = null,
                                ),
                            )
                        }
                    }
                    e.statusCode == 401 ||
                        e.errorCode == "setup_token_expired" ||
                        e.errorCode == "setup_token_invalid" -> {
                        _state.update { st ->
                            st.copy(
                                setupWizard = st.setupWizard.copy(
                                    startMode = SetupStartMode.LINK_MISSING_OR_EXPIRED,
                                    claimBusy = false,
                                    error = null,
                                ),
                            )
                        }
                    }
                    e.statusCode == 429 || e.errorCode == "rate_limited" -> {
                        startSetupRateLimitCountdown()
                    }
                    else -> {
                        _state.update { st ->
                            st.copy(
                                setupWizard = st.setupWizard.copy(
                                    claimBusy = false,
                                    error = e.message.ifBlank { "Couldn't finish claiming Aura." },
                                ),
                            )
                        }
                    }
                }
            } catch (e: SecurityException) {
                _state.update { st ->
                    st.copy(
                        setupWizard = st.setupWizard.copy(
                            claimBusy = false,
                            error = e.message?.ifBlank { null } ?: "Verification was cancelled. Try again when ready.",
                        ),
                    )
                }
            } catch (_: Exception) {
                _state.update { st ->
                    st.copy(
                        setupWizard = st.setupWizard.copy(
                            claimBusy = false,
                            connectionLost = true,
                            error = null,
                        ),
                    )
                }
            }
        }
    }

    fun startSetupLocalAiPolling() {
        val paired = _state.value.paired ?: return
        setupLocalPollJob?.cancel()
        setupLocalPollJob = scope.launch {
            _state.update { st ->
                st.copy(setupWizard = st.setupWizard.copy(localAiLoading = true))
            }
            while (true) {
                val cur = _state.value
                if (cur.route != AppRoute.SETUP_WIZARD ||
                    cur.setupWizard.step != SetupWizardStep.CHOOSE_AI ||
                    cur.setupWizard.isManagedFileBlocked
                ) {
                    break
                }
                val response = try {
                    api.getAiLocal(paired.baseUrl, paired.credential)
                } catch (c: CancellationException) {
                    throw c
                } catch (_: Exception) {
                    null
                }
                if (response != null) {
                    _state.update { st ->
                        st.copy(setupWizard = applyLocalAiResponse(st.setupWizard, response))
                    }
                    if (response.state.equals("running", ignoreCase = true)) {
                        break
                    }
                } else {
                    _state.update { st ->
                        st.copy(setupWizard = st.setupWizard.copy(localAiLoading = false))
                    }
                }
                delay(SETUP_LOCAL_POLL_INTERVAL_MS)
            }
        }
    }

    fun selectSetupProvider(option: SetupProviderOption) {
        _state.update { st ->
            val cur = st.setupWizard
            val changed = cur.selectedProvider != option
            val nextModel = when {
                !changed -> cur.selectedModelId
                option == SetupProviderOption.OLLAMA -> cur.localAiRecommended
                else -> ""
            }
            st.copy(
                setupWizard = cur.copy(
                    selectedProvider = option,
                    userPickedProvider = true,
                    showAnotherProvider = cur.showAnotherProvider || option.isSecondary,
                    selectedModelId = nextModel,
                    pendingCheckModelId = null,
                    checkResult = if (changed) null else cur.checkResult,
                    needsPrivateEndpointConfirm = false,
                    allowPrivateEndpoint = false,
                    showModelPicker = false,
                    connectionLost = false,
                    error = null,
                    notice = null,
                ),
            )
        }
    }

    fun clearSetupProvider() {
        setupAiCheckJob?.cancel()
        setupAiCheckJob = null
        _state.update { st ->
            st.copy(
                setupWizard = st.setupWizard.copy(
                    step = SetupWizardStep.CHOOSE_AI,
                    selectedProvider = null,
                    userPickedProvider = true,
                    selectedModelId = "",
                    pendingCheckModelId = null,
                    checkBusy = false,
                    checkResult = null,
                    needsPrivateEndpointConfirm = false,
                    allowPrivateEndpoint = false,
                    showModelPicker = false,
                    showLimitEditor = false,
                    connectionLost = false,
                    error = null,
                    notice = null,
                ),
            )
        }
        startSetupLocalAiPolling()
    }

    fun toggleSetupAnotherProvider(show: Boolean) {
        _state.update { st ->
            st.copy(setupWizard = st.setupWizard.copy(showAnotherProvider = show))
        }
    }

    fun updateSetupApiKey(apiKey: String) {
        _state.update { st ->
            st.copy(
                setupWizard = st.setupWizard.copy(
                    apiKey = apiKey,
                    checkResult = null,
                    connectionLost = false,
                    error = null,
                ),
            )
        }
    }

    fun selectSetupCustomProtocol(protocol: SetupCustomProtocol) {
        _state.update { st ->
            st.copy(
                setupWizard = st.setupWizard.copy(
                    customProtocol = protocol,
                    checkResult = null,
                    needsPrivateEndpointConfirm = false,
                    error = null,
                ),
            )
        }
    }

    fun updateSetupCustomBaseUrl(baseUrl: String) {
        _state.update { st ->
            st.copy(
                setupWizard = st.setupWizard.copy(
                    customBaseUrl = baseUrl,
                    checkResult = null,
                    needsPrivateEndpointConfirm = false,
                    allowPrivateEndpoint = false,
                    error = null,
                ),
            )
        }
    }

    fun updateSetupModelId(modelId: String) {
        _state.update { st ->
            st.copy(
                setupWizard = st.setupWizard.copy(
                    selectedModelId = modelId,
                    error = null,
                ),
            )
        }
    }

    fun toggleSetupModelPicker(show: Boolean) {
        _state.update { st ->
            st.copy(setupWizard = st.setupWizard.copy(showModelPicker = show))
        }
    }

    fun runSetupAiCheck(
        modelOverride: String? = null,
        giveMoreRoom: Boolean = false,
        confirmPrivateEndpoint: Boolean = false,
    ) {
        val coord = configControlCoordinator ?: return
        val wiz = _state.value.setupWizard
        val provider = wiz.selectedProvider ?: return
        val pendingOverride = modelOverride?.trim()?.ifBlank { null }
        val modelToCheck = pendingOverride
            ?: wiz.pendingCheckModelId?.trim()?.ifBlank { null }
            ?: wiz.selectedModelId.trim().ifBlank { null }
        val effectiveConfirmPrivate = confirmPrivateEndpoint || wiz.allowPrivateEndpoint
        val isLocalCheck = provider.isLocal
        val busyLabel = modelToCheck ?: wiz.localAiRecommended.ifBlank { provider.providerName }

        setupAiCheckJob?.cancel()
        setupAiCheckJob = scope.launch {
            _state.update { st ->
                st.copy(
                    setupWizard = st.setupWizard.copy(
                        pendingCheckModelId = pendingOverride ?: st.setupWizard.pendingCheckModelId,
                        checkBusy = true,
                        checkBusyLocal = isLocalCheck,
                        checkBusyModelLabel = busyLabel,
                        needsPrivateEndpointConfirm = false,
                        connectionLost = false,
                        error = null,
                        notice = null,
                    ),
                )
            }
            val request = AiCheckRequest(
                provider = provider.id,
                protocol = if (provider == SetupProviderOption.CUSTOM) wiz.customProtocol.id else null,
                baseUrl = if (provider == SetupProviderOption.CUSTOM) wiz.customBaseUrl.trim().ifBlank { null } else null,
                apiKey = if (provider.isLocal) null else wiz.apiKey.trim().ifBlank { null },
                model = modelToCheck,
                giveMoreRoom = giveMoreRoom && provider.isLocal,
                allowPrivateEndpoint = effectiveConfirmPrivate,
            )
            try {
                val res = coord.checkAi(
                    request = request,
                    requirePrivateUnlock = effectiveConfirmPrivate,
                )
                val resolvedModel = res.model.trim().ifBlank { modelToCheck.orEmpty() }
                if (res.ok) {
                    setupLocalPollJob?.cancel()
                    setupLocalPollJob = null
                    _state.update { st ->
                        st.copy(
                            setupWizard = st.setupWizard.copy(
                                step = SetupWizardStep.AI_WORKS,
                                selectedModelId = resolvedModel,
                                pendingCheckModelId = null,
                                checkBusy = false,
                                checkResult = res,
                                allowPrivateEndpoint = effectiveConfirmPrivate,
                                needsPrivateEndpointConfirm = false,
                                showModelPicker = false,
                                showLimitEditor = false,
                                connectionLost = false,
                                error = null,
                            ),
                        )
                    }
                } else {
                    val isChooseModel = res.problem.equals("choose_model", ignoreCase = true)
                    _state.update { st ->
                        val cur = st.setupWizard
                        val keepExistingModel = cur.step == SetupWizardStep.AI_WORKS && cur.selectedModelId.isNotBlank()
                        st.copy(
                            setupWizard = cur.copy(
                                selectedModelId = if (keepExistingModel) cur.selectedModelId else resolvedModel,
                                pendingCheckModelId = modelToCheck,
                                checkBusy = false,
                                checkResult = res,
                                allowPrivateEndpoint = effectiveConfirmPrivate,
                                showModelPicker = isChooseModel,
                                connectionLost = false,
                                error = null,
                            ),
                        )
                    }
                }
            } catch (c: CancellationException) {
                _state.update { st ->
                    st.copy(
                        setupWizard = st.setupWizard.copy(
                            checkBusy = false,
                            pendingCheckModelId = null,
                        ),
                    )
                }
                throw c
            } catch (e: AppApiException) {
                when {
                    e.statusCode == 403 && (e.errorCode == "unlock_required" || e.errorCode == "config_unlock_required") -> {
                        _state.update { st ->
                            st.copy(
                                setupWizard = st.setupWizard.copy(
                                    checkBusy = false,
                                    needsPrivateEndpointConfirm = true,
                                    error = null,
                                ),
                            )
                        }
                    }
                    e.statusCode == 429 || e.errorCode == "rate_limited" -> {
                        _state.update { st ->
                            st.copy(
                                setupWizard = st.setupWizard.copy(
                                    checkBusy = false,
                                    error = "Too many tries. Wait a minute.",
                                ),
                            )
                        }
                        startSetupRateLimitCountdown()
                    }
                    e.statusCode == 409 && e.errorCode == "check_running" -> {
                        _state.update { st ->
                            st.copy(
                                setupWizard = st.setupWizard.copy(
                                    checkBusy = false,
                                    error = "A check is already running. Wait a moment and try again.",
                                ),
                            )
                        }
                    }
                    else -> {
                        _state.update { st ->
                            st.copy(
                                setupWizard = st.setupWizard.copy(
                                    checkBusy = false,
                                    error = e.message.ifBlank { "Couldn't check this AI right now." },
                                ),
                            )
                        }
                    }
                }
            } catch (_: SecurityException) {
                _state.update { st ->
                    st.copy(
                        setupWizard = st.setupWizard.copy(
                            checkBusy = false,
                            pendingCheckModelId = null,
                            notice = "Confirmation was cancelled.",
                        ),
                    )
                }
            } catch (_: Exception) {
                _state.update { st ->
                    st.copy(
                        setupWizard = st.setupWizard.copy(
                            checkBusy = false,
                            connectionLost = true,
                            error = null,
                        ),
                    )
                }
            }
        }
    }

    fun cancelSetupAiCheck() {
        setupAiCheckJob?.cancel()
        setupAiCheckJob = null
        _state.update { st ->
            st.copy(
                setupWizard = st.setupWizard.copy(
                    checkBusy = false,
                    pendingCheckModelId = null,
                ),
            )
        }
    }

    fun selectSetupModelAndRecheck(modelId: String) {
        val clean = modelId.trim()
        if (clean.isEmpty()) return
        val allowPrivate = _state.value.setupWizard.allowPrivateEndpoint
        _state.update { st ->
            st.copy(
                setupWizard = st.setupWizard.copy(
                    pendingCheckModelId = clean,
                    showModelPicker = false,
                ),
            )
        }
        runSetupAiCheck(modelOverride = clean, confirmPrivateEndpoint = allowPrivate)
    }

    fun toggleSetupLimitEditor(show: Boolean) {
        _state.update { st ->
            st.copy(
                setupWizard = st.setupWizard.copy(
                    showLimitEditor = show,
                    dailyLimitDraft = if (show) st.setupWizard.dailyLimitDollars.toString() else st.setupWizard.dailyLimitDraft,
                ),
            )
        }
    }

    fun updateSetupDailyLimitDraft(raw: String) {
        val digits = raw.filter(Char::isDigit).take(4)
        val parsed = digits.toIntOrNull()
        _state.update { st ->
            val cur = st.setupWizard
            st.copy(
                setupWizard = cur.copy(
                    dailyLimitDraft = digits,
                    dailyLimitDollars = if (parsed != null && parsed in MIN_SETUP_DAILY_LIMIT_DOLLARS..MAX_SETUP_DAILY_LIMIT_DOLLARS) {
                        parsed
                    } else {
                        cur.dailyLimitDollars
                    },
                    error = null,
                ),
            )
        }
    }

    fun continueSetupToBasics() {
        val wiz = _state.value.setupWizard
        val res = wiz.checkResult
        if (!wiz.isVerifiedAiReady) {
            _state.update { st ->
                st.copy(setupWizard = st.setupWizard.copy(error = "Check a working model before continuing."))
            }
            return
        }
        if (res != null && !res.local && res.priceKnown && !wiz.isDailyLimitLocked && !wiz.isDailyLimitValid) {
            _state.update { st ->
                st.copy(setupWizard = st.setupWizard.copy(error = wiz.dailyLimitValidationError))
            }
            return
        }
        val tz = wiz.timeZoneId.ifBlank { ClientRuntimeInfo.defaultTimeZoneId }
        _state.update { st ->
            st.copy(
                setupWizard = st.setupWizard.copy(
                    step = SetupWizardStep.BASICS,
                    timeZoneId = tz,
                    localTimeFormatted = ClientRuntimeInfo.formatLocalTime(tz),
                    showLimitEditor = false,
                    showModelPicker = false,
                    error = null,
                    notice = null,
                ),
            )
        }
    }

    fun navigateSetupStepBack() {
        val st = _state.value
        val wiz = st.setupWizard
        when (wiz.step) {
            SetupWizardStep.BASICS -> {
                _state.update {
                    it.copy(
                        setupWizard = it.setupWizard.copy(
                            step = if (it.setupWizard.checkResult?.ok == true) {
                                SetupWizardStep.AI_WORKS
                            } else {
                                SetupWizardStep.CHOOSE_AI
                            },
                            error = null,
                            notice = null,
                        ),
                    )
                }
            }
            SetupWizardStep.AI_WORKS -> {
                _state.update {
                    it.copy(
                        setupWizard = it.setupWizard.copy(
                            step = SetupWizardStep.CHOOSE_AI,
                            showModelPicker = false,
                            showLimitEditor = false,
                            error = null,
                            notice = null,
                        ),
                    )
                }
                startSetupLocalAiPolling()
            }
            SetupWizardStep.CHOOSE_AI -> {
                stopSetupBackgroundJobs()
                if (st.paired != null) {
                    navigate(AppRoute.CHAT)
                } else {
                    _state.update {
                        it.copy(setupWizard = it.setupWizard.copy(step = SetupWizardStep.START, error = null))
                    }
                }
            }
            SetupWizardStep.RESTARTING -> Unit
            SetupWizardStep.START, SetupWizardStep.READY -> {
                stopSetupBackgroundJobs()
                navigate(if (st.paired != null) AppRoute.CHAT else AppRoute.ONBOARDING)
            }
        }
    }

    fun updateSetupOwnerName(name: String) {
        _state.update { st ->
            st.copy(setupWizard = st.setupWizard.copy(ownerName = name, error = null))
        }
    }

    fun selectSetupApprovalMode(mode: String) {
        val clean = if (mode == "strict") "strict" else "auto_safe"
        _state.update { st ->
            st.copy(setupWizard = st.setupWizard.copy(approvalMode = clean, error = null))
        }
    }

    fun toggleSetupTimeZonePicker(show: Boolean) {
        _state.update { st ->
            st.copy(setupWizard = st.setupWizard.copy(showTimeZonePicker = show))
        }
    }

    fun selectSetupTimeZone(timeZoneId: String) {
        val clean = timeZoneId.trim().ifBlank { ClientRuntimeInfo.defaultTimeZoneId }
        _state.update { st ->
            st.copy(
                setupWizard = st.setupWizard.copy(
                    timeZoneId = clean,
                    localTimeFormatted = ClientRuntimeInfo.formatLocalTime(clean),
                    showTimeZonePicker = false,
                    error = null,
                ),
            )
        }
    }

    fun finishSetupWizard() {
        val coord = configControlCoordinator ?: return
        val paired = _state.value.paired ?: return
        val wiz = _state.value.setupWizard
        val provider = wiz.selectedProvider ?: return
        val model = wiz.selectedModelId.trim().ifBlank { wiz.checkResult?.model.orEmpty() }
        if (model.isBlank()) {
            _state.update { st ->
                st.copy(setupWizard = st.setupWizard.copy(error = "Pick a model first."))
            }
            return
        }

        scope.launch {
            _state.update { st ->
                st.copy(
                    setupWizard = st.setupWizard.copy(
                        finishBusy = true,
                        finishRechecking = false,
                        connectionLost = false,
                        error = null,
                        notice = null,
                    ),
                )
            }

            fun buildFinishRequest(): SetupFinishRequest {
                val fresh = _state.value.setupWizard
                val freshProvider = fresh.selectedProvider ?: provider
                val freshModel = fresh.selectedModelId.trim().ifBlank { fresh.checkResult?.model.orEmpty() }.ifBlank { model }
                return SetupFinishRequest(
                    provider = freshProvider.id,
                    protocol = if (freshProvider == SetupProviderOption.CUSTOM) fresh.customProtocol.id else null,
                    baseUrl = if (freshProvider == SetupProviderOption.CUSTOM) fresh.customBaseUrl.trim().ifBlank { null } else null,
                    model = freshModel,
                    apiKey = if (freshProvider.isLocal) null else fresh.apiKey.trim().ifBlank { null },
                    allowPrivateEndpoint = fresh.allowPrivateEndpoint,
                    dailyLimitMicros = fresh.effectiveDailyLimitMicros,
                    ownerName = if (fresh.isOwnerNameLocked) "" else fresh.ownerName.trim(),
                    timeZone = if (fresh.isTimeZoneLocked) "" else fresh.timeZoneId.trim(),
                    approvalMode = if (fresh.isApprovalModeLocked) "" else fresh.approvalMode,
                )
            }

            try {
                val previousBootId = probeServerBootId(api, paired.baseUrl).bootId
                val finished = try {
                    coord.finishSetup(buildFinishRequest())
                } catch (e: AppApiException) {
                    if (e.statusCode == 409 && e.errorCode == "setup_check_required") {
                        _state.update { st ->
                            st.copy(
                                setupWizard = st.setupWizard.copy(
                                    finishRechecking = true,
                                    notice = "Checking your AI once more",
                                ),
                            )
                        }
                        val currentWiz = _state.value.setupWizard
                        val recheckModel = currentWiz.selectedModelId.trim().ifBlank { model }
                        val recheck = coord.checkAi(
                            request = AiCheckRequest(
                                provider = provider.id,
                                protocol = if (provider == SetupProviderOption.CUSTOM) currentWiz.customProtocol.id else null,
                                baseUrl = if (provider == SetupProviderOption.CUSTOM) currentWiz.customBaseUrl.trim().ifBlank { null } else null,
                                apiKey = if (provider.isLocal) null else currentWiz.apiKey.trim().ifBlank { null },
                                model = recheckModel,
                                allowPrivateEndpoint = currentWiz.allowPrivateEndpoint,
                            ),
                            requirePrivateUnlock = currentWiz.allowPrivateEndpoint,
                        )
                        if (!recheck.ok) {
                            _state.update { st ->
                                st.copy(
                                    setupWizard = st.setupWizard.copy(
                                        step = SetupWizardStep.CHOOSE_AI,
                                        finishBusy = false,
                                        finishRechecking = false,
                                        checkResult = recheck,
                                        notice = null,
                                    ),
                                )
                            }
                            return@launch
                        }
                        val resolvedRecheckModel = recheck.model.trim().ifBlank { recheckModel }
                        _state.update { st ->
                            st.copy(
                                setupWizard = st.setupWizard.copy(
                                    selectedModelId = resolvedRecheckModel,
                                    pendingCheckModelId = null,
                                    finishRechecking = false,
                                    checkResult = recheck,
                                    notice = null,
                                ),
                            )
                        }
                        coord.finishSetup(buildFinishRequest())
                    } else {
                        throw e
                    }
                }

                _state.update { st ->
                    st.copy(
                        setupWizard = st.setupWizard.copy(
                            step = if (finished.restarting) SetupWizardStep.RESTARTING else SetupWizardStep.READY,
                            apiKey = "",
                            committedRevision = finished.revision,
                            finishBusy = false,
                            finishRechecking = false,
                            restarting = finished.restarting,
                            restartTimedOut = false,
                            restartPreviousBootId = previousBootId,
                            error = null,
                            notice = null,
                        ),
                    )
                }
                if (finished.restarting) {
                    launchSetupRestartWait(previousBootId)
                } else {
                    ensurePostSetupConnected(paired)
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                when {
                    e.statusCode == 409 && e.errorCode == "setup_already_finished" -> {
                        enterSetupReadyAndBootstrap(paired)
                    }
                    e.statusCode == 409 && e.errorCode == "config_locked" -> {
                        _state.update { st ->
                            st.copy(
                                setupWizard = st.setupWizard.copy(
                                    step = SetupWizardStep.CHOOSE_AI,
                                    managedConfigFile = e.file ?: "config.yaml",
                                    finishBusy = false,
                                    finishRechecking = false,
                                    error = null,
                                    notice = null,
                                ),
                            )
                        }
                    }
                    else -> {
                        _state.update { st ->
                            st.copy(
                                setupWizard = st.setupWizard.copy(
                                    finishBusy = false,
                                    finishRechecking = false,
                                    error = e.message.ifBlank { "Couldn't save setup right now. Nothing was saved." },
                                    notice = null,
                                ),
                            )
                        }
                    }
                }
            } catch (_: SecurityException) {
                _state.update { st ->
                    st.copy(
                        setupWizard = st.setupWizard.copy(
                            finishBusy = false,
                            finishRechecking = false,
                            notice = "Nothing was saved yet",
                            error = null,
                        ),
                    )
                }
            } catch (_: Exception) {
                _state.update { st ->
                    st.copy(
                        setupWizard = st.setupWizard.copy(
                            finishBusy = false,
                            finishRechecking = false,
                            connectionLost = true,
                            error = null,
                            notice = null,
                        ),
                    )
                }
            }
        }
    }

    private fun ensurePostSetupConnected(paired: PairedDeviceState) {
        val needsSession = _state.value.activeSessionId.isBlank()
        if (needsSession) {
            val persona = _state.value.activePersona.ifBlank { "main" }
            _state.update { st ->
                st.copy(
                    activeSessionId = st.activeSessionId.ifBlank { NativeSessionId.generate(persona) },
                    activeSessionOrigin = "app",
                    activePersona = persona,
                    deliveryMode = st.defaultDeliveryMode.ifBlank { "queue" },
                    deliveryModeOverride = null,
                )
            }
        }
        if (_state.value.connectionState == RealtimeConnectionState.DISCONNECTED) {
            connectAndSync(paired)
        }
    }

    private fun enterSetupReadyAndBootstrap(paired: PairedDeviceState) {
        _state.update { st ->
            st.copy(
                route = AppRoute.SETUP_WIZARD,
                setupWizard = st.setupWizard.copy(
                    step = SetupWizardStep.READY,
                    claimedDeviceId = paired.deviceId,
                    serverFingerprint = paired.serverFingerprint,
                    apiKey = "",
                    finishBusy = false,
                    finishRechecking = false,
                    restarting = false,
                    restartTimedOut = false,
                    restartPreviousBootId = null,
                    error = null,
                    notice = null,
                ),
            )
        }
        ensurePostSetupConnected(paired)
    }

    fun openPluginsFromSetupReady() {
        val paired = _state.value.paired
        if (paired != null) {
            ensurePostSetupConnected(paired)
        }
        openPluginsHub(returnTo = AppRoute.CHAT)
    }

    fun openFoldersFromSetupReady() {
        val paired = _state.value.paired
        if (paired != null) {
            ensurePostSetupConnected(paired)
        }
        openProjectsSettings(returnTo = AppRoute.CHAT)
    }

    fun dismissBudgetLimitCard(eventKey: String) {
        if (eventKey.isBlank()) return
        _state.update { st ->
            st.copy(dismissedBudgetCardKeys = st.dismissedBudgetCardKeys + eventKey)
        }
    }

    fun raiseBudgetLimitAndResend(
        eventKey: String,
        failure: BudgetLimitFailure,
        keptMessage: String?,
    ) {
        val coord = configControlCoordinator ?: return
        if (eventKey.isBlank()) return
        if (eventKey in _state.value.busyBudgetCardKeys || eventKey in resentBudgetCardKeys) return
        val presentation = resolveBudgetLimitCardPresentation(failure)
        val fieldKey = presentation.configFieldKey
        val nextMicros = presentation.raisedLimitMicros
        if (!presentation.canRaiseDirectly || fieldKey == null || nextMicros == null) {
            openConfigControl(ConfigSectionTab.MODELS_BUDGET, returnTo = AppRoute.CHAT)
            return
        }
        scope.launch {
            _state.update { st ->
                st.copy(busyBudgetCardKeys = st.busyBudgetCardKeys + eventKey)
            }
            try {
                val doc = coord.fetchConfig()
                val patch = buildJsonObject {
                    put(
                        "usage",
                        buildJsonObject {
                            put(fieldKey, nextMicros)
                        },
                    )
                }
                coord.applyPatch(
                    baseRevision = doc.activeRevision,
                    patch = patch,
                    reason = "raise spending limit from chat",
                    restartAfterApply = false,
                )
                val firstResend = resentBudgetCardKeys.add(eventKey)
                _state.update { st ->
                    st.copy(
                        busyBudgetCardKeys = st.busyBudgetCardKeys - eventKey,
                        dismissedBudgetCardKeys = st.dismissedBudgetCardKeys + eventKey,
                    )
                }
                val cleanMessage = keptMessage?.trim().orEmpty()
                if (firstResend && cleanMessage.isNotEmpty()) {
                    sendMessage(cleanMessage)
                } else {
                    showToast("Spending limit updated")
                }
            } catch (c: CancellationException) {
                _state.update { st ->
                    st.copy(busyBudgetCardKeys = st.busyBudgetCardKeys - eventKey)
                }
                throw c
            } catch (e: Exception) {
                _state.update { st ->
                    st.copy(
                        busyBudgetCardKeys = st.busyBudgetCardKeys - eventKey,
                        toastMessage = e.message ?: "Couldn't update the spending limit.",
                        toastIsError = true,
                    )
                }
            }
        }
    }

    fun openConfigControl(
        initialTab: ConfigSectionTab = ConfigSectionTab.MODELS_BUDGET,
        returnTo: AppRoute? = AppRoute.SETTINGS,
    ) {
        _state.update {
            it.copy(
                route = AppRoute.CONFIG_CONTROL,
                routeBackParents = updatedBackParents(it.routeBackParents, AppRoute.CONFIG_CONTROL, returnTo),
                configControl = it.configControl.copy(activeTab = initialTab, error = null),
            )
        }
        refreshConfigControl()
    }

    fun selectConfigTab(tab: ConfigSectionTab) {
        _state.update { it.copy(configControl = it.configControl.copy(activeTab = tab, error = null, statusNotice = null)) }
    }

    fun updateInspectorQuery(query: String) {
        _state.update { it.copy(configControl = it.configControl.copy(inspectorQuery = query)) }
    }

    fun refreshConfigControl() {
        val coord = configControlCoordinator ?: return
        scope.launch {
            _state.update {
                it.copy(
                    configControl = it.configControl.copy(
                        phase = ConfigControlPhase.LOADING,
                        error = null,
                        missingConfigAdmin = false,
                        personaCapabilitiesCatalogLoading = true,
                        personaCapabilitiesCatalogError = null,
                    ),
                )
            }
            try {
                val schemaEtag = _state.value.configControl.schemaEtag.ifBlank { null }
                coroutineScope {
                    val docDef = async { coord.fetchConfig() }
                    val schemaDef = async {
                        try {
                            coord.fetchSchema(schemaEtag)
                        } catch (c: CancellationException) {
                            throw c
                        } catch (_: Exception) {
                            null
                        }
                    }
                    val secretsDef = async {
                        try {
                            coord.listSecrets()
                        } catch (c: CancellationException) {
                            throw c
                        } catch (_: Exception) {
                            null
                        }
                    }
                    val legacyDef = async {
                        try {
                            coord.listLegacySecrets().items
                        } catch (c: CancellationException) {
                            throw c
                        } catch (_: Exception) {
                            null
                        }
                    }
                    val revisionsDef = async {
                        try {
                            coord.listRevisions()
                        } catch (c: CancellationException) {
                            throw c
                        } catch (_: Exception) {
                            null
                        }
                    }
                    val personaCatalogDef = async {
                        val paired = _state.value.paired ?: return@async Pair<PersonaCapabilitiesCatalog?, String?>(null, "Not paired to an Aura server.")
                        try {
                            Pair(api.getPersonaCapabilitiesCatalog(paired.baseUrl, paired.credential), null)
                        } catch (c: CancellationException) {
                            throw c
                        } catch (err: Exception) {
                            Pair(null, err.message ?: "Failed to load available capabilities.")
                        }
                    }
                    val doc = docDef.await()
                    val schemaRes = schemaDef.await()
                    val secrets = secretsDef.await()
                    val revisions = revisionsDef.await()
                    val legacySecrets = legacyDef.await()
                    val (personaCatalog, personaCatalogErr) = personaCatalogDef.await()
                    _state.update { st ->
                        val cur = st.configControl
                        val (nextEtag, nextSections) = when (schemaRes) {
                            null, ConfigSchemaFetchResult.NotModified -> cur.schemaEtag to cur.schemaSections
                            is ConfigSchemaFetchResult.Updated -> schemaRes.etag to ConfigSchemaParser.parseSections(schemaRes.schema)
                        }
                        st.copy(
                            configControl = cur.copy(
                                document = doc,
                                schemaEtag = nextEtag,
                                schemaSections = nextSections,
                                secrets = secrets ?: cur.secrets,
                                legacySecrets = legacySecrets ?: cur.legacySecrets,
                                revisions = revisions ?: cur.revisions,
                                personaCapabilitiesCatalog = personaCatalog ?: cur.personaCapabilitiesCatalog,
                                personaCapabilitiesCatalogLoading = false,
                                personaCapabilitiesCatalogError = if (personaCatalog != null) null else personaCatalogErr,
                                phase = ConfigControlPhase.IDLE,
                                error = null,
                                missingConfigAdmin = false,
                            ),
                        )
                    }
                }
            } catch (c: CancellationException) {
                throw c
            } catch (err: Exception) {
                val apiErr = err as? AppApiException
                val lackedAdmin = apiErr != null && apiErr.statusCode == 403 && (
                    apiErr.errorCode.equals("capability_denied", ignoreCase = true) ||
                        apiErr.errorCode.equals("forbidden", ignoreCase = true) ||
                        apiErr.message.contains("config_admin", ignoreCase = true)
                    )
                val message = if (lackedAdmin) {
                    "This device does not have the config_admin capability. Grant config_admin in Devices & Nodes or re-pair as an owner device."
                } else {
                    err.message ?: "Failed to load configuration"
                }
                _state.update {
                    it.copy(
                        configControl = it.configControl.copy(
                            phase = ConfigControlPhase.IDLE,
                            error = message,
                            missingConfigAdmin = lackedAdmin,
                        ),
                    )
                }
            }
        }
    }

    fun validateConfigPatch(patch: kotlinx.serialization.json.JsonObject, reason: String) {
        val coord = configControlCoordinator ?: return
        val baseRev = _state.value.configControl.activeRevision
        scope.launch {
            _state.update { it.copy(configControl = it.configControl.copy(phase = ConfigControlPhase.VALIDATING, error = null)) }
            val plan = try {
                coord.validatePatch(baseRev, patch)
            } catch (c: CancellationException) {
                throw c
            } catch (err: Exception) {
                _state.update { it.copy(configControl = it.configControl.copy(phase = ConfigControlPhase.IDLE, error = err.message ?: "Validation failed")) }
                return@launch
            }
            if (plan.valid && plan.diff.isEmpty()) {
                _state.update {
                    it.copy(
                        configControl = it.configControl.copy(
                            pendingPlan = null,
                            pendingPatch = null,
                            phase = ConfigControlPhase.IDLE,
                            statusNotice = "No changes to save",
                            error = null,
                        ),
                    )
                }
                return@launch
            }
            val autoApplySafeTier1 = plan.valid &&
                !plan.biometricRequired &&
                !plan.restartRequired &&
                plan.tierRequired <= 1
            if (autoApplySafeTier1) {
                _state.update { it.copy(configControl = it.configControl.copy(phase = ConfigControlPhase.APPLYING, error = null)) }
                try {
                    val applied = coord.applyPatch(
                        baseRevision = baseRev,
                        patch = patch,
                        reason = reason,
                        knownPlan = plan,
                    )
                    _state.update {
                        it.copy(
                            configControl = it.configControl.copy(
                                pendingPlan = null,
                                pendingPatch = null,
                                phase = ConfigControlPhase.RELOADING_SUBSYSTEMS,
                                statusNotice = "Saved (rev #${applied.revision})",
                            ),
                        )
                    }
                    refreshConfigControl()
                } catch (c: CancellationException) {
                    throw c
                } catch (err: Exception) {
                    _state.update {
                        it.copy(
                            configControl = it.configControl.copy(
                                pendingPlan = null,
                                pendingPatch = null,
                                phase = ConfigControlPhase.IDLE,
                                error = err.message ?: "Apply failed",
                            ),
                        )
                    }
                    if ((err as? AppApiException)?.statusCode == 409) {
                        refreshConfigControl()
                    }
                }
            } else {
                _state.update {
                    it.copy(
                        configControl = it.configControl.copy(
                            pendingPlan = plan,
                            pendingPatch = patch,
                            pendingPatchReason = reason,
                            phase = ConfigControlPhase.IDLE,
                            error = if (!plan.valid) plan.errors.joinToString("; ") { e -> "${e.path}: ${e.message}" } else null,
                        ),
                    )
                }
            }
        }
    }

    fun dismissPendingConfigPlan() {
        _state.update { it.copy(configControl = it.configControl.copy(pendingPlan = null, pendingPatch = null)) }
    }

    fun confirmPendingConfigPatch(restartAfterApply: Boolean = false) {
        val coord = configControlCoordinator ?: return
        val cur = _state.value.configControl
        val patch = cur.pendingPatch ?: return
        val plan = cur.pendingPlan
        val baseRev = cur.activeRevision
        scope.launch {
            val nextPhase = if (plan?.biometricRequired == true || restartAfterApply) {
                ConfigControlPhase.SIGNING_BIOMETRIC
            } else {
                ConfigControlPhase.APPLYING
            }
            _state.update { it.copy(configControl = it.configControl.copy(phase = nextPhase, error = null)) }
            try {
                val previousBootId = if (restartAfterApply) {
                    _state.value.paired?.baseUrl?.takeIf { it.isNotBlank() }?.let { probeServerBootId(api, it).bootId }
                } else {
                    null
                }
                val applied = coord.applyPatch(
                    baseRevision = baseRev,
                    patch = patch,
                    reason = cur.pendingPatchReason,
                    knownPlan = plan,
                    restartAfterApply = restartAfterApply,
                )
                _state.update {
                    it.copy(
                        configControl = it.configControl.copy(
                            pendingPlan = null,
                            pendingPatch = null,
                            phase = if (applied.restarting) ConfigControlPhase.RESTARTING else ConfigControlPhase.RELOADING_SUBSYSTEMS,
                            restartTimedOut = false,
                            restartPreviousBootId = if (applied.restarting) previousBootId else null,
                            statusNotice = if (applied.restarting) {
                                "Saved & restarting Aura server (rev #${applied.revision})…"
                            } else {
                                "Applied revision #${applied.revision}"
                            },
                        ),
                    )
                }
                if (applied.restarting) {
                    launchConfigRestartWait(previousBootId, applied.revision)
                } else {
                    refreshConfigControl()
                    refreshPersonasAsync()
                }
            } catch (c: CancellationException) {
                throw c
            } catch (err: Exception) {
                _state.update {
                    it.copy(configControl = it.configControl.copy(phase = ConfigControlPhase.IDLE, error = err.message ?: "Apply failed"))
                }
            }
        }
    }

    private fun refreshPersonasAsync() {
        val paired = _state.value.paired ?: return
        scope.launch {
            try {
                val resp = api.listPersonas(paired.baseUrl, paired.credential)
                _state.update { st ->
                    val normalized = normalizeServerPersonas(
                        personas = resp.personas,
                        defaultAgentId = resp.defaultAgentId,
                        sessions = st.sessions,
                        activePersona = st.activePersona,
                    )
                    st.copy(
                        personas = normalized,
                        configControl = st.configControl.copy(runtimePersonas = normalized),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
            }
        }
    }

    fun putVaultSecret(name: String, value: String, meshScope: String = "global") {
        val coord = configControlCoordinator ?: return
        scope.launch {
            _state.update { it.copy(configControl = it.configControl.copy(phase = ConfigControlPhase.SIGNING_BIOMETRIC, error = null)) }
            runCatching { coord.putSecret(name, value, meshScope, _state.value.configControl.activeRevision) }
                .onSuccess {
                    _state.update { st -> st.copy(configControl = st.configControl.copy(statusNotice = "Stored vault://$name", phase = ConfigControlPhase.IDLE)) }
                    refreshConfigControl()
                }
                .onFailure { err ->
                    _state.update { it.copy(configControl = it.configControl.copy(phase = ConfigControlPhase.IDLE, error = err.message ?: "Secret write failed")) }
                }
        }
    }

    fun deleteVaultSecret(name: String, force: Boolean = false) {
        val coord = configControlCoordinator ?: return
        scope.launch {
            _state.update { it.copy(configControl = it.configControl.copy(phase = ConfigControlPhase.SIGNING_BIOMETRIC, error = null)) }
            runCatching { coord.deleteSecret(name, force, _state.value.configControl.activeRevision) }
                .onSuccess {
                    _state.update { st -> st.copy(configControl = st.configControl.copy(statusNotice = "Deleted vault://$name", phase = ConfigControlPhase.IDLE)) }
                    refreshConfigControl()
                }
                .onFailure { err ->
                    _state.update { it.copy(configControl = it.configControl.copy(phase = ConfigControlPhase.IDLE, error = err.message ?: "Secret delete failed")) }
                }
        }
    }

    fun testConfigConnection(request: TestConnectionRequest) {
        val coord = configControlCoordinator ?: return
        scope.launch {
            _state.update { it.copy(configControl = it.configControl.copy(phase = ConfigControlPhase.PROBING_PROVIDER, error = null)) }
            runCatching { coord.testConnection(request, _state.value.configControl.activeRevision) }
                .onSuccess { res ->
                    val providerKey = request.provider?.trim()?.lowercase().orEmpty()
                    _state.update { st ->
                        val nextProviderCache = if (providerKey.isNotBlank() && (request.kind == "model" || request.kind == "models")) {
                            st.configControl.providerDiscovery + (
                                providerKey to ProviderDiscoveryCache(
                                    loading = false,
                                    ok = res.ok,
                                    status = res.status,
                                    latencyMs = res.latencyMs,
                                    message = res.message,
                                    discoverySupported = res.discoverySupported,
                                    discoveryNote = res.discoveryNote,
                                    models = res.discoveredModels,
                                    error = if (res.ok) null else (res.message ?: "Connection probe failed"),
                                )
                                )
                        } else {
                            st.configControl.providerDiscovery
                        }
                        st.copy(
                            configControl = st.configControl.copy(
                                lastTestConnection = res,
                                providerDiscovery = nextProviderCache,
                                phase = ConfigControlPhase.IDLE,
                            ),
                        )
                    }
                }
                .onFailure { err ->
                    _state.update { it.copy(configControl = it.configControl.copy(phase = ConfigControlPhase.IDLE, error = err.message ?: "Connection probe failed")) }
                }
        }
    }

    fun testAndDiscoverProvider(providerId: String, request: TestConnectionRequest) {
        val coord = configControlCoordinator ?: return
        val key = providerId.trim().lowercase()
        scope.launch {
            _state.update { st ->
                val prev = st.configControl.providerDiscovery[key] ?: ProviderDiscoveryCache()
                st.copy(
                    configControl = st.configControl.copy(
                        providerDiscovery = st.configControl.providerDiscovery + (key to prev.copy(loading = true, error = null)),
                    ),
                )
            }
            try {
                val res = coord.testConnection(request, _state.value.configControl.activeRevision)
                _state.update { st ->
                    st.copy(
                        configControl = st.configControl.copy(
                            lastTestConnection = res,
                            providerDiscovery = st.configControl.providerDiscovery + (
                                key to ProviderDiscoveryCache(
                                    loading = false,
                                    ok = res.ok,
                                    status = res.status,
                                    latencyMs = res.latencyMs,
                                    message = res.message,
                                    discoverySupported = res.discoverySupported,
                                    discoveryNote = res.discoveryNote,
                                    models = res.discoveredModels,
                                    error = if (res.ok) null else (res.message ?: "Probe failed (HTTP ${res.status})"),
                                )
                                ),
                        ),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (err: Exception) {
                _state.update { st ->
                    st.copy(
                        configControl = st.configControl.copy(
                            providerDiscovery = st.configControl.providerDiscovery + (
                                key to ProviderDiscoveryCache(
                                    loading = false,
                                    ok = false,
                                    discoverySupported = false,
                                    error = err.message ?: "Connection probe failed",
                                )
                                ),
                        ),
                    )
                }
            } finally {
                _state.update { st ->
                    val entry = st.configControl.providerDiscovery[key]
                    if (entry != null && entry.loading) {
                        st.copy(
                            configControl = st.configControl.copy(
                                providerDiscovery = st.configControl.providerDiscovery + (key to entry.copy(loading = false)),
                            ),
                        )
                    } else {
                        st
                    }
                }
            }
        }
    }

    fun migrateLegacySecrets(
        items: List<SecretMigrateItemRequest>,
        verifyConnectivity: Boolean = true,
    ) {
        val coord = configControlCoordinator ?: return
        val baseRev = _state.value.configControl.activeRevision
        scope.launch {
            _state.update {
                it.copy(
                    configControl = it.configControl.copy(
                        migrationInProgress = true,
                        migrationError = null,
                        phase = ConfigControlPhase.SIGNING_BIOMETRIC,
                    ),
                )
            }
            var succeeded = false
            try {
                val res = coord.migrateLegacySecrets(
                    baseRevision = baseRev,
                    items = items,
                    verifyConnectivity = verifyConnectivity,
                )
                _state.update {
                    it.copy(
                        configControl = it.configControl.copy(
                            migrationResult = res,
                            migrationError = null,
                            statusNotice = "Migrated ${res.migrated.size} legacy secret(s) to vault:// (rev #${res.revision})",
                        ),
                    )
                }
                succeeded = true
            } catch (c: CancellationException) {
                throw c
            } catch (err: Exception) {
                _state.update {
                    it.copy(
                        configControl = it.configControl.copy(
                            migrationError = err.message ?: "Secret migration failed",
                        ),
                    )
                }
            } finally {
                _state.update {
                    it.copy(
                        configControl = it.configControl.copy(
                            migrationInProgress = false,
                            phase = ConfigControlPhase.IDLE,
                        ),
                    )
                }
            }
            if (succeeded) {
                refreshConfigControl()
            }
        }
    }

    fun clearLegacyMigrationResult() {
        _state.update {
            it.copy(
                configControl = it.configControl.copy(
                    migrationResult = null,
                    migrationError = null,
                ),
            )
        }
    }

    fun discoverConfigModels(request: DiscoverModelsRequest) {
        val coord = configControlCoordinator ?: return
        scope.launch {
            _state.update {
                it.copy(
                    configControl = it.configControl.copy(
                        modelDiscovery = ModelDiscoveryUiState(loading = true),
                    ),
                )
            }
            runCatching { coord.discoverModels(request) }
                .onSuccess { res ->
                    _state.update {
                        it.copy(
                            configControl = it.configControl.copy(
                                modelDiscovery = ModelDiscoveryUiState(
                                    loading = false,
                                    response = res,
                                    error = if (res.ok) null else (res.error ?: "Model discovery failed (HTTP ${res.status})"),
                                ),
                            ),
                        )
                    }
                }
                .onFailure { err ->
                    _state.update {
                        it.copy(
                            configControl = it.configControl.copy(
                                modelDiscovery = ModelDiscoveryUiState(
                                    loading = false,
                                    error = err.message ?: "Model discovery failed",
                                ),
                            ),
                        )
                    }
                }
        }
    }

    fun clearDiscoveredConfigModels() {
        _state.update {
            it.copy(
                configControl = it.configControl.copy(
                    modelDiscovery = ModelDiscoveryUiState(),
                ),
            )
        }
    }

    fun rollbackConfigToRevision(targetRevision: Long, reason: String) {
        val coord = configControlCoordinator ?: return
        val baseRev = _state.value.configControl.activeRevision
        scope.launch {
            _state.update { it.copy(configControl = it.configControl.copy(phase = ConfigControlPhase.SIGNING_BIOMETRIC, error = null)) }
            runCatching { coord.rollbackToRevision(baseRev, targetRevision, reason) }
                .onSuccess { res ->
                    _state.update { st -> st.copy(configControl = st.configControl.copy(statusNotice = "Rolled back via rev #${res.revision}", phase = ConfigControlPhase.IDLE)) }
                    refreshConfigControl()
                }
                .onFailure { err ->
                    _state.update { it.copy(configControl = it.configControl.copy(phase = ConfigControlPhase.IDLE, error = err.message ?: "Rollback failed")) }
                }
        }
    }

    fun exportConfigYaml() {
        val coord = configControlCoordinator ?: return
        scope.launch {
            runCatching { coord.exportYaml() }
                .onSuccess { (yaml, rev) ->
                    _state.update { it.copy(configControl = it.configControl.copy(exportedYaml = yaml, exportedYamlRevision = rev)) }
                }
                .onFailure { err ->
                    _state.update { it.copy(configControl = it.configControl.copy(error = err.message ?: "YAML export failed")) }
                }
        }
    }

    fun importConfigYaml(yaml: String, reason: String) {
        val coord = configControlCoordinator ?: return
        val baseRev = _state.value.configControl.activeRevision
        scope.launch {
            _state.update { it.copy(configControl = it.configControl.copy(phase = ConfigControlPhase.SIGNING_BIOMETRIC, error = null)) }
            runCatching { coord.importYaml(baseRev, yaml, reason) }
                .onSuccess { res ->
                    _state.update { st -> st.copy(configControl = st.configControl.copy(statusNotice = "Imported YAML as rev #${res.revision}", phase = ConfigControlPhase.IDLE)) }
                    refreshConfigControl()
                }
                .onFailure { err ->
                    _state.update { it.copy(configControl = it.configControl.copy(phase = ConfigControlPhase.IDLE, error = err.message ?: "YAML import failed")) }
                }
        }
    }

    fun requestServerRestart() {
        val coord = configControlCoordinator ?: return
        scope.launch {
            _state.update {
                it.copy(
                    configControl = it.configControl.copy(
                        phase = ConfigControlPhase.RESTARTING,
                        error = null,
                        restartTimedOut = false,
                    ),
                )
            }
            val previousBootId = _state.value.paired?.baseUrl
                ?.takeIf { it.isNotBlank() }
                ?.let { probeServerBootId(api, it).bootId }
            try {
                coord.requestRestart(baseRevision = _state.value.configControl.activeRevision)
                _state.update {
                    it.copy(
                        configControl = it.configControl.copy(
                            phase = ConfigControlPhase.RESTARTING,
                            restartTimedOut = false,
                            restartPreviousBootId = previousBootId,
                            statusNotice = "Restarting Aura…",
                        ),
                    )
                }
                launchConfigRestartWait(previousBootId, null)
            } catch (c: CancellationException) {
                throw c
            } catch (err: Exception) {
                _state.update {
                    it.copy(
                        configControl = it.configControl.copy(
                            phase = ConfigControlPhase.IDLE,
                            error = err.message ?: "Restart failed",
                        ),
                    )
                }
            }
        }
    }

    fun retryConfigRestartWait() {
        val previousBootId = _state.value.configControl.restartPreviousBootId
        _state.update {
            it.copy(
                configControl = it.configControl.copy(
                    phase = ConfigControlPhase.RESTARTING,
                    restartTimedOut = false,
                    error = null,
                    statusNotice = "Waiting for Aura to come back…",
                ),
            )
        }
        launchConfigRestartWait(previousBootId, null)
    }

    fun retrySetupRestartWait() {
        val previousBootId = _state.value.setupWizard.restartPreviousBootId
        _state.update {
            it.copy(
                setupWizard = it.setupWizard.copy(
                    restarting = true,
                    restartTimedOut = false,
                    error = null,
                ),
            )
        }
        launchSetupRestartWait(previousBootId)
    }

    private fun launchConfigRestartWait(previousBootId: String?, revision: Long?) {
        val baseUrl = _state.value.paired?.baseUrl?.takeIf { it.isNotBlank() } ?: return
        configRestartWaitJob?.cancel()
        configRestartWaitJob = scope.launch {
            val outcome = waitForServerRestart(
                previousBootId = previousBootId,
                probe = { probeServerBootId(api, baseUrl) },
                nowMs = nowMs,
            )
            when (outcome) {
                is ServerRestartOutcome.Restarted -> {
                    _state.update {
                        it.copy(
                            configControl = it.configControl.copy(
                                phase = ConfigControlPhase.IDLE,
                                restartTimedOut = false,
                                restartPreviousBootId = null,
                                statusNotice = if (revision != null) {
                                    "Saved revision #$revision. Aura is back."
                                } else {
                                    "Aura is back."
                                },
                            ),
                        )
                    }
                    refreshConfigControl()
                    refreshPersonasAsync()
                }
                ServerRestartOutcome.TimedOut -> {
                    _state.update {
                        it.copy(
                            configControl = it.configControl.copy(
                                phase = ConfigControlPhase.IDLE,
                                restartTimedOut = true,
                                restartPreviousBootId = previousBootId,
                                statusNotice = RESTART_LATE_MESSAGE,
                            ),
                        )
                    }
                }
            }
        }
    }

    private fun launchSetupRestartWait(previousBootId: String?) {
        val paired = _state.value.paired ?: return
        val baseUrl = paired.baseUrl.takeIf { it.isNotBlank() } ?: return
        setupRestartWaitJob?.cancel()
        setupRestartWaitJob = scope.launch {
            val outcome = waitForServerRestart(
                previousBootId = previousBootId,
                probe = { probeServerBootId(api, baseUrl) },
                nowMs = nowMs,
            )
            when (outcome) {
                is ServerRestartOutcome.Restarted -> {
                    val progress = try {
                        api.getSetupProgress(paired.baseUrl, paired.credential)
                    } catch (c: CancellationException) {
                        throw c
                    } catch (_: Exception) {
                        null
                    }
                    if (progress != null && progress.needsAi) {
                        applySetupProgressForStep2(paired, progress, routeToWizard = true)
                    } else {
                        enterSetupReadyAndBootstrap(paired)
                    }
                }
                ServerRestartOutcome.TimedOut -> {
                    _state.update {
                        it.copy(
                            setupWizard = it.setupWizard.copy(
                                restarting = false,
                                restartTimedOut = true,
                                restartPreviousBootId = previousBootId,
                            ),
                        )
                    }
                }
            }
        }
    }

    fun selectMemorySovereignSubTab(subTab: MemorySovereignSubTab) {
        _state.update { st ->
            st.copy(
                operationsHub = st.operationsHub.copy(
                    memorySovereign = st.operationsHub.memorySovereign.copy(
                        activeSubTab = subTab,
                        graphAvailable = st.memoryGraphAvailable,
                        playbooksAvailable = st.memoryPlaybooksAvailable,
                        archiveForgetAvailable = st.archiveForgetAvailable,
                    ),
                ),
            )
        }
        when (subTab) {
            MemorySovereignSubTab.GRAPH -> searchMemoryGraph()
            MemorySovereignSubTab.PLAYBOOKS -> refreshMemoryPlaybooks()
            else -> Unit
        }
    }

    fun updateMemoryGraphQuery(query: String) {
        _state.update { st ->
            st.copy(
                operationsHub = st.operationsHub.copy(
                    memorySovereign = st.operationsHub.memorySovereign.copy(graphQuery = query),
                ),
            )
        }
    }

    fun toggleConsolidateIgnoreIdle(ignoreIdle: Boolean) {
        _state.update { st ->
            st.copy(
                operationsHub = st.operationsHub.copy(
                    memorySovereign = st.operationsHub.memorySovereign.copy(ignoreIdleOnConsolidate = ignoreIdle),
                ),
            )
        }
    }

    fun searchMemoryGraph() {
        val ops = operationCoordinator ?: return
        val q = _state.value.operationsHub.memorySovereign.graphQuery.trim()
        scope.launch {
            _state.update { st ->
                st.copy(
                    operationsHub = st.operationsHub.copy(
                        memorySovereign = st.operationsHub.memorySovereign.copy(graphSearching = true, error = null),
                    ),
                )
            }
            runCatching {
                val input = buildJsonObject {
                    if (q.isNotEmpty()) put("query", q)
                }
                ops.execute("memory.graph-search", input)
            }.onSuccess { outcome ->
                val entities = (outcome as? OperationExecuteOutcome.Completed)
                    ?.let { SovereignParsers.parseGraphSearch(it.result.data) }
                    .orEmpty()
                _state.update { st ->
                    st.copy(
                        operationsHub = st.operationsHub.copy(
                            memorySovereign = st.operationsHub.memorySovereign.copy(
                                graphSearching = false,
                                graphEntities = entities,
                                graphAvailable = true,
                            ),
                        ),
                    )
                }
            }.onFailure { err ->
                _state.update { st ->
                    st.copy(
                        operationsHub = st.operationsHub.copy(
                            memorySovereign = st.operationsHub.memorySovereign.copy(
                                graphSearching = false,
                                error = err.message ?: "Graph search failed",
                            ),
                        ),
                    )
                }
            }
        }
    }

    fun consolidateMemoryNow() {
        val ops = operationCoordinator ?: return
        val ignoreIdle = _state.value.operationsHub.memorySovereign.ignoreIdleOnConsolidate
        scope.launch {
            _state.update { st ->
                st.copy(
                    operationsHub = st.operationsHub.copy(
                        memorySovereign = st.operationsHub.memorySovereign.copy(consolidating = true, error = null),
                    ),
                )
            }
            runCatching {
                ops.execute("memory.consolidate", buildJsonObject { put("ignore_idle", ignoreIdle) })
            }.onSuccess { outcome ->
                val result = (outcome as? OperationExecuteOutcome.Completed)
                    ?.let { SovereignParsers.parseConsolidateResult(it.result.data) }
                _state.update { st ->
                    st.copy(
                        operationsHub = st.operationsHub.copy(
                            memorySovereign = st.operationsHub.memorySovereign.copy(
                                consolidating = false,
                                lastConsolidateResult = result,
                            ),
                        ),
                    )
                }
                if (result?.status.equals("budget_paused", ignoreCase = true)) {
                    showToast("Consolidation paused by budget")
                } else {
                    showToast("Memory consolidated")
                }
            }.onFailure { err ->
                _state.update { st ->
                    st.copy(
                        operationsHub = st.operationsHub.copy(
                            memorySovereign = st.operationsHub.memorySovereign.copy(
                                consolidating = false,
                                error = err.message ?: "Consolidation failed",
                            ),
                        ),
                    )
                }
            }
        }
    }

    fun rebuildMemoryGraph() {
        openOperationConfirm(
            operationId = "memory.graph-rebuild",
            title = "Rebuild Entity-Relation Graph",
            input = buildJsonObject {},
            refreshTarget = "memory_graph",
        )
    }

    fun selectPlaybookFilter(filter: PlaybookStatusFilter) {
        _state.update { st ->
            st.copy(
                operationsHub = st.operationsHub.copy(
                    memorySovereign = st.operationsHub.memorySovereign.copy(playbookFilter = filter),
                ),
            )
        }
        refreshMemoryPlaybooks()
    }

    fun refreshMemoryPlaybooks() {
        val ops = operationCoordinator ?: return
        val filter = _state.value.operationsHub.memorySovereign.playbookFilter
        scope.launch {
            _state.update { st ->
                st.copy(
                    operationsHub = st.operationsHub.copy(
                        memorySovereign = st.operationsHub.memorySovereign.copy(playbooksLoading = true, error = null),
                    ),
                )
            }
            runCatching {
                ops.execute("memory.playbooks-list", buildJsonObject { put("status", filter.wireValue) })
            }.onSuccess { outcome ->
                val list = (outcome as? OperationExecuteOutcome.Completed)
                    ?.let { SovereignParsers.parsePlaybooks(it.result.data) }
                    .orEmpty()
                _state.update { st ->
                    st.copy(
                        operationsHub = st.operationsHub.copy(
                            memorySovereign = st.operationsHub.memorySovereign.copy(
                                playbooksLoading = false,
                                playbooks = list,
                                playbooksAvailable = true,
                            ),
                        ),
                    )
                }
            }.onFailure { err ->
                _state.update { st ->
                    st.copy(
                        operationsHub = st.operationsHub.copy(
                            memorySovereign = st.operationsHub.memorySovereign.copy(
                                playbooksLoading = false,
                                error = err.message ?: "Failed to load playbooks",
                            ),
                        ),
                    )
                }
            }
        }
    }

    fun inspectPlaybook(playbook: dev.aura.mobile.protocol.MemoryPlaybookItem) {
        _state.update { st ->
            st.copy(
                operationsHub = st.operationsHub.copy(
                    memorySovereign = st.operationsHub.memorySovereign.copy(inspectingPlaybook = playbook),
                ),
            )
        }
    }

    fun dismissPlaybookSheet() {
        _state.update { st ->
            st.copy(
                operationsHub = st.operationsHub.copy(
                    memorySovereign = st.operationsHub.memorySovereign.copy(inspectingPlaybook = null),
                ),
            )
        }
    }

    fun approvePlaybook(playbookId: String) {
        val pb = _state.value.operationsHub.memorySovereign.playbooks.firstOrNull { it.id == playbookId }
        if (pb?.tainted == true) {
            showToast("Tainted playbooks cannot be approved", isError = true)
            return
        }
        dismissPlaybookSheet()
        openOperationConfirm(
            operationId = "memory.playbooks-approve",
            title = "Approve Procedural Playbook",
            input = buildJsonObject { put("id", playbookId) },
            refreshTarget = "memory_playbooks",
        )
    }

    fun retirePlaybook(playbookId: String) {
        val ops = operationCoordinator ?: return
        dismissPlaybookSheet()
        scope.launch {
            runCatching {
                ops.execute("memory.playbooks-retire", buildJsonObject { put("id", playbookId) })
            }.onSuccess {
                showToast("Playbook retired")
                refreshMemoryPlaybooks()
            }.onFailure { err ->
                showToast(err.message ?: "Failed to retire playbook", isError = true)
            }
        }
    }

    fun requestCryptographicForget(targetKind: String, targetId: String) {
        openOperationConfirm(
            operationId = "archive.forget",
            title = "Cryptographic Forget ($targetKind)",
            input = buildJsonObject {
                put("target_kind", targetKind)
                put("target_id", targetId)
            },
            refreshTarget = "memory_search",
        )
    }

    fun rebuildDerivedIndices() {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { st ->
                st.copy(
                    operationsHub = st.operationsHub.copy(
                        memorySovereign = st.operationsHub.memorySovereign.copy(rebuildIndicesBusy = true),
                    ),
                )
            }
            runCatching {
                ops.execute("archive.rebuild-indices", buildJsonObject {})
            }.onSuccess { outcome ->
                val statusMsg = when (outcome) {
                    is OperationExecuteOutcome.Completed -> outcome.result.lines.firstOrNull() ?: "Derived indices rebuilt"
                    is OperationExecuteOutcome.Async -> "Index rebuild running in background"
                }
                _state.update { st ->
                    st.copy(
                        operationsHub = st.operationsHub.copy(
                            memorySovereign = st.operationsHub.memorySovereign.copy(
                                rebuildIndicesBusy = false,
                                rebuildIndicesStatus = statusMsg,
                            ),
                        ),
                    )
                }
                showToast(statusMsg)
            }.onFailure { err ->
                _state.update { st ->
                    st.copy(
                        operationsHub = st.operationsHub.copy(
                            memorySovereign = st.operationsHub.memorySovereign.copy(
                                rebuildIndicesBusy = false,
                                error = err.message ?: "Rebuild failed",
                            ),
                        ),
                    )
                }
            }
        }
    }

    fun openFiduciaryCenter(
        tab: FiduciaryTab = _state.value.fiduciaryCenter.activeTab,
        openCheckinSheet: Boolean = false,
        returnTo: AppRoute? = null,
    ) {
        _state.update { st ->
            st.copy(
                route = AppRoute.FIDUCIARY_CENTER,
                routeBackParents = updatedBackParents(st.routeBackParents, AppRoute.FIDUCIARY_CENTER, returnTo),
                fiduciaryCenter = st.fiduciaryCenter.copy(
                    activeTab = tab,
                    showEstateCheckinSheet = openCheckinSheet || st.fiduciaryCenter.showEstateCheckinSheet,
                ),
            )
        }
        refreshFiduciaryCenter()
    }

    fun selectFiduciaryTab(tab: FiduciaryTab) {
        _state.update { it.copy(fiduciaryCenter = it.fiduciaryCenter.copy(activeTab = tab)) }
        refreshFiduciaryCenter()
    }

    fun refreshFiduciaryCenter() {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(fiduciaryCenter = it.fiduciaryCenter.copy(loading = true, error = null)) }
            try {
                val hasShow = _state.value.hasOperation("constitution.show")
                val hasTrust = _state.value.hasOperation("constitution.trust-status")
                val hasGrants = _state.value.hasOperation("delegation.grants-list")
                val hasReceipts = _state.value.hasOperation("delegation.receipts-list")
                coroutineScope {
                    val showDef = async {
                        if (hasShow) {
                            (ops.execute("constitution.show", buildJsonObject {}) as? OperationExecuteOutcome.Completed)
                                ?.let { SovereignParsers.parseConstitutionShow(it.result.data) }
                        } else {
                            null
                        }
                    }
                    val trustDef = async {
                        if (hasTrust) {
                            (ops.execute("constitution.trust-status", buildJsonObject {}) as? OperationExecuteOutcome.Completed)
                                ?.let { SovereignParsers.parseTrustLadder(it.result.data) }
                        } else {
                            null
                        }
                    }
                    val grantsDef = async {
                        if (hasGrants) {
                            (ops.execute("delegation.grants-list", buildJsonObject {}) as? OperationExecuteOutcome.Completed)
                                ?.let { SovereignParsers.parseDelegationGrants(it.result.data) }
                        } else {
                            null
                        }
                    }
                    val receiptsDef = async {
                        if (hasReceipts) {
                            (ops.execute("delegation.receipts-list", buildJsonObject {}) as? OperationExecuteOutcome.Completed)
                                ?.let { SovereignParsers.parseActionReceipts(it.result.data) }
                        } else {
                            null
                        }
                    }
                    val showRes = showDef.await()
                    val trustRes = trustDef.await()
                    val grantsRes = grantsDef.await()
                    val receiptsRes = receiptsDef.await()
                    _state.update { st ->
                        st.copy(
                            fiduciaryCenter = st.fiduciaryCenter.copy(
                                loading = false,
                                constitution = showRes ?: st.fiduciaryCenter.constitution,
                                trustRows = trustRes ?: st.fiduciaryCenter.trustRows,
                                grants = grantsRes ?: st.fiduciaryCenter.grants,
                                receipts = receiptsRes ?: st.fiduciaryCenter.receipts,
                            ),
                        )
                    }
                }
            } catch (c: CancellationException) {
                throw c
            } catch (err: Exception) {
                _state.update { st ->
                    st.copy(fiduciaryCenter = st.fiduciaryCenter.copy(loading = false, error = err.message ?: "Refresh failed"))
                }
            }
        }
    }

    fun triggerEmergencyHalt(reason: String) {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(fiduciaryCenter = it.fiduciaryCenter.copy(busyAction = "halt", error = null)) }
            runCatching {
                ops.execute("constitution.halt", buildJsonObject { put("reason", reason.ifBlank { "Owner emergency halt" }) })
            }.onSuccess { outcome ->
                val obj = (outcome as? OperationExecuteOutcome.Completed)?.result?.data as? JsonObject
                val eventId = (obj?.get("event_id") as? JsonPrimitive)?.content.orEmpty()
                val nonce = (obj?.get("challenge_nonce") as? JsonPrimitive)?.content.orEmpty()
                _state.update { st ->
                    st.copy(
                        fiduciaryCenter = st.fiduciaryCenter.copy(
                            busyAction = null,
                            constitution = st.fiduciaryCenter.constitution.copy(
                                halted = true,
                                haltEventId = eventId,
                                challengeNonce = nonce,
                            ),
                        ),
                    )
                }
                showToast("Emergency Halt activated")
            }.onFailure { err ->
                _state.update { st ->
                    st.copy(fiduciaryCenter = st.fiduciaryCenter.copy(busyAction = null, error = err.message ?: "Halt failed"))
                }
            }
        }
    }

    fun requestBiometricResume() {
        val c = _state.value.fiduciaryCenter.constitution
        if (c.haltEventId.isNotBlank() && c.challengeNonce.isNotBlank()) {
            openBiometricResumeConfirm(c.haltEventId, c.challengeNonce)
            return
        }
        val ops = operationCoordinator ?: return
        scope.launch {
            runCatching {
                (ops.execute("constitution.show", buildJsonObject {}) as? OperationExecuteOutcome.Completed)
                    ?.let { SovereignParsers.parseConstitutionShow(it.result.data) }
            }.onSuccess { fresh ->
                if (fresh != null) {
                    _state.update { st -> st.copy(fiduciaryCenter = st.fiduciaryCenter.copy(constitution = fresh)) }
                }
                val latest = fresh ?: _state.value.fiduciaryCenter.constitution
                if (latest.haltEventId.isBlank() || latest.challengeNonce.isBlank()) {
                    showToast("No active halt challenge found", isError = true)
                } else {
                    openBiometricResumeConfirm(latest.haltEventId, latest.challengeNonce)
                }
            }.onFailure { err ->
                showToast(err.message ?: "Failed to load halt challenge", isError = true)
            }
        }
    }

    private fun openBiometricResumeConfirm(haltEventId: String, challengeNonce: String) {
        openOperationConfirm(
            operationId = "constitution.resume",
            title = "Biometric Resume from Halt",
            input = buildJsonObject {
                put("halt_event_id", haltEventId)
                put("challenge_nonce", challengeNonce)
                put("reason", "Owner biometric resume from mobile")
            },
            refreshTarget = "fiduciary",
        )
    }

    fun requestSaveConstitution(maxTxUsd: Double, maxDailyUsd: Double, forbiddenDomains: List<String>) {
        val current = _state.value.fiduciaryCenter.constitution
        val document = SovereignParsers.buildConstitutionSetDocument(
            current = current,
            maxTxUsd = maxTxUsd,
            maxDailyUsd = maxDailyUsd,
            forbiddenDomains = forbiddenDomains,
        )
        openOperationConfirm(
            operationId = "constitution.set",
            title = "Sign Owner Constitution",
            input = buildJsonObject {
                put("document", document)
            },
            refreshTarget = "fiduciary",
        )
    }

    fun requestPromoteTrustClass(operationClass: String, targetLevel: String) {
        if (SovereignParsers.isPermanentlyPinnedL0(operationClass) ||
            operationClass.trim().lowercase().startsWith("constitution.")
        ) {
            showToast("Class $operationClass is permanently pinned to L0", isError = true)
            return
        }
        openOperationConfirm(
            operationId = "constitution.trust-promote",
            title = "Promote $operationClass to $targetLevel",
            input = buildJsonObject {
                put("operation_class", operationClass)
                put("target_level", targetLevel)
                put("replay_passed", true)
            },
            refreshTarget = "fiduciary",
        )
    }

    fun requestEstateCheckin(challengeNonce: String) {
        _state.update { it.copy(fiduciaryCenter = it.fiduciaryCenter.copy(showEstateCheckinSheet = false)) }
        openOperationConfirm(
            operationId = "constitution.estate-checkin",
            title = "Confirm Owner Check-In",
            input = buildJsonObject {
                if (challengeNonce.isNotBlank()) put("challenge_nonce", challengeNonce)
            },
            refreshTarget = "fiduciary",
        )
    }

    fun dismissEstateCheckinSheet() {
        _state.update { it.copy(fiduciaryCenter = it.fiduciaryCenter.copy(showEstateCheckinSheet = false)) }
    }

    fun requestConfigureEstate(
        thresholdK: Int,
        totalN: Int,
        deadManDays: Int,
        preserveCircles: List<String>,
        shredCircles: List<String>,
        postMortem: String,
    ) {
        openOperationConfirm(
            operationId = "constitution.estate-configure",
            title = "Configure Digital Estate ($thresholdK-of-$totalN)",
            input = buildJsonObject {
                put("threshold_k", thresholdK)
                put("total_n", totalN)
                put("dead_man_window_days", deadManDays)
                put("preserve_circles", buildJsonArray { preserveCircles.forEach { add(JsonPrimitive(it)) } })
                put("shred_circles", buildJsonArray { shredCircles.forEach { add(JsonPrimitive(it)) } })
                put("post_mortem_simulation", postMortem)
            },
            refreshTarget = "fiduciary",
        )
    }

    fun cascadeRevokeGrant(grantId: String) {
        val ops = operationCoordinator ?: return
        scope.launch {
            runCatching {
                ops.execute("delegation.revoke", buildJsonObject { put("grant_id", grantId) })
            }.onSuccess {
                val revokedIds = collectSubtreeGrantIds(_state.value.fiduciaryCenter.grants, grantId)
                _state.update { st ->
                    st.copy(
                        fiduciaryCenter = st.fiduciaryCenter.copy(
                            grants = st.fiduciaryCenter.grants.filterNot { it.id in revokedIds },
                        ),
                    )
                }
                showToast("Grant and descendants revoked")
            }.onFailure { err ->
                showToast(err.message ?: "Revoke failed", isError = true)
            }
        }
    }

    private fun collectSubtreeGrantIds(
        grants: List<dev.aura.mobile.protocol.DelegationGrantItem>,
        rootId: String,
    ): Set<String> {
        val result = mutableSetOf(rootId)
        val queue = ArrayDeque(listOf(rootId))
        while (queue.isNotEmpty()) {
            val cur = queue.removeFirst()
            grants.filter { it.parentGrantId == cur }.forEach { child ->
                if (result.add(child.id)) queue.addLast(child.id)
            }
        }
        return result
    }

    fun requestIssueGrant(
        actorId: String,
        audience: String,
        scopes: List<String>,
        taskId: String,
        ttl: String = "",
        parentGrantId: String = "",
    ) {
        val cleanTaskId = taskId.trim()
        if (actorId.isBlank() || audience.isBlank() || cleanTaskId.isBlank() || scopes.none { it.isNotBlank() }) {
            showToast("Actor ID, audience, task ID, and at least one scope are required", isError = true)
            return
        }
        openOperationConfirm(
            operationId = "delegation.grant-issue",
            title = "Issue Scoped Delegation Grant",
            input = SovereignParsers.buildDelegationGrantIssueInput(
                actorId = actorId,
                audience = audience,
                scopes = scopes,
                taskId = cleanTaskId,
                ttl = ttl,
                parentGrantId = parentGrantId,
            ),
            refreshTarget = "fiduciary",
        )
    }

    fun registerTrustedReceiptSigner(keyId: String, sigAlg: String, publicKeyBytes: ByteArray) {
        if (keyId.isNotBlank() && sigAlg.isNotBlank() && publicKeyBytes.isNotEmpty()) {
            pinnedReceiptSigners[keyId] = sigAlg.lowercase() to publicKeyBytes.copyOf()
        }
    }

    private fun trustedReceiptSigners(): Map<String, Pair<String, ByteArray>> {
        val out = pinnedReceiptSigners.toMutableMap()
        val serverPub = serverPubKeyProvider()
        if (serverPub.size == 32) {
            val fp = AuraCrypto.computeFingerprint(serverPub)
            out.putIfAbsent(fp, "ed25519" to serverPub)
            val constKeyId = _state.value.fiduciaryCenter.constitution.signerKeyId
            if (constKeyId.isNotBlank()) {
                out.putIfAbsent(constKeyId, "ed25519" to serverPub)
            }
        }
        return out
    }

    fun inspectActionReceipt(receipt: ActionReceiptPayload) {
        val localOutcome = AuraCrypto.verifyActionReceipt(receipt, trustedReceiptSigners())
        _state.update { st ->
            st.copy(
                fiduciaryCenter = st.fiduciaryCenter.copy(
                    inspectingReceipt = receipt,
                    localReceiptVerification = localOutcome,
                    serverReceiptVerified = null,
                    serverReceiptVerifyMessage = null,
                ),
            )
        }
        val ops = operationCoordinator ?: return
        if (!_state.value.hasOperation("delegation.receipt-verify")) return
        scope.launch {
            runCatching {
                ops.execute("delegation.receipt-verify", buildJsonObject { put("receipt_id", receipt.id.ifBlank { receipt.effectIntentId }) })
            }.onSuccess { outcome ->
                val ok = outcome is OperationExecuteOutcome.Completed
                val msg = (outcome as? OperationExecuteOutcome.Completed)?.result?.lines?.firstOrNull().orEmpty()
                _state.update { st ->
                    st.copy(
                        fiduciaryCenter = st.fiduciaryCenter.copy(
                            serverReceiptVerified = ok,
                            serverReceiptVerifyMessage = msg,
                        ),
                    )
                }
            }.onFailure { err ->
                _state.update { st ->
                    st.copy(
                        fiduciaryCenter = st.fiduciaryCenter.copy(
                            serverReceiptVerified = false,
                            serverReceiptVerifyMessage = err.message,
                        ),
                    )
                }
            }
        }
    }

    fun dismissReceiptSheet() {
        _state.update { st ->
            st.copy(
                fiduciaryCenter = st.fiduciaryCenter.copy(
                    inspectingReceipt = null,
                    localReceiptVerification = null,
                    serverReceiptVerified = null,
                    serverReceiptVerifyMessage = null,
                ),
            )
        }
    }

    fun openAmbientFleet(tab: AmbientFleetTab = _state.value.ambientFleet.activeTab) {
        _state.update {
            it.copy(
                route = AppRoute.AMBIENT_FLEET,
                ambientFleet = it.ambientFleet.copy(
                    activeTab = tab,
                    ambientAvailable = it.ambientFleetAvailable,
                ),
            )
        }
        refreshNodeCapabilities()
        refreshAmbientFleet()
    }

    fun selectAmbientFleetTab(tab: AmbientFleetTab) {
        _state.update { it.copy(ambientFleet = it.ambientFleet.copy(activeTab = tab)) }
        if (tab != AmbientFleetTab.THIS_DEVICE) {
            refreshAmbientFleet()
        }
    }

    fun refreshAmbientFleet() {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(ambientFleet = it.ambientFleet.copy(loading = true, error = null)) }
            runCatching {
                val nodes = if (_state.value.hasOperation("ambient.nodes-list")) {
                    (ops.execute("ambient.nodes-list", buildJsonObject {}) as? OperationExecuteOutcome.Completed)
                        ?.let { SovereignParsers.parseAmbientNodes(it.result.data) }
                        .orEmpty()
                } else {
                    emptyList()
                }
                val rules = if (_state.value.hasOperation("ambient.rules-list")) {
                    (ops.execute("ambient.rules-list", buildJsonObject {}) as? OperationExecuteOutcome.Completed)
                        ?.let { SovereignParsers.parseAmbientRules(it.result.data) }
                        .orEmpty()
                } else {
                    emptyList()
                }
                _state.update { st ->
                    st.copy(ambientFleet = st.ambientFleet.copy(loading = false, nodes = nodes, rules = rules))
                }
            }.onFailure { err ->
                _state.update { st ->
                    st.copy(ambientFleet = st.ambientFleet.copy(loading = false, error = err.message ?: "Fleet refresh failed"))
                }
            }
        }
    }

    fun approveAmbientNode(nodeId: String, capabilitiesSha256: String) {
        openOperationConfirm(
            operationId = "ambient.nodes-approve",
            title = "Approve Ambient Node",
            input = buildJsonObject {
                put("node_id", nodeId)
                put("capabilities_sha256", capabilitiesSha256)
            },
            refreshTarget = "ambient",
        )
    }

    fun revokeAmbientNode(nodeId: String) {
        val ops = operationCoordinator ?: return
        scope.launch {
            runCatching {
                ops.execute("ambient.nodes-revoke", buildJsonObject { put("node_id", nodeId) })
            }.onSuccess {
                showToast("Ambient node revoked")
                refreshAmbientFleet()
            }.onFailure { err ->
                showToast(err.message ?: "Revoke failed", isError = true)
            }
        }
    }

    fun actuateAmbientNode(nodeId: String, hazardClass: String, action: String) {
        val node = _state.value.ambientFleet.nodes.firstOrNull { it.nodeId == nodeId }
        val built = SovereignParsers.buildAmbientActuateInput(
            nodeId = nodeId,
            hazardClass = hazardClass,
            rawAction = action,
            node = node,
            nowEpochMs = nowMs(),
        )
        if (built == null) {
            val isCritical = hazardClass == "security_critical" || hazardClass == "physical_irreversible"
            showToast(
                if (isCritical) {
                    "Critical actuation requires an actuator ID, action, and independent pre-condition"
                } else {
                    "Select a valid actuator ID and action"
                },
                isError = true,
            )
            return
        }
        val (operationId, input) = built
        if (operationId == "ambient.actuate-critical") {
            openOperationConfirm(
                operationId = operationId,
                title = "Critical Ambient Actuation",
                input = input,
                refreshTarget = "ambient",
            )
            return
        }
        val ops = operationCoordinator ?: return
        scope.launch {
            runCatching { ops.execute(operationId, input) }
                .onSuccess { showToast("Actuation dispatched") }
                .onFailure { err -> showToast(err.message ?: "Actuation failed", isError = true) }
        }
    }

    fun upsertAmbientRule(
        name: String,
        triggerEvent: String,
        actionKind: String,
        targetNodeId: String,
        hazardClass: String,
    ) {
        if (actionKind == "direct_actuate" &&
            (hazardClass == "security_critical" || hazardClass == "physical_irreversible")
        ) {
            showToast("direct_actuate is blocked for critical hazards", isError = true)
            return
        }
        val input = SovereignParsers.buildAmbientRuleUpsertInput(
            name = name,
            eventKind = triggerEvent,
            actionKind = actionKind,
            rawTargetNodeOrSpec = targetNodeId,
            hazardClass = hazardClass,
            nodes = _state.value.ambientFleet.nodes,
        )
        if (input == null) {
            showToast("Provide rule name, event kind, and required action config", isError = true)
            return
        }
        openOperationConfirm(
            operationId = "ambient.rules-upsert",
            title = "Save Ambient Rule",
            input = input,
            refreshTarget = "ambient",
        )
    }

    fun openPrivacyEdge(returnTo: AppRoute? = AppRoute.SETTINGS) {
        _state.update {
            it.copy(
                route = AppRoute.PRIVACY_EDGE,
                routeBackParents = updatedBackParents(it.routeBackParents, AppRoute.PRIVACY_EDGE, returnTo),
                privacyEdge = it.privacyEdge.copy(privacyAvailable = it.privacyAvailable),
            )
        }
        refreshPrivacyEdge()
    }

    fun refreshPrivacyEdge() {
        scope.launch {
            _state.update { it.copy(privacyEdge = it.privacyEdge.copy(loading = true, error = null)) }
            val installed = runCatching { localStore.listLocalSlmModels() }.getOrDefault(emptyList())
            val pendingTriage = runCatching { localStore.listEdgeTriageOutbox(limit = 500).size }.getOrDefault(0)
            val ops = operationCoordinator
            val privacyStatus = if (ops != null && _state.value.hasOperation("privacy.status")) {
                runCatching {
                    (ops.execute("privacy.status", buildJsonObject {}) as? OperationExecuteOutcome.Completed)
                        ?.let { SovereignParsers.parsePrivacyStatus(it.result.data) }
                }.getOrNull()
            } else {
                null
            }
            _state.update { st ->
                st.copy(
                    privacyEdge = st.privacyEdge.copy(
                        loading = false,
                        status = privacyStatus ?: st.privacyEdge.status,
                        installedModels = installed,
                        slmReady = installed.any { it.active },
                        slmAvailabilityReason = if (installed.any { it.active }) "Ready" else "No local SLM model loaded",
                        pendingEdgeTriageCount = pendingTriage,
                    ),
                )
            }
        }
    }

    fun runPrivacyScrubTest(sampleText: String) {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(privacyEdge = it.privacyEdge.copy(testingScrub = true, error = null)) }
            runCatching {
                ops.execute("privacy.test-scrub", buildJsonObject { put("text", sampleText) })
            }.onSuccess { outcome ->
                val result = (outcome as? OperationExecuteOutcome.Completed)
                    ?.let { SovereignParsers.parsePrivacyScrubTest(it.result.data) }
                _state.update { st ->
                    st.copy(privacyEdge = st.privacyEdge.copy(testingScrub = false, lastScrubResult = result))
                }
            }.onFailure { err ->
                _state.update { st ->
                    st.copy(privacyEdge = st.privacyEdge.copy(testingScrub = false, error = err.message ?: "Scrub test failed"))
                }
            }
        }
    }

    fun clearPrivacyScrubTest() {
        _state.update { it.copy(privacyEdge = it.privacyEdge.copy(lastScrubResult = null)) }
    }

    fun activateLocalSlmModel(modelId: String) {
        scope.launch {
            val res = edgeSlmCoordinator.activateModel(modelId)
            if (res.isFailure) {
                showToast(res.exceptionOrNull()?.message ?: "Failed to activate local SLM", isError = true)
                return@launch
            }
            pushNodeEdgeFeaturesUpdate()
            refreshPrivacyEdge()
            showToast("Local SLM activated")
        }
    }

    fun deactivateLocalSlm() {
        scope.launch {
            edgeSlmCoordinator.deactivateAll()
            pushNodeEdgeFeaturesUpdate()
            refreshPrivacyEdge()
            showToast("Local SLM unloaded")
        }
    }

    fun deleteLocalSlmModel(modelId: String) {
        scope.launch {
            edgeSlmCoordinator.deleteModel(modelId)
            pushNodeEdgeFeaturesUpdate()
            refreshPrivacyEdge()
            showToast("Local SLM deleted")
        }
    }

    fun runOfflineAdvisoryTriage(prompt: String) {
        scope.launch {
            val deviceId = _state.value.paired?.deviceId?.ifBlank { "local-device" } ?: "local-device"
            val cached = _state.value.sessions.take(5).map { it.title }
            val outcome = edgeSlmCoordinator.runOfflineTriageAndQueue(
                deviceId = deviceId,
                prompt = prompt,
                cachedContext = cached,
            )
            outcome.onSuccess { (output, _) ->
                val pending = edgeSlmCoordinator.pendingOutboxCount()
                _state.update { st ->
                    st.copy(
                        privacyEdge = st.privacyEdge.copy(
                            pendingEdgeTriageCount = pending,
                            lastOfflineAdvisory = "${output.advisoryLabel}: ${output.summaryRedacted}",
                        ),
                    )
                }
                if (_state.value.connectionState == RealtimeConnectionState.CONNECTED) {
                    runCatching { flushEdgeTriageOutboxIfOnline() }
                }
            }.onFailure { err ->
                showToast(err.message ?: "No verified local SLM active", isError = true)
            }
        }
    }

    fun openMeshSync(returnTo: AppRoute? = AppRoute.SETTINGS) {
        _state.update { st ->
            st.copy(
                route = AppRoute.MESH_SYNC,
                routeBackParents = updatedBackParents(st.routeBackParents, AppRoute.MESH_SYNC, returnTo),
                meshSync = st.meshSync.copy(meshAvailable = st.meshAvailable),
            )
        }
        refreshMeshSync()
    }

    fun refreshMeshSync() {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(meshSync = it.meshSync.copy(loading = true, error = null)) }
            runCatching {
                val statusData = if (_state.value.hasOperation("mesh.status")) {
                    (ops.execute("mesh.status", buildJsonObject {}) as? OperationExecuteOutcome.Completed)?.result?.data
                } else {
                    null
                }
                val peersData = if (_state.value.hasOperation("mesh.peers-list")) {
                    (ops.execute("mesh.peers-list", buildJsonObject {}) as? OperationExecuteOutcome.Completed)?.result?.data
                } else {
                    null
                }
                val parsed = SovereignParsers.parseMeshStatus(statusData, peersData)
                _state.update { st ->
                    st.copy(meshSync = st.meshSync.copy(loading = false, status = parsed))
                }
            }.onFailure { err ->
                _state.update { st ->
                    st.copy(meshSync = st.meshSync.copy(loading = false, error = err.message ?: "Mesh status failed"))
                }
            }
        }
    }

    fun triggerMeshSyncNow() {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { it.copy(meshSync = it.meshSync.copy(syncing = true, error = null)) }
            runCatching {
                ops.execute("mesh.sync-now", buildJsonObject {})
            }.onSuccess {
                _state.update { it.copy(meshSync = it.meshSync.copy(syncing = false)) }
                showToast("Mesh sync completed")
                refreshMeshSync()
            }.onFailure { err ->
                _state.update { st ->
                    st.copy(meshSync = st.meshSync.copy(syncing = false, error = err.message ?: "Mesh sync failed"))
                }
            }
        }
    }

    fun approveMeshPeer(nodeId: String) {
        val peer = _state.value.meshSync.status.peers.firstOrNull { it.nodeId == nodeId }
        if (peer == null) {
            showToast("Mesh peer not found; refresh peers and retry", isError = true)
            return
        }
        if (peer.status.equals("revoked", ignoreCase = true)) {
            showToast("Revoked mesh peer cannot be approved", isError = true)
            return
        }
        val input = SovereignParsers.buildMeshApprovePeerInput(peer)
        if (input == null) {
            showToast("Peer signing and KEM public keys are unavailable; refresh peers and retry", isError = true)
            return
        }
        openOperationConfirm(
            operationId = "mesh.peers-approve",
            title = "Approve Mesh Peer",
            input = input,
            refreshTarget = "mesh",
        )
    }

    fun revokeMeshPeer(nodeId: String) {
        val peer = _state.value.meshSync.status.peers.firstOrNull { it.nodeId == nodeId }
        if (peer != null && peer.status.equals("revoked", ignoreCase = true)) {
            showToast("Mesh peer is already revoked", isError = true)
            return
        }
        openOperationConfirm(
            operationId = "mesh.peers-revoke",
            title = "Revoke Peer & Rotate Epoch",
            input = buildJsonObject { put("node_id", nodeId) },
            refreshTarget = "mesh",
        )
    }

    fun failoverMeshLeader(targetNodeId: String) {
        val peer = _state.value.meshSync.status.peers.firstOrNull { it.nodeId == targetNodeId }
        if (peer != null && peer.status.lowercase() !in setOf("active", "approved")) {
            showToast("Only active peers can become mesh leader", isError = true)
            return
        }
        openOperationConfirm(
            operationId = "mesh.failover",
            title = "Failover Mesh Leader",
            input = buildJsonObject { put("target_node_id", targetNodeId) },
            refreshTarget = "mesh",
        )
    }

    fun openDevicesAndNodes(
        tab: DevicesAndNodesTab = _state.value.devicesAndNodesTab,
        returnTo: AppRoute? = AppRoute.SETTINGS,
    ) {
        _state.update { st ->
            st.copy(
                route = AppRoute.DEVICES_AND_NODES,
                routeBackParents = updatedBackParents(st.routeBackParents, AppRoute.DEVICES_AND_NODES, returnTo),
                devicesAndNodesTab = tab,
            )
        }
        refreshNodeTargets()
        refreshPairedDevices()
        refreshWebSessions()
        refreshNodeCapabilities()
        if (tab == DevicesAndNodesTab.ACTIVITY_LOG) {
            refreshNodeAudit()
        }
    }

    fun selectDevicesAndNodesTab(tab: DevicesAndNodesTab) {
        _state.update { it.copy(devicesAndNodesTab = tab) }
        when (tab) {
            DevicesAndNodesTab.ALL_NODES -> {
                refreshNodeTargets()
                refreshPairedDevices()
                refreshWebSessions()
            }
            DevicesAndNodesTab.THIS_DEVICE -> refreshNodeCapabilities()
            DevicesAndNodesTab.ACTIVITY_LOG -> refreshNodeAudit()
        }
    }

    fun openLinkWebSessionSheet(prefillUri: String? = null) {
        webQrLoginJob?.cancel()
        webQrInspectGen++
        _state.update {
            it.copy(
                linkWebSessionSheet = LinkWebSessionSheetState(
                    visible = true,
                    step = LinkWebSessionStep.SCAN,
                    rawUriInput = prefillUri.orEmpty(),
                ),
            )
        }
        if (!prefillUri.isNullOrBlank()) {
            handleWebLoginQrInput(prefillUri)
        }
    }

    fun dismissLinkWebSessionSheet() {
        webQrLoginJob?.cancel()
        webQrInspectGen++
        _state.update { it.copy(linkWebSessionSheet = LinkWebSessionSheetState(visible = false)) }
    }

    fun resetLinkWebSessionToScan() {
        webQrLoginJob?.cancel()
        webQrInspectGen++
        _state.update {
            it.copy(
                linkWebSessionSheet = LinkWebSessionSheetState(
                    visible = true,
                    step = LinkWebSessionStep.SCAN,
                ),
            )
        }
    }

    fun updateLinkWebSessionUriInput(raw: String) {
        _state.update { st ->
            st.copy(
                linkWebSessionSheet = st.linkWebSessionSheet.copy(
                    rawUriInput = raw,
                    error = null,
                    fingerprintMismatch = false,
                ),
            )
        }
    }

    fun handleWebLoginQrInput(rawUri: String) {
        val trimmed = rawUri.trim()
        val paired = _state.value.paired
        if (paired == null) {
            _state.update { st ->
                st.copy(
                    linkWebSessionSheet = st.linkWebSessionSheet.copy(
                        visible = true,
                        step = LinkWebSessionStep.SCAN,
                        rawUriInput = trimmed,
                        error = "Connect this phone to your Aura first.",
                        fingerprintMismatch = false,
                    ),
                )
            }
            return
        }
        val parsed = try {
            parseWebLoginQrUri(trimmed)
        } catch (_: IllegalArgumentException) {
            _state.update { st ->
                st.copy(
                    linkWebSessionSheet = st.linkWebSessionSheet.copy(
                        visible = true,
                        step = LinkWebSessionStep.SCAN,
                        rawUriInput = trimmed,
                        error = "This isn't a browser sign-in code from Aura.",
                        fingerprintMismatch = false,
                    ),
                )
            }
            return
        }
        if (!verifyWebLoginServerFingerprint(parsed.serverFingerprint, paired.serverFingerprint)) {
            _state.update { st ->
                st.copy(
                    linkWebSessionSheet = st.linkWebSessionSheet.copy(
                        visible = true,
                        step = LinkWebSessionStep.SCAN,
                        rawUriInput = trimmed,
                        scannedLoginId = parsed.loginId,
                        scannedServerFingerprint = parsed.serverFingerprint,
                        busy = false,
                        fingerprintMismatch = true,
                        error = "This code belongs to a different Aura. Nothing was sent.",
                    ),
                )
            }
            return
        }
        webQrLoginJob?.cancel()
        val gen = ++webQrInspectGen
        _state.update { st ->
            st.copy(
                linkWebSessionSheet = st.linkWebSessionSheet.copy(
                    visible = true,
                    step = LinkWebSessionStep.INSPECTING,
                    rawUriInput = trimmed,
                    scannedLoginId = parsed.loginId,
                    scannedServerFingerprint = parsed.serverFingerprint,
                    inspected = null,
                    inspectedReceivedAtMs = 0L,
                    selectedChoice = null,
                    busy = true,
                    error = null,
                    fingerprintMismatch = false,
                ),
            )
        }
        webQrLoginJob = scope.launch {
            try {
                val resp = api.inspectWebQrLogin(paired.baseUrl, paired.credential, parsed.loginId)
                if (gen != webQrInspectGen) return@launch
                if (!resp.state.equals("pending", ignoreCase = true)) {
                    _state.update { st ->
                        st.copy(
                            linkWebSessionSheet = st.linkWebSessionSheet.copy(
                                step = LinkWebSessionStep.EXPIRED_OR_CANCELLED,
                                inspected = resp,
                                inspectedReceivedAtMs = nowMs(),
                                busy = false,
                                error = "This code has already ended. Show a new code on your browser and scan again.",
                            ),
                        )
                    }
                    return@launch
                }
                val validChoices = resp.choices.map { it.trim() }.filter { c ->
                    c.length == 2 && c.toIntOrNull()?.let { it in 10..99 } == true
                }
                if (resp.choices.size != 3 || validChoices.size != 3 || validChoices.toSet().size != 3) {
                    _state.update { st ->
                        st.copy(
                            linkWebSessionSheet = st.linkWebSessionSheet.copy(
                                step = LinkWebSessionStep.EXPIRED_OR_CANCELLED,
                                inspected = resp,
                                inspectedReceivedAtMs = nowMs(),
                                busy = false,
                                error = "Update Aura on your computer before signing in a browser from this phone.",
                            ),
                        )
                    }
                    return@launch
                }
                _state.update { st ->
                    st.copy(
                        linkWebSessionSheet = st.linkWebSessionSheet.copy(
                            step = LinkWebSessionStep.VERIFY,
                            inspected = resp.copy(choices = validChoices),
                            inspectedReceivedAtMs = nowMs(),
                            selectedChoice = null,
                            busy = false,
                            error = null,
                        ),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (gen != webQrInspectGen) return@launch
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                if (e.statusCode == 409 || e.errorCode == "qr_login_not_pending" || e.statusCode == 404) {
                    _state.update { st ->
                        st.copy(
                            linkWebSessionSheet = st.linkWebSessionSheet.copy(
                                step = LinkWebSessionStep.EXPIRED_OR_CANCELLED,
                                busy = false,
                                error = "This code has ended. Show a new code on your browser and scan again.",
                            ),
                        )
                    }
                } else {
                    _state.update { st ->
                        st.copy(
                            linkWebSessionSheet = st.linkWebSessionSheet.copy(
                                step = LinkWebSessionStep.SCAN,
                                busy = false,
                                error = "Couldn't check this sign-in request. Try scanning again.",
                            ),
                        )
                    }
                }
            } catch (_: Exception) {
                if (gen != webQrInspectGen) return@launch
                _state.update { st ->
                    st.copy(
                        linkWebSessionSheet = st.linkWebSessionSheet.copy(
                            step = LinkWebSessionStep.SCAN,
                            busy = false,
                            error = "Couldn't reach your Aura. Check your connection and try again.",
                        ),
                    )
                }
            }
        }
    }

    fun approveWebQrLogin(choice: String) {
        val st = _state.value
        val paired = st.paired ?: return
        val sheet = st.linkWebSessionSheet
        val inspected = sheet.inspected ?: return
        val loginId = sheet.scannedLoginId.trim()
        val cleanChoice = choice.trim()
        if (loginId.isEmpty() || sheet.busy) return
        if (cleanChoice !in inspected.choices) {
            _state.update { cur ->
                cur.copy(
                    linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                        error = "Tap one of the three numbers shown on screen.",
                    ),
                )
            }
            return
        }
        val gen = webQrInspectGen
        _state.update { cur ->
            cur.copy(
                linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                    busy = true,
                    selectedChoice = cleanChoice,
                    error = null,
                ),
            )
        }
        webQrLoginJob?.cancel()
        webQrLoginJob = scope.launch {
            val proof = try {
                approvalCoordinator.signWebQrLoginApproval(
                    loginId = loginId,
                    choice = cleanChoice,
                    stay = inspected.stay,
                    browserLabel = inspected.displayBrowserLabel,
                )
            } catch (c: CancellationException) {
                throw c
            } catch (_: dev.aura.mobile.security.BiometricCancelledException) {
                if (gen != webQrInspectGen) return@launch
                _state.update { cur ->
                    cur.copy(
                        linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                            busy = false,
                            selectedChoice = null,
                            error = "Confirmation was cancelled. Tap the matching number to try again.",
                        ),
                    )
                }
                return@launch
            } catch (_: dev.aura.mobile.security.SecureStorageUnavailableException) {
                if (gen != webQrInspectGen) return@launch
                _state.update { cur ->
                    cur.copy(
                        linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                            busy = false,
                            selectedChoice = null,
                            error = "Turn on screen lock or fingerprint on this phone to approve browser sign-in.",
                        ),
                    )
                }
                return@launch
            } catch (_: UnsupportedOperationException) {
                if (gen != webQrInspectGen) return@launch
                _state.update { cur ->
                    cur.copy(
                        linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                            busy = false,
                            selectedChoice = null,
                            error = "Turn on screen lock or fingerprint on this phone to approve browser sign-in.",
                        ),
                    )
                }
                return@launch
            } catch (_: Exception) {
                if (gen != webQrInspectGen) return@launch
                _state.update { cur ->
                    cur.copy(
                        linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                            busy = false,
                            selectedChoice = null,
                            error = "Couldn't confirm with this phone's security key. Try again or reconnect this phone.",
                        ),
                    )
                }
                return@launch
            }
            if (gen != webQrInspectGen) return@launch
            try {
                val resp = api.approveWebQrLogin(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    loginId = loginId,
                    request = WebQrLoginApproveRequest(
                        choice = cleanChoice,
                        unlockProof = proof,
                    ),
                )
                if (gen != webQrInspectGen) return@launch
                _state.update { cur ->
                    cur.copy(
                        linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                            step = LinkWebSessionStep.APPROVED,
                            inspected = resp,
                            selectedChoice = cleanChoice,
                            busy = false,
                            error = null,
                        ),
                    )
                }
                showToast("Browser signed in")
                refreshWebSessions()
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (gen != webQrInspectGen) return@launch
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                when {
                    e.errorCode == "wrong_choice" -> {
                        _state.update { cur ->
                            cur.copy(
                                linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                                    step = LinkWebSessionStep.WRONG_CHOICE,
                                    busy = false,
                                    selectedChoice = null,
                                    error = "Nobody was let in, and this code has ended.",
                                ),
                            )
                        }
                    }
                    e.statusCode == 409 || e.errorCode == "qr_login_not_pending" || e.statusCode == 404 -> {
                        _state.update { cur ->
                            cur.copy(
                                linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                                    step = LinkWebSessionStep.EXPIRED_OR_CANCELLED,
                                    busy = false,
                                    selectedChoice = null,
                                    error = "This code has ended. Show a new code on your browser and scan again.",
                                ),
                            )
                        }
                    }
                    e.statusCode == 403 && (e.errorCode == "unlock_proof_required" || e.errorCode == "unlock_proof_invalid") -> {
                        _state.update { cur ->
                            cur.copy(
                                linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                                    busy = false,
                                    selectedChoice = null,
                                    error = "Your phone couldn't confirm it was you. Tap the matching number to try again.",
                                ),
                            )
                        }
                    }
                    e.statusCode == 429 -> {
                        _state.update { cur ->
                            cur.copy(
                                linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                                    busy = false,
                                    selectedChoice = null,
                                    error = "Too many tries right now. Wait a few minutes before trying again.",
                                ),
                            )
                        }
                    }
                    else -> {
                        _state.update { cur ->
                            cur.copy(
                                linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                                    busy = false,
                                    selectedChoice = null,
                                    error = "Couldn't complete sign-in. Try tapping the matching number again.",
                                ),
                            )
                        }
                    }
                }
            } catch (_: Exception) {
                if (gen != webQrInspectGen) return@launch
                _state.update { cur ->
                    cur.copy(
                        linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                            busy = false,
                            selectedChoice = null,
                            error = "Couldn't reach your Aura. Try tapping the matching number again.",
                        ),
                    )
                }
            }
        }
    }

    fun rejectWebQrLogin() {
        val st = _state.value
        val paired = st.paired ?: return
        val loginId = st.linkWebSessionSheet.scannedLoginId.trim()
        if (loginId.isEmpty() || st.linkWebSessionSheet.busy) return
        val gen = webQrInspectGen
        _state.update { cur ->
            cur.copy(
                linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                    busy = true,
                    selectedChoice = null,
                    error = null,
                ),
            )
        }
        webQrLoginJob?.cancel()
        webQrLoginJob = scope.launch {
            try {
                api.rejectWebQrLogin(paired.baseUrl, paired.credential, loginId)
                if (gen != webQrInspectGen) return@launch
                _state.update { cur ->
                    cur.copy(
                        linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                            step = LinkWebSessionStep.REJECTED,
                            busy = false,
                            error = null,
                        ),
                    )
                }
                showToast("Nobody was let in")
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (gen != webQrInspectGen) return@launch
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                if (e.statusCode == 409 || e.errorCode == "qr_login_not_pending" || e.statusCode == 404) {
                    _state.update { cur ->
                        cur.copy(
                            linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                                step = LinkWebSessionStep.EXPIRED_OR_CANCELLED,
                                busy = false,
                                error = "This code has already ended.",
                            ),
                        )
                    }
                } else {
                    _state.update { cur ->
                        cur.copy(
                            linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                                busy = false,
                                error = "Couldn't block the request right now. Try again.",
                            ),
                        )
                    }
                }
            } catch (_: Exception) {
                if (gen != webQrInspectGen) return@launch
                _state.update { cur ->
                    cur.copy(
                        linkWebSessionSheet = cur.linkWebSessionSheet.copy(
                            busy = false,
                            error = "Couldn't reach your Aura. Try again.",
                        ),
                    )
                }
            }
        }
    }

    fun refreshWebSessions() {
        val paired = _state.value.paired ?: return
        val gen = ++webSessionsGen
        scope.launch {
            _state.update { it.copy(webSessions = it.webSessions.copy(loading = true, error = null)) }
            try {
                val resp = api.listWebSessions(paired.baseUrl, paired.credential)
                if (gen != webSessionsGen) return@launch
                _state.update {
                    it.copy(
                        webSessions = it.webSessions.copy(
                            loading = false,
                            error = null,
                            sessions = resp.sessions,
                        ),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (gen != webSessionsGen) return@launch
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                _state.update {
                    it.copy(
                        webSessions = it.webSessions.copy(
                            loading = false,
                            error = e.message.ifBlank { "Failed to load web sessions" },
                        ),
                    )
                }
            } catch (e: Exception) {
                if (gen != webSessionsGen) return@launch
                _state.update {
                    it.copy(
                        webSessions = it.webSessions.copy(
                            loading = false,
                            error = e.message ?: "Failed to load web sessions",
                        ),
                    )
                }
            }
        }
    }

    fun revokeWebSession(sessionId: String) {
        val paired = _state.value.paired ?: return
        if (sessionId.isBlank()) return
        scope.launch {
            _state.update { it.copy(webSessions = it.webSessions.copy(busySessionId = sessionId, error = null)) }
            try {
                api.revokeWebSession(paired.baseUrl, paired.credential, sessionId)
                _state.update { st ->
                    st.copy(
                        webSessions = st.webSessions.copy(
                            busySessionId = null,
                            sessions = st.webSessions.sessions.filterNot { it.sessionId == sessionId },
                        ),
                    )
                }
                showToast("Web session signed out")
                refreshWebSessions()
                refreshPairedDevices()
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                _state.update { it.copy(webSessions = it.webSessions.copy(busySessionId = null)) }
                showToast(e.message.ifBlank { "Failed to sign out web session" }, isError = true)
            } catch (e: Exception) {
                _state.update { it.copy(webSessions = it.webSessions.copy(busySessionId = null)) }
                showToast(e.message ?: "Failed to sign out web session", isError = true)
            }
        }
    }

    fun revokeAllWebSessions() {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(webSessions = it.webSessions.copy(revokingAll = true, error = null)) }
            try {
                val resp = api.revokeAllWebSessions(paired.baseUrl, paired.credential)
                _state.update { st ->
                    st.copy(
                        webSessions = st.webSessions.copy(
                            revokingAll = false,
                            sessions = emptyList(),
                        ),
                    )
                }
                val n = resp.revokedCount
                showToast("Signed out $n web session${if (n == 1) "" else "s"}")
                refreshWebSessions()
                refreshPairedDevices()
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                _state.update { it.copy(webSessions = it.webSessions.copy(revokingAll = false)) }
                showToast(e.message.ifBlank { "Failed to sign out web sessions" }, isError = true)
            } catch (e: Exception) {
                _state.update { it.copy(webSessions = it.webSessions.copy(revokingAll = false)) }
                showToast(e.message ?: "Failed to sign out web sessions", isError = true)
            }
        }
    }

    fun openAstralRemote(returnTo: AppRoute? = AppRoute.WORKSPACE_HUB) {
        _state.update { st ->
            st.copy(
                route = AppRoute.ASTRAL_REMOTE,
                routeBackParents = updatedBackParents(st.routeBackParents, AppRoute.ASTRAL_REMOTE, returnTo),
                astralRemote = st.astralRemote.copy(
                    pendingDesktopApprovals = filterPendingDesktopApprovals(st.approvals),
                ),
            )
        }
        refreshAstralRemote()
    }

    private suspend fun refreshApprovalsBestEffort(paired: PairedDeviceState) {
        try {
            refreshApprovalsOnly(paired)
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
        }
    }

    fun refreshAstralRemote() {
        val paired = _state.value.paired ?: return
        val seq = ++astralRefreshSeq
        scope.launch {
            _state.update { it.copy(astralRemote = it.astralRemote.copy(loading = true, error = null)) }
            try {
                val (nodesResp, sessionsResp) = coroutineScope {
                    val nDef = async { api.listDesktopNodes(paired.baseUrl, paired.credential) }
                    val sDef = async { api.listDesktopSessions(paired.baseUrl, paired.credential) }
                    val aDef = async { refreshApprovalsBestEffort(paired) }
                    aDef.await()
                    nDef.await() to sDef.await()
                }
                if (seq != astralRefreshSeq) return@launch
                _state.update { st ->
                    val selected = st.astralRemote.selectedDeviceId.ifBlank {
                        nodesResp.nodes.firstOrNull { it.online && it.astralEnabled }?.deviceId
                            ?: nodesResp.nodes.firstOrNull()?.deviceId.orEmpty()
                    }
                    val pendingApprovals = filterPendingDesktopApprovals(st.approvals)
                    val activeArtIds = pendingApprovals
                        .map(::extractDesktopApprovalPreviewArtifactId)
                        .filter { it.isNotBlank() }
                        .toSet()
                    val prunedCache = st.astralRemote.approvalPreviewImages.filterKeys { it in activeArtIds }
                    st.copy(
                        astralRemote = st.astralRemote.copy(
                            loading = false,
                            error = null,
                            nodes = nodesResp.nodes,
                            sessions = sessionsResp.sessions,
                            selectedDeviceId = selected,
                            pendingDesktopApprovals = pendingApprovals,
                            approvalPreviewImages = prunedCache,
                        ),
                    )
                }
                fetchAstralApprovalPreviews(paired)
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                if (seq != astralRefreshSeq) return@launch
                _state.update {
                    it.copy(
                        astralRemote = it.astralRemote.copy(
                            loading = false,
                            error = friendlyAstralError(e.message),
                        ),
                    )
                }
            }
        }
    }

    private fun fetchAstralApprovalPreviews(paired: PairedDeviceState) {
        val pending = filterPendingDesktopApprovals(_state.value.approvals)
        val cached = _state.value.astralRemote.approvalPreviewImages
        val missingIds = pending
            .map(::extractDesktopApprovalPreviewArtifactId)
            .filter { it.isNotBlank() && it !in cached }
            .distinct()
        if (missingIds.isEmpty()) return
        scope.launch {
            for (artId in missingIds) {
                try {
                    val bytes = api.downloadAttachment(paired.baseUrl, paired.credential, artId)
                    if (bytes.isNotEmpty()) {
                        _state.update { st ->
                            val next = st.astralRemote.approvalPreviewImages + (artId to bytes)
                            st.copy(astralRemote = st.astralRemote.copy(approvalPreviewImages = next))
                        }
                    }
                } catch (c: CancellationException) {
                    throw c
                } catch (_: Exception) {
                }
            }
        }
    }

    fun selectAstralNode(deviceId: String) {
        _state.update { it.copy(astralRemote = it.astralRemote.copy(selectedDeviceId = deviceId)) }
    }

    fun switchAstralSessionMode(sessionId: String, mode: String) {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = true, error = null, modeNotice = null)) }
            try {
                val resp = api.setDesktopSessionMode(paired.baseUrl, paired.credential, sessionId, mode)
                if (resp.approvalTokenId.isNotBlank()) {
                    refreshApprovalsBestEffort(paired)
                    val notice = "Confirm in the approval card above to switch to Co-Pilot."
                    _state.update {
                        it.copy(
                            astralRemote = it.astralRemote.copy(
                                busy = false,
                                modeNotice = notice,
                                pendingDesktopApprovals = filterPendingDesktopApprovals(it.approvals),
                            ),
                            toastMessage = notice,
                        )
                    }
                    fetchAstralApprovalPreviews(paired)
                } else {
                    _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = false)) }
                    refreshAstralRemote()
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                val msg = friendlyAstralError(e.message)
                _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = false, error = msg)) }
                showToast(msg, isError = true)
            }
        }
    }

    fun toggleAstralSessionPause(sessionId: String, pause: Boolean) {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = true, error = null)) }
            try {
                if (pause) {
                    api.pauseDesktopSession(paired.baseUrl, paired.credential, sessionId)
                } else {
                    api.resumeDesktopSession(paired.baseUrl, paired.credential, sessionId)
                }
                _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = false)) }
                refreshAstralRemote()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                val msg = friendlyAstralError(e.message)
                _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = false, error = msg)) }
                showToast(msg, isError = true)
            }
        }
    }

    fun abortAstralSession(sessionId: String) {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = true, error = null)) }
            try {
                api.abortDesktopSession(paired.baseUrl, paired.credential, sessionId)
                _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = false)) }
                refreshAstralRemote()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                val msg = friendlyAstralError(e.message)
                _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = false, error = msg)) }
                showToast(msg, isError = true)
            }
        }
    }

    fun panicAllAstralSessions() {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = true, error = null)) }
            try {
                val res = api.panicAllDesktopSessions(paired.baseUrl, paired.credential)
                val msg = if (res.abortedCount > 0) {
                    "Halted ${res.abortedCount} active desktop session${if (res.abortedCount == 1) "" else "s"}."
                } else {
                    "Panic broadcast sent to all connected desktops."
                }
                _state.update {
                    it.copy(
                        astralRemote = it.astralRemote.copy(busy = false, panicBanner = msg),
                        toastMessage = msg,
                    )
                }
                refreshAstralRemote()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                val msg = friendlyAstralError(e.message)
                _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = false, error = msg)) }
                showToast(msg, isError = true)
            }
        }
    }

    fun openAstralCompileSkill(sessionId: String) {
        val session = _state.value.astralRemote.sessions.firstOrNull { it.id == sessionId }
        val suggested = suggestAstralSkillSlug(session?.focusedAppId.orEmpty())
        _state.update {
            it.copy(
                astralRemote = it.astralRemote.copy(
                    compileSessionId = sessionId,
                    compileDraftName = suggested,
                    compileDraftDescription = "",
                ),
            )
        }
    }

    fun dismissAstralCompileSkill() {
        _state.update { it.copy(astralRemote = it.astralRemote.copy(compileSessionId = null)) }
    }

    fun updateAstralCompileName(name: String) {
        _state.update { it.copy(astralRemote = it.astralRemote.copy(compileDraftName = name)) }
    }

    fun updateAstralCompileDescription(description: String) {
        _state.update { it.copy(astralRemote = it.astralRemote.copy(compileDraftDescription = description)) }
    }

    fun submitAstralCompileSkill() {
        val paired = _state.value.paired ?: return
        val astral = _state.value.astralRemote
        val sessionId = astral.compileSessionId ?: return
        val validation = validateAstralSkillName(astral.compileDraftName)
        if (!validation.isValid) return
        scope.launch {
            _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = true, error = null)) }
            try {
                val resp = api.compileDesktopSkill(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    sessionId = sessionId,
                    request = dev.aura.mobile.protocol.DesktopCompileSkillRequest(
                        skillName = validation.normalizedSlug,
                        description = astral.compileDraftDescription.trim(),
                    ),
                )
                _state.update {
                    it.copy(
                        astralRemote = it.astralRemote.copy(
                            busy = false,
                            compileSessionId = null,
                            lastCompiledSkill = resp.toNotice(sessionId),
                            activeSkillReview = null,
                        ),
                        toastMessage = "Skill saved for review",
                    )
                }
                refreshAstralRemote()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                val msg = friendlyAstralError(e.message)
                _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = false, error = msg)) }
                showToast(msg, isError = true)
            }
        }
    }

    fun reviewCompiledAstralSkill(skillId: String) {
        val trimmed = skillId.trim()
        if (trimmed.isEmpty()) return
        val ops = operationCoordinator
        if (ops == null) {
            navigate(AppRoute.INBOX, returnTo = AppRoute.ASTRAL_REMOTE)
            return
        }
        scope.launch {
            _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = true, error = null)) }
            try {
                val input = buildJsonObject { put("id", trimmed) }
                when (val outcome = ops.execute("skills.review", input = input, sessionId = _state.value.activeSessionId)) {
                    is OperationExecuteOutcome.Completed -> {
                        val parsed = parseSkillsReviewPayload(trimmed, outcome.result.data)
                        _state.update {
                            it.copy(
                                astralRemote = it.astralRemote.copy(
                                    busy = false,
                                    activeSkillReview = parsed,
                                ),
                            )
                        }
                    }
                    is OperationExecuteOutcome.Async -> {
                        _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = false)) }
                        navigate(AppRoute.INBOX, returnTo = AppRoute.ASTRAL_REMOTE)
                    }
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                val msg = friendlyAstralError(e.message)
                _state.update { it.copy(astralRemote = it.astralRemote.copy(busy = false, error = msg)) }
                showToast(msg, isError = true)
            }
        }
    }

    fun activateReviewedAstralSkill() {
        val review = _state.value.astralRemote.activeSkillReview ?: return
        if (review.digest.isBlank()) return
        val input = buildJsonObject {
            put("id", review.skillId)
            put("digest", review.digest)
            if (review.requestedCapabilities.isNotEmpty()) {
                put(
                    "grant",
                    kotlinx.serialization.json.JsonArray(
                        review.requestedCapabilities.map { kotlinx.serialization.json.JsonPrimitive(it) },
                    ),
                )
            }
        }
        openOperationConfirm(
            operationId = "skills.accept",
            title = "Activate ${review.displayName}",
            input = input,
        )
        _state.update { it.copy(astralRemote = it.astralRemote.copy(activeSkillReview = null)) }
    }

    fun dismissAstralSkillReview() {
        _state.update { it.copy(astralRemote = it.astralRemote.copy(activeSkillReview = null)) }
    }

    fun dismissAstralModeNotice() {
        _state.update { it.copy(astralRemote = it.astralRemote.copy(modeNotice = null)) }
    }

    fun openActiveNodes(
        tab: ActiveNodesTab = _state.value.activeNodesTab,
        returnTo: AppRoute? = AppRoute.WORKSPACE_HUB,
    ) {
        _state.update { st ->
            st.copy(
                route = AppRoute.ACTIVE_NODES,
                routeBackParents = updatedBackParents(st.routeBackParents, AppRoute.ACTIVE_NODES, returnTo),
                activeNodesTab = tab,
            )
        }
        refreshNodeTargets()
        if (_state.value.ambientFleetAvailable) {
            refreshAmbientFleet()
        }
    }

    fun selectActiveNodesTab(tab: ActiveNodesTab) {
        _state.update { it.copy(activeNodesTab = tab) }
        if (tab == ActiveNodesTab.SPATIAL_BUS && _state.value.ambientFleetAvailable) {
            refreshAmbientFleet()
        } else {
            refreshNodeTargets()
        }
    }

    fun refreshNodeTargets() {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(nodeTargetsLoading = true, nodeTargetsError = null) }
            try {
                val resp = api.listNodeTargets(paired.baseUrl, paired.credential)
                _state.update {
                    it.copy(
                        nodeTargets = resp.targets,
                        nodeTargetsLoading = false,
                        nodeTargetsError = null,
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                _state.update {
                    it.copy(
                        nodeTargetsLoading = false,
                        nodeTargetsError = e.message.ifBlank { "Failed to load node targets" },
                    )
                }
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        nodeTargetsLoading = false,
                        nodeTargetsError = e.message ?: "Failed to load node targets",
                    )
                }
            }
        }
    }

    fun selectActiveProject(projectId: String?) {
        val cleanId = projectId?.trim()?.takeIf { it.isNotEmpty() }
        val targetProject = cleanId?.let { id -> _state.value.projects.firstOrNull { it.id == id } }
        val cur = _state.value
        val sessionId = cur.activeSessionId
        val prevActiveProjectId = cur.activeProjectId
        val prevSession = cur.sessions.firstOrNull { it.id == sessionId }
        _state.update { st ->
            val updatedSessions = if (sessionId.isNotBlank()) {
                st.sessions.map { s ->
                    if (s.id == sessionId) {
                        s.copy(
                            projectId = cleanId,
                            projectSlug = targetProject?.slug,
                            projectName = targetProject?.name,
                            projectHostKind = targetProject?.hostKind,
                            projectFolderCount = targetProject?.folders?.size ?: 0,
                        )
                    } else {
                        s
                    }
                }
            } else {
                st.sessions
            }
            st.copy(
                activeProjectId = cleanId,
                sessions = updatedSessions,
            )
        }
        val paired = _state.value.paired ?: return
        if (sessionId.isBlank() || cur.isReadOnlyCrossChannel) return
        val sessionExistsOnServer = cur.sessions.any { it.id == sessionId }
        if (!sessionExistsOnServer) return
        val rollback = {
            _state.update { st ->
                val restoredSessions = if (prevSession != null) {
                    st.sessions.map { s ->
                        if (s.id == sessionId) {
                            s.copy(
                                projectId = prevSession.projectId,
                                projectSlug = prevSession.projectSlug,
                                projectName = prevSession.projectName,
                                projectHostKind = prevSession.projectHostKind,
                                projectFolderCount = prevSession.projectFolderCount,
                            )
                        } else {
                            s
                        }
                    }
                } else {
                    st.sessions
                }
                st.copy(
                    activeProjectId = if (st.activeSessionId == sessionId) prevActiveProjectId else st.activeProjectId,
                    sessions = restoredSessions,
                )
            }
        }
        scope.launch {
            try {
                val res = api.updateSessionProject(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    sessionId = sessionId,
                    projectId = cleanId,
                )
                _state.update { st ->
                    st.copy(
                        sessions = st.sessions.map { s ->
                            if (s.id == sessionId) {
                                val withProject = if (cleanId == null) {
                                    s.copy(
                                        projectId = null,
                                        projectSlug = null,
                                        projectName = null,
                                        projectHostKind = null,
                                        projectFolderCount = 0,
                                    )
                                } else {
                                    s.copy(
                                        projectId = cleanId,
                                        projectSlug = res.projectSlug?.trim()?.takeIf { it.isNotEmpty() } ?: s.projectSlug,
                                        projectName = res.projectName?.trim()?.takeIf { it.isNotEmpty() } ?: s.projectName,
                                        projectHostKind = res.projectHostKind?.trim()?.takeIf { it.isNotEmpty() } ?: s.projectHostKind,
                                        projectFolderCount = if (res.projectFolderCount > 0) res.projectFolderCount else s.projectFolderCount,
                                    )
                                }
                                if (res.approvalMode != null || res.sandboxMode != null) {
                                    withProject.copy(
                                        approvalMode = res.approvalMode ?: withProject.approvalMode,
                                        approvalSource = res.approvalSource ?: withProject.approvalSource,
                                        approvalModeOverride = if (res.approvalMode != null) res.approvalModeOverride else withProject.approvalModeOverride,
                                        sandboxMode = res.sandboxMode ?: withProject.sandboxMode,
                                        sandboxSource = res.sandboxSource ?: withProject.sandboxSource,
                                        sandboxModeOverride = if (res.sandboxMode != null) res.sandboxModeOverride else withProject.sandboxModeOverride,
                                        sandboxExpiresAt = if (res.sandboxMode != null) res.sandboxExpiresAt else withProject.sandboxExpiresAt,
                                    )
                                } else {
                                    withProject
                                }
                            } else {
                                s
                            }
                        },
                    )
                }
                _state.value.sessions.firstOrNull { it.id == sessionId }?.let { localStore.upsertSessions(listOf(it)) }
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                rollback()
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                showToast(e.message.ifBlank { "Failed to update session project" }, isError = true)
            } catch (e: Exception) {
                rollback()
                showToast(e.message ?: "Failed to update session project", isError = true)
            }
        }
    }

    fun chatOnNode(deviceId: String, workspaceAlias: String? = null) {
        val existingProject = _state.value.projects.firstOrNull { proj ->
            !proj.archived &&
                proj.isNodeHosted &&
                proj.deviceId == deviceId &&
                (workspaceAlias.isNullOrBlank() || proj.folders.any { it.workspaceAlias == workspaceAlias })
        }
        if (existingProject != null) {
            createSessionInProject(existingProject.id)
            return
        }
        val node = _state.value.nodeTargets.firstOrNull { it.deviceId == deviceId }
        val ws = workspaceAlias?.let { alias -> node?.workspaces?.firstOrNull { it.alias == alias } }
            ?: node?.approvedWorkspaces?.firstOrNull()
        val draftFolders = if (ws != null && ws.ownerEnabled) {
            listOf(
                DraftProjectFolder(
                    alias = ws.alias,
                    location = ProjectFolderSummary.LOCATION_NODE,
                    deviceId = deviceId,
                    workspaceAlias = ws.alias,
                    readOnly = ws.readOnly,
                    isPrimary = true,
                    sandboxPosture = ws.sandboxPosture,
                ),
            )
        } else {
            emptyList()
        }
        _state.update {
            it.copy(
                route = AppRoute.CHAT,
                addProjectSheet = AddProjectSheetState(
                    visible = true,
                    name = ws?.displayLabel ?: node?.displayName.orEmpty(),
                    selectedHostOption = ProjectFolderHostOption.NODE,
                    draftFolders = draftFolders,
                ),
            )
        }
    }

    fun openAddNodeWizard(initialRole: AddNodeRoleOption = AddNodeRoleOption.EXECUTOR) {
        _state.update {
            it.copy(
                addNodeWizard = AddNodeWizardState(
                    visible = true,
                    selectedRole = initialRole,
                ),
            )
        }
    }

    fun dismissAddNodeWizard() {
        _state.update { it.copy(addNodeWizard = it.addNodeWizard.copy(visible = false)) }
    }

    fun selectAddNodeRole(role: AddNodeRoleOption) {
        _state.update {
            it.copy(
                addNodeWizard = it.addNodeWizard.copy(
                    selectedRole = role,
                    error = null,
                    issuedCode = null,
                ),
            )
        }
    }

    fun updateAddNodeSuggestedName(name: String) {
        _state.update {
            it.copy(
                addNodeWizard = it.addNodeWizard.copy(
                    suggestedName = name.take(64),
                    error = null,
                ),
            )
        }
    }

    fun issueNodePairCode() {
        val paired = _state.value.paired ?: return
        val wizard = _state.value.addNodeWizard
        scope.launch {
            _state.update {
                it.copy(addNodeWizard = it.addNodeWizard.copy(loading = true, error = null))
            }
            try {
                val resp = api.issuePairCode(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    request = IssuePairCodeRequest(
                        requestedRole = wizard.selectedRole.requestedRole,
                        includeMesh = wizard.selectedRole.includeMesh,
                        suggestedName = wizard.suggestedName.trim().takeIf { it.isNotEmpty() },
                    ),
                )
                _state.update {
                    it.copy(
                        addNodeWizard = it.addNodeWizard.copy(
                            loading = false,
                            error = null,
                            issuedCode = resp,
                        ),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                _state.update {
                    it.copy(
                        addNodeWizard = it.addNodeWizard.copy(
                            loading = false,
                            error = e.message.ifBlank { "Failed to generate pairing code" },
                        ),
                    )
                }
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        addNodeWizard = it.addNodeWizard.copy(
                            loading = false,
                            error = e.message ?: "Failed to generate pairing code",
                        ),
                    )
                }
            }
        }
    }

    fun approveNodeWorkspace(deviceId: String, workspaceAlias: String) {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(busyNodeTargetId = deviceId) }
            try {
                val resp = api.approveNodeWorkspace(paired.baseUrl, paired.credential, deviceId, workspaceAlias)
                if (resp.approvalTokenId.isNotBlank()) {
                    runCatching {
                        val approvals = api.listApprovals(paired.baseUrl, paired.credential).approvals
                        localStore.replaceOpenApprovals(approvals)
                        _state.update { it.copy(approvals = localStore.listApprovals()) }
                    }
                    inspectApproval(resp.approvalTokenId)
                } else {
                    showToast("Folder approval requested")
                    refreshNodeTargets()
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to request folder approval", isError = true)
            } finally {
                _state.update { it.copy(busyNodeTargetId = null) }
            }
        }
    }

    fun disableNodeWorkspace(deviceId: String, workspaceAlias: String) {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(busyNodeTargetId = deviceId) }
            try {
                api.disableNodeWorkspace(paired.baseUrl, paired.credential, deviceId, workspaceAlias)
                _state.update { st ->
                    st.copy(
                        nodeTargets = st.nodeTargets.map { node ->
                            if (node.deviceId != deviceId) {
                                node
                            } else {
                                node.copy(
                                    workspaces = node.workspaces.map { ws ->
                                        if (ws.alias == workspaceAlias) ws.copy(ownerEnabled = false) else ws
                                    },
                                )
                            }
                        },
                    )
                }
                showToast("Folder disabled")
                refreshNodeTargets()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to disable folder", isError = true)
            } finally {
                _state.update { it.copy(busyNodeTargetId = null) }
            }
        }
    }

    fun panicHaltNode(deviceId: String) {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(busyNodeTargetId = deviceId) }
            try {
                api.panicNode(paired.baseUrl, paired.credential, deviceId)
                _state.update { st ->
                    st.copy(
                        nodeTargets = st.nodeTargets.map { node ->
                            if (node.deviceId == deviceId) node.copy(panicHalted = true) else node
                        },
                    )
                }
                showToast("Panic Halt sent to node")
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Panic Halt failed", isError = true)
            } finally {
                _state.update { it.copy(busyNodeTargetId = null) }
            }
        }
    }

    fun resumeNodeTarget(deviceId: String) {
        val nodeName = _state.value.nodeTargets.firstOrNull { it.deviceId == deviceId }?.displayName ?: deviceId
        scope.launch {
            _state.update { it.copy(busyNodeTargetId = deviceId) }
            try {
                approvalCoordinator.resumeNodeWithBiometric(
                    deviceId = deviceId,
                    deviceDisplayName = nodeName,
                )
                _state.update { st ->
                    st.copy(
                        nodeTargets = st.nodeTargets.map { node ->
                            if (node.deviceId == deviceId) node.copy(panicHalted = false) else node
                        },
                    )
                }
                showToast("Resumed $nodeName")
                refreshNodeTargets()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Resume failed", isError = true)
            } finally {
                _state.update { it.copy(busyNodeTargetId = null) }
            }
        }
    }

    fun openProjectsSettings(returnTo: AppRoute? = AppRoute.SETTINGS) {
        navigate(AppRoute.PROJECTS, returnTo = returnTo)
        refreshProjects(includeArchived = _state.value.projectsManagement.showArchived)
        refreshNodeTargets()
    }

    fun setDrawerGroupingMode(mode: SessionDrawerGroupingMode) {
        _state.update { it.copy(drawerGroupingModeOverride = mode) }
    }

    fun toggleShowArchivedProjects(showArchived: Boolean) {
        _state.update {
            it.copy(projectsManagement = it.projectsManagement.copy(showArchived = showArchived))
        }
        refreshProjects(includeArchived = showArchived)
    }

    private suspend fun persistProjectsSnapshot(
        projects: List<ProjectSummary> = _state.value.projects,
        generalSessionCount: Int = _state.value.generalSessionCount,
    ) {
        try {
            localStore.saveProjectsSnapshot(
                ListProjectsResponse(
                    projects = projects,
                    generalSessionCount = generalSessionCount,
                ),
                nowMs(),
            )
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
        }
    }

    fun refreshProjects(includeArchived: Boolean = _state.value.projectsManagement.showArchived) {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update {
                it.copy(projectsManagement = it.projectsManagement.copy(loading = true, error = null))
            }
            try {
                val resp = api.listProjects(paired.baseUrl, paired.credential, includeArchived = includeArchived)
                val sortedProjects = sortProjectsForDisplay(resp.projects)
                persistProjectsSnapshot(sortedProjects, resp.generalSessionCount)
                _state.update {
                    it.copy(
                        projects = sortedProjects,
                        generalSessionCount = resp.generalSessionCount,
                        projectsManagement = it.projectsManagement.copy(loading = false, error = null),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                _state.update {
                    it.copy(
                        projectsManagement = it.projectsManagement.copy(
                            loading = false,
                            error = e.message.ifBlank { "Failed to load projects" },
                        ),
                    )
                }
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        projectsManagement = it.projectsManagement.copy(
                            loading = false,
                            error = e.message ?: "Failed to load projects",
                        ),
                    )
                }
            }
        }
    }

    fun createSessionInProject(projectId: String?) {
        val cleanProjectId = projectId?.trim()?.takeIf { it.isNotEmpty() }
        val project = cleanProjectId?.let { pid -> _state.value.projects.firstOrNull { it.id == pid } }
        val targetPersona = project?.defaultPersonaId?.takeIf { it.isNotBlank() }
            ?: _state.value.activePersona.ifBlank { "main" }
        val paired = _state.value.paired
        if (paired == null) {
            val localId = NativeSessionId.generate(targetPersona)
            clearPendingStreamingDelta()
            _state.update {
                it.copy(
                    route = AppRoute.CHAT,
                    activePersona = targetPersona,
                    activeSessionId = localId,
                    activeSessionOrigin = "app",
                    activeSessionTainted = false,
                    activeProjectId = cleanProjectId,
                    deliveryMode = it.defaultDeliveryMode.ifBlank { "queue" },
                    deliveryModeOverride = null,
                    events = emptyList(),
                    outbox = emptyList(),
                    streamingBuffer = "",
                    streamRefreshError = null,
                    activeToolSteps = emptyList(),
                )
            }
            return
        }
        scope.launch {
            try {
                val created = api.createSession(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    request = CreateSessionRequest(
                        projectId = cleanProjectId,
                        agentId = targetPersona,
                    ),
                ).session
                localStore.upsertSessions(listOf(created))
                clearPendingStreamingDelta()
                _state.update { st ->
                    val nextSessions = listOf(created) + st.sessions.filterNot { it.id == created.id }
                    st.copy(
                        route = AppRoute.CHAT,
                        activePersona = created.agentId.ifBlank { targetPersona },
                        activeSessionId = created.id,
                        activeSessionOrigin = created.origin.ifBlank { "app" },
                        activeSessionTainted = created.tainted,
                        activeProjectId = created.projectId?.takeIf { it.isNotBlank() } ?: cleanProjectId,
                        deliveryMode = created.deliveryMode.ifBlank { st.defaultDeliveryMode.ifBlank { "queue" } },
                        deliveryModeOverride = created.deliveryModeOverride?.trim()?.lowercase()?.takeIf { it.isNotBlank() },
                        sessions = nextSessions,
                        events = emptyList(),
                        outbox = emptyList(),
                        streamingBuffer = "",
                        streamRefreshError = null,
                        loadingSessionId = null,
                        activeToolSteps = emptyList(),
                        toastMessage = if (project != null) "New chat in ${project.name}" else "New chat in General",
                        toastIsError = false,
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                showToast(e.message.ifBlank { "Failed to start chat" }, isError = true)
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to start chat", isError = true)
            }
        }
    }

    fun moveSessionToProject(sessionId: String, projectId: String?) {
        val paired = _state.value.paired ?: return
        if (sessionId.isBlank()) return
        val cleanProjectId = projectId?.trim()?.takeIf { it.isNotEmpty() }
        val targetProject = cleanProjectId?.let { pid -> _state.value.projects.firstOrNull { it.id == pid } }
        scope.launch {
            try {
                val res = api.updateSessionProject(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    sessionId = sessionId,
                    projectId = cleanProjectId,
                )
                val resolvedSlug = if (cleanProjectId == null) {
                    null
                } else {
                    res.projectSlug?.trim()?.takeIf { it.isNotEmpty() } ?: targetProject?.slug
                }
                val resolvedName = if (cleanProjectId == null) {
                    null
                } else {
                    res.projectName?.trim()?.takeIf { it.isNotEmpty() } ?: targetProject?.name
                }
                val resolvedHostKind = if (cleanProjectId == null) {
                    null
                } else {
                    res.projectHostKind?.trim()?.takeIf { it.isNotEmpty() } ?: targetProject?.hostKind
                }
                val resolvedFolderCount = when {
                    cleanProjectId == null -> 0
                    res.projectFolderCount > 0 -> res.projectFolderCount
                    targetProject != null -> targetProject.folders.size
                    else -> 0
                }
                _state.update { st ->
                    val updatedList = st.sessions.map { s ->
                        if (s.id != sessionId) {
                            s
                        } else {
                            val withProject = s.copy(
                                projectId = cleanProjectId,
                                projectSlug = resolvedSlug,
                                projectName = resolvedName,
                                projectHostKind = resolvedHostKind,
                                projectFolderCount = resolvedFolderCount,
                            )
                            if (res.approvalMode != null || res.sandboxMode != null) {
                                withProject.copy(
                                    approvalMode = res.approvalMode ?: withProject.approvalMode,
                                    approvalSource = res.approvalSource ?: withProject.approvalSource,
                                    approvalModeOverride = if (res.approvalMode != null) res.approvalModeOverride else withProject.approvalModeOverride,
                                    sandboxMode = res.sandboxMode ?: withProject.sandboxMode,
                                    sandboxSource = res.sandboxSource ?: withProject.sandboxSource,
                                    sandboxModeOverride = if (res.sandboxMode != null) res.sandboxModeOverride else withProject.sandboxModeOverride,
                                    sandboxExpiresAt = if (res.sandboxMode != null) res.sandboxExpiresAt else withProject.sandboxExpiresAt,
                                )
                            } else {
                                withProject
                            }
                        }
                    }
                    st.copy(
                        sessions = updatedList,
                        activeProjectId = if (st.activeSessionId == sessionId) cleanProjectId else st.activeProjectId,
                        toastMessage = if (cleanProjectId != null) {
                            "Moved to ${resolvedName ?: resolvedSlug ?: "Project"}"
                        } else {
                            "Moved to General"
                        },
                        toastIsError = false,
                    )
                }
                _state.value.sessions.firstOrNull { it.id == sessionId }?.let { localStore.upsertSessions(listOf(it)) }
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                showToast(e.message.ifBlank { "Failed to move session" }, isError = true)
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to move session", isError = true)
            }
        }
    }

    fun openAddProjectSheet(editing: ProjectSummary? = null) {
        _state.update {
            it.copy(
                addProjectSheet = if (editing == null) {
                    AddProjectSheetState(visible = true)
                } else {
                    AddProjectSheetState(
                        visible = true,
                        editingProjectId = editing.id,
                        name = editing.name,
                        instructions = editing.instructions,
                        defaultPersonaId = editing.defaultPersonaId.orEmpty(),
                        defaultModelRoute = editing.defaultModelRoute.orEmpty(),
                        defaultApprovalMode = editing.defaultApprovalMode.orEmpty(),
                        defaultSandboxMode = editing.defaultSandboxMode.orEmpty(),
                        color = editing.color,
                        icon = editing.icon,
                        pinned = editing.pinned,
                    )
                },
            )
        }
    }

    fun dismissAddProjectSheet() {
        _state.update { it.copy(addProjectSheet = it.addProjectSheet.copy(visible = false)) }
    }

    fun updateAddProjectSheet(transform: (AddProjectSheetState) -> AddProjectSheetState) {
        _state.update { st -> st.copy(addProjectSheet = transform(st.addProjectSheet)) }
    }

    fun validateDraftStationPath() {
        val paired = _state.value.paired ?: return
        val sheet = _state.value.addProjectSheet
        val path = sheet.stationPathInput.trim()
        if (path.isEmpty()) return
        scope.launch {
            _state.update {
                it.copy(addProjectSheet = it.addProjectSheet.copy(validatingPath = true, error = null))
            }
            try {
                val res = api.validateProjectPath(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    request = ValidatePathRequest(
                        rootPath = path,
                        projectId = sheet.editingProjectId,
                    ),
                )
                _state.update { st ->
                    val cur = st.addProjectSheet
                    val nextName = if (cur.name.isBlank() && !res.suggestedName.isNullOrBlank()) {
                        res.suggestedName
                    } else {
                        cur.name
                    }
                    val nextAlias = if (cur.stationAliasInput.isBlank() && !res.suggestedAlias.isNullOrBlank()) {
                        res.suggestedAlias
                    } else {
                        cur.stationAliasInput
                    }
                    st.copy(
                        addProjectSheet = cur.copy(
                            name = nextName,
                            stationAliasInput = nextAlias,
                            validatingPath = false,
                            pathValidation = res,
                            error = if (!res.valid) (res.reason ?: res.errorCode ?: "Invalid path") else null,
                        ),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                _state.update {
                    it.copy(
                        addProjectSheet = it.addProjectSheet.copy(
                            validatingPath = false,
                            error = e.message.ifBlank { "Path validation failed" },
                        ),
                    )
                }
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        addProjectSheet = it.addProjectSheet.copy(
                            validatingPath = false,
                            error = e.message ?: "Path validation failed",
                        ),
                    )
                }
            }
        }
    }

    fun stageValidatedStationFolder() {
        _state.update { st ->
            val cur = st.addProjectSheet
            val validation = cur.pathValidation
            if (validation == null || !validation.valid) return@update st
            if (cur.lockedHostLocation != null && cur.lockedHostLocation != ProjectFolderSummary.LOCATION_STATION) {
                return@update st.copy(
                    addProjectSheet = cur.copy(error = "All folders in one project must live on the same host."),
                )
            }
            if (cur.draftFolders.size >= ProjectSummary.MAX_FOLDERS_PER_PROJECT) {
                return@update st.copy(
                    addProjectSheet = cur.copy(error = "Maximum ${ProjectSummary.MAX_FOLDERS_PER_PROJECT} folders per project."),
                )
            }
            val canonical = validation.canonicalPath?.takeIf { it.isNotBlank() } ?: cur.stationPathInput.trim()
            if (cur.draftFolders.any { it.rootPath == canonical }) {
                return@update st.copy(
                    addProjectSheet = cur.copy(error = "Folder already staged."),
                )
            }
            val alias = cur.stationAliasInput.trim()
                .ifBlank { validation.suggestedAlias.orEmpty() }
                .ifBlank { canonical.trimEnd('/', '\\').substringAfterLast('/').substringAfterLast('\\').ifBlank { "root" } }
            val folder = DraftProjectFolder(
                alias = alias,
                location = ProjectFolderSummary.LOCATION_STATION,
                rootPath = canonical,
                readOnly = cur.stationReadOnly,
                isPrimary = cur.draftFolders.isEmpty(),
                sandboxPosture = validation.sandboxPosture,
                isGitRepo = validation.isGitRepo,
                requestDigest = validation.requestDigest,
                rootDigestSha256 = validation.rootDigestSha256,
                unlockChallenge = validation.unlockChallenge,
            )
            st.copy(
                addProjectSheet = cur.copy(
                    draftFolders = cur.draftFolders + folder,
                    stationPathInput = "",
                    stationAliasInput = "",
                    stationReadOnly = false,
                    pathValidation = null,
                    error = null,
                ),
            )
        }
    }

    fun stageRemoteNodeFolder(deviceId: String, workspaceAlias: String, readOnly: Boolean, sandboxPosture: String) {
        _state.update { st ->
            val cur = st.addProjectSheet
            if (cur.lockedHostLocation != null && cur.lockedHostLocation != ProjectFolderSummary.LOCATION_NODE) {
                return@update st.copy(
                    addProjectSheet = cur.copy(error = "All folders in one project must live on the same host."),
                )
            }
            if (cur.lockedDeviceId != null && cur.lockedDeviceId != deviceId) {
                return@update st.copy(
                    addProjectSheet = cur.copy(error = "All folders in one project must belong to the same Remote Node."),
                )
            }
            if (cur.draftFolders.size >= ProjectSummary.MAX_FOLDERS_PER_PROJECT) {
                return@update st.copy(
                    addProjectSheet = cur.copy(error = "Maximum ${ProjectSummary.MAX_FOLDERS_PER_PROJECT} folders per project."),
                )
            }
            if (cur.draftFolders.any { it.deviceId == deviceId && it.workspaceAlias == workspaceAlias }) {
                return@update st
            }
            val folder = DraftProjectFolder(
                alias = workspaceAlias,
                location = ProjectFolderSummary.LOCATION_NODE,
                deviceId = deviceId,
                workspaceAlias = workspaceAlias,
                readOnly = readOnly,
                isPrimary = cur.draftFolders.isEmpty(),
                sandboxPosture = sandboxPosture,
            )
            st.copy(
                addProjectSheet = cur.copy(
                    draftFolders = cur.draftFolders + folder,
                    error = null,
                ),
            )
        }
    }

    fun removeDraftFolder(index: Int) {
        _state.update { st ->
            val cur = st.addProjectSheet
            if (index !in cur.draftFolders.indices) return@update st
            val remaining = cur.draftFolders.filterIndexed { i, _ -> i != index }
            val normalized = if (remaining.isNotEmpty() && remaining.none { it.isPrimary }) {
                remaining.mapIndexed { i, f -> if (i == 0) f.copy(isPrimary = true) else f }
            } else {
                remaining
            }
            st.copy(addProjectSheet = cur.copy(draftFolders = normalized, error = null))
        }
    }

    fun toggleDraftFolderReadOnly(index: Int) {
        _state.update { st ->
            val cur = st.addProjectSheet
            if (index !in cur.draftFolders.indices) return@update st
            val next = cur.draftFolders.mapIndexed { i, f ->
                if (i == index) f.copy(readOnly = !f.readOnly) else f
            }
            st.copy(addProjectSheet = cur.copy(draftFolders = next))
        }
    }

    fun setDraftFolderPrimary(index: Int) {
        _state.update { st ->
            val cur = st.addProjectSheet
            if (index !in cur.draftFolders.indices) return@update st
            val next = cur.draftFolders.mapIndexed { i, f -> f.copy(isPrimary = i == index) }
            st.copy(addProjectSheet = cur.copy(draftFolders = next))
        }
    }

    fun submitAddProjectSheet() {
        val paired = _state.value.paired ?: return
        val sheet = _state.value.addProjectSheet
        val cleanName = sheet.name.trim()
        if (cleanName.isEmpty()) {
            _state.update { it.copy(addProjectSheet = it.addProjectSheet.copy(error = "Project name is required.")) }
            return
        }
        scope.launch {
            _state.update { it.copy(addProjectSheet = it.addProjectSheet.copy(submitting = true, error = null)) }
            try {
                val editingId = sheet.editingProjectId
                if (!editingId.isNullOrBlank()) {
                    val updated = api.updateProject(
                        baseUrl = paired.baseUrl,
                        credential = paired.credential,
                        projectId = editingId,
                        request = UpdateProjectRequest(
                            name = cleanName,
                            instructions = sheet.instructions.trim(),
                            defaultPersonaId = sheet.defaultPersonaId.trim(),
                            defaultModelRoute = sheet.defaultModelRoute.trim(),
                            defaultApprovalMode = sheet.defaultApprovalMode.trim(),
                            defaultSandboxMode = sheet.defaultSandboxMode.trim(),
                            color = sheet.color.trim(),
                            icon = sheet.icon.trim(),
                            pinned = sheet.pinned,
                        ),
                    ).project
                    _state.update { st ->
                        st.copy(
                            projects = sortProjectsForDisplay(st.projects.filterNot { it.id == updated.id } + updated),
                            addProjectSheet = AddProjectSheetState(visible = false),
                            toastMessage = "Updated ${updated.name}",
                            toastIsError = false,
                        )
                    }
                    persistProjectsSnapshot()
                    return@launch
                }

                val folderInputs = sheet.draftFolders.map { df ->
                    ProjectFolderInput(
                        alias = df.alias.trim().takeIf { it.isNotEmpty() },
                        location = df.location,
                        rootPath = df.rootPath,
                        deviceId = df.deviceId,
                        workspaceAlias = df.workspaceAlias,
                        readOnly = df.readOnly,
                        isPrimary = df.isPrimary,
                    )
                }.takeIf { it.isNotEmpty() }

                val stationFolders = sheet.draftFolders.filter { it.isStation }
                val singleStation = stationFolders.singleOrNull()
                var requestDigest: String? = null
                var previewDigest: String? = null
                var unlockProof: dev.aura.mobile.protocol.UnlockProof? = null
                if (stationFolders.isNotEmpty()) {
                    val grant = api.requestStationGrantChallenge(
                        baseUrl = paired.baseUrl,
                        credential = paired.credential,
                        request = StationGrantChallengeRequest(
                            action = "create_project",
                            folders = stationFolders.map { df ->
                                StationGrantFolderSpec(
                                    rootPath = df.rootPath.orEmpty(),
                                    readOnly = df.readOnly,
                                )
                            },
                        ),
                    )
                    val promptSubtitle = if (singleStation != null) {
                        singleStation.rootPath ?: cleanName
                    } else {
                        val paths = stationFolders.mapNotNull { it.rootPath?.takeIf { p -> p.isNotBlank() } }
                        "${stationFolders.size} Station folders: ${paths.joinToString(", ")}"
                    }
                    requestDigest = grant.requestDigest
                    previewDigest = grant.previewDigest
                    unlockProof = approvalCoordinator.signStationFolderUnlock(
                        existingChallenge = grant.unlockChallenge,
                        requestDigest = grant.requestDigest,
                        previewDigest = grant.previewDigest,
                        promptTitle = if (singleStation != null) {
                            "Authorize Station Folder"
                        } else {
                            "Authorize ${stationFolders.size} Station Folders"
                        },
                        promptSubtitle = promptSubtitle,
                    )
                }

                val created = api.createProject(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    request = CreateProjectRequest(
                        name = cleanName,
                        instructions = sheet.instructions.trim().takeIf { it.isNotEmpty() },
                        defaultPersonaId = sheet.defaultPersonaId.trim().takeIf { it.isNotEmpty() },
                        defaultModelRoute = sheet.defaultModelRoute.trim().takeIf { it.isNotEmpty() },
                        defaultApprovalMode = sheet.defaultApprovalMode.trim().takeIf { it.isNotEmpty() },
                        defaultSandboxMode = sheet.defaultSandboxMode.trim().takeIf { it.isNotEmpty() },
                        color = sheet.color.trim().takeIf { it.isNotEmpty() },
                        icon = sheet.icon.trim().takeIf { it.isNotEmpty() },
                        pinned = sheet.pinned,
                        folders = folderInputs,
                        requestDigest = requestDigest,
                        previewDigest = previewDigest,
                        unlockProof = unlockProof,
                    ),
                ).project
                _state.update { st ->
                    st.copy(
                        projects = sortProjectsForDisplay(st.projects.filterNot { it.id == created.id } + created),
                        addProjectSheet = AddProjectSheetState(visible = false),
                        toastMessage = "Created ${created.name}",
                        toastIsError = false,
                    )
                }
                persistProjectsSnapshot()
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                _state.update {
                    it.copy(
                        addProjectSheet = it.addProjectSheet.copy(
                            submitting = false,
                            error = e.message.ifBlank { "Failed to save project" },
                        ),
                    )
                }
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        addProjectSheet = it.addProjectSheet.copy(
                            submitting = false,
                            error = e.message ?: "Failed to save project",
                        ),
                    )
                }
            }
        }
    }

    fun togglePinProject(project: ProjectSummary) {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyProjectId = project.id)) }
            try {
                val updated = api.updateProject(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    projectId = project.id,
                    request = UpdateProjectRequest(pinned = !project.pinned),
                ).project
                _state.update { st ->
                    st.copy(
                        projects = sortProjectsForDisplay(st.projects.filterNot { it.id == updated.id } + updated),
                    )
                }
                persistProjectsSnapshot()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to update project", isError = true)
            } finally {
                _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyProjectId = null)) }
            }
        }
    }

    fun setProjectArchived(projectId: String, archived: Boolean) {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyProjectId = projectId)) }
            try {
                val updated = api.archiveProject(paired.baseUrl, paired.credential, projectId, archived).project
                _state.update { st ->
                    val nextList = if (archived && !st.projectsManagement.showArchived) {
                        st.projects.filterNot { it.id == updated.id }
                    } else {
                        sortProjectsForDisplay(st.projects.filterNot { it.id == updated.id } + updated)
                    }
                    st.copy(
                        projects = nextList,
                        toastMessage = if (archived) "Archived ${updated.name}" else "Restored ${updated.name}",
                        toastIsError = false,
                    )
                }
                persistProjectsSnapshot()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to update archive status", isError = true)
            } finally {
                _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyProjectId = null)) }
            }
        }
    }

    fun deleteProject(projectId: String) {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyProjectId = projectId)) }
            try {
                val resp = api.deleteProject(paired.baseUrl, paired.credential, projectId)
                _state.update { st ->
                    val nextSessions = st.sessions.map { s ->
                        if (s.projectId == projectId) {
                            s.copy(
                                projectId = null,
                                projectSlug = null,
                                projectName = null,
                                projectHostKind = null,
                                projectFolderCount = 0,
                            )
                        } else {
                            s
                        }
                    }
                    val suffix = if (resp.detachedSessions > 0) {
                        " · ${resp.detachedSessions} chat${if (resp.detachedSessions == 1) "" else "s"} moved to General"
                    } else {
                        ""
                    }
                    st.copy(
                        projects = st.projects.filterNot { it.id == projectId },
                        sessions = nextSessions,
                        activeProjectId = if (st.activeProjectId == projectId) null else st.activeProjectId,
                        toastMessage = "Project deleted$suffix",
                        toastIsError = false,
                    )
                }
                persistProjectsSnapshot()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to delete project", isError = true)
            } finally {
                _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyProjectId = null)) }
            }
        }
    }

    fun openAddFolderForProject(projectId: String?) {
        _state.update {
            it.copy(
                projectsManagement = it.projectsManagement.copy(
                    addingFolderForProjectId = projectId,
                    folderPathInput = "",
                    folderAliasInput = "",
                    folderReadOnly = false,
                    validatingFolderPath = false,
                    folderPathValidation = null,
                    error = null,
                ),
            )
        }
    }

    fun updateProjectsManagement(transform: (ProjectsManagementState) -> ProjectsManagementState) {
        _state.update { it.copy(projectsManagement = transform(it.projectsManagement)) }
    }

    fun validateProjectFolderPath(projectId: String) {
        val paired = _state.value.paired ?: return
        val path = _state.value.projectsManagement.folderPathInput.trim()
        if (path.isEmpty()) return
        scope.launch {
            _state.update {
                it.copy(projectsManagement = it.projectsManagement.copy(validatingFolderPath = true, error = null))
            }
            try {
                val res = api.validateProjectPath(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    request = ValidatePathRequest(rootPath = path, projectId = projectId),
                )
                _state.update { st ->
                    val pm = st.projectsManagement
                    st.copy(
                        projectsManagement = pm.copy(
                            validatingFolderPath = false,
                            folderPathValidation = res,
                            folderAliasInput = pm.folderAliasInput.ifBlank { res.suggestedAlias.orEmpty() },
                            error = if (!res.valid) (res.reason ?: res.errorCode ?: "Invalid path") else null,
                        ),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        projectsManagement = it.projectsManagement.copy(
                            validatingFolderPath = false,
                            error = e.message ?: "Path validation failed",
                        ),
                    )
                }
            }
        }
    }

    fun addStationFolderToProject(projectId: String) {
        val paired = _state.value.paired ?: return
        val pm = _state.value.projectsManagement
        val validation = pm.folderPathValidation ?: return
        if (!validation.valid) return
        val canonical = validation.canonicalPath?.takeIf { it.isNotBlank() } ?: pm.folderPathInput.trim()
        val alias = pm.folderAliasInput.trim().ifBlank { validation.suggestedAlias.orEmpty() }.takeIf { it.isNotEmpty() }
        scope.launch {
            _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyProjectId = projectId, error = null)) }
            try {
                val grant = api.requestStationGrantChallenge(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    request = StationGrantChallengeRequest(
                        action = "add_folder",
                        projectId = projectId,
                        folders = listOf(
                            StationGrantFolderSpec(
                                rootPath = canonical,
                                readOnly = pm.folderReadOnly,
                            ),
                        ),
                    ),
                )
                val proof = approvalCoordinator.signStationFolderUnlock(
                    existingChallenge = grant.unlockChallenge,
                    requestDigest = grant.requestDigest,
                    previewDigest = grant.previewDigest,
                    promptTitle = "Authorize Station Folder",
                    promptSubtitle = canonical,
                )
                val updated = api.addProjectFolder(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    projectId = projectId,
                    request = AddProjectFolderRequest(
                        alias = alias,
                        location = ProjectFolderSummary.LOCATION_STATION,
                        rootPath = canonical,
                        readOnly = pm.folderReadOnly,
                        requestDigest = grant.requestDigest,
                        previewDigest = grant.previewDigest,
                        unlockProof = proof,
                    ),
                ).project
                _state.update { st ->
                    st.copy(
                        projects = sortProjectsForDisplay(st.projects.filterNot { it.id == updated.id } + updated),
                        projectsManagement = st.projectsManagement.copy(
                            busyProjectId = null,
                            addingFolderForProjectId = null,
                            folderPathInput = "",
                            folderAliasInput = "",
                            folderReadOnly = false,
                            folderPathValidation = null,
                        ),
                        toastMessage = "Folder attached",
                        toastIsError = false,
                    )
                }
                persistProjectsSnapshot()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        projectsManagement = it.projectsManagement.copy(
                            busyProjectId = null,
                            error = e.message ?: "Failed to attach folder",
                        ),
                    )
                }
            }
        }
    }

    fun addNodeFolderToProject(projectId: String, deviceId: String, workspaceAlias: String, readOnly: Boolean) {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyProjectId = projectId, error = null)) }
            try {
                val updated = api.addProjectFolder(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    projectId = projectId,
                    request = AddProjectFolderRequest(
                        alias = workspaceAlias,
                        location = ProjectFolderSummary.LOCATION_NODE,
                        deviceId = deviceId,
                        workspaceAlias = workspaceAlias,
                        readOnly = readOnly,
                    ),
                ).project
                _state.update { st ->
                    st.copy(
                        projects = sortProjectsForDisplay(st.projects.filterNot { it.id == updated.id } + updated),
                        projectsManagement = st.projectsManagement.copy(
                            busyProjectId = null,
                            addingFolderForProjectId = null,
                        ),
                        toastMessage = "Remote folder attached",
                        toastIsError = false,
                    )
                }
                persistProjectsSnapshot()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to attach remote folder", isError = true)
                _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyProjectId = null)) }
            }
        }
    }

    fun setProjectFolderPrimary(projectId: String, folderId: String) {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyFolderId = folderId)) }
            try {
                val updated = api.updateProjectFolder(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    projectId = projectId,
                    folderId = folderId,
                    request = UpdateProjectFolderRequest(isPrimary = true),
                ).project
                _state.update { st ->
                    st.copy(projects = sortProjectsForDisplay(st.projects.filterNot { it.id == updated.id } + updated))
                }
                persistProjectsSnapshot()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to set primary folder", isError = true)
            } finally {
                _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyFolderId = null)) }
            }
        }
    }

    fun toggleProjectFolderReadOnly(projectId: String, folder: ProjectFolderSummary) {
        val paired = _state.value.paired ?: return
        val nextReadOnly = !folder.readOnly
        val wideningStation = folder.isStation && folder.readOnly && !nextReadOnly
        scope.launch {
            _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyFolderId = folder.id)) }
            try {
                var requestDigest: String? = null
                var previewDigest: String? = null
                var unlockProof: dev.aura.mobile.protocol.UnlockProof? = null
                if (wideningStation) {
                    val path = folder.rootPath.orEmpty()
                    val grant = api.requestStationGrantChallenge(
                        baseUrl = paired.baseUrl,
                        credential = paired.credential,
                        request = StationGrantChallengeRequest(
                            action = "update_folder",
                            projectId = projectId,
                            folderId = folder.id,
                            folders = listOf(
                                StationGrantFolderSpec(
                                    rootPath = path,
                                    readOnly = false,
                                ),
                            ),
                        ),
                    )
                    requestDigest = grant.requestDigest
                    previewDigest = grant.previewDigest
                    unlockProof = approvalCoordinator.signStationFolderUnlock(
                        existingChallenge = grant.unlockChallenge,
                        requestDigest = grant.requestDigest,
                        previewDigest = grant.previewDigest,
                        promptTitle = "Enable Write Access",
                        promptSubtitle = path.ifBlank { folder.alias },
                    )
                }
                val updated = api.updateProjectFolder(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    projectId = projectId,
                    folderId = folder.id,
                    request = UpdateProjectFolderRequest(
                        readOnly = nextReadOnly,
                        requestDigest = requestDigest,
                        previewDigest = previewDigest,
                        unlockProof = unlockProof,
                    ),
                ).project
                _state.update { st ->
                    st.copy(
                        projects = sortProjectsForDisplay(st.projects.filterNot { it.id == updated.id } + updated),
                        toastMessage = if (nextReadOnly) "${folder.alias} set to Read-Only" else "${folder.alias} set to Read-Write",
                        toastIsError = false,
                    )
                }
                persistProjectsSnapshot()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to update folder access", isError = true)
            } finally {
                _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyFolderId = null)) }
            }
        }
    }

    fun updateStationFolderRootPath(projectId: String, folder: ProjectFolderSummary, newRootPath: String) {
        val paired = _state.value.paired ?: return
        val cleanPath = newRootPath.trim()
        if (cleanPath.isEmpty()) return
        scope.launch {
            _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyFolderId = folder.id)) }
            try {
                val grant = api.requestStationGrantChallenge(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    request = StationGrantChallengeRequest(
                        action = "update_folder",
                        projectId = projectId,
                        folderId = folder.id,
                        folders = listOf(
                            StationGrantFolderSpec(
                                rootPath = cleanPath,
                                readOnly = folder.readOnly,
                            ),
                        ),
                    ),
                )
                val proof = approvalCoordinator.signStationFolderUnlock(
                    existingChallenge = grant.unlockChallenge,
                    requestDigest = grant.requestDigest,
                    previewDigest = grant.previewDigest,
                    promptTitle = "Update Station Folder Path",
                    promptSubtitle = cleanPath,
                )
                val updated = api.updateProjectFolder(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    projectId = projectId,
                    folderId = folder.id,
                    request = UpdateProjectFolderRequest(
                        rootPath = cleanPath,
                        requestDigest = grant.requestDigest,
                        previewDigest = grant.previewDigest,
                        unlockProof = proof,
                    ),
                ).project
                _state.update { st ->
                    st.copy(
                        projects = sortProjectsForDisplay(st.projects.filterNot { it.id == updated.id } + updated),
                        toastMessage = "Updated folder path",
                        toastIsError = false,
                    )
                }
                persistProjectsSnapshot()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to update folder path", isError = true)
            } finally {
                _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyFolderId = null)) }
            }
        }
    }

    fun renameProjectFolder(projectId: String, folderId: String, newAlias: String) {
        val paired = _state.value.paired ?: return
        val cleanAlias = newAlias.trim()
        if (cleanAlias.isEmpty()) return
        scope.launch {
            _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyFolderId = folderId)) }
            try {
                val updated = api.updateProjectFolder(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    projectId = projectId,
                    folderId = folderId,
                    request = UpdateProjectFolderRequest(alias = cleanAlias),
                ).project
                _state.update { st ->
                    st.copy(
                        projects = sortProjectsForDisplay(st.projects.filterNot { it.id == updated.id } + updated),
                        toastMessage = "Renamed folder to $cleanAlias",
                        toastIsError = false,
                    )
                }
                persistProjectsSnapshot()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to rename folder", isError = true)
            } finally {
                _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyFolderId = null)) }
            }
        }
    }

    fun removeProjectFolder(projectId: String, folderId: String) {
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyFolderId = folderId)) }
            try {
                val updated = api.deleteProjectFolder(paired.baseUrl, paired.credential, projectId, folderId).project
                _state.update { st ->
                    st.copy(
                        projects = sortProjectsForDisplay(st.projects.filterNot { it.id == updated.id } + updated),
                        toastMessage = "Folder removed",
                        toastIsError = false,
                    )
                }
                persistProjectsSnapshot()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to remove folder", isError = true)
            } finally {
                _state.update { it.copy(projectsManagement = it.projectsManagement.copy(busyFolderId = null)) }
            }
        }
    }

    fun checkForAppUpdate() {
        if (!appUpdateManager.isSupported) return
        appUpdateJob?.cancel()
        appUpdateJob = scope.launch {
            _state.update { st ->
                st.copy(
                    appUpdate = st.appUpdate.copy(
                        supported = true,
                        currentVersionName = appUpdateManager.currentVersionName,
                        currentVersionCode = appUpdateManager.currentVersionCode,
                        phase = AppUpdatePhase.CHECKING,
                        downloadProgress = null,
                        verifiedLocalPath = null,
                        errorCode = null,
                        errorMessage = null,
                    ),
                )
            }
            try {
                when (val result = appUpdateManager.checkForUpdate()) {
                    AppUpdateResult.UpToDate -> {
                        _state.update { st ->
                            st.copy(
                                appUpdate = st.appUpdate.copy(
                                    phase = AppUpdatePhase.UP_TO_DATE,
                                    availableUpdate = null,
                                    verifiedLocalPath = null,
                                    errorCode = null,
                                    errorMessage = null,
                                ),
                            )
                        }
                    }
                    is AppUpdateResult.Available -> {
                        _state.update { st ->
                            st.copy(
                                appUpdate = st.appUpdate.copy(
                                    phase = AppUpdatePhase.AVAILABLE,
                                    availableUpdate = result.info,
                                    verifiedLocalPath = null,
                                    errorCode = null,
                                    errorMessage = null,
                                ),
                            )
                        }
                    }
                    is AppUpdateResult.Failure -> {
                        _state.update { st ->
                            st.copy(
                                appUpdate = st.appUpdate.copy(
                                    phase = AppUpdatePhase.ERROR,
                                    errorCode = result.error.code,
                                    errorMessage = result.error.message,
                                ),
                            )
                        }
                    }
                    is AppUpdateResult.Downloaded -> {
                        _state.update { st ->
                            st.copy(
                                appUpdate = st.appUpdate.copy(
                                    phase = AppUpdatePhase.READY_TO_INSTALL,
                                    availableUpdate = result.info,
                                    verifiedLocalPath = result.localPath,
                                    errorCode = null,
                                    errorMessage = null,
                                ),
                            )
                        }
                    }
                    is AppUpdateResult.Installed -> {
                        _state.update { st ->
                            st.copy(
                                appUpdate = st.appUpdate.copy(
                                    phase = AppUpdatePhase.IDLE,
                                    errorCode = null,
                                    errorMessage = null,
                                ),
                            )
                        }
                    }
                }
            } catch (ce: CancellationException) {
                throw ce
            } catch (t: Throwable) {
                _state.update { st ->
                    st.copy(
                        appUpdate = st.appUpdate.copy(
                            phase = AppUpdatePhase.ERROR,
                            errorCode = "update_check_failed",
                            errorMessage = t.message?.take(200) ?: "Failed to check for updates.",
                        ),
                    )
                }
            }
        }
    }

    fun downloadAndVerifyAppUpdate() {
        if (!appUpdateManager.isSupported) return
        val info = _state.value.appUpdate.availableUpdate ?: return
        appUpdateJob?.cancel()
        appUpdateJob = scope.launch {
            _state.update { st ->
                st.copy(
                    appUpdate = st.appUpdate.copy(
                        phase = AppUpdatePhase.DOWNLOADING,
                        downloadProgress = AppUpdateProgress(bytesDownloaded = 0L, totalBytes = null),
                        verifiedLocalPath = null,
                        errorCode = null,
                        errorMessage = null,
                    ),
                )
            }
            try {
                val result = appUpdateManager.downloadAndVerify(info) { progress ->
                    _state.update { st ->
                        if (st.appUpdate.phase != AppUpdatePhase.DOWNLOADING) {
                            st
                        } else {
                            st.copy(appUpdate = st.appUpdate.copy(downloadProgress = progress))
                        }
                    }
                }
                when (result) {
                    is AppUpdateResult.Downloaded -> {
                        _state.update { st ->
                            st.copy(
                                appUpdate = st.appUpdate.copy(
                                    phase = AppUpdatePhase.READY_TO_INSTALL,
                                    availableUpdate = result.info,
                                    verifiedLocalPath = result.localPath,
                                    errorCode = null,
                                    errorMessage = null,
                                ),
                            )
                        }
                    }
                    is AppUpdateResult.Failure -> {
                        _state.update { st ->
                            st.copy(
                                appUpdate = st.appUpdate.copy(
                                    phase = AppUpdatePhase.ERROR,
                                    verifiedLocalPath = null,
                                    errorCode = result.error.code,
                                    errorMessage = result.error.message,
                                ),
                            )
                        }
                    }
                    AppUpdateResult.UpToDate -> {
                        _state.update { st ->
                            st.copy(
                                appUpdate = st.appUpdate.copy(
                                    phase = AppUpdatePhase.UP_TO_DATE,
                                    verifiedLocalPath = null,
                                    errorCode = null,
                                    errorMessage = null,
                                ),
                            )
                        }
                    }
                    is AppUpdateResult.Available -> {
                        _state.update { st ->
                            st.copy(
                                appUpdate = st.appUpdate.copy(
                                    phase = AppUpdatePhase.AVAILABLE,
                                    availableUpdate = result.info,
                                    verifiedLocalPath = null,
                                ),
                            )
                        }
                    }
                    is AppUpdateResult.Installed -> {
                        _state.update { st ->
                            st.copy(
                                appUpdate = st.appUpdate.copy(
                                    phase = AppUpdatePhase.IDLE,
                                ),
                            )
                        }
                    }
                }
            } catch (ce: CancellationException) {
                throw ce
            } catch (t: Throwable) {
                _state.update { st ->
                    st.copy(
                        appUpdate = st.appUpdate.copy(
                            phase = AppUpdatePhase.ERROR,
                            verifiedLocalPath = null,
                            errorCode = "update_download_failed",
                            errorMessage = t.message?.take(200) ?: "Failed to download update.",
                        ),
                    )
                }
            }
        }
    }

    fun installVerifiedAppUpdate() {
        if (!appUpdateManager.isSupported) return
        val updateState = _state.value.appUpdate
        val info = updateState.availableUpdate ?: return
        val verifiedPath = updateState.verifiedLocalPath?.takeIf { it.isNotBlank() } ?: return
        scope.launch {
            try {
                when (val result = appUpdateManager.launchInstall(info, verifiedPath)) {
                    is AppUpdateResult.Installed -> {
                        showToast("Installer opened for v${result.info.versionName}")
                    }
                    is AppUpdateResult.Failure -> {
                        _state.update { st ->
                            st.copy(
                                appUpdate = st.appUpdate.copy(
                                    phase = AppUpdatePhase.ERROR,
                                    errorCode = result.error.code,
                                    errorMessage = result.error.message,
                                ),
                            )
                        }
                        showToast(result.error.message, isError = true)
                    }
                    AppUpdateResult.UpToDate,
                    is AppUpdateResult.Available,
                    is AppUpdateResult.Downloaded,
                    -> Unit
                }
            } catch (ce: CancellationException) {
                throw ce
            } catch (t: Throwable) {
                val msg = t.message?.take(200) ?: "Unable to launch package installer."
                _state.update { st ->
                    st.copy(
                        appUpdate = st.appUpdate.copy(
                            phase = AppUpdatePhase.ERROR,
                            errorCode = "update_install_failed",
                            errorMessage = msg,
                        ),
                    )
                }
                showToast(msg, isError = true)
            }
        }
    }

    fun handleClientUpgradeRequired(
        minVersion: String,
        currentVersion: String,
        platform: String,
        downloadUrl: String,
        message: String,
    ) {
        val currentState = _state.value
        if (currentState.paired == null && currentState.route == AppRoute.ONBOARDING) {
            _state.update { st ->
                val problem = PairingProblem.AppTooOld(downloadUrl.trim())
                st.copy(
                    onboardingStep = 1,
                    onboardingBusy = false,
                    onboardingViaRelay = false,
                    pendingPairing = null,
                    pairingProblem = problem,
                    onboardingError = resolvePairingProblemCopy(problem).title,
                )
            }
            return
        }
        var needsHydration = false
        _state.update { st ->
            val existing = st.clientUpgradeRequired
            val mergedMin = minVersion.ifBlank { existing?.minVersion.orEmpty() }
            val mergedCur = currentVersion.ifBlank { existing?.currentVersion.orEmpty() }
            val mergedPlatform = platform.ifBlank { existing?.platform.orEmpty() }
            val mergedUrl = downloadUrl.ifBlank { existing?.downloadUrl.orEmpty() }
            val mergedMsg = message.ifBlank {
                existing?.message?.ifBlank { null }
                    ?: "Please update Aura Mobile to connect to this server."
            }
            needsHydration = mergedUrl.isBlank() || mergedMin.isBlank()
            st.copy(
                clientUpgradeRequired = ClientUpgradeRequiredState(
                    minVersion = mergedMin,
                    currentVersion = mergedCur,
                    platform = mergedPlatform,
                    downloadUrl = mergedUrl,
                    message = mergedMsg,
                ),
            )
        }
        if (needsHydration) {
            refreshServerCapabilitiesAsync()
        }
    }

    fun handleClientUpgradeRequired(err: ClientUpgradeRequiredException) {
        handleClientUpgradeRequired(
            minVersion = err.minVersion,
            currentVersion = err.currentVersion,
            platform = err.platform,
            downloadUrl = err.downloadUrl,
            message = err.message,
        )
    }

    fun retryAfterCompatibilityBlock() {
        val paired = _state.value.paired ?: return
        _state.update { st -> st.copy(clientUpgradeRequired = null) }
        refreshServerCapabilitiesAsync()
        realtime.connect(
            scope = scope,
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            initialHubEpoch = paired.hubEpoch,
            initialLastWsSeq = paired.lastWsSeq,
        )
    }

    fun refreshServerCapabilitiesAsync() {
        val paired = _state.value.paired ?: return
        scope.launch {
            try {
                val caps = api.getSystemCapabilities(paired.baseUrl, paired.credential)
                _state.update { st ->
                    val existing = st.clientUpgradeRequired
                    val compat = caps.clientCompat
                    val mergedUpgrade = when {
                        compat.status == "client_upgrade_required" || existing != null -> {
                            ClientUpgradeRequiredState(
                                minVersion = compat.minVersion.ifBlank { existing?.minVersion.orEmpty() },
                                currentVersion = compat.currentVersion.ifBlank { existing?.currentVersion.orEmpty() },
                                platform = compat.platform.ifBlank { existing?.platform.orEmpty() },
                                downloadUrl = compat.downloadUrl.ifBlank { existing?.downloadUrl.orEmpty() },
                                message = existing?.message?.ifBlank { null }
                                    ?: "Please update Aura Mobile to connect to this server.",
                            )
                        }
                        else -> null
                    }
                    st.copy(
                        serverCapabilities = caps,
                        clientUpgradeRequired = mergedUpgrade,
                        serverUpdate = st.serverUpdate.copy(capabilities = caps),
                    )
                }
            } catch (ce: CancellationException) {
                throw ce
            } catch (e: ClientUpgradeRequiredException) {
                handleClientUpgradeRequired(e)
            } catch (_: Exception) {
            }
        }
    }

    private fun stopServerUpdatePolling() {
        serverUpdatePollJob?.cancel()
        serverUpdatePollJob = null
    }

    private fun handleServerUpdateTerminalTransition(
        previousActive: Boolean,
        status: SystemUpdateStatusResponse,
    ) {
        if (!previousActive || status.state in ACTIVE_SERVER_UPDATE_PHASES || status.state == "idle") {
            return
        }
        stopServerUpdatePolling()
        when (status.state) {
            "succeeded" -> {
                val versionLabel = status.expectedVersion?.takeIf { it.isNotBlank() }
                    ?: status.targetVersion?.takeIf { it.isNotBlank() }
                    ?: "the latest version"
                showToast("Aura Server updated to $versionLabel")
            }
            "rolled_back" -> {
                showToast(
                    status.failureReason?.takeIf { it.isNotBlank() }
                        ?: "Aura Server rolled back to the previous version.",
                    isError = true,
                )
            }
            "failed" -> {
                showToast(
                    status.failureReason?.takeIf { it.isNotBlank() }
                        ?: "Server update did not complete.",
                    isError = true,
                )
            }
        }
    }

    private fun ensureServerUpdatePolling() {
        if (serverUpdatePollJob?.isActive == true) return
        val coordinator = configControlCoordinator ?: return
        serverUpdatePollJob = scope.launch {
            try {
                while (_state.value.serverUpdate.isJobActive) {
                    delay(2_500L)
                    if (!_state.value.serverUpdate.isJobActive) break
                    val status = try {
                        coordinator.getServerUpdateStatus()
                    } catch (ce: CancellationException) {
                        throw ce
                    } catch (e: ClientUpgradeRequiredException) {
                        _state.update { st ->
                            st.copy(
                                serverUpdate = st.serverUpdate.copy(
                                    loading = false,
                                    checking = false,
                                    submitting = false,
                                ),
                            )
                        }
                        handleClientUpgradeRequired(e)
                        break
                    } catch (_: Exception) {
                        null
                    }
                    if (status != null) {
                        val wasActive = _state.value.serverUpdate.isJobActive
                        _state.update { st ->
                            st.copy(serverUpdate = st.serverUpdate.copy(jobStatus = status))
                        }
                        if (status.state !in ACTIVE_SERVER_UPDATE_PHASES) {
                            handleServerUpdateTerminalTransition(wasActive, status)
                            refreshServerCapabilitiesAsync()
                            refreshServerUpdateState(refresh = false)
                            break
                        }
                    }
                }
            } finally {
                serverUpdatePollJob = null
            }
        }
    }

    fun openServerUpdates(returnTo: AppRoute? = null) {
        _state.update { st ->
            st.copy(
                route = AppRoute.SERVER_UPDATES,
                routeBackParents = updatedBackParents(st.routeBackParents, AppRoute.SERVER_UPDATES, returnTo),
            )
        }
        refreshServerUpdateState(refresh = false)
    }

    fun selectServerUpdateChannel(channel: String) {
        val normalized = if (channel == "preview") "preview" else "stable"
        _state.update { st ->
            st.copy(serverUpdate = st.serverUpdate.copy(channel = normalized))
        }
        refreshServerUpdateState(refresh = true)
    }

    fun refreshServerUpdateState(refresh: Boolean = false) {
        val paired = _state.value.paired ?: return
        val coordinator = configControlCoordinator ?: return
        val channel = _state.value.serverUpdate.channel
        _state.update { st ->
            st.copy(
                serverUpdate = st.serverUpdate.copy(
                    loading = !refresh,
                    checking = refresh,
                    errorMessage = null,
                    ownerRestricted = false,
                ),
            )
        }
        scope.launch {
            try {
                val caps = try {
                    api.getSystemCapabilities(paired.baseUrl, paired.credential)
                } catch (ce: CancellationException) {
                    throw ce
                } catch (_: Exception) {
                    null
                }
                if (caps != null) {
                    _state.update { st ->
                        st.copy(
                            serverCapabilities = caps,
                            serverUpdate = st.serverUpdate.copy(capabilities = caps),
                        )
                    }
                    if (caps.updateMode == "desktop_sidecar") {
                        _state.update { st ->
                            st.copy(
                                serverUpdate = st.serverUpdate.copy(
                                    checkResult = null,
                                    loading = false,
                                    checking = false,
                                    ownerRestricted = false,
                                    errorMessage = null,
                                ),
                            )
                        }
                        return@launch
                    }
                }
                val wasActive = _state.value.serverUpdate.isJobActive
                val status = try {
                    coordinator.getServerUpdateStatus()
                } catch (ce: CancellationException) {
                    throw ce
                } catch (_: Exception) {
                    null
                }
                val checked = coordinator.checkServerUpdate(refresh = refresh, channel = channel)
                _state.update { st ->
                    st.copy(
                        serverUpdate = st.serverUpdate.copy(
                            checkResult = checked,
                            jobStatus = status ?: st.serverUpdate.jobStatus,
                            loading = false,
                            checking = false,
                            ownerRestricted = false,
                            errorMessage = null,
                        ),
                    )
                }
                if (status != null) {
                    if (status.state in ACTIVE_SERVER_UPDATE_PHASES) {
                        ensureServerUpdatePolling()
                    } else {
                        handleServerUpdateTerminalTransition(wasActive, status)
                    }
                }
            } catch (ce: CancellationException) {
                throw ce
            } catch (e: ClientUpgradeRequiredException) {
                _state.update { st ->
                    st.copy(
                        serverUpdate = st.serverUpdate.copy(
                            loading = false,
                            checking = false,
                            submitting = false,
                        ),
                    )
                }
                handleClientUpgradeRequired(e)
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                if (e.statusCode == 403 || e.errorCode == "forbidden") {
                    _state.update { st ->
                        st.copy(
                            serverUpdate = st.serverUpdate.copy(
                                loading = false,
                                checking = false,
                                ownerRestricted = true,
                                errorMessage = null,
                            ),
                        )
                    }
                } else {
                    _state.update { st ->
                        st.copy(
                            serverUpdate = st.serverUpdate.copy(
                                loading = false,
                                checking = false,
                                errorMessage = e.message,
                            ),
                        )
                    }
                }
            } catch (e: Exception) {
                _state.update { st ->
                    st.copy(
                        serverUpdate = st.serverUpdate.copy(
                            loading = false,
                            checking = false,
                            errorMessage = e.message ?: "Unable to check for server updates.",
                        ),
                    )
                }
            }
        }
    }

    fun applyServerUpdate() {
        val coordinator = configControlCoordinator ?: return
        val current = _state.value.serverUpdate
        val check = current.checkResult ?: return
        if (!check.updateAvailable || !check.signatureVerified || current.submitting || current.isJobActive) return
        _state.update { st ->
            st.copy(serverUpdate = st.serverUpdate.copy(submitting = true, errorMessage = null))
        }
        scope.launch {
            try {
                val accepted = coordinator.applyServerUpdate(
                    targetVersion = check.latestVersion,
                    sha256 = check.sha256,
                    targetTag = check.targetTag,
                    channel = current.channel,
                )
                _state.update { st ->
                    st.copy(
                        serverUpdate = st.serverUpdate.copy(
                            submitting = false,
                            jobStatus = SystemUpdateStatusResponse(
                                jobId = accepted.jobId,
                                action = accepted.action,
                                state = accepted.state,
                                previousVersion = check.currentVersion,
                                targetVersion = accepted.targetVersion,
                                progressPct = 10,
                                startedAt = accepted.startedAt,
                                rollbackAvailable = check.rollbackAvailable,
                                rollbackTargetVersion = check.rollbackTargetVersion,
                                rollbackTargetSha256 = check.rollbackTargetSha256,
                            ),
                        ),
                    )
                }
                if (accepted.state in ACTIVE_SERVER_UPDATE_PHASES) {
                    ensureServerUpdatePolling()
                }
            } catch (ce: CancellationException) {
                throw ce
            } catch (e: ClientUpgradeRequiredException) {
                _state.update { st ->
                    st.copy(
                        serverUpdate = st.serverUpdate.copy(
                            loading = false,
                            checking = false,
                            submitting = false,
                        ),
                    )
                }
                handleClientUpgradeRequired(e)
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                _state.update { st ->
                    st.copy(serverUpdate = st.serverUpdate.copy(submitting = false, errorMessage = e.message))
                }
                showToast(e.message, isError = true)
            } catch (e: Exception) {
                val msg = e.message ?: "Server update cancelled or failed."
                _state.update { st ->
                    st.copy(serverUpdate = st.serverUpdate.copy(submitting = false, errorMessage = msg))
                }
                showToast(msg, isError = true)
            }
        }
    }

    fun rollbackServerUpdate(targetVersion: String, sha256: String) {
        val coordinator = configControlCoordinator ?: return
        val current = _state.value.serverUpdate
        if (current.submitting || current.isJobActive) return
        _state.update { st ->
            st.copy(serverUpdate = st.serverUpdate.copy(submitting = true, errorMessage = null))
        }
        scope.launch {
            try {
                val accepted = coordinator.rollbackServerUpdate(
                    targetVersion = targetVersion,
                    sha256 = sha256,
                )
                _state.update { st ->
                    st.copy(
                        serverUpdate = st.serverUpdate.copy(
                            submitting = false,
                            jobStatus = SystemUpdateStatusResponse(
                                jobId = accepted.jobId,
                                action = accepted.action,
                                state = accepted.state,
                                previousVersion = current.currentVersion,
                                targetVersion = accepted.targetVersion,
                                progressPct = 40,
                                startedAt = accepted.startedAt,
                                rollbackAvailable = current.checkResult?.rollbackAvailable ?: false,
                            ),
                        ),
                    )
                }
                if (accepted.state in ACTIVE_SERVER_UPDATE_PHASES) {
                    ensureServerUpdatePolling()
                }
            } catch (ce: CancellationException) {
                throw ce
            } catch (e: ClientUpgradeRequiredException) {
                _state.update { st ->
                    st.copy(
                        serverUpdate = st.serverUpdate.copy(
                            loading = false,
                            checking = false,
                            submitting = false,
                        ),
                    )
                }
                handleClientUpgradeRequired(e)
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                _state.update { st ->
                    st.copy(serverUpdate = st.serverUpdate.copy(submitting = false, errorMessage = e.message))
                }
                showToast(e.message, isError = true)
            } catch (e: Exception) {
                val msg = e.message ?: "Server rollback cancelled or failed."
                _state.update { st ->
                    st.copy(serverUpdate = st.serverUpdate.copy(submitting = false, errorMessage = msg))
                }
                showToast(msg, isError = true)
            }
        }
    }

    // --- Inbox ---

    fun refreshInboxTab(tab: InboxTab = _state.value.inboxTab) {
        val paired = _state.value.paired ?: return
        scope.launch {
            loadInboxPageInternal(paired, tab, cursor = null)
        }
    }

    fun loadMoreInboxNeeds() {
        val paired = _state.value.paired ?: return
        val cursor = _state.value.inbox.needsCursor?.takeIf { it.isNotBlank() } ?: return
        if (_state.value.inbox.needsLoading) return
        scope.launch {
            loadInboxPageInternal(paired, InboxTab.NEEDS_YOU, cursor = cursor)
        }
    }

    fun loadMoreInboxUpdates() {
        val paired = _state.value.paired ?: return
        val cursor = _state.value.inbox.updatesCursor?.takeIf { it.isNotBlank() } ?: return
        if (_state.value.inbox.updatesLoading) return
        scope.launch {
            loadInboxPageInternal(paired, InboxTab.UPDATES, cursor = cursor)
        }
    }

    fun loadMoreInboxDone() {
        val paired = _state.value.paired ?: return
        val cursor = _state.value.inbox.doneCursor?.takeIf { it.isNotBlank() } ?: return
        if (_state.value.inbox.doneLoading) return
        scope.launch {
            loadInboxPageInternal(paired, InboxTab.DONE, cursor = cursor)
        }
    }

    private suspend fun refreshInboxCountsAndActiveView(paired: PairedDeviceState) {
        val st = _state.value
        val activeTab = if (st.route == AppRoute.INBOX) {
            st.inboxTab
        } else if (st.hasApprovalsCapability) {
            InboxTab.NEEDS_YOU
        } else if (st.hasChatCapability) {
            InboxTab.UPDATES
        } else {
            return
        }
        loadInboxPageInternal(paired, activeTab, cursor = null, silent = st.route != AppRoute.INBOX)
    }

    private suspend fun loadInboxPageInternal(
        paired: PairedDeviceState,
        tab: InboxTab,
        cursor: String?,
        silent: Boolean = false,
    ) {
        val view = when (tab) {
            InboxTab.NEEDS_YOU -> "needs"
            InboxTab.UPDATES -> "updates"
            InboxTab.DONE -> "done"
        }
        val stNow = _state.value
        if (view != "updates" && !stNow.hasApprovalsCapability) {
            _state.update { st ->
                st.copy(
                    inbox = st.inbox.copy(
                        needsLoading = false,
                        doneLoading = false,
                        noApprovalsPermission = true,
                        needsTotal = 0,
                    ),
                )
            }
            return
        }
        if (!silent) {
            _state.update { st ->
                val cur = st.inbox
                st.copy(
                    inbox = when (tab) {
                        InboxTab.NEEDS_YOU -> cur.copy(
                            needsLoading = true,
                            needsError = if (cursor == null) null else cur.needsError,
                        )
                        InboxTab.UPDATES -> cur.copy(
                            updatesLoading = true,
                            updatesError = if (cursor == null) null else cur.updatesError,
                            updatesActionError = null,
                        )
                        InboxTab.DONE -> cur.copy(
                            doneLoading = true,
                            doneError = if (cursor == null) null else cur.doneError,
                        )
                    },
                )
            }
        }
        try {
            val res = api.getInbox(
                baseUrl = paired.baseUrl,
                credential = paired.credential,
                view = view,
                cursor = cursor,
                limit = 50,
            )
            if (res.view.isBlank()) {
                _state.update { st ->
                    st.copy(
                        inbox = st.inbox.copy(
                            needsLoading = false,
                            updatesLoading = false,
                            doneLoading = false,
                        ),
                    )
                }
                if (tab == InboxTab.UPDATES && !silent) {
                    refreshBroadcastInbox()
                }
                return
            }
            applyInboxPageResponse(tab, view, cursor, res)
        } catch (c: CancellationException) {
            throw c
        } catch (e: AppApiException) {
            if (e.isRevokedOrExpired) {
                handleRevoked()
                return
            }
            if (e.statusCode == 403 && e.errorCode == "capability_denied") {
                _state.update { st ->
                    st.copy(
                        inbox = st.inbox.copy(
                            needsLoading = false,
                            doneLoading = false,
                            noApprovalsPermission = true,
                            needsTotal = 0,
                        ),
                    )
                }
                return
            }
            if (!silent) {
                _state.update { st ->
                    val cur = st.inbox
                    st.copy(
                        inbox = when (tab) {
                            InboxTab.NEEDS_YOU -> cur.copy(needsLoading = false, needsError = InboxCopy.COULD_NOT_LOAD)
                            InboxTab.UPDATES -> cur.copy(updatesLoading = false, updatesError = InboxCopy.COULD_NOT_LOAD)
                            InboxTab.DONE -> cur.copy(doneLoading = false, doneError = InboxCopy.COULD_NOT_LOAD)
                        },
                    )
                }
            }
        } catch (_: Exception) {
            if (!silent) {
                _state.update { st ->
                    val cur = st.inbox
                    st.copy(
                        inbox = when (tab) {
                            InboxTab.NEEDS_YOU -> cur.copy(needsLoading = false, needsError = InboxCopy.COULD_NOT_LOAD)
                            InboxTab.UPDATES -> cur.copy(updatesLoading = false, updatesError = InboxCopy.COULD_NOT_LOAD)
                            InboxTab.DONE -> cur.copy(doneLoading = false, doneError = InboxCopy.COULD_NOT_LOAD)
                        },
                    )
                }
            }
        }
    }

    private suspend fun applyInboxPageResponse(
        tab: InboxTab,
        view: String,
        cursor: String?,
        res: InboxListResponse,
    ) {
        val syncedMs = nowMs()
        val stateBefore = _state.value
        val filteredNeeds = if (stateBefore.hasApprovalsCapability) res.needs.coerceAtLeast(0) else 0
        val filteredUnseen = if (stateBefore.hasChatCapability) res.updatesUnseen.coerceAtLeast(0) else 0
        val prevNeeds = if (stateBefore.inbox.hasServerCounts) stateBefore.inbox.needsTotal else null
        val announcement = if (prevNeeds != null && prevNeeds != filteredNeeds) {
            InboxCopy.counterAnnouncement(filteredNeeds)
        } else {
            stateBefore.inbox.liveAnnouncement
        }

        var mergedItemsToCache: List<InboxItem> = emptyList()
        _state.update { st ->
            val cur = st.inbox
            val nextInbox = when (tab) {
                InboxTab.NEEDS_YOU -> {
                    val merged = mergeInboxItems(if (cursor != null) cur.needsItems else emptyList(), res.items)
                    mergedItemsToCache = merged
                    cur.copy(
                        needsItems = merged,
                        needsCursor = res.nextCursor?.takeIf { it.isNotBlank() },
                        needsLoading = false,
                        needsLoadedOnce = true,
                        needsError = null,
                        needsTotal = filteredNeeds,
                        updatesUnseen = filteredUnseen,
                        unavailableSources = res.unavailable,
                        noApprovalsPermission = false,
                        hasServerCounts = true,
                        lastSyncedAtMs = syncedMs,
                        liveAnnouncement = announcement,
                    )
                }
                InboxTab.UPDATES -> {
                    val merged = mergeInboxItems(if (cursor != null) cur.updatesItems else emptyList(), res.items)
                    mergedItemsToCache = merged
                    cur.copy(
                        updatesItems = merged,
                        updatesCursor = res.nextCursor?.takeIf { it.isNotBlank() },
                        updatesLoading = false,
                        updatesLoadedOnce = true,
                        updatesError = null,
                        needsTotal = filteredNeeds,
                        updatesUnseen = filteredUnseen,
                        unavailableSources = res.unavailable,
                        hasServerCounts = true,
                        lastSyncedAtMs = syncedMs,
                        liveAnnouncement = announcement,
                    )
                }
                InboxTab.DONE -> {
                    val merged = mergeInboxItems(if (cursor != null) cur.doneItems else emptyList(), res.items)
                    mergedItemsToCache = merged
                    cur.copy(
                        doneItems = merged,
                        doneCursor = res.nextCursor?.takeIf { it.isNotBlank() },
                        doneLoading = false,
                        doneLoadedOnce = true,
                        doneError = null,
                        doneSummary = res.doneSummary ?: cur.doneSummary,
                        needsTotal = filteredNeeds,
                        updatesUnseen = filteredUnseen,
                        unavailableSources = res.unavailable,
                        noApprovalsPermission = false,
                        hasServerCounts = true,
                        lastSyncedAtMs = syncedMs,
                        liveAnnouncement = announcement,
                    )
                }
            }
            st.copy(inbox = nextInbox)
        }
        if (cursor == null) {
            runCatching {
                localStore.saveInboxSnapshot(
                    view = view,
                    snapshot = InboxCachedSnapshot(
                        items = mergedItemsToCache,
                        needs = filteredNeeds,
                        updatesUnseen = filteredUnseen,
                        doneSummary = if (tab == InboxTab.DONE) res.doneSummary else null,
                        updatedAtMs = syncedMs,
                    ),
                )
            }
        }
    }

    private fun mergeInboxItems(existing: List<InboxItem>, incoming: List<InboxItem>): List<InboxItem> {
        if (existing.isEmpty()) return incoming
        val byKey = LinkedHashMap<String, InboxItem>(existing.size + incoming.size)
        for (item in existing) {
            byKey[item.stableKey] = item
        }
        for (item in incoming) {
            byKey[item.stableKey] = item
        }
        return byKey.values.toList()
    }

    private suspend fun refreshSessionInboxInternal(paired: PairedDeviceState, sessionId: String) {
        if (sessionId.isBlank() || !_state.value.hasApprovalsCapability) return
        try {
            val res = api.getInbox(
                baseUrl = paired.baseUrl,
                credential = paired.credential,
                view = "needs",
                sessionId = sessionId,
                limit = 50,
            )
            if (res.view.isBlank()) return
            val filteredNeeds = if (_state.value.hasApprovalsCapability) res.needs.coerceAtLeast(0) else 0
            val filteredUnseen = if (_state.value.hasChatCapability) res.updatesUnseen.coerceAtLeast(0) else 0
            _state.update { st ->
                val nextMap = st.inbox.sessionInboxItems + (sessionId to res.items)
                st.copy(
                    inbox = st.inbox.copy(
                        sessionInboxItems = nextMap,
                        needsTotal = filteredNeeds,
                        updatesUnseen = filteredUnseen,
                        hasServerCounts = true,
                        lastSyncedAtMs = nowMs(),
                    ),
                )
            }
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
        }
    }

    private fun handleInboxChangedRawFrame(frame: HubFrame) {
        val payload = frame.payload?.let {
            runCatching { AuraWireJson.decodeFromJsonElement(InboxChangedPayload.serializer(), it) }.getOrNull()
        } ?: return
        handleInboxChangedFrame(payload)
    }

    private suspend fun handleApprovalHubFrame(paired: PairedDeviceState, frame: HubFrame) {
        when (frame.type) {
            "approval.opened" -> scheduleApprovalsRefresh(paired)
            "clarification.opened", "clarification.updated" -> scheduleClarificationsRefresh(paired)
            "approval.settled" -> {
                val settled = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<ApprovalSettledPayload>(it) }.getOrNull()
                } ?: return
                val existing = _state.value.approvals.firstOrNull { it.tokenId == settled.tokenId }
                if (existing != null) {
                    localStore.upsertApproval(
                        existing.copy(
                            state = settled.state,
                            decision = settled.decision ?: existing.decision,
                            resolvedSurface = settled.resolvedSurface,
                            resolvedDeviceLabel = settled.resolvedDeviceLabel,
                        ),
                    )
                    val updatedList = localStore.listApprovals()
                    _state.update { st ->
                        st.copy(
                            approvals = updatedList,
                            inspectingApproval = if (st.inspectingApproval?.tokenId == settled.tokenId) {
                                updatedList.firstOrNull { it.tokenId == settled.tokenId }
                            } else {
                                st.inspectingApproval
                            },
                        )
                    }
                } else {
                    scheduleApprovalsRefresh(paired)
                }
                if (settled.state.equals("expired", ignoreCase = true)) {
                    markInboxItemTimedOutIfOpen(settled.tokenId)
                } else {
                    markInboxItemSettledElsewhereIfOpen(
                        tokenId = settled.tokenId,
                        deviceLabel = settled.resolvedDeviceLabel?.takeIf { it.isNotBlank() }
                            ?: settled.resolvedSurface?.takeIf { it.isNotBlank() },
                        isQuestion = false,
                    )
                }
            }
            "clarification.settled" -> {
                val settled = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<ClarificationSettledPayload>(it) }.getOrNull()
                }
                if (settled != null) {
                    scheduleClarificationsRefresh(paired)
                    if (settled.state.equals("expired", ignoreCase = true)) {
                        markInboxItemTimedOutIfOpen(settled.tokenId)
                    } else {
                        markInboxItemSettledElsewhereIfOpen(
                            tokenId = settled.tokenId,
                            deviceLabel = settled.resolvedDeviceLabel?.takeIf { it.isNotBlank() }
                                ?: settled.resolvedSurface?.takeIf { it.isNotBlank() },
                            isQuestion = true,
                        )
                    }
                }
            }
        }
    }

    internal fun handleInboxChangedFrame(payload: InboxChangedPayload) {
        val st = _state.value
        val nextNeeds = if (st.hasApprovalsCapability) payload.needs.coerceAtLeast(0) else 0
        val nextUnseen = if (st.hasChatCapability) payload.updatesUnseen.coerceAtLeast(0) else 0
        val prevNeeds = if (st.inbox.hasServerCounts) st.inbox.needsTotal else null
        val announcement = if (prevNeeds != null && prevNeeds != nextNeeds) {
            InboxCopy.counterAnnouncement(nextNeeds)
        } else {
            st.inbox.liveAnnouncement
        }
        _state.update { cur ->
            val updatedUpdates = if (nextUnseen == 0 && cur.inbox.updatesItems.any { it.update?.unseen == true }) {
                cur.inbox.updatesItems.map { it ->
                    if (it.kind == "update" && it.update?.unseen == true) {
                        it.copy(status = "seen", update = it.update.copy(unseen = false))
                    } else {
                        it
                    }
                }
            } else {
                cur.inbox.updatesItems
            }
            cur.copy(
                inbox = cur.inbox.copy(
                    needsTotal = nextNeeds,
                    updatesUnseen = nextUnseen,
                    updatesItems = updatedUpdates,
                    hasServerCounts = true,
                    liveAnnouncement = announcement,
                ),
            )
        }
        inboxRefresher.trigger()
        sessionInboxRefresher.trigger()
        sessionsRefresher.trigger()
    }

    fun openInboxItemByLink(kind: String, id: String) {
        val paired = _state.value.paired ?: return
        scope.launch {
            openInboxDeepLinkInternal(
                paired = paired,
                targets = listOf(kind to id),
                deepLink = PendingDeepLink(eventType = kind, refId = id),
            )
        }
    }

    fun retrySingleInboxItem() {
        val single = _state.value.inbox.singleItem ?: return
        openInboxItemByLink(single.kind, single.id)
    }

    fun closeSingleInboxItem() {
        _state.update { st ->
            st.copy(inbox = st.inbox.copy(singleItem = null))
        }
        refreshInboxTab(_state.value.inboxTab)
    }

    private suspend fun openInboxDeepLinkInternal(
        paired: PairedDeviceState,
        targets: List<Pair<String, String>>,
        deepLink: PendingDeepLink,
    ) {
        val first = targets.firstOrNull() ?: return
        _state.update { st ->
            st.copy(
                route = AppRoute.INBOX,
                inbox = st.inbox.copy(
                    singleItem = InboxSingleItemState(kind = first.first, id = first.second, loading = true),
                    settledDeepLinkNotice = null,
                ),
            )
        }
        var lastError: String? = null
        var sawLegacyEmpty = false
        for ((kind, id) in targets) {
            try {
                val res = api.getInboxItem(paired.baseUrl, paired.credential, kind, id)
                val item = res.item
                if (item == null || item.id.isBlank()) {
                    sawLegacyEmpty = true
                    break
                }
                if (res.settled && item.kind != "update") {
                    _state.update { st ->
                        st.copy(
                            route = AppRoute.INBOX,
                            inboxTab = InboxTab.NEEDS_YOU,
                            inbox = st.inbox.copy(
                                singleItem = null,
                                settledDeepLinkNotice = InboxCopy.ALREADY_DECIDED_NOTICE,
                            ),
                        )
                    }
                    loadInboxPageInternal(paired, InboxTab.NEEDS_YOU, cursor = null)
                    return
                }
                _state.update { st ->
                    st.copy(
                        route = AppRoute.INBOX,
                        inbox = st.inbox.copy(
                            singleItem = InboxSingleItemState(
                                kind = item.kind.ifBlank { kind },
                                id = item.id,
                                loading = false,
                                item = item,
                                settled = res.settled,
                            ),
                        ),
                    )
                }
                if (item.kind == "update" && item.update?.unseen == true) {
                    markInboxUpdatesSeen(listOf(item.id))
                }
                return
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return
                }
                if (e.statusCode == 403 && e.errorCode == "capability_denied") {
                    _state.update { st ->
                        st.copy(
                            route = AppRoute.INBOX,
                            inboxTab = InboxTab.NEEDS_YOU,
                            inbox = st.inbox.copy(
                                singleItem = null,
                                noApprovalsPermission = true,
                                needsTotal = 0,
                            ),
                        )
                    }
                    return
                }
                if (e.statusCode == 404) {
                    continue
                }
                lastError = InboxCopy.COULD_NOT_LOAD
                break
            } catch (_: Exception) {
                lastError = InboxCopy.COULD_NOT_LOAD
                break
            }
        }
        if (lastError == null && !sawLegacyEmpty && targets.any { it.first == "update" }) {
            if (tryResolveUpdateDeepLinkByRef(paired, deepLink.refId)) {
                return
            }
        }
        if (sawLegacyEmpty) {
            _state.update { st -> st.copy(inbox = st.inbox.copy(singleItem = null)) }
            when (deepLink.eventType) {
                "approval" -> if (deepLink.refId.isNotBlank()) inspectApproval(deepLink.refId)
                "proactive_alert", "reminder", "update_failed", "job_failed" -> openInbox(tab = InboxTab.UPDATES)
                "clarification", "turn_completed" -> {
                    val target = _state.value.sessions.firstOrNull { it.id == deepLink.refId }
                    if (target != null) {
                        openSession(target)
                    } else {
                        _state.update { it.copy(route = AppRoute.CHAT) }
                    }
                }
            }
            return
        }
        _state.update { st ->
            st.copy(
                route = AppRoute.INBOX,
                inbox = st.inbox.copy(
                    singleItem = InboxSingleItemState(
                        kind = first.first,
                        id = first.second,
                        loading = false,
                        notFound = lastError == null,
                        error = lastError,
                    ),
                ),
            )
        }
    }

    fun toggleInboxNeedsExpanded(stableKey: String) {
        _state.update { st ->
            val current = st.inbox.expandedItemKeys
            val next = if (stableKey in current) current - stableKey else current + stableKey
            st.copy(inbox = st.inbox.copy(expandedItemKeys = next))
        }
    }

    fun toggleInboxUpdateExpanded(updateId: String) {
        _state.update { st ->
            val current = st.inbox.expandedUpdateIds
            val next = if (updateId in current) current - updateId else current + updateId
            st.copy(inbox = st.inbox.copy(expandedUpdateIds = next))
        }
    }

    fun dismissInboxSettledNotice() {
        _state.update { st ->
            st.copy(inbox = st.inbox.copy(settledDeepLinkNotice = null))
        }
    }

    fun dismissUnsureFollowUp() {
        _state.update { st ->
            st.copy(inbox = st.inbox.copy(unsureFollowUp = null))
        }
    }

    fun consumeInboxFocusTarget() {
        _state.update { st ->
            if (st.inbox.pendingFocusTargetKey == null) st
            else st.copy(inbox = st.inbox.copy(pendingFocusTargetKey = null))
        }
    }

    private suspend fun tryResolveUpdateDeepLinkByRef(
        paired: PairedDeviceState,
        refId: String,
    ): Boolean {
        val cleanRef = refId.trim()
        if (cleanRef.isEmpty()) return false
        return try {
            val res = api.getInbox(
                baseUrl = paired.baseUrl,
                credential = paired.credential,
                view = "updates",
                limit = 50,
            )
            if (res.view.isBlank()) {
                _state.update { st ->
                    st.copy(
                        route = AppRoute.INBOX,
                        inboxTab = InboxTab.UPDATES,
                        inbox = st.inbox.copy(singleItem = null),
                    )
                }
                refreshBroadcastInbox()
                return true
            }
            applyInboxPageResponse(InboxTab.UPDATES, "updates", cursor = null, res = res)
            val matched = res.items.firstOrNull { item ->
                item.update?.ref == cleanRef ||
                    item.id == cleanRef ||
                    item.technical?.extra == cleanRef
            }
            if (matched != null) {
                _state.update { st ->
                    st.copy(
                        route = AppRoute.INBOX,
                        inbox = st.inbox.copy(
                            singleItem = InboxSingleItemState(
                                kind = matched.kind.ifBlank { "update" },
                                id = matched.id,
                                loading = false,
                                item = matched,
                                settled = matched.update?.unseen != true,
                            ),
                        ),
                    )
                }
                if (matched.kind == "update" && matched.update?.unseen == true) {
                    markInboxUpdatesSeen(listOf(matched.id))
                }
            } else {
                _state.update { st ->
                    st.copy(
                        route = AppRoute.INBOX,
                        inboxTab = InboxTab.UPDATES,
                        inbox = st.inbox.copy(singleItem = null),
                    )
                }
            }
            true
        } catch (c: CancellationException) {
            throw c
        } catch (e: AppApiException) {
            if (e.isRevokedOrExpired) {
                handleRevoked()
                return true
            }
            false
        } catch (_: Exception) {
            false
        }
    }

    private fun prefetchApprovalPreviewArtifacts(approvals: List<ApprovalCardView>) {
        for (card in approvals) {
            if (card.state != "opening" && card.state != "pending") continue
            val artId = extractDesktopApprovalPreviewArtifactId(card)
            if (artId.isNotBlank()) {
                loadAttachmentPreview(artId)
            }
        }
    }

    fun markInboxUpdatesSeen(ids: List<String>) {
        val paired = _state.value.paired ?: return
        val batch = ids
            .map { it.trim() }
            .filter { it.isNotEmpty() && it !in seenSentUpdateIds }
            .distinct()
            .take(100)
        if (batch.isEmpty()) return
        seenSentUpdateIds.addAll(batch)
        scope.launch {
            try {
                api.markInboxSeen(paired.baseUrl, paired.credential, InboxSeenRequest(ids = batch))
                val idSet = batch.toSet()
                _state.update { st ->
                    val updatedList = st.inbox.updatesItems.map { item ->
                        if (item.id in idSet && item.update != null) {
                            item.copy(status = "seen", update = item.update.copy(unseen = false))
                        } else {
                            item
                        }
                    }
                    val updatedSingle = st.inbox.singleItem?.let { s ->
                        if (s.item != null && s.item.id in idSet && s.item.update != null) {
                            s.copy(
                                item = s.item.copy(status = "seen", update = s.item.update.copy(unseen = false)),
                                settled = true,
                            )
                        } else {
                            s
                        }
                    }
                    val nextUnseen = (st.inbox.updatesUnseen - batch.size).coerceAtLeast(0)
                    st.copy(
                        inbox = st.inbox.copy(
                            updatesItems = updatedList,
                            singleItem = updatedSingle,
                            updatesUnseen = nextUnseen,
                        ),
                    )
                }
            } catch (c: CancellationException) {
                seenSentUpdateIds.removeAll(batch.toSet())
                throw c
            } catch (_: Exception) {
                seenSentUpdateIds.removeAll(batch.toSet())
            }
        }
    }

    fun markAllInboxUpdatesRead() {
        val paired = _state.value.paired ?: return
        if (_state.value.inbox.markingAllRead) return
        val allBefore = _state.value.inbox.updatesItems
            .firstOrNull { it.kind == "update" && it.createdAt.isNotBlank() }
            ?.createdAt
            ?: formatEpochAsRfc3339(nowMs())
        scope.launch {
            _state.update { st ->
                st.copy(inbox = st.inbox.copy(markingAllRead = true, updatesActionError = null))
            }
            try {
                api.markInboxSeen(paired.baseUrl, paired.credential, InboxSeenRequest(allBefore = allBefore))
                _state.value.inbox.updatesItems
                    .filter { it.kind == "update" }
                    .forEach { seenSentUpdateIds.add(it.id) }
                _state.update { st ->
                    val updated = st.inbox.updatesItems.map { item ->
                        if (item.kind == "update" && item.update != null) {
                            item.copy(status = "seen", update = item.update.copy(unseen = false))
                        } else {
                            item
                        }
                    }
                    st.copy(
                        inbox = st.inbox.copy(
                            updatesItems = updated,
                            updatesUnseen = 0,
                            markingAllRead = false,
                        ),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
                _state.update { st ->
                    st.copy(
                        inbox = st.inbox.copy(
                            markingAllRead = false,
                            updatesActionError = "Couldn't mark updates as read. Try again in a moment.",
                        ),
                    )
                }
            }
        }
    }

    fun openChatAboutInboxItem(draft: InboxAskAboutDraft) {
        stopCronRunPolling()
        clearPendingStreamingDelta()
        val cleanPersona = _state.value.activePersona.trim().ifEmpty { "main" }
        val newSession = NativeSessionId.generate(cleanPersona)
        _state.update { st ->
            val nextDrafts = LinkedHashMap<String, String>(st.sessionDrafts).apply { remove(newSession) }
            val nextAbout = st.inbox.askAboutDraftBySession + (newSession to draft)
            st.copy(
                route = AppRoute.CHAT,
                activePersona = cleanPersona,
                activeSessionId = newSession,
                activeSessionOrigin = "app",
                activeSessionTainted = false,
                activeProjectId = null,
                deliveryMode = st.defaultDeliveryMode.ifBlank { "queue" },
                deliveryModeOverride = null,
                events = emptyList(),
                outbox = emptyList(),
                streamingBuffer = "",
                streamRefreshError = null,
                loadingSessionId = null,
                activeToolSteps = emptyList(),
                sessionDrafts = nextDrafts,
                inbox = st.inbox.copy(
                    singleItem = null,
                    askAboutDraftBySession = nextAbout,
                ),
            )
        }
    }

    fun clearActiveAskAboutDraft() {
        val sid = _state.value.activeSessionId
        if (sid.isBlank()) return
        _state.update { st ->
            st.copy(
                inbox = st.inbox.copy(
                    askAboutDraftBySession = st.inbox.askAboutDraftBySession - sid,
                ),
            )
        }
    }

    fun loadInboxFullArguments(item: InboxItem) {
        val paired = _state.value.paired ?: return
        val tokenId = item.tokenId.ifBlank { item.id }
        val cached = _state.value.inbox.fullArgumentsByTokenId[tokenId] ?: item.fullArguments
        if (!cached.isNullOrBlank()) {
            _state.update { st ->
                st.copy(
                    inbox = st.inbox.copy(
                        fullArgumentsByTokenId = st.inbox.fullArgumentsByTokenId + (tokenId to cached),
                        fullArgumentsViewedTokenIds = st.inbox.fullArgumentsViewedTokenIds + tokenId,
                        fullArgumentsErrorByTokenId = st.inbox.fullArgumentsErrorByTokenId - tokenId,
                    ),
                )
            }
            return
        }
        scope.launch {
            _state.update { st ->
                st.copy(
                    inbox = st.inbox.copy(
                        fullArgumentsLoadingTokenIds = st.inbox.fullArgumentsLoadingTokenIds + tokenId,
                        fullArgumentsErrorByTokenId = st.inbox.fullArgumentsErrorByTokenId - tokenId,
                    ),
                )
            }
            try {
                val card = api.getApproval(paired.baseUrl, paired.credential, tokenId)
                val fullText = card.fullArguments?.takeIf { it.isNotBlank() }
                    ?: card.cardText.takeIf { it.isNotBlank() }
                    ?: item.summary.ifBlank { "Full details loaded." }
                _state.update { st ->
                    st.copy(
                        inbox = st.inbox.copy(
                            fullArgumentsByTokenId = st.inbox.fullArgumentsByTokenId + (tokenId to fullText),
                            fullArgumentsLoadingTokenIds = st.inbox.fullArgumentsLoadingTokenIds - tokenId,
                            fullArgumentsViewedTokenIds = st.inbox.fullArgumentsViewedTokenIds + tokenId,
                            fullArgumentsErrorByTokenId = st.inbox.fullArgumentsErrorByTokenId - tokenId,
                        ),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
                _state.update { st ->
                    st.copy(
                        inbox = st.inbox.copy(
                            fullArgumentsLoadingTokenIds = st.inbox.fullArgumentsLoadingTokenIds - tokenId,
                            fullArgumentsErrorByTokenId = st.inbox.fullArgumentsErrorByTokenId + (tokenId to "Couldn't load the full details. Try again."),
                        ),
                    )
                }
            }
        }
    }

    fun resolveInboxApproval(item: InboxItem, action: String) {
        val isReject = action == "reject"
        val tokenId = item.tokenId.ifBlank { item.id }
        if (!isReject && item.fullViewRequired && tokenId !in _state.value.inbox.fullArgumentsViewedTokenIds) {
            _state.update { st ->
                st.copy(
                    inbox = st.inbox.copy(
                        fullArgumentsErrorByTokenId = st.inbox.fullArgumentsErrorByTokenId +
                            (tokenId to "${InboxCopy.OPEN_SHOW_EVERYTHING_FIRST}."),
                    ),
                )
            }
            return
        }
        val shouldOfferInstead = isReject &&
            item.kind == "permission" &&
            item.sessionId.isNotBlank() &&
            !item.sessionMissing
        runInboxCardAction(
            item = item,
            busyAction = if (isReject) "reject" else "primary",
            postResolve = {
                if (shouldOfferInstead) {
                    _state.update { st ->
                        st.copy(
                            inbox = st.inbox.copy(
                                insteadFollowUp = InboxInsteadFollowUpState(
                                    sessionId = item.sessionId,
                                    itemTitle = item.title,
                                ),
                            ),
                        )
                    }
                }
            },
        ) {
            approvalCoordinator.resolveInboxApproval(item, action)
        }
    }

    fun updateInsteadFollowUpDraft(text: String) {
        _state.update { st ->
            val current = st.inbox.insteadFollowUp ?: return@update st
            st.copy(inbox = st.inbox.copy(insteadFollowUp = current.copy(draft = text, error = null)))
        }
    }

    fun dismissInsteadFollowUp() {
        _state.update { st -> st.copy(inbox = st.inbox.copy(insteadFollowUp = null)) }
    }

    fun sendInsteadFollowUp() {
        val current = _state.value.inbox.insteadFollowUp ?: return
        val clean = current.draft.trim()
        if (clean.isEmpty() || current.sending) return
        scope.launch {
            _state.update { st ->
                val f = st.inbox.insteadFollowUp ?: return@update st
                st.copy(inbox = st.inbox.copy(insteadFollowUp = f.copy(sending = true, error = null)))
            }
            try {
                outboxCoordinator.enqueue(sessionId = current.sessionId, text = clean)
                flushOutboxSafe(originatingSessionId = current.sessionId)
                _state.update { st ->
                    st.copy(
                        inbox = st.inbox.copy(insteadFollowUp = null),
                        toastMessage = "Sent to chat",
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
                _state.update { st ->
                    val f = st.inbox.insteadFollowUp ?: return@update st
                    st.copy(
                        inbox = st.inbox.copy(
                            insteadFollowUp = f.copy(sending = false, error = "Couldn't send that right now. Try again."),
                        ),
                    )
                }
            }
        }
    }

    fun approveInboxGuestPairing(item: InboxItem, code: String) {
        val ops = operationCoordinator ?: return
        val rawChannel = item.device?.channel?.ifBlank { null } ?: item.subtitle
        val channel = if (rawChannel.equals("telegram", ignoreCase = true)) "telegram" else "discord"
        runInboxCardAction(item = item, busyAction = "primary") {
            executeUnlockedInboxOperation(
                ops = ops,
                operationId = "pairing.approve",
                input = buildJsonObject {
                    put("channel", channel)
                    put("code", code.trim())
                },
                promptTitle = "Allow guest",
                promptSubtitle = "Confirm pairing this person",
            )
        }
    }

    fun denyInboxGuestPairing(item: InboxItem) {
        val ops = operationCoordinator ?: return
        val principal = item.device?.principalId?.ifBlank { null } ?: item.id
        runInboxCardAction(item = item, busyAction = "secondary") {
            ops.execute(
                operationId = "pairing.clear-pending",
                input = buildJsonObject {
                    put("principal", principal)
                },
            )
        }
    }

    fun answerInboxQuestion(
        item: InboxItem,
        answers: List<ClarificationAnswerEntry>?,
        freeText: String?,
    ) {
        val paired = _state.value.paired ?: return
        val tokenId = item.question?.tokenId?.ifBlank { null } ?: item.tokenId.ifBlank { item.id }
        val isStaff = item.question?.kind == "staff"
        runInboxCardAction(item = item, busyAction = "primary") {
            val req = if (isStaff) {
                AnswerClarificationRequest(freeText = freeText?.trim().orEmpty())
            } else if (!answers.isNullOrEmpty()) {
                AnswerClarificationRequest(status = "answered", answers = answers)
            } else {
                AnswerClarificationRequest(status = "answered", freeText = freeText?.trim().orEmpty())
            }
            api.answerClarification(paired.baseUrl, paired.credential, tokenId, req)
        }
    }

    fun replyInboxVisitor(item: InboxItem, text: String) {
        val ops = operationCoordinator ?: return
        val sessionId = item.visitor?.sessionId?.ifBlank { null } ?: item.id
        runInboxCardAction(item = item, busyAction = "primary") {
            ops.execute(
                operationId = "handoff.reply",
                input = buildJsonObject {
                    put("session", sessionId)
                    put("text", text.trim())
                },
            )
        }
    }

    fun releaseInboxVisitor(item: InboxItem) {
        val ops = operationCoordinator ?: return
        val sessionId = item.visitor?.sessionId?.ifBlank { null } ?: item.id
        runInboxCardAction(item = item, busyAction = "secondary") {
            ops.execute(
                operationId = "handoff.release",
                input = buildJsonObject {
                    put("session", sessionId)
                },
            )
        }
    }

    fun allowMoreInboxTeamLimit(item: InboxItem, amountUsd: Double) {
        val ops = operationCoordinator ?: return
        val groupId = item.teamLimit?.groupId?.ifBlank { null } ?: item.id
        val micros = (amountUsd.coerceIn(0.1, 100.0) * 1_000_000.0).toLong()
        runInboxCardAction(item = item, busyAction = "primary") {
            ops.execute(
                operationId = "staff.extend",
                input = buildJsonObject {
                    put("group_id", groupId)
                    put("amount_micros", micros)
                },
            )
        }
    }

    fun finishInboxTeamLimit(item: InboxItem) {
        val ops = operationCoordinator ?: return
        val groupId = item.teamLimit?.groupId?.ifBlank { null } ?: item.id
        runInboxCardAction(item = item, busyAction = "secondary") {
            ops.execute(
                operationId = "staff.finish",
                input = buildJsonObject {
                    put("group_id", groupId)
                },
            )
        }
    }

    fun approveInboxWorkflow(item: InboxItem) {
        val ops = operationCoordinator ?: return
        val wf = item.workflow
        runInboxCardAction(item = item, busyAction = "primary") {
            if (!wf?.proposalId.isNullOrBlank()) {
                executeUnlockedInboxOperation(
                    ops = ops,
                    operationId = "workflow.proposal.approve",
                    input = buildJsonObject { put("id", wf!!.proposalId) },
                    promptTitle = "Approve routine",
                    promptSubtitle = "Confirm allowing this routine",
                )
            } else if (!wf?.runId.isNullOrBlank()) {
                executeUnlockedInboxOperation(
                    ops = ops,
                    operationId = "workflow.approve",
                    input = buildJsonObject {
                        put("run_id", wf!!.runId)
                        put("step", wf.stepId)
                    },
                    promptTitle = "Approve routine",
                    promptSubtitle = "Confirm running this step",
                )
            }
        }
    }

    fun rejectInboxWorkflow(item: InboxItem) {
        val ops = operationCoordinator ?: return
        val wf = item.workflow
        runInboxCardAction(item = item, busyAction = "secondary") {
            if (!wf?.proposalId.isNullOrBlank()) {
                ops.execute(
                    operationId = "workflow.proposal.reject",
                    input = buildJsonObject { put("id", wf!!.proposalId) },
                )
            } else if (!wf?.runId.isNullOrBlank()) {
                ops.execute(
                    operationId = "workflow.cancel",
                    input = buildJsonObject { put("run_id", wf!!.runId) },
                )
            }
        }
    }

    fun openInboxWorkflow(item: InboxItem) {
        openOperationsHub(OperationsHubTab.WORKFLOWS)
    }

    fun approveInboxGoal(item: InboxItem, budgetUsd: Double?) {
        val ops = operationCoordinator ?: return
        val goalId = item.goal?.goalId?.ifBlank { null } ?: item.id
        runInboxCardAction(item = item, busyAction = "primary") {
            if (item.goal?.status == "paused_budget") {
                val usd = (budgetUsd ?: 10.0).coerceAtLeast(1.0)
                val formatted = formatWholeOrTwoDecimals(usd)
                val editOutcome = ops.execute(
                    operationId = "goals.edit",
                    input = buildJsonObject {
                        put("id", goalId)
                        put("budget_usd", formatted)
                    },
                )
                val editObj = (editOutcome as? OperationExecuteOutcome.Completed)?.result?.data as? JsonObject
                val nextStatus = (editObj?.get("status") as? JsonPrimitive)?.contentOrNull.orEmpty()
                val needsApproval = (editObj?.get("needs_approval") as? JsonPrimitive)?.booleanOrNull == true
                if (nextStatus != "active" && !needsApproval) {
                    ops.execute(
                        operationId = "goals.resume",
                        input = buildJsonObject { put("id", goalId) },
                    )
                }
            } else {
                executeUnlockedInboxOperation(
                    ops = ops,
                    operationId = "goals.approve",
                    input = buildJsonObject {
                        put("id", goalId)
                        put("digest", item.goal?.planDigest.orEmpty())
                    },
                    promptTitle = "Start goal",
                    promptSubtitle = "Confirm starting this goal",
                )
            }
        }
    }

    fun rejectInboxGoal(item: InboxItem) {
        val ops = operationCoordinator ?: return
        val goalId = item.goal?.goalId?.ifBlank { null } ?: item.id
        runInboxCardAction(item = item, busyAction = "secondary") {
            executeUnlockedInboxOperation(
                ops = ops,
                operationId = "goals.cancel",
                input = buildJsonObject { put("id", goalId) },
                promptTitle = "Stop goal",
                promptSubtitle = "Confirm cancelling this goal",
            )
        }
    }

    fun approveInboxImprovement(item: InboxItem) {
        val tokenId = item.tokenId.ifBlank { item.id }
        if (item.fullViewRequired && tokenId !in _state.value.inbox.fullArgumentsViewedTokenIds) {
            _state.update { st ->
                st.copy(
                    inbox = st.inbox.copy(
                        fullArgumentsErrorByTokenId = st.inbox.fullArgumentsErrorByTokenId +
                            (tokenId to "${InboxCopy.OPEN_SHOW_EVERYTHING_FIRST}."),
                    ),
                )
            }
            return
        }
        val ops = operationCoordinator
        if (item.tokenId.isNotBlank() && item.unlockRequired) {
            resolveInboxApproval(item, "approve")
            return
        }
        if (ops == null) return
        val proposalId = item.improvement?.proposalId?.ifBlank { null } ?: item.id
        runInboxCardAction(item = item, busyAction = "primary") {
            executeUnlockedInboxOperation(
                ops = ops,
                operationId = "improve.decide",
                input = buildJsonObject {
                    put("id", proposalId)
                    put("decision", "approve")
                },
                promptTitle = "Use improvement",
                promptSubtitle = "Confirm using this improvement",
            )
        }
    }

    fun rejectInboxImprovement(item: InboxItem) {
        val ops = operationCoordinator ?: return
        val proposalId = item.improvement?.proposalId?.ifBlank { null } ?: item.id
        runInboxCardAction(item = item, busyAction = "secondary") {
            executeUnlockedInboxOperation(
                ops = ops,
                operationId = "improve.decide",
                input = buildJsonObject {
                    put("id", proposalId)
                    put("decision", "reject")
                },
                promptTitle = "Decline improvement",
                promptSubtitle = "Confirm declining this improvement",
            )
        }
    }

    fun markInboxUnsure(item: InboxItem, succeeded: Boolean) {
        val showOpenChat = item.sessionId.isNotBlank() && !item.sessionMissing
        runInboxCardAction(
            item = item,
            busyAction = if (succeeded) "primary" else "secondary",
            removeOnSuccess = true,
            postResolve = {
                if (!succeeded) {
                    _state.update { st ->
                        st.copy(
                            inbox = st.inbox.copy(
                                unsureFollowUp = InboxUnsureFollowUpState(
                                    sessionId = item.sessionId,
                                    itemTitle = sanitizePlainInboxText(item.title, 120),
                                    showOpenChat = showOpenChat,
                                ),
                            ),
                        )
                    }
                }
            },
        ) {
            approvalCoordinator.markInboxEffectWithUnlock(item, succeeded)
        }
    }

    fun pauseInboxAutomation(item: InboxItem) {
        val ops = operationCoordinator ?: return
        val jobId = item.automation?.jobId?.ifBlank { null } ?: item.id
        runInboxCardAction(item = item, busyAction = "secondary") {
            ops.execute(
                operationId = "cron.pause",
                input = buildJsonObject { put("id", jobId) },
            )
        }
    }

    private suspend fun executeUnlockedInboxOperation(
        ops: OperationCoordinator,
        operationId: String,
        input: JsonObject,
        sessionId: String? = null,
        promptTitle: String? = null,
        promptSubtitle: String? = null,
    ): OperationExecuteOutcome {
        val preview = try {
            ops.preview(operationId = operationId, input = input, sessionId = sessionId)
        } catch (c: CancellationException) {
            throw c
        } catch (e: AppApiException) {
            if (e.statusCode == 400 || e.statusCode == 404 || e.statusCode == 405) {
                return ops.execute(operationId = operationId, input = input, sessionId = sessionId)
            }
            throw e
        }
        return ops.confirmAndExecute(
            preview = preview,
            sessionId = sessionId,
            promptTitle = promptTitle,
            promptSubtitle = promptSubtitle,
        )
    }

    private fun runInboxCardAction(
        item: InboxItem,
        busyAction: String,
        removeOnSuccess: Boolean = true,
        postResolve: () -> Unit = {},
        block: suspend () -> Unit,
    ) {
        val key = item.stableKey
        scope.launch {
            _state.update { st ->
                st.copy(
                    inbox = st.inbox.copy(
                        insteadFollowUp = null,
                        cardFeedback = st.inbox.cardFeedback + (
                            key to InboxCardFeedbackState(busy = true, busyAction = busyAction)
                        ),
                    ),
                )
            }
            try {
                block()
                if (removeOnSuccess) {
                    removeResolvedInboxItem(item)
                }
                postResolve()
                sessionsRefresher.trigger()
                sessionInboxRefresher.trigger()
            } catch (c: CancellationException) {
                throw c
            } catch (_: dev.aura.mobile.security.BiometricCancelledException) {
                _state.update { st ->
                    st.copy(
                        inbox = st.inbox.copy(
                            cardFeedback = st.inbox.cardFeedback + (
                                key to InboxCardFeedbackState(cancelledNotice = true)
                            ),
                        ),
                    )
                }
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                when {
                    e.statusCode == 410 || e.errorCode == "approval_expired" || e.errorCode == "clarification_expired" -> {
                        _state.update { st ->
                            st.copy(
                                inbox = st.inbox.copy(
                                    cardFeedback = st.inbox.cardFeedback + (
                                        key to InboxCardFeedbackState(timedOut = true)
                                    ),
                                ),
                            )
                        }
                    }
                    e.statusCode == 409 -> {
                        showDecidedElsewhereAndRemove(item, deviceLabel = null)
                    }
                    else -> {
                        _state.update { st ->
                            st.copy(
                                inbox = st.inbox.copy(
                                    cardFeedback = st.inbox.cardFeedback + (
                                        key to InboxCardFeedbackState(failedMessage = InboxCopy.DECISION_FAILED)
                                    ),
                                ),
                            )
                        }
                    }
                }
            } catch (_: Exception) {
                _state.update { st ->
                    st.copy(
                        inbox = st.inbox.copy(
                            cardFeedback = st.inbox.cardFeedback + (
                                key to InboxCardFeedbackState(failedMessage = InboxCopy.DECISION_FAILED)
                            ),
                        ),
                    )
                }
            }
        }
    }

    private fun removeResolvedInboxItem(item: InboxItem) {
        val key = item.stableKey
        _state.update { st ->
            val cur = st.inbox
            val remaining = cur.needsItems.filterNot { it.stableKey == key }
            val nextExpanded = if (remaining.isNotEmpty()) {
                cur.expandedItemKeys - key + remaining.first().stableKey
            } else {
                cur.expandedItemKeys - key
            }
            val nextFocusTarget = remaining.firstOrNull()?.stableKey ?: InboxCopy.EMPTY_FOCUS_TARGET_KEY
            val nextSessionMap = cur.sessionInboxItems.mapValues { (_, list) ->
                list.filterNot { it.stableKey == key }
            }
            val nextNeeds = (cur.needsTotal - 1).coerceAtLeast(0)
            val nextSingle = if (cur.singleItem?.item?.stableKey == key) {
                null
            } else {
                cur.singleItem
            }
            st.copy(
                inbox = cur.copy(
                    needsItems = remaining,
                    expandedItemKeys = nextExpanded,
                    sessionInboxItems = nextSessionMap,
                    needsTotal = nextNeeds,
                    cardFeedback = cur.cardFeedback - key,
                    singleItem = nextSingle,
                    pendingFocusTargetKey = nextFocusTarget,
                    liveAnnouncement = InboxCopy.counterAnnouncement(nextNeeds),
                ),
            )
        }
    }

    private fun showDecidedElsewhereAndRemove(
        item: InboxItem,
        deviceLabel: String?,
        isQuestion: Boolean = item.kind == "question",
    ) {
        val key = item.stableKey
        val msg = InboxCopy.decidedElsewhere(deviceLabel, isQuestion = isQuestion)
        _state.update { st ->
            st.copy(
                inbox = st.inbox.copy(
                    cardFeedback = st.inbox.cardFeedback + (
                        key to InboxCardFeedbackState(decidedElsewhereText = msg)
                    ),
                ),
            )
        }
        scope.launch {
            delay(4_000L)
            removeResolvedInboxItem(item)
            inboxRefresher.trigger()
        }
    }

    private fun findOpenInboxItemByToken(tokenId: String): InboxItem? {
        if (tokenId.isBlank()) return null
        val cur = _state.value.inbox
        val matches: (InboxItem) -> Boolean = {
            it.tokenId == tokenId || it.id == tokenId || it.question?.tokenId == tokenId
        }
        return cur.needsItems.firstOrNull(matches)
            ?: cur.singleItem?.item?.takeIf { !cur.singleItem.settled && matches(it) }
    }

    private fun markInboxItemSettledElsewhereIfOpen(
        tokenId: String,
        deviceLabel: String?,
        isQuestion: Boolean = false,
    ) {
        val openItem = findOpenInboxItemByToken(tokenId) ?: return
        val fb = _state.value.inbox.cardFeedback[openItem.stableKey]
        if (fb?.busy == true || !fb?.decidedElsewhereText.isNullOrBlank()) return
        showDecidedElsewhereAndRemove(openItem, deviceLabel, isQuestion = isQuestion || openItem.kind == "question")
    }

    private fun markInboxItemTimedOutIfOpen(tokenId: String) {
        val openItem = findOpenInboxItemByToken(tokenId) ?: return
        val fb = _state.value.inbox.cardFeedback[openItem.stableKey]
        if (fb?.busy == true || fb?.timedOut == true) return
        _state.update { st ->
            st.copy(
                inbox = st.inbox.copy(
                    cardFeedback = st.inbox.cardFeedback + (
                        openItem.stableKey to InboxCardFeedbackState(timedOut = true)
                    ),
                ),
            )
        }
    }

    fun revokeInboxStandingRule(rule: InboxStandingRule) {
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { st -> st.copy(inbox = st.inbox.copy(revokingRuleId = rule.id)) }
            try {
                if (rule.kind == "exec_allow_rule") {
                    ops.execute(
                        operationId = "exec.allow-revoke",
                        input = buildJsonObject { put("target", rule.pattern.ifBlank { rule.rule }) },
                    )
                } else {
                    ops.execute(
                        operationId = "grants.revoke",
                        input = buildJsonObject { put("id", rule.id) },
                    )
                }
                _state.update { st ->
                    val summary = st.inbox.doneSummary
                    val updatedSummary = summary?.copy(
                        standingRules = summary.standingRules.filterNot { it.id == rule.id },
                    )
                    st.copy(
                        inbox = st.inbox.copy(
                            revokingRuleId = null,
                            doneSummary = updatedSummary,
                        ),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
                _state.update { st -> st.copy(inbox = st.inbox.copy(revokingRuleId = null)) }
                showToast("Couldn't stop that permission. Try again.", isError = true)
            }
        }
    }

    fun toggleInboxReviewerDecisions() {
        val ops = operationCoordinator ?: return
        if (_state.value.inbox.reviewerDecisions != null) {
            _state.update { st -> st.copy(inbox = st.inbox.copy(reviewerDecisions = null)) }
            return
        }
        scope.launch {
            _state.update { st -> st.copy(inbox = st.inbox.copy(reviewerLoading = true)) }
            try {
                val res = ops.execute(
                    operationId = "reviewer.decisions",
                    input = buildJsonObject { put("limit", 25) },
                )
                val rows = if (res is OperationExecuteOutcome.Completed) {
                    InboxParsers.parseReviewerDecisions(res.result.data)
                } else {
                    emptyList()
                }
                _state.update { st ->
                    st.copy(inbox = st.inbox.copy(reviewerLoading = false, reviewerDecisions = rows))
                }
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
                _state.update { st -> st.copy(inbox = st.inbox.copy(reviewerLoading = false)) }
                showToast("Couldn't load reviewer decisions right now.", isError = true)
            }
        }
    }

    fun startInboxRewind(item: InboxItem) {
        val rw = item.rewind ?: return
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { st ->
                st.copy(
                    inbox = st.inbox.copy(
                        rewindUndo = null,
                        rewindPreview = InboxRewindPreviewState(
                            item = item,
                            sessionId = rw.sessionId,
                            checkpointId = rw.checkpointId,
                            capturedAt = rw.createdAt,
                            loading = true,
                        ),
                    ),
                )
            }
            loadInboxRewindPreviewInternal(ops, rw.sessionId, rw.checkpointId)
        }
    }

    fun refreshInboxRewindPreview() {
        val preview = _state.value.inbox.rewindPreview ?: return
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { st ->
                val cur = st.inbox.rewindPreview ?: return@update st
                st.copy(
                    inbox = st.inbox.copy(
                        rewindPreview = cur.copy(
                            loading = true,
                            staleMessage = null,
                            blockedConflictMessage = null,
                            error = null,
                        ),
                    ),
                )
            }
            loadInboxRewindPreviewInternal(ops, preview.sessionId, preview.checkpointId)
        }
    }

    private suspend fun loadInboxRewindPreviewInternal(
        ops: OperationCoordinator,
        sessionId: String,
        checkpointId: String,
    ) {
        try {
            val dryOutcome = ops.execute(
                operationId = "sessions.rewind",
                input = buildJsonObject {
                    put("session", sessionId)
                    put("target", checkpointId)
                    put("mode", "workspace")
                    put("dry_run", true)
                },
                sessionId = sessionId,
            )
            val previewView = ops.preview(
                operationId = "sessions.rewind",
                input = buildJsonObject {
                    put("session", sessionId)
                    put("target", checkpointId)
                    put("mode", "workspace")
                },
                sessionId = sessionId,
            )
            val data = (dryOutcome as? OperationExecuteOutcome.Completed)?.result?.data
            val (added, modified, deleted) = InboxParsers.parseWorkspaceDiff(data)
            val diffStat = InboxParsers.parseRewindDiffStat(data)
            _state.update { st ->
                val cur = st.inbox.rewindPreview ?: return@update st
                st.copy(
                    inbox = st.inbox.copy(
                        rewindPreview = cur.copy(
                            loading = false,
                            previewDigest = previewView.previewDigest,
                            requestDigest = previewView.requestDigest,
                            unlockChallenge = previewView.unlockChallenge,
                            unlockRequired = previewView.unlockRequired,
                            added = added,
                            modified = modified,
                            deleted = deleted,
                            diffStat = diffStat,
                            staleMessage = null,
                            blockedConflictMessage = null,
                            error = null,
                        ),
                    ),
                )
            }
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            _state.update { st ->
                val cur = st.inbox.rewindPreview ?: return@update st
                st.copy(
                    inbox = st.inbox.copy(
                        rewindPreview = cur.copy(
                            loading = false,
                            error = "Couldn't check file changes right now.",
                        ),
                    ),
                )
            }
        }
    }

    fun dismissInboxRewindPreview() {
        _state.update { st -> st.copy(inbox = st.inbox.copy(rewindPreview = null)) }
    }

    fun confirmInboxRewind() {
        val preview = _state.value.inbox.rewindPreview ?: return
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { st ->
                val cur = st.inbox.rewindPreview ?: return@update st
                st.copy(
                    inbox = st.inbox.copy(
                        rewindPreview = cur.copy(
                            confirming = true,
                            blockedConflictMessage = null,
                            staleMessage = null,
                            error = null,
                        ),
                    ),
                )
            }
            try {
                val previewView = OperationPreviewView(
                    operationId = "sessions.rewind",
                    requestDigest = preview.requestDigest,
                    previewDigest = preview.previewDigest,
                    unlockRequired = preview.unlockRequired,
                    input = buildJsonObject {
                        put("session", preview.sessionId)
                        put("target", preview.checkpointId)
                        put("mode", "workspace")
                    },
                    unlockChallenge = preview.unlockChallenge,
                )
                val outcome = ops.confirmAndExecute(
                    preview = previewView,
                    sessionId = preview.sessionId,
                    promptTitle = "Go back to before this",
                    promptSubtitle = "Confirm restoring this folder",
                )
                val data = (outcome as? OperationExecuteOutcome.Completed)?.result?.data as? JsonObject
                val safetyId = (data?.get("safety_checkpoint_id") as? JsonPrimitive)?.contentOrNull.orEmpty()
                val restoredCount = (data?.get("restored_files") as? JsonArray)?.size ?: 0
                val deletedCount = (data?.get("deleted_files") as? JsonArray)?.size ?: 0
                val resolvedSession = (data?.get("session_id") as? JsonPrimitive)?.contentOrNull.orEmpty()
                    .ifBlank { preview.sessionId }
                _state.update { st ->
                    st.copy(
                        inbox = st.inbox.copy(
                            rewindPreview = null,
                            rewindUndo = if (safetyId.isNotBlank()) {
                                InboxRewindUndoState(
                                    sessionId = resolvedSession,
                                    safetyCheckpointId = safetyId,
                                    restoredCount = restoredCount,
                                    deletedCount = deletedCount,
                                )
                            } else {
                                null
                            },
                        ),
                    )
                }
                refreshInboxTab(InboxTab.DONE)
            } catch (c: CancellationException) {
                throw c
            } catch (_: dev.aura.mobile.security.BiometricCancelledException) {
                _state.update { st ->
                    val cur = st.inbox.rewindPreview ?: return@update st
                    st.copy(
                        inbox = st.inbox.copy(
                            rewindPreview = cur.copy(confirming = false, error = InboxCopy.CONFIRMATION_CANCELLED),
                        ),
                    )
                }
            } catch (stale: OperationPreviewStaleException) {
                _state.update { st ->
                    val cur = st.inbox.rewindPreview ?: return@update st
                    st.copy(
                        inbox = st.inbox.copy(
                            rewindPreview = cur.copy(
                                confirming = false,
                                previewDigest = stale.refreshedPreview.previewDigest.ifBlank { cur.previewDigest },
                                requestDigest = stale.refreshedPreview.requestDigest.ifBlank { cur.requestDigest },
                                unlockChallenge = stale.refreshedPreview.unlockChallenge ?: cur.unlockChallenge,
                                staleMessage = InboxCopy.REWIND_STALE,
                            ),
                        ),
                    )
                }
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                when {
                    e.statusCode == 409 && e.errorCode == "rewind_conflict" -> {
                        _state.update { st ->
                            val cur = st.inbox.rewindPreview ?: return@update st
                            st.copy(
                                inbox = st.inbox.copy(
                                    rewindPreview = cur.copy(
                                        confirming = false,
                                        blockedConflictMessage = InboxCopy.REWIND_CONFLICT,
                                    ),
                                ),
                            )
                        }
                    }
                    e.statusCode == 409 && e.errorCode == "preview_stale" -> {
                        _state.update { st ->
                            val cur = st.inbox.rewindPreview ?: return@update st
                            st.copy(
                                inbox = st.inbox.copy(
                                    rewindPreview = cur.copy(
                                        confirming = false,
                                        staleMessage = InboxCopy.REWIND_STALE,
                                    ),
                                ),
                            )
                        }
                    }
                    else -> {
                        _state.update { st ->
                            val cur = st.inbox.rewindPreview ?: return@update st
                            st.copy(
                                inbox = st.inbox.copy(
                                    rewindPreview = cur.copy(
                                        confirming = false,
                                        error = "Couldn't go back right now. Try again.",
                                    ),
                                ),
                            )
                        }
                    }
                }
            } catch (_: Exception) {
                _state.update { st ->
                    val cur = st.inbox.rewindPreview ?: return@update st
                    st.copy(
                        inbox = st.inbox.copy(
                            rewindPreview = cur.copy(
                                confirming = false,
                                error = "Couldn't go back right now. Try again.",
                            ),
                        ),
                    )
                }
            }
        }
    }

    fun undoInboxRewind() {
        val undo = _state.value.inbox.rewindUndo ?: return
        val ops = operationCoordinator ?: return
        scope.launch {
            _state.update { st ->
                val cur = st.inbox.rewindUndo ?: return@update st
                st.copy(inbox = st.inbox.copy(rewindUndo = cur.copy(busy = true, error = null)))
            }
            try {
                executeUnlockedInboxOperation(
                    ops = ops,
                    operationId = "sessions.rewind",
                    input = buildJsonObject {
                        put("session", undo.sessionId)
                        put("target", undo.safetyCheckpointId)
                        put("mode", "workspace")
                    },
                    sessionId = undo.sessionId,
                    promptTitle = "Undo going back",
                    promptSubtitle = "Confirm restoring the newer folder state",
                )
                _state.update { st -> st.copy(inbox = st.inbox.copy(rewindUndo = null)) }
                refreshInboxTab(InboxTab.DONE)
            } catch (c: CancellationException) {
                throw c
            } catch (_: dev.aura.mobile.security.BiometricCancelledException) {
                _state.update { st ->
                    val cur = st.inbox.rewindUndo ?: return@update st
                    st.copy(
                        inbox = st.inbox.copy(
                            rewindUndo = cur.copy(busy = false, error = InboxCopy.CONFIRMATION_CANCELLED),
                        ),
                    )
                }
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return@launch
                }
                val errText = if (e.statusCode == 409 && e.errorCode == "rewind_conflict") {
                    InboxCopy.REWIND_CONFLICT
                } else {
                    "Couldn't undo right now."
                }
                _state.update { st ->
                    val cur = st.inbox.rewindUndo ?: return@update st
                    st.copy(
                        inbox = st.inbox.copy(
                            rewindUndo = cur.copy(busy = false, error = errText),
                        ),
                    )
                }
            } catch (_: Exception) {
                _state.update { st ->
                    val cur = st.inbox.rewindUndo ?: return@update st
                    st.copy(
                        inbox = st.inbox.copy(
                            rewindUndo = cur.copy(busy = false, error = "Couldn't undo right now."),
                        ),
                    )
                }
            }
        }
    }

    private fun formatWholeOrTwoDecimals(value: Double): String {
        val cents = kotlin.math.round(value * 100.0).toLong()
        val whole = cents / 100L
        val frac = (cents % 100L).let { if (it < 0) -it else it }
        return "$whole.${frac.toString().padStart(2, '0')}"
    }

    private fun formatEpochAsRfc3339(epochMs: Long): String {
        val secTotal = (epochMs / 1_000L).coerceAtLeast(0L)
        val days = secTotal / 86_400L
        val rem = secTotal % 86_400L
        val hour = rem / 3_600L
        val minute = (rem % 3_600L) / 60L
        val second = rem % 60L
        val z = days + 719_468L
        val era = (if (z >= 0) z else z - 146_096L) / 146_097L
        val doe = z - era * 146_097L
        val yoe = (doe - doe / 1_460L + doe / 36_524L - doe / 146_096L) / 365L
        val y = yoe + era * 400L
        val doy = doe - (365L * yoe + yoe / 4L - yoe / 100L)
        val mp = (5L * doy + 2L) / 153L
        val d = doy - (153L * mp + 2L) / 5L + 1L
        val m = mp + (if (mp < 10L) 3L else -9L)
        val year = y + (if (m <= 2L) 1L else 0L)
        return "${year.toString().padStart(4, '0')}-${m.toString().padStart(2, '0')}-${d.toString().padStart(2, '0')}T" +
            "${hour.toString().padStart(2, '0')}:${minute.toString().padStart(2, '0')}:${second.toString().padStart(2, '0')}Z"
    }

    // -------------------------------------------------------------------------
    // Team Work (Groups, Task Detail, Live Sync, Offline Cache, Owner Timezone)
    // -------------------------------------------------------------------------

    private var teamHighlightJob: Job? = null
    private var teamDetailLoadSeq: Long = 0L

    private suspend fun persistTeamCache() {
        val team = _state.value.team
        localStore.saveTeamSnapshot(
            TeamCachedSnapshot(
                generatedAt = team.lastUpdatedAt.orEmpty(),
                groups = team.groups,
                ownerTimezone = team.ownerTimezone,
                recentCapped = team.recentCapped,
                updatedAtMs = nowMs(),
            ),
        )
    }

    fun openTeam(returnTo: AppRoute? = null) {
        _state.update { st ->
            st.copy(
                route = AppRoute.TEAM,
                routeBackParents = updatedBackParents(st.routeBackParents, AppRoute.TEAM, returnTo),
                team = st.team.copy(
                    selectedTask = null,
                    stopAllError = null,
                    deepLinkError = null,
                ),
            )
        }
        refreshTeamGroups()
        val paired = _state.value.paired ?: return
        if (!_state.value.team.ownerTimezoneLoaded) {
            scope.launch { refreshOwnerTimezoneInternal(paired) }
        }
    }

    fun refreshTeamGroups() {
        val paired = _state.value.paired ?: return
        scope.launch {
            refreshTeamGroupsInternal(
                paired = paired,
                activeSessionId = _state.value.activeSessionId.takeIf { it.isNotBlank() },
                silent = false,
            )
        }
    }

    fun toggleShowAllFinishedTeam() {
        _state.update { st ->
            st.copy(team = st.team.copy(showAllFinished = !st.team.showAllFinished))
        }
    }

    fun resetShowAllFinishedTeam() {
        _state.update { st ->
            if (!st.team.showAllFinished) st else st.copy(team = st.team.copy(showAllFinished = false))
        }
    }

    fun selectTeamTask(groupId: String, position: Int) {
        val cleanId = groupId.trim()
        if (cleanId.isEmpty()) return
        val paired = _state.value.paired
        _state.update { st ->
            val currentRoute = st.route
            val nextBack = if (currentRoute != AppRoute.TEAM) {
                updatedBackParents(st.routeBackParents, AppRoute.TEAM, currentRoute)
            } else {
                st.routeBackParents
            }
            val cached = st.team.groups.firstOrNull { it.id == cleanId }
            st.copy(
                route = AppRoute.TEAM,
                routeBackParents = nextBack,
                team = st.team.copy(
                    selectedTask = TeamSelectedTask(groupId = cleanId, position = position.coerceAtLeast(1)),
                    deepLinkError = null,
                    detailLoading = cached == null,
                    detailResponse = null,
                    detailLoadError = null,
                    detailError = null,
                    detailActionNotice = null,
                    detailActionError = null,
                ),
            )
        }
        if (paired != null) {
            scope.launch {
                loadTeamTaskDetailInternal(paired, cleanId, position.coerceAtLeast(1), silent = false)
            }
        }
    }

    fun clearSelectedTeamTask() {
        _state.update { st ->
            st.copy(
                team = st.team.copy(
                    selectedTask = null,
                    detailLoading = false,
                    detailResponse = null,
                    detailLoadError = null,
                    detailError = null,
                    detailActionNotice = null,
                    detailActionError = null,
                ),
            )
        }
    }

    fun jumpToTeamChatGroup(sessionId: String, groupId: String) {
        val cleanSession = sessionId.trim()
        val cleanGroup = groupId.trim()
        if (cleanSession.isEmpty()) return
        highlightTeamGroup(cleanGroup.takeIf { it.isNotEmpty() })
        openSession(cleanSession)
    }

    private fun highlightTeamGroup(groupId: String?) {
        teamHighlightJob?.cancel()
        teamHighlightJob = null
        _state.update { st -> st.copy(team = st.team.copy(highlightedGroupId = groupId)) }
        if (!groupId.isNullOrBlank()) {
            teamHighlightJob = scope.launch {
                delay(2_500L)
                _state.update { st ->
                    if (st.team.highlightedGroupId == groupId) {
                        st.copy(team = st.team.copy(highlightedGroupId = null))
                    } else {
                        st
                    }
                }
            }
        }
    }

    private suspend fun refreshOwnerTimezoneInternal(paired: PairedDeviceState) {
        try {
            val fromMemory = api.getMemoryAboutTimezone(paired.baseUrl, paired.credential)
            if (fromMemory.isNotBlank()) {
                _state.update { st ->
                    st.copy(team = st.team.copy(ownerTimezone = fromMemory, ownerTimezoneLoaded = true))
                }
                persistTeamCache()
                return
            }
            val fromConfig = (_state.value.configControl.document?.config?.get("owner") as? JsonObject)
                ?.get("timezone")?.let { (it as? JsonPrimitive)?.contentOrNull?.trim() }
                ?.takeIf { it.isNotEmpty() }
            _state.update { st ->
                st.copy(
                    team = st.team.copy(
                        ownerTimezone = fromConfig,
                        ownerTimezoneLoaded = true,
                    ),
                )
            }
            persistTeamCache()
        } catch (c: CancellationException) {
            throw c
        } catch (e: AppApiException) {
            if (e.isRevokedOrExpired) {
                handleRevoked()
                return
            }
            if (e.statusCode == 401 || e.statusCode == 403 || e.statusCode == 404) {
                _state.update { st -> st.copy(team = st.team.copy(ownerTimezoneLoaded = true)) }
            }
        } catch (_: Exception) {
            // Keep ownerTimezoneLoaded false so next foreground/refresh retries.
        }
    }

    private suspend fun refreshSessionTeamGroupsInternal(
        paired: PairedDeviceState,
        sessionId: String,
    ) {
        if (sessionId.isBlank()) return
        try {
            val resp = api.listTeamGroups(
                baseUrl = paired.baseUrl,
                credential = paired.credential,
                view = "all",
                sessionId = sessionId,
                limit = TEAM_RECENT_SERVER_LIMIT,
            )
            _state.update { st ->
                val merged = mergeTeamGroups(st.team.groups, resp.groups)
                st.copy(
                    team = st.team.copy(
                        groups = merged,
                        lastUpdatedAt = resp.generatedAt.takeIf { it.isNotBlank() } ?: st.team.lastUpdatedAt,
                        showingCachedOffline = false,
                    ),
                )
            }
            persistTeamCache()
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            // Session team fetch is best-effort enrichment on chat switch.
        }
    }

    private suspend fun refreshTeamGroupsInternal(
        paired: PairedDeviceState,
        activeSessionId: String?,
        silent: Boolean,
    ) {
        if (!silent) {
            _state.update { st ->
                st.copy(team = st.team.copy(loading = true, loadError = null))
            }
        }
        try {
            val (activeResp, recentResp, sessionResp) = supervisorScope {
                val activeDef = async {
                    api.listTeamGroups(paired.baseUrl, paired.credential, view = "active")
                }
                val recentDef = async {
                    api.listTeamGroups(
                        paired.baseUrl,
                        paired.credential,
                        view = "recent",
                        limit = TEAM_RECENT_SERVER_LIMIT,
                    )
                }
                val sessionDef = async {
                    if (!activeSessionId.isNullOrBlank()) {
                        runCatching {
                            api.listTeamGroups(
                                paired.baseUrl,
                                paired.credential,
                                view = "all",
                                sessionId = activeSessionId,
                                limit = TEAM_RECENT_SERVER_LIMIT,
                            )
                        }.getOrNull()
                    } else {
                        null
                    }
                }
                Triple(activeDef.await(), recentDef.await(), sessionDef.await())
            }
            val authoritative = mergeTeamGroups(
                mergeTeamGroups(activeResp.groups, recentResp.groups),
                sessionResp?.groups.orEmpty(),
            )
            val generatedAt = listOf(activeResp.generatedAt, recentResp.generatedAt, sessionResp?.generatedAt.orEmpty())
                .filter { it.isNotBlank() }
                .maxWithOrNull(::compareTeamRfc3339)
                .orEmpty()
            val recentCapped = recentResp.groups.size >= TEAM_RECENT_SERVER_LIMIT
            _state.update { st ->
                val retainedIds = buildSet {
                    st.team.selectedTask?.groupId?.takeIf { it.isNotBlank() }?.let { add(it) }
                    if (!activeSessionId.isNullOrBlank() && sessionResp == null) {
                        st.team.groups.filter { it.sessionId == activeSessionId }.forEach { add(it.id) }
                    }
                }
                val reconciled = reconcileTeamGroups(
                    prev = st.team.groups,
                    authoritative = authoritative,
                    retainedIds = retainedIds,
                )
                st.copy(
                    team = st.team.copy(
                        groups = reconciled,
                        loading = false,
                        loadError = null,
                        deepLinkError = if (!silent) null else st.team.deepLinkError,
                        showingCachedOffline = false,
                        lastUpdatedAt = generatedAt.takeIf { it.isNotBlank() } ?: st.team.lastUpdatedAt,
                        recentCapped = recentCapped,
                    ),
                )
            }
            persistTeamCache()
        } catch (c: CancellationException) {
            throw c
        } catch (e: AppApiException) {
            if (e.isRevokedOrExpired) {
                handleRevoked()
                return
            }
            val cached = localStore.loadTeamSnapshot()
            _state.update { st ->
                val fallbackGroups = if (st.team.groups.isEmpty() && cached != null) {
                    sortTeamGroups(cached.groups)
                } else {
                    st.team.groups
                }
                st.copy(
                    team = st.team.copy(
                        groups = fallbackGroups,
                        loading = false,
                        loadError = e.message.ifBlank { "Couldn't load the work" },
                        showingCachedOffline = false,
                        lastUpdatedAt = st.team.lastUpdatedAt ?: cached?.generatedAt?.takeIf { it.isNotBlank() },
                        ownerTimezone = st.team.ownerTimezone ?: cached?.ownerTimezone,
                    ),
                )
            }
        } catch (e: Exception) {
            val cached = localStore.loadTeamSnapshot()
            _state.update { st ->
                val fallbackGroups = if (st.team.groups.isEmpty() && cached != null) {
                    sortTeamGroups(cached.groups)
                } else {
                    st.team.groups
                }
                st.copy(
                    team = st.team.copy(
                        groups = fallbackGroups,
                        loading = false,
                        loadError = if (fallbackGroups.isEmpty()) e.message ?: "Offline" else null,
                        showingCachedOffline = fallbackGroups.isNotEmpty() || cached != null,
                        lastUpdatedAt = st.team.lastUpdatedAt ?: cached?.generatedAt?.takeIf { it.isNotBlank() },
                        ownerTimezone = st.team.ownerTimezone ?: cached?.ownerTimezone,
                    ),
                )
            }
        }
    }

    private suspend fun loadTeamTaskDetailInternal(
        paired: PairedDeviceState,
        groupId: String,
        position: Int,
        silent: Boolean,
    ) {
        val seq = ++teamDetailLoadSeq
        var resolvedGroup = _state.value.team.groups.firstOrNull { it.id == groupId }
        if (resolvedGroup == null) {
            if (!silent) {
                _state.update { st ->
                    st.copy(team = st.team.copy(detailLoading = true, detailLoadError = null, detailError = null))
                }
            }
            try {
                resolvedGroup = api.getTeamGroup(paired.baseUrl, paired.credential, groupId)
                if (seq != teamDetailLoadSeq) return
                _state.update { st ->
                    st.copy(team = st.team.copy(groups = mergeTeamGroup(st.team.groups, resolvedGroup)))
                }
                persistTeamCache()
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                if (seq != teamDetailLoadSeq) return
                _state.update { st ->
                    st.copy(
                        team = st.team.copy(
                            detailLoading = false,
                            detailLoadError = formatTeamActionError(e),
                        ),
                    )
                }
                return
            }
        }
        val targetTask = resolvedGroup.tasks.firstOrNull { it.position == position }
            ?: resolvedGroup.tasks.firstOrNull()
        val childId = targetTask?.childId.orEmpty()
        if (childId.isBlank()) {
            if (seq != teamDetailLoadSeq) return
            _state.update { st ->
                st.copy(team = st.team.copy(detailLoading = false, detailResponse = null, detailError = null))
            }
            return
        }
        try {
            val detail = api.getTeamTaskDetail(paired.baseUrl, paired.credential, childId, limit = 200)
            if (seq != teamDetailLoadSeq) return
            _state.update { st ->
                st.copy(
                    team = st.team.copy(
                        detailLoading = false,
                        detailResponse = detail,
                        detailError = null,
                    ),
                )
            }
        } catch (c: CancellationException) {
            throw c
        } catch (e: Exception) {
            if (seq != teamDetailLoadSeq) return
            _state.update { st ->
                st.copy(
                    team = st.team.copy(
                        detailLoading = false,
                        detailError = formatTeamActionError(e),
                    ),
                )
            }
        }
    }

    private suspend fun openTeamDeepLinkInternal(
        paired: PairedDeviceState,
        deepLink: PendingDeepLink,
    ) {
        val parsed = parseTeamGroupDeepLink(deepLink.refId)
        _state.update { st ->
            st.copy(
                route = AppRoute.TEAM,
                routeBackParents = updatedBackParents(st.routeBackParents, AppRoute.TEAM, null),
                team = st.team.copy(selectedTask = null, stopAllError = null, deepLinkError = null),
            )
        }
        if (!_state.value.team.ownerTimezoneLoaded) {
            refreshOwnerTimezoneInternal(paired)
        }
        if (parsed == null) {
            refreshTeamGroupsInternal(paired, activeSessionId = _state.value.activeSessionId.takeIf { it.isNotBlank() }, silent = false)
            return
        }
        val (rawId, explicitPos) = parsed
        var matched = findTeamGroupByDeepLinkId(_state.value.team.groups, rawId)
        var fetchApiError: AppApiException? = null
        var fetchNetworkError: Exception? = null
        if (matched == null) {
            try {
                matched = api.getTeamGroup(paired.baseUrl, paired.credential, rawId)
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    handleRevoked()
                    return
                }
                fetchApiError = e
            } catch (e: Exception) {
                fetchNetworkError = e
            }
            if (matched != null) {
                val found = matched
                _state.update { st ->
                    st.copy(team = st.team.copy(groups = mergeTeamGroup(st.team.groups, found)))
                }
                persistTeamCache()
            } else {
                refreshTeamGroupsInternal(paired, activeSessionId = _state.value.activeSessionId.takeIf { it.isNotBlank() }, silent = false)
                matched = findTeamGroupByDeepLinkId(_state.value.team.groups, rawId)
            }
        } else {
            scope.launch {
                refreshTeamGroupsInternal(paired, activeSessionId = _state.value.activeSessionId.takeIf { it.isNotBlank() }, silent = true)
            }
        }
        if (matched != null) {
            val targetPos = explicitPos
                ?: matched.tasks.firstOrNull { it.childId == rawId || it.question?.tokenId == rawId || it.approval?.tokenId == rawId }?.position
                ?: matched.tasks.firstOrNull { it.changes.state == "ready" }?.position
                ?: matched.tasks.firstOrNull { it.question != null || it.approval != null }?.position
                ?: matched.tasks.firstOrNull()?.position
                ?: 1
            highlightTeamGroup(matched.id)
            selectTeamTask(matched.id, targetPos)
        } else {
            val errorText = when {
                fetchApiError != null && (fetchApiError.statusCode == 401 || fetchApiError.statusCode == 403) ->
                    "You don't have permission to open that work."
                fetchApiError != null && fetchApiError.statusCode == 404 ->
                    "This work is no longer available."
                fetchApiError != null ->
                    formatTeamActionError(fetchApiError).userMessage
                fetchNetworkError != null ->
                    "Couldn't load that work while offline."
                else ->
                    "This work is no longer available."
            }
            _state.update { st ->
                st.copy(team = st.team.copy(deepLinkError = errorText))
            }
        }
    }

    private fun findTeamGroupByDeepLinkId(groups: List<TeamGroup>, id: String): TeamGroup? {
        val clean = id.trim()
        if (clean.isEmpty()) return null
        groups.firstOrNull { it.id == clean }?.let { return it }
        groups.firstOrNull { it.id == "child:$clean" }?.let { return it }
        groups.firstOrNull { g ->
            g.tasks.any { t ->
                t.childId == clean || t.question?.tokenId == clean || t.approval?.tokenId == clean
            }
        }?.let { return it }
        return null
    }

    private fun isStaffUnavailableException(e: Throwable): Boolean {
        if (e !is AppApiException) return false
        val code = e.errorCode.trim().lowercase()
        return code == "staff_unavailable" ||
            code == "operation_not_exposed" ||
            code == "operation_not_found" ||
            e.statusCode == 503 ||
            e.statusCode == 403
    }

    private fun runTeamAction(
        busyKey: String,
        groupId: String,
        detailNotice: String? = null,
        block: suspend () -> Unit,
    ) {
        if (_state.value.team.busyActionKey != null) return
        val paired = _state.value.paired ?: return
        scope.launch {
            _state.update { st ->
                st.copy(
                    team = st.team.copy(
                        busyActionKey = busyKey,
                        actionErrorsByGroup = st.team.actionErrorsByGroup - groupId,
                        detailActionError = null,
                        detailActionNotice = null,
                    ),
                )
            }
            try {
                block()
                if (!detailNotice.isNullOrBlank()) {
                    _state.update { st ->
                        st.copy(team = st.team.copy(detailActionNotice = detailNotice))
                    }
                }
                refreshTeamGroupsInternal(
                    paired = paired,
                    activeSessionId = _state.value.activeSessionId.takeIf { it.isNotBlank() },
                    silent = true,
                )
                val sel = _state.value.team.selectedTask
                if (sel != null && sel.groupId == groupId) {
                    loadTeamTaskDetailInternal(paired, sel.groupId, sel.position, silent = true)
                }
                inboxRefresher.trigger()
                sessionInboxRefresher.trigger()
                sessionsRefresher.trigger()
            } catch (c: CancellationException) {
                throw c
            } catch (_: dev.aura.mobile.security.BiometricCancelledException) {
                // User cancelled biometric confirmation cleanly.
            } catch (e: Exception) {
                val formatted = formatTeamActionError(e)
                _state.update { st ->
                    st.copy(
                        team = st.team.copy(
                            actionErrorsByGroup = st.team.actionErrorsByGroup + (groupId to formatted),
                            detailActionError = if (st.team.selectedTask?.groupId == groupId) formatted else st.team.detailActionError,
                        ),
                    )
                }
            } finally {
                _state.update { st ->
                    if (st.team.busyActionKey == busyKey) {
                        st.copy(team = st.team.copy(busyActionKey = null))
                    } else {
                        st
                    }
                }
            }
        }
    }

    fun stopTeamGroup(group: TeamGroup) {
        val ops = operationCoordinator ?: return
        val sessionId = group.sessionId.takeIf { it.isNotBlank() }
        runTeamAction(busyKey = "stop:${group.id}", groupId = group.id, detailNotice = "Stopped.") {
            val synthChildId = extractChildIdFromSyntheticGroup(group.id)
            if (synthChildId != null) {
                try {
                    ops.execute(
                        operationId = "staff.cancel",
                        input = buildJsonObject { put("child_id", synthChildId) },
                        sessionId = sessionId,
                    )
                } catch (e: Exception) {
                    if (!isStaffUnavailableException(e)) throw e
                    ops.execute(
                        operationId = "children.cancel",
                        input = buildJsonObject { put("id", synthChildId) },
                        sessionId = sessionId,
                    )
                }
            } else {
                ops.execute(
                    operationId = "staff.cancel",
                    input = buildJsonObject { put("group_id", group.id) },
                    sessionId = sessionId,
                )
            }
        }
    }

    fun stopTeamTask(group: TeamGroup, task: TeamTask) {
        if (task.childId.isBlank()) {
            stopTeamGroup(group)
            return
        }
        val ops = operationCoordinator ?: return
        val sessionId = group.sessionId.takeIf { it.isNotBlank() }
        runTeamAction(busyKey = "stop:${group.id}", groupId = group.id, detailNotice = "Stopped.") {
            try {
                ops.execute(
                    operationId = "staff.cancel",
                    input = buildJsonObject { put("child_id", task.childId) },
                    sessionId = sessionId,
                )
            } catch (e: Exception) {
                if (extractChildIdFromSyntheticGroup(group.id) == null || !isStaffUnavailableException(e)) throw e
                ops.execute(
                    operationId = "children.cancel",
                    input = buildJsonObject { put("id", task.childId) },
                    sessionId = sessionId,
                )
            }
        }
    }

    fun stopAllTeamWork(sessionId: String? = null) {
        val ops = operationCoordinator ?: return
        val paired = _state.value.paired ?: return
        if (_state.value.team.stoppingAll) return
        scope.launch {
            _state.update { st ->
                st.copy(team = st.team.copy(stoppingAll = true, stopAllError = null))
            }
            try {
                if (!sessionId.isNullOrBlank()) {
                    ops.execute(
                        operationId = "staff.cancel",
                        input = buildJsonObject { put("all", true) },
                        sessionId = sessionId,
                    )
                } else {
                    ops.execute(
                        operationId = "staff.cancel",
                        input = buildJsonObject {
                            put("all", true)
                            put("everywhere", true)
                        },
                    )
                }
                refreshTeamGroupsInternal(
                    paired = paired,
                    activeSessionId = _state.value.activeSessionId.takeIf { it.isNotBlank() },
                    silent = true,
                )
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                _state.update { st ->
                    st.copy(team = st.team.copy(stopAllError = formatTeamActionError(e)))
                }
            } finally {
                _state.update { st ->
                    st.copy(team = st.team.copy(stoppingAll = false))
                }
            }
        }
    }

    fun finishTeamGroup(group: TeamGroup) {
        val ops = operationCoordinator ?: return
        val sessionId = group.sessionId.takeIf { it.isNotBlank() }
        runTeamAction(busyKey = "finish:${group.id}", groupId = group.id, detailNotice = "Finishing now.") {
            ops.execute(
                operationId = "staff.finish",
                input = buildJsonObject { put("group_id", group.id) },
                sessionId = sessionId,
            )
        }
    }

    fun extendTeamGroup(group: TeamGroup, amountMicros: Long = DEFAULT_TEAM_EXTEND_MICROS) {
        val ops = operationCoordinator ?: return
        val sessionId = group.sessionId.takeIf { it.isNotBlank() }
        runTeamAction(busyKey = "extend:${group.id}", groupId = group.id, detailNotice = "Allowed $1 more.") {
            ops.execute(
                operationId = "staff.extend",
                input = buildJsonObject {
                    put("group_id", group.id)
                    put("amount_micros", amountMicros)
                },
                sessionId = sessionId,
            )
        }
    }

    fun retryTeamGroup(group: TeamGroup, positions: List<Int>? = null) {
        val ops = operationCoordinator ?: return
        val sessionId = group.sessionId.takeIf { it.isNotBlank() }
        runTeamAction(busyKey = "retry:${group.id}", groupId = group.id, detailNotice = "Started again.") {
            val input = buildJsonObject {
                put("group_id", group.id)
                if (!positions.isNullOrEmpty()) {
                    put("positions", buildJsonArray { positions.forEach { add(JsonPrimitive(it)) } })
                }
            }
            ops.execute(
                operationId = "staff.retry",
                input = input,
                sessionId = sessionId,
            )
        }
    }

    fun messageTeamTask(group: TeamGroup, childId: String, message: String, interrupt: Boolean) {
        val clean = message.trim()
        if (childId.isBlank() || clean.isEmpty()) return
        val ops = operationCoordinator ?: return
        val sessionId = group.sessionId.takeIf { it.isNotBlank() }
        runTeamAction(
            busyKey = "message:$childId",
            groupId = group.id,
            detailNotice = if (interrupt) "Interrupted with your note." else "Sent your note.",
        ) {
            ops.execute(
                operationId = "staff.message",
                input = buildJsonObject {
                    put("child_id", childId)
                    put("message", clean)
                    put("interrupt", interrupt)
                    put("background", true)
                },
                sessionId = sessionId,
            )
            _state.update { st ->
                val nextSeq = (st.team.followUpSentSeqByChild[childId] ?: 0) + 1
                st.copy(
                    team = st.team.copy(
                        followUpSentSeqByChild = st.team.followUpSentSeqByChild + (childId to nextSeq),
                    ),
                )
            }
        }
    }

    fun answerTeamQuestion(group: TeamGroup, tokenId: String, answer: String) {
        val clean = answer.trim()
        if (tokenId.isBlank() || clean.isEmpty()) return
        val paired = _state.value.paired ?: return
        runTeamAction(busyKey = "answer:$tokenId", groupId = group.id, detailNotice = "Answer sent.") {
            api.answerClarification(
                baseUrl = paired.baseUrl,
                credential = paired.credential,
                tokenId = tokenId,
                request = AnswerClarificationRequest(status = "free_text", freeText = clean),
            )
            _state.update { st ->
                val nextSeq = (st.team.questionAnswerSeqByToken[tokenId] ?: 0) + 1
                st.copy(
                    team = st.team.copy(
                        questionAnswerSeqByToken = st.team.questionAnswerSeqByToken + (tokenId to nextSeq),
                    ),
                )
            }
        }
    }

    fun resolveTeamApproval(group: TeamGroup, tokenId: String, action: String) {
        if (tokenId.isBlank()) return
        val paired = _state.value.paired ?: return
        val canDecide = _state.value.hasApprovalsCapability && !_state.value.inbox.noApprovalsPermission
        if (!canDecide) {
            val err = FormattedTeamActionError(
                userMessage = InboxCopy.DECIDE_ON_COMPUTER,
                rawDetail = "capability_denied: approvals",
            )
            _state.update { st ->
                st.copy(
                    team = st.team.copy(
                        actionErrorsByGroup = st.team.actionErrorsByGroup + (group.id to err),
                        detailActionError = if (st.team.selectedTask?.groupId == group.id) err else st.team.detailActionError,
                    ),
                )
            }
            return
        }
        val existingCard = _state.value.approvals.firstOrNull { it.tokenId == tokenId }
        if (action != "reject" && (existingCard == null || existingCard.fullViewRequired)) {
            inspectApproval(tokenId)
            return
        }
        runTeamAction(busyKey = "approval:$tokenId:$action", groupId = group.id) {
            val card = existingCard ?: api.getApproval(paired.baseUrl, paired.credential, tokenId)
            if (action == "reject") {
                approvalCoordinator.reject(card = card)
            } else {
                approvalCoordinator.approve(card = card, action = action)
            }
        }
    }

    fun mergeTeamChanges(group: TeamGroup, childId: String, strategy: String = "squash") {
        if (childId.isBlank()) return
        val canDecide = _state.value.hasApprovalsCapability && !_state.value.inbox.noApprovalsPermission
        if (!canDecide) {
            val err = FormattedTeamActionError(
                userMessage = InboxCopy.DECIDE_ON_COMPUTER,
                rawDetail = "capability_denied: approvals",
            )
            _state.update { st ->
                st.copy(
                    team = st.team.copy(
                        actionErrorsByGroup = st.team.actionErrorsByGroup + (group.id to err),
                        detailActionError = if (st.team.selectedTask?.groupId == group.id) err else st.team.detailActionError,
                    ),
                )
            }
            return
        }
        val ops = operationCoordinator ?: return
        val sessionId = group.sessionId.takeIf { it.isNotBlank() }
        val cleanStrategy = strategy.trim().ifBlank { "squash" }
        val safeSubtitle = sanitizeTeamText(group.title, 120).ifBlank { "Apply changes to your project" }
        runTeamAction(
            busyKey = "merge:$childId",
            groupId = group.id,
            detailNotice = "Changes applied to your project.",
        ) {
            executeUnlockedInboxOperation(
                ops = ops,
                operationId = "children.merge",
                input = buildJsonObject {
                    put("id", childId)
                    put("strategy", cleanStrategy)
                    put("cleanup", true)
                },
                sessionId = sessionId,
                promptTitle = "Use these changes?",
                promptSubtitle = safeSubtitle,
            )
        }
    }

    fun discardTeamChanges(group: TeamGroup, childId: String) {
        if (childId.isBlank()) return
        val canDecide = _state.value.hasApprovalsCapability && !_state.value.inbox.noApprovalsPermission
        if (!canDecide) {
            val err = FormattedTeamActionError(
                userMessage = InboxCopy.DECIDE_ON_COMPUTER,
                rawDetail = "capability_denied: approvals",
            )
            _state.update { st ->
                st.copy(
                    team = st.team.copy(
                        actionErrorsByGroup = st.team.actionErrorsByGroup + (group.id to err),
                        detailActionError = if (st.team.selectedTask?.groupId == group.id) err else st.team.detailActionError,
                    ),
                )
            }
            return
        }
        val ops = operationCoordinator ?: return
        val sessionId = group.sessionId.takeIf { it.isNotBlank() }
        val safeSubtitle = sanitizeTeamText(group.title, 120).ifBlank { "Discard separate copy changes" }
        runTeamAction(
            busyKey = "discard:$childId",
            groupId = group.id,
            detailNotice = "Changes thrown away.",
        ) {
            executeUnlockedInboxOperation(
                ops = ops,
                operationId = "children.discard",
                input = buildJsonObject {
                    put("id", childId)
                    put("force", true)
                },
                sessionId = sessionId,
                promptTitle = "Throw away changes?",
                promptSubtitle = safeSubtitle,
            )
        }
    }

    fun inspectTeamChanges(group: TeamGroup, task: TeamTask) {
        val childId = task.childId.trim()
        if (childId.isEmpty()) return
        val ops = operationCoordinator ?: return
        val safeTitle = sanitizeTeamText(task.title, 160).ifBlank { sanitizeTeamText(group.title, 200) }.ifBlank { "Changes preview" }
        _state.update { st ->
            st.copy(
                team = st.team.copy(
                    diffSheet = TeamDiffSheetState(
                        childId = childId,
                        title = safeTitle,
                        loading = true,
                    ),
                ),
            )
        }
        scope.launch {
            try {
                val outcome = ops.execute(
                    operationId = "children.diff",
                    input = buildJsonObject {
                        put("id", childId)
                        put("max_bytes", 65_536)
                    },
                    sessionId = group.sessionId.takeIf { it.isNotBlank() },
                )
                val data = (outcome as? OperationExecuteOutcome.Completed)?.result?.data
                val parsed = data?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<ChildDiffOutput>(it) }.getOrNull()
                }
                _state.update { st ->
                    val cur = st.team.diffSheet ?: return@update st
                    if (cur.childId != childId) return@update st
                    st.copy(
                        team = st.team.copy(
                            diffSheet = cur.copy(
                                loading = false,
                                diff = parsed,
                                error = if (parsed == null) "Couldn't read the changes." else null,
                            ),
                        ),
                    )
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                val formatted = formatTeamActionError(e)
                _state.update { st ->
                    val cur = st.team.diffSheet ?: return@update st
                    if (cur.childId != childId) return@update st
                    st.copy(
                        team = st.team.copy(
                            diffSheet = cur.copy(loading = false, error = formatted.userMessage),
                        ),
                    )
                }
            }
        }
    }

    fun dismissTeamDiffSheet() {
        _state.update { st -> st.copy(team = st.team.copy(diffSheet = null)) }
    }

    fun readPrivateTeamTask(group: TeamGroup, task: TeamTask) {
        if (task.childId.isBlank()) {
            selectTeamTask(group.id, task.position)
            return
        }
        val paired = _state.value.paired ?: return
        runTeamAction(busyKey = "read:${task.childId}", groupId = group.id) {
            val detail = api.getTeamTaskDetail(paired.baseUrl, paired.credential, task.childId, limit = 50)
            val text = sanitizeTeamMultiline(
                detail.output.takeIf { it.isNotBlank() }
                    ?: task.preview.takeIf { it.isNotBlank() }
                    ?: "No output saved.",
                16_000,
            )
            _state.update { st ->
                st.copy(
                    team = st.team.copy(
                        inlinePrivateOutputs = st.team.inlinePrivateOutputs + (
                            group.id to TeamInlinePrivateOutput(
                                groupId = group.id,
                                title = sanitizeTeamText(task.title, 160),
                                output = text,
                            )
                        ),
                    ),
                )
            }
        }
    }

    fun closeInlinePrivateOutput(groupId: String) {
        _state.update { st ->
            st.copy(
                team = st.team.copy(
                    inlinePrivateOutputs = st.team.inlinePrivateOutputs - groupId,
                ),
            )
        }
    }
}
