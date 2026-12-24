package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.DesktopCompileSkillRequest
import dev.aura.mobile.protocol.DesktopNodeView
import dev.aura.mobile.protocol.DesktopSessionView
import dev.aura.mobile.protocol.DesktopTargetRect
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
import dev.aura.mobile.ui.screens.ASTRAL_EMPTY_MESSAGE
import dev.aura.mobile.ui.screens.ASTRAL_REMOTE_TITLE
import dev.aura.mobile.ui.screens.ASTRAL_REVIEW_SKILL_CTA
import dev.aura.mobile.ui.screens.WorkspaceHubState
import dev.aura.mobile.ui.screens.WorkspaceModuleId
import dev.aura.mobile.ui.screens.buildWorkspaceHubItems
import dev.aura.mobile.ui.state.AstralNodeDisplayStatus
import dev.aura.mobile.ui.state.displayNameForAstralNode
import dev.aura.mobile.ui.state.extractDesktopApprovalPreviewArtifactId
import dev.aura.mobile.ui.state.extractDesktopApprovalTargetRect
import dev.aura.mobile.ui.state.filterPendingDesktopApprovals
import dev.aura.mobile.ui.state.formatAstralAppLabel
import dev.aura.mobile.ui.state.formatAstralSkillTitle
import dev.aura.mobile.ui.state.friendlyAstralError
import dev.aura.mobile.ui.state.parseDesktopPreviewFrame
import dev.aura.mobile.ui.state.parseSkillsReviewPayload
import dev.aura.mobile.ui.state.resolveAstralNodeStatus
import dev.aura.mobile.ui.state.suggestAstralSkillSlug
import dev.aura.mobile.ui.state.toNotice
import dev.aura.mobile.ui.state.validateAstralSkillName
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpMethod
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AstralRemoteScreenTest {

    @Test
    fun hubExposesAstralRemoteAndColdEndUserCopyIsFriendly() {
        val items = buildWorkspaceHubItems(
            WorkspaceHubState(
                showAstralRemote = true,
                astralReadyNodesCount = 2,
            ),
        )
        val astral = items.firstOrNull { it.id == WorkspaceModuleId.ASTRAL_REMOTE }
        assertNotNull(astral)
        assertEquals(ASTRAL_REMOTE_TITLE, astral?.title)
        assertEquals("2 ready", astral?.subtitle)
        assertTrue(ASTRAL_EMPTY_MESSAGE.contains("Connect Aura Desktop"))
        assertEquals("Review & Activate Skill", ASTRAL_REVIEW_SKILL_CTA)
    }

    @Test
    fun nodePickerNeverShowsRawDeviceIdsAndResolvesPlainLanguageStatuses() {
        val rawOnly = DesktopNodeView(
            deviceId = "devmacbook01",
            displayName = "devmacbook01",
            os = "darwin",
            online = true,
            astralEnabled = true,
            screenUnlocked = true,
        )
        val friendlyName = displayNameForAstralNode(rawOnly)
        assertFalse("raw device_id must never be shown to end users", friendlyName.contains("devmacbook01"))
        assertEquals("macOS Computer", friendlyName)
        assertEquals(AstralNodeDisplayStatus.READY, resolveAstralNodeStatus(rawOnly))

        val officePc = DesktopNodeView(
            deviceId = "devwindows01",
            displayName = "Office Windows PC",
            os = "windows",
            online = true,
            astralEnabled = true,
            screenUnlocked = false,
        )
        assertEquals("Office Windows PC", displayNameForAstralNode(officePc))
        assertEquals(AstralNodeDisplayStatus.SCREEN_LOCKED, resolveAstralNodeStatus(officePc))

        val offNode = officePc.copy(astralEnabled = false, screenUnlocked = true)
        assertEquals(AstralNodeDisplayStatus.ASTRAL_OFF, resolveAstralNodeStatus(offNode))

        val pausedSession = DesktopSessionView(
            id = "ds_1",
            deviceId = "devwindows01",
            state = "paused_owner",
            mode = "copilot",
        )
        assertEquals(AstralNodeDisplayStatus.PAUSED, resolveAstralNodeStatus(officePc, listOf(pausedSession)))

        val activeSession = pausedSession.copy(state = "active")
        assertEquals(AstralNodeDisplayStatus.ACTIVE, resolveAstralNodeStatus(officePc, listOf(activeSession)))

        val customIdNode = DesktopNodeView(
            deviceId = "node_custom_9999",
            displayName = "node_custom_9999",
            os = "linux",
        )
        assertEquals("Linux Computer", displayNameForAstralNode(customIdNode))
        assertEquals("Weekly Invoice Export", formatAstralSkillTitle("user/weekly-invoice-export@a1b2c3d4"))
        assertEquals("Portal", formatAstralAppLabel("com.erp.Portal"))

        val valid = validateAstralSkillName("Weekly Invoice Export")
        assertTrue(valid.isValid)
        assertEquals("weekly-invoice-export", valid.normalizedSlug)
        assertFalse(validateAstralSkillName("a").isValid)
        assertTrue(friendlyAstralError("desktop_node_busy").contains("already has an active"))
    }

    @Test
    fun parsesDesktopPreviewFrameAndSkillsReviewPayloadAndModeApproval202() = runTest {
        val frameJson = Json.parseToJsonElement(
            """{"session_id":"ds_live_1","seq":9,"media_type":"image/jpeg","data_b64":"AQIDBA==","width":1280,"height":800,"crosshair":{"X":640,"Y":400},"step_label":"Clicking Export"}""",
        )
        val preview = parseDesktopPreviewFrame(frameJson)
        assertNotNull(preview)
        assertEquals("ds_live_1", preview?.sessionId)
        assertEquals(9L, preview?.seq)
        assertEquals("Clicking Export", preview?.stepLabel)
        assertEquals(4, preview?.imageBytes?.size)
        assertTrue(preview?.targetRect?.isValid == true)

        val reviewJson = Json.parseToJsonElement(
            """{"id":"user/weekly-invoice-export@a1b2c3d4e5f6","name":"weekly-invoice-export","description":"Export weekly invoices","digest":"sha256:abcd","requested":["desktop.session.start","desktop.act-batch","desktop.commit"],"findings":[],"authored_taint_source":"desktop_session"}""",
        )
        val review = parseSkillsReviewPayload("user/weekly-invoice-export@a1b2c3d4e5f6", reviewJson)
        assertEquals("Weekly Invoice Export", review.displayName)
        assertEquals("sha256:abcd", review.digest)
        assertEquals(3, review.requestedCapabilities.size)
        assertEquals(0, review.findingsCount)
        assertTrue(review.findingsSummary.contains("no issues"))

        val engine = MockEngine { req ->
            val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
            if (req.method == HttpMethod.Post && req.url.encodedPath == "/v1/app/desktop/sessions/ds_live_1/mode") {
                respond(
                    content = """{"session_id":"ds_live_1","approval_token_id":"tok_mode_1","requested_mode":"copilot"}""",
                    status = HttpStatusCode.Accepted,
                    headers = jsonHeaders,
                )
            } else {
                respond("not found", HttpStatusCode.NotFound)
            }
        }
        val api = AuraApiClient(engine)
        val modeResp = api.setDesktopSessionMode("https://aura.example.com", "aura_dev_1", "ds_live_1", "copilot")
        assertEquals("tok_mode_1", modeResp.approvalTokenId)
        assertEquals("copilot", modeResp.requestedMode)
    }

    @Test
    fun extractsStructuredTargetRectAndPreviewArtifactFromDesktopCommitCard() {
        val directCard = ApprovalCardView(
            tokenId = "tok_direct",
            toolName = "desktop.commit",
            state = "pending",
            unlockRequired = true,
            targetRect = DesktopTargetRect(x = 320, y = 240, width = 140, height = 42),
            previewArtifactId = "art_preview_1",
        )
        val directRect = extractDesktopApprovalTargetRect(directCard)
        assertEquals(DesktopTargetRect(320, 240, 140, 42), directRect)
        assertEquals("art_preview_1", extractDesktopApprovalPreviewArtifactId(directCard))

        val fallbackCard = ApprovalCardView(
            tokenId = "tok_fallback",
            toolName = "desktop.commit",
            state = "pending",
            unlockRequired = true,
            cardText = """
                Execute desktop commit click on n_submit
                target_metadata:{"preview_artifact_id":"art_preview_2","target_rect":{"x":120,"y":88,"width":96,"height":32}}
            """.trimIndent(),
        )
        assertEquals(DesktopTargetRect(120, 88, 96, 32), extractDesktopApprovalTargetRect(fallbackCard))
        assertEquals("art_preview_2", extractDesktopApprovalPreviewArtifactId(fallbackCard))

        val nonDesktop = ApprovalCardView(tokenId = "tok_exec", toolName = "exec", state = "pending")
        val filtered = filterPendingDesktopApprovals(listOf(directCard, nonDesktop))
        assertEquals(listOf("tok_direct"), filtered.map { it.tokenId })
        assertEquals("portal-workflow", suggestAstralSkillSlug("com.erp.Portal"))
    }

    @Test
    fun mobileAstralApiCompilePanicAndTwoStepBiometricDesktopCommit() = runTest {
        val observedPaths = mutableListOf<String>()
        var capturedResolveBody = ""
        val digest = "b".repeat(64)

        val engine = MockEngine { req ->
            observedPaths += "${req.method.value} ${req.url.encodedPath}"
            val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
            when {
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/desktop/nodes" -> respond(
                    content = """{"nodes":[{"device_id":"devmacbook01","display_name":"MacBook Pro","os":"darwin","online":true,"astral_enabled":true,"screen_unlocked":true,"allowed_apps_count":4,"has_local_grounder":true}]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/desktop/sessions" -> respond(
                    content = """{"sessions":[{"id":"ds_live_1","target_kind":"node","mode":"copilot","state":"completed","device_id":"devmacbook01","focused_app_id":"com.erp.Portal","step_count":4,"max_steps":50}]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                req.method == HttpMethod.Post && req.url.encodedPath == "/v1/app/desktop/sessions/ds_live_1/compile-skill" -> respond(
                    content = """{"skill_id":"user/weekly-invoice-export@a1b2c3d4e5f6","quarantine_status":"quarantined","step_count":4,"parameterized_inputs":["search_query"],"requires_commit_steps":true,"already_compiled":false}""",
                    status = HttpStatusCode.Created,
                    headers = jsonHeaders,
                )
                req.method == HttpMethod.Post && req.url.encodedPath == "/v1/app/desktop/panic" -> respond(
                    content = """{"aborted_session_ids":["ds_live_1","ds_virt_2"],"aborted_count":2}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                req.method == HttpMethod.Post && req.url.encodedPath == "/v1/app/approvals/tok_desktop_commit/challenge" -> respond(
                    content = """{"nonce":"${"d".repeat(64)}","token_id":"tok_desktop_commit","device_id":"devphone0001","arguments_digest":"$digest","preview_digest":"${"c".repeat(64)}","expires_at":"2026-12-25T00:00:00Z"}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                req.method == HttpMethod.Post && req.url.encodedPath == "/v1/app/approvals/tok_desktop_commit/resolve" -> {
                    capturedResolveBody = (req.body as? TextContent)?.text.orEmpty()
                    respond(
                        content = """{"token_id":"tok_desktop_commit","decision":"approved","state":"resolved"}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                else -> respond("not found: ${req.url.encodedPath}", HttpStatusCode.NotFound)
            }
        }

        val api = AuraApiClient(engine)
        val nodes = api.listDesktopNodes("https://aura.example.com", "aura_dev_1")
        assertEquals(1, nodes.nodes.size)
        assertEquals("MacBook Pro", nodes.nodes[0].displayName)
        assertTrue(nodes.nodes[0].hasLocalGrounder)

        val compiled = api.compileDesktopSkill(
            baseUrl = "https://aura.example.com",
            credential = "aura_dev_1",
            sessionId = "ds_live_1",
            request = DesktopCompileSkillRequest(skillName = "weekly-invoice-export", description = "Export weekly invoices"),
        )
        val notice = compiled.toNotice("ds_live_1")
        assertEquals("user/weekly-invoice-export@a1b2c3d4e5f6", notice.skillId)
        assertEquals(4, notice.stepCount)
        assertTrue(notice.requiresCommitSteps)

        val panic = api.panicAllDesktopSessions("https://aura.example.com", "aura_dev_1")
        assertEquals(2, panic.abortedCount)

        val keyStore = AstralFakeKeyStore()
        val creds = AstralFakeCredentialStore().apply {
            save(
                PairedDeviceState(
                    baseUrl = "https://aura.example.com",
                    serverFingerprint = "sha256:" + "a".repeat(64),
                    deviceId = "devphone0001",
                    credential = "aura_dev_1",
                    deviceName = "Pixel",
                    publicKeyAlg = "ecdsa_p256",
                ),
            )
        }
        val local = AstralFakeLocalStore()
        val approvals = ApprovalCoordinator(api, keyStore, creds, local)

        val commitCard = ApprovalCardView(
            tokenId = "tok_desktop_commit",
            toolName = "desktop.commit",
            riskClass = "destructive",
            freshApproval = true,
            unlockRequired = true,
            argumentsDigest = digest,
            previewDigest = "c".repeat(64),
            targetRect = DesktopTargetRect(400, 300, 120, 44),
            previewArtifactId = "art_crosshair_1",
        )
        val resolved = approvals.approve(commitCard)
        assertEquals("approved", resolved.decision)
        assertEquals(1, keyStore.signCalls)
        assertTrue(observedPaths.contains("POST /v1/app/approvals/tok_desktop_commit/challenge"))
        assertTrue(observedPaths.contains("POST /v1/app/approvals/tok_desktop_commit/resolve"))
        assertTrue(capturedResolveBody.contains("d".repeat(64)))
        assertTrue(capturedResolveBody.contains("asn1_der"))
    }

    private class AstralFakeKeyStore : HardwareKeyStore {
        var signCalls: Int = 0
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey =
            DevicePublicKey(algorithm = "ecdsa_p256", publicKeyB64 = "BA==")

        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature {
            signCalls++
            return UnlockSignature(sigFormat = "asn1_der", signatureB64 = "MEQCIA==")
        }

        override suspend fun deleteUnlockKey() = Unit
    }

    private class AstralFakeCredentialStore : SecureCredentialStore {
        private var state: PairedDeviceState? = null
        override suspend fun load(): PairedDeviceState? = state
        override suspend fun save(state: PairedDeviceState) {
            this.state = state
        }

        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
            state = state?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
        }

        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {
            val cur = state ?: return
            state = cur.copy(
                appLockEnabled = appLockEnabled ?: cur.appLockEnabled,
                palette = palette ?: cur.palette,
                themeMode = themeMode ?: cur.themeMode,
                quietHoursEnabled = quietHoursEnabled ?: cur.quietHoursEnabled,
            )
        }

        override suspend fun wipeAll() {
            state = null
        }
    }

    private class AstralFakeLocalStore : AuraLocalStore {
        private val approvals = LinkedHashMap<String, ApprovalCardView>()
        override suspend fun upsertSessions(sessions: List<SessionSummary>) = Unit
        override suspend fun listSessions(): List<SessionSummary> = emptyList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) = Unit
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = emptyList()
        override suspend fun latestEventSequence(sessionId: String): Long = 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) {
            approvals.forEach { this.approvals[it.tokenId] = it }
        }
        override suspend fun upsertApproval(approval: ApprovalCardView) {
            approvals[approval.tokenId] = approval
        }
        override suspend fun listApprovals(): List<ApprovalCardView> = approvals.values.toList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) = Unit
        override suspend fun upsertClarification(clarification: ClarificationView) = Unit
        override suspend fun listClarifications(): List<ClarificationView> = emptyList()
        override suspend fun enqueueOutbox(message: OutboxMessage) = Unit
        override suspend fun listPendingOutbox(): List<OutboxMessage> = emptyList()
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> = emptyList()
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) = Unit
        override suspend fun deleteOutbox(idempotencyKey: String) = Unit
        override suspend fun wipeAll() {
            approvals.clear()
        }
    }
}
