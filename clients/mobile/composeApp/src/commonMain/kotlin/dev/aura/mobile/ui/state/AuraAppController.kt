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
import dev.aura.mobile.protocol.AppApiException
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
import dev.aura.mobile.protocol.SessionDeletedPayload
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.SessionUpdatedPayload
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
import dev.aura.mobile.protocol.TalkTranscriptPayload
import dev.aura.mobile.protocol.TalkTtsMode
import dev.aura.mobile.protocol.TalkUtterancePayload
import dev.aura.mobile.protocol.TranscriptPayload
import dev.aura.mobile.protocol.TurnEvent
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
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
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
    DEVICE_CAPABILITIES,
    DEVICE_ACTIVITY_LOG,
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

data class AuraUiState(
    val route: AppRoute = AppRoute.LOADING,
    val appLocked: Boolean = false,
    val paired: PairedDeviceState? = null,
    val connectionState: RealtimeConnectionState = RealtimeConnectionState.DISCONNECTED,
    val palette: AuraPalette = AuraPalette.MONOCHROME,
    val nodeUiState: dev.aura.mobile.node.DeviceCapabilitiesUiState = dev.aura.mobile.node.DeviceCapabilitiesUiState(),
    val themeMode: AuraThemeMode = AuraThemeMode.SYSTEM,

    val activePersona: String = "main",
    val personas: List<PersonaSummary> = emptyList(),
    val recentPersonaIds: List<String> = emptyList(),
    val activeSessionId: String = "",
    val activeSessionOrigin: String = "app",
    val activeSessionTainted: Boolean = false,
    val deliveryMode: String = "queue",
    val runningTurnSessionIds: Set<String> = emptySet(),
    val streamingBuffer: String = "",
    val streamRefreshError: String? = null,
    val activeToolSteps: List<ActiveToolActivity> = emptyList(),
    val loadingSessionId: String? = null,
    val sessionDrafts: Map<String, String> = emptyMap(),
    val pendingCascadeDeleteSessionId: String? = null,
    val deletingSessionId: String? = null,

    val sessions: List<SessionSummary> = emptyList(),
    val events: List<TurnEvent> = emptyList(),
    val outbox: List<OutboxMessage> = emptyList(),
    val pendingAttachments: List<PendingAttachment> = emptyList(),
    val uploadingAttachmentCount: Int = 0,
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
    val talkPreferences: TalkPreferences = TalkPreferences(),
    val talk: TalkSessionState = TalkSessionState(),

    val toastMessage: String? = null,
    val toastIsError: Boolean = false,
    val rotatingCredential: Boolean = false,
) {
    val openApprovalsCount: Int
        get() = approvals.count { it.state == "opening" || it.state == "pending" }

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

    val turnRunning: Boolean
        get() = activeSessionId.isNotBlank() && activeSessionId in runningTurnSessionIds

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
    private val nowMs: () -> Long = { 0L },
    private val appLockGraceMs: Long = AppLockPolicy.DEFAULT_BACKGROUND_GRACE_MS,
) {
    private data class PendingDeepLink(
        val eventType: String,
        val refId: String,
    )

    private data class PendingIncomingShare(
        val text: String?,
        val files: List<SharedFileInput>,
    )

    companion object {
        private const val EVENT_PAGE_LIMIT: Int = 100
        private const val MAX_RETAINED_EVENTS: Int = 2_000
        private const val MAX_EVENT_PAGES: Int = 50
    }

    private val _state = MutableStateFlow(AuraUiState())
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
    private var hasStarted: Boolean = false
    private var lastBackgroundedAtMs: Long? = null
    private var pendingDeepLink: PendingDeepLink? = null
    private var pendingShare: PendingIncomingShare? = null
    private var pairingJob: Job? = null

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
                }
            }
        }
        scope.launch {
            realtime.controlEvents.collect { ev -> handleRealtimeEvent(ev) }
        }
        scope.launch {
            realtime.audioEvents.collect { ev -> handleAudioReceived(ev.frame) }
        }
    }

    fun ensureStarted(deepLinkPairUri: String? = null) {
        if (hasStarted && _state.value.route != AppRoute.LOADING) {
            if (!deepLinkPairUri.isNullOrBlank() && _state.value.paired == null) {
                verifyPairingUri(deepLinkPairUri)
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
                    talkPreferences = paired.talkPreferences,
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
            if (!paired.appLockEnabled) {
                flushPendingDeepLink()
                flushPendingShare()
            }
        }
    }

    fun onAppBackgrounded() {
        lastBackgroundedAtMs = nowMs()
        realtime.flushCursorAsync(scope)
    }

    fun onAppForegrounded() {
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
        realtime.reconnectIfNeeded()
    }

    fun unlockAppLock() {
        _state.update { it.copy(appLocked = false) }
        flushPendingDeepLink()
        flushPendingShare()
    }

    fun navigate(route: AppRoute) {
        _state.update { it.copy(route = route) }
    }

    fun clearToast() {
        _state.update { it.copy(toastMessage = null, toastIsError = false) }
    }

    fun showToast(message: String, isError: Boolean = false) {
        _state.update { it.copy(toastMessage = message, toastIsError = isError) }
    }

    fun reconnectNow() {
        val paired = _state.value.paired ?: return
        if (_state.value.connectionState == RealtimeConnectionState.DISCONNECTED) {
            connectAndSync(paired)
        } else {
            realtime.reconnectIfNeeded()
        }
        showToast("Reconnecting…")
    }

    fun verifyPairingUri(rawUri: String) {
        pairingJob?.cancel()
        pairingJob = scope.launch {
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
            } catch (c: CancellationException) {
                throw c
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

    fun cancelPendingPairing() {
        pairingJob?.cancel()
        pairingJob = null
        _state.update {
            it.copy(
                onboardingStep = 1,
                verifiedServer = null,
                pendingPairing = null,
                onboardingBusy = false,
                onboardingError = null,
            )
        }
    }

    private suspend fun redeemAndPoll(verified: VerifiedPairingServer) {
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
                            pendingPairing = null,
                            onboardingError = "Pairing was rejected by owner",
                        )
                    }
                }
                PairPollOutcome.Expired, PairPollOutcome.Pending -> {
                    _state.update {
                        it.copy(
                            onboardingStep = 1,
                            pendingPairing = null,
                            onboardingError = "Pairing request expired",
                        )
                    }
                }
            }
        } catch (c: CancellationException) {
            throw c
        } catch (e: Exception) {
            _state.update {
                it.copy(
                    onboardingStep = 1,
                    pendingPairing = null,
                    onboardingBusy = false,
                    onboardingError = e.message ?: "Pairing failed",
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
                    streamRefreshError = null,
                    activeToolSteps = emptyList(),
                    loadingSessionId = if (cached.isEmpty()) session.id else null,
                )
            }
            try {
                refreshSessionEvents(session.id)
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
                val nextDrafts = LinkedHashMap<String, String>(it.sessionDrafts).apply { remove(sessionId) }
                it.copy(
                    activeSessionId = sessionId,
                    pendingAttachments = emptyList(),
                    sessionDrafts = nextDrafts,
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
            _state.update { it.copy(uploadingAttachmentCount = it.uploadingAttachmentCount + 1) }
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
            } finally {
                _state.update {
                    it.copy(uploadingAttachmentCount = (it.uploadingAttachmentCount - 1).coerceAtLeast(0))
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
        }
        val remaining = localStore.listSessions().filterNot { it.id in removedSet }
        val activeDeleted = _state.value.activeSessionId in removedSet
        val nextSession = if (activeDeleted) remaining.firstOrNull() else null
        val nextEvents = if (activeDeleted && nextSession != null) {
            localStore.listEvents(nextSession.id)
        } else {
            emptyList()
        }
        val nextOutbox = if (activeDeleted && nextSession != null) {
            localStore.listOutboxForSession(nextSession.id)
        } else {
            emptyList()
        }
        _state.update { st ->
            val nextDrafts = LinkedHashMap<String, String>(st.sessionDrafts)
            for (id in removedSet) {
                nextDrafts.remove(id)
            }
            if (!activeDeleted) {
                st.copy(
                    sessions = remaining,
                    sessionDrafts = nextDrafts,
                    runningTurnSessionIds = st.runningTurnSessionIds - removedSet,
                    pendingCascadeDeleteSessionId = st.pendingCascadeDeleteSessionId?.takeUnless { it in removedSet },
                )
            } else if (nextSession != null) {
                st.copy(
                    sessions = remaining,
                    sessionDrafts = nextDrafts,
                    activeSessionId = nextSession.id,
                    activePersona = nextSession.agentId.ifBlank { "main" },
                    activeSessionOrigin = nextSession.origin.ifBlank { "app" },
                    activeSessionTainted = nextSession.tainted,
                    deliveryMode = nextSession.deliveryMode.ifBlank { "queue" },
                    events = nextEvents,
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
                    activeSessionId = freshId,
                    activeSessionOrigin = "app",
                    activeSessionTainted = false,
                    events = emptyList(),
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
        val queued = pendingDeepLink ?: return
        if (_state.value.appLocked || _state.value.route == AppRoute.LOADING) return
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
                "approval" -> {
                    _state.update { it.copy(route = AppRoute.INBOX) }
                    if (deepLink.refId.isNotBlank()) {
                        inspectApproval(deepLink.refId)
                    }
                }
                "incoming_call" -> {
                    enterTalkMode()
                }
                "clarification", "turn_completed", "proactive_alert" -> {
                    val target = _state.value.sessions.firstOrNull { it.id == deepLink.refId }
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
                ),
            )
        }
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
                ),
            )
        }
        if (talkId.isNotBlank()) {
            scope.launch {
                val payload = AuraWireJson.encodeToJsonElement(
                    TalkEndPayload.serializer(),
                    TalkEndPayload(talkId = talkId),
                )
                sendAudioJsonFrame("talk.end", sessionId.ifBlank { null }, payload)
            }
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
    ): Boolean {
        val payload = AuraWireJson.encodeToJsonElement(
            TalkStartPayload.serializer(),
            TalkStartPayload(
                sessionId = sessionId,
                agentId = agentId.ifBlank { "main" },
                mode = prefs.mode.wireValue,
                ttsMode = prefs.ttsMode.wireValue,
                language = prefs.language.ifBlank { "auto" },
                voice = prefs.voice,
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

    fun setQuietHoursEnabled(enabled: Boolean) {
        scope.launch {
            credentialStore.updatePreferences(quietHoursEnabled = enabled)
            _state.update { it.copy(paired = it.paired?.copy(quietHoursEnabled = enabled)) }
        }
    }

    fun updateQuietHoursSchedule(startMinutes: Int, endMinutes: Int) {
        val normStart = dev.aura.mobile.security.QuietHoursPolicy.normalizeMinutes(startMinutes)
        val normEnd = dev.aura.mobile.security.QuietHoursPolicy.normalizeMinutes(endMinutes)
        scope.launch {
            credentialStore.updateQuietHoursSchedule(normStart, normEnd)
            _state.update {
                it.copy(
                    paired = it.paired?.copy(
                        quietHoursStartMinutes = normStart,
                        quietHoursEndMinutes = normEnd,
                    ),
                )
            }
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
        scope.launch {
            stopLocalSpeechPlayback()
            talkGenerationGate.reset(0L)
            assistantTranscriptGenerationId = -1L
            talkStartInFlight = false
            pendingDeepLink = null
            pendingShare = null
            pairingJob?.cancel()
            pairingJob = null
            lastBackgroundedAtMs = null
            _talkMicRmsFlow.value = 0f
            _talkPlaybackRmsFlow.value = 0f
            previewCache.clear()
            inFlightPreviewIds.clear()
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
            flushOutboxSafe(originatingSessionId = active)
        }
    }

    private suspend fun flushOutboxSafe(originatingSessionId: String? = null) {
        val targetSid = originatingSessionId?.takeIf { it.isNotBlank() } ?: _state.value.activeSessionId
        try {
            outboxCoordinator.flushAll()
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
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            _state.update { it.withTurnRunning(targetSid.ifBlank { it.activeSessionId }, false) }
        }
    }

    private suspend fun refreshSessionsAndApprovals(paired: PairedDeviceState) {
        try {
            val snapshot = coroutineScope {
                val sessionsDeferred = async { api.listSessions(paired.baseUrl, paired.credential, limit = 50).sessions }
                val approvalsDeferred = async { api.listApprovals(paired.baseUrl, paired.credential).approvals }
                val clarificationsDeferred = async { api.listClarifications(paired.baseUrl, paired.credential).clarifications }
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
                val sessions = sessionsDeferred.await()
                val approvals = approvalsDeferred.await()
                val clarifications = clarificationsDeferred.await()
                val personasResp = personasDeferred.await()
                val canvasResp = canvasDeferred.await()
                SyncSnapshot(sessions, approvals, clarifications, personasResp, canvasResp)
            }
            localStore.upsertSessions(snapshot.sessions)
            localStore.replaceOpenApprovals(snapshot.approvals)
            localStore.replaceOpenClarifications(snapshot.clarifications)
            val storedSessions = localStore.listSessions()
            val storedApprovals = localStore.listApprovals()
            val storedClarifications = localStore.listClarifications()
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
                st.copy(
                    sessions = storedSessions,
                    personas = resolvedPersonas,
                    approvals = storedApprovals,
                    clarifications = storedClarifications,
                    canvasPanels = resolvedCanvas,
                    inspectingCanvasPanelId = resolvedInspectingCanvas,
                )
            }
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
        }
    }

    private data class SyncSnapshot(
        val sessions: List<SessionSummary>,
        val approvals: List<ApprovalCardView>,
        val clarifications: List<ClarificationView>,
        val personasResp: dev.aura.mobile.protocol.PersonasResponse?,
        val canvasResp: dev.aura.mobile.protocol.CanvasPanelsResponse?,
    )

    internal suspend fun refreshSessionEvents(sessionId: String): Boolean {
        val paired = _state.value.paired ?: return false
        return try {
            var cursor = localStore.latestEventSequence(sessionId)
            val fetched = mutableListOf<TurnEvent>()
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
                fetched.addAll(page)
                if (fetched.size > MAX_RETAINED_EVENTS) {
                    fetched.subList(0, fetched.size - MAX_RETAINED_EVENTS).clear()
                }
                val maxSeq = page.maxOf { it.sequence }
                if (page.size < EVENT_PAGE_LIMIT || maxSeq <= cursor) break
                cursor = maxSeq
            }
            if (fetched.isNotEmpty()) {
                localStore.upsertEvents(sessionId, fetched)
                val allStored = localStore.listEvents(sessionId)
                val bounded = if (allStored.size > MAX_RETAINED_EVENTS) {
                    allStored.takeLast(MAX_RETAINED_EVENTS)
                } else {
                    allStored
                }
                if (_state.value.activeSessionId == sessionId) {
                    _state.update {
                        if (it.activeSessionId == sessionId) it.copy(events = bounded) else it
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
            is RealtimeEvent.Resumed -> {
                scope.launch {
                    if (paired != null) {
                        flushOutboxSafe()
                    }
                    recoverTalkSessionAfterReconnect()
                }
            }
            is RealtimeEvent.SyncRequired -> {
                scope.launch {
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
            "chat" -> {
                val isCurrent = frame.sessionId == _state.value.activeSessionId
                when (frame.type) {
                    "turn.accepted", "message.accepted", "model.started" -> {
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
                        if (delta.isNotEmpty()) {
                            _state.update { it.withTurnRunning(frame.sessionId, true).copy(streamingBuffer = it.streamingBuffer + delta) }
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
                        _state.update {
                            it.withTurnRunning(frame.sessionId, true).copy(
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
                                        val tracked = st.withTurnRunning(frame.sessionId, true)
                                        if (alreadyRunning) {
                                            tracked
                                        } else {
                                            tracked.copy(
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
                        val sid = _state.value.activeSessionId
                        scope.launch { refreshSessionEvents(sid) }
                    }
                    "session.tainted.v1" -> if (isCurrent) {
                        _state.update { it.copy(activeSessionTainted = true) }
                    }
                    "session.updated" -> {
                        val upd = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement<SessionUpdatedPayload>(it) }.getOrNull()
                        }
                        if (upd != null && upd.sessionId.isNotBlank() && upd.title.isNotBlank()) {
                            scope.launch { applySessionTitleUpdate(upd.sessionId, upd.title, upd.titleLocked) }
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
                    "message.completed", "turn.completed", "turn.failed", "turn.cancelled" -> {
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
                                    refreshSessionsAndApprovals(paired)
                                }
                            }
                        } else if (sessionMissingFromDrawer) {
                            scope.launch { refreshSessionsAndApprovals(paired) }
                        }
                    }
                }
            }
            "approval" -> {
                when (frame.type) {
                    "approval.opened", "clarification.opened", "clarification.updated" -> {
                        scope.launch { refreshSessionsAndApprovals(paired) }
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
                                scope.launch { refreshSessionsAndApprovals(paired) }
                            }
                        }
                    }
                    "clarification.settled" -> {
                        val settled = frame.payload?.let {
                            runCatching { AuraWireJson.decodeFromJsonElement<ClarificationSettledPayload>(it) }.getOrNull()
                        }
                        if (settled != null) {
                            scope.launch { refreshSessionsAndApprovals(paired) }
                        }
                    }
                }
            }
            "audio" -> {
                handleAudioHubFrame(frame)
            }
            "node" -> {
                if (frame.type == "node.policy.updated") {
                    refreshNodeCapabilities()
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

            "talk.error" -> {
                val payload = frame.payload?.let {
                    runCatching { AuraWireJson.decodeFromJsonElement<TalkErrorPayload>(it) }.getOrNull()
                } ?: return
                val curTalk = _state.value.talk
                if (curTalk.talkId.isNotBlank() && payload.talkId.isNotBlank() && payload.talkId != curTalk.talkId) {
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
            }
        }
    }
}
