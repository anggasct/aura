package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.domain.OperationCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.ReviewerCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.network.RealtimeEvent
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.ui.state.ReviewerSafetyTab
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
import dev.aura.mobile.ui.state.AuraAppController
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

@OptIn(ExperimentalCoroutinesApi::class)
class MobilePerformanceHardeningTest {

    @Test
    fun approvalOpenedRefreshesOnlyApprovalsAndCoalescesBurst() =
        runTest(UnconfinedTestDispatcher()) {
            val dispatcher = UnconfinedTestDispatcher(testScheduler)
            val recordedPaths = mutableListOf<String>()
            var gateEnabled = false
            val firstGate = CompletableDeferred<Unit>()
            var approvalFetchCount = 0

            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        val path = req.url.encodedPath
                        recordedPaths += path
                        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                        when (path) {
                            "/v1/app/approvals" -> {
                                approvalFetchCount++
                                if (gateEnabled && approvalFetchCount == 1) {
                                    firstGate.await()
                                }
                                respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                            }
                            "/v1/app/sessions" -> respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                            else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                        }
                    }
                },
            )

            val (controller, _) = newController(backgroundScope, dispatcher, engine)
            controller.start()
            runCurrent()

            recordedPaths.clear()
            approvalFetchCount = 0
            gateEnabled = true

            repeat(5) { idx ->
                controller.handleHubFrame(
                    HubFrame(
                        stream = "approval",
                        type = "approval.opened",
                        wsSeq = (idx + 1).toLong(),
                        hubEpoch = "ep_1",
                    ),
                )
            }
            runCurrent()
            firstGate.complete(Unit)
            runCurrent()

            assertTrue("expected at least one approvals refresh", approvalFetchCount >= 1)
            assertTrue("expected burst of 5 events to coalesce to <=2 refreshes, got $approvalFetchCount", approvalFetchCount <= 2)
            assertTrue(
                "expected only /v1/app/approvals requests, got $recordedPaths",
                recordedPaths.all { it == "/v1/app/approvals" },
            )
        }

    @Test
    fun clarificationAndSecurityEventsTriggerTargetedEndpointsOnly() =
        runTest(UnconfinedTestDispatcher()) {
            val dispatcher = UnconfinedTestDispatcher(testScheduler)
            val recordedPaths = mutableListOf<String>()
            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        val path = req.url.encodedPath
                        recordedPaths += path
                        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                        when (path) {
                            "/v1/app/sessions" -> respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                            else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                        }
                    }
                },
            )

            val (controller, _) = newController(backgroundScope, dispatcher, engine)
            controller.start()
            runCurrent()

            recordedPaths.clear()
            controller.handleHubFrame(
                HubFrame(stream = "approval", type = "clarification.opened", wsSeq = 1L, hubEpoch = "ep_1"),
            )
            runCurrent()
            assertEquals(listOf("/v1/app/clarifications"), recordedPaths)

            recordedPaths.clear()
            controller.handleHubFrame(
                HubFrame(stream = "system", type = "security.changed", wsSeq = 2L, hubEpoch = "ep_1"),
            )
            runCurrent()
            assertEquals(listOf("/v1/app/sessions"), recordedPaths)
        }

    @Test
    fun modelDeltaFramesCoalesceAt33msWithoutDroppingTokensAndDropStaleOnSwitch() =
        runTest(StandardTestDispatcher()) {
            val dispatcher = StandardTestDispatcher(testScheduler)
            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                        when (req.url.encodedPath) {
                            "/v1/app/sessions" -> respond(
                                """{"sessions":[{"id":"s_stream","agent_id":"main","origin":"app","updated_at":"2026-12-22T01:00:00Z"}]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                            "/v1/app/sessions/s_stream/events" -> respond("""{"session_id":"s_stream","events":[]}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                            else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                        }
                    }
                },
            )

            val (controller, _) = newController(
                scope = backgroundScope,
                dispatcher = dispatcher,
                engine = engine,
                nowMs = { 1_000L + testScheduler.currentTime },
            )
            controller.start()
            runCurrent()
            controller.openSession(SessionSummary(id = "s_stream", agentId = "main", origin = "app"))
            runCurrent()

            val observedBuffers = mutableListOf<String>()
            val collector = backgroundScope.launch {
                controller.state.map { it.streamingBuffer }.distinctUntilChanged().collect {
                    if (it.isNotEmpty()) {
                        observedBuffers += it
                    }
                }
            }
            runCurrent()

            val expected = StringBuilder()
            for (i in 0 until 20) {
                val token = "t$i "
                expected.append(token)
                controller.handleHubFrame(
                    HubFrame(
                        stream = "chat",
                        type = "model.delta",
                        sessionId = "s_stream",
                        turnId = "turn_1",
                        wsSeq = (i + 1).toLong(),
                        hubEpoch = "ep_1",
                        payload = buildJsonObject { put("text", JsonPrimitive(token)) },
                    ),
                )
            }
            runCurrent()

            assertEquals("t0 ", controller.state.value.streamingBuffer)

            advanceTimeBy(40L)
            runCurrent()

            assertEquals(expected.toString(), controller.state.value.streamingBuffer)
            assertTrue(
                "expected 20 rapid deltas to coalesce into <= 3 UI buffer emissions, got ${observedBuffers.size}",
                observedBuffers.size <= 3,
            )

            controller.handleHubFrame(
                HubFrame(
                    stream = "chat",
                    type = "model.delta",
                    sessionId = "s_stream",
                    turnId = "turn_2",
                    wsSeq = 21L,
                    hubEpoch = "ep_1",
                    payload = buildJsonObject { put("text", JsonPrimitive("stale_first ")) },
                ),
            )
            controller.handleHubFrame(
                HubFrame(
                    stream = "chat",
                    type = "model.delta",
                    sessionId = "s_stream",
                    turnId = "turn_2",
                    wsSeq = 22L,
                    hubEpoch = "ep_1",
                    payload = buildJsonObject { put("text", JsonPrimitive("stale_delayed")) },
                ),
            )
            controller.switchPersona("coder")
            advanceTimeBy(50L)
            runCurrent()

            assertEquals("", controller.state.value.streamingBuffer)
            collector.cancel()
        }

    @Test
    fun backgroundPauseBlocksNetworkMonitorReconnectPreservesTalkAndSurvivesRapidForeground() =
        runTest(StandardTestDispatcher()) {
            val dispatcher = StandardTestDispatcher(testScheduler)
            var wsAttempts = 0
            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                        when (req.url.encodedPath) {
                            "/v1/app/realtime" -> {
                                wsAttempts++
                                respond("upgrade unavailable", HttpStatusCode.ServiceUnavailable, jsonHeaders)
                            }
                            "/v1/app/sessions" -> respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                            else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                        }
                    }
                },
            )

            val (controller, realtime) = newController(backgroundScope, dispatcher, engine)
            controller.start()
            runCurrent()
            val attemptsBeforeBg = wsAttempts

            controller.onAppBackgrounded()
            runCurrent()
            assertEquals(1, realtime.backgroundPauseCount)
            assertTrue(realtime.isPausedForBackground)

            realtime.reconnectIfNeeded()
            runCurrent()
            assertEquals("network monitor reconnectIfNeeded must not bypass background pause", attemptsBeforeBg, wsAttempts)

            controller.onAppForegrounded()
            runCurrent()
            assertFalse(realtime.isPausedForBackground)
            assertTrue("foreground resume must reconnect realtime socket", wsAttempts > attemptsBeforeBg)

            val pauseBeforeRapid = realtime.backgroundPauseCount
            val attemptsBeforeRapid = wsAttempts
            controller.onAppBackgrounded()
            controller.onAppForegrounded()
            runCurrent()
            assertFalse("rapid background->foreground must end resumed", realtime.isPausedForBackground)
            assertEquals("stale background pause must not execute after foreground", pauseBeforeRapid, realtime.backgroundPauseCount)
            advanceTimeBy(2_000L)
            runCurrent()
            assertTrue("preserved reconnect loop must remain active after rapid foreground", wsAttempts > attemptsBeforeRapid)

            controller.enterTalkMode()
            runCurrent()
            assertTrue(controller.state.value.talk.active)

            controller.onAppBackgrounded()
            runCurrent()
            assertEquals("active talk must not pause realtime socket", pauseBeforeRapid, realtime.backgroundPauseCount)
            assertFalse(realtime.isPausedForBackground)

            controller.endTalkMode()
            runCurrent()
            assertFalse(controller.state.value.talk.active)
            assertEquals("ending talk while backgrounded must pause realtime socket", pauseBeforeRapid + 1, realtime.backgroundPauseCount)
            assertTrue(realtime.isPausedForBackground)
        }

    @Test
    fun realtimeClientTerminatesReconnectLoopOn401HandshakeAndHandles4008() =
        runTest(StandardTestDispatcher()) {
            val dispatcher = StandardTestDispatcher(testScheduler)
            var wsAttempts = 0
            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        if (req.url.encodedPath == "/v1/app/realtime") {
                            wsAttempts++
                            throw IllegalStateException(
                                "websocket handshake failed",
                                IllegalStateException("expected status code 101 but was 401"),
                            )
                        }
                        respond("{}", HttpStatusCode.OK)
                    }
                },
            )

            val api = AuraApiClient(engine)
            var revokedCallbackCalls = 0
            val realtime = AuraRealtimeClient(
                httpClient = api.httpClient,
                onDeviceRevoked = { revokedCallbackCalls++ },
                ioDispatcher = dispatcher,
            )
            val events = mutableListOf<RealtimeEvent>()
            val collector = backgroundScope.launch {
                realtime.controlEvents.collect { events += it }
            }
            runCurrent()

            realtime.connect(
                scope = backgroundScope,
                baseUrl = "https://aura.example.com",
                credential = "revoked_token",
            )
            runCurrent()
            advanceTimeBy(60_000L)
            runCurrent()

            assertEquals("401 handshake must terminate reconnect loop after 1 attempt", 1, wsAttempts)
            assertEquals(RealtimeConnectionState.REVOKED, realtime.state.value)
            assertEquals(1, revokedCallbackCalls)
            assertTrue(events.contains(RealtimeEvent.DeviceRevoked))

            assertEquals(4008.toShort(), AuraRealtimeClient.CLOSE_TOO_MANY_SOCKETS)
            assertTrue(
                realtime.isUnauthorizedHandshakeError(
                    RuntimeException("wrapper", IllegalStateException("expected status code 101 but was 401")),
                ),
            )
            assertFalse(realtime.isUnauthorizedHandshakeError(IllegalStateException("HTTP 503 Service Unavailable")))

            val (controller, _) = newController(backgroundScope, dispatcher, engine)
            controller.handleRealtimeEvent(RealtimeEvent.ConnectionLimited)
            runCurrent()
            assertNotNull(controller.state.value.toastMessage)
            assertTrue(controller.state.value.toastIsError)

            collector.cancel()
        }

    @Test
    fun parallelHubLoadersFetchConcurrently() =
        runTest(UnconfinedTestDispatcher()) {
            val dispatcher = UnconfinedTestDispatcher(testScheduler)
            val configArrived = CompletableDeferred<Unit>()
            val schemaArrived = CompletableDeferred<Unit>()
            val fidShowArrived = CompletableDeferred<Unit>()
            val fidTrustArrived = CompletableDeferred<Unit>()
            val secStatusArrived = CompletableDeferred<Unit>()
            val usageStatusArrived = CompletableDeferred<Unit>()

            val opsCatalog = """
                {
                  "commands": [],
                  "groups": [
                    {
                      "name": "fiduciary",
                      "operations": [
                        {"id": "constitution.show", "risk": "read"},
                        {"id": "constitution.trust-status", "risk": "read"},
                        {"id": "delegation.grants-list", "risk": "read"},
                        {"id": "delegation.receipts-list", "risk": "read"}
                      ]
                    },
                    {
                      "name": "reviewer",
                      "operations": [
                        {"id": "reviewer.status", "risk": "read"},
                        {"id": "security.status", "risk": "read"},
                        {"id": "usage.status", "risk": "read"}
                      ]
                    }
                  ]
                }
            """.trimIndent()

            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                        when (req.url.encodedPath) {
                            "/v1/app/commands" -> respond(opsCatalog, HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/config" -> {
                                configArrived.complete(Unit)
                                schemaArrived.await()
                                respond(
                                    """{"active_revision":1,"config":{},"provenance":{},"pending_restart_paths":[]}""",
                                    HttpStatusCode.OK,
                                    jsonHeaders,
                                )
                            }
                            "/v1/app/config/schema" -> {
                                schemaArrived.complete(Unit)
                                configArrived.await()
                                respond(
                                    """{"schema_version":"1","sections":[],"paths":[]}""",
                                    HttpStatusCode.OK,
                                    jsonHeaders,
                                )
                            }
                            "/v1/app/operations/constitution.show" -> {
                                fidShowArrived.complete(Unit)
                                fidTrustArrived.await()
                                respond("""{"operation_id":"constitution.show","status":"completed","data":{}}""", HttpStatusCode.OK, jsonHeaders)
                            }
                            "/v1/app/operations/constitution.trust-status" -> {
                                fidTrustArrived.complete(Unit)
                                fidShowArrived.await()
                                respond("""{"operation_id":"constitution.trust-status","status":"completed","data":{}}""", HttpStatusCode.OK, jsonHeaders)
                            }
                            "/v1/app/operations/delegation.grants-list" ->
                                respond("""{"operation_id":"delegation.grants-list","status":"completed","data":{"grants":[]}}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/operations/delegation.receipts-list" ->
                                respond("""{"operation_id":"delegation.receipts-list","status":"completed","data":{"receipts":[]}}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/operations/reviewer.status" ->
                                respond("""{"operation_id":"reviewer.status","status":"completed","data":{"paused":false}}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/operations/security.status" -> {
                                secStatusArrived.complete(Unit)
                                usageStatusArrived.await()
                                respond("""{"operation_id":"security.status","status":"completed","data":{}}""", HttpStatusCode.OK, jsonHeaders)
                            }
                            "/v1/app/operations/usage.status" -> {
                                usageStatusArrived.complete(Unit)
                                secStatusArrived.await()
                                respond("""{"operation_id":"usage.status","status":"completed","data":{}}""", HttpStatusCode.OK, jsonHeaders)
                            }
                            "/v1/app/sessions" -> respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                            else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                        }
                    }
                },
            )

            val (controller, _) = newController(backgroundScope, dispatcher, engine)
            controller.start()
            runCurrent()

            controller.refreshConfigControl()
            runCurrent()
            assertTrue("config document and schema must load concurrently", configArrived.isCompleted && schemaArrived.isCompleted)
            assertNotNull(controller.state.value.configControl.document)

            controller.refreshFiduciaryCenter()
            runCurrent()
            assertTrue("fiduciary queries must load concurrently", fidShowArrived.isCompleted && fidTrustArrived.isCompleted)

            controller.refreshReviewerSafety(ReviewerSafetyTab.SECURITY_BUDGET)
            runCurrent()
            assertTrue("security and usage queries must load concurrently", secStatusArrived.isCompleted && usageStatusArrived.isCompleted)
            assertFalse(controller.state.value.reviewerSafety.loading)
        }

    @Test
    fun httpTimeoutConstantsAndIosDarwinEngineExemptWebSockets() {
        assertEquals(15_000L, AuraApiClient.HTTP_CONNECT_TIMEOUT_MS)
        assertEquals(30_000L, AuraApiClient.HTTP_REQUEST_TIMEOUT_MS)
        assertEquals(60_000L, AuraApiClient.HTTP_SOCKET_TIMEOUT_MS)
        assertEquals(30L, AuraApiClient.WS_PING_INTERVAL_SECONDS)

        val candidates = listOf(
            File("src/iosMain/kotlin/dev/aura/mobile/network/HttpEngineFactory.ios.kt"),
            File("composeApp/src/iosMain/kotlin/dev/aura/mobile/network/HttpEngineFactory.ios.kt"),
            File("clients/mobile/composeApp/src/iosMain/kotlin/dev/aura/mobile/network/HttpEngineFactory.ios.kt"),
        )
        val iosFactory = candidates.firstOrNull { it.exists() }
        assertNotNull("HttpEngineFactory.ios.kt must exist", iosFactory)
        val content = iosFactory!!.readText()
        assertTrue("iOS Darwin engine must configure timeoutIntervalForRequest", content.contains("timeoutIntervalForRequest"))
        assertFalse(
            "iOS Darwin shared session must not set timeoutIntervalForResource because it terminates long-lived WebSockets",
            content.contains("timeoutIntervalForResource"),
        )
    }

    private suspend fun newController(
        scope: kotlinx.coroutines.CoroutineScope,
        dispatcher: kotlinx.coroutines.CoroutineDispatcher,
        engine: MockEngine,
        nowMs: () -> Long = { 1_000L },
    ): Pair<AuraAppController, AuraRealtimeClient> {
        val creds = InMemCredStore().apply { save(samplePaired()) }
        val local = InMemLocalStore()
        val keys = StubKeyStore()
        val api = AuraApiClient(engine)
        val realtime = AuraRealtimeClient(api.httpClient, ioDispatcher = dispatcher)
        val controller = AuraAppController(
            scope = scope,
            api = api,
            realtime = realtime,
            localStore = local,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, keys, creds),
            outboxCoordinator = OutboxCoordinator(api, local, creds, nowMs),
            approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
            revocationCoordinator = RevocationCoordinator(realtime, local, creds, keys),
            operationCoordinator = OperationCoordinator(api, keys, creds, local, nowMs),
            reviewerCoordinator = ReviewerCoordinator(api, keys, creds),
            configControlCoordinator = ConfigControlCoordinator(api, keys, creds),
            nowMs = nowMs,
        )
        return controller to realtime
    }

    private fun samplePaired() = PairedDeviceState(
        baseUrl = "https://aura.example.com",
        serverFingerprint = "sha256:" + "a".repeat(64),
        deviceId = "dev1",
        credential = "aura_dev_1",
        deviceName = "Pixel",
        publicKeyAlg = "ecdsa_p256",
    )

    private class StubKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair() = DevicePublicKey("ecdsa_p256", "BA==")
        override suspend fun signApprovalUnlock(canonicalMessage: ByteArray, promptTitle: String, promptSubtitle: String) =
            UnlockSignature("asn1_der", "MEQCIA==")
        override suspend fun deleteUnlockKey() = Unit
    }

    private class InMemCredStore : SecureCredentialStore {
        private var state: PairedDeviceState? = null
        override suspend fun load() = state
        override suspend fun save(state: PairedDeviceState) { this.state = state }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
            state = state?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
        }
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {
            state = state?.copy(
                appLockEnabled = appLockEnabled ?: state!!.appLockEnabled,
                palette = palette ?: state!!.palette,
                themeMode = themeMode ?: state!!.themeMode,
                quietHoursEnabled = quietHoursEnabled ?: state!!.quietHoursEnabled,
            )
        }
        override suspend fun wipeAll() { state = null }
    }

    private class InMemLocalStore : AuraLocalStore {
        private val sessions = LinkedHashMap<String, SessionSummary>()
        private val events = LinkedHashMap<String, LinkedHashMap<Long, TurnEvent>>()
        private val approvals = LinkedHashMap<String, ApprovalCardView>()
        private val clarifications = LinkedHashMap<String, ClarificationView>()
        private val outbox = LinkedHashMap<String, OutboxMessage>()

        override suspend fun upsertSessions(sessions: List<SessionSummary>) { sessions.forEach { this.sessions[it.id] = it } }
        override suspend fun listSessions() = sessions.values.toList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) {
            val map = this.events.getOrPut(sessionId) { LinkedHashMap() }
            events.forEach { map[it.sequence] = it }
        }
        override suspend fun listEvents(sessionId: String) =
            events[sessionId]?.values?.sortedBy { it.sequence }.orEmpty()
        override suspend fun latestEventSequence(sessionId: String) =
            events[sessionId]?.keys?.maxOrNull() ?: 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) {
            this.approvals.clear()
            approvals.forEach { this.approvals[it.tokenId] = it }
        }
        override suspend fun upsertApproval(approval: ApprovalCardView) { approvals[approval.tokenId] = approval }
        override suspend fun listApprovals() = approvals.values.toList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) {
            this.clarifications.clear()
            clarifications.forEach { this.clarifications[it.tokenId] = it }
        }
        override suspend fun upsertClarification(clarification: ClarificationView) { clarifications[clarification.tokenId] = clarification }
        override suspend fun listClarifications() = clarifications.values.toList()
        override suspend fun enqueueOutbox(message: OutboxMessage) { outbox[message.idempotencyKey] = message }
        override suspend fun listPendingOutbox() = outbox.values.filter { it.state == OutboxState.QUEUED || it.state == OutboxState.SENDING }
        override suspend fun listOutboxForSession(sessionId: String) = outbox.values.filter { it.sessionId == sessionId && it.state != OutboxState.SENT }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {
            outbox[idempotencyKey] = outbox[idempotencyKey]?.copy(state = state, attempts = attempts, lastError = lastError) ?: return
        }
        override suspend fun deleteOutbox(idempotencyKey: String) { outbox.remove(idempotencyKey) }
        override suspend fun wipeAll() { sessions.clear(); events.clear(); approvals.clear(); clarifications.clear(); outbox.clear() }
    }
}
