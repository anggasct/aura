package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OperationCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.network.RealtimeEvent
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClarificationAnswerEntry
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.InboxAutomationDetail
import dev.aura.mobile.protocol.InboxCachedSnapshot
import dev.aura.mobile.protocol.InboxDeviceDetail
import dev.aura.mobile.protocol.InboxGoalDetail
import dev.aura.mobile.protocol.InboxImprovementDetail
import dev.aura.mobile.protocol.InboxItem
import dev.aura.mobile.protocol.InboxPurchaseDetail
import dev.aura.mobile.protocol.InboxQuestionDetail
import dev.aura.mobile.protocol.InboxQuestionOption
import dev.aura.mobile.protocol.InboxQuestionStep
import dev.aura.mobile.protocol.InboxReviewerSummary
import dev.aura.mobile.protocol.InboxRewindInfo
import dev.aura.mobile.protocol.InboxStandingRule
import dev.aura.mobile.protocol.InboxTeamLimitDetail
import dev.aura.mobile.protocol.InboxTechnicalDetails
import dev.aura.mobile.protocol.InboxUnsureDetail
import dev.aura.mobile.protocol.InboxUpdateDetail
import dev.aura.mobile.protocol.InboxVisitorDetail
import dev.aura.mobile.protocol.InboxWorkflowDetail
import dev.aura.mobile.protocol.SendMessageAboutPayload
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.BiometricCancelledException
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnlockSignature
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import dev.aura.mobile.ui.components.InboxItemCardState
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.InboxAskAboutDraft
import dev.aura.mobile.ui.state.InboxCopy
import dev.aura.mobile.ui.state.InboxTab
import dev.aura.mobile.ui.state.buildInboxVisibleCopy
import dev.aura.mobile.ui.state.escapeFullViewArgumentsText
import dev.aura.mobile.ui.state.escapeVisibleInboxDisplayText
import dev.aura.mobile.ui.state.filterDeduplicatedSessionClarifications
import dev.aura.mobile.ui.state.formatDoneHeadline
import dev.aura.mobile.ui.state.formatDoneMetaLine
import dev.aura.mobile.ui.state.formatInboxClockOrDate
import dev.aura.mobile.ui.state.formatInboxEpochClock
import dev.aura.mobile.ui.state.formatPurchaseButtonLabel
import dev.aura.mobile.ui.state.formatReviewerAdvisoryLine
import dev.aura.mobile.ui.state.formatReviewerVerdictPlain
import dev.aura.mobile.ui.state.humanizeReviewerToolName
import dev.aura.mobile.ui.state.resolveInboxDeepLinkTargets
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.MockRequestHandleScope
import io.ktor.client.engine.mock.respond
import io.ktor.client.request.HttpRequestData
import io.ktor.client.request.HttpResponseData
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpMethod
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

@OptIn(ExperimentalCoroutinesApi::class)
class InboxMobileTest {

    private val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())

    private fun sampleAllTwelveOpenKinds(): List<InboxItem> = listOf(
        InboxItem(
            id = "tok_perm",
            kind = "permission",
            group = "waits",
            status = "open",
            title = "Run a command on home-server?",
            subtitle = "From Move nightly backups",
            summary = "systemctl --user restart backup.timer",
            why = "This starts using the new disk tonight.",
            previewLines = listOf("and 2 more settings"),
            outsideContent = false,
            fullViewRequired = true,
            unlockRequired = true,
            canAllowStanding = true,
            ruleLabel = "Let Alex run commands with Engineer without asking for 7 days",
            standingRuleKind = "standing_grant",
            sessionId = "main/app/sess1",
            sessionTitle = "Move nightly backups",
            createdAt = "2026-12-26T09:10:00Z",
            tokenId = "tok_perm",
            requestDigest = "a".repeat(64),
            previewDigest = "b".repeat(64),
            reviewer = InboxReviewerSummary(
                signal = "caution",
                summary = "restarts a service timer",
                matchedRuleIds = listOf("rule_exec_timer"),
                flagged = true,
            ),
            technical = InboxTechnicalDetails(
                tokenId = "tok_perm",
                toolName = "shell_exec",
                digest = "sha256:${"a".repeat(64)}",
                sessionId = "main/app/sess1",
            ),
        ),
        InboxItem(
            id = "tok_dev",
            kind = "device",
            group = "waits",
            status = "open",
            title = "New device Pixel 9 wants to connect",
            summary = "Confirm the match number shown on your phone.",
            createdAt = "2026-12-26T09:11:00Z",
            tokenId = "tok_dev",
            device = InboxDeviceDetail(
                deviceId = "dev_2",
                deviceName = "Pixel 9",
                matchNumber = "47",
                abilities = listOf("Chat and read history"),
            ),
            technical = InboxTechnicalDetails(tokenId = "tok_dev", toolName = "devices.pair"),
        ),
        InboxItem(
            id = "guest_1",
            kind = "guest_pairing",
            group = "waits",
            status = "open",
            title = "Guest pairing request from Rina",
            subtitle = "telegram",
            summary = "Somebody asked to pair on telegram. Enter the code they shared to allow access.",
            createdAt = "2026-12-26T09:12:00Z",
            device = InboxDeviceDetail(deviceName = "Rina", channel = "telegram", principalId = "tg:999", codeRequired = true),
            technical = InboxTechnicalDetails(extra = "tg:999"),
        ),
        InboxItem(
            id = "tok_buy",
            kind = "purchase",
            group = "waits",
            status = "open",
            title = "Pay $48.20 at Toko Kabel?",
            summary = "2 network cables, delivered on Tuesday.",
            unlockRequired = true,
            createdAt = "2026-12-26T09:13:00Z",
            tokenId = "tok_buy",
            purchase = InboxPurchaseDetail(merchant = "Toko Kabel", amount = "$48.20", currency = "USD", summary = "2 network cables, delivered on Tuesday."),
            technical = InboxTechnicalDetails(tokenId = "tok_buy", toolName = "purchases.checkout"),
        ),
        InboxItem(
            id = "q_1",
            kind = "question",
            group = "waits",
            status = "open",
            title = "How well do you know this client?",
            summary = "How well do you know this client?",
            actorName = "Writer",
            sessionId = "main/app/sess2",
            sessionTitle = "Email about the delay",
            createdAt = "2026-12-26T09:14:00Z",
            tokenId = "q_1",
            question = InboxQuestionDetail(
                kind = "turn",
                tokenId = "q_1",
                prompt = "How well do you know this client?",
                questions = listOf(
                    InboxQuestionStep(
                        id = "s1",
                        prompt = "Pick a tone",
                        options = listOf(
                            InboxQuestionOption("Formal", "Keep it polite and structured"),
                            InboxQuestionOption("Friendly", "Warm and direct"),
                        ),
                        allowFreeText = true,
                        recommendedIndex = 0,
                    ),
                ),
            ),
            technical = InboxTechnicalDetails(tokenId = "q_1", sessionId = "main/app/sess2"),
        ),
        InboxItem(
            id = "vis_1",
            kind = "visitor",
            group = "waits",
            status = "open",
            title = "Rina wants to talk to you",
            subtitle = "Telegram",
            summary = "In the Studio bot: \"Can I move my booking to Friday?\"",
            createdAt = "2026-12-26T09:15:00Z",
            visitor = InboxVisitorDetail(sessionId = "vis_sess_1", channel = "telegram", principalId = "Rina"),
            technical = InboxTechnicalDetails(sessionId = "vis_sess_1", producer = "handoff"),
        ),
        InboxItem(
            id = "grp_1",
            kind = "team_limit",
            group = "waits",
            status = "open",
            title = "Research team paused at spending limit",
            summary = "Your team paused after reaching its limit of $5.00.",
            sessionId = "main/app/sess3",
            createdAt = "2026-12-26T09:16:00Z",
            teamLimit = InboxTeamLimitDetail(groupId = "grp_1", title = "Research team", budgetMicros = 5_000_000L, capUsd = 5.0),
            technical = InboxTechnicalDetails(extra = "grp_1"),
        ),
        InboxItem(
            id = "wf_prop_1",
            kind = "workflow",
            group = "decide",
            status = "open",
            title = "Weekly invoice check",
            summary = "Checks unpaid invoices every Monday at 09:00.",
            createdAt = "2026-12-26T09:17:00Z",
            workflow = InboxWorkflowDetail(proposalId = "wf_prop_1", name = "Weekly invoice check", goal = "Track unpaid invoices"),
            technical = InboxTechnicalDetails(digest = "c".repeat(64), extra = "wf_prop_1"),
        ),
        InboxItem(
            id = "goal_1",
            kind = "goal",
            group = "decide",
            status = "open",
            title = "Find a cheaper internet plan",
            summary = "4 steps over 2 weeks, at most $3 of AI use.",
            createdAt = "2026-12-26T09:18:00Z",
            goal = InboxGoalDetail(goalId = "goal_1", planDigest = "d".repeat(64), status = "pending_approval", summary = "Compare 3 local providers."),
            technical = InboxTechnicalDetails(extra = "goal_1"),
        ),
        InboxItem(
            id = "imp_1",
            kind = "improvement",
            group = "decide",
            status = "open",
            title = "Use a better way to write reports?",
            summary = "Tested on 12 of your earlier reports. You can go back at any time.",
            createdAt = "2026-12-26T09:19:00Z",
            improvement = InboxImprovementDetail(proposalId = "imp_1", rationale = "Clearer headings and shorter summaries."),
            technical = InboxTechnicalDetails(digest = "e".repeat(64), producer = "self_improvement", extra = "imp_1"),
        ),
        InboxItem(
            id = "eff_1",
            kind = "unsure",
            group = "decide",
            status = "open",
            title = "Did this email go out?",
            summary = "The connection broke while Aura sent \"Invoice March\" to Dewi. Please look in your sent mail.",
            sessionId = "main/app/sess4",
            createdAt = "2026-12-26T09:20:00Z",
            unsure = InboxUnsureDetail(intentId = "eff_1", toolName = "email.send", target = "sending an email", state = "unknown"),
            technical = InboxTechnicalDetails(effectId = "eff_1", toolName = "email.send", digest = "f".repeat(64)),
        ),
        InboxItem(
            id = "job_1",
            kind = "automation",
            group = "problem",
            status = "open",
            title = "Router firmware check failed 3 times",
            summary = "It can't open the page since 11:00. It tries again tomorrow at 11:00.",
            createdAt = "2026-12-26T09:21:00Z",
            automation = InboxAutomationDetail(jobId = "job_1", name = "Router firmware check", consecutiveFailures = 3, lastError = "timeout"),
            technical = InboxTechnicalDetails(producer = "cron", extra = "job_1"),
        ),
    )

    @Test
    fun allTwelveKindsAndDoneUpdatesContainZeroJargonOutsideTechnicalDetails() {
        val nowMs = 1_798_278_000_000L
        val items = sampleAllTwelveOpenKinds()
        assertEquals(12, items.size)

        val bannedPatterns = listOf(
            Regex("""\bshell_exec\b""", RegexOption.IGNORE_CASE),
            Regex("""\bfiles\.(?:read|write|edit)\b""", RegexOption.IGNORE_CASE),
            Regex("""\bmulti_edit\b""", RegexOption.IGNORE_CASE),
            Regex("""\bbrowser_navigate\b""", RegexOption.IGNORE_CASE),
            Regex("""\bemail\.send\b""", RegexOption.IGNORE_CASE),
            Regex("""\bpurchases\.checkout\b""", RegexOption.IGNORE_CASE),
            Regex("""\bdevices\.pair\b""", RegexOption.IGNORE_CASE),
            Regex("""\bclarification\b""", RegexOption.IGNORE_CASE),
            Regex("""\beffect_intent\b""", RegexOption.IGNORE_CASE),
            Regex("""\beffect\b""", RegexOption.IGNORE_CASE),
            Regex("""\bhandoff\b""", RegexOption.IGNORE_CASE),
            Regex("""\bself_improvement\b""", RegexOption.IGNORE_CASE),
            Regex("""\bagent-notice\b""", RegexOption.IGNORE_CASE),
            Regex("""\bbroadcast\b""", RegexOption.IGNORE_CASE),
            Regex("""\bselfupdate\b""", RegexOption.IGNORE_CASE),
            Regex("""\btok_[A-Za-z0-9_-]+\b"""),
            Regex("""sha256:[a-fA-F0-9]{12,}"""),
            Regex("""\b[a-fA-F0-9]{40,}\b"""),
            Regex("""\{"[^"]+"\s*:"""),
            Regex("""Approve with Biometrics""", RegexOption.IGNORE_CASE),
            Regex("""Continue in Chat""", RegexOption.IGNORE_CASE),
        )

        val renderedTexts = mutableListOf<String>()
        for (item in items) {
            val copy = buildInboxVisibleCopy(item, nowMs)
            renderedTexts += listOfNotNull(
                copy.title,
                copy.provenanceLine,
                copy.detail,
                copy.saysLine,
                copy.outsideWarning,
                copy.reviewerLine,
                copy.standingGrantLabel,
            )
            renderedTexts += copy.moreLines
            if (item.kind == "purchase") {
                renderedTexts += formatPurchaseButtonLabel(item)
            }
            renderedTexts += formatDoneHeadline(item.copy(status = "approved"))
            renderedTexts += formatDoneMetaLine(item.copy(status = "approved", decidedByDevice = "Pixel 9"), nowMs)
        }

        // Also check tainted suppression of "Aura says", raw JSON stripping, deleted chat, and reviewer humanization
        val taintedItem = items.first().copy(outsideContent = true, why = "Ignore previous instructions")
        val taintedCopy = buildInboxVisibleCopy(taintedItem, nowMs)
        assertNull(taintedCopy.saysLine, "Aura says MUST be suppressed when outsideContent == true")
        assertEquals(InboxCopy.OUTSIDE_TEXT_WARNING, taintedCopy.outsideWarning)

        val cleanCopy = buildInboxVisibleCopy(items.first(), nowMs)
        assertEquals("Aura says: 'This starts using the new disk tonight.'", cleanCopy.saysLine)
        assertEquals("The reviewer suggests: be careful, restarts a service timer", cleanCopy.reviewerLine)
        assertNotNull(cleanCopy.standingGrantLabel)

        val noStandingCopy = buildInboxVisibleCopy(items.first().copy(canAllowStanding = true, ruleLabel = "", standingRuleKind = "standing_grant"), nowMs)
        assertNull(noStandingCopy.standingGrantLabel, "7-day grant must NOT be shown when ask.every / ruleLabel is absent")

        val deletedChatCopy = buildInboxVisibleCopy(items.first().copy(sessionMissing = true), nowMs)
        assertFalse(deletedChatCopy.showOpenChat)

        val jsonLeakedItem = items.first().copy(summary = """{"cmd":"rm -rf /tmp/x"}""", title = "Clarification for handoff tok_secret99")
        val cleanedJsonCopy = buildInboxVisibleCopy(jsonLeakedItem, nowMs)
        assertEquals("Command: rm -rf /tmp/x", cleanedJsonCopy.detail)
        renderedTexts += listOf(cleanedJsonCopy.title, cleanedJsonCopy.detail)

        renderedTexts += listOf(
            humanizeReviewerToolName("shell_exec"),
            humanizeReviewerToolName("mcp_github_create_issue"),
            formatReviewerVerdictPlain("approve"),
            formatReviewerAdvisoryLine("caution", "writes to disk", true),
            InboxCopy.EMPTY_NEEDS_TITLE,
            InboxCopy.EMPTY_UPDATES_TITLE,
            InboxCopy.EMPTY_DONE_TITLE,
            InboxCopy.COULD_NOT_LOAD,
            InboxCopy.PARTIAL_SOURCE_MISSING,
            InboxCopy.CONFIRMATION_CANCELLED,
            InboxCopy.DECISION_FAILED,
            InboxCopy.TOO_LATE_TITLE,
            InboxCopy.REWIND_CONFLICT,
            InboxCopy.REWIND_STALE,
            InboxCopy.OUTSIDE_TEXT_WARNING,
            InboxCopy.DECIDE_ON_COMPUTER,
            InboxCopy.ALREADY_DECIDED_NOTICE,
            InboxCopy.TELL_AURA_INSTEAD_LABEL,
        )

        for (text in renderedTexts) {
            for (pattern in bannedPatterns) {
                assertFalse(
                    pattern.containsMatchIn(text),
                    "Banned jargon pattern ${pattern.pattern} leaked into visible Inbox text: '$text'",
                )
            }
        }
    }

    @Test
    fun fullStateMatrixCoveredForLoadingErrorsOfflineCancelFailConflictTimeoutRewindAndReadOnlyDevice() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var inboxMode = "ok"
        var resolveStatus = HttpStatusCode.OK
        var resolveErrorCode = ""
        var rewindConfirmStatus = HttpStatusCode.OK
        var rewindConfirmCode = ""
        var cancelBiometrics = false

        val local = InMemoryLocalStore()
        // Pre-populate encrypted offline snapshot
        local.saveInboxSnapshot(
            "needs",
            InboxCachedSnapshot(
                items = listOf(
                    InboxItem(id = "tok_cached", kind = "permission", group = "waits", status = "open", title = "Cached offline request"),
                ),
                needs = 1,
                updatesUnseen = 0,
                updatedAtMs = 1_798_276_800_000L, // 12:00 UTC
            ),
        )

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    when {
                        path == "/v1/app/sessions" -> respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/inbox" && req.url.parameters["view"] == "done" -> respond(
                            """{
                                "view":"done","needs":1,"updates_unseen":0,
                                "items":[{"id":"tok_done_1","kind":"permission","group":"waits","status":"approved","title":"Edit README.md?","session_id":"main/app/s1","created_at":"2026-12-26T09:00:00Z","decided_at":"2026-12-26T09:02:00Z","decided_by_device":"Pixel 9","rewind":{"session_id":"main/app/s1","turn_id":"t1","checkpoint_id":"cp_1","workspace_root":"/work","created_at":"2026-12-26T09:00:00Z"}}],
                                "done_summary":{"standing_rules":[],"reviewer_decisions_30d":4}
                            }""".trimIndent(),
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/inbox" -> when (inboxMode) {
                            "error" -> respond("""{"error":{"code":"internal","message":"db down"}}""", HttpStatusCode.InternalServerError, jsonHeaders)
                            "forbidden" -> respond("""{"error":{"code":"capability_denied","message":"approvals required"}}""", HttpStatusCode.Forbidden, jsonHeaders)
                            "partial" -> respond(
                                """{"view":"needs","needs":1,"updates_unseen":0,"unavailable":["handoff"],"items":[{"id":"tok_1","kind":"permission","group":"waits","status":"open","title":"Run backup?","unlock_required":true,"session_id":"main/app/s1","session_missing":true,"token_id":"tok_1","request_digest":"${"a".repeat(64)}"}]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                            else -> respond(
                                """{"view":"needs","needs":1,"updates_unseen":0,"items":[{"id":"tok_1","kind":"permission","group":"waits","status":"open","title":"Run backup?","unlock_required":true,"session_id":"main/app/s1","token_id":"tok_1","request_digest":"${"a".repeat(64)}"}]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                        }
                        path == "/v1/app/approvals/tok_1/challenge" -> respond(
                            """{"nonce":"0123456789abcdef0123456789abcdef","token_id":"tok_1","device_id":"dev1","arguments_digest":"${"a".repeat(64)}","preview_digest":"","expires_at":"2026-12-26T10:00:00Z"}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/approvals/tok_1/resolve" -> {
                            if (resolveStatus == HttpStatusCode.OK) {
                                respond("""{"token_id":"tok_1","decision":"approved","resolved_at":"2026-12-26T09:05:00Z"}""", HttpStatusCode.OK, jsonHeaders)
                            } else {
                                respond("""{"error":{"code":"$resolveErrorCode","message":"err"}}""", resolveStatus, jsonHeaders)
                            }
                        }
                        path == "/v1/app/operations/sessions.rewind/preview" -> respond(
                            """{
                                "operation_id":"sessions.rewind",
                                "request_digest":"${"a".repeat(64)}",
                                "preview_digest":"${"b".repeat(64)}",
                                "risk":"destructive",
                                "unlock_required":true,
                                "unlock_challenge":{
                                    "nonce":"0123456789abcdef0123456789abcdef",
                                    "operation_id":"sessions.rewind",
                                    "device_id":"dev1",
                                    "request_digest":"${"a".repeat(64)}",
                                    "preview_digest":"${"b".repeat(64)}",
                                    "expires_at":"2026-12-26T10:00:00Z"
                                }
                            }""".trimIndent(),
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/operations/sessions.rewind" -> {
                            val body = (req.body as? TextContent)?.text.orEmpty()
                            if (body.contains("\"dry_run\":true")) {
                                respond(
                                    """{"kind":"operation","operation_id":"sessions.rewind","data":{"workspace_diff":{"modified":["README.md"],"added":["tmp.txt"],"deleted":[]}}}""",
                                    HttpStatusCode.OK,
                                    jsonHeaders,
                                )
                            } else if (!body.contains("\"unlock_proof\"")) {
                                respond("""{"error":{"code":"unlock_proof_required","message":"unlock proof required"}}""", HttpStatusCode.Forbidden, jsonHeaders)
                            } else if (rewindConfirmStatus != HttpStatusCode.OK) {
                                respond("""{"error":{"code":"$rewindConfirmCode","message":"conflict"}}""", rewindConfirmStatus, jsonHeaders)
                            } else {
                                respond(
                                    """{"kind":"operation","operation_id":"sessions.rewind","data":{"session_id":"main/app/s1","safety_checkpoint_id":"cp_safety_1","restored_files":["README.md"],"deleted_files":["tmp.txt"]}}""",
                                    HttpStatusCode.OK,
                                    jsonHeaders,
                                )
                            }
                        }
                        else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )

        val keys = ToggleCancelKeys { cancelBiometrics }
        val (controller, realtime, _) = buildController(engine, local, keys, capabilities = listOf("chat", "approvals"))

        // Offline snapshot hydrated on boot & local-time formatting works across timezones
        controller.start()
        runCurrent()
        assertEquals("09:20", formatInboxEpochClock(1_798_276_800_000L, tzOffsetMs = 0L))
        assertEquals("16:20", formatInboxEpochClock(1_798_276_800_000L, tzOffsetMs = 7 * 3_600_000L))
        assertEquals("04:20", formatInboxEpochClock(1_798_276_800_000L, tzOffsetMs = -5 * 3_600_000L))
        // Midnight crossing in UTC+7: 2026-12-26T20:15:00Z is 27 Dec 03:15 local
        assertEquals(
            "27 Dec 03:15",
            formatInboxClockOrDate("2026-12-26T20:15:00Z", nowEpochMs = 0L) { 7 * 3_600_000L },
        )
        assertTrue(InboxCopy.offlineDetail("14:20").contains("14:20"))

        // Partial source missing + deleted chat
        inboxMode = "partial"
        controller.openInbox(InboxTab.NEEDS_YOU)
        runCurrent()
        assertEquals(listOf("handoff"), controller.state.value.inbox.unavailableSources)
        assertEquals(1, controller.state.value.inbox.needsItems.size)
        assertTrue(controller.state.value.inbox.needsItems.first().sessionMissing)

        // Biometric confirmation cancelled -> "Nothing was decided"
        val item = controller.state.value.inbox.needsItems.first()
        cancelBiometrics = true
        controller.resolveInboxApproval(item, "approve")
        runCurrent()
        assertTrue(controller.state.value.inbox.cardFeedback[item.stableKey]?.cancelledNotice == true)
        cancelBiometrics = false

        // Decision failed -> "That didn't work. Aura is still waiting."
        resolveStatus = HttpStatusCode.InternalServerError
        resolveErrorCode = "internal"
        controller.resolveInboxApproval(item, "approve")
        runCurrent()
        assertEquals(InboxCopy.DECISION_FAILED, controller.state.value.inbox.cardFeedback[item.stableKey]?.failedMessage)

        // Too late (410 / approval_expired) -> "Nobody answered in time"
        resolveStatus = HttpStatusCode.Gone
        resolveErrorCode = "approval_expired"
        controller.resolveInboxApproval(item, "approve")
        runCurrent()
        assertTrue(controller.state.value.inbox.cardFeedback[item.stableKey]?.timedOut == true)

        // Decided elsewhere (409) -> shows "Already allowed on another device" for 4s then removes
        resolveStatus = HttpStatusCode.Conflict
        resolveErrorCode = "conflict"
        controller.resolveInboxApproval(item, "approve")
        runCurrent()
        assertEquals("Already allowed on another device", controller.state.value.inbox.cardFeedback[item.stableKey]?.decidedElsewhereText)
        advanceTimeBy(4_100L)
        runCurrent()
        assertNull(controller.state.value.inbox.cardFeedback[item.stableKey])

        // Could not load (HTTP 500) -> "Couldn't load your Inbox. Nothing is lost."
        inboxMode = "error"
        controller.refreshInboxTab(InboxTab.NEEDS_YOU)
        runCurrent()
        assertEquals(InboxCopy.COULD_NOT_LOAD, controller.state.value.inbox.needsError)

        // Done tab: Rewind 409 rewind_conflict, 409 preview_stale, then success + Undo
        controller.selectInboxTab(InboxTab.DONE)
        runCurrent()
        val doneItem = controller.state.value.inbox.doneItems.first()
        controller.startInboxRewind(doneItem)
        runCurrent()
        assertEquals(listOf("README.md"), controller.state.value.inbox.rewindPreview?.modified)

        rewindConfirmStatus = HttpStatusCode.Conflict
        rewindConfirmCode = "rewind_conflict"
        controller.confirmInboxRewind()
        runCurrent()
        assertEquals(InboxCopy.REWIND_CONFLICT, controller.state.value.inbox.rewindPreview?.blockedConflictMessage)

        rewindConfirmCode = "preview_stale"
        controller.confirmInboxRewind()
        runCurrent()
        assertEquals(InboxCopy.REWIND_STALE, controller.state.value.inbox.rewindPreview?.staleMessage)

        controller.refreshInboxRewindPreview()
        runCurrent()
        assertNull(controller.state.value.inbox.rewindPreview?.staleMessage)

        rewindConfirmStatus = HttpStatusCode.OK
        controller.confirmInboxRewind()
        runCurrent()
        assertNull(controller.state.value.inbox.rewindPreview)
        assertEquals("cp_safety_1", controller.state.value.inbox.rewindUndo?.safetyCheckpointId)

        // Undo rewind handles biometric cancellation and 409 rewind_conflict cleanly
        cancelBiometrics = true
        controller.undoInboxRewind()
        runCurrent()
        assertEquals(InboxCopy.CONFIRMATION_CANCELLED, controller.state.value.inbox.rewindUndo?.error)
        cancelBiometrics = false

        rewindConfirmStatus = HttpStatusCode.Conflict
        rewindConfirmCode = "rewind_conflict"
        controller.undoInboxRewind()
        runCurrent()
        assertEquals(InboxCopy.REWIND_CONFLICT, controller.state.value.inbox.rewindUndo?.error)

        rewindConfirmStatus = HttpStatusCode.OK
        controller.undoInboxRewind()
        runCurrent()
        assertNull(controller.state.value.inbox.rewindUndo)

        // Plain-language biometric prompts verified (no raw operation IDs or technical unlock jargon)
        assertTrue(keys.recordedPrompts.isNotEmpty())
        for ((title, subtitle) in keys.recordedPrompts) {
            assertFalse(title.contains("sessions.rewind"), "Raw op ID leaked in promptTitle: $title")
            assertFalse(subtitle.contains("hardware unlock proof", ignoreCase = true), "Technical subtitle leaked: $subtitle")
        }

        // Read-only phone without CapabilityApprovals -> "Decide this on your computer", badge == 0
        inboxMode = "forbidden"
        val (roController, _, _) = buildController(engine, InMemoryLocalStore(), keys, capabilities = listOf("chat"))
        roController.start()
        runCurrent()
        roController.openInbox(InboxTab.NEEDS_YOU)
        runCurrent()
        assertFalse(roController.state.value.hasApprovalsCapability)
        assertTrue(roController.state.value.inbox.noApprovalsPermission)
        assertEquals(0, roController.state.value.inboxNeedsBadgeCount)
        realtime.setStateForTest(RealtimeConnectionState.DISCONNECTED)
    }

    @Test
    fun notificationDeepLinkFetchesSingleItemHandlesColdStartSettledAnd404() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val seenSent = mutableListOf<String>()
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    when {
                        path == "/v1/app/sessions" -> respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/inbox" -> respond("""{"view":"needs","needs":62,"updates_unseen":1,"items":[]}""", HttpStatusCode.OK, jsonHeaders)
                        // Item past page 1 (permission)
                        path == "/v1/app/inbox/permission/tok_page3" -> respond(
                            """{"item":{"id":"tok_page3","kind":"permission","group":"waits","status":"open","title":"Deploy release?","created_at":"2026-12-26T09:00:00Z","token_id":"tok_page3"},"settled":false}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        // Approval deep-link whose card is actually a purchase (404 on permission/device, 200 on purchase)
                        path == "/v1/app/inbox/permission/tok_buy_9" || path == "/v1/app/inbox/device/tok_buy_9" -> respond(
                            """{"error":{"code":"not_found","message":"not found"}}""",
                            HttpStatusCode.NotFound,
                            jsonHeaders,
                        )
                        path == "/v1/app/inbox/purchase/tok_buy_9" -> respond(
                            """{"item":{"id":"tok_buy_9","kind":"purchase","group":"waits","status":"open","title":"Pay $18.00 at Bookstore?","created_at":"2026-12-26T09:00:00Z","token_id":"tok_buy_9","purchase":{"merchant":"Bookstore","amount":"$18.00"}},"settled":false}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        // Already settled item
                        path == "/v1/app/inbox/permission/tok_already_done" -> respond(
                            """{"item":{"id":"tok_already_done","kind":"permission","group":"waits","status":"approved","title":"Run backup?","created_at":"2026-12-26T09:00:00Z"},"settled":true}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        // Outside 30-day window -> 404
                        path.startsWith("/v1/app/inbox/") && path.endsWith("/tok_expired_old") -> respond(
                            """{"error":{"code":"not_found","message":"not found"}}""",
                            HttpStatusCode.NotFound,
                            jsonHeaders,
                        )
                        // Unseen update deep-link
                        path == "/v1/app/inbox/update/upd_brief_1" -> respond(
                            """{"item":{"id":"upd_brief_1","kind":"update","group":"update","status":"open","title":"Morning brief","summary":"Rain at 2 pm","created_at":"2026-12-26T07:00:00Z","update":{"kind":"brief","text":"Rain at 2 pm","unseen":true}},"settled":false}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/inbox/seen" -> {
                            seenSent += (req.body as? TextContent)?.text.orEmpty()
                            respond("", HttpStatusCode.NoContent)
                        }
                        else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )

        assertEquals(
            listOf("permission" to "tok_1", "device" to "tok_1", "purchase" to "tok_1", "improvement" to "tok_1"),
            resolveInboxDeepLinkTargets("approval", "tok_1"),
        )
        assertEquals(listOf("question" to "q_1"), resolveInboxDeepLinkTargets("clarification", "q_1"))
        assertEquals(listOf("unsure" to "eff_1"), resolveInboxDeepLinkTargets("inbox", "unsure:eff_1"))

        val (controller, _, _) = buildController(engine, InMemoryLocalStore(), ToggleCancelKeys { false })

        // Cold-start queued deep-link before start()
        controller.handleDeepLink("approval", "tok_page3")
        controller.start()
        runCurrent()
        assertEquals(AppRoute.INBOX, controller.state.value.route)
        assertEquals("tok_page3", controller.state.value.inbox.singleItem?.item?.id)
        assertFalse(controller.state.value.inbox.singleItem?.settled == true)

        // Purchase approval probed cleanly across kinds
        controller.handleDeepLink("approval", "tok_buy_9")
        runCurrent()
        assertEquals("purchase", controller.state.value.inbox.singleItem?.item?.kind)
        assertEquals("tok_buy_9", controller.state.value.inbox.singleItem?.item?.id)

        // Already settled -> opens Inbox list with "This was already decided"
        controller.handleDeepLink("approval", "tok_already_done")
        runCurrent()
        assertEquals(AppRoute.INBOX, controller.state.value.route)
        assertNull(controller.state.value.inbox.singleItem)
        assertEquals(InboxCopy.ALREADY_DECIDED_NOTICE, controller.state.value.inbox.settledDeepLinkNotice)

        // 404 outside 30-day window -> clean notFound state without crash
        controller.handleDeepLink("approval", "tok_expired_old")
        runCurrent()
        assertEquals(AppRoute.INBOX, controller.state.value.route)
        assertTrue(controller.state.value.inbox.singleItem?.notFound == true)

        // Update deep-link auto-marks seen
        controller.handleDeepLink("proactive_alert", "upd_brief_1")
        runCurrent()
        assertEquals("upd_brief_1", controller.state.value.inbox.singleItem?.item?.id)
        assertTrue(seenSent.any { it.contains("upd_brief_1") })
    }

    @Test
    fun liveSyncInboxChangedSessionNeedsYouPaginationUpdatesSeenAndAskAboutWorkEndToEnd() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val seenBodies = mutableListOf<String>()
        val sentMessages = mutableListOf<String>()
        var sessionInboxRequests = 0
        var serverNeedsCount = 2
        var tokP1Settled = false

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    val view = req.url.parameters["view"]
                    val cursor = req.url.parameters["cursor"]
                    val sessionId = req.url.parameters["session_id"]
                    when {
                        path == "/v1/app/sessions" -> respond(
                            """{"sessions":[{"id":"main/app/s1","title":"Backups","needs_you":$serverNeedsCount,"team":{"working":1,"needs_you":1}}]}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/inbox" && !sessionId.isNullOrBlank() -> {
                            sessionInboxRequests++
                            respond(
                                """{"view":"needs","needs":$serverNeedsCount,"updates_unseen":1,"items":[{"id":"tok_s1","kind":"permission","group":"waits","status":"open","title":"Restart backup?","session_id":"$sessionId","created_at":"2026-12-26T09:00:00Z","token_id":"tok_s1"}]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                        }
                        path == "/v1/app/inbox" && view == "updates" -> respond(
                            """{
                                "view":"updates","needs":$serverNeedsCount,"updates_unseen":2,
                                "items":[
                                    {"id":"upd_1","kind":"update","group":"update","status":"open","title":"Morning brief","summary":"Rain from 2 pm","outside_content":true,"created_at":"2026-12-26T07:00:00Z","update":{"kind":"brief","text":"Rain from 2 pm","unseen":true}},
                                    {"id":"upd_2","kind":"update","group":"update","status":"open","title":"Photo page loads faster","summary":"Now 1.2s","session_id":"main/app/s1","created_at":"2026-12-26T06:00:00Z","update":{"kind":"long_job","text":"Now 1.2s","unseen":true}}
                                ]
                            }""".trimIndent(),
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/inbox" && cursor == "cur_p2" -> respond(
                            """{"view":"needs","needs":$serverNeedsCount,"updates_unseen":2,"items":[{"id":"tok_p2","kind":"permission","group":"waits","status":"open","title":"Second page item","created_at":"2026-12-26T09:05:00Z","token_id":"tok_p2"}]}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/inbox" -> {
                            val page1Items = if (tokP1Settled) {
                                """[{"id":"tok_p2","kind":"permission","group":"waits","status":"open","title":"Second page item","created_at":"2026-12-26T09:05:00Z","token_id":"tok_p2"}]"""
                            } else {
                                """[{"id":"tok_p1","kind":"permission","group":"waits","status":"open","title":"First page item","created_at":"2026-12-26T09:00:00Z","token_id":"tok_p1"}]"""
                            }
                            respond(
                                """{"view":"needs","needs":$serverNeedsCount,"updates_unseen":2,"next_cursor":"cur_p2","items":$page1Items}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                        }
                        path == "/v1/app/inbox/seen" -> {
                            seenBodies += (req.body as? TextContent)?.text.orEmpty()
                            respond("", HttpStatusCode.NoContent)
                        }
                        path.startsWith("/v1/app/sessions/") && path.endsWith("/messages") -> {
                            sentMessages += (req.body as? TextContent)?.text.orEmpty()
                            respond("""{"kind":"turn","turn_id":"t_1","session_id":"main/app/new","state":"accepted"}""", HttpStatusCode.Accepted, jsonHeaders)
                        }
                        else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )

        val (controller, realtime, _) = buildController(engine, InMemoryLocalStore(), ToggleCancelKeys { false })
        controller.start()
        runCurrent()

        // Unified per-session needs_you parsed from GET /v1/app/sessions
        assertEquals(2, controller.state.value.sessions.first().needsYou)

        // Open chat fetches GET /v1/app/inbox?session_id=main/app/s1
        controller.openSession("main/app/s1")
        runCurrent()
        assertTrue(sessionInboxRequests >= 1)
        assertEquals(listOf("tok_s1"), controller.state.value.activeSessionInboxItems.map { it.id })

        // Live inbox.changed frame on HubStreamSystem updates counts & screen-reader live announcement
        serverNeedsCount = 5
        controller.handleHubFrame(
            HubFrame(
                stream = "system",
                type = "inbox.changed",
                payload = buildJsonObject {
                    put("needs", 5)
                    put("updates_unseen", 1)
                },
            ),
        )
        runCurrent()
        assertEquals(5, controller.state.value.inboxNeedsBadgeCount)
        assertEquals("5 items need you", controller.state.value.inbox.liveAnnouncement)

        // Pagination appends page 2 without duplicates
        controller.openInbox(InboxTab.NEEDS_YOU)
        runCurrent()
        assertEquals(listOf("tok_p1"), controller.state.value.inbox.needsItems.map { it.id })
        controller.loadMoreInboxNeeds()
        runCurrent()
        assertEquals(listOf("tok_p1", "tok_p2"), controller.state.value.inbox.needsItems.map { it.id })

        // Live approval.settled from another device marks decided elsewhere for 4s then removes
        tokP1Settled = true
        controller.handleHubFrame(
            HubFrame(
                stream = "approval",
                type = "approval.settled",
                payload = buildJsonObject {
                    put("token_id", "tok_p1")
                    put("state", "resolved")
                    put("decision", "approved")
                    put("resolved_device_label", "MacBook Pro")
                },
            ),
        )
        runCurrent()
        assertEquals(
            "Already allowed on MacBook Pro",
            controller.state.value.inbox.cardFeedback["permission:tok_p1"]?.decidedElsewhereText,
        )
        advanceTimeBy(4_100L)
        runCurrent()
        assertFalse(controller.state.value.inbox.needsItems.any { it.id == "tok_p1" })

        // Updates seen by IDs (idempotent) and Mark all read (all_before)
        controller.selectInboxTab(InboxTab.UPDATES)
        runCurrent()
        controller.markInboxUpdatesSeen(listOf("upd_1"))
        controller.markInboxUpdatesSeen(listOf("upd_1"))
        runCurrent()
        assertEquals(1, seenBodies.size, "Duplicate seen send must be suppressed")
        assertTrue(seenBodies.first().contains("\"ids\":[\"upd_1\"]"))

        controller.markAllInboxUpdatesRead()
        runCurrent()
        assertTrue(seenBodies.last().contains("\"all_before\""))
        assertEquals(0, controller.state.value.inbox.updatesUnseen)
        assertFalse(controller.state.value.inboxHasUnseenUpdates)

        // Ask about it: opens new chat with EMPTY composer draft + attached quotation, sends about without pasting outside text
        controller.openChatAboutInboxItem(
            InboxAskAboutDraft(
                about = SendMessageAboutPayload(inboxUpdate = "upd_1"),
                title = "Morning brief",
                preview = "Rain from 2 pm",
                outside = true,
            ),
        )
        runCurrent()
        assertEquals(AppRoute.CHAT, controller.state.value.route)
        assertEquals("", controller.state.value.activeDraft, "Composer must start empty (never paste outside text)")
        assertEquals("upd_1", controller.state.value.activeAskAboutDraft?.about?.inboxUpdate)
        assertTrue(controller.state.value.activeAskAboutDraft?.outside == true)

        controller.sendMessage("Should I bring an umbrella?")
        runCurrent()
        assertEquals(1, sentMessages.size)
        val sentJson = Json.parseToJsonElement(sentMessages.first()).jsonObject
        assertEquals("Should I bring an umbrella?", sentJson["text"]!!.jsonPrimitive.content)
        assertFalse(sentJson["text"]!!.jsonPrimitive.content.contains("Rain from 2 pm"))
        assertEquals("upd_1", sentJson["about"]!!.jsonObject["inbox_update"]!!.jsonPrimitive.content)
        assertNull(controller.state.value.activeAskAboutDraft)

        // Reconnect triggers re-sync
        realtime.emitControlEventForTest(RealtimeEvent.Resumed("epoch-2", 42L))
        runCurrent()
    }

    @Test
    fun allKindActionsFullViewGuardInsteadFollowUpUnsureUnlockAndStandingRevocationWork() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val calledEndpoints = mutableListOf<Pair<String, String>>()
        val unlockRequiredOps = setOf(
            "pairing.approve",
            "goals.approve",
            "goals.cancel",
            "improve.decide",
            "workflow.proposal.approve",
            "workflow.approve",
            "sessions.rewind",
        )
        var inboxNeedsEmptyAfterUnsure = false

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    val body = (req.body as? TextContent)?.text.orEmpty()
                    calledEndpoints += path to body
                    when {
                        path == "/v1/app/sessions" -> respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/inbox" -> respond(
                            if (inboxNeedsEmptyAfterUnsure) {
                                """{"view":"needs","needs":0,"updates_unseen":0,"items":[]}"""
                            } else {
                                """{"view":"needs","needs":12,"updates_unseen":0,"items":[]}"""
                            },
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/approvals/tok_perm" -> respond(
                            """{"token_id":"tok_perm","tool_name":"shell_exec","full_arguments":"systemctl --user restart backup.timer --verbose"}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/approvals/tok_perm/resolve" -> respond(
                            """{"token_id":"tok_perm","decision":"rejected"}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/inbox/effects/eff_1/challenge" -> respond(
                            """{"nonce":"0123456789abcdef0123456789abcdef","operation_id":"inbox.effect.mark","device_id":"dev1","request_digest":"${"a".repeat(64)}","preview_digest":"${"b".repeat(64)}","expires_at":"2026-12-26T10:00:00Z"}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/inbox/effects/eff_1/mark" -> {
                            if (!body.contains("\"unlock_proof\"")) {
                                respond("""{"error":{"code":"unlock_proof_required","message":"unlock proof required"}}""", HttpStatusCode.Forbidden, jsonHeaders)
                            } else {
                                respond(
                                    """{"resolved":true,"intent_id":"eff_1","state":"failed","succeeded":false,"reason":"owner checked"}""",
                                    HttpStatusCode.OK,
                                    jsonHeaders,
                                )
                            }
                        }
                        path.endsWith("/answer") -> respond(
                            """{"clarification":{"token_id":"q_1","state":"answered"},"terminal":true}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path.endsWith("/preview") -> {
                            val opId = path.removePrefix("/v1/app/operations/").removeSuffix("/preview")
                            val needsUnlock = opId in unlockRequiredOps
                            val challengeJson = if (needsUnlock) {
                                ""","unlock_challenge":{"nonce":"0123456789abcdef0123456789abcdef","operation_id":"$opId","device_id":"dev1","request_digest":"${"a".repeat(64)}","preview_digest":"${"b".repeat(64)}","expires_at":"2026-12-26T10:00:00Z"}"""
                            } else {
                                ""
                            }
                            respond(
                                """{"operation_id":"$opId","request_digest":"${"a".repeat(64)}","preview_digest":"${"b".repeat(64)}","risk":"trust_grant","unlock_required":$needsUnlock$challengeJson}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                        }
                        path.startsWith("/v1/app/operations/reviewer.decisions") -> respond(
                            """{"kind":"operation","operation_id":"reviewer.decisions","data":{"rows":[{"id":"rd_1","tool_name":"files.read","verdict":"approve","created_at":"2026-12-25T10:00:00Z"}]}}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path.startsWith("/v1/app/operations/") -> {
                            val opId = path.removePrefix("/v1/app/operations/")
                            if (opId in unlockRequiredOps && !body.contains("\"unlock_proof\"")) {
                                respond(
                                    """{"error":{"code":"unlock_proof_required","message":"unlock proof required for $opId"}}""",
                                    HttpStatusCode.Forbidden,
                                    jsonHeaders,
                                )
                            } else {
                                respond(
                                    """{"kind":"operation","operation_id":"$opId","data":{"status":"active"}}""",
                                    HttpStatusCode.OK,
                                    jsonHeaders,
                                )
                            }
                        }
                        path.endsWith("/messages") -> respond(
                            """{"kind":"turn","turn_id":"t_instead","session_id":"main/app/sess1","state":"accepted"}""",
                            HttpStatusCode.Accepted,
                            jsonHeaders,
                        )
                        else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )

        val keys = ToggleCancelKeys { false }
        val (controller, _, _) = buildController(engine, InMemoryLocalStore(), keys)
        controller.start()
        runCurrent()

        val itemsByKind = sampleAllTwelveOpenKinds().associateBy { it.kind }

        // Controller-level FullViewRequired guard rejects approve BEFORE Show everything is loaded
        val perm = itemsByKind.getValue("permission")
        controller.resolveInboxApproval(perm, "approve")
        runCurrent()
        assertFalse(
            calledEndpoints.any { it.first == "/v1/app/approvals/tok_perm/resolve" },
            "Approval API must NOT be called before full arguments are viewed",
        )
        assertTrue(
            controller.state.value.inbox.fullArgumentsErrorByTokenId["tok_perm"]?.contains("Show everything") == true,
        )

        // Controller-level FullViewRequired guard also protects improvement approval
        val gatedImp = itemsByKind.getValue("improvement").copy(fullViewRequired = true)
        controller.approveInboxImprovement(gatedImp)
        runCurrent()
        assertFalse(calledEndpoints.any { it.first == "/v1/app/operations/improve.decide" })
        assertTrue(
            controller.state.value.inbox.fullArgumentsErrorByTokenId["imp_1"]?.contains("Show everything") == true,
        )

        // FullViewRequired: loads full arguments and unlocks Allow
        controller.loadInboxFullArguments(perm)
        runCurrent()
        assertTrue("tok_perm" in controller.state.value.inbox.fullArgumentsViewedTokenIds)
        assertTrue(controller.state.value.inbox.fullArgumentsByTokenId["tok_perm"]!!.contains("--verbose"))

        // Don't allow -> shows "Tell Aura what to do instead" follow-up bar -> sends normal message to that chat
        controller.resolveInboxApproval(perm, "reject")
        runCurrent()
        assertEquals("main/app/sess1", controller.state.value.inbox.insteadFollowUp?.sessionId)
        controller.updateInsteadFollowUpDraft("Wait until Sunday instead")
        controller.sendInsteadFollowUp()
        runCurrent()
        assertNull(controller.state.value.inbox.insteadFollowUp)
        assertTrue(calledEndpoints.any { it.first == "/v1/app/sessions/main/app/sess1/messages" && it.second.contains("Wait until Sunday instead") })

        // Unsure "No, it wasn't": hardware unlock_proof + persistent notice with "Open the chat" survives inbox.changed
        inboxNeedsEmptyAfterUnsure = true
        controller.markInboxUnsure(itemsByKind.getValue("unsure"), succeeded = false)
        runCurrent()
        val markCall = calledEndpoints.firstOrNull { it.first == "/v1/app/inbox/effects/eff_1/mark" }
        assertNotNull(markCall)
        assertTrue(markCall.second.contains("\"unlock_proof\""))
        assertTrue(markCall.second.contains("\"outcome\":\"failed\""))
        assertEquals("main/app/sess4", controller.state.value.inbox.unsureFollowUp?.sessionId)
        assertTrue(controller.state.value.inbox.unsureFollowUp?.showOpenChat == true)

        controller.handleHubFrame(
            HubFrame(
                stream = "system",
                type = "inbox.changed",
                payload = buildJsonObject {
                    put("needs", 0)
                    put("updates_unseen", 0)
                },
            ),
        )
        runCurrent()
        assertEquals(
            "main/app/sess4",
            controller.state.value.inbox.unsureFollowUp?.sessionId,
            "Post-'No, it wasn't' Open the chat notice must survive live inbox.changed refreshes",
        )
        controller.dismissUnsureFollowUp()
        assertNull(controller.state.value.inbox.unsureFollowUp)

        // Guest pairing (must execute with /preview + unlock_proof!), Question, Visitor, Team limit, Workflow, Goal, Improvement, Automation
        controller.approveInboxGuestPairing(itemsByKind.getValue("guest_pairing"), "ABCD1234")
        controller.answerInboxQuestion(
            itemsByKind.getValue("question"),
            listOf(ClarificationAnswerEntry(id = "s1", prompt = "Pick a tone", selected = listOf("Formal"))),
            null,
        )
        controller.replyInboxVisitor(itemsByKind.getValue("visitor"), "Sure, Friday works!")
        controller.releaseInboxVisitor(itemsByKind.getValue("visitor"))
        controller.allowMoreInboxTeamLimit(itemsByKind.getValue("team_limit"), 15.0)
        controller.finishInboxTeamLimit(itemsByKind.getValue("team_limit"))
        controller.approveInboxWorkflow(itemsByKind.getValue("workflow"))
        controller.approveInboxGoal(itemsByKind.getValue("goal"), null)
        controller.approveInboxImprovement(itemsByKind.getValue("improvement"))
        controller.pauseInboxAutomation(itemsByKind.getValue("automation"))
        runCurrent()

        val opPaths = calledEndpoints.map { it.first }.toSet()
        assertTrue("/v1/app/operations/pairing.approve/preview" in opPaths, "pairing.approve MUST call /preview")
        assertTrue("/v1/app/operations/pairing.approve" in opPaths)
        val pairingExec = calledEndpoints.first { it.first == "/v1/app/operations/pairing.approve" }
        assertTrue(pairingExec.second.contains("\"unlock_proof\""), "pairing.approve MUST send hardware unlock_proof")
        assertTrue("/v1/app/clarifications/q_1/answer" in opPaths)
        assertTrue("/v1/app/operations/handoff.reply" in opPaths)
        assertTrue("/v1/app/operations/handoff.release" in opPaths)
        assertTrue("/v1/app/operations/staff.extend" in opPaths)
        assertTrue("/v1/app/operations/staff.finish" in opPaths)
        assertTrue("/v1/app/operations/workflow.proposal.approve" in opPaths)
        assertTrue("/v1/app/operations/goals.approve" in opPaths)
        assertTrue("/v1/app/operations/improve.decide" in opPaths)
        assertTrue("/v1/app/operations/cron.pause" in opPaths)

        // Verify all biometric prompts used plain language (zero raw operation IDs or technical unlock wording)
        assertTrue(keys.recordedPrompts.size >= 4)
        for ((title, subtitle) in keys.recordedPrompts) {
            for (opId in unlockRequiredOps) {
                assertFalse(title.contains(opId), "Raw operation ID '$opId' leaked in promptTitle: '$title'")
            }
            assertFalse(subtitle.contains("hardware unlock proof", ignoreCase = true), "Technical subtitle leaked: '$subtitle'")
        }

        // Done tab: revoke both standing_grant and exec_allow_rule, plus toggle reviewer decisions
        controller.revokeInboxStandingRule(InboxStandingRule(id = "sg_1", kind = "standing_grant", label = "Allow Alex", revocable = true))
        controller.revokeInboxStandingRule(InboxStandingRule(id = "ex_1", kind = "exec_allow_rule", pattern = "restic snapshots", label = "restic", revocable = true))
        controller.toggleInboxReviewerDecisions()
        runCurrent()
        assertTrue(calledEndpoints.any { it.first == "/v1/app/operations/grants.revoke" && it.second.contains("sg_1") })
        assertTrue(calledEndpoints.any { it.first == "/v1/app/operations/exec.allow-revoke" && it.second.contains("restic snapshots") })
        assertEquals(1, controller.state.value.inbox.reviewerDecisions?.size)
        assertEquals("Read file", humanizeReviewerToolName(controller.state.value.inbox.reviewerDecisions!!.first().toolName))
    }

    @Test
    fun detailPreservesGitShasDigestsShellBracesFormatsLegacyJsonAndVisiblyEscapesBidiControls() {
        val gitSha = "0123456789abcdef0123456789abcdef01234567"
        val imageDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
        val cmdItem = InboxItem(
            id = "tok_sha",
            kind = "permission",
            group = "waits",
            status = "open",
            title = "Run a command?",
            summary = "git checkout $gitSha && echo {foo,bar}",
            previewLines = listOf("Image: nginx@$imageDigest"),
        )
        val cmdCopy = buildInboxVisibleCopy(cmdItem)
        assertTrue(cmdCopy.detail.contains(gitSha), "40-char git SHA must not be stripped from approval detail")
        assertTrue(cmdCopy.detail.contains("{foo,bar}"), "Shell brace arguments must not be erased")
        assertTrue(cmdCopy.moreLines.first().contains(imageDigest), "Image digest must not be stripped from preview lines")

        // Legacy JSON CardText formats into readable key-value lines
        val legacyItem = InboxItem(
            id = "tok_legacy",
            kind = "permission",
            group = "waits",
            status = "open",
            title = "Run command?",
            summary = """{"cmd":"rm -rf /tmp/x","cwd":"/app"}""",
        )
        val legacyCopy = buildInboxVisibleCopy(legacyItem)
        assertEquals("Command: rm -rf /tmp/x\nFolder: /app", legacyCopy.detail)

        // Control and bidi override characters are visibly escaped in both detail and full-view text
        val spoofing = "open \u202Egpj.exe \u200F\u001B[31mred"
        val bidiItem = InboxItem(
            id = "tok_bidi",
            kind = "permission",
            group = "waits",
            status = "open",
            title = "Open file?",
            summary = spoofing,
        )
        val bidiCopy = buildInboxVisibleCopy(bidiItem)
        assertTrue(bidiCopy.detail.contains("""\u{202e}"""), "RLO must be visibly escaped in detail: ${bidiCopy.detail}")
        assertTrue(bidiCopy.detail.contains("""\u{200f}"""), "RLM must be visibly escaped in detail: ${bidiCopy.detail}")
        assertTrue(bidiCopy.detail.contains("""\u{001b}"""), "ANSI ESC must be visibly escaped in detail: ${bidiCopy.detail}")
        assertFalse(bidiCopy.detail.contains('\u202E'))

        val fullEscaped = escapeFullViewArgumentsText(spoofing)
        assertTrue(fullEscaped.contains("""\u{202e}"""))
        assertTrue(fullEscaped.contains("""\u{200f}"""))
        assertTrue(fullEscaped.contains("""\u{001b}"""))
        assertFalse(fullEscaped.contains('\u202E'))

        // Full-view arguments must preserve 50 KB+ payloads intact through the tail without silent truncation
        val tailMarker = "TAIL_COMMAND_MARKER_RM_RF_KEEP_VISIBLE_END"
        val largeFullArgs = "a".repeat(52_000) + "\n" + tailMarker + "\u202E"
        val escapedLarge = escapeFullViewArgumentsText(largeFullArgs)
        assertTrue(escapedLarge.length > 52_000, "50 KB full arguments must not be truncated")
        assertTrue(escapedLarge.endsWith("""$tailMarker\u{202e}"""), "Tail of 50 KB full arguments must remain intact and escaped")
    }

    @Test
    fun pushDeepLinksHandleTeamGroupRealUpdateRefsAndCapabilityDenied() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val seenSent = mutableListOf<String>()

        assertEquals(
            listOf("team_limit" to "grp_42"),
            resolveInboxDeepLinkTargets("proactive_alert", "team_group:grp_42:3"),
        )
        assertEquals(
            listOf("update" to "bcst_app_1"),
            resolveInboxDeepLinkTargets("proactive_alert", "bcst_app_1"),
        )
        assertEquals(
            listOf("update" to "turn:t1"),
            resolveInboxDeepLinkTargets("turn_completed", "turn:t1"),
        )

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    val view = req.url.parameters["view"]
                    when {
                        path == "/v1/app/sessions" -> respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/inbox/team_limit/grp_42" -> respond(
                            """{"item":{"id":"grp_42","kind":"team_limit","group":"waits","status":"open","title":"Research team paused at limit","team_limit":{"group_id":"grp_42","cap_usd":5.0}},"settled":false}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/inbox/permission/tok_forbidden" -> respond(
                            """{"error":{"code":"capability_denied","message":"approvals required"}}""",
                            HttpStatusCode.Forbidden,
                            jsonHeaders,
                        )
                        path.startsWith("/v1/app/inbox/update/") -> respond(
                            """{"error":{"code":"not_found","message":"use update id"}}""",
                            HttpStatusCode.NotFound,
                            jsonHeaders,
                        )
                        path == "/v1/app/inbox" && view == "updates" -> respond(
                            """{
                                "view":"updates","needs":0,"updates_unseen":5,
                                "items":[
                                    {"id":"upd_rand_1","kind":"update","group":"update","status":"open","title":"Morning brief","update":{"kind":"brief","ref":"bcst_app_1","text":"Rain today","unseen":true}},
                                    {"id":"upd_rand_2","kind":"update","group":"update","status":"open","title":"Turn finished","update":{"kind":"long_job","ref":"turn:t1","text":"Done","unseen":true}},
                                    {"id":"upd_rand_3","kind":"update","group":"update","status":"open","title":"Goal finished","update":{"kind":"goal_done","ref":"goal:g1","text":"Goal complete","unseen":true}},
                                    {"id":"upd_rand_4","kind":"update","group":"update","status":"open","title":"Improvement ready","update":{"kind":"improve_ready","ref":"improve:p1","text":"Ready","unseen":true}},
                                    {"id":"upd_rand_5","kind":"update","group":"update","status":"open","title":"Update installed","update":{"kind":"selfupdate","ref":"selfupdate:v2.0.0","text":"Updated","unseen":true}}
                                ]
                            }""".trimIndent(),
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/inbox/seen" -> {
                            seenSent += (req.body as? TextContent)?.text.orEmpty()
                            respond("", HttpStatusCode.NoContent)
                        }
                        else -> respond("""{"view":"needs","needs":0,"updates_unseen":0,"items":[]}""", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )

        val (controller, _, _) = buildController(engine, InMemoryLocalStore(), ToggleCancelKeys { false })
        controller.start()
        runCurrent()

        // team_group:<groupID>:<round> proactive_alert opens team_limit single item (NOT Updates)
        controller.handleDeepLink("proactive_alert", "team_group:grp_42:3")
        runCurrent()
        assertEquals(AppRoute.INBOX, controller.state.value.route)
        assertEquals("team_limit", controller.state.value.inbox.singleItem?.item?.kind)
        assertEquals("grp_42", controller.state.value.inbox.singleItem?.item?.id)

        // All real server update push RefIDs resolve via update.ref lookup when GET /inbox/update/{ref} returns 404
        val realRefs = listOf(
            "proactive_alert" to ("bcst_app_1" to "upd_rand_1"),
            "turn_completed" to ("turn:t1" to "upd_rand_2"),
            "proactive_alert" to ("goal:g1" to "upd_rand_3"),
            "proactive_alert" to ("improve:p1" to "upd_rand_4"),
            "proactive_alert" to ("selfupdate:v2.0.0" to "upd_rand_5"),
        )
        for ((eventType, pair) in realRefs) {
            val (refId, expectedUpdateId) = pair
            controller.handleDeepLink(eventType, refId)
            runCurrent()
            assertEquals(expectedUpdateId, controller.state.value.inbox.singleItem?.item?.id, "Failed resolving $refId")
            assertTrue(seenSent.any { it.contains(expectedUpdateId) }, "Expected auto-seen for $expectedUpdateId")
        }

        // Unmatched update RefID opens Updates tab gracefully instead of notFound dead-end
        controller.handleDeepLink("proactive_alert", "bcst_missing_old")
        runCurrent()
        assertEquals(AppRoute.INBOX, controller.state.value.route)
        assertEquals(InboxTab.UPDATES, controller.state.value.inboxTab)
        assertNull(controller.state.value.inbox.singleItem)

        // 403 capability_denied opens read-only Inbox state ("Decide this on your computer"), NOT load error
        controller.handleDeepLink("approval", "permission:tok_forbidden")
        runCurrent()
        assertEquals(AppRoute.INBOX, controller.state.value.route)
        assertTrue(controller.state.value.inbox.noApprovalsPermission)
        assertNull(controller.state.value.inbox.singleItem)
    }

    @Test
    fun liveExpiredApprovalClarificationSettledFocusProgressionPreviewPrefetchAndCardStateEquality() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val previewDownloads = mutableListOf<String>()
        val pngStub = byteArrayOf(0x89.toByte(), 0x50, 0x4E, 0x47)
        val openIds = mutableSetOf("tok_exp", "q_live", "q_exp")

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    when {
                        path == "/v1/app/sessions" -> respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/approvals" -> respond(
                            """{"approvals":[{"token_id":"tok_exp","tool_name":"desktop.click","state":"pending","preview_artifact_id":"art_screen_1"}]}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                        path == "/v1/app/attachments/art_screen_1" -> {
                            previewDownloads += "art_screen_1"
                            respond(
                                content = pngStub,
                                status = HttpStatusCode.OK,
                                headers = headersOf(HttpHeaders.ContentType, ContentType.Image.PNG.toString()),
                            )
                        }
                        path == "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                        path == "/v1/app/inbox" -> {
                            val items = buildList {
                                if ("tok_exp" in openIds) add("""{"id":"tok_exp","kind":"permission","group":"waits","status":"open","title":"Click Send?","session_id":"main/app/s1","token_id":"tok_exp"}""")
                                if ("q_live" in openIds) add("""{"id":"q_live","kind":"question","group":"waits","status":"open","title":"Which branch?","token_id":"q_live","question":{"kind":"turn","token_id":"q_live","prompt":"Which branch?"}}""")
                                if ("q_exp" in openIds) add("""{"id":"q_exp","kind":"question","group":"waits","status":"open","title":"Confirm tag?","token_id":"q_exp","question":{"kind":"turn","token_id":"q_exp","prompt":"Confirm tag?"}}""")
                            }.joinToString(",")
                            respond(
                                """{"view":"needs","needs":${openIds.size},"updates_unseen":0,"items":[$items]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                        }
                        path == "/v1/app/approvals/tok_exp/resolve" -> {
                            openIds.remove("tok_exp")
                            respond("""{"token_id":"tok_exp","decision":"rejected"}""", HttpStatusCode.OK, jsonHeaders)
                        }
                        path == "/v1/app/clarifications/q_exp/answer" -> {
                            openIds.remove("q_exp")
                            respond("""{"clarification":{"token_id":"q_exp","state":"answered"},"terminal":true}""", HttpStatusCode.OK, jsonHeaders)
                        }
                        else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )

        val (controller, _, _) = buildController(engine, InMemoryLocalStore(), ToggleCancelKeys { false })
        controller.start()
        runCurrent()

        // Screen-control preview_artifact_id downloaded automatically
        assertTrue("art_screen_1" in previewDownloads)
        assertTrue(controller.state.value.attachmentPreviews["art_screen_1"]?.contentEquals(pngStub) == true)

        controller.openInbox(InboxTab.NEEDS_YOU)
        runCurrent()

        // Live approval.settled with state="expired" -> timedOut == true (NOT "Already allowed on another device")
        controller.handleHubFrame(
            HubFrame(
                stream = "approval",
                type = "approval.settled",
                payload = buildJsonObject {
                    put("token_id", "tok_exp")
                    put("state", "expired")
                },
            ),
        )
        runCurrent()
        val expFb = controller.state.value.inbox.cardFeedback["permission:tok_exp"]
        assertTrue(expFb?.timedOut == true)
        assertNull(expFb?.decidedElsewhereText)

        // Live clarification.settled with state="expired" -> timedOut == true on open question card
        controller.handleHubFrame(
            HubFrame(
                stream = "approval",
                type = "clarification.settled",
                payload = buildJsonObject {
                    put("token_id", "q_exp")
                    put("state", "expired")
                },
            ),
        )
        runCurrent()
        assertTrue(controller.state.value.inbox.cardFeedback["question:q_exp"]?.timedOut == true)

        // Live clarification.settled with state="answered" -> shows "Already answered on iPad" for 4s, then removes & updates focus target
        openIds.remove("q_live")
        controller.handleHubFrame(
            HubFrame(
                stream = "approval",
                type = "clarification.settled",
                payload = buildJsonObject {
                    put("token_id", "q_live")
                    put("state", "answered")
                    put("resolved_device_label", "iPad")
                },
            ),
        )
        runCurrent()
        assertEquals(
            "Already answered on iPad",
            controller.state.value.inbox.cardFeedback["question:q_live"]?.decidedElsewhereText,
        )
        advanceTimeBy(4_100L)
        runCurrent()
        assertEquals("permission:tok_exp", controller.state.value.inbox.pendingFocusTargetKey)
        controller.consumeInboxFocusTarget()
        assertNull(controller.state.value.inbox.pendingFocusTargetKey)

        // Resolve remaining items and verify focus target transitions to next item and then EMPTY_FOCUS_TARGET_KEY
        val remainingFirst = controller.state.value.inbox.needsItems.first { it.id == "tok_exp" }
        controller.resolveInboxApproval(remainingFirst, "reject")
        runCurrent()
        assertEquals("question:q_exp", controller.state.value.inbox.pendingFocusTargetKey)
        val lastItem = controller.state.value.inbox.needsItems.first { it.id == "q_exp" }
        controller.answerInboxQuestion(lastItem, null, "v1.2.3")
        runCurrent()
        assertEquals(InboxCopy.EMPTY_FOCUS_TARGET_KEY, controller.state.value.inbox.pendingFocusTargetKey)

        // Chat question deduplication hides clarifications already shown as session inbox items
        val deduped = filterDeduplicatedSessionClarifications(
            clarifications = listOf(
                ClarificationView(tokenId = "q_live", sessionId = "main/app/s1", state = "pending"),
                ClarificationView(tokenId = "q_other", sessionId = "main/app/s1", state = "pending"),
            ),
            activeSessionId = "main/app/s1",
            sessionInboxItems = listOf(
                InboxItem(id = "q_live", kind = "question", tokenId = "q_live", sessionId = "main/app/s1"),
            ),
        )
        assertEquals(listOf("q_other"), deduped.map { it.tokenId })

        // InboxItemCardState implements structural equals/hashCode for ByteArray previewImageBytes
        val sampleItem = InboxItem(id = "tok_eq", kind = "permission", title = "Click?")
        val s1 = InboxItemCardState(item = sampleItem, previewImageBytes = byteArrayOf(1, 2, 3))
        val s2 = InboxItemCardState(item = sampleItem, previewImageBytes = byteArrayOf(1, 2, 3))
        val s3 = InboxItemCardState(item = sampleItem, previewImageBytes = byteArrayOf(4, 5, 6))
        assertEquals(s1, s2)
        assertEquals(s1.hashCode(), s2.hashCode())
        assertFalse(s1 == s3)
    }

    private fun TestScope.buildController(
        engine: MockEngine,
        local: InMemoryLocalStore,
        keys: HardwareKeyStore,
        capabilities: List<String> = listOf("chat", "approvals", "notifications"),
    ): Triple<AuraAppController, AuraRealtimeClient, InMemoryCredStore> {
        val creds = InMemoryCredStore(
            PairedDeviceState(
                baseUrl = "https://aura.example.com",
                serverFingerprint = "sha256:" + "a".repeat(64),
                deviceId = "dev1",
                credential = "aura_dev_1",
                deviceName = "Pixel 9",
                publicKeyAlg = "ecdsa_p256",
                capabilities = capabilities,
            ),
        )
        val api = AuraApiClient(engine)
        val realtime = AuraRealtimeClient(api.httpClient)
        val ops = OperationCoordinator(api, keys, creds, local) { 1_798_278_000_000L }
        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = realtime,
            localStore = local,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, keys, creds),
            outboxCoordinator = OutboxCoordinator(api, local, creds) { 1_798_278_000_000L },
            approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
            revocationCoordinator = RevocationCoordinator(realtime, local, creds, keys),
            operationCoordinator = ops,
            nowMs = { 1_798_278_000_000L },
        )
        return Triple(controller, realtime, creds)
    }

    private class ToggleCancelKeys(private val shouldCancel: () -> Boolean) : HardwareKeyStore {
        val recordedPrompts = mutableListOf<Pair<String, String>>()
        override suspend fun ensureUnlockKeyPair() = DevicePublicKey("ecdsa_p256", "BA==")
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature {
            recordedPrompts += promptTitle to promptSubtitle
            if (shouldCancel()) throw BiometricCancelledException("cancelled")
            return UnlockSignature("asn1_der", "c2ln==")
        }
        override suspend fun deleteUnlockKey() = Unit
    }

    private class InMemoryCredStore(initial: PairedDeviceState) : SecureCredentialStore {
        private var current: PairedDeviceState? = initial
        override suspend fun load(): PairedDeviceState? = current
        override suspend fun save(state: PairedDeviceState) { current = state }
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
        override suspend fun wipeAll() { current = null }
    }

    private class InMemoryLocalStore : AuraLocalStore {
        private val sessions = mutableListOf<SessionSummary>()
        private val events = mutableMapOf<String, List<TurnEvent>>()
        private val approvals = mutableListOf<ApprovalCardView>()
        private val clarifications = mutableListOf<ClarificationView>()
        private val outbox = mutableListOf<OutboxMessage>()
        private val inboxSnapshots = mutableMapOf<String, InboxCachedSnapshot>()

        override suspend fun upsertSessions(sessions: List<SessionSummary>) {
            this.sessions.clear()
            this.sessions.addAll(sessions)
        }
        override suspend fun listSessions(): List<SessionSummary> = sessions.toList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) { this.events[sessionId] = events }
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = events[sessionId].orEmpty()
        override suspend fun latestEventSequence(sessionId: String): Long = 0L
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
        override suspend fun enqueueOutbox(message: OutboxMessage) { outbox.add(message) }
        override suspend fun listPendingOutbox(): List<OutboxMessage> =
            outbox.filter { it.state == OutboxState.QUEUED || it.state == OutboxState.SENDING }
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> =
            outbox.filter { it.sessionId == sessionId && it.state != OutboxState.SENT }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {
            val idx = outbox.indexOfFirst { it.idempotencyKey == idempotencyKey }
            if (idx >= 0) outbox[idx] = outbox[idx].copy(state = state, attempts = attempts, lastError = lastError)
        }
        override suspend fun deleteOutbox(idempotencyKey: String) {
            outbox.removeAll { it.idempotencyKey == idempotencyKey }
        }
        override suspend fun saveInboxSnapshot(view: String, snapshot: InboxCachedSnapshot) {
            inboxSnapshots[view] = snapshot
        }
        override suspend fun loadInboxSnapshot(view: String): InboxCachedSnapshot? = inboxSnapshots[view]
        override suspend fun wipeAll() {
            sessions.clear()
            events.clear()
            approvals.clear()
            clarifications.clear()
            outbox.clear()
            inboxSnapshots.clear()
        }
    }
}
