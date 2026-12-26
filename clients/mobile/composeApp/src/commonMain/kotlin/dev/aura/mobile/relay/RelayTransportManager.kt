package dev.aura.mobile.relay

import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.security.PairedDeviceState
import io.ktor.client.HttpClient
import io.ktor.client.engine.HttpClientEngine
import io.ktor.client.engine.HttpClientEngineBase
import io.ktor.client.engine.HttpClientEngineCapability
import io.ktor.client.engine.HttpClientEngineConfig
import io.ktor.client.plugins.HttpTimeout
import io.ktor.client.plugins.HttpTimeoutCapability
import io.ktor.client.plugins.websocket.WebSocketCapability
import io.ktor.client.plugins.websocket.DefaultClientWebSocketSession
import io.ktor.client.plugins.websocket.WebSockets
import io.ktor.client.plugins.websocket.webSocketSession
import io.ktor.client.request.HttpRequestData
import io.ktor.client.request.HttpResponseData
import io.ktor.client.request.header
import io.ktor.client.request.url
import io.ktor.http.HttpHeaders
import io.ktor.http.Url
import io.ktor.utils.io.InternalAPI
import io.ktor.websocket.CloseReason
import io.ktor.websocket.Frame
import io.ktor.websocket.close
import io.ktor.websocket.readText
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.coroutines.withTimeoutOrNull
import kotlin.time.TimeSource

data class RelayRouteConfig(
    val originHost: String,
    val relayUrl: String,
    val routeId: String,
    val staticPubKey32: ByteArray,
    val isSyntheticOnly: Boolean,
)

fun PairedDeviceState.toRelayRouteConfig(): RelayRouteConfig? {
    val rUrl = relayUrl?.trim()?.takeIf { it.isNotEmpty() } ?: return null
    val rId = relayRouteId?.trim()?.lowercase()?.takeIf { RelayProtocol.isValidRouteId(it) } ?: return null
    val rpkStr = relayStaticPubKeyB64?.trim()?.takeIf { it.isNotEmpty() } ?: return null
    val rpk = try {
        decodeRelayPubKey(rpkStr)
    } catch (_: IllegalArgumentException) {
        return null
    }
    val host = try {
        Url(baseUrl).host.lowercase()
    } catch (_: Exception) {
        return null
    }
    return RelayRouteConfig(
        originHost = host,
        relayUrl = RelayProtocol.normalizeRelayWssUrl(rUrl, allowLoopbackWs = true),
        routeId = rId,
        staticPubKey32 = rpk,
        isSyntheticOnly = RelayProtocol.isRelaySyntheticHost(host),
    )
}

internal fun decodeRelayPubKey(encoded: String): ByteArray {
    val trimmed = encoded.trim()
    val raw = try {
        PlatformCrypto.base64UrlDecode(trimmed)
    } catch (_: Exception) {
        PlatformCrypto.base64Decode(trimmed)
    }
    require(raw.size == 32 && !RelayProtocol.isAllZeroBytes(raw)) {
        "invalid relay static X25519 public key"
    }
    return raw
}

interface RelayWireDialer {
    suspend fun dial(route: RelayRouteConfig, scope: CoroutineScope): RelayMuxSession
    fun close() {}
}

internal class NoiseWsFrameTransport(
    private val wsSession: DefaultClientWebSocketSession,
    private val noiseSession: NoiseTransportSession,
    private val maxPlainBytes: Int,
) : MuxFrameTransport {
    private val sendMutex = Mutex()
    private val closeMutex = Mutex()
    private var closed: Boolean = false

    override suspend fun readFrame(): ByteArray {
        while (true) {
            val frame = wsSession.incoming.receiveCatching().getOrNull()
                ?: throw RelayProtocolException("relay websocket closed")
            when (frame) {
                is Frame.Binary -> {
                    return noiseSession.recv.decrypt(frame.data)
                }
                is Frame.Close -> {
                    throw RelayProtocolException("relay websocket closed by peer")
                }
                else -> continue
            }
        }
    }

    override suspend fun writeFrame(frame: ByteArray) = sendMutex.withLock {
        if (frame.size > maxPlainBytes) {
            throw RelayProtocolException("mux frame exceeds relay transport limit")
        }
        val ciphertext = noiseSession.send.encrypt(frame)
        wsSession.send(Frame.Binary(fin = true, data = ciphertext))
    }

    override suspend fun close() = withContext(NonCancellable) {
        val shouldClose = closeMutex.withLock {
            if (closed) {
                false
            } else {
                closed = true
                noiseSession.zero()
                true
            }
        }
        if (!shouldClose) return@withContext
        try {
            wsSession.close(CloseReason(CloseReason.Codes.NORMAL, "closed"))
        } catch (_: Exception) {
        }
    }
}

class KtorRelayWireDialer(
    directEngine: HttpClientEngine,
    private val handshakeTimeoutMs: Long = 15_000L,
) : RelayWireDialer {
    private val relayClient = HttpClient(directEngine) {
        install(HttpTimeout) {
            connectTimeoutMillis = 15_000L
            requestTimeoutMillis = 30_000L
            socketTimeoutMillis = 90_000L
        }
        install(WebSockets)
        expectSuccess = false
    }

    override suspend fun dial(route: RelayRouteConfig, scope: CoroutineScope): RelayMuxSession {
        if (!isRelayCryptoSupported()) {
            throw RelayUnavailableOnPlatformException()
        }
        val wsUrl = RelayProtocol.buildClientWebSocketUrl(route.relayUrl)
        val wsSession = withTimeout(handshakeTimeoutMs) {
            relayClient.webSocketSession {
                url(wsUrl)
                header(HttpHeaders.SecWebSocketProtocol, RelayProtocol.SUBPROTOCOL)
            }
        }
        try {
            val ready = withTimeout(handshakeTimeoutMs) {
                performRelayControlHandshake(wsSession, route.routeId)
            }
            val initiator = NoiseNKInitiator(route.routeId, route.staticPubKey32)
            val msg1 = initiator.writeMsg1()
            withTimeout(handshakeTimeoutMs) {
                wsSession.send(Frame.Binary(fin = true, data = msg1))
            }
            val msg2 = withTimeout(handshakeTimeoutMs) {
                readNextBinaryFrame(wsSession)
            }
            val noiseSession = initiator.readMsg2(msg2)
            val maxFrame = if (ready.maxFrameBytes > RelayProtocol.DAEMON_FRAME_HEADER_SIZE + NoiseNKConstants.TAG_SIZE) {
                ready.maxFrameBytes
            } else {
                RelayProtocol.DEFAULT_MAX_FRAME_BYTES
            }
            val maxPlain = maxFrame - RelayProtocol.DAEMON_FRAME_HEADER_SIZE - NoiseNKConstants.TAG_SIZE
            val frameTransport = NoiseWsFrameTransport(wsSession, noiseSession, maxPlain)
            val mux = RelayMuxSession(transport = frameTransport, parentScope = scope)
            mux.start()
            return mux
        } catch (c: CancellationException) {
            withContext(NonCancellable) {
                closeQuietly(wsSession)
            }
            throw c
        } catch (e: Exception) {
            closeQuietly(wsSession)
            throw e
        }
    }

    override fun close() {
        relayClient.close()
    }

    private suspend fun performRelayControlHandshake(
        wsSession: DefaultClientWebSocketSession,
        routeId: String,
    ): RelayClientReadyMessage {
        val connectJson = AuraWireJson.encodeToString(
            RelayClientConnectMessage.serializer(),
            RelayClientConnectMessage(type = RelayProtocol.MSG_TYPE_CONNECT, routeId = routeId),
        )
        wsSession.send(Frame.Text(connectJson))

        while (true) {
            val frame = wsSession.incoming.receiveCatching().getOrNull()
            if (frame == null) {
                throw mapCloseReasonToException(wsSession)
            }
            when (frame) {
                is Frame.Text -> {
                    val text = frame.readText()
                    val env = AuraWireJson.decodeFromString(RelayControlEnvelope.serializer(), text)
                    when (env.type) {
                        RelayProtocol.MSG_TYPE_POW_CHALLENGE -> {
                            val challenge = AuraWireJson.decodeFromString(RelayPoWChallengeMessage.serializer(), text)
                            val nonceRaw = HexCodec.decodeLower(challenge.nonce)
                            val powNonce = RelayProtocol.solvePow(nonceRaw, challenge.powBits)
                            val solveJson = AuraWireJson.encodeToString(
                                RelayPoWSolveMessage.serializer(),
                                RelayPoWSolveMessage(type = RelayProtocol.MSG_TYPE_POW_SOLVE, powNonce = powNonce),
                            )
                            wsSession.send(Frame.Text(solveJson))
                        }
                        RelayProtocol.MSG_TYPE_READY -> {
                            return AuraWireJson.decodeFromString(RelayClientReadyMessage.serializer(), text)
                        }
                        else -> throw RelayProtocolException("unexpected relay control frame: ${env.type}")
                    }
                }
                is Frame.Close -> throw mapCloseReasonToException(wsSession)
                else -> continue
            }
        }
    }

    private suspend fun readNextBinaryFrame(wsSession: DefaultClientWebSocketSession): ByteArray {
        while (true) {
            val frame = wsSession.incoming.receiveCatching().getOrNull()
            if (frame == null) {
                throw mapCloseReasonToException(wsSession)
            }
            when (frame) {
                is Frame.Binary -> return frame.data
                is Frame.Close -> throw mapCloseReasonToException(wsSession)
                else -> continue
            }
        }
    }

    private suspend fun mapCloseReasonToException(wsSession: DefaultClientWebSocketSession): Exception {
        val reason = withTimeoutOrNull(500L) { wsSession.closeReason.await() }
        return when (reason?.code) {
            RelayProtocol.CLOSE_CODE_DAEMON_OFFLINE -> RelayDaemonOfflineException()
            RelayProtocol.CLOSE_CODE_RATE_LIMITED -> RelayProtocolException("Relay rate limit reached. Try again shortly.")
            RelayProtocol.CLOSE_CODE_AUTH_FAILED -> RelayProtocolException("Relay authentication failed.")
            RelayProtocol.CLOSE_CODE_BAD_REQUEST -> RelayProtocolException("Relay rejected connection request.")
            else -> RelayProtocolException("Relay connection closed${reason?.message?.takeIf { it.isNotBlank() }?.let { ": $it" } ?: ""}")
        }
    }

    private suspend fun closeQuietly(wsSession: DefaultClientWebSocketSession) {
        try {
            wsSession.close(CloseReason(CloseReason.Codes.NORMAL, "handshake_aborted"))
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
        }
    }
}

class RelayTransportManager(
    private val dialer: RelayWireDialer,
    private val directConnectBudgetMs: Long = DEFAULT_DIRECT_CONNECT_BUDGET_MS,
    private val relayStickinessMs: Long = DEFAULT_RELAY_STICKINESS_MS,
    private val directProbeCooldownMs: Long = DEFAULT_DIRECT_PROBE_COOLDOWN_MS,
    private val nowMs: () -> Long = defaultMonotonicNowMs(),
    private val isCryptoSupported: () -> Boolean = { isRelayCryptoSupported() },
) {
    constructor(
        directEngine: HttpClientEngine,
        directConnectBudgetMs: Long = DEFAULT_DIRECT_CONNECT_BUDGET_MS,
        relayStickinessMs: Long = DEFAULT_RELAY_STICKINESS_MS,
    ) : this(
        dialer = KtorRelayWireDialer(directEngine),
        directConnectBudgetMs = directConnectBudgetMs,
        relayStickinessMs = relayStickinessMs,
    )

    companion object {
        const val DEFAULT_DIRECT_CONNECT_BUDGET_MS = 3_000L
        const val DEFAULT_RELAY_STICKINESS_MS = 60_000L
        const val DEFAULT_DIRECT_PROBE_COOLDOWN_MS = 10_000L

        private fun defaultMonotonicNowMs(): () -> Long {
            val mark = TimeSource.Monotonic.markNow()
            return { mark.elapsedNow().inWholeMilliseconds }
        }
    }

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    private val mu = Mutex()

    private val persistentRoutesByHost = LinkedHashMap<String, RelayRouteConfig>()
    private val persistentRoutesByRouteId = LinkedHashMap<String, RelayRouteConfig>()
    private var transientRoute: RelayRouteConfig? = null

    private val activeSessions = LinkedHashMap<String, RelayMuxSession>()
    private val stickyRelayUntilByHost = LinkedHashMap<String, Long>()
    private val lastProbeAtByHost = LinkedHashMap<String, Long>()
    private val probeInFlightHosts = HashSet<String>()

    private val _activeTransportMode = MutableStateFlow(ActiveTransportMode.OFFLINE)
    val activeTransportMode: StateFlow<ActiveTransportMode> = _activeTransportMode.asStateFlow()

    val directBudgetMs: Long
        get() = directConnectBudgetMs

    suspend fun registerTransientRoute(
        originUrl: String,
        relayUrl: String,
        routeId: String,
        staticPubKeyB64Url: String,
    ) {
        if (!isCryptoSupported()) {
            throw RelayUnavailableOnPlatformException()
        }
        val normalizedRelay = RelayProtocol.normalizeRelayWssUrl(relayUrl, allowLoopbackWs = true)
        val normalizedRouteId = routeId.trim().lowercase()
        require(RelayProtocol.isValidRouteId(normalizedRouteId)) { "invalid route_id" }
        val rpk = decodeRelayPubKey(staticPubKeyB64Url)
        val host = Url(originUrl).host.lowercase()
        val cfg = RelayRouteConfig(
            originHost = host,
            relayUrl = normalizedRelay,
            routeId = normalizedRouteId,
            staticPubKey32 = rpk,
            isSyntheticOnly = RelayProtocol.isRelaySyntheticHost(host),
        )
        mu.withLock {
            transientRoute = cfg
        }
    }

    suspend fun clearTransientRoute() {
        val oldRoute = mu.withLock {
            val prev = transientRoute
            transientRoute = null
            prev
        }
        if (oldRoute != null) {
            val stillPersistent = mu.withLock { persistentRoutesByRouteId.containsKey(oldRoute.routeId) }
            if (!stillPersistent) {
                closeSessionForRoute(oldRoute.routeId)
            }
        }
    }

    suspend fun setPersistentRoute(route: RelayRouteConfig?) {
        val sessionsToClose = ArrayList<RelayMuxSession>()
        mu.withLock {
            val prevRoutes = HashMap(persistentRoutesByRouteId)
            val prevIds = (prevRoutes.keys + activeSessions.keys).toSet()
            persistentRoutesByHost.clear()
            persistentRoutesByRouteId.clear()
            if (route != null) {
                persistentRoutesByHost[route.originHost.lowercase()] = route
                persistentRoutesByRouteId[route.routeId] = route
                val syntheticHost = "${route.routeId}${RelayProtocol.SYNTHETIC_HOST_SUFFIX}"
                persistentRoutesByHost[syntheticHost] = route
            }
            val transient = transientRoute
            for (oldId in prevIds) {
                val prevRoute = prevRoutes[oldId]
                val sameAsNewPersistent = route != null &&
                    oldId == route.routeId &&
                    prevRoute != null &&
                    prevRoute.relayUrl == route.relayUrl &&
                    prevRoute.staticPubKey32.contentEquals(route.staticPubKey32)
                val sameAsTransient = transient != null &&
                    transient.routeId == oldId &&
                    (route == null || (transient.relayUrl == route.relayUrl && transient.staticPubKey32.contentEquals(route.staticPubKey32)))
                if (!sameAsNewPersistent && !sameAsTransient) {
                    activeSessions.remove(oldId)?.let { sessionsToClose.add(it) }
                }
            }
        }
        for (sess in sessionsToClose) {
            sess.close()
        }
    }

    suspend fun clearAllRoutes() {
        val sessionsToClose = mu.withLock {
            transientRoute = null
            persistentRoutesByHost.clear()
            persistentRoutesByRouteId.clear()
            stickyRelayUntilByHost.clear()
            lastProbeAtByHost.clear()
            val list = activeSessions.values.toList()
            activeSessions.clear()
            list
        }
        for (sess in sessionsToClose) {
            sess.close()
        }
        _activeTransportMode.value = ActiveTransportMode.OFFLINE
    }

    suspend fun resolveRouteForHost(host: String): RelayRouteConfig? {
        val lower = host.trim().lowercase()
        val syntheticRouteId = RelayProtocol.extractRouteIdFromSyntheticHost(lower)
        return mu.withLock {
            val transient = transientRoute
            if (transient != null) {
                if (transient.originHost == lower || (syntheticRouteId != null && transient.routeId == syntheticRouteId)) {
                    return@withLock transient
                }
            }
            persistentRoutesByHost[lower]
                ?: syntheticRouteId?.let { persistentRoutesByRouteId[it] }
        }
    }

    suspend fun getOrConnectSession(route: RelayRouteConfig): RelayMuxSession =
        getOrConnectSessionWithReuseInfo(route).first

    internal suspend fun getOrConnectSessionWithReuseInfo(route: RelayRouteConfig): Pair<RelayMuxSession, Boolean> {
        if (!isCryptoSupported()) {
            throw RelayUnavailableOnPlatformException()
        }
        mu.withLock {
            val existing = activeSessions[route.routeId]
            if (existing != null && !existing.isClosed) {
                return existing to true
            }
            activeSessions.remove(route.routeId)
        }
        val dialed = dialer.dial(route, scope)
        val (winner, superseded, reused) = mu.withLock {
            val current = activeSessions[route.routeId]
            if (current != null && !current.isClosed) {
                Triple(current, dialed, true)
            } else {
                activeSessions[route.routeId] = dialed
                Triple(dialed, null, false)
            }
        }
        if (superseded != null) {
            superseded.close()
        }
        return winner to reused
    }

    suspend fun invalidateSession(routeId: String, session: RelayMuxSession) {
        val shouldClose = mu.withLock {
            if (activeSessions[routeId] === session) {
                activeSessions.remove(routeId)
                true
            } else {
                false
            }
        }
        if (shouldClose) {
            session.close()
        }
    }

    suspend fun isStickyRelay(host: String): Boolean {
        val lower = host.trim().lowercase()
        val now = nowMs()
        return mu.withLock {
            val until = stickyRelayUntilByHost[lower] ?: return@withLock false
            if (now < until) {
                true
            } else {
                stickyRelayUntilByHost.remove(lower)
                false
            }
        }
    }

    suspend fun markRelaySticky(host: String) {
        val lower = host.trim().lowercase()
        val until = nowMs() + relayStickinessMs
        mu.withLock {
            stickyRelayUntilByHost[lower] = until
        }
    }

    suspend fun clearRelaySticky(host: String) {
        val lower = host.trim().lowercase()
        mu.withLock {
            stickyRelayUntilByHost.remove(lower)
        }
    }

    suspend fun resetRelayStickiness() {
        mu.withLock {
            stickyRelayUntilByHost.clear()
        }
    }

    fun triggerBackgroundDirectProbe(host: String, probe: suspend () -> Boolean) {
        val lower = host.trim().lowercase()
        scope.launch {
            val shouldRun = mu.withLock {
                val now = nowMs()
                val last = lastProbeAtByHost[lower] ?: Long.MIN_VALUE
                if (lower in probeInFlightHosts || (last != Long.MIN_VALUE && now - last < directProbeCooldownMs)) {
                    false
                } else {
                    probeInFlightHosts.add(lower)
                    lastProbeAtByHost[lower] = now
                    true
                }
            }
            if (!shouldRun) return@launch
            try {
                val reachable = withTimeoutOrNull(directConnectBudgetMs) {
                    try {
                        probe()
                    } catch (c: CancellationException) {
                        throw c
                    } catch (_: Exception) {
                        false
                    }
                } == true
                if (reachable) {
                    clearRelaySticky(lower)
                }
            } finally {
                mu.withLock { probeInFlightHosts.remove(lower) }
            }
        }
    }

    fun recordTransportMode(mode: ActiveTransportMode) {
        _activeTransportMode.value = mode
    }

    suspend fun closeSessionForRoute(routeId: String) {
        val sess = mu.withLock { activeSessions.remove(routeId) }
        sess?.close()
    }

    suspend fun createIsolatedRelayEngine(route: RelayRouteConfig): RelayHttpClientEngine {
        if (!isCryptoSupported()) {
            throw RelayUnavailableOnPlatformException()
        }
        val nonClosingDialer = object : RelayWireDialer {
            override suspend fun dial(route: RelayRouteConfig, scope: CoroutineScope): RelayMuxSession =
                dialer.dial(route, scope)
        }
        val isolatedManager = RelayTransportManager(
            dialer = nonClosingDialer,
            directConnectBudgetMs = directConnectBudgetMs,
            relayStickinessMs = relayStickinessMs,
            directProbeCooldownMs = directProbeCooldownMs,
            nowMs = nowMs,
            isCryptoSupported = isCryptoSupported,
        )
        isolatedManager.setPersistentRoute(route)
        val syntheticOnlyDirect = object : HttpClientEngineBase("aura-relay-isolated-direct") {
            override val config: HttpClientEngineConfig = HttpClientEngineConfig()
            override val supportedCapabilities: Set<HttpClientEngineCapability<*>> = setOf(
                HttpTimeoutCapability,
                WebSocketCapability,
            )

            @InternalAPI
            override suspend fun execute(data: HttpRequestData): HttpResponseData {
                throw RelayProtocolException("Isolated relay verifier cannot dial direct transport")
            }
        }
        return RelayHttpClientEngine(
            directDelegate = syntheticOnlyDirect,
            relayManager = isolatedManager,
        )
    }

    fun close() {
        scope.launch(NonCancellable) {
            try {
                clearAllRoutes()
            } finally {
                dialer.close()
                scope.cancel()
            }
        }
    }
}
