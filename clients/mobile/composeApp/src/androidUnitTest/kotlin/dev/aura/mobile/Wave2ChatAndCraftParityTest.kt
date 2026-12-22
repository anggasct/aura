package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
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
import dev.aura.mobile.ui.screens.buildWorkspaceHubState
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.AuraUiState
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpMethod
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

@OptIn(ExperimentalCoroutinesApi::class)
class Wave2ChatAndCraftParityTest {

    @Test
    fun forkSessionCallsContinueEndpointWithSlashedIdOpensChildSessionAndShowsToast() =
        runTest(UnconfinedTestDispatcher()) {
            val dispatcher = UnconfinedTestDispatcher(testScheduler)
            var continueCalled = false
            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                        when {
                            req.method == HttpMethod.Post && req.url.encodedPath == "/v1/app/sessions/main/app/123/continue" -> {
                                continueCalled = true
                                respond(
                                    """{"session_id":"fork:sess_fork_1","fork_id":"fk_record_uuid_999","source_session_id":"main/app/123","source_sequence":4,"tainted":false,"created_at":"2026-12-22T16:00:00Z"}""",
                                    HttpStatusCode.OK,
                                    jsonHeaders,
                                )
                            }
                            req.url.encodedPath == "/v1/app/sessions" -> respond(
                                """{"sessions":[{"id":"main/app/123","agent_id":"main","origin":"app","title":"Original"},{"id":"fork:sess_fork_1","agent_id":"main","origin":"app","title":"Original (Fork)"}]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                            req.url.encodedPath == "/v1/app/sessions/fork:sess_fork_1/events" -> respond(
                                """{"session_id":"fork:sess_fork_1","events":[]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                            req.url.encodedPath == "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                            req.url.encodedPath == "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                            else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                        }
                    }
                },
            )

            val creds = InMemCredStore().apply { save(samplePaired()) }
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

            controller.forkSession("main/app/123")
            runCurrent()

            assertTrue("forkSession must POST /v1/app/sessions/main/app/123/continue", continueCalled)
            assertEquals("fork:sess_fork_1", controller.state.value.activeSessionId)
            assertEquals("Forked conversation", controller.state.value.toastMessage)

            controller.openCanvasPanel()
            assertEquals(AuraAppController.CANVAS_EMPTY_SHEET_ID, controller.state.value.inspectingCanvasPanelId)
            controller.dismissCanvasSheet()
            assertEquals(null, controller.state.value.inspectingCanvasPanelId)
        }

    @Test
    fun workspaceHubAlwaysShowsLiveCanvasTileAndCanonicalLabelsExist() {
        val hub = buildWorkspaceHubState(AuraUiState(canvasPanels = emptyList()))
        assertTrue("Canvas tile must stay discoverable in Hub even with 0 panels", hub.showLiveCanvas)
        assertEquals(0, hub.canvasPanelCount)

        val slashFile = locateMobileFile("ui/components/SlashCommandComponents.kt")
        assertNotNull(slashFile)
        val slashSource = slashFile!!.readText()
        assertTrue(slashSource.contains("text = \"Tune\""))
        assertFalse("Turn Controls label must be retired in favor of Tune", slashSource.contains("text = \"Turn Controls\""))

        val rootFile = locateMobileFile("ui/screens/AuraAppRoot.kt")
        assertNotNull(rootFile)
        val rootSource = rootFile!!.readText()
        assertTrue(rootSource.contains("Text(\"Fork\""))
    }

    private fun locateMobileFile(relPath: String): File? = listOf(
        File("src/commonMain/kotlin/dev/aura/mobile/$relPath"),
        File("composeApp/src/commonMain/kotlin/dev/aura/mobile/$relPath"),
        File("clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/$relPath"),
    ).firstOrNull { it.exists() }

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
