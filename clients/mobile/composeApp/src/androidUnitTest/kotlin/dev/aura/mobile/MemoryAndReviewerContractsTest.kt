package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OperationCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.ReviewerSuggestionItem
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.SovereignParsers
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
import dev.aura.mobile.ui.screens.ARCHIVE_FORGET_ENTITY_KIND
import dev.aura.mobile.ui.screens.ARCHIVE_FORGET_MAINTENANCE_OPTIONS
import dev.aura.mobile.ui.state.AuraAppController
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class MemoryAndReviewerContractsTest {

    private class FakeCredStore(var current: PairedDeviceState? = null) : SecureCredentialStore {
        override suspend fun load(): PairedDeviceState? = current
        override suspend fun save(state: PairedDeviceState) { current = state }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
            current = current?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
        }
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) = Unit
        override suspend fun wipeAll() { current = null }
    }

    private class FakeHardwareKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair() = DevicePublicKey("ecdsa_p256", "dGVzdA==")
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ) = UnlockSignature(sigFormat = "asn1_der", signatureB64 = "c2lnbmF0dXJl")
        override suspend fun deleteUnlockKey() = Unit
    }

    private class FakeLocalStore : AuraLocalStore {
        override suspend fun upsertSessions(sessions: List<SessionSummary>) = Unit
        override suspend fun listSessions(): List<SessionSummary> = emptyList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) = Unit
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = emptyList()
        override suspend fun latestEventSequence(sessionId: String): Long = 0L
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
        override suspend fun wipeAll() = Unit
    }

    private fun testPairedState() = PairedDeviceState(
        baseUrl = "https://aura.example.com",
        serverFingerprint = "sha256:${"a".repeat(64)}",
        deviceId = "dev_mem_rev_001",
        credential = "aura_dev_secret",
        deviceName = "Pixel Test",
        publicKeyAlg = "ecdsa_p256",
    )

    @Test
    fun archiveForgetTargetKindsMatchBackendAllowlist() {
        val backendAllowlist = setOf("session", "memory_document", "profile_fact", "artifact", "entity", "playbook")
        assertTrue(ARCHIVE_FORGET_ENTITY_KIND in backendAllowlist)
        assertEquals("entity", ARCHIVE_FORGET_ENTITY_KIND)
        val maintenanceKinds = ARCHIVE_FORGET_MAINTENANCE_OPTIONS.map { it.value }
        assertTrue(maintenanceKinds.all { it in backendAllowlist })
        assertTrue("playbook" in maintenanceKinds)
        assertFalse("memory_playbook" in maintenanceKinds)
        assertFalse("profile_entity" in maintenanceKinds)
    }

    @Test
    fun parseGraphSearchJoinsTopLevelRelationsAndResolvesEntityNamesAndLiterals() {
        val backendPayload = Json.parseToJsonElement(
            """{
                "entities": [
                    {"id":"ent-alice","agent":"main","kind":"person","canonical_name":"Alice","summary":"Lead engineer","tainted":false},
                    {"id":"ent-aura","agent":"main","kind":"project","canonical_name":"Aura","tainted":false}
                ],
                "relations": [
                    {"id":"rel-1","agent":"main","subject_entity_id":"ent-alice","predicate":"builds","object_entity_id":"ent-aura","confidence":0.95,"tainted":false,"valid_from":"2026-06-15T14:00:00Z"},
                    {"id":"rel-2","agent":"main","subject_entity_id":"ent-alice","predicate":"prefers_editor","object_literal":"neovim","confidence":0.88,"tainted":true,"valid_from":"2026-06-15T14:00:00Z","superseded_by":"rel-3"}
                ]
            }""",
        )

        val entities = SovereignParsers.parseGraphSearch(backendPayload)
        assertEquals(2, entities.size)

        val alice = entities.first { it.id == "ent-alice" }
        assertEquals("Alice", alice.name)
        assertEquals(2, alice.relations.size)
        val buildsRel = alice.relations.first { it.id == "rel-1" }
        assertEquals("Alice", buildsRel.subject)
        assertEquals("builds", buildsRel.predicate)
        assertEquals("Aura", buildsRel.objectName)
        assertFalse(buildsRel.tainted)

        val literalRel = alice.relations.first { it.id == "rel-2" }
        assertEquals("Alice", literalRel.subject)
        assertEquals("prefers_editor", literalRel.predicate)
        assertEquals("neovim", literalRel.objectName)
        assertEquals("rel-3", literalRel.supersededBy)
        assertTrue(literalRel.tainted)

        val aura = entities.first { it.id == "ent-aura" }
        assertEquals(1, aura.relations.size)
        assertEquals("rel-1", aura.relations[0].id)
    }

    @Test
    fun parseConsolidateResultHandlesStructuredCountsAndBudgetPausedFlag() {
        val pausedPayload = Json.parseToJsonElement(
            """{
                "text": "consolidation complete: docs=12 entities=0 relations=0 contradictions=0 playbooks=0 budget_paused=true superseded=false",
                "status": "budget_paused",
                "documents_scanned": 12,
                "entities_upserted": 0,
                "relations_upserted": 0,
                "budget_paused": true
            }""",
        )
        val paused = SovereignParsers.parseConsolidateResult(pausedPayload)
        assertEquals("budget_paused", paused.status)
        assertEquals(12, paused.documentsScanned)
        assertTrue(paused.message.contains("budget_paused=true"))

        val flagOnlyPaused = SovereignParsers.parseConsolidateResult(
            Json.parseToJsonElement("""{"budget_paused":true,"docs_scanned":7,"entities_upserted":2,"relations_upserted":3}"""),
        )
        assertEquals("budget_paused", flagOnlyPaused.status)
        assertEquals(7, flagOnlyPaused.documentsScanned)
        assertEquals(2, flagOnlyPaused.entitiesUpserted)
        assertEquals(3, flagOnlyPaused.relationsUpserted)
    }

    @Test
    fun parsePlaybooksHandlesBackendStepItemsObjectStepsAndLegacyStringArrays() {
        val backendRows = Json.parseToJsonElement(
            """{
                "rows": [
                    {
                        "id": "pb-1",
                        "agent": "main",
                        "slug": "release-check",
                        "title": "Release Check",
                        "status": "quarantined",
                        "tainted": false,
                        "steps": 2,
                        "step_count": 2,
                        "step_items": ["shell: run tests -> all green", "git: verify clean status"],
                        "steps_detail": [
                            {"tool": "shell", "summary": "run tests", "expected_outcome": "all green"},
                            {"tool": "git", "summary": "verify clean status"}
                        ],
                        "trigger_pattern": "before release",
                        "source_session_count": 3,
                        "benchmark_run_id": "bm-42",
                        "updated_at": "2026-06-15T14:00:00Z"
                    },
                    {
                        "id": "pb-2",
                        "title": "Object Steps Only",
                        "status": "active",
                        "tainted": false,
                        "steps": 1,
                        "steps_detail": [
                            {"tool": "calendar_list", "summary": "inspect upcoming meetings"}
                        ]
                    }
                ]
            }""",
        )

        val playbooks = SovereignParsers.parsePlaybooks(backendRows)
        assertEquals(2, playbooks.size)

        val first = playbooks[0]
        assertEquals("pb-1", first.id)
        assertEquals("Release Check", first.title)
        assertEquals("before release", first.triggerPattern)
        assertEquals(3, first.sourceSessionCount)
        assertEquals("bm-42", first.benchmarkRunId)
        assertEquals(
            listOf("shell: run tests -> all green", "git: verify clean status"),
            first.steps,
        )

        val second = playbooks[1]
        assertEquals(listOf("calendar_list: inspect upcoming meetings"), second.steps)
    }

    @Test
    fun approveAndRetirePlaybookUseIdKeyAndAcceptSuggestionUsesDraftScopeAndLimits() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val capturedBodies = mutableMapOf<String, String>()
        val reqDigest = "a".repeat(64)
        val prevDigest = "b".repeat(64)

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    val bodyText = (req.body as? TextContent)?.text.orEmpty()
                    capturedBodies[path] = bodyText
                    when (path) {
                        "/v1/app/operations/memory.playbooks-approve/preview" -> respond(
                            content = """{"operation_id":"memory.playbooks-approve","request_digest":"$reqDigest","preview_digest":"$prevDigest","lines":["Approve playbook"],"unlock_required":true,"risk":"trust_grant","summary":"Approve","input":{"id":"pb-7"}}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        "/v1/app/operations/memory.playbooks-retire" -> respond(
                            content = """{"kind":"operation","operation_id":"memory.playbooks-retire","data":{"text":"retired"},"lines":["retired"],"untrusted_output":false,"request_digest":"$reqDigest","performed":true}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        "/v1/app/operations/memory.playbooks-list" -> respond(
                            content = """{"kind":"operation","operation_id":"memory.playbooks-list","data":{"rows":[]},"lines":[],"untrusted_output":false,"request_digest":"$reqDigest","performed":true}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        "/v1/app/operations/reviewer.suggestions" -> respond(
                            content = """{"kind":"operation","operation_id":"reviewer.suggestions","data":{"rows":[{"id":"rvs_1","status":"pending","draft_name":"Allow calendar_create","draft_description":"Auto-approve routine calendar_create calls matching 3 recent owner approvals","draft_scope":{"targets":["calendar_create"],"argument_constraints":[{"field":"calendar","op":"max_length","number":4096},{"field":"title","op":"max_length","number":4096}]},"draft_limits":{"max_approvals_per_day":20,"max_approvals_per_session":5,"allowed_origins":["telegram","discord","app","terminal"]},"evidence_count":3,"created_at":"2026-06-15T12:00:00Z"}]},"lines":[],"untrusted_output":false,"request_digest":"$reqDigest","performed":true}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        "/v1/app/operations/reviewer.rule.add/preview" -> respond(
                            content = """{"operation_id":"reviewer.rule.add","request_digest":"$reqDigest","preview_digest":"$prevDigest","lines":["Create reviewer allow rule"],"unlock_required":true,"risk":"trust_grant","summary":"Add rule","input":{}}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        else -> respond(
                            content = """{"sessions":[],"events":[],"approvals":[],"clarifications":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                    }
                }
            },
        )

        val api = AuraApiClient(engine)
        val creds = FakeCredStore(testPairedState())
        val store = FakeLocalStore()
        val hw = FakeHardwareKeyStore()
        val realtime = AuraRealtimeClient(api.httpClient, onCursorAdvance = { _, _ -> }, ioDispatcher = dispatcher)
        val outbox = OutboxCoordinator(api, store, creds) { 1_000L }
        val ops = OperationCoordinator(api, hw, creds, store) { 1_000L }
        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = realtime,
            localStore = store,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, hw, creds),
            outboxCoordinator = outbox,
            approvalCoordinator = ApprovalCoordinator(api, hw, creds, store),
            revocationCoordinator = RevocationCoordinator(realtime, store, creds, hw),
            operationCoordinator = ops,
            nowMs = { 1_000L },
        )

        controller.approvePlaybook("pb-7")
        runCurrent()
        val approveBody = capturedBodies["/v1/app/operations/memory.playbooks-approve/preview"]
        assertNotNull(approveBody)
        val approveInput = (AuraWireJson.parseToJsonElement(approveBody!!) as JsonObject)["input"] as JsonObject
        assertEquals("pb-7", (approveInput["id"] as? JsonPrimitive)?.content)
        assertNull(approveInput["playbook_id"])

        controller.retirePlaybook("pb-7")
        runCurrent()
        val retireBody = capturedBodies["/v1/app/operations/memory.playbooks-retire"]
        assertNotNull(retireBody)
        val retireInput = (AuraWireJson.parseToJsonElement(retireBody!!) as JsonObject)["input"] as JsonObject
        assertEquals("pb-7", (retireInput["id"] as? JsonPrimitive)?.content)
        assertNull(retireInput["playbook_id"])

        controller.acceptReviewerSuggestion(
            ReviewerSuggestionItem(
                id = "rvs_1",
                status = "pending",
                draftName = "Allow calendar_create",
                evidenceCount = 3,
                createdAt = "2026-06-15T12:00:00Z",
            ),
        )
        runCurrent()
        val ruleAddBody = capturedBodies["/v1/app/operations/reviewer.rule.add/preview"]
        assertNotNull(ruleAddBody)
        val ruleInput = (AuraWireJson.parseToJsonElement(ruleAddBody!!) as JsonObject)["input"] as JsonObject
        assertEquals("Allow calendar_create", (ruleInput["name"] as? JsonPrimitive)?.content)
        assertEquals("allow", (ruleInput["effect"] as? JsonPrimitive)?.content)
        val scope = ruleInput["scope"] as JsonObject
        val targets = (scope["targets"] as JsonArray).map { (it as JsonPrimitive).content }
        assertEquals(listOf("calendar_create"), targets)
        val constraints = scope["argument_constraints"] as JsonArray
        assertEquals(2, constraints.size)
        val limits = ruleInput["limits"] as JsonObject
        assertEquals("20", (limits["max_approvals_per_day"] as JsonPrimitive).content)
        assertEquals("5", (limits["max_approvals_per_session"] as JsonPrimitive).content)

        val fallbackInput = controller.buildReviewerSuggestionRuleInput(
            ReviewerSuggestionItem(id = "rvs_fallback", draftName = "Allow memory.search"),
            rawRow = null,
        )
        val fallbackTargets = ((fallbackInput["scope"] as JsonObject)["targets"] as JsonArray)
            .map { (it as JsonPrimitive).content }
        assertEquals(listOf("memory.search"), fallbackTargets)
    }
}
