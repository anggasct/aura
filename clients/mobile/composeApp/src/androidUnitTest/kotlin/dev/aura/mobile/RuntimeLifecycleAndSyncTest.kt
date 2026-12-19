package dev.aura.mobile

import androidx.fragment.app.FragmentActivity
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.network.RealtimeEvent
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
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
import dev.aura.mobile.ui.state.AuraAppController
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
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class RuntimeLifecycleAndSyncTest {

    @Test
    fun activityDetachAndReattachPreservesConnectionTalkEventsAndPendingAttachments() =
        runTest(UnconfinedTestDispatcher()) {
            val dispatcher = UnconfinedTestDispatcher(testScheduler)
            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                        when {
                            req.url.encodedPath == "/v1/app/sessions" -> respond(
                                """{"sessions":[{"id":"s_keep","agent_id":"main","origin":"app","updated_at":"2026-12-19T01:00:00Z"}]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                            req.url.encodedPath == "/v1/app/sessions/s_keep/events" -> respond(
                                """{"session_id":"s_keep","events":[{"ID":"ev1","SessionID":"s_keep","Sequence":1,"TurnID":"t1","Author":"assistant","Kind":"message.completed","SchemaVersion":1,"Payload":{"text":"hello"},"CreatedAt":"2026-12-19T01:00:01Z"}]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                            req.url.encodedPath == "/v1/app/attachments" -> respond(
                                """{"session_id":"s_keep","upload_key":"up_1","sha256":"abc","kind":"image","primary_artifact_id":"att_keep"}""",
                                HttpStatusCode.Created,
                                jsonHeaders,
                            )
                            req.url.encodedPath == "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                            req.url.encodedPath == "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                            else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                        }
                    }
                },
            )
            val creds = CountingCredStore().apply { save(samplePaired()) }
            val local = InMemLocalStore()
            val keys = StubKeyStore()
            val api = AuraApiClient(engine)
            val realtime = AuraRealtimeClient(api.httpClient, ioDispatcher = dispatcher)
            val controller = AuraAppController(
                scope = backgroundScope,
                api = api,
                realtime = realtime,
                localStore = local,
                credentialStore = creds,
                pairingCoordinator = PairingCoordinator(api, keys, creds),
                outboxCoordinator = OutboxCoordinator(api, local, creds) { 1_000L },
                approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
                revocationCoordinator = RevocationCoordinator(realtime, local, creds, keys),
            )
            val container = AuraAppContainer(
                appScope = backgroundScope,
                credentialStore = creds,
                hardwareKeyStore = keys,
                localStore = local,
                apiClient = api,
                realtimeClient = realtime,
                controller = controller,
            )

            val firstActivity = object : ActivityHostHandle {
                override val fragmentActivity: FragmentActivity? = null
            }
            val secondActivity = object : ActivityHostHandle {
                override val fragmentActivity: FragmentActivity? = null
            }
            container.attachActivity(firstActivity)
            container.controller.ensureStarted()
            runCurrent()

            controller.openSession(SessionSummary(id = "s_keep", agentId = "main", origin = "app"))
            runCurrent()
            controller.uploadAttachment("photo.jpg", "image/jpeg", byteArrayOf(1, 2, 3))
            runCurrent()
            controller.enterTalkMode()
            runCurrent()

            assertEquals("s_keep", controller.state.value.activeSessionId)
            assertEquals(1, controller.state.value.events.size)
            assertEquals(1, controller.state.value.pendingAttachments.size)
            assertTrue(controller.state.value.talk.active)

            container.detachActivity(firstActivity)
            assertNull(container.currentActivityHost)

            container.attachActivity(secondActivity)
            container.controller.ensureStarted()
            runCurrent()

            assertNotNull(container.currentActivityHost)
            assertEquals(secondActivity, container.currentActivityHost)
            assertEquals(0, realtime.disconnectCount)
            assertTrue(controller.state.value.talk.active)
            assertEquals("s_keep", controller.state.value.activeSessionId)
            assertEquals(1, controller.state.value.events.size)
            assertEquals(1, controller.state.value.pendingAttachments.size)

            container.detachActivity(firstActivity)
            assertEquals(secondActivity, container.currentActivityHost)
        }

    @Test
    fun streaming300ModelDeltaFramesDebouncesCursorPersistenceAndFlushesFinalSeq() =
        runTest(StandardTestDispatcher()) {
            val dispatcher = StandardTestDispatcher(testScheduler)
            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { respond("{}", HttpStatusCode.OK) }
                },
            )
            val creds = CountingCredStore().apply { save(samplePaired()) }
            val api = AuraApiClient(engine)
            val realtime = AuraRealtimeClient(
                httpClient = api.httpClient,
                onCursorAdvance = { epoch, seq -> creds.updateCursor(epoch, seq) },
                ioDispatcher = dispatcher,
                cursorDebounceMs = 2_000L,
            )

            for (seq in 1L..300L) {
                val frame = """{"stream":"chat","type":"model.delta","session_id":"s1","hub_epoch":"ep_1","ws_seq":$seq,"payload":{"text":"a"}}"""
                realtime.processInboundTextFrame(backgroundScope, frame)
            }
            runCurrent()

            assertEquals(300L, realtime.currentCursor().wsSeq)
            assertTrue(creds.cursorUpdateCalls <= 3)

            advanceTimeBy(2_100L)
            runCurrent()

            assertTrue(creds.cursorUpdateCalls in 1..3)
            assertEquals(300L, creds.load()?.lastWsSeq)
            assertEquals("ep_1", creds.load()?.hubEpoch)
        }

    @Test
    fun burstOf300FramesWithSlowHttpRefreshDropsZeroControlFrames() =
        runTest(UnconfinedTestDispatcher()) {
            val dispatcher = UnconfinedTestDispatcher(testScheduler)
            val slowHttpGate = CompletableDeferred<Unit>()
            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                        if (req.url.encodedPath == "/v1/app/sessions") {
                            slowHttpGate.await()
                            respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                        } else {
                            respond("""{"approvals":[],"clarifications":[],"events":[]}""", HttpStatusCode.OK, jsonHeaders)
                        }
                    }
                },
            )
            val creds = CountingCredStore().apply { save(samplePaired()) }
            val local = InMemLocalStore()
            val keys = StubKeyStore()
            val api = AuraApiClient(engine)
            val realtime = AuraRealtimeClient(api.httpClient, ioDispatcher = dispatcher)
            val controller = AuraAppController(
                scope = backgroundScope,
                api = api,
                realtime = realtime,
                localStore = local,
                credentialStore = creds,
                pairingCoordinator = PairingCoordinator(api, keys, creds),
                outboxCoordinator = OutboxCoordinator(api, local, creds) { 1_000L },
                approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
                revocationCoordinator = RevocationCoordinator(realtime, local, creds, keys),
            )
            controller.start()
            runCurrent()
            val sid = controller.state.value.activeSessionId

            realtime.emitControlEventForTest(RealtimeEvent.SyncRequired("catchup", "ep1", 1L))
            for (seq in 2L..301L) {
                val frame = AuraWireJson.decodeFromString<HubFrame>(
                    """{"stream":"chat","type":"model.delta","session_id":"$sid","hub_epoch":"ep1","ws_seq":$seq,"payload":{"text":"x"}}""",
                )
                realtime.emitControlEventForTest(RealtimeEvent.FrameReceived(frame))
            }
            runCurrent()

            assertEquals(300, controller.state.value.streamingBuffer.length)
            slowHttpGate.complete(Unit)
            runCurrent()
        }

    @Test
    fun sessionEventsPaginateAcross3PagesAndSyncRequiredFlushesOutboxAndTurnCompletedRefreshesDrawer() =
        runTest(UnconfinedTestDispatcher()) {
            val dispatcher = UnconfinedTestDispatcher(testScheduler)
            var outboxPostCount = 0
            var sessionsListCalls = 0
            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                        when {
                            req.url.encodedPath == "/v1/app/sessions" -> {
                                sessionsListCalls++
                                val body = if (sessionsListCalls >= 2) {
                                    """{"sessions":[{"id":"s_paged","agent_id":"main","origin":"app","updated_at":"2026-12-19T02:00:00Z"}]}"""
                                } else {
                                    """{"sessions":[]}"""
                                }
                                respond(body, HttpStatusCode.OK, jsonHeaders)
                            }
                            req.url.encodedPath == "/v1/app/sessions/s_paged/events" -> {
                                val afterSeq = req.url.parameters["after_seq"]?.toLongOrNull() ?: 0L
                                val start = afterSeq + 1L
                                val end = minOf(250L, start + 99L)
                                val items = if (start <= 250L) {
                                    (start..end).joinToString(",") { seq ->
                                        """{"ID":"ev_$seq","SessionID":"s_paged","Sequence":$seq,"TurnID":"t1","Author":"assistant","Kind":"message.completed","SchemaVersion":1,"Payload":{"text":"m$seq"},"CreatedAt":"2026-12-19T02:00:00Z"}"""
                                    }
                                } else {
                                    ""
                                }
                                respond("""{"session_id":"s_paged","events":[$items]}""", HttpStatusCode.OK, jsonHeaders)
                            }
                            req.method == HttpMethod.Post && req.url.encodedPath.endsWith("/messages") -> {
                                outboxPostCount++
                                respond(
                                    """{"turn_id":"turn_1","session_id":"s_paged","state":"accepted"}""",
                                    HttpStatusCode.Accepted,
                                    jsonHeaders,
                                )
                            }
                            req.url.encodedPath == "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                            req.url.encodedPath == "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                            else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                        }
                    }
                },
            )

            val creds = CountingCredStore().apply { save(samplePaired()) }
            val local = InMemLocalStore()
            val keys = StubKeyStore()
            val api = AuraApiClient(engine)
            val realtime = AuraRealtimeClient(api.httpClient, ioDispatcher = dispatcher)
            val controller = AuraAppController(
                scope = backgroundScope,
                api = api,
                realtime = realtime,
                localStore = local,
                credentialStore = creds,
                pairingCoordinator = PairingCoordinator(api, keys, creds),
                outboxCoordinator = OutboxCoordinator(api, local, creds) { 1_000L },
                approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
                revocationCoordinator = RevocationCoordinator(realtime, local, creds, keys),
            )
            controller.start()
            runCurrent()

            local.upsertEvents(
                "s_paged",
                listOf(
                    AuraWireJson.decodeFromString(
                        """{"ID":"ev_1","SessionID":"s_paged","Sequence":1,"TurnID":"t1","Author":"assistant","Kind":"message.completed","SchemaVersion":1,"Payload":{"text":"m1"},"CreatedAt":"2026-12-19T02:00:00Z"}""",
                    ),
                ),
            )
            controller.openSession(SessionSummary(id = "s_paged", agentId = "main", origin = "app"))
            runCurrent()
            assertEquals(250, controller.state.value.events.size)
            assertEquals(1L, controller.state.value.events.first().sequence)
            assertEquals(250L, controller.state.value.events.last().sequence)

            local.enqueueOutbox(
                OutboxMessage(
                    idempotencyKey = "msg_sync_1",
                    sessionId = "s_paged",
                    text = "queued offline",
                    createdAtMs = 1_000L,
                ),
            )
            controller.handleRealtimeEvent(RealtimeEvent.SyncRequired("gap", "ep1", 50L))
            runCurrent()
            assertEquals(1, outboxPostCount)

            sessionsListCalls = 1
            controller.newSession()
            val brandNewSessionId = controller.state.value.activeSessionId
            val completedFrame = AuraWireJson.decodeFromString<HubFrame>(
                """{"stream":"chat","type":"turn.completed","session_id":"$brandNewSessionId","hub_epoch":"ep1","ws_seq":51}""",
            )
            controller.handleHubFrame(completedFrame)
            runCurrent()
            assertTrue(sessionsListCalls >= 2)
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

    private class CountingCredStore : SecureCredentialStore {
        private var state: PairedDeviceState? = null
        var cursorUpdateCalls: Int = 0
        override suspend fun load() = state
        override suspend fun save(state: PairedDeviceState) { this.state = state }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
            cursorUpdateCalls++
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
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) { approvals.forEach { this.approvals[it.tokenId] = it } }
        override suspend fun upsertApproval(approval: ApprovalCardView) { approvals[approval.tokenId] = approval }
        override suspend fun listApprovals() = approvals.values.toList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) { clarifications.forEach { this.clarifications[it.tokenId] = it } }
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
