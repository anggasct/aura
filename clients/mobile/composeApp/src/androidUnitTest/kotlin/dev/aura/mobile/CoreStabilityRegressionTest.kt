package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.domain.OperationCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.ImproveProposalItem
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.SmartHomeEntityItem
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
import dev.aura.mobile.ui.screens.ImproveProposalAction
import dev.aura.mobile.ui.screens.improveProposalActionsFor
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.IntegrationsTab
import dev.aura.mobile.ui.state.OperationsHubTab
import dev.aura.mobile.ui.state.ReviewerSafetyTab
import dev.aura.mobile.ui.state.SetupProviderOption
import dev.aura.mobile.ui.state.SetupWizardStep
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
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class CoreStabilityRegressionTest {

    private val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())

    @Test
    fun selfImprovementProposalActionsIgnoreRequiresOwnerApprovalOnDecidedProposals() {
        val awaiting = ImproveProposalItem(
            id = "prop_wait",
            status = "awaiting_approval",
            requiresOwnerApproval = true,
        )
        assertEquals(
            listOf(ImproveProposalAction.APPROVE, ImproveProposalAction.REJECT),
            improveProposalActionsFor(awaiting.status),
        )

        val promotedWithFlag = ImproveProposalItem(
            id = "prop_promoted",
            status = "promoted",
            requiresOwnerApproval = true,
        )
        assertEquals(
            listOf(ImproveProposalAction.UNDO),
            improveProposalActionsFor(promotedWithFlag.status),
        )

        for (status in listOf("rejected", "undone", "expired", "draft", "")) {
            val decided = ImproveProposalItem(
                id = "prop_$status",
                status = status,
                requiresOwnerApproval = true,
            )
            assertTrue(
                "Expected no actions for status '$status'",
                improveProposalActionsFor(decided.status).isEmpty(),
            )
        }
    }

    @Test
    fun nodeAuditEnableAndDisableSurfaceErrorsAndClearOnSuccess() = runTest(UnconfinedTestDispatcher()) {
        var failRequests = true
        val controller = buildPairedController { path ->
            when {
                path == "/v1/app/node/audit" && failRequests -> respond(
                    content = """{"error":{"code":"unavailable","message":"audit offline"}}""",
                    status = HttpStatusCode.ServiceUnavailable,
                    headers = jsonHeaders,
                )
                path == "/v1/app/node/audit" -> respond(
                    content = """{"entries":[]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                path.endsWith("/enable") && failRequests -> respond(
                    content = """{"error":{"code":"forbidden","message":"enable denied"}}""",
                    status = HttpStatusCode.Forbidden,
                    headers = jsonHeaders,
                )
                path.endsWith("/disable") && failRequests -> respond(
                    content = """{"error":{"code":"unavailable","message":"disable failed"}}""",
                    status = HttpStatusCode.ServiceUnavailable,
                    headers = jsonHeaders,
                )
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }

        controller.refreshNodeAudit()
        runCurrent()
        assertEquals("audit offline", controller.state.value.nodeUiState.errorMessage)
        assertEquals("audit offline", controller.state.value.toastMessage)
        assertTrue(controller.state.value.toastIsError)

        controller.requestEnableNodeCapability("camera.capture", "ask_each_time")
        runCurrent()
        assertEquals("enable denied", controller.state.value.nodeUiState.errorMessage)
        assertEquals("enable denied", controller.state.value.toastMessage)
        assertTrue(controller.state.value.toastIsError)

        controller.disableNodeCapability("camera.capture")
        runCurrent()
        assertEquals("disable failed", controller.state.value.nodeUiState.errorMessage)
        assertEquals("disable failed", controller.state.value.toastMessage)
        assertTrue(controller.state.value.toastIsError)

        failRequests = false
        controller.refreshNodeAudit()
        runCurrent()
        assertNull(controller.state.value.nodeUiState.errorMessage)
    }

    @Test
    fun asyncOperationOutcomesClearLoadingAndBusyFlagsAcrossHubs() = runTest(UnconfinedTestDispatcher()) {
        val asyncExecuted = mutableListOf<String>()
        val controller = buildPairedController { path ->
            when {
                path == "/v1/app/commands" -> respond(
                    content = """{"commands":[],"groups":[{"name":"reviewer","operations":[{"id":"reviewer.status"},{"id":"reviewer.rule.list"},{"id":"reviewer.suggestions"}]}]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                path == "/v1/app/operations/home.status" -> respond(
                    content = """{"operation_id":"home.status","data":{"online":true,"configured":true,"enabled":true}}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                path == "/v1/app/operations/home.entities-list" -> respond(
                    content = """{"operation_id":"home.entities-list","data":{"entities":[]}}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                path == "/v1/app/operations/home.rules-list" -> respond(
                    content = """{"operation_id":"home.rules-list","data":{"rules":[]}}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                path == "/v1/app/operations/reviewer.status" -> respond(
                    content = """{"operation_id":"reviewer.status","data":{"enabled":true}}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                path.startsWith("/v1/app/operations/") -> {
                    asyncExecuted.add(path.removePrefix("/v1/app/operations/"))
                    respond(
                        content = """{"kind":"command","command_id":"cmd_async_1","lines":["Queued asynchronously"]}""",
                        status = HttpStatusCode.Accepted,
                        headers = jsonHeaders,
                    )
                }
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }

        assertTrue(controller.state.value.reviewerAvailable)

        controller.refreshOperationsHub(OperationsHubTab.HANDOFFS)
        runCurrent()
        assertFalse(controller.state.value.operationsHub.loading)
        assertEquals("Queued asynchronously", controller.state.value.toastMessage)

        controller.refreshOperationsHub(OperationsHubTab.SCHEDULES)
        runCurrent()
        assertFalse(controller.state.value.operationsHub.loading)

        controller.loadCronRuns("cron_1")
        runCurrent()
        assertNull(controller.state.value.operationsHub.loadingCronRunsJobId)

        controller.searchMemory("quarterly report")
        runCurrent()
        assertFalse(controller.state.value.operationsHub.memorySearching)

        controller.refreshIntegrationsHub(IntegrationsTab.PLUGINS)
        runCurrent()
        assertFalse(controller.state.value.integrationsHub.loading)

        controller.refreshIntegrationsHub(IntegrationsTab.MCP)
        runCurrent()
        assertFalse(controller.state.value.integrationsHub.loading)

        controller.refreshReviewerSafety(ReviewerSafetyTab.RULES)
        runCurrent()
        assertFalse(controller.state.value.reviewerSafety.loading)

        controller.refreshReviewerSafety(ReviewerSafetyTab.SUGGESTIONS)
        runCurrent()
        assertFalse(controller.state.value.reviewerSafety.loading)

        controller.requestApprovalModeChange("strict")
        runCurrent()
        assertNull(controller.state.value.reviewerSafety.busyAction)

        controller.refreshPairedDevices()
        runCurrent()
        assertFalse(controller.state.value.pairedDevices.loading)

        controller.refreshSmartHome()
        runCurrent()
        assertTrue(controller.state.value.smartHome.status.online)

        controller.actuateSmartHomeReversible(
            entity = SmartHomeEntityItem(
                entityId = "light.desk",
                friendlyName = "Desk Lamp",
                hazardClass = "reversible_low",
            ),
            service = "turn_on",
        )
        runCurrent()
        assertNull(controller.state.value.smartHome.busyEntityId)
        assertEquals("Queued asynchronously", controller.state.value.toastMessage)
        assertTrue(
            asyncExecuted.containsAll(
                listOf(
                    "handoff.list",
                    "cron.list",
                    "cron.runs",
                    "memory.search",
                    "plugin.list",
                    "mcp.list",
                    "reviewer.rule.list",
                    "reviewer.suggestions",
                    "security.approval",
                    "devices.list",
                    "home.actuate",
                ),
            ),
        )
    }

    @Test
    fun setupWizardDailyLimitPreservesDraftOnBackspaceAndValidatesOnSubmit() = runTest(UnconfinedTestDispatcher()) {
        val controller = buildPairedController { path ->
            when (path) {
                "/v1/app/ai/check" -> respond(
                    content = """{"ok":true,"problem":"","provider_message":"","model":"gpt-5-mini","models":[],"reply":"Hello!","first_reply_ms":400,"tools_ok":true,"price_known":true,"context_tokens":200000,"local":false}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }

        controller.continueSetupToBasics()
        assertNotNull(controller.state.value.setupWizard.error)
        assertEquals(SetupWizardStep.START, controller.state.value.setupWizard.step)

        controller.selectSetupProvider(SetupProviderOption.OPENAI)
        controller.updateSetupApiKey("sk-test")
        controller.runSetupAiCheck()
        runCurrent()
        assertEquals(SetupWizardStep.AI_WORKS, controller.state.value.setupWizard.step)

        assertEquals("10", controller.state.value.setupWizard.dailyLimitDraft)
        assertEquals(10, controller.state.value.setupWizard.dailyLimitDollars)
        assertTrue(controller.state.value.setupWizard.isDailyLimitValid)

        controller.updateSetupDailyLimitDraft("")
        assertEquals("", controller.state.value.setupWizard.dailyLimitDraft)
        assertFalse(controller.state.value.setupWizard.isDailyLimitValid)
        assertNotNull(controller.state.value.setupWizard.dailyLimitValidationError)

        controller.updateSetupDailyLimitDraft("0")
        assertEquals("0", controller.state.value.setupWizard.dailyLimitDraft)
        assertFalse(controller.state.value.setupWizard.isDailyLimitValid)
        assertNotNull(controller.state.value.setupWizard.dailyLimitValidationError)

        controller.updateSetupDailyLimitDraft("1500")
        assertEquals("1500", controller.state.value.setupWizard.dailyLimitDraft)
        assertFalse(controller.state.value.setupWizard.isDailyLimitValid)
        assertNotNull(controller.state.value.setupWizard.dailyLimitValidationError)

        controller.updateSetupDailyLimitDraft("$25abc")
        assertEquals("25", controller.state.value.setupWizard.dailyLimitDraft)
        assertEquals(25, controller.state.value.setupWizard.dailyLimitDollars)
        assertTrue(controller.state.value.setupWizard.isDailyLimitValid)
        assertNull(controller.state.value.setupWizard.dailyLimitValidationError)

        controller.continueSetupToBasics()
        assertEquals(SetupWizardStep.BASICS, controller.state.value.setupWizard.step)
        assertNull(controller.state.value.setupWizard.error)
    }

    @Test
    fun resetSecurityModesOpensOperationConfirmWhenUnlockProofRequired() = runTest(UnconfinedTestDispatcher()) {
        val controller = buildPairedController { path ->
            when (path) {
                "/v1/app/operations/security.reset" -> respond(
                    """{"error":{"code":"unlock_proof_required","message":"hardware unlock required"}}""",
                    HttpStatusCode.Forbidden,
                    jsonHeaders,
                )
                "/v1/app/operations/security.reset/preview" -> respond(
                    """
                    {
                      "operation_id":"security.reset",
                      "request_digest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
                      "preview_digest":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
                      "lines":["Reset security mode overrides to config defaults"],
                      "empty":false,
                      "unlock_required":true,
                      "risk":"change",
                      "summary":"Reset security mode overrides to config defaults",
                      "input":{},
                      "unlock_challenge":{
                        "nonce":"nonce-reset-1",
                        "device_id":"dev_test",
                        "operation_id":"security.reset",
                        "request_digest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
                        "preview_digest":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
                        "expires_at":"2026-12-22T00:00:00Z"
                      }
                    }
                    """.trimIndent(),
                    HttpStatusCode.OK,
                    jsonHeaders,
                )
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }

        controller.resetSecurityModes()
        runCurrent()

        val confirm = controller.state.value.confirmingOperation
        assertNotNull(confirm)
        assertEquals("security.reset", confirm?.operationId)
        assertTrue(confirm?.preview?.unlockRequired == true)
        assertNull(controller.state.value.reviewerSafety.busyAction)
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
                capabilities = listOf("chat", "approvals", "nodes"),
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
            configControlCoordinator = ConfigControlCoordinator(api, keys, creds),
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
