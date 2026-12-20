package dev.aura.mobile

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
import dev.aura.mobile.protocol.CatalogCommand
import dev.aura.mobile.protocol.CatalogOperation
import dev.aura.mobile.protocol.CatalogOperationGroup
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.CommandCatalog
import dev.aura.mobile.protocol.CommandCatalogSnapshot
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.OperationDataParser
import dev.aura.mobile.protocol.OperationExecuteOutcome
import dev.aura.mobile.protocol.OperationPreviewStaleException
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
import dev.aura.mobile.ui.state.ChatTimelineItem
import dev.aura.mobile.ui.state.SlashCommandEngine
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
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class SlashCommandsAndOperationsTest {

    private fun testPairedState() = PairedDeviceState(
        baseUrl = "https://aura.example.com",
        serverFingerprint = "sha256:${"a".repeat(64)}",
        deviceId = "dev_test_001",
        credential = "aura_dev_secret",
        deviceName = "Pixel Test",
        publicKeyAlg = "ecdsa_p256",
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
        var signCount = 0
        var lastSignedMessage: ByteArray? = null
        override suspend fun ensureUnlockKeyPair() = DevicePublicKey("ecdsa_p256", "dGVzdA==")
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature {
            signCount++
            lastSignedMessage = canonicalMessage
            return UnlockSignature(sigFormat = "asn1_der", signatureB64 = "c2lnbmF0dXJl")
        }
        override suspend fun deleteUnlockKey() = Unit
    }

    private class FakeLocalStore : AuraLocalStore {
        val outboxItems = mutableListOf<OutboxMessage>()
        val eventsBySession = mutableMapOf<String, LinkedHashMap<Long, TurnEvent>>()
        var catalogSnapshot: CommandCatalogSnapshot? = null

        override suspend fun upsertSessions(sessions: List<SessionSummary>) = Unit
        override suspend fun listSessions(): List<SessionSummary> = emptyList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) {
            val map = eventsBySession.getOrPut(sessionId) { LinkedHashMap() }
            for (ev in events) {
                map[ev.sequence] = ev
            }
        }
        override suspend fun listEvents(sessionId: String): List<TurnEvent> =
            eventsBySession[sessionId]?.values?.sortedBy { it.sequence }.orEmpty()
        override suspend fun latestEventSequence(sessionId: String): Long =
            eventsBySession[sessionId]?.keys?.maxOrNull() ?: 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) = Unit
        override suspend fun upsertApproval(approval: ApprovalCardView) = Unit
        override suspend fun listApprovals(): List<ApprovalCardView> = emptyList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) = Unit
        override suspend fun upsertClarification(clarification: ClarificationView) = Unit
        override suspend fun listClarifications(): List<ClarificationView> = emptyList()
        override suspend fun enqueueOutbox(message: OutboxMessage) {
            outboxItems.removeAll { it.idempotencyKey == message.idempotencyKey }
            outboxItems.add(message)
        }
        override suspend fun listPendingOutbox(): List<OutboxMessage> =
            outboxItems.filter { it.state == OutboxState.QUEUED || it.state == OutboxState.SENDING }
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> =
            outboxItems.filter { it.sessionId == sessionId && it.state != OutboxState.SENT }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {
            val idx = outboxItems.indexOfFirst { it.idempotencyKey == idempotencyKey }
            if (idx >= 0) {
                outboxItems[idx] = outboxItems[idx].copy(state = state, attempts = attempts, lastError = lastError)
            }
        }
        override suspend fun deleteOutbox(idempotencyKey: String) {
            outboxItems.removeAll { it.idempotencyKey == idempotencyKey }
        }
        override suspend fun saveCommandCatalog(snapshot: CommandCatalogSnapshot) {
            catalogSnapshot = snapshot
        }
        override suspend fun loadCommandCatalog(): CommandCatalogSnapshot? = catalogSnapshot
        override suspend fun wipeAll() {
            outboxItems.clear()
            catalogSnapshot = null
        }
    }

    @Test
    fun buildOperationUnlockMessageMatchesGoCanonicalLayoutAndIsDomainSeparated() {
        val reqDigest = "1".repeat(64)
        val prevDigest = "2".repeat(64)
        val nonce = "n".repeat(32)

        val opBytes = AuraCrypto.buildOperationUnlockMessage(
            operationId = "mcp.trust.approve",
            deviceId = "dev_test_001",
            requestDigest = reqDigest,
            previewDigest = prevDigest,
            nonce = nonce,
        )
        val expected = "aura-operation-unlock-v1\u0000mcp.trust.approve\u0000dev_test_001\u0000$reqDigest\u0000$prevDigest\u0000$nonce"
            .encodeToByteArray()
        assertArrayEquals(expected, opBytes)

        val approvalBytes = AuraCrypto.buildApprovalUnlockMessage(
            tokenId = "mcp.trust.approve",
            deviceId = "dev_test_001",
            argumentsDigest = reqDigest,
            previewDigest = prevDigest,
            nonce = nonce,
            action = "approve",
        )
        assertFalse(opBytes.contentEquals(approvalBytes))
    }

    @Test
    fun commandCatalogCachesEtagAndPreservesCacheOn304() = runTest {
        var callCount = 0
        var lastIfNoneMatch: String? = null
        val engine = MockEngine { req ->
            callCount++
            lastIfNoneMatch = req.headers[HttpHeaders.IfNoneMatch]
            if (callCount == 1) {
                respond(
                    content = """{"commands":[{"name":"help","usage":"/help","summary":"Show commands","turn_starting":false}],"groups":[{"name":"mcp","summary":"MCP servers","operations":[{"id":"mcp.list","verb":"list","command":"/mcp list","usage":"/mcp list","summary":"List MCP servers","risk":"read","unlock_required":false}]}]}""",
                    status = HttpStatusCode.OK,
                    headers = headersOf(
                        HttpHeaders.ContentType to listOf(ContentType.Application.Json.toString()),
                        HttpHeaders.ETag to listOf("\"sha256:abc123\""),
                    ),
                )
            } else {
                respond(
                    content = "",
                    status = HttpStatusCode.NotModified,
                    headers = headersOf(HttpHeaders.ETag, "\"sha256:abc123\""),
                )
            }
        }
        val api = AuraApiClient(engine)
        val store = FakeLocalStore()
        val creds = FakeCredStore(testPairedState())
        val ops = OperationCoordinator(api, FakeHardwareKeyStore(), creds, store) { 1_000L }

        val first = ops.refreshCommandCatalog()
        assertNotNull(first)
        assertEquals(1, first!!.commands.size)
        assertEquals("\"sha256:abc123\"", store.catalogSnapshot?.etag)

        val second = ops.refreshCommandCatalog()
        assertEquals("\"sha256:abc123\"", lastIfNoneMatch)
        assertEquals(first, second)
    }

    @Test
    fun slashAutocompleteFiltersQuickActionsAndOperationGroups() {
        val catalog = CommandCatalog(
            commands = listOf(
                CatalogCommand(name = "help", usage = "/help", summary = "List available commands"),
                CatalogCommand(name = "fast", usage = "/fast <message>", summary = "Fast reply", turnStarting = true),
            ),
            groups = listOf(
                CatalogOperationGroup(
                    name = "mcp",
                    summary = "MCP server trust",
                    operations = listOf(
                        CatalogOperation(
                            id = "mcp.trust.approve",
                            verb = "trust approve",
                            command = "/mcp trust approve",
                            usage = "/mcp trust approve <name>",
                            summary = "Approve MCP server trust",
                            risk = "trust_grant",
                            unlockRequired = true,
                        ),
                    ),
                ),
            ),
        )

        val all = SlashCommandEngine.filterSuggestions("/", catalog)
        assertEquals(2, all.size)
        assertEquals("Quick Actions", all[0].title)
        assertEquals("Operation Groups", all[1].title)

        val filtered = SlashCommandEngine.filterSuggestions("/mcp trust", catalog)
        assertEquals(1, filtered.size)
        assertEquals("op:mcp.trust.approve", filtered[0].items[0].id)
        assertTrue(filtered[0].items[0].unlockRequired)
    }

    @Test
    fun operationParsersDecodeRealGoJsonShapesWithoutScrapingLines() {
        val skills = OperationDataParser.parseSkills(
            AuraWireJson.parseToJsonElement("""{"rows":[{"id":"sk_1","name":"code-review","state":"active","digest":"abc123","origin":"workspace"}]}"""),
        )
        assertEquals(1, skills.size)
        assertEquals("sk_1", skills[0].id)
        assertEquals("code-review", skills[0].name)

        val handoffs = OperationDataParser.parseHandoffs(
            AuraWireJson.parseToJsonElement("""{"rows":[{"session":"main/telegram:42","principal":"guest-1","persona":"main","opened":"2026-12-19T10:00:00Z","reason":"Need owner input"}]}"""),
        )
        assertEquals(1, handoffs.size)
        assertEquals("main/telegram:42", handoffs[0].id)
        assertEquals("main/telegram:42", handoffs[0].sessionId)
        assertEquals("guest-1", handoffs[0].principal)
        assertEquals("Need owner input", handoffs[0].summary)

        val runs = OperationDataParser.parseWorkflowRuns(
            AuraWireJson.parseToJsonElement("""{"rows":[{"id":"run_1","definition":"deploy","goal":"Ship v2","status":"waiting_approval"}]}"""),
        )
        assertEquals(1, runs.size)
        assertEquals("deploy", runs[0].workflowName)
        assertEquals("Ship v2", runs[0].summary)
        assertTrue(runs[0].waitingApproval)

        val stepId = OperationDataParser.parseWaitingWorkflowStep(
            AuraWireJson.parseToJsonElement("""{"steps":[{"id":"build","status":"succeeded"},{"id":"gate-prod","status":"waiting_approval"}]}"""),
        )
        assertEquals("gate-prod", stepId)

        val proposals = OperationDataParser.parseWorkflowProposals(
            AuraWireJson.parseToJsonElement("""{"rows":[{"id":"prop_1","name":"nightly-audit","goal":"Run nightly audit","status":"pending","created":"2026-12-19T09:00:00Z"}]}"""),
        )
        assertEquals(1, proposals.size)
        assertEquals("Run nightly audit", proposals[0].summary)
        assertEquals("2026-12-19T09:00:00Z", proposals[0].createdAt)

        val jobs = OperationDataParser.parseCronJobs(
            AuraWireJson.parseToJsonElement("""{"rows":[{"id":"job_1","name":"briefing","schedule":"0 8 * * *","timezone":"UTC","state":"active","tainted":true,"next_fire":"2026-12-20T08:00:00Z"}]}"""),
        )
        assertEquals(1, jobs.size)
        assertTrue(jobs[0].tainted)
        assertEquals("2026-12-20T08:00:00Z", jobs[0].nextRunAt)

        val cronRuns = OperationDataParser.parseCronRuns(
            AuraWireJson.parseToJsonElement("""{"rows":[{"id":"cr_1","job_id":"job_1","status":"succeeded","scheduled_for":"2026-12-19T08:00:00Z"}]}"""),
        )
        assertEquals(1, cronRuns.size)
        assertEquals("2026-12-19T08:00:00Z", cronRuns[0].startedAt)

        val memories = OperationDataParser.parseMemoryEntries(
            AuraWireJson.parseToJsonElement("""{"rows":[{"id":"mem_1","kind":"preference","content":"Prefers concise summaries","session":"main/app/abc","agent":"main"}]}"""),
        )
        assertEquals(1, memories.size)
        assertEquals("main/app/abc", memories[0].source)

        val facts = OperationDataParser.parseProfileFacts(
            AuraWireJson.parseToJsonElement("""{"rows":[{"id":"f1","key":"timezone","value":"UTC","status":"candidate","conflict":false},{"id":"f2","key":"editor","value":"neovim","status":"conflict","conflict":true}]}"""),
        )
        assertEquals(2, facts.size)
        assertTrue(facts[0].conflict)

        val plugins = OperationDataParser.parsePlugins(
            AuraWireJson.parseToJsonElement("""{"rows":[{"id":"jira-plugin","name":"Jira Sync","version":"1.2.0","approved_version":"1.1.0","digest_prefix":"abcdef123456","state":"quarantined"},{"id":"slack-plugin","name":"Slack","version":"2.0.0","digest_prefix":"112233445566","state":"active"}]}"""),
        )
        assertEquals(2, plugins.size)
        assertEquals("jira-plugin", plugins[0].id)
        assertEquals("Jira Sync", plugins[0].name)
        assertEquals("abcdef123456", plugins[0].digestPrefix)
        assertTrue(plugins[0].pendingApproval)
        assertFalse(plugins[0].enabled)
        assertFalse(plugins[1].pendingApproval)
        assertTrue(plugins[1].enabled)

        val mcp = OperationDataParser.parseMcpServers(
            AuraWireJson.parseToJsonElement("""{"rows":[{"server":"github","transport":"stdio","trust":"untrusted","digest_prefix":"abcdef123456","tools":"list_issues,create_pr"}]}"""),
        )
        assertEquals(1, mcp.size)
        assertEquals("github", mcp[0].name)
        assertEquals("abcdef123456", mcp[0].digestPrefix)
        assertEquals(2, mcp[0].pinnedToolCount)
    }

    @Test
    fun expiredOperationChallengeReissuesFreshChallengeBeforeSigning() = runTest {
        val reqDigest = "d".repeat(64)
        val prevDigest = "e".repeat(64)
        val expiredNonce = "1".repeat(32)
        val freshNonce = "9".repeat(32)
        var challengeCalls = 0
        var executedBody = ""

        val engine = MockEngine { req ->
            when (req.url.encodedPath) {
                "/v1/app/operations/mcp.trust.approve/preview" -> respond(
                    content = """{"operation_id":"mcp.trust.approve","request_digest":"$reqDigest","preview_digest":"$prevDigest","lines":["Approve github"],"unlock_required":true,"risk":"trust_grant","summary":"Approve MCP","input":{"server":"github"},"unlock_challenge":{"nonce":"$expiredNonce","operation_id":"mcp.trust.approve","device_id":"dev_test_001","request_digest":"$reqDigest","preview_digest":"$prevDigest","expires_at":"2026-12-19T12:00:00Z"}}""",
                    status = HttpStatusCode.OK,
                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
                "/v1/app/operations/mcp.trust.approve/challenge" -> {
                    challengeCalls++
                    respond(
                        content = """{"nonce":"$freshNonce","operation_id":"mcp.trust.approve","device_id":"dev_test_001","request_digest":"$reqDigest","preview_digest":"$prevDigest","expires_at":"2026-12-19T12:05:00Z"}""",
                        status = HttpStatusCode.OK,
                        headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                    )
                }
                "/v1/app/operations/mcp.trust.approve" -> {
                    executedBody = (req.body as? TextContent)?.text.orEmpty()
                    respond(
                        content = """{"kind":"operation","operation_id":"mcp.trust.approve","data":{"trusted":true},"lines":["Trusted"],"untrusted_output":false,"request_digest":"$reqDigest","performed":true}""",
                        status = HttpStatusCode.OK,
                        headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                    )
                }
                else -> respond("not found", HttpStatusCode.NotFound)
            }
        }

        val api = AuraApiClient(engine)
        val hw = FakeHardwareKeyStore()
        val creds = FakeCredStore(testPairedState())
        val store = FakeLocalStore()
        val afterExpiryMs = 1_797_681_660_000L
        val ops = OperationCoordinator(api, hw, creds, store) { afterExpiryMs }

        val preview = ops.preview("mcp.trust.approve", buildJsonObject { put("server", "github") })
        val outcome = ops.confirmAndExecute(preview)
        assertTrue(outcome is OperationExecuteOutcome.Completed)
        assertEquals(1, challengeCalls)
        assertTrue(executedBody.contains(freshNonce))
    }

    @Test
    fun highRiskOperationSignsUnlockProofAndHandles409PreviewStaleWithoutAutoResigning() = runTest {
        val reqDigest = "a".repeat(64)
        val staleDigest = "b".repeat(64)
        val freshDigest = "c".repeat(64)
        val nonce1 = "1".repeat(32)
        val nonce2 = "2".repeat(32)
        var executeAttempt = 0

        val engine = MockEngine { req ->
            when (req.url.encodedPath) {
                "/v1/app/operations/mcp.trust.approve/preview" -> respond(
                    content = """{"operation_id":"mcp.trust.approve","request_digest":"$reqDigest","preview_digest":"$staleDigest","lines":["Approve github MCP"],"unlock_required":true,"risk":"trust_grant","summary":"Approve MCP trust","input":{"name":"github"},"unlock_challenge":{"nonce":"$nonce1","operation_id":"mcp.trust.approve","device_id":"dev_test_001","request_digest":"$reqDigest","preview_digest":"$staleDigest","expires_at":"2026-12-19T12:01:00Z"}}""",
                    status = HttpStatusCode.OK,
                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
                "/v1/app/operations/mcp.trust.approve" -> {
                    executeAttempt++
                    if (executeAttempt == 1) {
                        respond(
                            content = """{"error":{"code":"preview_stale","message":"Preview changed; review again"},"preview":{"operation_id":"mcp.trust.approve","request_digest":"$reqDigest","preview_digest":"$freshDigest","lines":["Approve github MCP (v2)"],"unlock_required":true,"risk":"trust_grant","summary":"Approve MCP trust","input":{"name":"github"},"unlock_challenge":{"nonce":"$nonce2","operation_id":"mcp.trust.approve","device_id":"dev_test_001","request_digest":"$reqDigest","preview_digest":"$freshDigest","expires_at":"2026-12-19T12:02:00Z"}}}""",
                            status = HttpStatusCode.Conflict,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                    } else {
                        respond(
                            content = """{"kind":"operation","operation_id":"mcp.trust.approve","data":{"trusted":true},"lines":["Trusted github"],"untrusted_output":false,"request_digest":"$reqDigest","performed":true}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                    }
                }
                else -> respond("not found", HttpStatusCode.NotFound)
            }
        }

        val api = AuraApiClient(engine)
        val hw = FakeHardwareKeyStore()
        val creds = FakeCredStore(testPairedState())
        val store = FakeLocalStore()
        val ops = OperationCoordinator(api, hw, creds, store)

        val preview = ops.preview("mcp.trust.approve", buildJsonObject { put("name", "github") })
        var caughtStale: OperationPreviewStaleException? = null
        try {
            ops.confirmAndExecute(preview)
        } catch (e: OperationPreviewStaleException) {
            caughtStale = e
        }
        assertNotNull(caughtStale)
        assertEquals(1, hw.signCount)
        assertEquals(freshDigest, caughtStale!!.refreshedPreview.previewDigest)

        val outcome = ops.confirmAndExecute(caughtStale.refreshedPreview)
        assertEquals(2, hw.signCount)
        assertTrue(outcome is OperationExecuteOutcome.Completed)
    }

    @Test
    fun controllerHandlesSlashCommandOutcomesWsFramesAndOutboxSkillAndTier() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val sentBodies = mutableListOf<String>()
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val bodyText = (req.body as? TextContent)?.text.orEmpty()
                    if (req.url.encodedPath == "/v1/app/commands") {
                        respond(
                            """{"commands":[{"name":"help","usage":"/help","summary":"Help"},{"name":"new","usage":"/new","summary":"New"},{"name":"status","usage":"/status","summary":"Status"}],"groups":[]}""",
                            HttpStatusCode.OK,
                            headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                    } else if (req.url.encodedPath.endsWith("/messages")) {
                        sentBodies.add(bodyText)
                        when {
                            bodyText.contains("/help") -> respond(
                                content = """{"kind":"command","command_id":"cmd_1","session_id":"main/app/sess1","command":"help","lines":["/help - show help"],"diagnostic":false}""",
                                status = HttpStatusCode.OK,
                                headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                            )
                            bodyText.contains("/new") -> respond(
                                content = """{"kind":"command","command_id":"cmd_2","session_id":"main/app/sess1","command":"new","lines":["Started new session"],"switch_session_id":"main/app/sess2","diagnostic":false}""",
                                status = HttpStatusCode.OK,
                                headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                            )
                            bodyText.contains("/status") -> respond(
                                content = """{"kind":"command_async","command_id":"cmd_3","session_id":"main/app/sess2","command":"status","lines":[]}""",
                                status = HttpStatusCode.Accepted,
                                headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                            )
                            else -> respond(
                                content = """{"kind":"turn","turn_id":"t_1","session_id":"main/app/sess2","state":"accepted","skill_name":"review","tier_hint":"deep"}""",
                                status = HttpStatusCode.Accepted,
                                headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                            )
                        }
                    } else {
                        respond(
                            """{"sessions":[],"events":[],"approvals":[],"clarifications":[]}""",
                            HttpStatusCode.OK,
                            headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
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

        controller.ensureStarted()
        runCurrent()
        controller.openSession(SessionSummary(id = "main/app/sess1", origin = "app"))
        runCurrent()

        controller.sendMessage("/help")
        runCurrent()
        assertEquals(1, controller.state.value.activeCommandEntries.size)
        assertEquals("cmd_1", controller.state.value.activeCommandEntries[0].commandId)
        assertFalse(controller.state.value.turnRunning)

        controller.sendMessage("/new")
        runCurrent()
        assertEquals("main/app/sess2", controller.state.value.activeSessionId)

        controller.sendMessage("/status")
        runCurrent()
        val asyncEntry = controller.state.value.activeCommandEntries.first { it.commandId == "cmd_3" }
        assertTrue(asyncEntry.inProgress)

        controller.handleHubFrame(
            HubFrame(
                stream = "chat",
                type = "command.progress",
                sessionId = "main/app/sess2",
                payload = AuraWireJson.parseToJsonElement("""{"command_id":"cmd_3","session_id":"main/app/sess2","command":"status","message":"Checking providers..."}"""),
            ),
        )
        assertEquals("Checking providers...", controller.state.value.activeCommandEntries.first { it.commandId == "cmd_3" }.progressMessage)

        controller.handleHubFrame(
            HubFrame(
                stream = "chat",
                type = "command.result",
                sessionId = "main/app/sess2",
                payload = AuraWireJson.parseToJsonElement("""{"command_id":"cmd_3","session_id":"main/app/sess2","command":"status","lines":["All healthy"],"diagnostic":false}"""),
            ),
        )
        val finished = controller.state.value.activeCommandEntries.first { it.commandId == "cmd_3" }
        assertFalse(finished.inProgress)
        assertEquals(listOf("All healthy"), finished.lines)

        controller.setTierHint("deep")
        controller.selectSkill("review")
        controller.sendMessage("check this patch")
        runCurrent()
        assertNull(controller.state.value.selectedSkill)
        val lastSent = sentBodies.last()
        assertTrue(lastSent.contains("\"tier_hint\":\"deep\""))
        assertTrue(lastSent.contains("\"skill\":\"review\""))
    }

    @Test
    fun appLockAutoPromptTriggersOncePerLockEpisodeAndNeverLoopsOnCancel() {
        val gate = dev.aura.mobile.security.AppLockAutoPromptGate()
        assertFalse(gate.onLockStateChanged(appLocked = false))
        assertTrue(gate.onLockStateChanged(appLocked = true))
        assertFalse(gate.onLockStateChanged(appLocked = true))
        assertFalse(gate.onLockStateChanged(appLocked = true))
        assertFalse(gate.onLockStateChanged(appLocked = false))
        assertTrue(gate.onLockStateChanged(appLocked = true))
        assertFalse(gate.onLockStateChanged(appLocked = true))
    }

    @Test
    fun auraStatusFollowedByChatMessagesRendersNewMessagesBelowCommandAndAcrossReload() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val serverEvents = mutableListOf(
            """{"ID":"e1","SessionID":"main/app/sess1","Sequence":1,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"awal"}]}}}""",
            """{"ID":"e2","SessionID":"main/app/sess1","Sequence":2,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"siap"}]}}}""",
            """{"ID":"e3","SessionID":"main/app/sess1","Sequence":3,"Author":"local-owner","Kind":"turn.completed","Payload":{}}""",
        )

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val bodyText = (req.body as? TextContent)?.text.orEmpty()
                    when {
                        req.url.encodedPath == "/v1/app/commands" -> respond(
                            """{"commands":[{"name":"help","usage":"/help","summary":"Help"}],"groups":[{"name":"aura","summary":"Aura","operations":[{"id":"aura.status","group":"aura","verb":"status","command":"/aura status","usage":"/aura status","summary":"System status","risk":"read"}]}]}""",
                            HttpStatusCode.OK,
                            headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        req.url.encodedPath == "/v1/app/sessions" -> respond(
                            """{"sessions":[{"id":"main/app/sess1","origin":"app","agent_id":"main"},{"id":"main/app/sess2","origin":"app","agent_id":"main"}],"has_more":false}""",
                            HttpStatusCode.OK,
                            headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        req.url.encodedPath == "/v1/app/sessions/main/app/sess1/events" -> {
                            val afterSeq = req.url.parameters["after_seq"]?.toLongOrNull() ?: 0L
                            val matching = serverEvents.filter { raw ->
                                AuraWireJson.decodeFromString<TurnEvent>(raw).sequence > afterSeq
                            }
                            respond(
                                """{"session_id":"main/app/sess1","events":[${matching.joinToString(",")}],"has_more_before":false}""",
                                HttpStatusCode.OK,
                                headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                            )
                        }
                        req.url.encodedPath == "/v1/app/sessions/main/app/sess2/events" -> respond(
                            """{"session_id":"main/app/sess2","events":[],"has_more_before":false}""",
                            HttpStatusCode.OK,
                            headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        req.url.encodedPath == "/v1/app/sessions/main/app/sess1/messages" -> {
                            if (bodyText.contains("/aura status")) {
                                serverEvents.add("""{"ID":"e4","SessionID":"main/app/sess1","Sequence":4,"Author":"","Kind":"channel.requested","Payload":{"operation":"aura.status"}}""")
                                respond(
                                    """{"kind":"command","command_id":"cmd_aura_status","session_id":"main/app/sess1","command":"aura","operation_id":"aura.status","lines":["Status: up","Providers: ok"],"diagnostic":false}""",
                                    HttpStatusCode.OK,
                                    headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                                )
                            } else {
                                serverEvents.add("""{"ID":"e5","SessionID":"main/app/sess1","Sequence":5,"Author":"local-owner","Kind":"turn.accepted","Payload":{}}""")
                                serverEvents.add("""{"ID":"e6","SessionID":"main/app/sess1","Sequence":6,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"cek jadwal"}]}}}""")
                                serverEvents.add("""{"ID":"e7","SessionID":"main/app/sess1","Sequence":7,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"Jadwal kosong"}]}}}""")
                                serverEvents.add("""{"ID":"e8","SessionID":"main/app/sess1","Sequence":8,"Author":"local-owner","Kind":"turn.completed","Payload":{}}""")
                                respond(
                                    """{"kind":"turn","turn_id":"t_after","session_id":"main/app/sess1","state":"accepted"}""",
                                    HttpStatusCode.Accepted,
                                    headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                                )
                            }
                        }
                        else -> respond(
                            """{"sessions":[],"events":[],"approvals":[],"clarifications":[]}""",
                            HttpStatusCode.OK,
                            headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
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

        controller.ensureStarted()
        runCurrent()
        controller.openSession(SessionSummary(id = "main/app/sess1", origin = "app"))
        runCurrent()

        controller.sendMessage("/aura status")
        runCurrent()
        controller.handleHubFrame(
            HubFrame(
                stream = "chat",
                type = "command.result",
                sessionId = "main/app/sess1",
                payload = AuraWireJson.parseToJsonElement(
                    """{"command_id":"cmd_aura_status","session_id":"main/app/sess1","command":"aura","operation_id":"aura.status","lines":["Status: up","Providers: ok"],"diagnostic":false}""",
                ),
            ),
        )
        runCurrent()

        assertEquals(1, controller.state.value.activeCommandEntries.size)
        assertEquals(3L, controller.state.value.activeCommandEntries[0].afterSequence)
        assertFalse(controller.state.value.turnRunning)

        controller.sendMessage("cek jadwal")
        runCurrent()
        controller.handleHubFrame(
            HubFrame(
                stream = "chat",
                type = "turn.completed",
                sessionId = "main/app/sess1",
            ),
        )
        runCurrent()

        assertFalse(controller.state.value.turnRunning)
        val liveTimeline = buildChatTimeline(controller.state.value.events, controller.state.value.activeCommandEntries)
        assertEquals(5, liveTimeline.size)
        assertEquals("awal", (liveTimeline[0] as ChatTimelineItem.UserMessage).text)
        assertEquals("siap", (liveTimeline[1] as ChatTimelineItem.AssistantTurn).copyableText)
        assertEquals("cmd:cmd_aura_status", (liveTimeline[2] as ChatTimelineItem.CommandResult).key)
        assertEquals("cek jadwal", (liveTimeline[3] as ChatTimelineItem.UserMessage).text)
        assertEquals("Jadwal kosong", (liveTimeline[4] as ChatTimelineItem.AssistantTurn).copyableText)

        controller.openSession(SessionSummary(id = "main/app/sess2", origin = "app"))
        runCurrent()
        controller.openSession(SessionSummary(id = "main/app/sess1", origin = "app"))
        runCurrent()

        val reloadedTimeline = buildChatTimeline(controller.state.value.events, controller.state.value.activeCommandEntries)
        assertEquals(5, reloadedTimeline.size)
        assertEquals("cmd:cmd_aura_status", (reloadedTimeline[2] as ChatTimelineItem.CommandResult).key)
        assertEquals("cek jadwal", (reloadedTimeline[3] as ChatTimelineItem.UserMessage).text)
        assertEquals("Jadwal kosong", (reloadedTimeline[4] as ChatTimelineItem.AssistantTurn).copyableText)
    }

    @Test
    fun outboxQueuedSlashCommandClearsTurnRunningAndRendersCommandBeforeNextMessage() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val serverEvents = mutableListOf(
            """{"ID":"e1","SessionID":"main/app/sess1","Sequence":1,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"hi"}]}}}""",
            """{"ID":"e2","SessionID":"main/app/sess1","Sequence":2,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"hello"}]}}}""",
        )

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val bodyText = (req.body as? TextContent)?.text.orEmpty()
                    when {
                        req.url.encodedPath == "/v1/app/commands" -> respond(
                            """{"error":{"code":"unavailable","message":"catalog loading"}}""",
                            HttpStatusCode.ServiceUnavailable,
                            headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        req.url.encodedPath == "/v1/app/sessions/main/app/sess1/events" -> {
                            val afterSeq = req.url.parameters["after_seq"]?.toLongOrNull() ?: 0L
                            val matching = serverEvents.filter { raw ->
                                AuraWireJson.decodeFromString<TurnEvent>(raw).sequence > afterSeq
                            }
                            respond(
                                """{"session_id":"main/app/sess1","events":[${matching.joinToString(",")}],"has_more_before":false}""",
                                HttpStatusCode.OK,
                                headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                            )
                        }
                        req.url.encodedPath == "/v1/app/sessions/main/app/sess1/messages" -> {
                            if (bodyText.contains("/aura status")) {
                                respond(
                                    """{"kind":"command","command_id":"cmd_outbox_status","session_id":"main/app/sess1","command":"aura","operation_id":"aura.status","lines":["Status: up"],"diagnostic":false}""",
                                    HttpStatusCode.OK,
                                    headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                                )
                            } else {
                                serverEvents.add("""{"ID":"e3","SessionID":"main/app/sess1","Sequence":3,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"next question"}]}}}""")
                                serverEvents.add("""{"ID":"e4","SessionID":"main/app/sess1","Sequence":4,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"next answer"}]}}}""")
                                respond(
                                    """{"kind":"turn","turn_id":"t_next","session_id":"main/app/sess1","state":"accepted"}""",
                                    HttpStatusCode.Accepted,
                                    headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                                )
                            }
                        }
                        else -> respond(
                            """{"sessions":[],"events":[],"approvals":[],"clarifications":[]}""",
                            HttpStatusCode.OK,
                            headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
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
            operationCoordinator = null,
            nowMs = { 1_000L },
        )

        controller.ensureStarted()
        runCurrent()
        controller.openSession(SessionSummary(id = "main/app/sess1", origin = "app"))
        runCurrent()

        assertNull(controller.state.value.commandCatalog)
        controller.sendMessage("/aura status")
        runCurrent()

        assertFalse(controller.state.value.turnRunning)
        assertEquals(1, controller.state.value.activeCommandEntries.size)
        assertEquals("cmd_outbox_status", controller.state.value.activeCommandEntries[0].commandId)
        assertEquals(2L, controller.state.value.activeCommandEntries[0].afterSequence)

        controller.sendMessage("next question")
        runCurrent()
        controller.handleHubFrame(
            HubFrame(
                stream = "chat",
                type = "turn.completed",
                sessionId = "main/app/sess1",
            ),
        )
        runCurrent()

        val timeline = buildChatTimeline(controller.state.value.events, controller.state.value.activeCommandEntries)
        assertEquals(5, timeline.size)
        assertEquals("cmd:cmd_outbox_status", (timeline[2] as ChatTimelineItem.CommandResult).key)
        assertEquals("next question", (timeline[3] as ChatTimelineItem.UserMessage).text)
        assertEquals("next answer", (timeline[4] as ChatTimelineItem.AssistantTurn).copyableText)
    }
}
