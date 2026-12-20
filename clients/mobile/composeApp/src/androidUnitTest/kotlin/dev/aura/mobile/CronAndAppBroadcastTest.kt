package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OperationCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.CronJobItem
import dev.aura.mobile.protocol.CronRunItem
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.OperationDataParser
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
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.InboxTab
import dev.aura.mobile.ui.state.OperationsHubTab
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class CronAndAppBroadcastTest {

    private val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())

    @Test
    fun runCronJobNowAutoExpandsAndPollsUntilTerminalCompletion() = runTest {
        var cronRunsCalls = 0
        var cronListCalls = 0

        val controller = buildPairedController { path ->
            when (path) {
                "/v1/app/operations/cron.list" -> {
                    cronListCalls++
                    respond(
                        content = """{"operation_id":"cron.list","data":{"rows":[{"id":"cron_daily","name":"Morning Brief","schedule":"0 8 * * *","timezone":"UTC","state":"active","next_fire":"2026-09-21T08:00:00Z"}]}}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                "/v1/app/operations/cron.run-now" -> respond(
                    content = """{"operation_id":"cron.run-now","data":{"id":"cron_daily","occurrence":"occ_2"}}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/operations/cron.runs" -> {
                    cronRunsCalls++
                    val payload = if (cronRunsCalls == 1) {
                        """{"operation_id":"cron.runs","data":{"rows":[{"id":"occ_2","scheduled_for":"2026-09-20T08:00:00Z","state":"fired","turn":"","error":""}]}}"""
                    } else {
                        """{"operation_id":"cron.runs","data":{"rows":[{"id":"occ_2","scheduled_for":"2026-09-20T08:00:00Z","finished_at":"2026-09-20T08:00:04Z","state":"completed","turn":"turn_2","error":"","summary":"Morning brief ready: 3 action items."}]}}"""
                    }
                    respond(content = payload, status = HttpStatusCode.OK, headers = jsonHeaders)
                }
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }

        controller.openOperationsHub(OperationsHubTab.SCHEDULES)
        runCurrent()
        assertEquals(1, controller.state.value.operationsHub.cronJobs.size)
        assertTrue(controller.state.value.operationsHub.hasContentForActiveTab())

        controller.runCronJobNow("cron_daily")
        runCurrent()

        val duringPoll = controller.state.value.operationsHub
        assertTrue("cron_daily" in duringPoll.expandedCronJobIds)
        assertEquals("cron_daily", duringPoll.pollingCronJobId)
        assertEquals("fired", duringPoll.cronRunsByJobId["cron_daily"]?.firstOrNull()?.status)

        advanceTimeBy(1_000L)
        runCurrent()

        val afterPoll = controller.state.value.operationsHub
        assertNull(afterPoll.pollingCronJobId)
        assertTrue("cron_daily" in afterPoll.expandedCronJobIds)
        val latestRun = afterPoll.cronRunsByJobId["cron_daily"]?.firstOrNull()
        assertEquals("completed", latestRun?.status)
        assertEquals("Morning brief ready: 3 action items.", latestRun?.summary)
        assertEquals(2, cronRunsCalls)
        assertTrue(cronListCalls >= 2)
    }

    @Test
    fun refreshOperationsHubSchedulesPreservesExpandedJobAndReloadsItsRuns() = runTest {
        var cronRunsCalls = 0

        val controller = buildPairedController { path ->
            when (path) {
                "/v1/app/operations/cron.list" -> respond(
                    content = """{"operation_id":"cron.list","data":{"rows":[{"id":"cron_daily","name":"Morning Brief","schedule":"0 8 * * *","timezone":"UTC","state":"active"}]}}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/operations/cron.runs" -> {
                    cronRunsCalls++
                    val summary = if (cronRunsCalls == 1) "Old output" else "Fresh refreshed output"
                    respond(
                        content = """{"operation_id":"cron.runs","data":{"rows":[{"id":"occ_$cronRunsCalls","scheduled_for":"2026-09-20T08:00:00Z","state":"completed","summary":"$summary"}]}}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }

        controller.openOperationsHub(OperationsHubTab.SCHEDULES)
        runCurrent()

        controller.toggleCronJobExpanded("cron_daily")
        runCurrent()
        assertTrue("cron_daily" in controller.state.value.operationsHub.expandedCronJobIds)
        assertEquals("Old output", controller.state.value.operationsHub.cronRunsByJobId["cron_daily"]?.firstOrNull()?.summary)

        controller.refreshOperationsHub(OperationsHubTab.SCHEDULES)
        runCurrent()

        assertTrue("cron_daily" in controller.state.value.operationsHub.expandedCronJobIds)
        assertEquals(2, cronRunsCalls)
        assertEquals("Fresh refreshed output", controller.state.value.operationsHub.cronRunsByJobId["cron_daily"]?.firstOrNull()?.summary)
    }

    @Test
    fun collapsingExpandedScheduleStopsActiveRunPolling() = runTest {
        var cronRunsCalls = 0

        val controller = buildPairedController { path ->
            when (path) {
                "/v1/app/operations/cron.list" -> respond(
                    content = """{"operation_id":"cron.list","data":{"rows":[{"id":"cron_daily","name":"Morning Brief","schedule":"0 8 * * *","timezone":"UTC","state":"active"}]}}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/operations/cron.run-now" -> respond(
                    content = """{"operation_id":"cron.run-now","data":{"id":"cron_daily","occurrence":"occ_live"}}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/operations/cron.runs" -> {
                    cronRunsCalls++
                    respond(
                        content = """{"operation_id":"cron.runs","data":{"rows":[{"id":"occ_live","scheduled_for":"2026-09-20T08:00:00Z","state":"fired"}]}}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }

        controller.openOperationsHub(OperationsHubTab.SCHEDULES)
        runCurrent()
        controller.runCronJobNow("cron_daily")
        runCurrent()

        assertEquals("cron_daily", controller.state.value.operationsHub.pollingCronJobId)
        val callsBeforeCollapse = cronRunsCalls

        controller.toggleCronJobExpanded("cron_daily")
        runCurrent()
        assertFalse("cron_daily" in controller.state.value.operationsHub.expandedCronJobIds)
        assertNull(controller.state.value.operationsHub.pollingCronJobId)

        advanceTimeBy(5_000L)
        runCurrent()
        assertEquals(callsBeforeCollapse, cronRunsCalls)
    }

    @Test
    fun continueInChatFromCronRunSeedsNewChatDraftAndNavigatesToChat() = runTest {
        val controller = buildPairedController { respond("{}", HttpStatusCode.OK, jsonHeaders) }
        val priorSessionId = controller.state.value.activeSessionId

        controller.continueInChatFromCronRun(
            job = CronJobItem(id = "cron_daily", name = "Daily Standup"),
            run = CronRunItem(
                id = "occ_1",
                status = "completed",
                startedAt = "2026-09-20T08:00:00Z",
                summary = "All services healthy; 1 dependency update available.",
            ),
        )

        val st = controller.state.value
        assertEquals(AppRoute.CHAT, st.route)
        assertNotEquals(priorSessionId, st.activeSessionId)
        assertTrue(st.activeDraft.contains("Daily Standup"))
        assertTrue(st.activeDraft.contains("All services healthy; 1 dependency update available."))
    }

    @Test
    fun appBroadcastFramePopulatesInboxUpdatesRefreshesExpandedScheduleAndSupportsContinueInChat() = runTest {
        var cronRunsCalls = 0
        var broadcastStatusCalls = 0

        val controller = buildPairedController { path ->
            when (path) {
                "/v1/app/operations/cron.list" -> respond(
                    content = """{"operation_id":"cron.list","data":{"rows":[{"id":"cron_daily","name":"Morning Brief","schedule":"0 8 * * *","timezone":"UTC","state":"active"}]}}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/operations/cron.runs" -> {
                    cronRunsCalls++
                    respond(
                        content = """{"operation_id":"cron.runs","data":{"rows":[{"id":"occ_9","scheduled_for":"2026-09-20T08:00:00Z","state":"completed","summary":"Delivered via app channel"}]}}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                "/v1/app/operations/broadcast.status" -> {
                    broadcastStatusCalls++
                    respond(
                        content = """{"operation_id":"broadcast.status","data":{"rows":[{"id":"bcst_hist_1","producer":"cron","priority":"info","destination":"default","state":"succeeded","created_at":"2026-09-20T07:00:00Z","content":"{\"text\":\"Earlier digest\"}"}]}}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }

        controller.openOperationsHub(OperationsHubTab.SCHEDULES)
        runCurrent()
        controller.toggleCronJobExpanded("cron_daily")
        runCurrent()
        val initialRunsCalls = cronRunsCalls

        controller.handleHubFrame(
            HubFrame(
                stream = "activity",
                type = "broadcast.delivered",
                payload = buildJsonObject {
                    put("id", "bcst_live_1")
                    put("producer", "cron")
                    put("priority", "warning")
                    put("destination_alias", "default")
                    put("origin_key", "cron:occ_9")
                    put("text", "Server disk usage at 85%.")
                    put("tainted", true)
                    put("delivered_at", "2026-09-20T08:00:05Z")
                },
            ),
        )
        runCurrent()

        val afterFrame = controller.state.value
        assertEquals(1, afterFrame.unreadBroadcastCount)
        assertEquals(1, afterFrame.inboxBadgeCount)
        assertEquals("bcst_live_1", afterFrame.broadcastInbox.first().id)
        assertEquals("Server disk usage at 85%.", afterFrame.broadcastInbox.first().text)
        assertTrue(afterFrame.broadcastInbox.first().tainted)
        assertEquals(initialRunsCalls + 1, cronRunsCalls)

        controller.handleDeepLink("proactive_alert", "bcst_live_1")
        runCurrent()

        val inInbox = controller.state.value
        assertEquals(AppRoute.INBOX, inInbox.route)
        assertEquals(InboxTab.UPDATES, inInbox.inboxTab)
        assertEquals(0, inInbox.unreadBroadcastCount)
        assertTrue(broadcastStatusCalls >= 1)
        assertTrue(inInbox.broadcastInbox.any { it.id == "bcst_hist_1" && it.text == "Earlier digest" })

        val liveItem = inInbox.broadcastInbox.first { it.id == "bcst_live_1" }
        controller.continueInChatFromBroadcast(liveItem)

        val inChat = controller.state.value
        assertEquals(AppRoute.CHAT, inChat.route)
        assertTrue(inChat.activeDraft.contains("Server disk usage at 85%."))
    }

    @Test
    fun parseBroadcastItemsExtractsPlainAndDigestContent() {
        val raw = Json.parseToJsonElement(
            """{
                "rows": [
                    {
                        "id": "bcst_1",
                        "producer": "cron",
                        "priority": "info",
                        "destination": "default",
                        "state": "succeeded",
                        "created_at": "2026-09-20T08:00:00Z",
                        "content": "{\"text\":\"Single report\"}"
                    },
                    {
                        "id": "bcst_2",
                        "producer": "system:digest",
                        "priority": "warning",
                        "destination": "default",
                        "state": "succeeded",
                        "tainted": true,
                        "content": "{\"items\":[{\"content\":{\"text\":\"First notice\"}},{\"content\":{\"text\":\"Second notice\"}}]}"
                    }
                ]
            }""",
        )
        val parsed = OperationDataParser.parseBroadcastItems(raw)
        assertEquals(2, parsed.size)
        assertEquals("Single report", parsed[0].text)
        assertEquals("First notice\n---\nSecond notice", parsed[1].text)
        assertTrue(parsed[1].tainted)
    }

    private suspend fun TestScope.buildPairedController(
        handler: io.ktor.client.engine.mock.MockRequestHandleScope.(String) -> io.ktor.client.request.HttpResponseData,
    ): AuraAppController {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath.replace("%3A", ":").replace("%3a", ":")
                    when (path) {
                        "/v1/app/sessions" -> respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                        "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                        "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                        else -> handler(path)
                    }
                }
            },
        )
        val creds = FakeCredStore()
        creds.save(
            PairedDeviceState(
                baseUrl = "https://aura.example.com",
                serverFingerprint = "sha256:" + "a".repeat(64),
                deviceId = "dev_1",
                credential = "aura_dev_1",
                deviceName = "Pixel",
                publicKeyAlg = "ecdsa_p256",
                capabilities = listOf("chat", "approvals", "notifications"),
            ),
        )
        val local = FakeLocalStore()
        val keys = FakeKeyStore()
        val api = AuraApiClient(engine)
        val rt = AuraRealtimeClient(api.httpClient)
        val ops = OperationCoordinator(api, keys, creds, local) { 1000L }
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
            operationCoordinator = ops,
            cronPollIntervalMs = 1_000L,
            cronPollMaxDurationMs = 10_000L,
        )
        controller.start()
        runCurrent()
        return controller
    }

    private class FakeKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair() = DevicePublicKey("ecdsa_p256", "BA==")
        override suspend fun signApprovalUnlock(canonicalMessage: ByteArray, promptTitle: String, promptSubtitle: String) =
            UnlockSignature("asn1_der", "MEQCIA==")
        override suspend fun deleteUnlockKey() {}
    }

    private class FakeCredStore : SecureCredentialStore {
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
        ) {}
        override suspend fun wipeAll() { state = null }
    }

    private class FakeLocalStore : AuraLocalStore {
        private val sessions = LinkedHashMap<String, SessionSummary>()
        private val events = LinkedHashMap<String, MutableList<TurnEvent>>()
        private val approvals = LinkedHashMap<String, ApprovalCardView>()
        private val clarifications = LinkedHashMap<String, ClarificationView>()
        private val outbox = LinkedHashMap<String, OutboxMessage>()

        override suspend fun upsertSessions(sessions: List<SessionSummary>) { sessions.forEach { this.sessions[it.id] = it } }
        override suspend fun listSessions() = sessions.values.toList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) { this.events.getOrPut(sessionId) { mutableListOf() }.addAll(events) }
        override suspend fun listEvents(sessionId: String) = events[sessionId].orEmpty()
        override suspend fun latestEventSequence(sessionId: String) = events[sessionId]?.maxOfOrNull { it.sequence } ?: 0L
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
