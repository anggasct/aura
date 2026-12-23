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
import dev.aura.mobile.protocol.PersonaSummary
import dev.aura.mobile.protocol.PersonasResponse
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
import dev.aura.mobile.ui.state.ConfigDocumentParsers
import dev.aura.mobile.ui.state.ConfigPatchBuilders
import dev.aura.mobile.ui.state.filterPersonas
import dev.aura.mobile.ui.state.orderPersonas
import dev.aura.mobile.ui.state.recordRecentPersona
import dev.aura.mobile.ui.state.visibleChatPersonas
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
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
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

@OptIn(ExperimentalCoroutinesApi::class)
class PersonaSortingTest {

    @Test
    fun deserializesPersonasEndpointContract() {
        val raw = """
            {
              "default_agent_id": "main",
              "personas": [
                {
                  "id": "main",
                  "name": "Aura",
                  "description": "General personal companion",
                  "is_default": true,
                  "model_route": "runtime default"
                },
                {
                  "id": "finance",
                  "name": "CFO Advisor",
                  "description": "Cashflow and tax planning",
                  "is_default": false,
                  "model_route": "pro"
                }
              ]
            }
        """.trimIndent()

        val decoded = AuraWireJson.decodeFromString(PersonasResponse.serializer(), raw)
        assertEquals("main", decoded.defaultAgentId)
        assertEquals(2, decoded.personas.size)
        assertEquals("Aura", decoded.personas[0].name)
        assertTrue(decoded.personas[0].isDefault)
        assertEquals("runtime default", decoded.personas[0].modelRoute)
        assertEquals("finance", decoded.personas[1].id)
        assertFalse(decoded.personas[1].isDefault)
    }

    @Test
    fun ordersDefaultFirstThenRecentThenAlphabeticalAndFiltersSearch() {
        val personas = listOf(
            PersonaSummary(id = "zeta", name = "Zeta Writer", description = "Drafts memos"),
            PersonaSummary(id = "alpha", name = "Alpha Analyst", description = "SQL and metrics"),
            PersonaSummary(id = "main", name = "Aura", description = "General companion", isDefault = true),
            PersonaSummary(id = "ops", name = "Ops Runner", description = "Kubernetes & logs"),
            PersonaSummary(id = "beta", name = "Beta Coach", description = "Habit tracking"),
        )

        val recent = recordRecentPersona(recordRecentPersona(emptyList(), "zeta"), "ops")
        val ordered = orderPersonas(personas, recent)
        assertEquals(listOf("main", "ops", "zeta", "alpha", "beta"), ordered.map { it.id })

        val byDesc = filterPersonas(ordered, "kubernetes")
        assertEquals(listOf("ops"), byDesc.map { it.id })

        val byId = filterPersonas(ordered, "beta")
        assertEquals(listOf("beta"), byId.map { it.id })

        val byName = filterPersonas(ordered, "analyst")
        assertEquals(listOf("alpha"), byName.map { it.id })
    }

    @Test
    fun controllerLoadsServerPersonasAndGracefullyFallsBackOn404() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var return404ForPersonas = false

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when (req.url.encodedPath) {
                        "/v1/app/sessions" -> respond(
                            content = """{"sessions":[{"id":"design/app/aaaaaaaaaaaaaaaaaaaaaaaaaa","agent_id":"design","origin":"app"}]}""",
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
                        "/v1/app/personas" -> if (return404ForPersonas) {
                            respond(
                                content = """{"error":{"code":"not_found","message":"endpoint not supported"}}""",
                                status = HttpStatusCode.NotFound,
                                headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                            )
                        } else {
                            respond(
                                content = """{"default_agent_id":"main","personas":[{"id":"main","name":"Aura","description":"Companion","is_default":true},{"id":"design","name":"Design Lead","description":"UI polish","is_default":false}]}""",
                                status = HttpStatusCode.OK,
                                headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                            )
                        }
                        else -> respond("""{"session_id":"s","events":[]}""", HttpStatusCode.OK, headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()))
                    }
                }
            },
        )

        val paired = PairedDeviceState(
            baseUrl = "https://aura.example.com",
            serverFingerprint = "sha256:" + "a".repeat(64),
            deviceId = "dev1",
            credential = "aura_dev_1",
            deviceName = "Pixel",
            publicKeyAlg = "ecdsa_p256",
        )

        // 1. Server supports /v1/app/personas
        val creds1 = TestCredStore().apply { save(paired) }
        val local1 = TestLocalStore()
        val api1 = AuraApiClient(engine)
        val rt1 = AuraRealtimeClient(api1.httpClient)
        val controller1 = AuraAppController(
            scope = backgroundScope,
            api = api1,
            realtime = rt1,
            localStore = local1,
            credentialStore = creds1,
            pairingCoordinator = PairingCoordinator(api1, TestKeyStore(), creds1),
            outboxCoordinator = OutboxCoordinator(api1, local1, creds1) { 1000L },
            approvalCoordinator = ApprovalCoordinator(api1, TestKeyStore(), creds1, local1),
            revocationCoordinator = RevocationCoordinator(rt1, local1, creds1, TestKeyStore()),
        )

        controller1.start()
        runCurrent()
        assertEquals(listOf("main", "design"), controller1.state.value.personas.map { it.id })
        controller1.switchPersona("design")
        assertEquals("Design Lead", controller1.state.value.activePersonaDisplayName)
        assertEquals(listOf("design"), controller1.state.value.recentPersonaIds)

        // 2. Older server returns 404 -> graceful fallback from sessions + main (no hardcoded 4)
        return404ForPersonas = true
        val creds2 = TestCredStore().apply { save(paired) }
        val local2 = TestLocalStore()
        val api2 = AuraApiClient(engine)
        val rt2 = AuraRealtimeClient(api2.httpClient)
        val controller2 = AuraAppController(
            scope = backgroundScope,
            api = api2,
            realtime = rt2,
            localStore = local2,
            credentialStore = creds2,
            pairingCoordinator = PairingCoordinator(api2, TestKeyStore(), creds2),
            outboxCoordinator = OutboxCoordinator(api2, local2, creds2) { 1000L },
            approvalCoordinator = ApprovalCoordinator(api2, TestKeyStore(), creds2, local2),
            revocationCoordinator = RevocationCoordinator(rt2, local2, creds2, TestKeyStore()),
        )

        controller2.start()
        runCurrent()
        val fallbackIds = controller2.state.value.personas.map { it.id }
        assertEquals(listOf("main", "design"), fallbackIds)
        assertFalse("engineer" in fallbackIds)
        assertFalse("reviewer" in fallbackIds)
    }

    @Test
    fun filtersChatPersonasByVisibilityAndMergesBuiltinsForSettings() {
        val raw = """
            {
              "default_agent_id": "main",
              "personas": [
                {
                  "id": "main",
                  "name": "Aura",
                  "is_default": true,
                  "is_builtin": true,
                  "enabled": true,
                  "show_in_chat": true,
                  "budget_tokens": 16000
                },
                {
                  "id": "engineer",
                  "name": "Engineer",
                  "description": "Coding specialist",
                  "is_default": false,
                  "is_builtin": true,
                  "enabled": true,
                  "show_in_chat": false,
                  "budget_tokens": 32000,
                  "tools": ["read_file", "write_file"]
                },
                {
                  "id": "writer",
                  "name": "Writer",
                  "is_default": false,
                  "is_builtin": false,
                  "enabled": true,
                  "show_in_chat": true
                },
                {
                  "id": "paused",
                  "name": "Paused",
                  "is_default": false,
                  "is_builtin": false,
                  "enabled": false,
                  "show_in_chat": true
                }
              ]
            }
        """.trimIndent()

        val decoded = AuraWireJson.decodeFromString(PersonasResponse.serializer(), raw)
        assertEquals(listOf("main", "writer"), visibleChatPersonas(decoded.personas).map { it.id })
        assertEquals(
            listOf("main", "engineer", "writer"),
            visibleChatPersonas(decoded.personas, activePersona = "engineer").map { it.id },
        )
        assertEquals(
            listOf("main", "engineer", "writer"),
            visibleChatPersonas(
                decoded.personas,
                activePersona = "main",
                sessions = listOf(SessionSummary(id = "s1", agentId = "engineer")),
            ).map { it.id },
        )

        val merged = ConfigDocumentParsers.mergePersonas(decoded.personas, null)
        assertEquals(listOf("main", "engineer", "writer", "paused"), merged.map { it.id })
        val eng = merged.first { it.id == "engineer" }
        assertTrue(eng.isBuiltin)
        assertFalse(eng.showInChat)
        assertEquals(listOf("read_file", "write_file"), eng.tools)

        val updatePatch = ConfigPatchBuilders.buildPersonaInlineSoulAndBudgetPatch(
            personaId = "engineer",
            personaName = "Staff Engineer",
            inlineSoul = "Concise engineering voice",
            budgetTokens = 40000,
            description = "Builds and verifies code",
            enabled = true,
            showInChat = true,
        )
        val defs = updatePatch["agents"]?.jsonObject?.get("definitions") as JsonArray
        assertEquals(1, defs.size)
        val updatedObj = defs[0].jsonObject
        assertEquals("engineer", updatedObj["id"]?.jsonPrimitive?.content)
        assertEquals(true, updatedObj["show_in_chat"]?.jsonPrimitive?.booleanOrNull)

        val resetPatch = ConfigPatchBuilders.buildPersonaRemovePatch("engineer", updatePatch)
        val remaining = resetPatch["agents"]?.jsonObject?.get("definitions") as JsonArray
        assertTrue(remaining.isEmpty())
    }

    private class TestKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair() = DevicePublicKey("ecdsa_p256", "BA==")
        override suspend fun signApprovalUnlock(canonicalMessage: ByteArray, promptTitle: String, promptSubtitle: String) =
            UnlockSignature("asn1_der", "MEQCIA==")
        override suspend fun deleteUnlockKey() = Unit
    }

    private class TestCredStore : SecureCredentialStore {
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

    private class TestLocalStore : AuraLocalStore {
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
