package dev.aura.mobile.relay

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.PairingUri
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.domain.PairPollOutcome
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.network.RealtimeEvent
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.IdentityProof
import dev.aura.mobile.protocol.PairRedeemResponse
import dev.aura.mobile.protocol.PairStatusResponse
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnlockSignature
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withTimeout
import org.bouncycastle.crypto.generators.Ed25519KeyPairGenerator
import org.bouncycastle.crypto.params.Ed25519KeyGenerationParameters
import org.bouncycastle.crypto.params.Ed25519PrivateKeyParameters
import org.bouncycastle.crypto.params.Ed25519PublicKeyParameters
import org.bouncycastle.crypto.signers.Ed25519Signer
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.io.IOException
import java.security.SecureRandom
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong

class RelayTransportTest {

    private class FakeHardwareKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey =
            DevicePublicKey(
                "ecdsa_p256",
                "BEBkftPV3zvjUuI0oiqndHieQffXL5C8Fh3ItAuxbeRNMwtjjMQCQSXdOnt4qvsKTvXp6C1f0xa8Xy8v/lWsBAA=",
            )

        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature = UnlockSignature("asn1_der", PlatformCrypto.base64Encode(ByteArray(64) { 9 }))

        override suspend fun deleteUnlockKey() = Unit
    }

    private class InMemoryCredentialStore : SecureCredentialStore {
        var current: PairedDeviceState? = null
        override suspend fun load(): PairedDeviceState? = current
        override suspend fun save(state: PairedDeviceState) {
            current = state
        }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
            current = current?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
        }
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) = Unit
        override suspend fun wipeAll() {
            current = null
        }
    }

    private class InProcessNoisePipeTransport(
        private val inbound: Channel<ByteArray>,
        private val outbound: Channel<ByteArray>,
        private val noiseSession: NoiseTransportSession,
    ) : MuxFrameTransport {
        private val sendMu = Mutex()
        private val recvMu = Mutex()

        override suspend fun readFrame(): ByteArray = recvMu.withLock {
            val cipher = inbound.receiveCatching().getOrNull()
                ?: throw RelayProtocolException("in-process relay pipe closed")
            noiseSession.recv.decrypt(cipher)
        }

        override suspend fun writeFrame(frame: ByteArray) = sendMu.withLock {
            val cipher = noiseSession.send.encrypt(frame)
            outbound.send(cipher)
        }

        override suspend fun close() {
            noiseSession.zero()
            inbound.close()
            outbound.close()
        }
    }

    private class InProcessRelayHarness(
        val edPriv: Ed25519PrivateKeyParameters,
        val edPub: ByteArray,
        val rpkPub: ByteArray,
        val rpkPriv: ByteArray,
        val routeId: String,
        val onHttp: suspend (RelayMuxStream, MuxOpenHttpPayload) -> Unit,
        val onWs: suspend (RelayMuxStream, MuxOpenWsPayload) -> Unit,
    ) : RelayWireDialer {
        val dialCount = AtomicInteger(0)
        @Volatile
        var daemonOffline: Boolean = false
        private val daemonSessions = ArrayList<RelayMuxSession>()

        override suspend fun dial(route: RelayRouteConfig, scope: CoroutineScope): RelayMuxSession {
            dialCount.incrementAndGet()
            if (daemonOffline) {
                throw RelayDaemonOfflineException()
            }
            val initiator = NoiseNKInitiator(route.routeId, route.staticPubKey32)
            val responder = NoiseNKResponder(routeId, rpkPub, rpkPriv, null)
            val msg1 = initiator.writeMsg1()
            responder.readMsg1(msg1)
            val (msg2, daemonNoise) = responder.writeMsg2()
            val clientNoise = initiator.readMsg2(msg2)

            val c2d = Channel<ByteArray>(capacity = 128)
            val d2c = Channel<ByteArray>(capacity = 128)

            val daemonMux = RelayMuxSession(
                transport = InProcessNoisePipeTransport(c2d, d2c, daemonNoise),
                parentScope = scope,
                callbacks = RelayMuxCallbacks(onOpenHttp = onHttp, onOpenWs = onWs),
            )
            daemonSessions.add(daemonMux)
            daemonMux.start()

            val clientMux = RelayMuxSession(
                transport = InProcessNoisePipeTransport(d2c, c2d, clientNoise),
                parentScope = scope,
            )
            clientMux.start()
            return clientMux
        }

        override fun close() {
            runBlocking {
                for (s in daemonSessions) {
                    s.close()
                }
            }
        }
    }

    private fun createIdentityFixtures(): Triple<Ed25519PrivateKeyParameters, ByteArray, Pair<ByteArray, ByteArray>> {
        val kpg = Ed25519KeyPairGenerator()
        kpg.init(Ed25519KeyGenerationParameters(SecureRandom()))
        val kp = kpg.generateKeyPair()
        val edPriv = kp.private as Ed25519PrivateKeyParameters
        val edPub = (kp.public as Ed25519PublicKeyParameters).encoded
        val xPair = PlatformCrypto.x25519GenerateKeyPair()
        return Triple(edPriv, edPub, xPair)
    }

    private fun signEd25519(priv: Ed25519PrivateKeyParameters, message: ByteArray): ByteArray {
        val signer = Ed25519Signer()
        signer.init(true, priv)
        signer.update(message, 0, message.size)
        return signer.generateSignature()
    }

    @Test
    fun pairingUriParsesDirectRelayHybridAndRejectsMalformedRelayParams() {
        val (_, edPub, xPair) = createIdentityFixtures()
        val fp = AuraCrypto.computeFingerprint(edPub)
        val routeId = RelayProtocol.deriveRouteId(edPub)
        val rpkB64Url = PlatformCrypto.base64UrlEncode(xPair.first)
        val code = "abcd2345-efgh6723ijkl4567"

        val directUri = PairingUri.parse(
            "aura://pair?v=1&code=$code&fp=$fp&url=https%3A%2F%2Faura.example.com",
        )
        assertFalse(directUri.hasRelay)
        assertFalse(directUri.isRelayOnly)
        assertNull(directUri.relayUrl)
        assertNull(directUri.relayRouteId)
        assertNull(directUri.relayStaticPubKeyB64Url)

        val relayOnlyUri = PairingUri.parse(
            "aura://pair?v=1&code=$code&fp=$fp&url=https%3A%2F%2F$routeId.relay.aura.internal" +
                "&relay=wss%3A%2F%2Frelay.example.com&route=$routeId&rpk=$rpkB64Url",
        )
        assertTrue(relayOnlyUri.hasRelay)
        assertTrue(relayOnlyUri.isRelayOnly)
        assertEquals("wss://relay.example.com", relayOnlyUri.relayUrl)
        assertEquals(routeId, relayOnlyUri.relayRouteId)
        assertEquals(rpkB64Url, relayOnlyUri.relayStaticPubKeyB64Url)

        val hybridUri = PairingUri.parse(
            "aura://pair?v=1&code=$code&fp=$fp&url=https%3A%2F%2Faura.example.com" +
                "&relay=ws%3A%2F%2F127.0.0.1%3A8443&route=$routeId&rpk=$rpkB64Url",
        )
        assertTrue(hybridUri.hasRelay)
        assertFalse(hybridUri.isRelayOnly)
        assertEquals("ws://127.0.0.1:8443", hybridUri.relayUrl)

        val badUris = listOf(
            "aura://pair?v=1&code=$code&fp=$fp&url=https%3A%2F%2Faura.example.com&relay=wss%3A%2F%2Frelay.example.com&route=$routeId",
            "aura://pair?v=1&code=$code&fp=$fp&url=https%3A%2F%2Faura.example.com&relay=ws%3A%2F%2Frelay.example.com&route=$routeId&rpk=$rpkB64Url",
            "aura://pair?v=1&code=$code&fp=$fp&url=https%3A%2F%2F$routeId.relay.aura.internal",
            "aura://pair?v=1&code=$code&fp=$fp&url=https%3A%2F%2F${"a".repeat(32)}.relay.aura.internal&relay=wss%3A%2F%2Frelay.example.com&route=$routeId&rpk=$rpkB64Url",
            "aura://pair?v=1&code=$code&fp=$fp&url=https%3A%2F%2Faura.example.com&relay=wss%3A%2F%2Frelay.example.com&route=invalid&rpk=$rpkB64Url",
            "aura://pair?v=1&code=$code&fp=$fp&url=https%3A%2F%2Faura.example.com&relay=wss%3A%2F%2Frelay.example.com&route=$routeId&rpk=short",
        )
        for (bad in badUris) {
            try {
                PairingUri.parse(bad)
                fail("expected malformed relay URI to fail: $bad")
            } catch (_: IllegalArgumentException) {
            }
        }
    }

    @Test
    fun syntheticRelayHostNeverLeaksToDirectDelegateEngine() = runBlocking {
        val (_, edPub, _) = createIdentityFixtures()
        val routeId = RelayProtocol.deriveRouteId(edPub)
        val directCalls = AtomicInteger(0)
        val directMock = MockEngine { _ ->
            directCalls.incrementAndGet()
            respond("{}", HttpStatusCode.OK, headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()))
        }
        val dummyDialer = object : RelayWireDialer {
            override suspend fun dial(route: RelayRouteConfig, scope: CoroutineScope): RelayMuxSession {
                throw RelayDaemonOfflineException()
            }
        }
        val relayManager = RelayTransportManager(dialer = dummyDialer)
        val engine = RelayHttpClientEngine(directDelegate = directMock, relayManager = relayManager)
        val api = AuraApiClient(engine = engine)
        try {
            try {
                api.getIdentity("https://$routeId.relay.aura.internal", "0123456789abcdef0123456789abcdef")
                fail("expected unregistered synthetic host to fail closed")
            } catch (_: RelayProtocolException) {
            }
            assertEquals("direct engine must never be called for *.relay.aura.internal", 0, directCalls.get())
        } finally {
            api.close()
        }
    }

    @Test
    fun hybridDirectFirstFallsBackToRelayWithStickinessAndBackgroundProbe() = runBlocking {
        val (edPriv, edPub, xPair) = createIdentityFixtures()
        val routeId = RelayProtocol.deriveRouteId(edPub)

        val fakeNow = AtomicLong(1_000L)
        val directReachable = AtomicBoolean(false)
        val directCalls = AtomicInteger(0)
        val relayHttpCalls = AtomicInteger(0)

        val directMock = MockEngine { req ->
            directCalls.incrementAndGet()
            if (!directReachable.get()) {
                throw IOException("direct network unreachable")
            }
            if (req.url.encodedPath == "/v1/app/sessions") {
                respond(
                    """{"sessions":[]}""",
                    HttpStatusCode.OK,
                    headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
            } else {
                respond("{}", HttpStatusCode.OK, headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()))
            }
        }

        val harness = InProcessRelayHarness(
            edPriv = edPriv,
            edPub = edPub,
            rpkPub = xPair.first,
            rpkPriv = xPair.second,
            routeId = routeId,
            onHttp = { st, _ ->
                relayHttpCalls.incrementAndGet()
                st.writeHttpRespHead(
                    MuxHttpRespHeadPayload(
                        status = 200,
                        headers = mapOf("Content-Type" to listOf("application/json")),
                    ),
                )
                st.writeData("""{"sessions":[]}""".encodeToByteArray(), eof = true)
                st.finish()
            },
            onWs = { st, _ -> st.finish() },
        )

        val relayManager = RelayTransportManager(
            dialer = harness,
            directConnectBudgetMs = 1_000L,
            relayStickinessMs = 60_000L,
            directProbeCooldownMs = 10_000L,
            nowMs = { fakeNow.get() },
        )
        relayManager.setPersistentRoute(
            RelayRouteConfig(
                originHost = "aura.example.com",
                relayUrl = "wss://relay.example.com",
                routeId = routeId,
                staticPubKey32 = xPair.first,
                isSyntheticOnly = false,
            ),
        )
        val engine = RelayHttpClientEngine(directDelegate = directMock, relayManager = relayManager)
        val api = AuraApiClient(engine = engine)

        try {
            api.listSessions("https://aura.example.com", "aura_dev_tok")
            assertEquals(1, directCalls.get())
            assertEquals(1, relayHttpCalls.get())
            assertEquals(ActiveTransportMode.ENCRYPTED_RELAY_E2EE, relayManager.activeTransportMode.value)
            assertTrue(relayManager.isStickyRelay("aura.example.com"))

            fakeNow.addAndGet(5_000L)
            api.listSessions("https://aura.example.com", "aura_dev_tok")
            assertEquals(2, relayHttpCalls.get())

            fakeNow.addAndGet(61_000L)
            assertFalse(relayManager.isStickyRelay("aura.example.com"))

            directReachable.set(true)
            val beforeDirect = directCalls.get()
            api.listSessions("https://aura.example.com", "aura_dev_tok")
            assertEquals(beforeDirect + 1, directCalls.get())
            assertEquals(2, relayHttpCalls.get())
            assertEquals(ActiveTransportMode.DIRECT_HTTPS, relayManager.activeTransportMode.value)
        } finally {
            api.close()
        }
    }

    @Test
    fun endToEndPairingChunkedUploadAndUntouchedRealtimeClientOverRelay() = runBlocking {
        val (edPriv, edPub, xPair) = createIdentityFixtures()
        val fp = AuraCrypto.computeFingerprint(edPub)
        val routeId = RelayProtocol.deriveRouteId(edPub)
        val rpkB64Url = PlatformCrypto.base64UrlEncode(xPair.first)
        val origin = RelayProtocol.relaySyntheticOrigin(routeId)
        val bindSig = signEd25519(edPriv, RelayProtocol.buildX25519BindingMessage(routeId, xPair.first))

        val uploadedBytesHolder = ArrayList<ByteArray>()
        val wsReceivedText = Channel<String>(capacity = 8)
        val directCalls = AtomicInteger(0)

        val directMock = MockEngine { _ ->
            directCalls.incrementAndGet()
            error("direct engine must never be touched for relay-only pairing")
        }

        val harness = InProcessRelayHarness(
            edPriv = edPriv,
            edPub = edPub,
            rpkPub = xPair.first,
            rpkPriv = xPair.second,
            routeId = routeId,
            onHttp = { st, head ->
                val bodyBuf = ArrayList<ByteArray>()
                var totalBody = 0
                while (true) {
                    val next = st.readDataChunk() ?: break
                    if (next.first.isNotEmpty()) {
                        bodyBuf.add(next.first)
                        totalBody += next.first.size
                    }
                    if (next.second) break
                }
                val reqBody = ByteArray(totalBody)
                var pos = 0
                for (chunk in bodyBuf) {
                    chunk.copyInto(reqBody, pos)
                    pos += chunk.size
                }

                when {
                    head.path.startsWith("/v1/app/identity") -> {
                        val nonce = head.path.substringAfter("nonce=", "").substringBefore("&")
                        val idSig = signEd25519(edPriv, AuraCrypto.buildIdentityChallengeMessage(nonce, origin))
                        val proof = IdentityProof(
                            protocolVersion = 1,
                            fingerprint = fp,
                            publicKeyEd25519 = PlatformCrypto.base64Encode(edPub),
                            publicBaseUrl = origin,
                            nonce = nonce,
                            signature = PlatformCrypto.base64Encode(idSig),
                            relayRouteId = routeId,
                            relayStaticX25519B64 = PlatformCrypto.base64Encode(xPair.first),
                            relayBindingSignatureB64 = PlatformCrypto.base64Encode(bindSig),
                        )
                        val json = AuraWireJson.encodeToString(IdentityProof.serializer(), proof)
                        st.writeHttpRespHead(MuxHttpRespHeadPayload(200, mapOf("Content-Type" to listOf("application/json"))))
                        st.writeData(json.encodeToByteArray(), eof = true)
                    }
                    head.path == "/v1/app/pair/redeem" -> {
                        val resp = PairRedeemResponse("req_1", "poll_tok_1", "2027-01-01T00:00:00Z")
                        val json = AuraWireJson.encodeToString(PairRedeemResponse.serializer(), resp)
                        st.writeHttpRespHead(MuxHttpRespHeadPayload(202, mapOf("Content-Type" to listOf("application/json"))))
                        st.writeData(json.encodeToByteArray(), eof = true)
                    }
                    head.path == "/v1/app/pair/status/req_1" -> {
                        val resp = PairStatusResponse("req_1", "approved", "dev_relay_1", "aura_dev_secret_token")
                        val json = AuraWireJson.encodeToString(PairStatusResponse.serializer(), resp)
                        st.writeHttpRespHead(MuxHttpRespHeadPayload(200, mapOf("Content-Type" to listOf("application/json"))))
                        st.writeData(json.encodeToByteArray(), eof = true)
                    }
                    head.path == "/v1/app/attachments" -> {
                        uploadedBytesHolder.add(reqBody)
                        val json = """{"session_id":"main/app/1","upload_key":"up1","sha256":"${"0".repeat(64)}","kind":"file","primary_artifact_id":"art_chunked_1"}"""
                        st.writeHttpRespHead(MuxHttpRespHeadPayload(200, mapOf("Content-Type" to listOf("application/json"))))
                        st.writeData(json.encodeToByteArray(), eof = true)
                    }
                    else -> {
                        st.writeHttpRespHead(MuxHttpRespHeadPayload(404))
                        st.writeData(ByteArray(0), eof = true)
                    }
                }
                st.finish()
            },
            onWs = { st, head ->
                assertEquals("/v1/app/realtime", head.path)
                st.writeWsAccept()
                st.writeWsMessage(
                    binary = false,
                    data = """{"v":1,"type":"resumed","stream":"system","payload":{"hub_epoch":"ep_relay_1","latest_ws_seq":42}}""".encodeToByteArray(),
                )
                val largeText = "A".repeat(80 * 1024)
                st.writeWsMessage(
                    binary = false,
                    data = """{"v":1,"type":"assistant.delta","stream":"chat","session_id":"s1","payload":{"delta":"$largeText"}}""".encodeToByteArray(),
                )
                val inbound = st.readWsMessage()
                if (inbound != null && !inbound.binary) {
                    wsReceivedText.send(inbound.data.decodeToString())
                }
                st.closeWs(1000, "done")
            },
        )

        val relayManager = RelayTransportManager(dialer = harness)
        val engine = RelayHttpClientEngine(directDelegate = directMock, relayManager = relayManager)
        val api = AuraApiClient(engine = engine)
        val credStore = InMemoryCredentialStore()
        val pairing = PairingCoordinator(api, FakeHardwareKeyStore(), credStore, relayManager = relayManager)

        val pairUri = "aura://pair?v=1&code=abcd2345-efgh6723ijkl4567&fp=$fp" +
            "&url=https%3A%2F%2F$routeId.relay.aura.internal&relay=wss%3A%2F%2Frelay.example.com" +
            "&route=$routeId&rpk=$rpkB64Url"

        val rtScope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        try {
            val verified = pairing.verifyServerFromUri(pairUri)
            val pending = pairing.redeem(verified, "Pixel 9", "android")
            val outcome = pairing.pollOnce(pending)
            assertTrue(outcome is PairPollOutcome.Approved)
            val saved = credStore.load()
            assertNotNull(saved)
            assertEquals("wss://relay.example.com", saved?.relayUrl)
            assertEquals(routeId, saved?.relayRouteId)
            assertEquals(PlatformCrypto.base64Encode(xPair.first), saved?.relayStaticPubKeyB64)

            val payloadBytes = ByteArray(200 * 1024) { (it % 251).toByte() }
            val uploadResp = api.uploadAttachment(
                baseUrl = origin,
                credential = "aura_dev_secret_token",
                sessionId = "main/app/1",
                uploadKey = "up1",
                filename = "large.bin",
                mimeType = "application/octet-stream",
                bytes = payloadBytes,
            )
            assertEquals("art_chunked_1", uploadResp.primaryArtifactId)
            assertEquals(1, uploadedBytesHolder.size)
            assertArrayEquals(payloadBytes, uploadedBytesHolder[0])

            val realtime = AuraRealtimeClient(httpClient = api.httpClient)
            val events = ArrayList<RealtimeEvent>()
            val collectorJob = rtScope.launch {
                realtime.controlEvents.collect { events.add(it) }
            }
            realtime.connect(rtScope, origin, "aura_dev_secret_token")
            withTimeout(5_000L) {
                realtime.state.first { it == RealtimeConnectionState.CONNECTED }
            }
            withTimeout(5_000L) {
                while (events.size < 2) {
                    kotlinx.coroutines.delay(20L)
                }
            }
            assertTrue(events[0] is RealtimeEvent.Resumed)
            val resumed = events[0] as RealtimeEvent.Resumed
            assertEquals("ep_relay_1", resumed.hubEpoch)
            assertEquals(42L, resumed.latestWsSeq)
            assertTrue(events[1] is RealtimeEvent.FrameReceived)
            val deltaFrame = (events[1] as RealtimeEvent.FrameReceived).frame
            assertEquals("assistant.delta", deltaFrame.type)
            assertTrue(deltaFrame.payload.toString().length > 80 * 1024)

            realtime.sendJsonFrame("chat", "client.ping", "s1", AuraWireJson.parseToJsonElement("{}"))
            val echoed = withTimeout(5_000L) { wsReceivedText.receive() }
            assertTrue(echoed.contains("client.ping"))

            realtime.disconnect()
            collectorJob.cancel()
            assertEquals(0, directCalls.get())
            assertEquals(1, harness.dialCount.get())
        } finally {
            rtScope.cancel()
            api.close()
        }
    }

    @Test
    fun daemonOffline4404AndUnsupportedPlatformFailClosedCleanly() = runBlocking {
        val (edPriv, edPub, xPair) = createIdentityFixtures()
        val fp = AuraCrypto.computeFingerprint(edPub)
        val routeId = RelayProtocol.deriveRouteId(edPub)
        val rpkB64Url = PlatformCrypto.base64UrlEncode(xPair.first)

        val offlineHarness = InProcessRelayHarness(
            edPriv = edPriv,
            edPub = edPub,
            rpkPub = xPair.first,
            rpkPriv = xPair.second,
            routeId = routeId,
            onHttp = { st, _ -> st.finish() },
            onWs = { st, _ -> st.finish() },
        ).apply { daemonOffline = true }

        val relayManager = RelayTransportManager(dialer = offlineHarness)
        val engine = RelayHttpClientEngine(
            directDelegate = MockEngine { error("unreachable") },
            relayManager = relayManager,
        )
        val api = AuraApiClient(engine = engine)
        val pairing = PairingCoordinator(api, FakeHardwareKeyStore(), InMemoryCredentialStore(), relayManager = relayManager)
        val pairUri = "aura://pair?v=1&code=abcd2345-efgh6723ijkl4567&fp=$fp" +
            "&url=https%3A%2F%2F$routeId.relay.aura.internal&relay=wss%3A%2F%2Frelay.example.com" +
            "&route=$routeId&rpk=$rpkB64Url"

        try {
            try {
                pairing.verifyServerFromUri(pairUri)
                fail("expected RelayDaemonOfflineException when daemon is offline")
            } catch (e: RelayDaemonOfflineException) {
                assertTrue(e.message.orEmpty().contains("offline", ignoreCase = true))
            }

            val iosPairing = PairingCoordinator(
                api = api,
                hardwareKeyStore = FakeHardwareKeyStore(),
                credentialStore = InMemoryCredentialStore(),
                relayManager = RelayTransportManager(dialer = offlineHarness, isCryptoSupported = { false }),
                isCryptoSupported = { false },
            )
            try {
                iosPairing.verifyServerFromUri(pairUri)
                fail("expected RelayUnavailableOnPlatformException when platform crypto is unsupported")
            } catch (e: RelayUnavailableOnPlatformException) {
                assertTrue(e.message.orEmpty().contains("Encrypted Relay", ignoreCase = true))
            }
        } finally {
            api.close()
        }
    }

    @Test
    fun legacyPairedDeviceStateJsonDeserializesWithNullRelayFields() {
        val legacyJson = """
            {
              "baseUrl": "https://aura.example.com",
              "serverFingerprint": "sha256:${"a".repeat(64)}",
              "deviceId": "dev_legacy",
              "credential": "aura_dev_tok",
              "deviceName": "Phone",
              "publicKeyAlg": "ecdsa_p256"
            }
        """.trimIndent()
        val decoded = AuraWireJson.decodeFromString(PairedDeviceState.serializer(), legacyJson)
        assertEquals("https://aura.example.com", decoded.baseUrl)
        assertNull(decoded.relayUrl)
        assertNull(decoded.relayRouteId)
        assertNull(decoded.relayStaticPubKeyB64)
        assertNull(decoded.toRelayRouteConfig())
    }

    @Test
    fun hybridDirectTimeoutFallsBackToRelayWithoutPropagatingTimeoutCancellation() = runBlocking {
        val (edPriv, edPub, xPair) = createIdentityFixtures()
        val routeId = RelayProtocol.deriveRouteId(edPub)
        val relayHttpCalls = AtomicInteger(0)

        val slowDirectMock = MockEngine { _ ->
            kotlinx.coroutines.delay(1_000L)
            respond("""{"sessions":[]}""", HttpStatusCode.OK, headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()))
        }
        val harness = InProcessRelayHarness(
            edPriv = edPriv,
            edPub = edPub,
            rpkPub = xPair.first,
            rpkPriv = xPair.second,
            routeId = routeId,
            onHttp = { st, _ ->
                relayHttpCalls.incrementAndGet()
                st.writeHttpRespHead(MuxHttpRespHeadPayload(200, mapOf("Content-Type" to listOf("application/json"))))
                st.writeData("""{"sessions":[]}""".encodeToByteArray(), eof = true)
                st.finish()
            },
            onWs = { st, _ -> st.finish() },
        )
        val relayManager = RelayTransportManager(
            dialer = harness,
            directConnectBudgetMs = 80L,
            relayStickinessMs = 60_000L,
        )
        relayManager.setPersistentRoute(
            RelayRouteConfig(
                originHost = "slow.example.com",
                relayUrl = "wss://relay.example.com",
                routeId = routeId,
                staticPubKey32 = xPair.first,
                isSyntheticOnly = false,
            ),
        )
        val api = AuraApiClient(engine = RelayHttpClientEngine(directDelegate = slowDirectMock, relayManager = relayManager))
        try {
            val resp = api.listSessions("https://slow.example.com", "aura_dev_tok")
            assertEquals(0, resp.sessions.size)
            assertEquals(1, relayHttpCalls.get())
            assertTrue(relayManager.isStickyRelay("slow.example.com"))
            assertEquals(ActiveTransportMode.ENCRYPTED_RELAY_E2EE, relayManager.activeTransportMode.value)
        } finally {
            api.close()
        }
    }

    @Test
    fun blockedMuxSendWindowUnblocksCleanlyWhenStreamResets() = runBlocking {
        val (_, edPub, xPair) = createIdentityFixtures()
        val routeId = RelayProtocol.deriveRouteId(edPub)
        val initiator = NoiseNKInitiator(routeId, xPair.first)
        val responder = NoiseNKResponder(routeId, xPair.first, xPair.second, null)
        val msg1 = initiator.writeMsg1()
        responder.readMsg1(msg1)
        val (msg2, daemonNoise) = responder.writeMsg2()
        val clientNoise = initiator.readMsg2(msg2)

        val c2d = Channel<ByteArray>(capacity = 64)
        val d2c = Channel<ByteArray>(capacity = 64)
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)

        val peerStreamChannel = Channel<RelayMuxStream>(capacity = 1)
        val daemonMux = RelayMuxSession(
            transport = InProcessNoisePipeTransport(c2d, d2c, daemonNoise),
            parentScope = scope,
            callbacks = RelayMuxCallbacks(
                onOpenHttp = { st, _ ->
                    peerStreamChannel.send(st)
                },
            ),
        )
        val clientMux = RelayMuxSession(
            transport = InProcessNoisePipeTransport(d2c, c2d, clientNoise),
            parentScope = scope,
        )
        daemonMux.start()
        clientMux.start()

        try {
            val clientStream = clientMux.openHttp(MuxOpenHttpPayload("POST", "/upload"))
            val daemonStream = withTimeout(3_000L) { peerStreamChannel.receive() }

            val oversizedPayload = ByteArray(RelayMuxConstants.STREAM_WINDOW_BYTES.toInt() + 65_536) { 0x42 }
            val writerJob = scope.launch {
                try {
                    clientStream.writeData(oversizedPayload, eof = true)
                    fail("expected writeData to fail when stream is reset while blocked on sendWindow")
                } catch (_: RelayProtocolException) {
                }
            }

            kotlinx.coroutines.delay(100L)
            assertTrue(writerJob.isActive)
            daemonStream.reset(RelayMuxConstants.RST_CANCELLED)
            withTimeout(3_000L) {
                writerJob.join()
            }
        } finally {
            clientMux.close()
            daemonMux.close()
            scope.cancel()
        }
    }
}
