package dev.aura.mobile.relay

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.AuraLink
import dev.aura.mobile.domain.PairPollOutcome
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.network.RealtimeEvent
import dev.aura.mobile.network.createPlatformHttpEngine
import dev.aura.mobile.protocol.AppApiException
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.CreateSessionRequest
import dev.aura.mobile.protocol.SendMessageRequest
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnlockSignature
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Assume.assumeTrue
import org.junit.Test
import java.io.BufferedReader
import java.io.File
import java.io.InputStreamReader
import java.net.HttpURLConnection
import java.net.URL
import java.security.KeyPairGenerator
import java.security.spec.ECGenParameterSpec
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.TimeoutException

class RelayGoInteropTest {

    @Serializable
    private data class GoHarnessInfo(
        @SerialName("relay_url") val relayUrl: String,
        @SerialName("route_id") val routeId: String,
        @SerialName("rpk_b64url") val rpkB64Url: String,
        val fingerprint: String,
        @SerialName("device_id") val deviceId: String,
        val credential: String,
    )

    private fun locateRepoRoot(): File {
        var dir: File? = File(System.getProperty("user.dir") ?: ".").canonicalFile
        repeat(8) {
            val candidate = dir?.let { File(it, "go.mod") }
            if (candidate != null && candidate.isFile) {
                return requireNotNull(dir)
            }
            dir = dir?.parentFile
        }
        error("Unable to locate go.mod from ${System.getProperty("user.dir")}")
    }

    private fun resolveGoBinary(): String? {
        val candidates = listOf(
            "go",
            "/usr/local/go/bin/go",
            "${System.getProperty("user.home")}/.local/share/mise/shims/go",
        )
        for (cmd in candidates) {
            try {
                val proc = ProcessBuilder(cmd, "version")
                    .redirectErrorStream(true)
                    .start()
                if (proc.waitFor(5, TimeUnit.SECONDS) && proc.exitValue() == 0) {
                    return cmd
                }
            } catch (_: Exception) {
            }
        }
        return null
    }

    @Test
    fun liveGoRelayAndDaemonInteropWithRealKtorDialer() = runBlocking {
        val goBin = resolveGoBinary()
        assumeTrue("go binary not found on PATH; skipping live cross-language relay interop test", goBin != null)

        val repoRoot = locateRepoRoot()
        val stopFile = File.createTempFile("aura-relay-interop-stop-", ".flag")
        stopFile.delete()
        val pb = ProcessBuilder(
            requireNotNull(goBin),
            "test",
            "-v",
            "-count=1",
            "./internal/channels/app",
            "-run",
            "^TestRelayCrossLangHarness$",
        )
        pb.directory(repoRoot)
        pb.environment()["AURA_RELAY_INTEROP_HARNESS"] = "1"
        pb.environment()["AURA_RELAY_INTEROP_STOP_FILE"] = stopFile.absolutePath
        pb.redirectErrorStream(true)

        val proc = pb.start()
        val reader = BufferedReader(InputStreamReader(proc.inputStream))
        val outputLog = StringBuilder()
        val readerExecutor = Executors.newSingleThreadExecutor()
        val infoFuture = readerExecutor.submit<GoHarnessInfo?> {
            while (true) {
                val line = reader.readLine() ?: break
                outputLog.appendLine(line)
                val idx = line.indexOf("INTEROP_READY:")
                if (idx >= 0) {
                    val jsonPart = line.substring(idx + "INTEROP_READY:".length).trim()
                    return@submit AuraWireJson.decodeFromString(GoHarnessInfo.serializer(), jsonPart)
                }
            }
            null
        }
        val info: GoHarnessInfo? = try {
            infoFuture.get(60, TimeUnit.SECONDS)
        } catch (_: TimeoutException) {
            proc.destroyForcibly()
            infoFuture.cancel(true)
            null
        } finally {
            readerExecutor.shutdownNow()
        }

        val harness = info ?: run {
            proc.destroyForcibly()
            error("Go relay harness did not emit INTEROP_READY:\n$outputLog")
        }

        val directEngine = createPlatformHttpEngine()
        val relayManager = RelayTransportManager(directEngine = directEngine)
        val relayEngine = RelayHttpClientEngine(directDelegate = directEngine, relayManager = relayManager)
        val api = AuraApiClient(engine = relayEngine)
        val rtScope = CoroutineScope(SupervisorJob() + Dispatchers.Default)

        try {
            val origin = RelayProtocol.relaySyntheticOrigin(harness.routeId)
            relayManager.registerTransientRoute(
                originUrl = origin,
                relayUrl = harness.relayUrl,
                routeId = harness.routeId,
                staticPubKeyB64Url = harness.rpkB64Url,
            )

            val nonce = AuraCrypto.generateChallengeNonceHex(16)
            val proof = api.getIdentity(origin, nonce)
            AuraCrypto.verifyIdentityProof(
                proof = proof,
                expectedNonceHex = nonce,
                expectedFingerprint = harness.fingerprint,
                expectedBaseUrl = origin,
                expectedRelayRouteId = harness.routeId,
                expectedRelayStaticPubKeyB64Url = harness.rpkB64Url,
            )
            assertEquals(ActiveTransportMode.ENCRYPTED_RELAY_E2EE, relayManager.activeTransportMode.value)

            val createdSession = api.createSession(origin, harness.credential, CreateSessionRequest(agentId = "main"))
            val sessions = api.listSessions(origin, harness.credential)
            assertTrue(sessions.sessions.any { it.id == createdSession.session.id })

            val uploadBytes = ByteArray(192 * 1024) { ((it * 31) and 0xFF).toByte() }
            val uploaded = api.uploadAttachment(
                baseUrl = origin,
                credential = harness.credential,
                sessionId = createdSession.session.id,
                uploadKey = "interop-up-1",
                filename = "interop.bin",
                mimeType = "application/octet-stream",
                bytes = uploadBytes,
            )
            assertTrue(uploaded.primaryArtifactId.isNotBlank())

            val downloaded = api.downloadAttachment(origin, harness.credential, uploaded.primaryArtifactId)
            assertArrayEquals(uploadBytes, downloaded)

            val realtime = AuraRealtimeClient(httpClient = api.httpClient)
            val events = ArrayList<RealtimeEvent>()
            val collectorJob = rtScope.launch {
                realtime.controlEvents.collect { events.add(it) }
            }
            realtime.connect(rtScope, origin, harness.credential)
            withTimeout(10_000L) {
                realtime.state.first { it == RealtimeConnectionState.CONNECTED }
            }
            withTimeout(10_000L) {
                while (events.none { it is RealtimeEvent.Resumed }) {
                    kotlinx.coroutines.delay(25L)
                }
            }
            assertTrue(events.any { it is RealtimeEvent.Resumed })
            realtime.disconnect()
            collectorJob.cancel()

            val offlineRouteId = "a".repeat(32)
            val offlineOrigin = RelayProtocol.relaySyntheticOrigin(offlineRouteId)
            relayManager.registerTransientRoute(
                originUrl = offlineOrigin,
                relayUrl = harness.relayUrl,
                routeId = offlineRouteId,
                staticPubKeyB64Url = harness.rpkB64Url,
            )
            try {
                api.getIdentity(offlineOrigin, AuraCrypto.generateChallengeNonceHex(16))
                fail("expected RelayDaemonOfflineException (4404) for offline route")
            } catch (_: RelayDaemonOfflineException) {
            }
        } finally {
            rtScope.cancel()
            api.close()
            try {
                stopFile.writeText("stop")
            } catch (_: Exception) {
            }
            if (!proc.waitFor(10, TimeUnit.SECONDS)) {
                proc.destroyForcibly()
            }
            stopFile.delete()
        }
    }

    @Serializable
    private data class GoBinaryPairingHarnessInfo(
        val link: String,
        @SerialName("terminal_link") val terminalLink: String,
        @SerialName("relay_url") val relayUrl: String,
        @SerialName("moved_relay_url") val movedRelayUrl: String,
        @SerialName("route_id") val routeId: String,
        @SerialName("rpk_b64url") val rpkB64Url: String,
        val fingerprint: String,
        @SerialName("control_url") val controlUrl: String,
    )

    private fun httpGetSimple(rawUrl: String) {
        val conn = URL(rawUrl).openConnection() as HttpURLConnection
        conn.requestMethod = "GET"
        conn.connectTimeout = 5_000
        conn.readTimeout = 10_000
        try {
            val code = conn.responseCode
            if (code !in 200..299) {
                val errBody = conn.errorStream?.bufferedReader()?.readText().orEmpty()
                error("Control HTTP $rawUrl returned $code: $errBody")
            }
        } finally {
            conn.disconnect()
        }
    }

    private suspend fun withBinaryPairingHarness(
        block: suspend (GoBinaryPairingHarnessInfo) -> Unit,
    ) {
        val goBin = resolveGoBinary()
        assumeTrue("go binary not found on PATH; skipping live relay binary interop test", goBin != null)

        val repoRoot = locateRepoRoot()
        val stopFile = File.createTempFile("aura-relay-bin-interop-stop-", ".flag")
        stopFile.delete()
        val pb = ProcessBuilder(
            requireNotNull(goBin),
            "test",
            "-v",
            "-count=1",
            "./internal/channels/app",
            "-run",
            "^TestRelayBinaryPairingInteropHarness$",
        )
        pb.directory(repoRoot)
        pb.environment()["AURA_RELAY_INTEROP_HARNESS"] = "1"
        pb.environment()["AURA_RELAY_INTEROP_STOP_FILE"] = stopFile.absolutePath
        pb.redirectErrorStream(true)

        val proc = pb.start()
        val reader = BufferedReader(InputStreamReader(proc.inputStream))
        val outputLog = StringBuilder()
        val readerExecutor = Executors.newSingleThreadExecutor()
        val infoFuture = readerExecutor.submit<GoBinaryPairingHarnessInfo?> {
            while (true) {
                val line = reader.readLine() ?: break
                outputLog.appendLine(line)
                val idx = line.indexOf("INTEROP_READY:")
                if (idx >= 0) {
                    val jsonPart = line.substring(idx + "INTEROP_READY:".length).trim()
                    return@submit AuraWireJson.decodeFromString(GoBinaryPairingHarnessInfo.serializer(), jsonPart)
                }
            }
            null
        }
        val info: GoBinaryPairingHarnessInfo? = try {
            infoFuture.get(90, TimeUnit.SECONDS)
        } catch (_: TimeoutException) {
            proc.destroyForcibly()
            infoFuture.cancel(true)
            null
        } finally {
            readerExecutor.shutdownNow()
        }

        val harness = info ?: run {
            proc.destroyForcibly()
            error("Go relay binary harness did not emit INTEROP_READY:\n$outputLog")
        }
        try {
            block(harness)
        } finally {
            try {
                stopFile.writeText("stop")
            } catch (_: Exception) {
            }
            if (!proc.waitFor(10, TimeUnit.SECONDS)) {
                proc.destroyForcibly()
            }
            stopFile.delete()
        }
    }

    @Test
    fun realRelayBinaryTerminalLinkRedeemAndApproval() = runBlocking {
        withBinaryPairingHarness { harness ->
            val parsedTermLink = AuraLink.parse(harness.terminalLink, allowedServicesHost = "aura-relay.kirana.dev")
            assertTrue("Expected AuraLink.Pair for terminal link", parsedTermLink is AuraLink.Pair)

            val directEngine = createPlatformHttpEngine()
            val relayManager = RelayTransportManager(directEngine = directEngine)
            val relayEngine = RelayHttpClientEngine(directDelegate = directEngine, relayManager = relayManager)
            val api = AuraApiClient(engine = relayEngine)
            val credStore = InteropCredentialStore()
            val keyStore = InteropKeyStore()
            val coordinator = PairingCoordinator(
                api = api,
                hardwareKeyStore = keyStore,
                credentialStore = credStore,
                relayManager = relayManager,
            )
            try {
                val verified = coordinator.verifyServerFromUri(harness.terminalLink)
                val pending = coordinator.redeem(verified, "Interop Term Pixel", "android")
                assertEquals(2, pending.matchNumber.length)
                httpGetSimple("${harness.controlUrl}/approve?request_id=${pending.requestId}&match_number=${pending.matchNumber}")
                val settled = coordinator.pollUntilSettled(pending, intervalMs = 100L, maxAttempts = 50)
                assertTrue("Expected Approved outcome for terminal link, got $settled", settled is PairPollOutcome.Approved)
            } finally {
                api.close()
            }
        }
    }

    @Test
    fun realRelayBinaryEndToEndPairingChatMoveAddressAndRevoke() = runBlocking {
        withBinaryPairingHarness { harness ->
            val directEngine = createPlatformHttpEngine()
            val relayManager = RelayTransportManager(directEngine = directEngine)
            val relayEngine = RelayHttpClientEngine(directDelegate = directEngine, relayManager = relayManager)
            val credStore = InteropCredentialStore()
            val localStore = InteropLocalStore()
            val keyStore = InteropKeyStore()
            lateinit var api: AuraApiClient
            lateinit var realtime: AuraRealtimeClient
            var revokedCallbackCalled = false
            val revoker by lazy { RevocationCoordinator(realtime, localStore, credStore, keyStore) }
            api = AuraApiClient(
                engine = relayEngine,
                onDeviceRevoked = {
                    revokedCallbackCalled = true
                    revoker.wipeOnRevocation()
                },
            )
            realtime = AuraRealtimeClient(httpClient = api.httpClient)
            val coordinator = PairingCoordinator(
                api = api,
                hardwareKeyStore = keyStore,
                credentialStore = credStore,
                relayManager = relayManager,
            )
            val rtScope = CoroutineScope(SupervisorJob() + Dispatchers.Default)

            try {
                val parsedPhoneLink = AuraLink.parse(harness.link, allowedServicesHost = "aura-relay.kirana.dev")
                assertTrue("Expected AuraLink.Pair for server phone link", parsedPhoneLink is AuraLink.Pair)
                val parsedTermLink = AuraLink.parse(harness.terminalLink, allowedServicesHost = "aura-relay.kirana.dev")
                assertTrue("Expected AuraLink.Pair for terminal link", parsedTermLink is AuraLink.Pair)

                val verified = coordinator.verifyServerFromUri(harness.link)
                assertEquals(ActiveTransportMode.ENCRYPTED_RELAY_E2EE, relayManager.activeTransportMode.value)

                val pending = coordinator.redeem(verified, "Interop Pixel", "android")
                assertEquals(2, pending.matchNumber.length)

                httpGetSimple("${harness.controlUrl}/approve?request_id=${pending.requestId}&match_number=${pending.matchNumber}")
                val settled = coordinator.pollUntilSettled(pending, intervalMs = 100L, maxAttempts = 50)
                val approved = settled as? PairPollOutcome.Approved
                    ?: error("Expected Approved outcome, got $settled")

                val origin = approved.state.baseUrl
                val createdSess = api.createSession(origin, approved.state.credential, CreateSessionRequest(agentId = "main"))
                val sent = api.sendMessage(
                    baseUrl = origin,
                    credential = approved.state.credential,
                    sessionId = createdSess.session.id,
                    request = SendMessageRequest(text = "hello over real relay binary"),
                    idempotencyKey = "interop-chat-1",
                )
                assertTrue(sent.turnId.isNotBlank())

                val wsEvents = ArrayList<RealtimeEvent>()
                val collectorJob = rtScope.launch { realtime.controlEvents.collect { wsEvents.add(it) } }
                realtime.connect(rtScope, origin, approved.state.credential)
                withTimeout(10_000L) {
                    realtime.state.first { it == RealtimeConnectionState.CONNECTED }
                }
                withTimeout(10_000L) {
                    while (wsEvents.none { it is RealtimeEvent.Resumed }) {
                        kotlinx.coroutines.delay(25L)
                    }
                }
                realtime.disconnect()
                collectorJob.cancel()

                httpGetSimple("${harness.controlUrl}/move-relay")
                val migrated = coordinator.checkAndMigrateRelayAddress(approved.state)
                assertEquals(harness.movedRelayUrl, migrated?.relayUrl)
                assertEquals(harness.movedRelayUrl, credStore.load()?.relayUrl)

                val sessionsAfterMove = api.listSessions(origin, approved.state.credential)
                assertTrue(sessionsAfterMove.sessions.any { it.id == createdSess.session.id })

                httpGetSimple("${harness.controlUrl}/revoke?device_id=${approved.state.deviceId}")
                try {
                    api.listSessions(origin, approved.state.credential)
                    fail("expected 401 device_revoked after revocation")
                } catch (e: AppApiException) {
                    assertTrue(
                        "Expected 401 device_revoked/device_idle_expired, got status=${e.statusCode} code=${e.errorCode} msg=${e.message}",
                        e.isRevokedOrExpired,
                    )
                }
                assertTrue(revokedCallbackCalled)
                assertNull(credStore.load())
                assertTrue(keyStore.deleted)
            } finally {
                rtScope.cancel()
                api.close()
            }
        }
    }

    private class InteropKeyStore : HardwareKeyStore {
        var deleted: Boolean = false
        private val kp = KeyPairGenerator.getInstance("EC").apply {
            initialize(ECGenParameterSpec("secp256r1"))
        }.generateKeyPair()

        override suspend fun ensureUnlockKeyPair(): DevicePublicKey =
            DevicePublicKey(
                algorithm = "ecdsa_p256",
                publicKeyB64 = java.util.Base64.getEncoder().encodeToString(kp.public.encoded),
            )

        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature = UnlockSignature(sigFormat = "asn1_der", signatureB64 = "MEQCIA==")

        override suspend fun deleteUnlockKey() {
            deleted = true
        }
    }

    private class InteropCredentialStore : SecureCredentialStore {
        private var state: PairedDeviceState? = null
        override suspend fun load(): PairedDeviceState? = state
        override suspend fun save(state: PairedDeviceState) {
            this.state = state
        }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
            state = state?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
        }
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {}
        override suspend fun wipeAll() {
            state = null
        }
    }

    private class InteropLocalStore : AuraLocalStore {
        override suspend fun upsertSessions(sessions: List<SessionSummary>) {}
        override suspend fun listSessions(): List<SessionSummary> = emptyList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) {}
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = emptyList()
        override suspend fun latestEventSequence(sessionId: String): Long = 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) {}
        override suspend fun upsertApproval(approval: ApprovalCardView) {}
        override suspend fun listApprovals(): List<ApprovalCardView> = emptyList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) {}
        override suspend fun upsertClarification(clarification: ClarificationView) {}
        override suspend fun listClarifications(): List<ClarificationView> = emptyList()
        override suspend fun enqueueOutbox(message: OutboxMessage) {}
        override suspend fun listPendingOutbox(): List<OutboxMessage> = emptyList()
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> = emptyList()
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {}
        override suspend fun deleteOutbox(idempotencyKey: String) {}
        override suspend fun wipeAll() {}
    }
}
