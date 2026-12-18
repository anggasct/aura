package dev.aura.mobile.network

import dev.aura.mobile.crypto.CanonicalBaseUrl
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.BinaryAudioFrame
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.ResumedPayload
import dev.aura.mobile.protocol.SyncRequiredPayload
import dev.aura.mobile.protocol.TalkBargeInPayload
import dev.aura.mobile.protocol.TalkEndPayload
import dev.aura.mobile.protocol.TalkStartPayload
import dev.aura.mobile.protocol.TalkUtterancePayload
import io.ktor.client.HttpClient
import io.ktor.client.plugins.websocket.DefaultClientWebSocketSession
import io.ktor.client.plugins.websocket.webSocketSession
import io.ktor.client.request.header
import io.ktor.client.request.url
import io.ktor.http.HttpHeaders
import io.ktor.websocket.CloseReason
import io.ktor.websocket.Frame
import io.ktor.websocket.close
import io.ktor.websocket.readBytes
import io.ktor.websocket.readText
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.decodeFromJsonElement

enum class RealtimeConnectionState {
    DISCONNECTED,
    CONNECTING,
    CONNECTED,
    REVOKED,
}

sealed interface RealtimeEvent {
    data class Resumed(val hubEpoch: String, val latestWsSeq: Long) : RealtimeEvent
    data class SyncRequired(val reason: String, val hubEpoch: String, val latestWsSeq: Long) : RealtimeEvent
    data class FrameReceived(val frame: HubFrame) : RealtimeEvent
    data class AudioReceived(val frame: BinaryAudioFrame) : RealtimeEvent
    data object DeviceRevoked : RealtimeEvent
}

class AuraRealtimeClient(
    private val httpClient: HttpClient,
    private val onCursorAdvance: suspend (hubEpoch: String, wsSeq: Long) -> Unit = { _, _ -> },
    private val onDeviceRevoked: suspend () -> Unit = {},
) {
    companion object {
        const val CLOSE_DEVICE_REVOKED: Short = 4001
        const val CLOSE_TOO_MANY_SOCKETS: Short = 4008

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

    private val _state = MutableStateFlow(RealtimeConnectionState.DISCONNECTED)
    val state: StateFlow<RealtimeConnectionState> = _state.asStateFlow()

    private val _events = MutableSharedFlow<RealtimeEvent>(extraBufferCapacity = 128)
    val events: SharedFlow<RealtimeEvent> = _events.asSharedFlow()

    private val sendMutex = Mutex()
    private var activeSession: DefaultClientWebSocketSession? = null
    private var loopJob: Job? = null

    fun connect(
        scope: CoroutineScope,
        baseUrl: String,
        credential: String,
        initialHubEpoch: String = "",
        initialLastWsSeq: Long = 0L,
    ) {
        disconnect()
        val wsUrl = toWebSocketUrl(baseUrl)
        loopJob = scope.launch {
            var currentEpoch = initialHubEpoch
            var currentSeq = initialLastWsSeq
            var backoffMs = 1_000L

            while (isActive) {
                _state.value = RealtimeConnectionState.CONNECTING
                var revoked = false
                try {
                    val session = httpClient.webSocketSession {
                        url(wsUrl)
                        header(HttpHeaders.Authorization, "Bearer $credential")
                        if (currentEpoch.isNotBlank()) {
                            header("X-Aura-Hub-Epoch", currentEpoch)
                        }
                        if (currentSeq > 0L) {
                            header("X-Aura-Last-WS-Seq", currentSeq.toString())
                        }
                    }
                    activeSession = session
                    _state.value = RealtimeConnectionState.CONNECTED
                    backoffMs = 1_000L

                    for (frame in session.incoming) {
                        when (frame) {
                            is Frame.Text -> {
                                val decoded = runCatching {
                                    AuraWireJson.decodeFromString<HubFrame>(frame.readText())
                                }.getOrNull() ?: continue

                                if (decoded.hubEpoch.isNotBlank() && decoded.wsSeq > 0) {
                                    currentEpoch = decoded.hubEpoch
                                    currentSeq = decoded.wsSeq
                                    onCursorAdvance(currentEpoch, currentSeq)
                                }

                                if (decoded.stream == "system" && decoded.type == "sync.required") {
                                    val payload = decoded.payload?.let {
                                        runCatching { AuraWireJson.decodeFromJsonElement<SyncRequiredPayload>(it) }.getOrNull()
                                    }
                                    if (payload != null) {
                                        currentEpoch = payload.hubEpoch
                                        currentSeq = payload.latestWsSeq
                                        onCursorAdvance(currentEpoch, currentSeq)
                                        _events.tryEmit(RealtimeEvent.SyncRequired(payload.reason, payload.hubEpoch, payload.latestWsSeq))
                                    }
                                } else if (decoded.stream == "system" && decoded.type == "resumed") {
                                    val payload = decoded.payload?.let {
                                        runCatching { AuraWireJson.decodeFromJsonElement<ResumedPayload>(it) }.getOrNull()
                                    }
                                    if (payload != null) {
                                        currentEpoch = payload.hubEpoch
                                        currentSeq = payload.latestWsSeq
                                        onCursorAdvance(currentEpoch, currentSeq)
                                        _events.tryEmit(RealtimeEvent.Resumed(payload.hubEpoch, payload.latestWsSeq))
                                    }
                                } else {
                                    _events.tryEmit(RealtimeEvent.FrameReceived(decoded))
                                }
                            }
                            is Frame.Binary -> {
                                val audio = runCatching { BinaryAudioFrame.decode(frame.readBytes()) }.getOrNull()
                                if (audio != null) {
                                    _events.tryEmit(RealtimeEvent.AudioReceived(audio))
                                }
                            }
                            else -> Unit
                        }
                    }

                    val closeReason: CloseReason? = session.closeReason.await()
                    if (closeReason?.code == CLOSE_DEVICE_REVOKED) {
                        revoked = true
                    }
                } catch (c: CancellationException) {
                    throw c
                } catch (_: Exception) {
                    // Reconnect with bounded backoff below.
                } finally {
                    activeSession = null
                }

                if (revoked) {
                    _state.value = RealtimeConnectionState.REVOKED
                    _events.tryEmit(RealtimeEvent.DeviceRevoked)
                    onDeviceRevoked()
                    break
                }

                _state.value = RealtimeConnectionState.DISCONNECTED
                delay(backoffMs)
                backoffMs = (backoffMs * 2).coerceAtMost(30_000L)
            }
        }
    }

    fun disconnect() {
        loopJob?.cancel()
        loopJob = null
        val session = activeSession
        activeSession = null
        if (session != null) {
            runCatching {
                kotlinx.coroutines.runBlocking {
                    session.close(CloseReason(CloseReason.Codes.NORMAL, "closed"))
                }
            }
        }
        _state.value = RealtimeConnectionState.DISCONNECTED
    }

    suspend fun sendJsonFrame(
        stream: String,
        type: String,
        sessionId: String? = null,
        payload: JsonElement? = null,
    ): Boolean = sendMutex.withLock {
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

    suspend fun sendAudioFrame(frame: BinaryAudioFrame): Boolean = sendMutex.withLock {
        val session = activeSession ?: return@withLock false
        val bytes = BinaryAudioFrame.encode(frame)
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
}
