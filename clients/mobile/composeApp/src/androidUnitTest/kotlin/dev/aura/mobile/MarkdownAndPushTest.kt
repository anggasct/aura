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
import dev.aura.mobile.protocol.PushWakeupPayload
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
import dev.aura.mobile.ui.components.buildSyntaxHighlightedCode
import dev.aura.mobile.ui.components.parseGfmMarkdownAst
import dev.aura.mobile.ui.components.resolveSyntaxLanguage
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraAppController
import dev.snipme.highlights.model.SyntaxLanguage
import org.intellij.markdown.IElementType
import org.intellij.markdown.MarkdownElementTypes
import org.intellij.markdown.MarkdownTokenTypes
import org.intellij.markdown.ast.ASTNode
import org.intellij.markdown.flavours.gfm.GFMElementTypes
import org.intellij.markdown.flavours.gfm.GFMTokenTypes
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
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class MarkdownAndPushTest {

    @Test
    fun gfmAstParserHandlesHeadingsListsCodeFencesNestedInlineAndRules() {
        val input = """
            # Root Cause
            Found in **bold with `ws.go`** and **[docs](https://example.com/ws)**.

            - Reset read deadline
              - Nested bullet detail
            - [x] Verify task checkbox

            1. Apply patch
            2. Run tests

            ```go
            ws.SetReadDeadline(deadline)
            ```

            ---
        """.trimIndent()

        val root = parseGfmMarkdownAst(input)
        val topTypes = root.children.map { it.type }.filterNot { it == MarkdownTokenTypes.EOL }

        assertTrue(MarkdownElementTypes.ATX_1 in topTypes)
        assertTrue(MarkdownElementTypes.PARAGRAPH in topTypes)
        assertTrue(MarkdownElementTypes.UNORDERED_LIST in topTypes)
        assertTrue(MarkdownElementTypes.ORDERED_LIST in topTypes)
        assertTrue(MarkdownElementTypes.CODE_FENCE in topTypes)
        assertTrue(MarkdownTokenTypes.HORIZONTAL_RULE in topTypes)

        assertTrue(hasDescendantType(root, MarkdownElementTypes.STRONG))
        assertTrue(hasDescendantType(root, MarkdownElementTypes.CODE_SPAN))
        assertTrue(hasDescendantType(root, MarkdownElementTypes.INLINE_LINK))
        assertTrue(hasDescendantType(root, GFMTokenTypes.CHECK_BOX))
    }

    @Test
    fun gfmAstParserHandlesTablesBlockquotesAndH4() {
        val input = """
            #### Deep Check

            > First quoted line
            > Second quoted line

            | Component | Status | Notes |
            | --- | :---: | ---: |
            | Mobile | **Ready** | `trimmed` |
            | Host | Active | Synced |
        """.trimIndent()

        val root = parseGfmMarkdownAst(input)
        val topTypes = root.children.map { it.type }.filterNot { it == MarkdownTokenTypes.EOL }
        assertTrue(MarkdownElementTypes.ATX_4 in topTypes)
        assertTrue(MarkdownElementTypes.BLOCK_QUOTE in topTypes)
        assertTrue(GFMElementTypes.TABLE in topTypes)

        val table = root.children.first { it.type == GFMElementTypes.TABLE }
        val header = table.children.first { it.type == GFMElementTypes.HEADER }
        val rows = table.children.filter { it.type == GFMElementTypes.ROW }
        assertEquals(3, header.children.count { it.type == GFMTokenTypes.CELL })
        assertEquals(2, rows.size)
    }

    @Test
    fun syntaxHighlightingResolvesLanguagesAndProducesSpansSafely() {
        assertEquals(SyntaxLanguage.KOTLIN, resolveSyntaxLanguage("kt"))
        assertEquals(SyntaxLanguage.KOTLIN, resolveSyntaxLanguage("kotlin"))
        assertEquals(SyntaxLanguage.GO, resolveSyntaxLanguage("go"))
        assertEquals(SyntaxLanguage.PYTHON, resolveSyntaxLanguage("py"))
        assertEquals(SyntaxLanguage.SHELL, resolveSyntaxLanguage("bash"))
        assertEquals(SyntaxLanguage.TYPESCRIPT, resolveSyntaxLanguage("tsx"))
        assertEquals(SyntaxLanguage.JAVASCRIPT, resolveSyntaxLanguage("json"))
        assertEquals(SyntaxLanguage.RUST, resolveSyntaxLanguage("rs"))
        assertEquals(SyntaxLanguage.DEFAULT, resolveSyntaxLanguage("unknownlang"))

        val darkHighlighted = buildSyntaxHighlightedCode(
            code = "fun greet(name: String) = \"Hello \$name\"",
            language = "kotlin",
            isDark = true,
        )
        assertTrue(darkHighlighted.text.contains("fun greet"))
        assertTrue(darkHighlighted.spanStyles.isNotEmpty())

        val lightHighlighted = buildSyntaxHighlightedCode(
            code = "package main\nfunc main() { println(\"hi\") }",
            language = "go",
            isDark = false,
        )
        assertTrue(lightHighlighted.text.contains("package main"))
        assertTrue(lightHighlighted.spanStyles.isNotEmpty())

        assertEquals("", buildSyntaxHighlightedCode("", "kotlin", true).text)
    }

    private fun hasDescendantType(node: ASTNode, target: IElementType): Boolean {
        if (node.type == target) return true
        return node.children.any { hasDescendantType(it, target) }
    }

    @Test
    fun pushWakeupPayloadDecodesContentFreeSchema() {
        val raw = """{"v":1,"event_type":"approval","ref_id":"tok_abc123","priority":"urgent","collapse_key":"apr:tok_abc123","sent_at":"2026-12-17T02:00:00Z"}"""
        val decoded = AuraWireJson.decodeFromString(PushWakeupPayload.serializer(), raw)
        assertEquals(1, decoded.v)
        assertEquals("approval", decoded.eventType)
        assertEquals("tok_abc123", decoded.refId)
        assertEquals("urgent", decoded.priority)
    }

    @Test
    fun deepLinkOpensExactApprovalDetailAndPushRegistrationUnregistersCleanly() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var pushDeleted = false
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when {
                        req.url.encodedPath == "/v1/app/sessions" -> respond(
                            content = """{"sessions":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        req.url.encodedPath == "/v1/app/approvals" -> respond(
                            content = """{"approvals":[{"token_id":"tok_99","tool_name":"exec","risk_class":"destructive","unlock_required":true,"state":"pending","arguments_digest":"${"a".repeat(64)}"}]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        req.url.encodedPath == "/v1/app/approvals/tok_99" -> respond(
                            content = """{"token_id":"tok_99","tool_name":"exec","risk_class":"destructive","unlock_required":true,"state":"pending","arguments_digest":"${"a".repeat(64)}","full_arguments":"{\"cmd\":\"git push\"}"}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        req.url.encodedPath == "/v1/app/clarifications" -> respond(
                            content = """{"clarifications":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        req.url.encodedPath == "/v1/app/device/push" && req.method == HttpMethod.Put -> respond(
                            content = """{"device_id":"dev1","push_provider":"unifiedpush"}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        req.url.encodedPath == "/v1/app/device/push" && req.method == HttpMethod.Delete -> {
                            pushDeleted = true
                            respond("", HttpStatusCode.NoContent)
                        }
                        else -> respond("{}", HttpStatusCode.OK)
                    }
                }
            },
        )

        val creds = MemCreds().apply {
            save(
                PairedDeviceState(
                    baseUrl = "https://aura.example.com",
                    serverFingerprint = "sha256:" + "a".repeat(64),
                    deviceId = "dev1",
                    credential = "aura_dev_1",
                    deviceName = "Pixel",
                    publicKeyAlg = "ecdsa_p256",
                ),
            )
        }
        val local = MemLocal()
        val keys = NoopKeys()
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

        controller.handleDeepLink("approval", "tok_99")
        runCurrent()
        assertEquals(AppRoute.INBOX, controller.state.value.route)
        assertEquals("tok_99", controller.state.value.inspectingApproval?.tokenId)
        assertEquals("""{"cmd":"git push"}""", controller.state.value.inspectingApproval?.fullArguments)

        controller.registerPushTarget("unifiedpush", "https://ntfy.example.com/aura")
        runCurrent()
        assertEquals("https://ntfy.example.com/aura", creds.load()?.pushTarget)

        controller.unregisterPush()
        runCurrent()
        assertTrue(pushDeleted)
        assertNull(creds.load()?.pushTarget)
    }

    private class NoopKeys : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair() = DevicePublicKey("ecdsa_p256", "BA==")
        override suspend fun signApprovalUnlock(canonicalMessage: ByteArray, promptTitle: String, promptSubtitle: String) =
            UnlockSignature("asn1_der", "MEQCIA==")
        override suspend fun deleteUnlockKey() = Unit
    }

    private class MemCreds : SecureCredentialStore {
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

    private class MemLocal : AuraLocalStore {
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
