package dev.aura.mobile.network

import dev.aura.mobile.crypto.CanonicalBaseUrl
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.BinaryAudioFrame
import dev.aura.mobile.protocol.BinaryVideoFrame
import dev.aura.mobile.protocol.ClientUpgradeRequiredEnvelope
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.ResumedPayload
import dev.aura.mobile.protocol.SyncRequiredPayload
import dev.aura.mobile.protocol.TalkBargeInPayload
import dev.aura.mobile.protocol.TalkEndPayload
import dev.aura.mobile.protocol.TalkStartPayload
import dev.aura.mobile.protocol.TalkUtterancePayload
import dev.aura.mobile.protocol.TalkWorkerCancelPayload
import io.ktor.client.HttpClient
import io.ktor.client.plugins.ResponseException
import io.ktor.client.plugins.websocket.DefaultClientWebSocketSession
import io.ktor.client.plugins.websocket.webSocketSession
import io.ktor.client.request.header
import io.ktor.client.request.url
import io.ktor.client.statement.bodyAsText
import io.ktor.http.HttpHeaders
import io.ktor.websocket.CloseReason
import io.ktor.websocket.Frame
import io.ktor.websocket.close
import io.ktor.websocket.readBytes
import io.ktor.websocket.readText
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.BufferOverflow
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.flow.updateAndGet
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.decodeFromJsonElement
import kotlin.concurrent.Volatile

enum class RealtimeConnectionState {
    DISCONNECTED,
    CONNECTING,
    CONNECTED,
    REVOKED,
    UPGRADE_REQUIRED,
}

sealed interface RealtimeEvent {
    data class Resumed(val hubEpoch: String, val latestWsSeq: Long) : RealtimeEvent
    data class SyncRequired(val reason: String, val hubEpoch: String, val latestWsSeq: Long) : RealtimeEvent
    data class FrameReceived(val frame: HubFrame) : RealtimeEvent
    data class AudioReceived(val frame: BinaryAudioFrame) : RealtimeEvent
    data object DeviceRevoked : RealtimeEvent
    data object ConnectionLimited : RealtimeEvent
    data class UpgradeRequired(
        val minVersion: String = "",
        val currentVersion: String = "",
        val platform: String = "",
        val downloadUrl: String = "",
        val message: String = "",
    ) : RealtimeEvent
}

class AuraRealtimeClient(
    private val httpClient: HttpClient,
    private val onCursorAdvance: suspend (hubEpoch: String, wsSeq: Long) -> Unit = { _, _ -> },
    private val onDeviceRevoked: suspend () -> Unit = {},
    private val ioDispatcher: CoroutineDispatcher = Dispatchers.Default,
    private val cursorDebounceMs: Long = CursorPersistenceDebouncer.DEFAULT_DEBOUNCE_MS,
    private val clientPlatform: String = ClientRuntimeInfo.platform,
    private val clientVersion: String = ClientRuntimeInfo.versionName,
    private val onUpgradeRequired: suspend (RealtimeEvent.UpgradeRequired) -> Unit = {},
) {
    companion object {
        const val CLOSE_DEVICE_REVOKED: Short = 4001
        const val CLOSE_TOO_MANY_SOCKETS: Short = 4008
        const val CONTROL_CHANNEL_CAPACITY: Int = 512
        const val AUDIO_CHANNEL_CAPACITY: Int = 256
        private const val DISCONNECT_CLOSE_TIMEOUT_MS: Long = 1_500L

        fun toWebSocketUrl(baseUrl: String): String {
            val normalized = CanonicalBaseUrl.normalize(baseUrl)
            val wsBase = when {
                normalized.startsWith("https://") -> "wss://" + normalized.removePrefix("https://")
                normalized.startsWith("http://") -> "ws://" + normalized.removePrefix("http://")
                else -> throw IllegalArgumentException("unsupported scheme: $normalized")
            }
            return "$wsBase/v1/app/realtime"
        }
    }

    private data class ConnectionParams(
        val scope: CoroutineScope,
        val baseUrl: String,
        val credential: String,
    )

    private data class LifecycleIntent(
        val generation: Long = 0L,
        val pausedForBackground: Boolean = false,
    )

    private val _state = MutableStateFlow(RealtimeConnectionState.DISCONNECTED)
    val state: StateFlow<RealtimeConnectionState> = _state.asStateFlow()

    private val lifecycleIntent = MutableStateFlow(LifecycleIntent())

    val isPausedForBackground: Boolean
        get() = lifecycleIntent.value.pausedForBackground

    @Volatile
    private var connectionLimitedFlag: Boolean = false

    val isConnectionLimited: Boolean
        get() = connectionLimitedFlag

    @Volatile
    private var activeLoopGeneration: Long = 0L

    private val controlChannel = Channel<RealtimeEvent>(capacity = CONTROL_CHANNEL_CAPACITY)
    val controlEvents: Flow<RealtimeEvent> = controlChannel.receiveAsFlow()

    private val audioChannel = Channel<RealtimeEvent.AudioReceived>(
        capacity = AUDIO_CHANNEL_CAPACITY,
        onBufferOverflow = BufferOverflow.DROP_OLDEST,
    )
    val audioEvents: Flow<RealtimeEvent.AudioReceived> = audioChannel.receiveAsFlow()

    private val reconnectSignal = Channel<Unit>(capacity = Channel.CONFLATED)
    private val cursorDebouncer = CursorPersistenceDebouncer(
        persist = onCursorAdvance,
        debounceMs = cursorDebounceMs,
    )

    private val sendMutex = Mutex()
    private val lifecycleMutex = Mutex()

    @Volatile
    private var activeSession: DefaultClientWebSocketSession? = null

    @Volatile
    private var loopJob: Job? = null

    @Volatile
    private var lastParams: ConnectionParams? = null

    @Volatile
    var disconnectCount: Int = 0
        private set

    @Volatile
    var backgroundPauseCount: Int = 0
        private set

    internal fun isUnauthorizedHandshakeError(err: Throwable): Boolean =
        generateSequence(err) { it.cause }.any { cause ->
            if (cause is ResponseException && cause.response.status.value == 401) {
                return@any true
            }
            val msg = cause.message.orEmpty()
            msg.contains("401") && (
                msg.contains("Unauthorized", ignoreCase = true) ||
                    msg.contains("HTTP", ignoreCase = true) ||
                    msg.contains("status code 101", ignoreCase = true) ||
                    msg.contains("status code 401", ignoreCase = true)
                )
        }

    internal fun isUpgradeRequiredHandshakeError(err: Throwable): Boolean =
        generateSequence(err) { it.cause }.any { cause ->
            if (cause is ResponseException && cause.response.status.value == 426) {
                return@any true
            }
            val msg = cause.message.orEmpty()
            msg.contains("426") && (
                msg.contains("Upgrade Required", ignoreCase = true) ||
                    msg.contains("HTTP", ignoreCase = true) ||
                    msg.contains("status code 101", ignoreCase = true) ||
                    msg.contains("status code 426", ignoreCase = true)
                )
        }

    private suspend fun parseUpgradeRequiredHandshake(err: Throwable): RealtimeEvent.UpgradeRequired {
        val respEx = generateSequence(err) { it.cause }.filterIsInstance<ResponseException>().firstOrNull()
        val raw = if (respEx != null) {
            try {
                respEx.response.bodyAsText()
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
                ""
            }
        } else {
            ""
        }
        val parsed = if (raw.isNotBlank()) {
            runCatching { AuraWireJson.decodeFromString<ClientUpgradeRequiredEnvelope>(raw) }.getOrNull()
        } else {
            null
        }
        return RealtimeEvent.UpgradeRequired(
            minVersion = parsed?.minVersion.orEmpty(),
            currentVersion = parsed?.currentVersion?.ifBlank { clientVersion } ?: clientVersion,
            platform = parsed?.platform?.ifBlank { clientPlatform } ?: clientPlatform,
            downloadUrl = parsed?.downloadUrl.orEmpty(),
            message = parsed?.error?.message?.ifBlank { null }
                ?: "Please update Aura Mobile to connect to this server.",
        )
    }

    fun connect(
        scope: CoroutineScope,
        baseUrl: String,
        credential: String,
        initialHubEpoch: String = "",
        initialLastWsSeq: Long = 0L,
    ) {
        val wsUrl = toWebSocketUrl(baseUrl)
        val params = ConnectionParams(scope, baseUrl, credential)
        lastParams = params
        connectionLimitedFlag = false
        val intent = lifecycleIntent.updateAndGet {
            it.copy(generation = it.generation + 1L, pausedForBackground = false)
        }
        scope.launch {
            lifecycleMutex.withLock {
                if (lifecycleIntent.value.generation != intent.generation ||
                    lifecycleIntent.value.pausedForBackground
                ) {
                    return@withLock
                }
                launchLoopLocked(
                    params = params,
                    wsUrl = wsUrl,
                    initialHubEpoch = initialHubEpoch,
                    initialLastWsSeq = initialLastWsSeq,
                )
            }
        }
    }

    private suspend fun launchLoopLocked(
        params: ConnectionParams,
        wsUrl: String,
        initialHubEpoch: String,
        initialLastWsSeq: Long,
    ) {
        val loopGen = ++activeLoopGeneration
        val previousJob = loopJob
        val previousSession = activeSession
        loopJob = null
        activeSession = null
        previousJob?.cancel()
        if (previousSession != null) {
            closeSessionBounded(previousSession)
        }
        cursorDebouncer.seed(initialHubEpoch, initialLastWsSeq)

        loopJob = params.scope.launch {
            var backoffMs = 1_000L

            while (isActive &&
                activeLoopGeneration == loopGen &&
                !lifecycleIntent.value.pausedForBackground
            ) {
                _state.value = RealtimeConnectionState.CONNECTING
                var revoked = false
                var connectionLimited = false
                var upgradeRequiredEvent: RealtimeEvent.UpgradeRequired? = null
                try {
                    val cursor = cursorDebouncer.current()
                    val session = httpClient.webSocketSession {
                        url(wsUrl)
                        header(HttpHeaders.Authorization, "Bearer ${params.credential}")
                        if (clientPlatform.isNotBlank()) {
                            header(AuraApiClient.HEADER_CLIENT_PLATFORM, clientPlatform)
                        }
                        if (clientVersion.isNotBlank()) {
                            header(AuraApiClient.HEADER_CLIENT_VERSION, clientVersion)
                        }
                        if (cursor.hubEpoch.isNotBlank()) {
                            header("X-Aura-Hub-Epoch", cursor.hubEpoch)
                        }
                        if (cursor.wsSeq > 0L) {
                            header("X-Aura-Last-WS-Seq", cursor.wsSeq.toString())
                        }
                    }
                    if (activeLoopGeneration != loopGen ||
                        lifecycleIntent.value.pausedForBackground
                    ) {
                        closeSessionBounded(session)
                        return@launch
                    }
                    activeSession = session
                    _state.value = RealtimeConnectionState.CONNECTED
                    backoffMs = 1_000L

                    for (frame in session.incoming) {
                        when (frame) {
                            is Frame.Text -> processInboundTextFrame(this, frame.readText())
                            is Frame.Binary -> processInboundBinaryFrame(frame.readBytes())
                            else -> Unit
                        }
                    }

                    val closeReason: CloseReason? = session.closeReason.await()
                    when (closeReason?.code) {
                        CLOSE_DEVICE_REVOKED -> revoked = true
                        CLOSE_TOO_MANY_SOCKETS -> connectionLimited = true
                    }
                } catch (c: CancellationException) {
                    throw c
                } catch (err: Exception) {
                    if (isUpgradeRequiredHandshakeError(err)) {
                        upgradeRequiredEvent = parseUpgradeRequiredHandshake(err)
                    } else if (isUnauthorizedHandshakeError(err)) {
                        revoked = true
                    }
                } finally {
                    activeSession = null
                }

                if (activeLoopGeneration != loopGen ||
                    lifecycleIntent.value.pausedForBackground
                ) {
                    return@launch
                }

                if (upgradeRequiredEvent != null) {
                    _state.value = RealtimeConnectionState.UPGRADE_REQUIRED
                    controlChannel.send(upgradeRequiredEvent)
                    onUpgradeRequired(upgradeRequiredEvent)
                    break
                }

                if (revoked) {
                    _state.value = RealtimeConnectionState.REVOKED
                    controlChannel.send(RealtimeEvent.DeviceRevoked)
                    onDeviceRevoked()
                    break
                }

                if (connectionLimited) {
                    connectionLimitedFlag = true
                    _state.value = RealtimeConnectionState.DISCONNECTED
                    controlChannel.send(RealtimeEvent.ConnectionLimited)
                    break
                }

                _state.value = RealtimeConnectionState.DISCONNECTED
                val woken = withTimeoutOrNull(backoffMs) {
                    reconnectSignal.receive()
                    true
                } ?: false
                backoffMs = if (woken) {
                    1_000L
                } else {
                    (backoffMs * 2).coerceAtMost(30_000L)
                }
            }
        }
    }

    fun reconnectIfNeeded() {
        if (lifecycleIntent.value.pausedForBackground || connectionLimitedFlag) {
            return
        }
        val currentState = _state.value
        if (currentState == RealtimeConnectionState.CONNECTED ||
            currentState == RealtimeConnectionState.CONNECTING ||
            currentState == RealtimeConnectionState.REVOKED ||
            currentState == RealtimeConnectionState.UPGRADE_REQUIRED
        ) {
            return
        }
        val activeLoop = loopJob
        if (activeLoop != null && activeLoop.isActive) {
            reconnectSignal.trySend(Unit)
            return
        }
        val params = lastParams ?: return
        val cursor = cursorDebouncer.current()
        connect(
            scope = params.scope,
            baseUrl = params.baseUrl,
            credential = params.credential,
            initialHubEpoch = cursor.hubEpoch,
            initialLastWsSeq = cursor.wsSeq,
        )
    }

    fun resumeFromBackground() {
        val intent = lifecycleIntent.updateAndGet {
            it.copy(generation = it.generation + 1L, pausedForBackground = false)
        }
        connectionLimitedFlag = false
        if (_state.value == RealtimeConnectionState.REVOKED ||
            _state.value == RealtimeConnectionState.UPGRADE_REQUIRED
        ) {
            return
        }
        val params = lastParams ?: return
        params.scope.launch {
            lifecycleMutex.withLock {
                if (lifecycleIntent.value.generation != intent.generation ||
                    lifecycleIntent.value.pausedForBackground ||
                    _state.value == RealtimeConnectionState.REVOKED ||
                    _state.value == RealtimeConnectionState.UPGRADE_REQUIRED
                ) {
                    return@withLock
                }
                val activeLoop = loopJob
                if (activeLoop != null && activeLoop.isActive) {
                    reconnectSignal.trySend(Unit)
                    return@withLock
                }
                val cursor = cursorDebouncer.current()
                launchLoopLocked(
                    params = params,
                    wsUrl = toWebSocketUrl(params.baseUrl),
                    initialHubEpoch = cursor.hubEpoch,
                    initialLastWsSeq = cursor.wsSeq,
                )
            }
        }
    }

    suspend fun flushCursor() {
        cursorDebouncer.flush()
    }

    fun flushCursorAsync(scope: CoroutineScope) {
        scope.launch(ioDispatcher) {
            cursorDebouncer.flush()
        }
    }

    fun currentCursor(): CursorSnapshot = cursorDebouncer.current()

    suspend fun pauseForBackground() {
        val intent = lifecycleIntent.updateAndGet {
            it.copy(generation = it.generation + 1L, pausedForBackground = true)
        }
        performPauseForBackground(intent.generation)
    }

    fun pauseForBackgroundAsync(scope: CoroutineScope): Job {
        val intent = lifecycleIntent.updateAndGet {
            it.copy(generation = it.generation + 1L, pausedForBackground = true)
        }
        return scope.launch(ioDispatcher) {
            performPauseForBackground(intent.generation)
        }
    }

    private suspend fun performPauseForBackground(expectedGeneration: Long) {
        lifecycleMutex.withLock {
            if (lifecycleIntent.value.generation != expectedGeneration ||
                !lifecycleIntent.value.pausedForBackground
            ) {
                return@withLock
            }
            backgroundPauseCount++
            activeLoopGeneration++
            val job = loopJob
            loopJob = null
            job?.cancel()
            val session = activeSession
            activeSession = null
            if (session != null) {
                closeSessionBounded(session)
            }
            cursorDebouncer.cancelScheduled()
            cursorDebouncer.flush()
            if (_state.value != RealtimeConnectionState.REVOKED &&
                _state.value != RealtimeConnectionState.UPGRADE_REQUIRED
            ) {
                _state.value = RealtimeConnectionState.DISCONNECTED
            }
        }
    }

    suspend fun disconnect() {
        lifecycleIntent.updateAndGet {
            it.copy(generation = it.generation + 1L, pausedForBackground = false)
        }
        connectionLimitedFlag = false
        lifecycleMutex.withLock {
            disconnectCount++
            activeLoopGeneration++
            lastParams = null
            val job = loopJob
            loopJob = null
            job?.cancel()
            val session = activeSession
            activeSession = null
            if (session != null) {
                closeSessionBounded(session)
            }
            cursorDebouncer.cancelScheduled()
            cursorDebouncer.flush()
            _state.value = RealtimeConnectionState.DISCONNECTED
        }
    }

    fun disconnectAsync(scope: CoroutineScope): Job = scope.launch(ioDispatcher) {
        disconnect()
    }

    internal suspend fun processInboundTextFrame(scope: CoroutineScope, rawText: String) {
        val decoded = runCatching {
            AuraWireJson.decodeFromString<HubFrame>(rawText)
        }.getOrNull() ?: return

        if (decoded.hubEpoch.isNotBlank() && decoded.wsSeq > 0L) {
            cursorDebouncer.record(scope, decoded.hubEpoch, decoded.wsSeq)
        }

        if (decoded.stream == "system" && decoded.type == "sync.required") {
            val payload = decoded.payload?.let {
                runCatching { AuraWireJson.decodeFromJsonElement<SyncRequiredPayload>(it) }.getOrNull()
            }
            if (payload != null) {
                cursorDebouncer.record(scope, payload.hubEpoch, payload.latestWsSeq)
                cursorDebouncer.flush()
                controlChannel.send(RealtimeEvent.SyncRequired(payload.reason, payload.hubEpoch, payload.latestWsSeq))
            }
        } else if (decoded.stream == "system" && decoded.type == "resumed") {
            val payload = decoded.payload?.let {
                runCatching { AuraWireJson.decodeFromJsonElement<ResumedPayload>(it) }.getOrNull()
            }
            if (payload != null) {
                cursorDebouncer.record(scope, payload.hubEpoch, payload.latestWsSeq)
                cursorDebouncer.flush()
                controlChannel.send(RealtimeEvent.Resumed(payload.hubEpoch, payload.latestWsSeq))
            }
        } else {
            controlChannel.send(RealtimeEvent.FrameReceived(decoded))
        }
    }

    internal fun processInboundBinaryFrame(bytes: ByteArray) {
        val audio = runCatching { BinaryAudioFrame.decode(bytes) }.getOrNull() ?: return
        audioChannel.trySend(RealtimeEvent.AudioReceived(audio))
    }

    internal suspend fun emitControlEventForTest(event: RealtimeEvent) {
        controlChannel.send(event)
    }

    internal fun setStateForTest(state: RealtimeConnectionState) {
        _state.value = state
    }

    private suspend fun closeSessionBounded(session: DefaultClientWebSocketSession) {
        withContext(ioDispatcher) {
            withTimeoutOrNull(DISCONNECT_CLOSE_TIMEOUT_MS) {
                runCatching {
                    session.close(CloseReason(CloseReason.Codes.NORMAL, "closed"))
                }
            }
        }
    }

    @Volatile
    internal var onJsonFrameSentForTest: ((stream: String, type: String, payload: JsonElement?) -> Unit)? = null

    suspend fun sendJsonFrame(
        stream: String,
        type: String,
        sessionId: String? = null,
        payload: JsonElement? = null,
    ): Boolean = sendMutex.withLock {
        onJsonFrameSentForTest?.let { hook ->
            hook(stream, type, payload)
            return@withLock true
        }
        val session = activeSession ?: return@withLock false
        val frame = HubFrame(
            stream = stream,
            type = type,
            sessionId = sessionId,
            payload = payload,
        )
        val raw = AuraWireJson.encodeToString(HubFrame.serializer(), frame)
        runCatching {
            session.send(Frame.Text(raw))
            true
        }.getOrDefault(false)
    }

    suspend fun sendNodeFrame(type: String, payload: JsonElement? = null): Boolean = sendJsonFrame(
        stream = "node",
        type = type,
        payload = payload,
    )

    suspend fun sendAudioFrame(frame: BinaryAudioFrame): Boolean = sendMutex.withLock {
        val session = activeSession ?: return@withLock false
        val bytes = BinaryAudioFrame.encode(frame)
        runCatching {
            session.send(Frame.Binary(fin = true, data = bytes))
            true
        }.getOrDefault(false)
    }

    suspend fun sendVideoFrame(frame: BinaryVideoFrame): Boolean = sendMutex.withLock {
        val session = activeSession ?: return@withLock false
        val bytes = BinaryVideoFrame.encode(frame)
        runCatching {
            session.send(Frame.Binary(fin = true, data = bytes))
            true
        }.getOrDefault(false)
    }

    suspend fun sendTalkStart(payload: TalkStartPayload): Boolean = sendJsonFrame(
        stream = "audio",
        type = "talk.start",
        sessionId = payload.sessionId.ifBlank { null },
        payload = AuraWireJson.encodeToJsonElement(TalkStartPayload.serializer(), payload),
    )

    suspend fun sendTalkUtterance(sessionId: String?, payload: TalkUtterancePayload): Boolean = sendJsonFrame(
        stream = "audio",
        type = "talk.utterance",
        sessionId = sessionId?.ifBlank { null },
        payload = AuraWireJson.encodeToJsonElement(TalkUtterancePayload.serializer(), payload),
    )

    suspend fun sendTalkBargeIn(sessionId: String?, payload: TalkBargeInPayload): Boolean = sendJsonFrame(
        stream = "audio",
        type = "talk.barge_in",
        sessionId = sessionId?.ifBlank { null },
        payload = AuraWireJson.encodeToJsonElement(TalkBargeInPayload.serializer(), payload),
    )

    suspend fun sendTalkEnd(sessionId: String?, payload: TalkEndPayload): Boolean = sendJsonFrame(
        stream = "audio",
        type = "talk.end",
        sessionId = sessionId?.ifBlank { null },
        payload = AuraWireJson.encodeToJsonElement(TalkEndPayload.serializer(), payload),
    )

    suspend fun sendTalkWorkerCancel(sessionId: String?, payload: TalkWorkerCancelPayload): Boolean = sendJsonFrame(
        stream = "audio",
        type = "talk.worker_cancel",
        sessionId = sessionId?.ifBlank { null },
        payload = AuraWireJson.encodeToJsonElement(TalkWorkerCancelPayload.serializer(), payload),
    )
}
