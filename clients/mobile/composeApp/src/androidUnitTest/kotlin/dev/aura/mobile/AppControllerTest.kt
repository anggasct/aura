package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RESTART_POLL_INTERVAL_MS
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.FileAttachmentRef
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
import dev.aura.mobile.ui.state.SetupProviderOption
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.Job
import kotlinx.coroutines.cancel
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class AppControllerTest {

    @Test
    fun unpairedStartsInOnboardingAndPairedHydratesChatAndForksCrossChannel() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath.replace("%3A", ":").replace("%3a", ":")
                    when (path) {
                        "/v1/app/sessions" -> respond(
                            content = """{"sessions":[{"id":"main/discord:999","agent_id":"main","origin":"discord","delivery_mode":"queue","tainted":true,"updated_at":"2026-12-16T12:00:00Z"}]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        "/v1/app/sessions/main/discord:999/events" -> respond(
                            content = """{"session_id":"main/discord:999","events":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        "/v1/app/sessions/main/discord:999/continue" -> respond(
                            content = """{"session_id":"fork:abc123","fork_id":"f1","source_session_id":"main/discord:999","source_sequence":4,"tainted":true,"created_at":"2026-12-16T12:05:00Z"}""",
                            status = HttpStatusCode.Created,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        "/v1/app/sessions/fork:abc123/events" -> respond(
                            content = """{"session_id":"fork:abc123","events":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        "/v1/app/approvals" -> respond(
                            content = """{"approvals":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        "/v1/app/clarifications" -> respond(
                            content = """{"clarifications":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        else -> respond("{}", HttpStatusCode.OK)
                    }
                }
            },
        )

        val creds = FakeCredStore()
        val local = FakeLocalStore()
        val keys = FakeKeyStore()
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
        assertEquals(AppRoute.ONBOARDING, controller.state.value.route)

        creds.save(
            PairedDeviceState(
                baseUrl = "https://aura.example.com",
                serverFingerprint = "sha256:" + "a".repeat(64),
                deviceId = "dev1",
                credential = "aura_dev_1",
                deviceName = "Pixel",
                publicKeyAlg = "ecdsa_p256",
            ),
        )
        local.upsertSessions(
            listOf(
                SessionSummary(
                    id = "main/discord:999",
                    agentId = "main",
                    origin = "discord",
                    tainted = true,
                ),
            ),
        )

        controller.start()
        runCurrent()
        assertEquals(AppRoute.CHAT, controller.state.value.route)
        assertTrue(controller.state.value.isReadOnlyCrossChannel)

        controller.continueCrossChannelInApp()
        runCurrent()
        assertEquals("fork:abc123", controller.state.value.activeSessionId)
        assertFalse(controller.state.value.isReadOnlyCrossChannel)
        assertTrue(controller.state.value.activeSessionTainted)

        controller.updatePalette(AuraPalette.STONE)
        controller.updateThemeMode(AuraThemeMode.LIGHT)
        runCurrent()
        assertEquals(AuraPalette.STONE, creds.load()?.palette)
        assertEquals(AuraThemeMode.LIGHT, creds.load()?.themeMode)

        controller.handleRevoked()
        runCurrent()
        assertEquals(AppRoute.SIGNED_OUT_REVOKED, controller.state.value.route)
        assertNull(creds.load())
        assertTrue(keys.deleted)
    }

    @Test
    fun downloadAttachmentForActionDownloadsAndClearsBusyOrShowsToastOnError() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val expectedBytes = "PDF-BYTES".encodeToByteArray()
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when (req.url.encodedPath) {
                        "/v1/app/attachments/att_ok" -> respond(
                            content = expectedBytes,
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, "application/pdf"),
                        )
                        "/v1/app/attachments/att_fail" -> respond(
                            content = """{"error":{"code":"not_found","message":"Attachment expired"}}""",
                            status = HttpStatusCode.NotFound,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        "/v1/app/sessions" -> respond(
                            content = """{"sessions":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        "/v1/app/approvals" -> respond(
                            content = """{"approvals":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        "/v1/app/clarifications" -> respond(
                            content = """{"clarifications":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        else -> respond("{}", HttpStatusCode.OK)
                    }
                }
            },
        )

        val creds = FakeCredStore()
        creds.save(
            PairedDeviceState(
                baseUrl = "https://aura.example.com",
                serverFingerprint = "sha256:" + "b".repeat(64),
                deviceId = "dev1",
                credential = "aura_dev_1",
                deviceName = "Pixel",
                publicKeyAlg = "ecdsa_p256",
            ),
        )
        val local = FakeLocalStore()
        val keys = FakeKeyStore()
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

        var receivedFile: FileAttachmentRef? = null
        var receivedBytes: ByteArray? = null
        val okRef = FileAttachmentRef("att_ok", "report.pdf", "application/pdf", expectedBytes.size.toLong())
        controller.downloadAttachmentForAction(okRef) { ref, bytes ->
            receivedFile = ref
            receivedBytes = bytes
        }
        runCurrent()

        assertEquals(okRef, receivedFile)
        assertEquals("PDF-BYTES", receivedBytes?.decodeToString())
        assertTrue(controller.state.value.downloadingArtifactIds.isEmpty())

        val failRef = FileAttachmentRef("att_fail", "missing.pdf", "application/pdf", 100L)
        controller.downloadAttachmentForAction(failRef) { _, _ ->
            throw AssertionError("Should not invoke callback on error")
        }
        runCurrent()

        assertTrue(controller.state.value.downloadingArtifactIds.isEmpty())
        assertEquals("Attachment expired", controller.state.value.toastMessage)
    }

    @Test
    fun handleRevokedCancelsInFlightRestartWaitPolling() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
        val fp = "sha256:" + "c".repeat(64)
        var identityProbes = 0
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when (req.url.encodedPath) {
                        "/v1/app/identity" -> {
                            identityProbes += 1
                            respond(
                                content = """{"protocol_version":1,"fingerprint":"$fp","public_key_ed25519":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","public_base_url":"https://aura.example.com","nonce":"0123456789abcdef0123456789abcdef","signature":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA==","boot_id":"boot-old"}""",
                                status = HttpStatusCode.OK,
                                headers = jsonHeaders,
                            )
                        }
                        "/v1/app/config/challenge" -> respond(
                            content = """{"nonce":"${"a".repeat(64)}","domain":"aura-config-apply-v1","device_id":"dev1","action_kind":"system_restart","base_revision":1,"payload_sha256":"${"b".repeat(64)}","expires_at":"2026-12-25T12:01:00Z"}""",
                            status = HttpStatusCode.OK,
                            headers = jsonHeaders,
                        )
                        "/v1/app/system/restart" -> respond(
                            content = """{"restarting":true}""",
                            status = HttpStatusCode.OK,
                            headers = jsonHeaders,
                        )
                        "/v1/app/sessions" -> respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                        "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                        "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                        else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )
        val creds = FakeCredStore()
        creds.save(
            PairedDeviceState(
                baseUrl = "https://aura.example.com",
                serverFingerprint = fp,
                deviceId = "dev1",
                credential = "aura_dev_1",
                deviceName = "Pixel",
                publicKeyAlg = "ecdsa_p256",
            ),
        )
        val local = FakeLocalStore()
        val keys = FakeKeyStore()
        val api = AuraApiClient(engine)
        val rt = AuraRealtimeClient(api.httpClient)
        val configCoord = ConfigControlCoordinator(api, keys, creds)
        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = rt,
            localStore = local,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, keys, creds),
            outboxCoordinator = OutboxCoordinator(api, local, creds) { testScheduler.currentTime },
            approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
            revocationCoordinator = RevocationCoordinator(rt, local, creds, keys),
            configControlCoordinator = configCoord,
            nowMs = { testScheduler.currentTime },
        )
        controller.start()
        runCurrent()

        controller.requestServerRestart()
        runCurrent()
        advanceTimeBy(RESTART_POLL_INTERVAL_MS * 2)
        runCurrent()
        val probesBeforeRevoke = identityProbes
        assertTrue(probesBeforeRevoke >= 2)

        controller.handleRevoked()
        runCurrent()
        assertEquals(AppRoute.SIGNED_OUT_REVOKED, controller.state.value.route)

        advanceTimeBy(RESTART_POLL_INTERVAL_MS * 10)
        runCurrent()
        assertEquals(probesBeforeRevoke, identityProbes)
    }

    @Test
    fun finishSetupWizardPreservesCancellationException() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
        val fp = "sha256:" + "d".repeat(64)
        val probeGate = CompletableDeferred<Unit>()
        val probeEntered = CompletableDeferred<Unit>()
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when (req.url.encodedPath) {
                        "/v1/app/config" -> respond(
                            content = """{"active_revision":0,"global_revision":0,"node_local_revision":0,"config_mode":"ui","safe_mode":false,"pending_restart":false,"pending_restart_fields":[],"etag":"\"rev0\"","config":{},"provenance":{}}""",
                            status = HttpStatusCode.OK,
                            headers = jsonHeaders,
                        )
                        "/v1/app/config/validate" -> respond(
                            content = """{"valid":true,"tier_required":2,"biometric_required":false,"biometric_reasons":[],"restart_required":true,"canonical_patch_sha256":"${"e".repeat(64)}","diff":[]}""",
                            status = HttpStatusCode.OK,
                            headers = jsonHeaders,
                        )
                        "/v1/app/identity" -> {
                            probeEntered.complete(Unit)
                            probeGate.await()
                            respond("{}", HttpStatusCode.OK, jsonHeaders)
                        }
                        "/v1/app/sessions" -> respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                        "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                        "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                        else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )
        val creds = FakeCredStore()
        creds.save(
            PairedDeviceState(
                baseUrl = "https://aura.example.com",
                serverFingerprint = fp,
                deviceId = "dev1",
                credential = "aura_dev_1",
                deviceName = "Pixel",
                publicKeyAlg = "ecdsa_p256",
            ),
        )
        val local = FakeLocalStore()
        val keys = FakeKeyStore()
        val api = AuraApiClient(engine)
        val rt = AuraRealtimeClient(api.httpClient)
        val childScope = CoroutineScope(dispatcher + Job())
        val controller = AuraAppController(
            scope = childScope,
            api = api,
            realtime = rt,
            localStore = local,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, keys, creds),
            outboxCoordinator = OutboxCoordinator(api, local, creds) { testScheduler.currentTime },
            approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
            revocationCoordinator = RevocationCoordinator(rt, local, creds, keys),
            configControlCoordinator = ConfigControlCoordinator(api, keys, creds),
            nowMs = { testScheduler.currentTime },
        )
        controller.start()
        runCurrent()

        controller.selectSetupProvider(SetupProviderOption.OPENAI)
        controller.updateSetupModelId("gpt-5-mini")
        controller.finishSetupWizard()
        runCurrent()
        probeEntered.await()
        childScope.cancel()
        runCurrent()

        assertNull(controller.state.value.setupWizard.error)
    }

    private class FakeKeyStore : HardwareKeyStore {
        var deleted = false
        override suspend fun ensureUnlockKeyPair() = DevicePublicKey("ecdsa_p256", "BA==")
        override suspend fun signApprovalUnlock(canonicalMessage: ByteArray, promptTitle: String, promptSubtitle: String) =
            UnlockSignature("asn1_der", "MEQCIA==")
        override suspend fun deleteUnlockKey() { deleted = true }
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
