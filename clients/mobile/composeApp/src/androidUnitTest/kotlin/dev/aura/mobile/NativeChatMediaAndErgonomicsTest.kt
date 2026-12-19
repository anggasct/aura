package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.HubFrame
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
import dev.aura.mobile.ui.components.BoundedByteLruCache
import dev.aura.mobile.ui.components.calculateInSampleSize
import dev.aura.mobile.ui.components.hasUnclosedCodeFence
import dev.aura.mobile.ui.components.shouldHighlightCodeBlock
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.DeliveryModeOptions
import dev.aura.mobile.ui.state.SharedFileInput
import dev.aura.mobile.ui.state.followUpPlaceholder
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpMethod
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class NativeChatMediaAndErgonomicsTest {

    @Test
    fun turnIndicatorIsScopedToTheSessionThatIsRunning() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when (req.url.encodedPath) {
                        "/v1/app/sessions" -> jsonResp(
                            """{"sessions":[{"id":"sess-a","agent_id":"main","origin":"app","updated_at":"2026-12-19T05:00:00Z"},{"id":"sess-b","agent_id":"main","origin":"app","updated_at":"2026-12-19T04:00:00Z"}]}""",
                        )
                        "/v1/app/sessions/sess-a/events" -> jsonResp("""{"session_id":"sess-a","events":[]}""")
                        "/v1/app/sessions/sess-b/events" -> jsonResp("""{"session_id":"sess-b","events":[]}""")
                        "/v1/app/approvals" -> jsonResp("""{"approvals":[]}""")
                        "/v1/app/clarifications" -> jsonResp("""{"clarifications":[]}""")
                        else -> jsonResp("{}")
                    }
                }
            },
        )
        val sessionA = SessionSummary(id = "sess-a", agentId = "main", origin = "app")
        val sessionB = SessionSummary(id = "sess-b", agentId = "main", origin = "app")
        val (controller, _, _) = createStartedController(
            engine = engine,
            scope = backgroundScope,
            dispatcher = dispatcher,
            initialSessions = listOf(sessionA, sessionB),
        )
        runCurrent()

        controller.openSession(sessionA)
        runCurrent()
        controller.handleHubFrame(HubFrame(stream = "chat", type = "turn.accepted", sessionId = "sess-a"))
        assertTrue(controller.state.value.turnRunning)

        controller.openSession(sessionB)
        runCurrent()
        assertFalse(controller.state.value.turnRunning)

        controller.handleHubFrame(HubFrame(stream = "chat", type = "model.delta", sessionId = "sess-a", payload = JsonObject(mapOf("text" to JsonPrimitive("hi")))))
        assertFalse(controller.state.value.turnRunning)
        assertEquals("", controller.state.value.streamingBuffer)

        controller.openSession(sessionA)
        runCurrent()
        assertTrue(controller.state.value.turnRunning)

        controller.openSession(sessionB)
        runCurrent()
        controller.handleHubFrame(HubFrame(stream = "chat", type = "turn.completed", sessionId = "sess-a"))
        runCurrent()
        controller.openSession(sessionA)
        runCurrent()
        assertFalse(controller.state.value.turnRunning)
        assertTrue(controller.state.value.runningTurnSessionIds.isEmpty())
    }

    @Test
    fun followUpPlaceholderReflectsTheDeliveryMode() {
        assertEquals("Add to this reply…", followUpPlaceholder("steer"))
        assertEquals("Queue a follow-up…", followUpPlaceholder("queue"))
        assertEquals("Interrupt with…", followUpPlaceholder("INTERRUPT"))
        assertEquals("Queue a follow-up…", followUpPlaceholder(""))
        assertEquals(listOf("steer", "queue", "interrupt"), DeliveryModeOptions.map { it.mode })
    }

    @Test
    fun streamingBufferStaysVisibleUntilRefreshResolvesAndRetainsOnRefreshError() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val refreshGate = CompletableDeferred<Unit>()
        var failEvents = false
        var eventRequests = 0

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    when (path) {
                        "/v1/app/sessions" -> jsonResp("""{"sessions":[{"id":"sess-1","agent_id":"main","origin":"app","updated_at":"2026-12-19T05:00:00Z"}]}""")
                        "/v1/app/sessions/sess-1/events" -> {
                            eventRequests++
                            if (eventRequests == 1) {
                                jsonResp("""{"session_id":"sess-1","events":[]}""")
                            } else {
                                refreshGate.await()
                                if (failEvents) {
                                    respond(
                                        content = """{"error":{"code":"internal_error","message":"db busy"}}""",
                                        status = HttpStatusCode.InternalServerError,
                                        headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                                    )
                                } else {
                                    jsonResp("""{"session_id":"sess-1","events":[{"ID":"ev1","SessionID":"sess-1","Sequence":1,"Author":"assistant","Kind":"turn.message","Payload":{"content":{"parts":[{"text":"Final streamed reply"}]}}}]}""")
                                }
                            }
                        }
                        "/v1/app/approvals" -> jsonResp("""{"approvals":[]}""")
                        "/v1/app/clarifications" -> jsonResp("""{"clarifications":[]}""")
                        else -> jsonResp("{}")
                    }
                }
            },
        )

        val (controller, _, _) = createStartedController(
            engine = engine,
            scope = backgroundScope,
            dispatcher = dispatcher,
            initialSessions = listOf(SessionSummary(id = "sess-1", agentId = "main", origin = "app")),
        )
        runCurrent()

        controller.handleHubFrame(
            HubFrame(
                stream = "chat",
                type = "model.delta",
                sessionId = "sess-1",
                payload = JsonObject(mapOf("text" to JsonPrimitive("Final streamed reply"))),
            ),
        )
        assertEquals("Final streamed reply", controller.state.value.streamingBuffer)

        controller.handleHubFrame(
            HubFrame(
                stream = "chat",
                type = "turn.completed",
                sessionId = "sess-1",
            ),
        )
        runCurrent()

        assertFalse(controller.state.value.turnRunning)
        assertEquals("Final streamed reply", controller.state.value.streamingBuffer)

        refreshGate.complete(Unit)
        runCurrent()

        assertEquals("", controller.state.value.streamingBuffer)
        assertNull(controller.state.value.streamRefreshError)
        assertEquals(1, controller.state.value.events.size)

        failEvents = true
        controller.handleHubFrame(
            HubFrame(
                stream = "chat",
                type = "model.delta",
                sessionId = "sess-1",
                payload = JsonObject(mapOf("text" to JsonPrimitive("Preserved on failure"))),
            ),
        )
        controller.handleHubFrame(
            HubFrame(
                stream = "chat",
                type = "turn.completed",
                sessionId = "sess-1",
            ),
        )
        runCurrent()

        assertEquals("Preserved on failure", controller.state.value.streamingBuffer)
        assertNotNull(controller.state.value.streamRefreshError)

        failEvents = false
        controller.retryRefreshActiveSession()
        runCurrent()

        assertEquals("", controller.state.value.streamingBuffer)
        assertNull(controller.state.value.streamRefreshError)
    }

    @Test
    fun talkRmsUpdatesDoNotEmitAuraUiState() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { jsonResp("{}") }
            },
        )
        val (controller, _, _) = createStartedController(engine, backgroundScope, dispatcher)

        controller.enterTalkMode()
        runCurrent()

        var stateEmissions = 0
        val collectJob = backgroundScope.launch(dispatcher) {
            controller.state.drop(1).collect { stateEmissions++ }
        }

        repeat(25) { idx ->
            controller.onMicRmsUpdated((idx + 1) / 25f)
            controller.onPlaybackRmsUpdated((idx + 1) / 30f)
        }
        runCurrent()
        collectJob.cancel()

        assertEquals(0, stateEmissions)
        assertEquals(1f, controller.talkMicRmsFlow.value, 0.001f)
        assertEquals(25f / 30f, controller.talkPlaybackRmsFlow.value, 0.001f)
    }

    @Test
    fun streamingMarkdownHelperDefersHighlightingForUnclosedCodeFences() {
        val unclosed = "Here is code:\n```kotlin\nfun main() {\n    println(1)"
        val closed = "$unclosed\n}\n```\nDone."
        val tildeUnclosed = "~~~\nline"
        val tildeClosed = "~~~\nline\n~~~"

        assertTrue(hasUnclosedCodeFence(unclosed))
        assertFalse(shouldHighlightCodeBlock(unclosed, isStreaming = true))
        assertTrue(shouldHighlightCodeBlock(unclosed, isStreaming = false))

        assertFalse(hasUnclosedCodeFence(closed))
        assertTrue(shouldHighlightCodeBlock(closed, isStreaming = true))

        assertTrue(hasUnclosedCodeFence(tildeUnclosed))
        assertFalse(hasUnclosedCodeFence(tildeClosed))
    }

    @Test
    fun inSampleSizeAndBoundedByteLruCacheRespectLimits() {
        assertEquals(1, calculateInSampleSize(800, 600, 1080, 1080))
        assertEquals(4, calculateInSampleSize(4000, 3000, 1080, 1080))
        assertEquals(2, calculateInSampleSize(2160, 1080, 1080, 1080))
        assertEquals(1, calculateInSampleSize(0, 0, 1080, 1080))

        val cache = BoundedByteLruCache<String, ByteArray>(maxBytes = 10, sizeOf = { it.size })
        assertTrue(cache.put("a", ByteArray(4)))
        assertTrue(cache.put("b", ByteArray(4)))
        assertEquals(8, cache.currentBytes())

        assertNotNull(cache.get("a"))
        assertTrue(cache.put("c", ByteArray(4)))

        assertTrue(cache.currentBytes() <= 10)
        assertTrue(cache.contains("a"))
        assertFalse(cache.contains("b"))
        assertTrue(cache.contains("c"))
        assertFalse(cache.put("too-big", ByteArray(12)))
        assertEquals(8, cache.currentBytes())
    }

    @Test
    fun handleIncomingSharePopulatesDraftAndQueuesUploadBehindAppLock() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var uploadCalls = 0
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when (req.url.encodedPath) {
                        "/v1/app/sessions" -> jsonResp("""{"sessions":[{"id":"sess-share","agent_id":"main","origin":"app","updated_at":"2026-12-19T05:00:00Z"}]}""")
                        "/v1/app/sessions/sess-share/events" -> jsonResp("""{"session_id":"sess-share","events":[]}""")
                        "/v1/app/attachments" -> {
                            uploadCalls++
                            jsonResp("""{"session_id":"sess-share","upload_key":"up_1","sha256":"abc","kind":"image","primary_artifact_id":"art_shared_1"}""")
                        }
                        "/v1/app/approvals" -> jsonResp("""{"approvals":[]}""")
                        "/v1/app/clarifications" -> jsonResp("""{"clarifications":[]}""")
                        else -> jsonResp("{}")
                    }
                }
            },
        )

        val (controller, _, _) = createStartedController(engine, backgroundScope, dispatcher, appLockEnabled = true)
        assertTrue(controller.state.value.appLocked)

        controller.handleIncomingShare(
            text = "Shared note",
            files = listOf(SharedFileInput("photo.jpg", "image/jpeg", byteArrayOf(1, 2, 3))),
        )
        runCurrent()

        assertEquals("", controller.state.value.activeDraft)
        assertEquals(0, uploadCalls)
        assertTrue(controller.state.value.pendingAttachments.isEmpty())

        controller.unlockAppLock()
        runCurrent()

        assertEquals("Shared note", controller.state.value.activeDraft)
        assertEquals(1, uploadCalls)
        assertEquals(listOf("art_shared_1"), controller.state.value.pendingAttachments.map { it.artifactId })
    }

    @Test
    fun drawerSessionDeleteHandlesCascadeForksAndWsBroadcast() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    when {
                        path == "/v1/app/sessions" && req.method == HttpMethod.Get -> jsonResp(
                            """{"sessions":[
                                {"id":"parent","agent_id":"main","origin":"app","title":"Parent","updated_at":"2026-12-19T05:02:00Z"},
                                {"id":"child","agent_id":"main","origin":"app","title":"Child","updated_at":"2026-12-19T05:01:00Z"},
                                {"id":"leaf","agent_id":"main","origin":"app","title":"Leaf","updated_at":"2026-12-19T05:00:00Z"}
                            ]}""",
                        )
                        path == "/v1/app/sessions/parent" && req.method == HttpMethod.Delete -> {
                            val cascade = req.url.parameters["cascade_forks"] == "true"
                            if (!cascade) {
                                respond(
                                    content = """{"error":{"code":"session_has_forks","message":"session has forked child sessions"}}""",
                                    status = HttpStatusCode.Conflict,
                                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                                )
                            } else {
                                jsonResp("""{"deleted":true,"session_id":"parent","deleted_session_ids":["child","parent"]}""")
                            }
                        }
                        path.endsWith("/events") -> jsonResp("""{"session_id":"leaf","events":[]}""")
                        path == "/v1/app/approvals" -> jsonResp("""{"approvals":[]}""")
                        path == "/v1/app/clarifications" -> jsonResp("""{"clarifications":[]}""")
                        else -> jsonResp("{}")
                    }
                }
            },
        )

        val (controller, local, _) = createStartedController(
            engine = engine,
            scope = backgroundScope,
            dispatcher = dispatcher,
            initialSessions = listOf(
                SessionSummary(id = "parent", agentId = "main", origin = "app", title = "Parent"),
                SessionSummary(id = "child", agentId = "main", origin = "app", title = "Child"),
                SessionSummary(id = "leaf", agentId = "main", origin = "app", title = "Leaf"),
            ),
        )
        runCurrent()
        assertEquals(listOf("parent", "child", "leaf"), controller.state.value.sessions.map { it.id })

        controller.deleteSession("parent", cascadeForks = false)
        runCurrent()
        assertEquals("parent", controller.state.value.pendingCascadeDeleteSessionId)
        assertEquals(3, controller.state.value.sessions.size)

        controller.deleteSession("parent", cascadeForks = true)
        runCurrent()
        assertNull(controller.state.value.pendingCascadeDeleteSessionId)
        assertEquals(listOf("leaf"), controller.state.value.sessions.map { it.id })
        assertEquals("leaf", controller.state.value.activeSessionId)
        assertEquals(listOf("leaf"), local.listSessions().map { it.id })

        controller.handleHubFrame(
            HubFrame(
                stream = "chat",
                type = "session.deleted",
                sessionId = "leaf",
                payload = buildJsonObject {
                    put("session_id", "leaf")
                    put("deleted_session_ids", buildJsonArray { add(JsonPrimitive("leaf")) })
                },
            ),
        )
        runCurrent()
        assertTrue(controller.state.value.sessions.isEmpty())
        assertTrue(local.listSessions().isEmpty())
        assertTrue(controller.state.value.activeSessionId != "leaf")
    }

    @Test
    fun outboxRetryAndDiscardAndSessionLoadingAndDraftPersistenceWork() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val sessBGate = CompletableDeferred<Unit>()
        var sendAttempts = 0

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when (req.url.encodedPath) {
                        "/v1/app/sessions" -> jsonResp(
                            """{"sessions":[
                                {"id":"sess-a","agent_id":"main","origin":"app","title":"A","updated_at":"2026-12-19T05:02:00Z"},
                                {"id":"sess-b","agent_id":"main","origin":"app","title":"B","updated_at":"2026-12-19T05:01:00Z"}
                            ]}""",
                        )
                        "/v1/app/sessions/sess-a/events" -> jsonResp("""{"session_id":"sess-a","events":[]}""")
                        "/v1/app/sessions/sess-b/events" -> {
                            sessBGate.await()
                            jsonResp("""{"session_id":"sess-b","events":[]}""")
                        }
                        "/v1/app/sessions/sess-a/messages" -> {
                            sendAttempts++
                            jsonResp("""{"turn_id":"t1","session_id":"sess-a","state":"queued"}""")
                        }
                        "/v1/app/approvals" -> jsonResp("""{"approvals":[]}""")
                        "/v1/app/clarifications" -> jsonResp("""{"clarifications":[]}""")
                        else -> jsonResp("{}")
                    }
                }
            },
        )

        val (controller, local, _) = createStartedController(
            engine = engine,
            scope = backgroundScope,
            dispatcher = dispatcher,
            initialSessions = listOf(
                SessionSummary(id = "sess-a", agentId = "main", origin = "app", title = "A"),
                SessionSummary(id = "sess-b", agentId = "main", origin = "app", title = "B"),
            ),
        )
        runCurrent()

        val failedRetry = OutboxMessage(
            idempotencyKey = "msg-retry",
            sessionId = "sess-a",
            text = "Retry me",
            state = OutboxState.FAILED,
            attempts = 1,
            createdAtMs = 1L,
            lastError = "network error",
        )
        val failedDiscard = OutboxMessage(
            idempotencyKey = "msg-discard",
            sessionId = "sess-a",
            text = "Discard me",
            state = OutboxState.FAILED,
            attempts = 1,
            createdAtMs = 2L,
            lastError = "invalid",
        )
        local.enqueueOutbox(failedRetry)
        local.enqueueOutbox(failedDiscard)

        controller.discardOutboxItem("msg-discard")
        runCurrent()
        assertEquals(listOf("msg-retry"), local.listOutboxForSession("sess-a").map { it.idempotencyKey })

        controller.retryOutboxItem("msg-retry")
        runCurrent()
        assertEquals(1, sendAttempts)
        assertTrue(local.listOutboxForSession("sess-a").isEmpty())

        controller.updateSessionDraft("Draft for A")
        assertEquals("Draft for A", controller.state.value.activeDraft)

        val sessB = controller.state.value.sessions.first { it.id == "sess-b" }
        controller.openSession(sessB)
        runCurrent()

        assertEquals("sess-b", controller.state.value.loadingSessionId)
        assertEquals("", controller.state.value.activeDraft)

        controller.updateSessionDraft("Draft for B")
        sessBGate.complete(Unit)
        runCurrent()

        assertNull(controller.state.value.loadingSessionId)
        assertEquals("Draft for B", controller.state.value.activeDraft)

        val sessA = controller.state.value.sessions.first { it.id == "sess-a" }
        controller.openSession(sessA)
        runCurrent()
        assertEquals("Draft for A", controller.state.value.activeDraft)
    }

    private fun io.ktor.client.engine.mock.MockRequestHandleScope.jsonResp(body: String) = respond(
        content = body,
        status = HttpStatusCode.OK,
        headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
    )

    private suspend fun createStartedController(
        engine: MockEngine,
        scope: kotlinx.coroutines.CoroutineScope,
        dispatcher: kotlinx.coroutines.CoroutineDispatcher,
        appLockEnabled: Boolean = false,
        initialSessions: List<SessionSummary> = emptyList(),
    ): Triple<AuraAppController, MemStore, MemCredStore> {
        val creds = MemCredStore()
        creds.save(
            PairedDeviceState(
                baseUrl = "https://aura.example.com",
                serverFingerprint = "sha256:" + "a".repeat(64),
                deviceId = "dev1",
                credential = "aura_dev_1",
                deviceName = "Pixel",
                publicKeyAlg = "ecdsa_p256",
                appLockEnabled = appLockEnabled,
            ),
        )
        val local = MemStore()
        if (initialSessions.isNotEmpty()) {
            local.upsertSessions(initialSessions)
        }
        val keys = FakeKeys()
        val api = AuraApiClient(engine)
        val rt = AuraRealtimeClient(api.httpClient)
        val controller = AuraAppController(
            scope = scope,
            api = api,
            realtime = rt,
            localStore = local,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, keys, creds),
            outboxCoordinator = OutboxCoordinator(api, local, creds) { 1000L },
            approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
            revocationCoordinator = RevocationCoordinator(rt, local, creds, keys),
        )
        controller.start()
        return Triple(controller, local, creds)
    }

    private class MemCredStore : SecureCredentialStore {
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
        ) {
            state = state?.copy(
                appLockEnabled = appLockEnabled ?: state?.appLockEnabled ?: false,
                palette = palette ?: state?.palette ?: AuraPalette.MONOCHROME,
                themeMode = themeMode ?: state?.themeMode ?: AuraThemeMode.SYSTEM,
                quietHoursEnabled = quietHoursEnabled ?: state?.quietHoursEnabled ?: false,
            )
        }
        override suspend fun wipeAll() {
            state = null
        }
    }

    private class FakeKeys : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey("ecdsa_p256", "AAAA")
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature = UnlockSignature("asn1_der", "BBBB")
        override suspend fun deleteUnlockKey() = Unit
    }

    private class MemStore : AuraLocalStore {
        private val sessions = linkedMapOf<String, SessionSummary>()
        private val events = linkedMapOf<String, MutableMap<Long, TurnEvent>>()
        private val approvals = linkedMapOf<String, ApprovalCardView>()
        private val clarifications = linkedMapOf<String, ClarificationView>()
        private val outbox = linkedMapOf<String, OutboxMessage>()

        override suspend fun upsertSessions(sessions: List<SessionSummary>) {
            sessions.forEach { this.sessions[it.id] = it }
        }
        override suspend fun listSessions(): List<SessionSummary> = sessions.values.toList()
        override suspend fun deleteSession(sessionId: String) {
            sessions.remove(sessionId)
            events.remove(sessionId)
            outbox.entries.removeAll { it.value.sessionId == sessionId }
        }
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) {
            val bucket = this.events.getOrPut(sessionId) { linkedMapOf() }
            events.forEach { bucket[it.sequence] = it }
        }
        override suspend fun listEvents(sessionId: String): List<TurnEvent> =
            events[sessionId]?.values?.sortedBy { it.sequence }.orEmpty()
        override suspend fun latestEventSequence(sessionId: String): Long =
            events[sessionId]?.keys?.maxOrNull() ?: 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) {
            this.approvals.clear()
            approvals.forEach { this.approvals[it.tokenId] = it }
        }
        override suspend fun upsertApproval(approval: ApprovalCardView) {
            approvals[approval.tokenId] = approval
        }
        override suspend fun listApprovals(): List<ApprovalCardView> = approvals.values.toList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) {
            this.clarifications.clear()
            clarifications.forEach { this.clarifications[it.tokenId] = it }
        }
        override suspend fun upsertClarification(clarification: ClarificationView) {
            clarifications[clarification.tokenId] = clarification
        }
        override suspend fun listClarifications(): List<ClarificationView> = clarifications.values.toList()
        override suspend fun enqueueOutbox(message: OutboxMessage) {
            outbox[message.idempotencyKey] = message
        }
        override suspend fun listPendingOutbox(): List<OutboxMessage> =
            outbox.values.filter { it.state == OutboxState.QUEUED || it.state == OutboxState.SENDING }
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> =
            outbox.values.filter { it.sessionId == sessionId && it.state != OutboxState.SENT }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {
            outbox[idempotencyKey]?.let {
                outbox[idempotencyKey] = it.copy(state = state, attempts = attempts, lastError = lastError)
            }
        }
        override suspend fun deleteOutbox(idempotencyKey: String) {
            outbox.remove(idempotencyKey)
        }
        override suspend fun wipeAll() {
            sessions.clear()
            events.clear()
            approvals.clear()
            clarifications.clear()
            outbox.clear()
        }
    }
}
