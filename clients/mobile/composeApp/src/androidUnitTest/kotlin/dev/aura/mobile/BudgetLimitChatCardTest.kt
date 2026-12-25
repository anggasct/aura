package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.BudgetLimitFailure
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.protocol.TurnEventExtractor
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
import dev.aura.mobile.ui.components.formatUsdAmountFromMicros
import dev.aura.mobile.ui.components.resolveBudgetLimitCardPresentation
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.ChatTimelineItem
import dev.aura.mobile.ui.state.buildChatTimeline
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
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.long
import kotlinx.serialization.json.put
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class BudgetLimitChatCardTest {

    private val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())

    private class FakeCredStore(var state: PairedDeviceState) : SecureCredentialStore {
        override suspend fun load(): PairedDeviceState = state
        override suspend fun save(state: PairedDeviceState) { this.state = state }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {}
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {}
        override suspend fun wipeAll() {}
    }

    private class FakeKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey("ed25519", "AAAA")
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature = UnlockSignature("ed25519", "c2lnX29r")
        override suspend fun deleteUnlockKey() {}
    }

    private class MemoryLocalStore : AuraLocalStore {
        private val outbox = LinkedHashMap<String, OutboxMessage>()
        override suspend fun upsertSessions(sessions: List<SessionSummary>) {}
        override suspend fun listSessions(): List<SessionSummary> = emptyList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) {}
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = emptyList()
        override suspend fun latestEventSequence(sessionId: String): Long = 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) {}
        override suspend fun upsertApproval(approval: ApprovalCardView) {}
        override suspend fun listApprovals(): List<ApprovalCardView> = emptyList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) {}
        override suspend fun upsertClarification(clarification: ClarificationView) {}
        override suspend fun listClarifications(): List<ClarificationView> = emptyList()
        override suspend fun enqueueOutbox(message: OutboxMessage) { outbox[message.idempotencyKey] = message }
        override suspend fun listPendingOutbox(): List<OutboxMessage> =
            outbox.values.filter { it.state == OutboxState.QUEUED || it.state == OutboxState.SENDING }
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> =
            outbox.values.filter { it.sessionId == sessionId && it.state != OutboxState.SENT }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {
            outbox[idempotencyKey] = outbox[idempotencyKey]?.copy(state = state, attempts = attempts, lastError = lastError) ?: return
        }
        override suspend fun deleteOutbox(idempotencyKey: String) { outbox.remove(idempotencyKey) }
        override suspend fun wipeAll() { outbox.clear() }
    }

    @Test
    fun extractsBothBudgetExhaustedAndScopeBudgetExhaustedAndRendersTimelineCards() {
        val userEvent = TurnEvent(
            id = "e1",
            sessionId = "s1",
            sequence = 1L,
            kind = "turn.message",
            author = "user",
            payload = buildJsonObject { put("text", "Summarize today's notes") },
        )
        val reasonsAndCodes = listOf(
            "budget_exhausted" to "daily",
            "budget_exhausted" to "monthly",
            "budget_exhausted" to "principal",
            "budget_exhausted" to "pool",
            "scope_budget_exhausted" to "scope",
        )

        for ((code, reason) in reasonsAndCodes) {
            val failEvent = TurnEvent(
                id = "e2_$reason",
                sessionId = "s1",
                sequence = 2L,
                kind = "turn.failed",
                author = "system",
                payload = buildJsonObject {
                    put("code", code)
                    put("reason", reason)
                    put("limit_micros", 10_000_000L)
                    put("resets_at", "2026-12-26T00:00:00+07:00")
                    put("provider", "OpenAI")
                },
            )
            val extracted = TurnEventExtractor.extractBudgetLimitFailure(failEvent)
            assertNotNull("Expected extraction for $code/$reason", extracted)
            assertEquals(code, extracted!!.code)
            assertEquals(reason, extracted.reason)
            assertEquals(10_000_000L, extracted.limitMicros)
            assertEquals("OpenAI", extracted.provider)

            val timeline = buildChatTimeline(listOf(userEvent, failEvent))
            val card = timeline.filterIsInstance<ChatTimelineItem.BudgetLimitCard>().singleOrNull()
            assertNotNull("Expected BudgetLimitCard in timeline for $code/$reason", card)
            assertEquals("Summarize today's notes", card!!.keptMessage)
        }

        val otherFail = TurnEvent(
            id = "e3",
            sessionId = "s1",
            sequence = 3L,
            kind = "turn.failed",
            author = "system",
            payload = buildJsonObject {
                put("code", "provider_timeout")
                put("detail", "timed out")
            },
        )
        assertNull(TurnEventExtractor.extractBudgetLimitFailure(otherFail))
    }

    @Test
    fun resolvesExactCopyAndDoubledLimitsForAllReasons() {
        assertEquals("$10", formatUsdAmountFromMicros(10_000_000L))
        assertEquals("$20", formatUsdAmountFromMicros(20_000_000L))
        assertEquals("$2.50", formatUsdAmountFromMicros(2_500_000L))

        val daily = resolveBudgetLimitCardPresentation(
            BudgetLimitFailure(
                code = "budget_exhausted",
                reason = "daily",
                limitMicros = 10_000_000L,
                resetsAt = "2026-12-26T00:00:00+07:00",
                provider = "OpenAI",
            ),
        )
        assertEquals("Today's $10 limit is reached", daily.title)
        assertEquals(
            "Nothing more goes to OpenAI until midnight unless you allow it. Your message is kept.",
            daily.body,
        )
        assertEquals("Raise to $20 a day", daily.primaryLabel)
        assertEquals("Not now", daily.secondaryLabel)
        assertTrue(daily.canRaiseDirectly)
        assertEquals(20_000_000L, daily.raisedLimitMicros)
        assertEquals("daily_budget_micros", daily.configFieldKey)

        val monthly = resolveBudgetLimitCardPresentation(
            BudgetLimitFailure(
                code = "budget_exhausted",
                reason = "monthly",
                limitMicros = 200_000_000L,
                resetsAt = "2027-01-01T00:00:00+07:00",
                provider = "Anthropic",
            ),
        )
        assertEquals("This month's $200 limit is reached", monthly.title)
        assertEquals(
            "Nothing more goes to Anthropic until next month unless you allow it. Your message is kept.",
            monthly.body,
        )
        assertEquals("Raise to $400 a month", monthly.primaryLabel)
        assertTrue(monthly.canRaiseDirectly)
        assertEquals(400_000_000L, monthly.raisedLimitMicros)
        assertEquals("monthly_budget_micros", monthly.configFieldKey)

        for (otherReason in listOf("principal", "pool", "scope")) {
            val other = resolveBudgetLimitCardPresentation(
                BudgetLimitFailure(
                    code = if (otherReason == "scope") "scope_budget_exhausted" else "budget_exhausted",
                    reason = otherReason,
                    limitMicros = 5_000_000L,
                    provider = "OpenAI",
                ),
            )
            assertEquals("A spending limit stopped this", other.title)
            assertEquals("Open Budget settings", other.primaryLabel)
            assertFalse(other.canRaiseDirectly)
            assertNull(other.configFieldKey)
        }
    }

    @Test
    fun raiseDailyAndMonthlyBudgetAppliesHotPatchAndResendsKeptMessageOnce() = runTest(UnconfinedTestDispatcher()) {
        val appliedPatches = mutableListOf<String>()
        val sentMessages = mutableListOf<String>()
        val dispatcher = UnconfinedTestDispatcher(testScheduler)

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    val body = (req.body as? TextContent)?.text.orEmpty()
                    when {
                        path == "/v1/app/setup/progress" -> respond(
                            """{"needs_ai":false,"owner_name":"","time_zone":"","approval_mode":"auto_safe","config_file":"","locked":[]}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/config" -> respond(
                            """{"active_revision":3,"global_revision":3,"node_local_revision":0,"config_mode":"ui","safe_mode":false,"pending_restart":false,"pending_restart_fields":[],"etag":"\"rev3\"","config":{},"provenance":{}}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/config/validate" -> respond(
                            """{"valid":true,"tier_required":1,"biometric_required":false,"restart_required":false,"canonical_patch_sha256":"${"1".repeat(64)}","diff":[]}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/config/apply" -> {
                            appliedPatches.add(body)
                            respond(
                                """{"revision":4,"active_revision":4,"global_revision":4,"node_local_revision":0,"tier_applied":1,"restart_required":false,"pending_restart":false,"pending_restart_fields":[],"biometric_verified":false,"reloaded_subsystems":["usage"],"restarting":false}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                        }
                        path.endsWith("/messages") -> {
                            val obj = Json.parseToJsonElement(body).jsonObject
                            sentMessages.add(obj["text"]!!.jsonPrimitive.content)
                            respond(
                                """{"kind":"turn","turn_id":"t_retry","session_id":"main/app/s1","state":"accepted"}""",
                                HttpStatusCode.Accepted,
                                jsonHeaders,
                            )
                        }
                        else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )

        val paired = PairedDeviceState(
            baseUrl = "http://127.0.0.1:8285",
            serverFingerprint = "sha256:${"a".repeat(64)}",
            deviceId = "dev_1",
            credential = "aura_dev_dev_1_secret",
            deviceName = "Owner Phone",
            publicKeyAlg = "ed25519",
            capabilities = listOf("chat", "config_admin"),
        )
        val api = AuraApiClient(engine)
        val rt = AuraRealtimeClient(api.httpClient)
        val local = MemoryLocalStore()
        val credStore = FakeCredStore(paired)
        val keyStore = FakeKeyStore()
        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = rt,
            localStore = local,
            credentialStore = credStore,
            pairingCoordinator = PairingCoordinator(api, keyStore, credStore),
            outboxCoordinator = OutboxCoordinator(api, local, credStore) { 1000L },
            approvalCoordinator = ApprovalCoordinator(api, keyStore, credStore, local),
            revocationCoordinator = RevocationCoordinator(rt, local, credStore, keyStore),
            configControlCoordinator = ConfigControlCoordinator(api, keyStore, credStore),
        )
        controller.start()
        runCurrent()

        val dailyFailure = BudgetLimitFailure(
            code = "budget_exhausted",
            reason = "daily",
            limitMicros = 10_000_000L,
            provider = "OpenAI",
        )
        controller.raiseBudgetLimitAndResend("budget:ev1", dailyFailure, "Keep this message")
        runCurrent()
        controller.raiseBudgetLimitAndResend("budget:ev1", dailyFailure, "Keep this message")
        runCurrent()

        assertEquals(1, appliedPatches.size)
        val dailyPatch = Json.parseToJsonElement(appliedPatches[0]).jsonObject["patch"]!!.jsonObject
        assertEquals(20_000_000L, dailyPatch["usage"]!!.jsonObject["daily_budget_micros"]!!.jsonPrimitive.long)
        assertEquals(listOf("Keep this message"), sentMessages)
        assertTrue("budget:ev1" in controller.state.value.dismissedBudgetCardKeys)

        val monthlyFailure = BudgetLimitFailure(
            code = "budget_exhausted",
            reason = "monthly",
            limitMicros = 50_000_000L,
            provider = "Anthropic",
        )
        controller.raiseBudgetLimitAndResend("budget:ev2", monthlyFailure, "Second message")
        runCurrent()
        assertEquals(2, appliedPatches.size)
        val monthlyPatch = Json.parseToJsonElement(appliedPatches[1]).jsonObject["patch"]!!.jsonObject
        assertEquals(100_000_000L, monthlyPatch["usage"]!!.jsonObject["monthly_budget_micros"]!!.jsonPrimitive.long)
        assertEquals(listOf("Keep this message", "Second message"), sentMessages)

        controller.dismissBudgetLimitCard("budget:ev3")
        assertTrue("budget:ev3" in controller.state.value.dismissedBudgetCardKeys)
    }

    @Test
    fun historicalSupersededBudgetFailuresRenderPassiveNoticeInsteadOfActionableCard() {
        val events = listOf(
            TurnEvent(
                id = "e1",
                sessionId = "s1",
                sequence = 1L,
                kind = "turn.message",
                author = "user",
                payload = buildJsonObject { put("text", "First question") },
            ),
            TurnEvent(
                id = "e2",
                sessionId = "s1",
                sequence = 2L,
                kind = "turn.failed",
                author = "system",
                payload = buildJsonObject {
                    put("code", "budget_exhausted")
                    put("reason", "daily")
                    put("limit_micros", 10_000_000L)
                    put("provider", "OpenAI")
                },
            ),
            TurnEvent(
                id = "e3",
                sessionId = "s1",
                sequence = 3L,
                kind = "turn.message",
                author = "user",
                payload = buildJsonObject { put("text", "First question") },
            ),
            TurnEvent(
                id = "e4",
                sessionId = "s1",
                sequence = 4L,
                kind = "turn.message",
                author = "assistant",
                payload = buildJsonObject { put("text", "Here is the answer.") },
            ),
            TurnEvent(
                id = "e5",
                sessionId = "s1",
                sequence = 5L,
                kind = "turn.completed",
                author = "system",
                payload = buildJsonObject { put("outcome", "completed") },
            ),
        )

        val timeline = buildChatTimeline(events)
        assertTrue(
            "Superseded budget failure must not render an actionable BudgetLimitCard after subsequent turn",
            timeline.filterIsInstance<ChatTimelineItem.BudgetLimitCard>().isEmpty(),
        )
        val passive = timeline.filterIsInstance<ChatTimelineItem.SystemNotice>().singleOrNull()
        assertNotNull("Expected passive SystemNotice for historical budget failure", passive)
        assertEquals("Today's $10 limit is reached", passive!!.text)
        assertTrue(passive.isError)
    }
}
