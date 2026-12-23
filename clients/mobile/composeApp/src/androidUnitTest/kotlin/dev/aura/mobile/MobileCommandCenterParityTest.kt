package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OperationCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.ActivityRunItem
import dev.aura.mobile.protocol.ActivityRunsResponse
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.CommandBoardMessage
import dev.aura.mobile.protocol.CommandPendingAction
import dev.aura.mobile.protocol.CommandWorkerSummary
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.StaffClarificationItem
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
import dev.aura.mobile.ui.components.RunDetailSheetCallbacks
import dev.aura.mobile.ui.screens.LiveAgentsCallbacks
import dev.aura.mobile.ui.screens.WorkspaceModuleId
import dev.aura.mobile.ui.screens.buildWorkspaceHubItems
import dev.aura.mobile.ui.screens.buildWorkspaceHubState
import dev.aura.mobile.ui.screens.isHorizontalSubRoute
import dev.aura.mobile.ui.screens.resolveRunCardSubtitle
import dev.aura.mobile.ui.screens.workspaceAttentionCount
import dev.aura.mobile.ui.state.ActivityFilterKind
import dev.aura.mobile.ui.state.ActivityScopeFilter
import dev.aura.mobile.ui.state.ActivityUiState
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.RunDetailTab
import dev.aura.mobile.ui.state.buildLiveAgentsDisplayModel
import dev.aura.mobile.ui.state.computeElapsedSeconds
import dev.aura.mobile.ui.state.findRunForDeepLink
import dev.aura.mobile.ui.state.formatElapsedCompact
import dev.aura.mobile.ui.state.mergeBoardMessages
import dev.aura.mobile.ui.state.resolveLinkedApproval
import dev.aura.mobile.ui.state.resolvePendingClarification
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import java.io.File
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.ExperimentalCoroutinesApi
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
class MobileCommandCenterParityTest {

    private fun locateRepoRoot(): File {
        var cur = File(System.getProperty("user.dir") ?: ".").canonicalFile
        repeat(8) {
            if (File(cur, "clients/mobile/composeApp").isDirectory) {
                return cur
            }
            cur = cur.parentFile ?: return@repeat
        }
        error("Unable to locate repo root from ${System.getProperty("user.dir")}")
    }

    private fun testPairedState() = PairedDeviceState(
        baseUrl = "https://aura.example.com",
        serverFingerprint = "sha256:${"a".repeat(64)}",
        deviceId = "dev_test_cc",
        credential = "aura_dev_secret",
        deviceName = "Pixel Command",
        publicKeyAlg = "ecdsa_p256",
        capabilities = listOf("chat", "approvals", "voice", "canvas"),
    )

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
        ) = UnlockSignature("ecdsa_p256_raw_rs", "c2ln")
        override suspend fun deleteUnlockKey() = Unit
    }

    private class FakeLocalStore : AuraLocalStore {
        val sessions = mutableListOf<SessionSummary>()
        val eventsBySession = mutableMapOf<String, List<TurnEvent>>()
        val outbox = mutableListOf<OutboxMessage>()
        var cachedActivity: ActivityRunsResponse? = null

        override suspend fun upsertSessions(sessions: List<SessionSummary>) {
            this.sessions.clear()
            this.sessions.addAll(sessions)
        }
        override suspend fun listSessions(): List<SessionSummary> = sessions.toList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) {
            eventsBySession[sessionId] = events
        }
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = eventsBySession[sessionId].orEmpty()
        override suspend fun latestEventSequence(sessionId: String): Long = eventsBySession[sessionId]?.maxOfOrNull { it.sequence } ?: 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) = Unit
        override suspend fun upsertApproval(approval: ApprovalCardView) = Unit
        override suspend fun listApprovals(): List<ApprovalCardView> = emptyList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) = Unit
        override suspend fun upsertClarification(clarification: ClarificationView) = Unit
        override suspend fun listClarifications(): List<ClarificationView> = emptyList()
        override suspend fun enqueueOutbox(message: OutboxMessage) {
            outbox.removeAll { it.idempotencyKey == message.idempotencyKey }
            outbox.add(message)
        }
        override suspend fun listPendingOutbox(): List<OutboxMessage> = outbox.filter { it.state != OutboxState.SENT }
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> =
            outbox.filter { it.sessionId == sessionId && it.state != OutboxState.SENT }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {
            val idx = outbox.indexOfFirst { it.idempotencyKey == idempotencyKey }
            if (idx >= 0) {
                outbox[idx] = outbox[idx].copy(state = state, attempts = attempts, lastError = lastError)
            }
        }
        override suspend fun deleteOutbox(idempotencyKey: String) {
            outbox.removeAll { it.idempotencyKey == idempotencyKey }
        }
        override suspend fun saveActivitySnapshot(snapshot: ActivityRunsResponse, updatedAtMs: Long) {
            cachedActivity = snapshot
        }
        override suspend fun loadActivitySnapshot(): ActivityRunsResponse? = cachedActivity
        override suspend fun wipeAll() {
            sessions.clear()
            eventsBySession.clear()
            outbox.clear()
            cachedActivity = null
        }
    }

    @Test
    fun mergeBoardMessagesPreservesNewerLiveFramesAndSortsBySeq() {
        val existing = listOf(
            CommandBoardMessage(runId = "r1", seq = 1, senderRole = "coordinator", senderName = "chief", body = "plan"),
            CommandBoardMessage(runId = "r1", seq = 2, senderRole = "worker", senderName = "w1", body = "working", tainted = true),
            CommandBoardMessage(runId = "r1", seq = 3, senderRole = "verifier", senderName = "v1", body = "live ws frame"),
        )
        val staleTrace = listOf(
            CommandBoardMessage(runId = "r1", seq = 2, senderRole = "worker", senderName = "w1", mentions = listOf("chief"), body = "working"),
            CommandBoardMessage(runId = "r1", seq = 1, senderRole = "coordinator", senderName = "chief", body = "plan"),
        )

        val merged = mergeBoardMessages(existing, staleTrace)
        assertEquals(listOf(1L, 2L, 3L), merged.map { it.seq })
        assertEquals("live ws frame", merged[2].body)
        assertTrue(merged[1].tainted)
        assertEquals(listOf("chief"), merged[1].mentions)
    }

    @Test
    fun resolvePendingClarificationAndLinkedApprovalHandleFallbacks() {
        val clarWithBlankChild = StaffClarificationItem(
            tokenId = "tok-clar-9",
            childId = "",
            parentSessionId = "s-parent",
            specialistId = "researcher",
            specialistName = "Researcher",
            question = "Which region?",
            contextSummary = "Comparing EU vs US pricing",
            state = "pending",
        )
        val syntheticRun = ActivityRunItem(
            kind = "staff",
            id = "tok-clar-9",
            parentSessionId = "s-parent",
            agentId = "researcher",
            state = "awaiting_clarification",
        )
        assertEquals(clarWithBlankChild, resolvePendingClarification(listOf(clarWithBlankChild), syntheticRun))

        val approvalByAction = ApprovalCardView(tokenId = "appr-42", sessionId = "s-other", state = "pending", cardText = "Merge release")
        val centerAwaiting = ActivityRunItem(
            kind = "center",
            id = "run-c1",
            state = "awaiting_approval",
            pendingAction = CommandPendingAction(kind = "approval", actionId = "appr-42", summary = "Approve merge"),
        )
        assertEquals(approvalByAction, resolveLinkedApproval(listOf(approvalByAction), centerAwaiting))

        val approvalByChildSession = ApprovalCardView(tokenId = "appr-99", sessionId = "child-sess-1", state = "opening")
        val childRun = ActivityRunItem(kind = "child", id = "ch-1", childSessionId = "child-sess-1", state = "awaiting_approval")
        assertEquals(approvalByChildSession, resolveLinkedApproval(listOf(approvalByChildSession), childRun))
    }

    @Test
    fun buildLiveAgentsDisplayModelNestsWorkersDeduplicatesAttentionAndSurfacesErrors() {
        val centerRun = ActivityRunItem(
            kind = "center",
            id = "center-1",
            parentSessionId = "s1",
            title = "Release Audit",
            focus = "Verifying migration tests",
            taskSummary = "Fallback task summary",
            state = "running",
        )
        val nestedWorker = ActivityRunItem(
            kind = "worker",
            id = "w-1",
            parentSessionId = "s1",
            parentRunId = "center-1",
            name = "auditor",
            state = "running",
        )
        val orphanWorker = ActivityRunItem(
            kind = "worker",
            id = "w-orphan",
            parentSessionId = "s1",
            parentRunId = "missing-center",
            name = "orphan",
            state = "running",
        )
        val failedRun = ActivityRunItem(
            kind = "staff",
            id = "staff-fail",
            parentSessionId = "s1",
            name = "Researcher",
            state = "failed",
            errorCode = "budget_exceeded",
        )
        val awaitingApproval = ActivityRunItem(
            kind = "child",
            id = "child-appr",
            parentSessionId = "s1",
            name = "Deployer",
            state = "awaiting_approval",
        )
        val clarification = StaffClarificationItem(
            tokenId = "tok-1",
            childId = "",
            parentSessionId = "s1",
            specialistId = "analyst",
            question = "Proceed?",
            state = "pending",
        )

        val stateAll = ActivityUiState(
            runs = listOf(centerRun, nestedWorker, orphanWorker, failedRun, awaitingApproval),
            pendingStaffClarifications = listOf(clarification),
            filterKind = ActivityFilterKind.ALL,
            scopeFilter = ActivityScopeFilter.ALL_CHATS,
        )
        val modelAll = buildLiveAgentsDisplayModel(stateAll, "s1")

        assertEquals(1, modelAll.pendingClarifications.size)
        assertEquals(listOf("child-appr"), modelAll.awaitingApprovalRuns.map { it.id })
        assertEquals(listOf("staff-fail"), modelAll.failedRuns.map { it.id })
        assertTrue(modelAll.attentionKeys.contains(failedRun.stableKey))
        assertTrue(modelAll.attentionKeys.contains(awaitingApproval.stableKey))
        assertEquals(listOf("center-1", "w-orphan"), modelAll.topLevelRuns.map { it.id })
        assertEquals(listOf("w-1"), modelAll.workersByCenterId["center-1"]?.map { it.id })
        assertFalse(modelAll.showEmptyState)
        assertFalse(modelAll.showErrorBanner)
        assertEquals("Verifying migration tests", resolveRunCardSubtitle(centerRun))

        val stateStaffFilter = stateAll.copy(filterKind = ActivityFilterKind.STAFF)
        val modelStaff = buildLiveAgentsDisplayModel(stateStaffFilter, "s1")
        assertEquals(listOf("staff-fail", "child-appr"), modelStaff.topLevelRuns.map { it.id })

        val errorModel = buildLiveAgentsDisplayModel(
            ActivityUiState(runs = emptyList(), loading = false, error = "503 Service Unavailable", showingCachedOffline = false),
            "s1",
        )
        assertTrue(errorModel.showErrorBanner)
        assertEquals("503 Service Unavailable", errorModel.errorMessage)
        assertFalse(errorModel.showEmptyState)
        assertFalse(errorModel.showSkeleton)

        val loadingModel = buildLiveAgentsDisplayModel(
            ActivityUiState(runs = emptyList(), loading = true, error = null),
            "s1",
        )
        assertTrue(loadingModel.showSkeleton)
        assertFalse(loadingModel.showEmptyState)
        assertFalse(loadingModel.showErrorBanner)
    }

    @Test
    fun hubBadgesDeduplicateWaitingIncludeFailedAndReplaceInaccurateCopy() {
        val awaitingRun = ActivityRunItem(kind = "staff", id = "c1", state = "awaiting_clarification")
        val matchingClar = StaffClarificationItem(tokenId = "tok-1", childId = "c1", state = "pending")
        val blankChildClar = StaffClarificationItem(tokenId = "tok-2", childId = "", state = "pending")
        val activeCenter = ActivityRunItem(kind = "center", id = "ctr-1", state = "running")
        val nestedWorker = ActivityRunItem(kind = "worker", id = "wrk-1", parentRunId = "ctr-1", state = "running")
        val failedRun = ActivityRunItem(kind = "child", id = "f1", state = "failed")
        val dismissedFailed = ActivityRunItem(kind = "child", id = "f2", state = "failed")

        val activity = ActivityUiState(
            runs = listOf(awaitingRun, activeCenter, nestedWorker, failedRun, dismissedFailed),
            pendingStaffClarifications = listOf(matchingClar, blankChildClar),
            dismissedFailureRunKeys = setOf(dismissedFailed.stableKey),
        )
        assertEquals(2, activity.waitingCount)
        assertEquals(1, activity.failedRunCount)
        assertEquals(4, activity.liveAgentsBadgeCount)

        val hubState = buildWorkspaceHubState(AuraUiState(activity = activity))
        assertEquals(4, hubState.liveAgentsCount)
        assertTrue(hubState.liveAgentsAlert)
        assertEquals("1 failed", hubState.liveAgentsStatusLabel)
        assertEquals(4, workspaceAttentionCount(hubState))

        val items = buildWorkspaceHubItems(hubState)
        val liveAgentsItem = items.first { it.id == WorkspaceModuleId.LIVE_AGENTS }
        assertTrue(liveAgentsItem.isAlert)
        assertEquals("1 failed", liveAgentsItem.subtitle)
        assertEquals(4, liveAgentsItem.badgeCount)

        val idleHub = buildWorkspaceHubState(AuraUiState())
        val idleItem = buildWorkspaceHubItems(idleHub).first { it.id == WorkspaceModuleId.LIVE_AGENTS }
        assertEquals("Command runs & specialists", idleItem.subtitle)
        assertFalse(idleItem.isAlert)
    }

    @Test
    fun computeElapsedSecondsParsesUtcAndOffsetTimestampsDeterministically() {
        val created = "2026-12-21T10:00:00Z"
        val now = 1797847200_000L + 192_000L
        assertEquals(192L, computeElapsedSeconds(created, now))
        assertEquals("3m 12s", formatElapsedCompact(192L))
        assertEquals("42s", formatElapsedCompact(42L))
        assertEquals("1h 04m", formatElapsedCompact(3840L))
        assertEquals(0L, computeElapsedSeconds(created, 1797847200_000L - 5_000L))
        assertNull(computeElapsedSeconds("", now))
        assertNull(computeElapsedSeconds("not-a-timestamp", now))

        val offsetCreated = "2026-12-21T12:00:00+02:00"
        assertEquals(192L, computeElapsedSeconds(offsetCreated, now))
    }

    @Test
    fun controllerHandlesSteerWorkerCancelTraceMergeDeepLinksAndRetrySessionTargeting() = runTest {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val parentSid = "main/app/aaaaaaaaaaaaaaaaaaaaaaaaaa"
        val unrelatedSid = "main/app/bbbbbbbbbbbbbbbbbbbbbbbbbb"
        val credStore = FakeCredStore(testPairedState())
        val localStore = FakeLocalStore()
        localStore.sessions.add(SessionSummary(id = parentSid, title = "Parent Chat"))
        localStore.sessions.add(SessionSummary(id = unrelatedSid, title = "Other Chat"))

        var steerShouldFail = true
        var lastSteerBody = ""
        var lastCancelBody = ""
        var requestedWorkerTracePath = ""
        var retrySentToPath = ""
        var answerShouldFail = true

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val body = (req.body as? TextContent)?.text.orEmpty()
                    when {
                        req.url.encodedPath == "/v1/app/activity/runs" -> respond(
                            content = """{"generated_at":"2026-12-21T12:00:00Z","runs":[{"kind":"center","id":"run-c1","parent_session_id":"$parentSid","title":"Release","state":"running","workers":[{"name":"builder","role":"specialist","child_id":"wrk-1","state":"running"}]},{"kind":"child","id":"wt-run","parent_session_id":"$parentSid","name":"Patcher","state":"succeeded","worktree_summary":{"branch":"aura/wt/1","commits_ahead":2}},{"kind":"child","id":"fail-run","parent_session_id":"$parentSid","name":"Runner","state":"failed","error_code":"tool_denied"}],"pending_staff_clarifications":[{"token_id":"clar-tok-1","child_id":"","parent_session_id":"$parentSid","specialist_id":"analyst","specialist_name":"Analyst","question":"Ship now?","context_summary":"All checks green","state":"pending"}]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        req.url.encodedPath == "/v1/app/activity/runs/center/run-c1/trace" -> respond(
                            content = """{"kind":"center","id":"run-c1","state":"running","events":[{"sequence":1,"kind":"tool","phase":"plan","tool_name":"grep","summary":"scanned"}],"board_messages":[{"run_id":"run-c1","seq":1,"sender_role":"coordinator","sender_name":"chief","body":"kickoff"}]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        req.url.encodedPath == "/v1/app/activity/runs/worker/wrk-1/trace" -> {
                            requestedWorkerTracePath = req.url.encodedPath
                            respond(
                                content = """{"kind":"worker","id":"wrk-1","state":"running","events":[{"sequence":1,"kind":"tool","phase":"exec","tool_name":"test","summary":"running suite"}]}""",
                                status = HttpStatusCode.OK,
                                headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                            )
                        }
                        req.url.encodedPath == "/v1/app/operations/center.steer" -> {
                            lastSteerBody = body
                            if (steerShouldFail) {
                                respond(
                                    content = """{"error":{"code":"internal_error","message":"steer rejected"}}""",
                                    status = HttpStatusCode.InternalServerError,
                                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                                )
                            } else {
                                respond(
                                    content = """{"kind":"operation","operation_id":"center.steer","performed":true,"data":{"run_id":"run-c1","seq":3}}""",
                                    status = HttpStatusCode.OK,
                                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                                )
                            }
                        }
                        req.url.encodedPath == "/v1/app/operations/center.cancel" -> {
                            lastCancelBody = body
                            respond(
                                content = """{"kind":"operation","operation_id":"center.cancel","performed":true,"data":{"run_id":"run-c1","state":"cancelled","worker":"builder"}}""",
                                status = HttpStatusCode.OK,
                                headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                            )
                        }
                        req.url.encodedPath == "/v1/app/operations/children.merge/preview" -> respond(
                            content = """{"operation_id":"children.merge","request_digest":"req1","preview_digest":"prev1","lines":["merge"],"unlock_required":true,"risk":"destructive","unlock_challenge":{"nonce":"n1","operation_id":"children.merge","device_id":"dev_test_cc","request_digest":"req1","preview_digest":"prev1"}}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        req.url.encodedPath == "/v1/app/clarifications/clar-tok-1/answer" -> {
                            if (answerShouldFail) {
                                respond(
                                    content = """{"error":{"code":"internal_error","message":"upstream timeout"}}""",
                                    status = HttpStatusCode.InternalServerError,
                                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                                )
                            } else {
                                respond(
                                    content = """{"clarification":{"token_id":"clar-tok-1","session_id":"$parentSid","state":"answered"},"terminal":true}""",
                                    status = HttpStatusCode.OK,
                                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                                )
                            }
                        }
                        req.url.encodedPath.startsWith("/v1/app/sessions/") && req.url.encodedPath.endsWith("/messages") -> {
                            retrySentToPath = req.url.encodedPath
                            respond(
                                content = """{"kind":"turn","turn_id":"t-retry","session_id":"$parentSid","state":"queued"}""",
                                status = HttpStatusCode.Accepted,
                                headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                            )
                        }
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
        val realtime = AuraRealtimeClient(api.httpClient, ioDispatcher = dispatcher)
        realtime.setStateForTest(RealtimeConnectionState.CONNECTED)
        val hw = FakeHardwareKeyStore()
        val ops = OperationCoordinator(api, hw, credStore, localStore)
        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = realtime,
            localStore = localStore,
            credentialStore = credStore,
            pairingCoordinator = PairingCoordinator(api, hw, credStore),
            outboxCoordinator = OutboxCoordinator(api, localStore, credStore) { 1_000L },
            approvalCoordinator = ApprovalCoordinator(api, hw, credStore, localStore),
            revocationCoordinator = RevocationCoordinator(realtime, localStore, credStore, hw),
            operationCoordinator = ops,
        )

        controller.start()
        runCurrent()

        controller.handleDeepLink("worktree_ready", "wt-run")
        runCurrent()
        assertEquals(AppRoute.LIVE_AGENTS, controller.state.value.route)
        assertEquals("wt-run", controller.state.value.activity.detail?.run?.id)
        assertEquals(RunDetailTab.OUTPUT, controller.state.value.activity.detail?.selectedTab)

        controller.requestMergeWorktree("wt-run", "squash")
        runCurrent()
        assertNull(controller.state.value.activity.detail)
        assertEquals("children.merge", controller.state.value.confirmingOperation?.operationId)

        controller.handleDeepLink("staff_clarification", "clar-tok-1")
        runCurrent()
        assertEquals("clar-tok-1", controller.state.value.activity.detail?.run?.id)
        assertEquals(RunDetailTab.TIMELINE, controller.state.value.activity.detail?.selectedTab)

        var clarificationCleared = false
        controller.answerStaffClarification("clar-tok-1", "Yes, ship it") { clarificationCleared = true }
        runCurrent()
        assertFalse(clarificationCleared)

        answerShouldFail = false
        controller.answerStaffClarification("clar-tok-1", "Yes, ship it") { clarificationCleared = true }
        runCurrent()
        assertTrue(clarificationCleared)

        val centerRun = controller.state.value.activity.runs.first { it.id == "run-c1" }
        controller.openRunDetail(centerRun, RunDetailTab.BOARD)
        runCurrent()

        controller.handleHubFrame(
            HubFrame(
                stream = "activity",
                type = "activity.center.message",
                payload = AuraWireJson.parseToJsonElement("""{"run_id":"run-c1","seq":2,"sender":"builder","sender_role":"worker","body":"ws update"}"""),
            ),
        )
        runCurrent()
        controller.refreshRunTrace("center", "run-c1")
        runCurrent()
        assertEquals(listOf(1L, 2L), controller.state.value.activity.detail?.boardMessages?.map { it.seq })

        controller.steerCommandRun("run-c1", "Focus on tests", target = "builder")
        runCurrent()
        assertEquals(0L, controller.state.value.activity.detail?.steerSuccessSeq)
        assertTrue(controller.state.value.activity.detail?.actionIsError == true)
        assertTrue(lastSteerBody.contains("\"target\":\"builder\""))

        steerShouldFail = false
        controller.steerCommandRun("run-c1", "Focus on tests", target = "builder")
        runCurrent()
        assertEquals(1L, controller.state.value.activity.detail?.steerSuccessSeq)
        assertFalse(controller.state.value.activity.detail?.actionIsError == true)

        val worker = CommandWorkerSummary(name = "builder", role = "specialist", childId = "wrk-1", state = "running")
        controller.openWorkerDetail(centerRun, worker)
        runCurrent()
        assertEquals("/v1/app/activity/runs/worker/wrk-1/trace", requestedWorkerTracePath)
        assertEquals("run-c1", controller.state.value.activity.detail?.parentRun?.id)

        controller.backToParentRun()
        runCurrent()
        assertEquals("run-c1", controller.state.value.activity.detail?.run?.id)
        assertEquals(RunDetailTab.WORKERS, controller.state.value.activity.detail?.selectedTab)

        controller.cancelActivityRun("center", "run-c1", worker = "builder")
        runCurrent()
        assertTrue(lastCancelBody.contains("\"run_id\":\"run-c1\""))
        assertTrue(lastCancelBody.contains("\"worker\":\"builder\""))

        controller.openSession(SessionSummary(id = unrelatedSid, title = "Other Chat"))
        runCurrent()
        val failedChild = ActivityRunItem(
            kind = "child",
            id = "fail-run",
            parentSessionId = parentSid,
            name = "Runner",
            taskSummary = "Run checks",
            state = "failed",
        )
        controller.openRunDetail(failedChild)
        runCurrent()
        controller.retryFailedRun(failedChild, higherBudget = false)
        runCurrent()
        assertNull(controller.state.value.activity.detail)
        assertEquals(AppRoute.CHAT, controller.state.value.route)
        assertEquals(parentSid, controller.state.value.activeSessionId)
        assertEquals("/v1/app/sessions/$parentSid/messages", retrySentToPath)

        controller.handleDeepLink("child_failed", "fail-run")
        runCurrent()
        assertEquals(AppRoute.LIVE_AGENTS, controller.state.value.route)
        assertEquals("fail-run", controller.state.value.activity.detail?.run?.id)
        assertEquals(RunDetailTab.TIMELINE, controller.state.value.activity.detail?.selectedTab)

        assertNull(findRunForDeepLink(controller.state.value.activity.runs, emptyList(), "non-existent-id"))
    }

    @Test
    fun controllerRethrowsCancellationExceptionInActivityOperations() = runTest {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val credStore = FakeCredStore(testPairedState())
        val localStore = FakeLocalStore()
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler {
                    throw CancellationException("cancelled")
                }
            },
        )
        val api = AuraApiClient(engine)
        val realtime = AuraRealtimeClient(api.httpClient, ioDispatcher = dispatcher)
        val hw = FakeHardwareKeyStore()
        val ops = OperationCoordinator(api, hw, credStore, localStore)
        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = realtime,
            localStore = localStore,
            credentialStore = credStore,
            pairingCoordinator = PairingCoordinator(api, hw, credStore),
            outboxCoordinator = OutboxCoordinator(api, localStore, credStore) { 1_000L },
            approvalCoordinator = ApprovalCoordinator(api, hw, credStore, localStore),
            revocationCoordinator = RevocationCoordinator(realtime, localStore, credStore, hw),
            operationCoordinator = ops,
        )

        controller.refreshActivityRuns()
        runCurrent()
        assertNull(controller.state.value.activity.error)

        val run = ActivityRunItem(kind = "center", id = "c-cancel", state = "running")
        controller.openRunDetail(run)
        runCurrent()
        assertNull(controller.state.value.activity.detail?.traceError)

        controller.steerCommandRun("c-cancel", "hello")
        runCurrent()
        assertNull(controller.state.value.activity.detail?.actionMessage)

        controller.steerDelegatedRun("c-cancel", "hello", interrupt = true)
        runCurrent()
        assertNull(controller.state.value.activity.detail?.actionMessage)
    }

    @Test
    fun steerDelegatedRunSendsStaffMessageWithoutLeakingUnrelatedSessionAndGuardsErrors() = runTest {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val credStore = FakeCredStore(testPairedState())
        val localStore = FakeLocalStore()
        val capturedBodies = mutableListOf<String>()
        var failNextSteer = false
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { request ->
                    when {
                        request.url.encodedPath == "/v1/app/operations/staff.message" -> {
                            val body = (request.body as? TextContent)?.text.orEmpty()
                            capturedBodies += body
                            if (failNextSteer) {
                                respond(
                                    content = """{"error":"steer failed"}""",
                                    status = HttpStatusCode.InternalServerError,
                                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                                )
                            } else {
                                respond(
                                    content = """{"ok":true,"data":{"child_id":"ch-steer-1","delivered_mode":"interrupted","state":"running"}}""",
                                    status = HttpStatusCode.OK,
                                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                                )
                            }
                        }
                        request.url.encodedPath.startsWith("/v1/app/activity/trace") -> {
                            respond(
                                content = """{"kind":"staff","id":"ch-steer-1","state":"running","events":[]}""",
                                status = HttpStatusCode.OK,
                                headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                            )
                        }
                        else -> respond(
                            content = """{}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                    }
                }
            },
        )
        val api = AuraApiClient(engine)
        val realtime = AuraRealtimeClient(api.httpClient, ioDispatcher = dispatcher)
        val hw = FakeHardwareKeyStore()
        val ops = OperationCoordinator(api, hw, credStore, localStore)
        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = realtime,
            localStore = localStore,
            credentialStore = credStore,
            pairingCoordinator = PairingCoordinator(api, hw, credStore),
            outboxCoordinator = OutboxCoordinator(api, localStore, credStore) { 1_000L },
            approvalCoordinator = ApprovalCoordinator(api, hw, credStore, localStore),
            revocationCoordinator = RevocationCoordinator(realtime, localStore, credStore, hw),
            operationCoordinator = ops,
        )

        val runWithParent = ActivityRunItem(kind = "staff", id = "ch-steer-1", parentSessionId = "sess-parent-1", state = "running")
        controller.openRunDetail(runWithParent)
        runCurrent()
        controller.steerDelegatedRun("ch-steer-1", "Focus on tests", interrupt = true)
        runCurrent()

        assertEquals(1, capturedBodies.size)
        assertTrue(capturedBodies[0].contains(""""child_id":"ch-steer-1""""))
        assertTrue(capturedBodies[0].contains(""""interrupt":true"""))
        assertTrue(capturedBodies[0].contains(""""session_id":"sess-parent-1""""))
        assertEquals(1L, controller.state.value.activity.detail?.steerSuccessSeq)
        assertEquals("Interrupted and steered persona", controller.state.value.activity.detail?.actionMessage)
        assertFalse(controller.state.value.activity.detail?.actionIsError == true)

        val runWithoutParent = ActivityRunItem(kind = "child", id = "ch-steer-2", parentSessionId = "", state = "running")
        controller.openRunDetail(runWithoutParent)
        runCurrent()
        failNextSteer = true
        controller.steerDelegatedRun("ch-steer-2", "Queue follow-up", interrupt = false)
        runCurrent()

        assertEquals(2, capturedBodies.size)
        assertFalse(capturedBodies[1].contains("session_id"))
        assertEquals(0L, controller.state.value.activity.detail?.steerSuccessSeq)
        assertTrue(controller.state.value.activity.detail?.actionIsError == true)
    }

    @Test
    fun sourceAndAccessibilityContractsEnforceNoNestedSheetsHitboxesReducedMotionAndTransitions() {
        val repoRoot = locateRepoRoot()
        val runDetailSrc = File(repoRoot, "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/components/RunDetailSheet.kt").readText()
        val liveAgentsSrc = File(repoRoot, "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/screens/LiveAgentsScreen.kt").readText()
        val workspaceHubSrc = File(repoRoot, "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/screens/WorkspaceHubScreen.kt").readText()
        val canvasRendererSrc = File(repoRoot, "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/components/CanvasRenderer.kt").readText()
        val chatScreenSrc = File(repoRoot, "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/screens/ChatScreen.kt").readText()

        assertFalse("RunDetailSheet must not nest AuraConfirmSheet", runDetailSrc.contains("AuraConfirmSheet"))
        assertFalse("RunDetailSheet must not nest ModalBottomSheet", runDetailSrc.contains("ModalBottomSheet"))
        assertTrue(runDetailSrc.contains("RunDetailSheetCallbacks"))
        assertTrue(runDetailSrc.contains("RunDetailTab.WORKERS"))
        assertTrue(runDetailSrc.contains("RunDetailVerificationCard"))
        assertTrue(runDetailSrc.contains("Review Approval"))
        assertTrue(runDetailSrc.contains("contextSummary"))
        assertTrue(runDetailSrc.contains("ownerWorker"))
        assertTrue(runDetailSrc.contains("ev.phase"))
        assertTrue(runDetailSrc.contains("Refresh Trace"))
        assertTrue(runDetailSrc.contains("msg.senderRole"))
        assertTrue(runDetailSrc.contains("msg.mentions"))
        assertTrue(runDetailSrc.contains("\"Tainted\""))
        assertTrue(runDetailSrc.contains("diff.changedFiles"))
        assertTrue(runDetailSrc.contains("diff.truncated"))
        assertTrue(runDetailSrc.contains("detail.actionMessage"))
        assertTrue(runDetailSrc.contains("detail.steerSuccessSeq"))

        assertTrue(liveAgentsSrc.contains("LiveAgentsCallbacks"))
        assertTrue(liveAgentsSrc.contains("AuraSegmentedControl"))
        assertTrue(liveAgentsSrc.contains("LiveAgentsLoadingSkeleton"))
        assertTrue(liveAgentsSrc.contains("rememberReducedMotionEnabled"))
        assertTrue(liveAgentsSrc.contains("defaultMinSize(minHeight = AuraTouchTarget)"))

        assertFalse("WorkspaceHubScreen must remove outdated subtitle copy", workspaceHubSrc.contains("Runs & live vision"))
        assertTrue(workspaceHubSrc.contains("Command runs & specialists"))

        assertTrue("IndeterminateProgressBar must honor reduced motion", canvasRendererSrc.contains("rememberReducedMotionEnabled()"))

        assertTrue(chatScreenSrc.contains("computeElapsedSeconds"))
        assertTrue(chatScreenSrc.contains("defaultMinSize(minWidth = 48.dp, minHeight = 48.dp)"))
        assertTrue(chatScreenSrc.contains("defaultMinSize(minHeight = 48.dp)"))

        assertTrue(isHorizontalSubRoute(AppRoute.WORKSPACE_HUB))
        assertTrue(isHorizontalSubRoute(AppRoute.LIVE_AGENTS))

        assertNotNull(RunDetailSheetCallbacks::class.java)
        assertNotNull(LiveAgentsCallbacks::class.java)
    }
}
