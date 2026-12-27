package dev.aura.mobile

import dev.aura.mobile.crypto.ActionReceiptPayload
import dev.aura.mobile.crypto.AuraCrypto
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
import dev.aura.mobile.protocol.CommandResponsePayload
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.SessionTeamCounts
import dev.aura.mobile.protocol.TeamCachedSnapshot
import dev.aura.mobile.protocol.TeamCheck
import dev.aura.mobile.protocol.TeamGroup
import dev.aura.mobile.protocol.TeamGroupCounts
import dev.aura.mobile.protocol.TeamPersonaRef
import dev.aura.mobile.protocol.TeamTask
import dev.aura.mobile.protocol.TeamTaskApproval
import dev.aura.mobile.protocol.TeamTaskChanges
import dev.aura.mobile.protocol.TeamTaskError
import dev.aura.mobile.protocol.TeamTaskQuestion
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
import dev.aura.mobile.ui.components.WorkCardCheckStatus
import dev.aura.mobile.ui.components.WorkCardState
import dev.aura.mobile.ui.components.WorkTaskState
import dev.aura.mobile.ui.screens.buildTeamDiagnosticsJson
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.BANNED_TEAM_EVERYDAY_REGEX
import dev.aura.mobile.ui.state.ChatTimelineItem
import dev.aura.mobile.ui.state.CommandTimelineEntry
import dev.aura.mobile.ui.state.InboxCopy
import dev.aura.mobile.ui.state.TEAM_RECENT_SERVER_LIMIT
import dev.aura.mobile.ui.state.buildChatTimeline
import dev.aura.mobile.ui.state.calendarDateKeyInTimeZone
import dev.aura.mobile.ui.state.compareTeamRfc3339
import dev.aura.mobile.ui.state.computeSessionTeamCounts
import dev.aura.mobile.ui.state.describeTeamGroup
import dev.aura.mobile.ui.state.evaluateTeamApprovalPolicy
import dev.aura.mobile.ui.state.extractCommandDelegatedGroupId
import dev.aura.mobile.ui.state.extractTeamGroupIdFromRef
import dev.aura.mobile.ui.state.findGroupAttention
import dev.aura.mobile.ui.state.formatTeamCheckStatus
import dev.aura.mobile.ui.state.formatTeamClockTime
import dev.aura.mobile.ui.state.formatTeamFocusTool
import dev.aura.mobile.ui.state.isTeamGroupFinishedToday
import dev.aura.mobile.ui.state.mapTeamTaskState
import dev.aura.mobile.ui.state.mergeTeamGroup
import dev.aura.mobile.ui.state.msUntilNextOwnerMidnight
import dev.aura.mobile.ui.state.parseTeamGroupDeepLink
import dev.aura.mobile.ui.state.parseTeamRfc3339
import dev.aura.mobile.ui.state.partitionTeamGroups
import dev.aura.mobile.ui.state.reconcileTeamGroups
import dev.aura.mobile.ui.state.resolveInboxDeepLinkTargets
import dev.aura.mobile.ui.state.resolveTeamSessionTitle
import dev.aura.mobile.ui.state.sanitizeTeamMultiline
import dev.aura.mobile.ui.state.sanitizeTeamText
import dev.aura.mobile.ui.state.visibleTaskPersonaName
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import java.io.File
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

@OptIn(ExperimentalCoroutinesApi::class)
class TeamWorkMobileTest {

    private val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())

    private class InMemoryCredStore(initial: PairedDeviceState) : SecureCredentialStore {
        private var current: PairedDeviceState? = initial
        override suspend fun load(): PairedDeviceState? = current
        override suspend fun save(state: PairedDeviceState) {
            current = state
        }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
            current = current?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
        }
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
        ) {
            current = current?.copy(
                appLockEnabled = appLockEnabled ?: current!!.appLockEnabled,
                palette = palette ?: current!!.palette,
                themeMode = themeMode ?: current!!.themeMode,
            )
        }
        override suspend fun wipeAll() {
            current = null
        }
    }

    private class FakeHardwareKeys : HardwareKeyStore {
        val capturedPrompts = mutableListOf<Pair<String, String>>()
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey("ecdsa_p256", "BA==")
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature {
            capturedPrompts += promptTitle to promptSubtitle
            return UnlockSignature("asn1_der", "c2ln==")
        }
        override suspend fun deleteUnlockKey() = Unit
    }

    private class FakeLocalStore : AuraLocalStore {
        val sessions = mutableListOf<SessionSummary>()
        val eventsBySession = mutableMapOf<String, MutableList<TurnEvent>>()
        val approvals = mutableListOf<ApprovalCardView>()
        val clarifications = mutableListOf<ClarificationView>()
        val outbox = mutableListOf<OutboxMessage>()
        var teamSnapshot: TeamCachedSnapshot? = null

        override suspend fun upsertSessions(sessions: List<SessionSummary>) {
            for (s in sessions) {
                this.sessions.removeAll { it.id == s.id }
                this.sessions.add(s)
            }
        }
        override suspend fun listSessions(): List<SessionSummary> = sessions.toList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) {
            val list = eventsBySession.getOrPut(sessionId) { mutableListOf() }
            for (ev in events) {
                list.removeAll { it.sequence == ev.sequence }
                list.add(ev)
            }
            list.sortBy { it.sequence }
        }
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = eventsBySession[sessionId]?.toList().orEmpty()
        override suspend fun latestEventSequence(sessionId: String): Long = eventsBySession[sessionId]?.maxOfOrNull { it.sequence } ?: 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) {
            this.approvals.clear()
            this.approvals.addAll(approvals)
        }
        override suspend fun upsertApproval(approval: ApprovalCardView) {
            approvals.removeAll { it.tokenId == approval.tokenId }
            approvals.add(approval)
        }
        override suspend fun listApprovals(): List<ApprovalCardView> = approvals.toList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) {
            this.clarifications.clear()
            this.clarifications.addAll(clarifications)
        }
        override suspend fun upsertClarification(clarification: ClarificationView) {
            clarifications.removeAll { it.tokenId == clarification.tokenId }
            clarifications.add(clarification)
        }
        override suspend fun listClarifications(): List<ClarificationView> = clarifications.toList()
        override suspend fun enqueueOutbox(message: OutboxMessage) {
            outbox.removeAll { it.idempotencyKey == message.idempotencyKey }
            outbox.add(message)
        }
        override suspend fun listPendingOutbox(): List<OutboxMessage> = outbox.filter { it.state != OutboxState.SENT }
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> = outbox.filter { it.sessionId == sessionId }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) = Unit
        override suspend fun deleteOutbox(idempotencyKey: String) {
            outbox.removeAll { it.idempotencyKey == idempotencyKey }
        }
        override suspend fun saveTeamSnapshot(snapshot: TeamCachedSnapshot) {
            teamSnapshot = snapshot
        }
        override suspend fun loadTeamSnapshot(): TeamCachedSnapshot? = teamSnapshot
        override suspend fun wipeAll() {
            sessions.clear()
            eventsBySession.clear()
            approvals.clear()
            clarifications.clear()
            outbox.clear()
            teamSnapshot = null
        }
    }

    private fun testPairedState(capabilities: List<String> = listOf("chat", "approvals")): PairedDeviceState =
        PairedDeviceState(
            baseUrl = "https://aura.test",
            serverFingerprint = "sha256:${"a".repeat(64)}",
            deviceId = "dev_1",
            deviceName = "Pixel 9",
            credential = "aura_dev_token",
            publicKeyAlg = "ecdsa_p256",
            capabilities = capabilities,
        )

    private fun TestScope.buildController(
        engine: MockEngine,
        localStore: FakeLocalStore = FakeLocalStore(),
        paired: PairedDeviceState = testPairedState(),
        hw: FakeHardwareKeys = FakeHardwareKeys(),
    ): AuraAppController {
        val api = AuraApiClient(engine = engine)
        val realtime = AuraRealtimeClient(api.httpClient)
        val creds = InMemoryCredStore(paired)
        val ops = OperationCoordinator(api, hw, creds, localStore) { 1_798_365_600_000L }
        return AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = realtime,
            localStore = localStore,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, hw, creds),
            outboxCoordinator = OutboxCoordinator(api, localStore, creds) { 1_798_365_600_000L },
            approvalCoordinator = ApprovalCoordinator(api, hw, creds, localStore),
            revocationCoordinator = RevocationCoordinator(realtime, localStore, creds, hw),
            operationCoordinator = ops,
            nowMs = { 1_798_365_600_000L },
        )
    }

    private fun sampleTask(
        position: Int = 1,
        title: String = "Draft email",
        state: String = "running",
        childId: String = "ch_$position",
        persona: TeamPersonaRef = TeamPersonaRef(id = "main", name = "Aura", isBuiltin = true),
        focusTool: String = "web_search",
        isPrivate: Boolean = false,
        error: TeamTaskError? = null,
        changes: TeamTaskChanges = TeamTaskChanges(),
        question: TeamTaskQuestion? = null,
        approval: TeamTaskApproval? = null,
    ): TeamTask = TeamTask(
        position = position,
        title = title,
        state = state,
        childId = childId,
        persona = persona,
        focusTool = focusTool,
        isPrivate = isPrivate,
        error = error,
        changes = changes,
        question = question,
        approval = approval,
        startedAt = "2026-12-27T09:50:00Z",
    )

    private fun sampleGroup(
        id: String,
        state: String = "working",
        sessionId: String = "main/app/s1",
        sessionTitle: String = "Project alpha",
        title: String = "Big job",
        queued: Boolean = false,
        needsYou: Boolean = false,
        tasks: List<TeamTask> = listOf(sampleTask()),
        counts: TeamGroupCounts = TeamGroupCounts(total = tasks.size, done = tasks.count { it.state == "done" }),
        check: TeamCheck = TeamCheck(),
        spentMicros: Long = 0L,
        maxCostMicros: Long = 2_000_000L,
        costKnown: Boolean = true,
        updatedAt: String = "2026-12-27T10:00:00Z",
        completedAt: String? = null,
    ): TeamGroup = TeamGroup(
        id = id,
        sessionId = sessionId,
        sessionTitle = sessionTitle,
        title = title,
        state = state,
        queued = queued,
        needsYou = needsYou,
        counts = counts,
        tasks = tasks,
        check = check,
        spentMicros = spentMicros,
        maxCostMicros = maxCostMicros,
        costKnown = costKnown,
        createdAt = "2026-12-27T09:50:00Z",
        updatedAt = updatedAt,
        completedAt = completedAt,
    )

    @Test
    fun stateMatrixCoversEveryTeamGroupAndTaskPresentation() {
        val working = describeTeamGroup(
            sampleGroup(
                id = "g1",
                state = "working",
                tasks = listOf(sampleTask(1, "Draft email"), sampleTask(2, "Check contract")),
            ),
        )
        assertEquals(WorkCardState.Working, working.cardState)
        assertEquals("Working on 2 things", working.stateLabel)

        val queued = describeTeamGroup(sampleGroup(id = "g2", state = "working", queued = true))
        assertEquals(WorkCardState.Queued, queued.cardState)
        assertEquals("Starts in a moment", queued.stateLabel)
        assertEquals("Other work is still running. This starts by itself.", queued.summary)

        val checking = describeTeamGroup(sampleGroup(id = "g3", state = "checking"))
        assertEquals(WorkCardState.Checking, checking.cardState)
        assertEquals("Checking the result", checking.stateLabel)

        val partial = describeTeamGroup(
            sampleGroup(
                id = "g4",
                state = "partial",
                tasks = listOf(
                    sampleTask(1, "Part A", state = "done"),
                    sampleTask(2, "Part B", state = "done"),
                    sampleTask(3, "Part C", state = "failed", error = TeamTaskError(code = "file_not_found", message = "")),
                ),
            ),
        )
        assertEquals(WorkCardState.Partial, partial.cardState)
        assertEquals("2 of 3 parts are ready", partial.stateLabel)
        assertTrue(partial.summary.contains("Part C: Could not open a required file."))

        val failedUnknown = describeTeamGroup(
            sampleGroup(
                id = "g5",
                state = "failed",
                tasks = listOf(
                    sampleTask(1, "Step 1", state = "failed", error = TeamTaskError(code = "mystery_code_99", message = "stack trace")),
                ),
            ),
        )
        assertEquals(WorkCardState.Failed, failedUnknown.cardState)
        assertEquals("This didn't work out", failedUnknown.stateLabel)
        assertEquals("Something went wrong", failedUnknown.summary)
        assertTrue(failedUnknown.hasUnknownError)

        val pausedLimit = describeTeamGroup(
            sampleGroup(
                id = "g6",
                state = "paused_limit",
                needsYou = true,
                maxCostMicros = 2_000_000L,
                tasks = listOf(
                    sampleTask(1, "A", state = "done"),
                    sampleTask(2, "B", state = "paused"),
                ),
            ),
        )
        assertEquals(WorkCardState.PausedLimit, pausedLimit.cardState)
        assertEquals("Paused at $2.00", pausedLimit.stateLabel)
        assertEquals("1 of 2 parts are done. 1 left.", pausedLimit.summary)

        val cancelled = describeTeamGroup(
            sampleGroup(
                id = "g7",
                state = "cancelled",
                tasks = listOf(
                    sampleTask(1, "Email draft", state = "done"),
                    sampleTask(2, "Contract check", state = "cancelled"),
                ),
            ),
        )
        assertEquals(WorkCardState.Cancelled, cancelled.cardState)
        assertEquals("Stopped", cancelled.stateLabel)
        assertEquals("Kept: Email draft.", cancelled.summary)

        val changesReady = describeTeamGroup(
            sampleGroup(
                id = "g8",
                state = "done",
                tasks = listOf(
                    sampleTask(1, "Update tests", state = "done", changes = TeamTaskChanges(state = "ready", branch = "aura/wt/ch_1", files = 3)),
                ),
            ),
        )
        assertEquals(WorkCardState.ChangesReady, changesReady.cardState)
        assertEquals("Changes ready", changesReady.stateLabel)
        assertTrue(changesReady.summary.contains("3 files changed, in a separate copy."))

        // Persona visibility: custom shown, built-in hidden, banned names hidden
        assertNull(visibleTaskPersonaName(sampleTask(persona = TeamPersonaRef("main", "Aura", isBuiltin = true))))
        assertEquals("Writer", visibleTaskPersonaName(sampleTask(persona = TeamPersonaRef("writer", "Writer", isBuiltin = false))))
        assertNull(visibleTaskPersonaName(sampleTask(persona = TeamPersonaRef("bad", "Sub-agent helper", isBuiltin = false))))

        // Tool labels and unknown tool fallback
        assertEquals("Web search", formatTeamFocusTool("web_search"))
        assertEquals("Working", formatTeamFocusTool("unknown_custom_tool"))
        assertEquals("Working", formatTeamFocusTool(""))

        // Check statuses
        assertEquals(WorkCardCheckStatus.Approved, formatTeamCheckStatus(TeamCheck(state = "approved"), settled = true))
        assertEquals(WorkCardCheckStatus.ChangesRequested, formatTeamCheckStatus(TeamCheck(state = "changes_requested"), settled = true))
        assertEquals(WorkCardCheckStatus.Unavailable, formatTeamCheckStatus(TeamCheck(state = "unavailable"), settled = true))
        assertEquals(WorkCardCheckStatus.Unavailable, formatTeamCheckStatus(TeamCheck(state = "skipped"), settled = true))
        assertNull(formatTeamCheckStatus(TeamCheck(state = "skipped"), settled = false))

        // Task state mapping & attention summary
        val qTask = sampleTask(1, "Draft email", question = TeamTaskQuestion("tok_q1", "Formal or casual?", ""))
        assertEquals(WorkTaskState.NeedsYou, mapTeamTaskState(qTask))
        val att = findGroupAttention(sampleGroup(id = "g9", needsYou = true, tasks = listOf(qTask)))
        assertEquals("question", att?.kind)
        assertEquals("Formal or casual?", att?.prompt)
    }

    @Test
    fun finishedTodayRespectsOwnerTimezoneFiveRowFoldAndNeverFoldsActiveRows() {
        // Owner is in Asia/Jakarta (UTC+7).
        // Current wall clock: 2026-12-27 01:30:00+07:00 = 2026-12-26T18:30:00Z.
        val nowMs = parseTeamRfc3339("2026-12-26T18:30:00Z")!!.epochMs
        assertEquals("2026-12-27", calendarDateKeyInTimeZone(nowMs, "Asia/Jakarta"))
        assertEquals("01:30", formatTeamClockTime("2026-12-26T18:30:00Z", "Asia/Jakarta"))

        // Finished 2 hours ago (23:30 Jakarta on 2026-12-26 = yesterday in owner.timezone, < 24h ago!)
        val finishedYesterday = sampleGroup(
            id = "yesterday_1",
            state = "done",
            updatedAt = "2026-12-26T16:30:00Z",
            completedAt = "2026-12-26T16:30:00Z",
        )
        assertFalse(isTeamGroupFinishedToday(finishedYesterday, "Asia/Jakarta", nowMs))

        // Finished 20 minutes ago (01:10 Jakarta on 2026-12-27 = today in owner.timezone even though UTC is still Dec 26!)
        val finishedTodayFive = (1..5).map { idx ->
            val minute = (10 + idx).toString().padStart(2, '0')
            sampleGroup(
                id = "today_$idx",
                state = "done",
                updatedAt = "2026-12-26T18:$minute:00Z",
                completedAt = "2026-12-26T18:$minute:00Z",
            )
        }
        val fivePart = partitionTeamGroups(
            groups = finishedTodayFive + finishedYesterday,
            ownerTimezone = "Asia/Jakarta",
            nowMs = nowMs,
            showAllFinished = false,
        )
        assertEquals(5, fivePart.finishedTodayGroups.size)
        assertEquals(5, fivePart.visibleFinishedGroups.size)
        assertFalse(fivePart.hasMoreFinished)
        assertNull(fivePart.finishedToggleLabel)
        assertTrue(fivePart.finishedTodayGroups.none { it.id == "yesterday_1" })

        // 12 finished today + 8 needs_you + 8 working:
        val finishedTodayTwelve = (1..12).map { idx ->
            val minute = idx.toString().padStart(2, '0')
            sampleGroup(
                id = "done_$idx",
                state = "done",
                updatedAt = "2026-12-26T18:$minute:00Z",
                completedAt = "2026-12-26T18:$minute:00Z",
            )
        }
        val needsEight = (1..8).map { idx ->
            sampleGroup(id = "needs_$idx", state = "working", needsYou = true, updatedAt = "2026-12-26T18:20:00Z")
        }
        val workingEight = (1..8).map { idx ->
            sampleGroup(id = "work_$idx", state = "working", needsYou = false, updatedAt = "2026-12-26T18:20:00Z")
        }

        val collapsed = partitionTeamGroups(
            groups = needsEight + workingEight + finishedTodayTwelve + finishedYesterday,
            ownerTimezone = "Asia/Jakarta",
            nowMs = nowMs,
            showAllFinished = false,
        )
        // All 8 needs_you and all 8 working are visible (never folded)
        assertEquals(8, collapsed.needsYouGroups.size)
        assertEquals(8, collapsed.workingGroups.size)
        // Finished today: 12 total, 5 newest shown, toggle reads "Show all 12"
        assertEquals(12, collapsed.finishedTodayGroups.size)
        assertEquals(5, collapsed.visibleFinishedGroups.size)
        assertEquals(listOf("done_12", "done_11", "done_10", "done_9", "done_8"), collapsed.visibleFinishedGroups.map { it.id })
        assertTrue(collapsed.hasMoreFinished)
        assertEquals("Show all 12", collapsed.finishedToggleLabel)

        // Expanded shows all 12 and button reads "Show fewer"
        val expanded = partitionTeamGroups(
            groups = needsEight + workingEight + finishedTodayTwelve + finishedYesterday,
            ownerTimezone = "Asia/Jakarta",
            nowMs = nowMs,
            showAllFinished = true,
        )
        assertEquals(12, expanded.visibleFinishedGroups.size)
        assertEquals("Show fewer", expanded.finishedToggleLabel)

        // Server-capped at 100 omits the count and shows "Show all"
        val capped = partitionTeamGroups(
            groups = finishedTodayTwelve,
            ownerTimezone = "Asia/Jakarta",
            nowMs = nowMs,
            showAllFinished = false,
            recentCapped = true,
        )
        assertEquals("Show all", capped.finishedToggleLabel)

        // Midnight rollover delay in owner timezone:
        // At 2026-12-27 23:59:30+07:00 = 2026-12-27T16:59:30Z -> ~31s until midnight + 1s buffer
        val beforeMidnightMs = parseTeamRfc3339("2026-12-27T16:59:30Z")!!.epochMs
        val delayMs = msUntilNextOwnerMidnight(beforeMidnightMs, "Asia/Jakarta")
        assertTrue(delayMs in 30_000L..33_000L, "Expected ~31s delay until Jakarta midnight, got $delayMs")
    }

    @Test
    fun mergeReconcileAndChatAnchoringEnforceMonotonicTimestampsAndFunctionResponseOnly() {
        val older = sampleGroup(id = "sg_1", state = "working", updatedAt = "2026-12-27T10:00:00.100000100Z")
        val newer = sampleGroup(id = "sg_1", state = "done", updatedAt = "2026-12-27T10:00:00.100000900Z")
        assertTrue(compareTeamRfc3339(older.updatedAt, newer.updatedAt) < 0)

        val merged = mergeTeamGroup(listOf(newer), older)
        assertEquals("done", merged.first().state, "Older updated_at must never overwrite newer updated_at")

        val retainedOld = sampleGroup(id = "sg_old", state = "done", sessionId = "s1", updatedAt = "2026-12-20T10:00:00Z")
        val reconciled = reconcileTeamGroups(
            prev = listOf(newer, retainedOld),
            authoritative = listOf(older),
            retainedIds = setOf("sg_old"),
        )
        assertEquals("done", reconciled.first { it.id == "sg_1" }.state)
        assertTrue(reconciled.any { it.id == "sg_old" })

        // Session team counts reflect live groups and fall back to server counts
        val countsLive = computeSessionTeamCounts(
            groups = listOf(
                sampleGroup(id = "g1", sessionId = "s1", state = "working", needsYou = true),
                sampleGroup(id = "g2", sessionId = "s1", state = "checking", needsYou = false),
            ),
            sessionId = "s1",
            serverCounts = SessionTeamCounts(working = 0, needsYou = 0),
        )
        assertEquals(2, countsLive.working)
        assertEquals(1, countsLive.needsYou)
        val countsFallback = computeSessionTeamCounts(
            groups = emptyList(),
            sessionId = "s2",
            serverCounts = SessionTeamCounts(working = 1, needsYou = 2),
        )
        assertEquals(1, countsFallback.working)
        assertEquals(2, countsFallback.needsYou)

        // Chat timeline anchoring: functionResponse anchors WorkCard, legacy tool.completed does NOT!
        val events = listOf(
            TurnEvent(
                id = "e1",
                sessionId = "s1",
                sequence = 1L,
                kind = "turn.message",
                author = "assistant",
                payload = AuraWireJson.parseToJsonElement(
                    """{"content":{"role":"model","parts":[{"text":"Splitting this into two parts."},{"functionCall":{"name":"aura_staff_delegate","args":{}}}]}}""",
                ),
            ),
            TurnEvent(
                id = "e2",
                sessionId = "s1",
                sequence = 2L,
                kind = "turn.message",
                author = "tool",
                payload = AuraWireJson.parseToJsonElement(
                    """{"content":{"role":"user","parts":[{"functionResponse":{"name":"aura_staff_delegate","response":{"group_id":"sg_anchor_1"}}}]}}""",
                ),
            ),
            TurnEvent(
                id = "e3",
                sessionId = "s1",
                sequence = 3L,
                kind = "tool.completed",
                author = "system",
                payload = AuraWireJson.parseToJsonElement(
                    """{"tool_name":"aura_staff_delegate","response":{"group_id":"sg_legacy_ignored"}}""",
                ),
            ),
            TurnEvent(
                id = "e4",
                sessionId = "s1",
                sequence = 4L,
                kind = "turn.message",
                author = "system",
                payload = AuraWireJson.parseToJsonElement(
                    """{"wakeup":{"source":"group_result","group_id":"sg_anchor_1","group_title":"Contract check","group_state":"done"}}""",
                ),
            ),
        )
        val cmdPayload = CommandResponsePayload(
            commandId = "cmd_del",
            sessionId = "s1",
            command = "staff delegate",
            operationId = "staff.delegate",
            data = buildJsonObject { put("group_id", "sg_cmd_2") },
        )
        assertEquals("sg_cmd_2", extractCommandDelegatedGroupId(cmdPayload))

        val timeline = buildChatTimeline(
            events = events,
            commandEntries = listOf(
                CommandTimelineEntry(
                    commandId = "cmd_del",
                    sessionId = "s1",
                    command = "staff delegate",
                    operationId = "staff.delegate",
                    teamGroupId = "sg_cmd_2",
                    afterSequence = 4L,
                ),
            ),
        )
        val teamItems = timeline.filterIsInstance<ChatTimelineItem.TeamWork>()
        assertEquals(listOf("sg_anchor_1", "sg_cmd_2"), teamItems.map { it.groupId })
        assertTrue(teamItems.none { it.groupId == "sg_legacy_ignored" })
        val wakeupNotice = timeline.filterIsInstance<ChatTimelineItem.SystemNotice>().firstOrNull()
        assertEquals("Contract check finished", wakeupNotice?.text)
        assertEquals("Contract check finished", TurnEventExtractor.formatWakeupSummary(TurnEventExtractor.extractWakeup(events[3])!!))
    }

    @Test
    fun controllerHandlesLiveTeamSyncOfflineCacheOwnerTimezoneDeepLinksAndAllActions() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val localStore = FakeLocalStore()
        val cachedGroup = sampleGroup(
            id = "sg_cached",
            title = "Cached work",
            state = "working",
            updatedAt = "2026-12-27T09:00:00Z",
        )
        localStore.teamSnapshot = TeamCachedSnapshot(
            generatedAt = "2026-12-27T09:00:00Z",
            groups = listOf(cachedGroup),
            ownerTimezone = "Asia/Jakarta",
            updatedAtMs = 1_000L,
        )

        val opCalls = mutableListOf<Pair<String, String>>()
        val clarificationAnswers = mutableListOf<String>()
        val approvalResolves = mutableListOf<String>()
        var failTeamList = true

        val sgReady = sampleGroup(
            id = "sg_ready",
            sessionId = "main/app/s1",
            title = "Refactor API",
            state = "done",
            tasks = listOf(
                sampleTask(
                    position = 1,
                    title = "Update handlers",
                    state = "done",
                    childId = "ch_ready_1",
                    isPrivate = true,
                    changes = TeamTaskChanges(state = "ready", branch = "aura/wt/ch_ready_1", files = 2),
                ),
            ),
            updatedAt = "2026-12-27T10:05:00Z",
            completedAt = "2026-12-27T10:05:00Z",
        )

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    val bodyText = (req.body as? TextContent)?.text.orEmpty()
                    when {
                        path == "/v1/app/sessions" -> respond("""{"sessions":[{"id":"main/app/s1","title":"API work","team":{"working":1,"needs_you":0}}]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/approvals" -> respond(
                            """{"approvals":[{"token_id":"tok_a1","tool_name":"exec","arguments_digest":"${"a".repeat(64)}","preview_digest":"${"b".repeat(64)}","full_view_required":false,"state":"pending"}]}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/memory" -> respond("""{"about":{"timezone":"America/New_York"}}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/team/groups" -> {
                            if (failTeamList) {
                                throw RuntimeException("offline")
                            }
                            respond(
                                """{"generated_at":"2026-12-27T10:06:00Z","groups":[${AuraWireJson.encodeToString(TeamGroup.serializer(), sgReady)}]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                        }
                        path == "/v1/app/team/groups/sg_ready" -> respond(
                            AuraWireJson.encodeToString(TeamGroup.serializer(), sgReady),
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/team/tasks/ch_ready_1" -> respond(
                            """{"group_id":"sg_ready","task":${AuraWireJson.encodeToString(TeamTask.serializer(), sgReady.tasks.first())},"asked":"Clean up handlers","output":"Private local output","events":[{"sequence":1,"kind":"tool.completed","tool_name":"edit_file","summary":"Edited handler.go"}]}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/clarifications/tok_q1/answer" -> {
                            clarificationAnswers += bodyText
                            respond("""{"clarification":{"token_id":"tok_q1","kind":"staff","state":"answered"},"terminal":true}""", HttpStatusCode.OK, jsonHeaders)
                        }
                        path == "/v1/app/approvals/tok_a1" -> respond(
                            """{"token_id":"tok_a1","tool_name":"exec","arguments_digest":"${"a".repeat(64)}","preview_digest":"${"b".repeat(64)}","state":"pending"}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/approvals/tok_a1/resolve" -> {
                            approvalResolves += bodyText
                            respond("""{"token_id":"tok_a1","state":"approved"}""", HttpStatusCode.OK, jsonHeaders)
                        }
                        path == "/v1/app/operations/children.merge/preview" -> respond(
                            """{"operation_id":"children.merge","request_digest":"${"c".repeat(64)}","preview_digest":"${"d".repeat(64)}","risk":"change","unlock_required":true,"unlock_challenge":{"nonce":"0123456789abcdef0123456789abcdef","operation_id":"children.merge","device_id":"dev_1","request_digest":"${"c".repeat(64)}","preview_digest":"${"d".repeat(64)}","expires_at":"2026-12-27T11:00:00Z"},"summary":"Merge changes"}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/operations/children.discard/preview" -> respond(
                            """{"operation_id":"children.discard","request_digest":"${"e".repeat(64)}","preview_digest":"${"f".repeat(64)}","risk":"destructive","unlock_required":true,"unlock_challenge":{"nonce":"fedcba9876543210fedcba9876543210","operation_id":"children.discard","device_id":"dev_1","request_digest":"${"e".repeat(64)}","preview_digest":"${"f".repeat(64)}","expires_at":"2026-12-27T11:00:00Z"},"summary":"Discard changes"}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/operations/children.diff" -> {
                            opCalls += "children.diff" to bodyText
                            respond(
                                """{"kind":"operation","operation_id":"children.diff","performed":true,"data":{"id":"ch_ready_1","branch":"aura/wt/ch_ready_1","commits_ahead":1,"changed_files":["handler.go"],"diff_stat":"1 file changed","patch":"+func clean() {}"}}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                        }
                        path.startsWith("/v1/app/operations/") -> {
                            val opId = path.removePrefix("/v1/app/operations/")
                            opCalls += opId to bodyText
                            respond("""{"kind":"operation","operation_id":"$opId","performed":true,"data":{}}""", HttpStatusCode.OK, jsonHeaders)
                        }
                        else -> respond("""{"view":"needs","needs":0,"updates_unseen":0,"items":[]}""", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )

        // Non-config_admin device (no "config_admin" capability) still gets owner.timezone from /v1/app/memory?limit=1
        val controller = buildController(engine, localStore, testPairedState(capabilities = listOf("chat", "approvals")))
        controller.start()
        runCurrent()

        // Offline cache hydrated cleanly when /v1/app/team/groups failed
        assertTrue(controller.state.value.team.showingCachedOffline)
        assertEquals(listOf("sg_cached"), controller.state.value.team.groups.map { it.id })
        // Non-admin timezone resolved from /v1/app/memory?limit=1
        assertEquals("America/New_York", controller.state.value.team.ownerTimezone)

        // Live team.group.updated WS frame updates group & ignores older updated_at
        val liveNewer = cachedGroup.copy(state = "checking", updatedAt = "2026-12-27T09:30:00Z")
        val liveOlder = cachedGroup.copy(state = "working", updatedAt = "2026-12-27T08:00:00Z")
        controller.handleHubFrame(
            HubFrame(
                stream = "activity",
                type = "team.group.updated",
                payload = AuraWireJson.encodeToJsonElement(TeamGroup.serializer(), liveNewer),
            ),
        )
        runCurrent()
        assertEquals("checking", controller.state.value.team.groups.first { it.id == "sg_cached" }.state)
        assertFalse(controller.state.value.team.showingCachedOffline)

        controller.handleHubFrame(
            HubFrame(
                stream = "activity",
                type = "team.group.updated",
                payload = AuraWireJson.encodeToJsonElement(TeamGroup.serializer(), liveOlder),
            ),
        )
        runCurrent()
        assertEquals("checking", controller.state.value.team.groups.first { it.id == "sg_cached" }.state)

        // Notification deep-link opens the exact group on Team
        failTeamList = false
        controller.handleDeepLink("turn_completed", "team_group:sg_ready:1")
        runCurrent()
        assertEquals(AppRoute.TEAM, controller.state.value.route)
        assertEquals("sg_ready", controller.state.value.team.selectedTask?.groupId)
        assertEquals(1, controller.state.value.team.selectedTask?.position)
        assertEquals("Private local output", controller.state.value.team.detailResponse?.output)

        // Private reader & diff sheet & all Team actions
        controller.readPrivateTeamTask(sgReady, sgReady.tasks.first())
        runCurrent()
        assertEquals("Private local output", controller.state.value.team.inlinePrivateOutputs["sg_ready"]?.output)
        controller.closeInlinePrivateOutput("sg_ready")
        assertNull(controller.state.value.team.inlinePrivateOutputs["sg_ready"])

        controller.inspectTeamChanges(sgReady, sgReady.tasks.first())
        runCurrent()
        assertEquals("+func clean() {}", controller.state.value.team.diffSheet?.diff?.patch)
        controller.dismissTeamDiffSheet()
        assertNull(controller.state.value.team.diffSheet)

        controller.stopTeamGroup(sgReady)
        runCurrent()
        controller.finishTeamGroup(sgReady)
        runCurrent()
        controller.extendTeamGroup(sgReady)
        runCurrent()
        controller.retryTeamGroup(sgReady, positions = listOf(1))
        runCurrent()
        controller.messageTeamTask(sgReady, "ch_ready_1", "Check edge cases", interrupt = true)
        runCurrent()
        controller.stopAllTeamWork()
        runCurrent()
        controller.answerTeamQuestion(sgReady, "tok_q1", "Formal please")
        runCurrent()
        controller.resolveTeamApproval(sgReady, "tok_a1", "approve")
        runCurrent()
        controller.mergeTeamChanges(sgReady, "ch_ready_1", "squash")
        runCurrent()
        controller.discardTeamChanges(sgReady, "ch_ready_1")
        runCurrent()

        val invokedOps = opCalls.map { it.first }
        assertTrue("staff.cancel" in invokedOps)
        assertTrue("staff.finish" in invokedOps)
        assertTrue("staff.extend" in invokedOps)
        assertTrue("staff.retry" in invokedOps)
        assertTrue("staff.message" in invokedOps)
        assertTrue("children.diff" in invokedOps)
        assertTrue("children.merge" in invokedOps)
        assertTrue("children.discard" in invokedOps)
        assertEquals(1, clarificationAnswers.size)
        assertTrue(clarificationAnswers[0].contains("Formal please"))
        assertEquals(1, approvalResolves.size)
        assertTrue(approvalResolves[0].contains("\"approve\""))

        // Verify Team snapshot was persisted to localStore
        assertNotNull(localStore.teamSnapshot)
        assertTrue(localStore.teamSnapshot!!.groups.any { it.id == "sg_ready" })

        // Verify showAllFinished toggle, reset, and foreground midnight rollover tick
        assertFalse(controller.state.value.team.showAllFinished)
        controller.toggleShowAllFinishedTeam()
        assertTrue(controller.state.value.team.showAllFinished)
        controller.resetShowAllFinishedTeam()
        assertFalse(controller.state.value.team.showAllFinished)
        val tickBefore = controller.state.value.team.foregroundTick
        controller.onAppForegrounded()
        runCurrent()
        assertEquals(tickBefore + 1L, controller.state.value.team.foregroundTick)
    }

    @Test
    fun everydayTeamScreensAndHubContainZeroBannedJargon() {
        var cur = File(System.getProperty("user.dir") ?: ".").canonicalFile
        repeat(8) {
            if (File(cur, "testdata/golden/app-contracts.json").isFile) return@repeat
            cur = cur.parentFile ?: return@repeat
        }
        val files = listOf(
            "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/screens/TeamScreen.kt",
            "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/screens/TeamTaskDetailScreen.kt",
            "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/components/TeamWorkCard.kt",
            "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/screens/WorkspaceHubScreen.kt",
            "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/screens/DrawerContent.kt",
        )
        val stringLiteralRegex = Regex(""""([^"\\]*(?:\\.[^"\\]*)*)"""")
        val violations = mutableListOf<String>()
        for (rel in files) {
            val content = File(cur, rel).readText()
            for (m in stringLiteralRegex.findAll(content)) {
                val lit = m.groupValues[1]
                // Ignore internal wire keys / JSON keys (e.g. "group_id", "staff.cancel")
                if (lit.contains('_') && !lit.contains(' ')) continue
                if (lit.startsWith("staff.") || lit.startsWith("children.")) continue
                if (BANNED_TEAM_EVERYDAY_REGEX.containsMatchIn(lit)) {
                    violations += "$rel: banned everyday copy '$lit'"
                }
            }
        }
        assertEquals(emptyList(), violations, "Everyday UI contains banned jargon:\n${violations.joinToString("\n")}")
    }

    @Test
    fun untrustedTeamFieldsAndBiometricSubtitlesStripBidiAndControlChars() = runTest(UnconfinedTestDispatcher()) {
        val bidi = "\u202E"
        val ctrl = "\u0007\u001B"
        val dirtyTitle = "Safe${bidi}Title${ctrl}\nLine2"
        assertEquals("SafeTitle Line2", sanitizeTeamText(dirtyTitle))
        assertFalse(sanitizeTeamText(dirtyTitle).contains('\u202E'))
        assertFalse(sanitizeTeamText(dirtyTitle).contains('\u0007'))

        val multiline = sanitizeTeamMultiline("line1${bidi}spoof\nline2${ctrl}")
        assertFalse(multiline.contains('\u202E'))
        assertFalse(multiline.contains('\u0007'))
        assertTrue(multiline.contains('\n'))

        val poisonedGroup = sampleGroup(
            id = "sg_poison",
            state = "failed",
            title = "Job ${bidi}Spoof${ctrl}",
            sessionTitle = "Chat ${bidi}Name${ctrl}",
            tasks = listOf(
                sampleTask(
                    position = 1,
                    title = "Step ${bidi}One${ctrl}",
                    state = "failed",
                    persona = TeamPersonaRef(id = "writer", name = "Writ${bidi}er${ctrl}", isBuiltin = false),
                    error = TeamTaskError(code = "file_not_found", message = "Missing ${bidi}secret${ctrl}"),
                    question = TeamTaskQuestion("tok_q", "Confirm ${bidi}path${ctrl}?", ""),
                ),
            ),
        )
        assertEquals("Writer", visibleTaskPersonaName(poisonedGroup.tasks.first()))
        assertEquals("Chat Name", resolveTeamSessionTitle("s1", poisonedGroup.sessionTitle, emptyList()))
        val desc = describeTeamGroup(poisonedGroup)
        assertFalse(desc.summary.contains('\u202E'))
        assertFalse(desc.summary.contains('\u0007'))
        val att = findGroupAttention(poisonedGroup)
        assertEquals("Confirm path?", att?.prompt)

        // Biometric promptSubtitle for mergeTeamChanges & discardTeamChanges must sanitize group.title
        val hw = FakeHardwareKeys()
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when (req.url.encodedPath) {
                        "/v1/app/operations/children.merge/preview" -> respond(
                            """{"operation_id":"children.merge","request_digest":"${"c".repeat(64)}","preview_digest":"${"d".repeat(64)}","risk":"change","unlock_required":true,"unlock_challenge":{"nonce":"0123456789abcdef0123456789abcdef","operation_id":"children.merge","device_id":"dev_1","request_digest":"${"c".repeat(64)}","preview_digest":"${"d".repeat(64)}","expires_at":"2026-12-27T11:00:00Z"},"summary":"Merge"}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        "/v1/app/operations/children.discard/preview" -> respond(
                            """{"operation_id":"children.discard","request_digest":"${"e".repeat(64)}","preview_digest":"${"f".repeat(64)}","risk":"destructive","unlock_required":true,"unlock_challenge":{"nonce":"fedcba9876543210fedcba9876543210","operation_id":"children.discard","device_id":"dev_1","request_digest":"${"e".repeat(64)}","preview_digest":"${"f".repeat(64)}","expires_at":"2026-12-27T11:00:00Z"},"summary":"Discard"}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        "/v1/app/operations/children.merge", "/v1/app/operations/children.discard" -> respond(
                            """{"kind":"operation","operation_id":"ok","performed":true,"data":{}}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        "/v1/app/team/groups" -> respond("""{"generated_at":"2026-12-27T10:00:00Z","groups":[]}""", HttpStatusCode.OK, jsonHeaders)
                        else -> respond("""{"sessions":[],"approvals":[],"clarifications":[],"items":[]}""", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )
        val controller = buildController(engine, hw = hw)
        controller.start()
        runCurrent()
        controller.mergeTeamChanges(poisonedGroup, "ch_1", "squash")
        runCurrent()
        controller.discardTeamChanges(poisonedGroup, "ch_1")
        runCurrent()

        assertEquals(2, hw.capturedPrompts.size)
        for ((_, subtitle) in hw.capturedPrompts) {
            assertEquals("Job Spoof", subtitle)
            assertFalse(subtitle.contains('\u202E'))
            assertFalse(subtitle.contains('\u0007'))
        }

        // Diagnostics JSON properly escapes quotes, backslashes, and newlines
        val diagJson = buildTeamDiagnosticsJson(
            sampleGroup(id = "sg\"bad\\id\n2", state = "done"),
            sampleTask(childId = "ch\"1"),
        )
        val parsedDiag = AuraWireJson.parseToJsonElement(diagJson).jsonObject
        assertEquals("sg\"bad\\id\n2", parsedDiag["group_id"]?.jsonPrimitive?.content)
        assertEquals("ch\"1", parsedDiag["child_id"]?.jsonPrimitive?.content)
    }

    @Test
    fun approvalCapabilityGateTaintWarningAndShowEverythingGuardAreEnforced() = runTest(UnconfinedTestDispatcher()) {
        // Pure policy checks
        val noCap = evaluateTeamApprovalPolicy(
            fullCard = ApprovalCardView(tokenId = "tok_1", fullViewRequired = false),
            groupTainted = false,
            canDecideApprovals = false,
        )
        assertFalse(noCap.canDecide)
        assertFalse(noCap.directAllowEnabled)

        val missingCard = evaluateTeamApprovalPolicy(fullCard = null, groupTainted = false, canDecideApprovals = true)
        assertTrue(missingCard.requiresFullInspection)
        assertFalse(missingCard.directAllowEnabled)

        val truncatedTainted = evaluateTeamApprovalPolicy(
            fullCard = ApprovalCardView(
                tokenId = "tok_2",
                fullViewRequired = true,
                taintSource = "web\u202Epage",
            ),
            groupTainted = false,
            canDecideApprovals = true,
        )
        assertTrue(truncatedTainted.requiresFullInspection)
        assertFalse(truncatedTainted.directAllowEnabled)
        assertTrue(truncatedTainted.tainted)
        assertTrue(truncatedTainted.taintWarning?.contains("webpage") == true)
        assertFalse(truncatedTainted.taintWarning?.contains('\u202E') == true)

        val readyCard = evaluateTeamApprovalPolicy(
            fullCard = ApprovalCardView(tokenId = "tok_3", fullViewRequired = false),
            groupTainted = true,
            canDecideApprovals = true,
        )
        assertTrue(readyCard.directAllowEnabled)
        assertTrue(readyCard.tainted)
        assertNotNull(readyCard.taintWarning)

        // Controller enforcement: non-approvals device cannot approve, merge, or discard
        val calledPaths = mutableListOf<String>()
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    calledPaths += path
                    when (path) {
                        "/v1/app/approvals" -> respond(
                            """{"approvals":[{"token_id":"tok_trunc","tool_name":"exec","arguments_digest":"${"a".repeat(64)}","preview_digest":"${"b".repeat(64)}","full_view_required":true,"state":"pending"}]}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        "/v1/app/approvals/tok_trunc" -> respond(
                            """{"token_id":"tok_trunc","tool_name":"exec","arguments_digest":"${"a".repeat(64)}","preview_digest":"${"b".repeat(64)}","full_view_required":true,"full_arguments":"{\"cmd\":\"echo hi\"}","state":"pending"}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        "/v1/app/approvals/tok_missing" -> respond(
                            """{"token_id":"tok_missing","tool_name":"exec","arguments_digest":"${"a".repeat(64)}","preview_digest":"${"b".repeat(64)}","full_view_required":false,"state":"pending"}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        "/v1/app/team/groups" -> respond("""{"generated_at":"2026-12-27T10:00:00Z","groups":[]}""", HttpStatusCode.OK, jsonHeaders)
                        else -> respond("""{"sessions":[],"clarifications":[],"items":[]}""", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )
        val group = sampleGroup(id = "sg_cap")
        val noApprovalsController = buildController(
            engine,
            paired = testPairedState(capabilities = listOf("chat")),
        )
        noApprovalsController.start()
        runCurrent()
        calledPaths.clear()

        noApprovalsController.resolveTeamApproval(group, "tok_trunc", "approve")
        noApprovalsController.mergeTeamChanges(group, "ch_1", "squash")
        noApprovalsController.discardTeamChanges(group, "ch_1")
        runCurrent()

        assertEquals(InboxCopy.DECIDE_ON_COMPUTER, noApprovalsController.state.value.team.actionErrorsByGroup["sg_cap"]?.userMessage)
        assertTrue(calledPaths.none { it.contains("/resolve") || it.contains("children.merge") || it.contains("children.discard") })

        // Controller enforcement: truncated or missing approval opens inspection sheet instead of auto-approving
        val fullController = buildController(
            engine,
            paired = testPairedState(capabilities = listOf("chat", "approvals")),
        )
        fullController.start()
        runCurrent()
        calledPaths.clear()

        fullController.resolveTeamApproval(group, "tok_trunc", "approve")
        runCurrent()
        assertEquals("tok_trunc", fullController.state.value.inspectingApproval?.tokenId)
        assertTrue(calledPaths.none { it.endsWith("/resolve") })

        fullController.resolveTeamApproval(group, "tok_missing", "approve")
        runCurrent()
        assertEquals("tok_missing", fullController.state.value.inspectingApproval?.tokenId)
        assertTrue(calledPaths.none { it.endsWith("/resolve") })
    }

    @Test
    fun teamDeepLinkParsingFallbacksErrorStatesAndChildIdsWorkCleanly() = runTest(UnconfinedTestDispatcher()) {
        // Synthetic child:<id> parsing preserves child: prefix and strips only trailing :<digits> round
        assertEquals("child:ch_123", extractTeamGroupIdFromRef("team_group:child:ch_123:1"))
        assertEquals("child:ch_123", extractTeamGroupIdFromRef("team_group:child:ch_123"))
        assertEquals("sg_ready", extractTeamGroupIdFromRef("team_group:sg_ready:2"))
        assertEquals("child:ch_123" to null, parseTeamGroupDeepLink("team_group:child:ch_123:1"))
        assertEquals(listOf("team_limit" to "child:ch_123"), resolveInboxDeepLinkTargets("proactive_alert", "team_group:child:ch_123:1"))

        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var inboxMode = "403"
        var teamGroupStatus = HttpStatusCode.OK
        val sgFound = sampleGroup(id = "child:ch_123", title = "Ungrouped child")

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    when {
                        path.startsWith("/v1/app/inbox/items/team_limit/") -> when (inboxMode) {
                            "403" -> respond("""{"error":"capability_denied","message":"denied"}""", HttpStatusCode.Forbidden, jsonHeaders)
                            "offline" -> throw RuntimeException("network offline")
                            else -> respond("""{"error":"not_found"}""", HttpStatusCode.NotFound, jsonHeaders)
                        }
                        path == "/v1/app/team/groups/child%3Ach_123" || path == "/v1/app/team/groups/child:ch_123" -> {
                            when (teamGroupStatus) {
                                HttpStatusCode.OK -> respond(AuraWireJson.encodeToString(TeamGroup.serializer(), sgFound), HttpStatusCode.OK, jsonHeaders)
                                HttpStatusCode.Forbidden -> respond("""{"error":"forbidden","message":"forbidden"}""", HttpStatusCode.Forbidden, jsonHeaders)
                                else -> respond("""{"error":"not_found","message":"missing"}""", HttpStatusCode.NotFound, jsonHeaders)
                            }
                        }
                        path == "/v1/app/team/groups/sg_missing" -> respond("""{"error":"not_found"}""", HttpStatusCode.NotFound, jsonHeaders)
                        path == "/v1/app/team/groups/sg_forbidden" -> respond("""{"error":"forbidden"}""", HttpStatusCode.Forbidden, jsonHeaders)
                        path == "/v1/app/team/groups" -> respond("""{"generated_at":"2026-12-27T10:00:00Z","groups":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path.startsWith("/v1/app/team/tasks/") -> respond(
                            """{"group_id":"child:ch_123","task":${AuraWireJson.encodeToString(TeamTask.serializer(), sgFound.tasks.first())},"asked":"","output":"","events":[]}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        else -> respond("""{"sessions":[],"approvals":[],"clarifications":[],"items":[]}""", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )
        val controller = buildController(engine)
        controller.start()
        runCurrent()

        // proactive_alert on 403 capability_denied falls back cleanly to Team and opens child:ch_123
        inboxMode = "403"
        controller.handleDeepLink("proactive_alert", "team_group:child:ch_123:1")
        runCurrent()
        assertEquals(AppRoute.TEAM, controller.state.value.route)
        assertEquals("child:ch_123", controller.state.value.team.selectedTask?.groupId)
        assertNull(controller.state.value.team.deepLinkError)

        // proactive_alert on offline error also falls back to Team cleanly
        inboxMode = "offline"
        controller.handleDeepLink("proactive_alert", "team_group:child:ch_123:1")
        runCurrent()
        assertEquals(AppRoute.TEAM, controller.state.value.route)
        assertEquals("child:ch_123", controller.state.value.team.selectedTask?.groupId)

        // Missing or forbidden group sets clear deepLinkError instead of silently failing
        controller.handleDeepLink("team_group", "team_group:sg_missing:1")
        runCurrent()
        assertEquals(AppRoute.TEAM, controller.state.value.route)
        assertEquals("This work is no longer available.", controller.state.value.team.deepLinkError)

        controller.handleDeepLink("team_group", "team_group:sg_forbidden:1")
        runCurrent()
        assertEquals("You don't have permission to open that work.", controller.state.value.team.deepLinkError)
    }

    @Test
    fun inputsPreserveDraftOnFailureAndTimezoneOrDeletedGroupsClearAuthoritatively() = runTest(UnconfinedTestDispatcher()) {
        val localStore = FakeLocalStore()
        localStore.teamSnapshot = TeamCachedSnapshot(
            generatedAt = "2026-12-27T09:00:00Z",
            groups = listOf(sampleGroup(id = "sg_deleted", sessionId = "main/app/s1")),
            ownerTimezone = "Asia/Jakarta",
            updatedAtMs = 1_000L,
        )
        var failAnswer = true
        var failFollowUp = true
        var serverTimezone = "Asia/Jakarta"
        var returnEmptyForSession = false
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    when {
                        path == "/v1/app/sessions" -> respond("""{"sessions":[{"id":"main/app/s1","title":"Main"}]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/memory" -> respond("""{"about":{"timezone":"$serverTimezone"}}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/team/groups" -> {
                            val sessionParam = req.url.parameters["session_id"]
                            if (sessionParam == "main/app/s1" && returnEmptyForSession) {
                                respond("""{"generated_at":"2026-12-27T11:00:00Z","groups":[]}""", HttpStatusCode.OK, jsonHeaders)
                            } else if (returnEmptyForSession) {
                                respond("""{"generated_at":"2026-12-27T11:00:00Z","groups":[]}""", HttpStatusCode.OK, jsonHeaders)
                            } else {
                                respond(
                                    """{"generated_at":"2026-12-27T10:00:00Z","groups":[${AuraWireJson.encodeToString(TeamGroup.serializer(), sampleGroup(id = "sg_deleted", sessionId = "main/app/s1"))}]}""",
                                    HttpStatusCode.OK,
                                    jsonHeaders,
                                )
                            }
                        }
                        path == "/v1/app/clarifications/tok_q1/answer" -> {
                            if (failAnswer) {
                                respond("""{"error":"rate_limited"}""", HttpStatusCode.TooManyRequests, jsonHeaders)
                            } else {
                                respond("""{"clarification":{"token_id":"tok_q1","kind":"staff","state":"answered"},"terminal":true}""", HttpStatusCode.OK, jsonHeaders)
                            }
                        }
                        path == "/v1/app/operations/staff.message" -> {
                            if (failFollowUp) {
                                respond("""{"error":"unavailable"}""", HttpStatusCode.ServiceUnavailable, jsonHeaders)
                            } else {
                                respond("""{"kind":"operation","operation_id":"staff.message","performed":true,"data":{}}""", HttpStatusCode.OK, jsonHeaders)
                            }
                        }
                        else -> respond("""{"approvals":[],"clarifications":[],"items":[]}""", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )
        val controller = buildController(engine, localStore)
        controller.start()
        runCurrent()
        assertEquals("Asia/Jakarta", controller.state.value.team.ownerTimezone)

        // Failed answer and follow-up do not increment sent sequences so user input stays preserved
        val group = sampleGroup(id = "sg_deleted", sessionId = "main/app/s1")
        controller.answerTeamQuestion(group, "tok_q1", "Keep this draft")
        runCurrent()
        assertNull(controller.state.value.team.questionAnswerSeqByToken["tok_q1"])
        assertNotNull(controller.state.value.team.actionErrorsByGroup["sg_deleted"])

        controller.messageTeamTask(group, "ch_1", "Keep this follow-up", interrupt = false)
        runCurrent()
        assertNull(controller.state.value.team.followUpSentSeqByChild["ch_1"])

        // When they succeed, sequences increment so UI clears inputs
        failAnswer = false
        failFollowUp = false
        controller.answerTeamQuestion(group, "tok_q1", "Keep this draft")
        runCurrent()
        assertEquals(1, controller.state.value.team.questionAnswerSeqByToken["tok_q1"])

        controller.messageTeamTask(group, "ch_1", "Keep this follow-up", interrupt = false)
        runCurrent()
        assertEquals(1, controller.state.value.team.followUpSentSeqByChild["ch_1"])

        // Clearing owner.timezone on server resets ownerTimezone to null and persists
        serverTimezone = ""
        controller.handleHubFrame(HubFrame(stream = "system", type = "memory.changed"))
        runCurrent()
        assertNull(controller.state.value.team.ownerTimezone)
        assertNull(localStore.teamSnapshot?.ownerTimezone)

        // Authoritative empty session response removes deleted group instead of retaining it forever
        returnEmptyForSession = true
        controller.refreshTeamGroups()
        runCurrent()
        assertTrue(controller.state.value.team.groups.none { it.id == "sg_deleted" })
    }
}
