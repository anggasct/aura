package dev.aura.mobile.ui.state

import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairPollOutcome
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.PendingPairingRequest
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.domain.VerifiedPairingServer
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.network.RealtimeEvent
import dev.aura.mobile.protocol.AnswerClarificationRequest
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ApprovalSettledPayload
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.BinaryAudioFrame
import dev.aura.mobile.protocol.CanvasActionRequest
import dev.aura.mobile.protocol.CanvasPanel
import dev.aura.mobile.protocol.CanvasPanelDismissedPayload
import dev.aura.mobile.protocol.CanvasPanelUpsertedPayload
import dev.aura.mobile.protocol.ClarificationAnswerEntry
import dev.aura.mobile.protocol.ClarificationSettledPayload
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.FileAttachmentRef
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.NativeSessionId
import dev.aura.mobile.protocol.PersonaSummary
import dev.aura.mobile.protocol.PushRegistrationRequest
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.SessionUpdatedPayload
import dev.aura.mobile.protocol.TranscriptPayload
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.protocol.asStringOrNull
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.OutboxMessage
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.decodeFromJsonElement

enum class AppRoute {
    LOADING,
    ONBOARDING,
    SIGNED_OUT_REVOKED,
    CHAT,
    INBOX,
    VOICE,
    SETTINGS,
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

data class AuraUiState(
    val route: AppRoute = AppRoute.LOADING,
    val appLocked: Boolean = false,
    val paired: PairedDeviceState? = null,
    val connectionState: RealtimeConnectionState = RealtimeConnectionState.DISCONNECTED,
    val palette: AuraPalette = AuraPalette.MONOCHROME,
    val themeMode: AuraThemeMode = AuraThemeMode.SYSTEM,

    val activePersona: String = "main",
    val personas: List<PersonaSummary> = emptyList(),
    val recentPersonaIds: List<String> = emptyList(),
    val activeSessionId: String = "",
    val activeSessionOrigin: String = "app",
    val activeSessionTainted: Boolean = false,
    val deliveryMode: String = "queue",
    val turnRunning: Boolean = false,
    val streamingBuffer: String = "",
    val activeToolSteps: List<ActiveToolActivity> = emptyList(),

    val sessions: List<SessionSummary> = emptyList(),
    val events: List<TurnEvent> = emptyList(),
    val outbox: List<OutboxMessage> = emptyList(),
    val pendingAttachments: List<PendingAttachment> = emptyList(),
    val attachmentPreviews: Map<String, ByteArray> = emptyMap(),
    val downloadingArtifactIds: Set<String> = emptySet(),

    val approvals: List<ApprovalCardView> = emptyList(),
    val clarifications: List<ClarificationView> = emptyList(),
    val inspectingApproval: ApprovalCardView? = null,
    val approvalBusy: Boolean = false,

    val canvasPanels: List<CanvasPanel> = emptyList(),
    val inspectingCanvasPanelId: String? = null,
    val canvasBusyPanelId: String? = null,

    val onboardingStep: Int = 1,
    val verifiedServer: VerifiedPairingServer? = null,
    val pendingPairing: PendingPairingRequest? = null,
    val onboardingBusy: Boolean = false,
    val onboardingError: String? = null,

    val voiceMuted: Boolean = false,
    val voiceTranscriptUser: String = "",
    val voiceTranscriptAura: String = "",

    val toastMessage: String? = null,
) {
    val openApprovalsCount: Int
        get() = approvals.count { it.state == "opening" || it.state == "pending" }

    val isReadOnlyCrossChannel: Boolean
        get() = activeSessionOrigin.isNotBlank() && activeSessionOrigin != "app"

    val activePersonaSummary: PersonaSummary?
        get() = personas.firstOrNull { it.id.equals(activePersona, ignoreCase = true) }

    val activePersonaDisplayName: String
        get() = activePersonaSummary?.displayName() ?: defaultPersonaDisplayName(activePersona)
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
    private val deviceNameProvider: () -> String = { "Android Device" },
    private val platformName: String = "android",
    private val onOutboundAudioFrame: (BinaryAudioFrame) -> Unit = {},
) {
    private val _state = MutableStateFlow(AuraUiState())
    val state: StateFlow<AuraUiState> = _state.asStateFlow()
    private var hasServerPersonas: Boolean = false

    init {
        scope.launch {
            realtime.state.collect { conn ->
                _state.update { it.copy(connectionState = conn) }
            }
        }
        scope.launch {
            realtime.events.collect { ev -> handleRealtimeEvent(ev) }
        }
    }

    fun start(deepLinkPairUri: String? = null) {
        scope.launch {
            val paired = credentialStore.load()
            if (paired == null) {
                _state.update {
                    it.copy(
                        route = AppRoute.ONBOARDING,
                        onboardingStep = 1,
                        paired = null,
                    )
                }
                if (!deepLinkPairUri.isNullOrBlank()) {
                    verifyPairingUri(deepLinkPairUri)
                }
                return@launch
            }

            val cachedSessions = localStore.listSessions()
            val firstSession = cachedSessions.firstOrNull()
            val activePersonaId = firstSession?.agentId?.ifBlank { "main" } ?: "main"
            val activeId = firstSession?.id ?: NativeSessionId.generate(activePersonaId)
            val cachedEvents = localStore.listEvents(activeId)
            val cachedOutbox = localStore.listOutboxForSession(activeId)
            val cachedApprovals = localStore.listApprovals()
            val cachedClarifications = localStore.listClarifications()
            val fallbackPersonas = synthesizeFallbackPersonas(cachedSessions, activePersonaId)

            _state.update {
                it.copy(
                    route = AppRoute.CHAT,
                    appLocked = paired.appLockEnabled,
                    paired = paired,
                    palette = paired.palette,
                    themeMode = paired.themeMode,
                    activePersona = activePersonaId,
                    personas = it.personas.ifEmpty { fallbackPersonas },
                    activeSessionId = activeId,
                    activeSessionOrigin = firstSession?.origin?.ifBlank { "app" } ?: "app",
                    activeSessionTainted = firstSession?.tainted ?: false,
                    deliveryMode = firstSession?.deliveryMode ?: "queue",
                    sessions = cachedSessions,
                    events = cachedEvents,
                    outbox = cachedOutbox,
                    approvals = cachedApprovals,
                    clarifications = cachedClarifications,
                )
            }

            connectAndSync(paired)
        }
    }

    fun unlockAppLock() {
        _state.update { it.copy(appLocked = false) }
    }

    fun navigate(route: AppRoute) {
        _state.update { it.copy(route = route) }
    }

    fun clearToast() {
        _state.update { it.copy(toastMessage = null) }
    }

    fun showToast(message: String) {
        _state.update { it.copy(toastMessage = message) }
    }

    fun verifyPairingUri(rawUri: String) {
        scope.launch {
            _state.update { it.copy(onboardingBusy = true, onboardingError = null) }
            try {
                val verified = pairingCoordinator.verifyServerFromUri(rawUri)
                _state.update {
                    it.copy(
                        verifiedServer = verified,
                        onboardingBusy = false,
                        onboardingError = null,
                    )
                }
                redeemAndPoll(verified)
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        onboardingBusy = false,
                        onboardingError = e.message ?: "Failed to verify pairing URI",
                    )
                }
            }
        }
    }

    private fun redeemAndPoll(verified: VerifiedPairingServer) {
        scope.launch {
            _state.update { it.copy(onboardingBusy = true, onboardingError = null) }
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
                    )
                }
                when (val outcome = pairingCoordinator.pollUntilSettled(pending)) {
                    is PairPollOutcome.Approved -> {
                        _state.update {
                            it.copy(
                                paired = outcome.state,
                                onboardingStep = 3,
                                onboardingError = null,
                            )
                        }
                    }
                    PairPollOutcome.Rejected -> {
                        _state.update {
                            it.copy(
                                onboardingStep = 1,
                                onboardingError = "Pairing was rejected by owner",
                            )
                        }
                    }
                    PairPollOutcome.Expired, PairPollOutcome.Pending -> {
                        _state.update {
                            it.copy(
                                onboardingStep = 1,
                                onboardingError = "Pairing request expired",
                            )
                        }
                    }
                }
            } catch (e: Exception) {
                _state.update {
                    it.copy(
                        onboardingStep = 1,
                        onboardingBusy = false,
                        onboardingError = e.message ?: "Pairing failed",
                    )
                }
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
            )
        }
        connectAndSync(paired)
    }

    fun switchPersona(agentId: String) {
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
                events = emptyList(),
                outbox = emptyList(),
                streamingBuffer = "",
                activeToolSteps = emptyList(),
                turnRunning = false,
                toastMessage = "Persona: $displayName",
            )
        }
    }

    fun newSession() {
        switchPersona(_state.value.activePersona)
    }

    fun openSession(session: SessionSummary) {
        scope.launch {
            val cached = localStore.listEvents(session.id)
            val queued = localStore.listOutboxForSession(session.id)
            _state.update {
                it.copy(
                    route = AppRoute.CHAT,
                    activeSessionId = session.id,
                    activePersona = session.agentId.ifBlank { "main" },
                    activeSessionOrigin = session.origin.ifBlank { "app" },
                    activeSessionTainted = session.tainted,
                    deliveryMode = session.deliveryMode.ifBlank { "queue" },
                    events = cached,
                    outbox = queued,
                    streamingBuffer = "",
                    activeToolSteps = emptyList(),
                )
            }
            refreshSessionEvents(session.id)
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
                _state.update {
                    it.copy(
                        activeSessionId = forked.sessionId,
                        activeSessionOrigin = "app",
                        activeSessionTainted = forked.tainted,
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
        val attachments = _state.value.pendingAttachments
        if (clean.isEmpty() && attachments.isEmpty()) return
        val sessionId = _state.value.activeSessionId.ifBlank { NativeSessionId.generate(_state.value.activePersona) }

        scope.launch {
            outboxCoordinator.enqueue(
                sessionId = sessionId,
                text = clean,
                attachmentIds = attachments.map { it.artifactId },
            )
            val isOnline = _state.value.connectionState != RealtimeConnectionState.DISCONNECTED
            _state.update {
                it.copy(
                    activeSessionId = sessionId,
                    pendingAttachments = emptyList(),
                    outbox = localStore.listOutboxForSession(sessionId),
                    turnRunning = isOnline || it.turnRunning,
                    streamingBuffer = if (isOnline) "" else it.streamingBuffer,
                    activeToolSteps = if (isOnline) emptyList() else it.activeToolSteps,
                )
            }
            flushOutboxSafe()
        }
    }

    fun uploadAttachment(filename: String, mimeType: String, bytes: ByteArray) {
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            val sessionId = _state.value.activeSessionId.ifBlank { NativeSessionId.generate(_state.value.activePersona) }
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
                _state.update {
                    it.copy(
                        activeSessionId = sessionId,
                        pendingAttachments = it.pendingAttachments + PendingAttachment(
                            artifactId = resp.primaryArtifactId,
                            filename = filename,
                            kind = resp.kind,
                        ),
                        toastMessage = "Attached $filename",
                    )
                }
            } catch (e: Exception) {
                showToast(e.message ?: "Attachment upload failed")
            }
        }
    }

    fun removePendingAttachment(artifactId: String) {
        _state.update { st ->
            st.copy(pendingAttachments = st.pendingAttachments.filterNot { it.artifactId == artifactId })
        }
    }

    fun setDeliveryMode(mode: String) {
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            val sessionId = _state.value.activeSessionId
            if (sessionId.isBlank()) return@launch
            try {
                val resp = api.setDeliveryMode(paired.baseUrl, paired.credential, sessionId, mode)
                _state.update {
                    it.copy(
                        deliveryMode = resp.effectiveMode,
                        toastMessage = "Mode: ${resp.effectiveMode}",
                    )
                }
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to update mode")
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
                _state.update { it.copy(turnRunning = false, toastMessage = "Turn stopped") }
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
            if (existing != null) {
                _state.update { it.copy(inspectingApproval = existing) }
            }
            try {
                val full = approvalCoordinator.loadDetail(tokenId)
                _state.update {
                    it.copy(
                        inspectingApproval = full,
                        approvals = localStore.listApprovals(),
                    )
                }
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to load approval arguments")
            }
        }
    }

    fun dismissApprovalSheet() {
        _state.update { it.copy(inspectingApproval = null, approvalBusy = false) }
    }

    fun openCanvasPanel(panelId: String? = null) {
        _state.update { st ->
            val targetId = panelId?.takeIf { id -> st.canvasPanels.any { it.id == id } }
                ?: panelsForSession(st.canvasPanels, st.activeSessionId).firstOrNull()?.id
                ?: st.canvasPanels.firstOrNull()?.id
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
                    val isCurrent = resp.sessionId.isNotBlank() && resp.sessionId == st.activeSessionId
                    st.copy(
                        canvasPanels = nextPanels,
                        canvasBusyPanelId = if (st.canvasBusyPanelId == panelId) null else st.canvasBusyPanelId,
                        inspectingCanvasPanelId = null,
                        turnRunning = if (resp.submittedTurn && isCurrent) true else st.turnRunning,
                        toastMessage = if (resp.submittedTurn) "Action sent to Aura" else "Action completed",
                    )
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
        scope.launch {
            _state.update { it.copy(approvalBusy = true) }
            try {
                approvalCoordinator.approve(card, action)
                _state.update {
                    it.copy(
                        inspectingApproval = null,
                        approvalBusy = false,
                        approvals = localStore.listApprovals(),
                        toastMessage = "Approved and synced across surfaces",
                    )
                }
            } catch (e: Exception) {
                _state.update { it.copy(approvalBusy = false) }
                showToast(e.message ?: "Approval failed")
            }
        }
    }

    fun rejectInspecting() {
        val card = _state.value.inspectingApproval ?: return
        scope.launch {
            _state.update { it.copy(approvalBusy = true) }
            try {
                approvalCoordinator.reject(card)
                _state.update {
                    it.copy(
                        inspectingApproval = null,
                        approvalBusy = false,
                        approvals = localStore.listApprovals(),
                        toastMessage = "Rejected",
                    )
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
        if (artifactId.isBlank() || _state.value.attachmentPreviews.containsKey(artifactId)) return
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            runCatching {
                val bytes = api.downloadAttachment(paired.baseUrl, paired.credential, artifactId)
                _state.update { st ->
                    val next = LinkedHashMap<String, ByteArray>(st.attachmentPreviews)
                    if (next.size >= 24) {
                        val oldest = next.keys.firstOrNull()
                        if (oldest != null) next.remove(oldest)
                    }
                    next[artifactId] = bytes
                    st.copy(attachmentPreviews = next)
                }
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
        scope.launch {
            val paired = _state.value.paired ?: credentialStore.load() ?: return@launch
            refreshSessionsAndApprovals(paired)
            when (eventType) {
                "approval" -> {
                    _state.update { it.copy(route = AppRoute.INBOX) }
                    if (refId.isNotBlank()) {
                        inspectApproval(refId)
                    }
                }
                "incoming_call" -> {
                    _state.update { it.copy(route = AppRoute.VOICE) }
                }
                "clarification", "turn_completed", "proactive_alert" -> {
                    val target = _state.value.sessions.firstOrNull { it.id == refId }
                    if (target != null) {
                        openSession(target)
                    } else {
                        _state.update { it.copy(route = AppRoute.CHAT) }
                    }
                }
            }
        }
    }

    fun unregisterPush() {
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            try {
                api.unregisterPush(paired.baseUrl, paired.credential)
                val updated = paired.copy(pushProvider = null, pushTarget = null)
                credentialStore.save(updated)
                _state.update { it.copy(paired = updated, toastMessage = "Push notifications disabled") }
            } catch (e: Exception) {
                showToast(e.message ?: "Failed to unregister push")
            }
        }
    }

    fun toggleVoiceMute() {
        _state.update { it.copy(voiceMuted = !it.voiceMuted) }
    }

    fun sendPcmAudioChunk(seq: UInt, pcmBytes: ByteArray, endOfUtterance: Boolean = false) {
        scope.launch {
            val flags = if (endOfUtterance) BinaryAudioFrame.FLAG_END_OF_UTTERANCE else 0
            realtime.sendAudioFrame(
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

    fun setQuietHoursEnabled(enabled: Boolean) {
        scope.launch {
            credentialStore.updatePreferences(quietHoursEnabled = enabled)
            _state.update { it.copy(paired = it.paired?.copy(quietHoursEnabled = enabled)) }
        }
    }

    fun registerPushTarget(provider: String, target: String) {
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            try {
                api.registerPush(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    request = PushRegistrationRequest(pushProvider = provider, pushTarget = target),
                )
                val updated = paired.copy(pushProvider = provider, pushTarget = target)
                credentialStore.save(updated)
                _state.update { it.copy(paired = updated, toastMessage = "Push notifications registered") }
            } catch (e: Exception) {
                showToast(e.message ?: "Push registration failed")
            }
        }
    }

    fun rotateCredentialNow() {
        scope.launch {
            val paired = _state.value.paired ?: return@launch
            try {
                val rotated = api.rotateCredential(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    idempotencyKey = "rot_${HexCodec.encodeLower(PlatformCrypto.randomBytes(8))}",
                )
                val updated = paired.copy(credential = rotated.credential)
                credentialStore.save(updated)
                _state.update { it.copy(paired = updated, toastMessage = "Device credential rotated") }
                connectAndSync(updated)
            } catch (e: Exception) {
                showToast(e.message ?: "Credential rotation failed")
            }
        }
    }

    fun handleRevoked() {
        scope.launch {
            revocationCoordinator.wipeOnRevocation()
            hasServerPersonas = false
            _state.update {
                AuraUiState(
                    route = AppRoute.SIGNED_OUT_REVOKED,
                    palette = it.palette,
                    themeMode = it.themeMode,
                )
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
        scope.launch {
            refreshSessionsAndApprovals(paired)
            val active = _state.value.activeSessionId
            if (active.isNotBlank()) {
                refreshSessionEvents(active)
            }
            flushOutboxSafe()
        }
    }

    private suspend fun flushOutboxSafe() {
        try {
            outboxCoordinator.flushAll()
            val sid = _state.value.activeSessionId
            if (sid.isNotBlank()) {
                val remaining = localStore.listOutboxForSession(sid)
                val hasError = remaining.any { !it.lastError.isNullOrBlank() }
                _state.update {
                    it.copy(
                        outbox = remaining,
                        turnRunning = if (hasError) false else it.turnRunning,
                    )
                }
                if (remaining.isEmpty()) {
                    refreshSessionEvents(sid)
                }
            }
        } catch (_: Exception) {
            _state.update { it.copy(turnRunning = false) }
        }
    }

    private suspend fun refreshSessionsAndApprovals(paired: PairedDeviceState) {
        runCatching {
            val sessions = api.listSessions(paired.baseUrl, paired.credential, limit = 50).sessions
            localStore.upsertSessions(sessions)
            val approvals = api.listApprovals(paired.baseUrl, paired.credential).approvals
            localStore.replaceOpenApprovals(approvals)
            val clarifications = api.listClarifications(paired.baseUrl, paired.credential).clarifications
            localStore.replaceOpenClarifications(clarifications)
            val storedSessions = localStore.listSessions()
            val personasResp = runCatching {
                api.listPersonas(paired.baseUrl, paired.credential)
            }.getOrNull()
            val canvasResp = runCatching {
                api.listCanvasPanels(paired.baseUrl, paired.credential)
            }.getOrNull()
            val resolvedPersonas = if (personasResp != null && personasResp.personas.isNotEmpty()) {
                hasServerPersonas = true
                normalizeServerPersonas(
                    personas = personasResp.personas,
                    defaultAgentId = personasResp.defaultAgentId,
                    sessions = storedSessions,
                    activePersona = _state.value.activePersona,
                )
            } else if (hasServerPersonas && _state.value.personas.isNotEmpty()) {
                _state.value.personas
            } else {
                synthesizeFallbackPersonas(storedSessions, _state.value.activePersona)
            }
            _state.update { st ->
                val resolvedCanvas = if (canvasResp != null) {
                    sortCanvasPanels(
                        canvasResp.panels.filterNot { p -> p.status.equals("dismissed", ignoreCase = true) },
                    )
                } else {
                    st.canvasPanels
                }
                val resolvedInspectingCanvas = st.inspectingCanvasPanelId?.takeIf { id ->
                    resolvedCanvas.any { it.id == id }
                }
                st.copy(
                    sessions = storedSessions,
                    personas = resolvedPersonas,
                    approvals = localStore.listApprovals(),
                    clarifications = localStore.listClarifications(),
                    canvasPanels = resolvedCanvas,
                    inspectingCanvasPanelId = resolvedInspectingCanvas,
                )
            }
        }
    }

    private suspend fun refreshSessionEvents(sessionId: String) {
        val paired = _state.value.paired ?: return
        runCatching {
            val after = localStore.latestEventSequence(sessionId)
            val resp = api.listSessionEvents(paired.baseUrl, paired.credential, sessionId, afterSeq = after)
            if (resp.events.isNotEmpty()) {
                localStore.upsertEvents(sessionId, resp.events)
                if (_state.value.activeSessionId == sessionId) {
                    _state.update { it.copy(events = localStore.listEvents(sessionId)) }
                }
            }
        }
    }

    private suspend fun handleRealtimeEvent(event: RealtimeEvent) {
        val paired = _state.value.paired
        when (event) {
            is RealtimeEvent.DeviceRevoked -> handleRevoked()
            is RealtimeEvent.Resumed -> {
                if (paired != null) {
                    flushOutboxSafe()
                }
            }
            is RealtimeEvent.SyncRequired -> {
                if (paired != null) {
                    refreshSessionsAndApprovals(paired)
                    val sid = _state.value.activeSessionId
                    if (sid.isNotBlank()) refreshSessionEvents(sid)
                }
            }
            is RealtimeEvent.FrameReceived -> handleHubFrame(event.frame)
            is RealtimeEvent.AudioReceived -> onOutboundAudioFrame(event.frame)
        }
    }

    internal suspend fun handleHubFrame(frame: HubFrame) {
        val paired = _state.value.paired ?: return
        when (frame.stream) {
            "chat" -> {
                val isCurrent = frame.sessionId == _state.value.activeSessionId
                when (frame.type) {
                    "turn.accepted", "message.accepted", "model.started" -> if (isCurrent) {
                        _state.update { it.copy(turnRunning = true, streamingBuffer = "") }
                    }
                    "model.delta" -> if (isCurrent) {
                        val delta = (frame.payload as? JsonObject)?.get("text").asStringOrNull()
                            ?: (frame.payload as? JsonObject)?.get("delta").asStringOrNull()
                            ?: ""
                        if (delta.isNotEmpty()) {
                            _state.update { it.copy(turnRunning = true, streamingBuffer = it.streamingBuffer + delta) }
                        }
                    }
                    "tool.started", "tool.requested" -> if (isCurrent) {
                        val obj = frame.payload as? JsonObject
                        val name = obj?.get("tool_name").asStringOrNull()
                            ?: obj?.get("operation").asStringOrNull()
                            ?: obj?.get("name").asStringOrNull()
                            ?: "tool"
                        _state.update {
                            it.copy(
                                turnRunning = true,
                                activeToolSteps = it.activeToolSteps + ActiveToolActivity(name, "running", true),
                            )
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
                                    if (it.toolName == name && it.running) it.copy(status = "done", running = false) else it
                                },
                            )
                        }
                    }
                    "adk_event", "turn.message" -> if (isCurrent) {
                        val content = (frame.payload as? JsonObject)?.get("content") as? JsonObject
                        val parts = content?.get("parts") as? JsonArray
                        if (parts != null) {
                            for (part in parts) {
                                val po = part as? JsonObject ?: continue
                                val fnCall = (po["functionCall"] as? JsonObject)?.get("name").asStringOrNull()
                                if (!fnCall.isNullOrBlank()) {
                                    _state.update { st ->
                                        val alreadyRunning = st.activeToolSteps.any { it.toolName == fnCall && it.running }
                                        if (alreadyRunning) {
                                            st.copy(turnRunning = true)
                                        } else {
                                            st.copy(
                                                turnRunning = true,
                                                activeToolSteps = st.activeToolSteps + ActiveToolActivity(fnCall, "running", true),
                                            )
                                        }
                                    }
                                }
                                val fnResp = (po["functionResponse"] as? JsonObject)?.get("name").asStringOrNull()
                                if (!fnResp.isNullOrBlank()) {
                                    _state.update { st ->
                                        st.copy(
                                            activeToolSteps = st.activeToolSteps.map {
                                                if (it.toolName == fnResp && it.running) it.copy(status = "done", running = false) else it
                                            },
                                        )
                                    }
                                }
                            }
                        }
                    }
                    "file.shared" -> if (isCurrent) {
                        refreshSessionEvents(_state.value.activeSessionId)
                    }
                    "session.tainted.v1" -> if (isCurrent) {
                        _state.update { it.copy(activeSessionTainted = true) }
                    }
                    "session.updated" -> {
                        val upd = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement<SessionUpdatedPayload>(it) }.getOrNull()
                        }
                        if (upd != null && upd.sessionId.isNotBlank() && upd.title.isNotBlank()) {
                            applySessionTitleUpdate(upd.sessionId, upd.title, upd.titleLocked)
                        }
                    }
                    "message.completed", "turn.completed", "turn.failed", "turn.cancelled" -> {
                        if (isCurrent) {
                            _state.update {
                                it.copy(
                                    turnRunning = false,
                                    streamingBuffer = "",
                                    activeToolSteps = emptyList(),
                                )
                            }
                            refreshSessionEvents(_state.value.activeSessionId)
                        }
                    }
                }
            }
            "approval" -> {
                when (frame.type) {
                    "approval.opened", "clarification.opened", "clarification.updated" -> {
                        refreshSessionsAndApprovals(paired)
                    }
                    "approval.settled" -> {
                        val settled = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement<ApprovalSettledPayload>(it) }.getOrNull()
                        }
                        if (settled != null) {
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
                                refreshSessionsAndApprovals(paired)
                            }
                        }
                    }
                    "clarification.settled" -> {
                        val settled = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement<ClarificationSettledPayload>(it) }.getOrNull()
                        }
                        if (settled != null) {
                            refreshSessionsAndApprovals(paired)
                        }
                    }
                }
            }
            "audio" -> {
                if (frame.type == "transcript") {
                    val tr = frame.payload?.let {
                        runCatching { AuraWireJson.decodeFromJsonElement<TranscriptPayload>(it) }.getOrNull()
                    }
                    if (tr != null && tr.text.isNotBlank()) {
                        _state.update { it.copy(voiceTranscriptUser = tr.text) }
                    }
                }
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
        }
    }
}
