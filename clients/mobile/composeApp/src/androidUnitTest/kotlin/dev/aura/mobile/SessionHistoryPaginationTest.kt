package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.ListSessionsResponse
import dev.aura.mobile.protocol.SessionEventsResponse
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
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class SessionHistoryPaginationTest {

    private fun makePairedState(): PairedDeviceState = PairedDeviceState(
        baseUrl = "https://aura.example.com",
        serverFingerprint = "sha256:" + "a".repeat(64),
        deviceId = "dev-pag",
        credential = "aura_dev_pag",
        deviceName = "Pixel",
        publicKeyAlg = "ecdsa_p256",
        capabilities = listOf("chat"),
    )

    private fun makeEvent(sessionId: String, seq: Long): TurnEvent = TurnEvent(
        id = "ev-$seq",
        sessionId = sessionId,
        sequence = seq,
        turnId = "turn-$seq",
        author = "owner",
        kind = "turn.message",
        payload = buildJsonObject {
            put("role", JsonPrimitive("user"))
            put("text", JsonPrimitive("Message $seq"))
        },
        createdAt = "2026-12-19T10:00:00Z",
    )

    @Test
    fun tailFirstSingleRequestOpenAndBeforeSeqPrependToExhaustion() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val sessionId = "main/app/long-history"
        val allEvents = (1L..250L).map { makeEvent(sessionId, it) }
        val eventRequests = mutableListOf<String>()

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                    when {
                        path == "/v1/app/sessions" -> respond(
                            content = AuraWireJson.encodeToString(
                                ListSessionsResponse.serializer(),
                                ListSessionsResponse(
                                    sessions = listOf(
                                        SessionSummary(
                                            id = sessionId,
                                            agentId = "main",
                                            origin = "app",
                                            title = "Long History",
                                            updatedAt = "2026-12-19T12:00:00Z",
                                        ),
                                    ),
                                    hasMore = false,
                                ),
                            ),
                            status = HttpStatusCode.OK,
                            headers = jsonHeaders,
                        )

                        path == "/v1/app/sessions/$sessionId/events" -> {
                            val tail = req.url.parameters["tail"]
                            val beforeSeq = req.url.parameters["before_seq"]?.toLongOrNull()
                            val afterSeq = req.url.parameters["after_seq"]?.toLongOrNull()
                            val limit = req.url.parameters["limit"]?.toIntOrNull() ?: 100
                            eventRequests.add("tail=$tail&before=$beforeSeq&after=$afterSeq&limit=$limit")

                            val resp = when {
                                tail == "1" -> {
                                    val slice = allEvents.takeLast(limit)
                                    SessionEventsResponse(
                                        sessionId = sessionId,
                                        events = slice,
                                        hasMoreBefore = slice.first().sequence > 1L,
                                        oldestSeq = slice.first().sequence,
                                        latestSeq = allEvents.last().sequence,
                                    )
                                }

                                beforeSeq != null -> {
                                    val eligible = allEvents.filter { it.sequence < beforeSeq }
                                    val slice = eligible.takeLast(limit)
                                    SessionEventsResponse(
                                        sessionId = sessionId,
                                        events = slice,
                                        hasMoreBefore = eligible.size > slice.size,
                                        oldestSeq = slice.firstOrNull()?.sequence ?: 0L,
                                        latestSeq = allEvents.last().sequence,
                                    )
                                }

                                else -> {
                                    val bound = afterSeq ?: 0L
                                    val slice = allEvents.filter { it.sequence > bound }.take(limit)
                                    SessionEventsResponse(
                                        sessionId = sessionId,
                                        events = slice,
                                        hasMoreBefore = bound > 0L,
                                        oldestSeq = slice.firstOrNull()?.sequence ?: 0L,
                                        latestSeq = allEvents.last().sequence,
                                    )
                                }
                            }
                            respond(
                                content = AuraWireJson.encodeToString(SessionEventsResponse.serializer(), resp),
                                status = HttpStatusCode.OK,
                                headers = jsonHeaders,
                            )
                        }

                        path == "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                        else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )

        val creds = FakePaginationCredStore(makePairedState())
        val local = FakePaginationLocalStore()
        val keys = FakePaginationKeyStore()
        val api = AuraApiClient(engine)
        val rt = AuraRealtimeClient(api.httpClient)

        val controller = AuraAppController(
            scope = backgroundScope,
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
        runCurrent()
        eventRequests.clear()

        controller.openSession(SessionSummary(id = sessionId, agentId = "main", origin = "app"))
        runCurrent()

        assertEquals(1, eventRequests.size)
        assertEquals("tail=1&before=null&after=null&limit=100", eventRequests.single())
        assertEquals(100, controller.state.value.events.size)
        assertEquals(151L, controller.state.value.events.first().sequence)
        assertEquals(250L, controller.state.value.events.last().sequence)
        assertTrue(controller.state.value.hasMoreBefore)
        assertFalse(controller.state.value.loadingOlderEvents)

        controller.loadOlderEvents()
        runCurrent()

        assertEquals(2, eventRequests.size)
        assertEquals("tail=null&before=151&after=null&limit=100", eventRequests.last())
        assertEquals(200, controller.state.value.events.size)
        assertEquals(51L, controller.state.value.events.first().sequence)
        assertEquals(250L, controller.state.value.events.last().sequence)
        assertTrue(controller.state.value.hasMoreBefore)

        controller.loadOlderEvents()
        runCurrent()

        assertEquals(3, eventRequests.size)
        assertEquals("tail=null&before=51&after=null&limit=100", eventRequests.last())
        assertEquals(250, controller.state.value.events.size)
        assertEquals((1L..250L).toList(), controller.state.value.events.map { it.sequence })
        assertFalse(controller.state.value.hasMoreBefore)
        assertEquals(250, local.listEvents(sessionId).size)

        // Calling loadOlderEvents after exhaustion is a no-op
        controller.loadOlderEvents()
        runCurrent()
        assertEquals(3, eventRequests.size)
    }

    @Test
    fun sessionListCursorPaginationAppendsWithoutDuplicatesAndPersists() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val page1Sessions = (1..50).map { i ->
            SessionSummary(
                id = "main/app/sess-${i.toString().padStart(3, '0')}",
                agentId = "main",
                origin = "app",
                title = "Session $i",
                updatedAt = "2026-12-19T12:${(60 - i).toString().padStart(2, '0')}:00Z",
            )
        }
        val page2Sessions = (51..65).map { i ->
            SessionSummary(
                id = "main/app/sess-${i.toString().padStart(3, '0')}",
                agentId = "main",
                origin = "app",
                title = "Session $i",
                updatedAt = "2026-12-19T11:${(65 - i).toString().padStart(2, '0')}:00Z",
            )
        }
        val seenCursors = mutableListOf<String?>()

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                    when (path) {
                        "/v1/app/sessions" -> {
                            val cursor = req.url.parameters["cursor"]
                            seenCursors.add(cursor)
                            val resp = if (cursor == null) {
                                ListSessionsResponse(
                                    sessions = page1Sessions,
                                    nextCursor = "cur_page_2",
                                    hasMore = true,
                                )
                            } else {
                                assertEquals("cur_page_2", cursor)
                                ListSessionsResponse(
                                    sessions = page2Sessions,
                                    nextCursor = null,
                                    hasMore = false,
                                )
                            }
                            respond(
                                content = AuraWireJson.encodeToString(ListSessionsResponse.serializer(), resp),
                                status = HttpStatusCode.OK,
                                headers = jsonHeaders,
                            )
                        }

                        "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                        "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                        else -> respond("""{"session_id":"","events":[]}""", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )

        val creds = FakePaginationCredStore(makePairedState())
        val local = FakePaginationLocalStore()
        val keys = FakePaginationKeyStore()
        val api = AuraApiClient(engine)
        val rt = AuraRealtimeClient(api.httpClient)

        val controller = AuraAppController(
            scope = backgroundScope,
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
        runCurrent()

        assertEquals(50, controller.state.value.sessions.size)
        assertTrue(controller.state.value.hasMoreSessions)
        assertEquals("cur_page_2", controller.state.value.sessionsNextCursor)
        assertFalse(controller.state.value.loadingMoreSessions)

        controller.loadMoreSessions()
        runCurrent()

        assertEquals(65, controller.state.value.sessions.size)
        assertEquals(65, controller.state.value.sessions.map { it.id }.distinct().size)
        assertFalse(controller.state.value.hasMoreSessions)
        assertNull(controller.state.value.sessionsNextCursor)
        assertFalse(controller.state.value.loadingMoreSessions)
        assertEquals(65, local.listSessions().size)
        assertEquals(listOf(null, "cur_page_2"), seenCursors)
    }

    private class FakePaginationCredStore(private var value: PairedDeviceState?) : SecureCredentialStore {
        override suspend fun load(): PairedDeviceState? = value
        override suspend fun save(state: PairedDeviceState) { value = state }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
            value = value?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
        }
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {
            value = value?.copy(
                appLockEnabled = appLockEnabled ?: value!!.appLockEnabled,
                palette = palette ?: value!!.palette,
                themeMode = themeMode ?: value!!.themeMode,
                quietHoursEnabled = quietHoursEnabled ?: value!!.quietHoursEnabled,
            )
        }
        override suspend fun wipeAll() { value = null }
    }

    private class FakePaginationKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey("ecdsa_p256", "BA==")
        override suspend fun signApprovalUnlock(canonicalMessage: ByteArray, promptTitle: String, promptSubtitle: String): UnlockSignature =
            UnlockSignature("asn1_der", "MEQCIA==")
        override suspend fun deleteUnlockKey() = Unit
    }

    private class FakePaginationLocalStore : AuraLocalStore {
        private val sessions = linkedMapOf<String, SessionSummary>()
        private val events = mutableMapOf<String, LinkedHashMap<Long, TurnEvent>>()

        override suspend fun upsertSessions(sessions: List<SessionSummary>) {
            sessions.forEach { this.sessions[it.id] = it }
        }

        override suspend fun listSessions(): List<SessionSummary> = sessions.values.toList()

        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) {
            val map = this.events.getOrPut(sessionId) { linkedMapOf() }
            events.forEach { map[it.sequence] = it }
        }

        override suspend fun listEvents(sessionId: String): List<TurnEvent> =
            events[sessionId]?.values?.sortedBy { it.sequence }.orEmpty()

        override suspend fun latestEventSequence(sessionId: String): Long =
            events[sessionId]?.keys?.maxOrNull() ?: 0L

        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) = Unit
        override suspend fun upsertApproval(approval: ApprovalCardView) = Unit
        override suspend fun listApprovals(): List<ApprovalCardView> = emptyList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) = Unit
        override suspend fun upsertClarification(clarification: ClarificationView) = Unit
        override suspend fun listClarifications(): List<ClarificationView> = emptyList()
        override suspend fun enqueueOutbox(message: OutboxMessage) = Unit
        override suspend fun listPendingOutbox(): List<OutboxMessage> = emptyList()
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> = emptyList()
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) = Unit
        override suspend fun deleteOutbox(idempotencyKey: String) = Unit
        override suspend fun wipeAll() {
            sessions.clear()
            events.clear()
        }
    }
}
