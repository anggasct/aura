package dev.aura.mobile

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.domain.ReviewerCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.node.CameraXNodeExecutor
import dev.aura.mobile.node.ClipboardNodeExecutor
import dev.aura.mobile.node.ContactsAndDeviceCommandsExecutor
import dev.aura.mobile.node.LocationNodeExecutor
import dev.aura.mobile.node.MediaProjectionNodeExecutor
import dev.aura.mobile.node.NodeApiPort
import dev.aura.mobile.node.NodeRuntimeController
import dev.aura.mobile.node.NotificationRelayFilter
import dev.aura.mobile.node.SmsNodeExecutor
import dev.aura.mobile.protocol.AppApiException
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.GovernanceParsers
import dev.aura.mobile.protocol.NodeArtifactUploadResponse
import dev.aura.mobile.protocol.NodeCapabilitiesResponse
import dev.aura.mobile.protocol.NodeCapabilityDisableResponse
import dev.aura.mobile.protocol.NodeCapabilityEnableResponse
import dev.aura.mobile.protocol.NodeCapabilityRecord
import dev.aura.mobile.protocol.NodeCommandFrame
import dev.aura.mobile.protocol.NodeCommandLeaseVerifier
import dev.aura.mobile.protocol.NodeCommandResultFrame
import dev.aura.mobile.protocol.NodeEventBatchResponse
import dev.aura.mobile.protocol.NodeEventFrame
import dev.aura.mobile.protocol.NodeNotificationFilter
import dev.aura.mobile.protocol.NodePolicyUpdatedCapability
import dev.aura.mobile.protocol.NodePolicyUpdatedPayload
import dev.aura.mobile.protocol.NodeUsageLogEntry
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.protocol.canonicalizeJsonElement
import dev.aura.mobile.protocol.sanitizeUntrustedDisplay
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
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import org.bouncycastle.crypto.params.Ed25519PrivateKeyParameters
import org.bouncycastle.crypto.signers.Ed25519Signer
import java.security.SecureRandom
import kotlin.test.Test
import kotlin.test.assertContentEquals
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertNotEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

private class FakeGovCredentialStore(
    private var paired: PairedDeviceState? = PairedDeviceState(
        baseUrl = "https://aura.example.test",
        serverFingerprint = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
        deviceId = "dev_test_0001",
        credential = "aura_app_cred",
        deviceName = "Pixel Test",
        publicKeyAlg = "ecdsa_p256",
    ),
) : SecureCredentialStore {
    override suspend fun load(): PairedDeviceState? = paired
    override suspend fun save(state: PairedDeviceState) { paired = state }
    override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) = Unit
    override suspend fun updatePreferences(
        appLockEnabled: Boolean?,
        palette: AuraPalette?,
        themeMode: AuraThemeMode?,
        quietHoursEnabled: Boolean?,
    ) = Unit
    override suspend fun wipeAll() { paired = null }
}

private class FakeGovHardwareKeyStore : HardwareKeyStore {
    var signCount = 0
    var lastMessage: ByteArray? = null
    override suspend fun ensureUnlockKeyPair(): DevicePublicKey =
        DevicePublicKey(algorithm = "ecdsa_p256", publicKeyB64 = "AAAA")

    override suspend fun signApprovalUnlock(
        canonicalMessage: ByteArray,
        promptTitle: String,
        promptSubtitle: String,
    ): UnlockSignature {
        signCount++
        lastMessage = canonicalMessage
        return UnlockSignature(sigFormat = "asn1_der", signatureB64 = "c2lnbmF0dXJl")
    }

    override suspend fun deleteUnlockKey() = Unit
}

private class FakeGovLocalStore : AuraLocalStore {
    val events = linkedMapOf<String, NodeEventFrame>()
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
    override suspend fun enqueueNodeEvent(event: NodeEventFrame) { events[event.dedupeKey] = event }
    override suspend fun listPendingNodeEvents(limit: Int): List<NodeEventFrame> = events.values.take(limit)
    override suspend fun deleteNodeEvent(dedupeKey: String) { events.remove(dedupeKey) }
    override suspend fun wipeAll() { events.clear() }
}

private class FakeGovNodeApiPort : NodeApiPort {
    var uploadedBytes: ByteArray? = null
    var uploadedIntentId: String? = null
    var uploadedCommandId: String? = null
    override suspend fun getCapabilities(deviceId: String?): NodeCapabilitiesResponse =
        NodeCapabilitiesResponse(deviceId = "dev_test_0001")
    override suspend fun enableCapability(capabilityId: String, policy: String?, config: JsonObject?): NodeCapabilityEnableResponse =
        NodeCapabilityEnableResponse("req_1", "tok_1", "dev_test_0001", capabilityId, policy ?: "ask_each_time", state = "pending")
    override suspend fun disableCapability(capabilityId: String): NodeCapabilityDisableResponse =
        NodeCapabilityDisableResponse("dev_test_0001", capabilityId, false)
    override suspend fun getAudit(deviceId: String?, capability: String?, limit: Int): List<NodeUsageLogEntry> = emptyList()
    override suspend fun uploadArtifact(intentId: String, commandId: String, mediaType: String, bytes: ByteArray): NodeArtifactUploadResponse {
        uploadedIntentId = intentId
        uploadedCommandId = commandId
        uploadedBytes = bytes
        return NodeArtifactUploadResponse(
            artifactId = "art_node_1",
            sha256 = "deadbeef",
            mediaType = mediaType,
            sizeBytes = bytes.size.toLong(),
        )
    }
    override suspend fun postEvents(events: List<NodeEventFrame>): NodeEventBatchResponse = NodeEventBatchResponse()
}

class GovernanceCompanionAndNodeExecutorsTest {
    @Test
    fun approvalCardDecodesReviewerAssessmentAndLegacyAbsence() {
        val withAssessment = AuraWireJson.decodeFromString<ApprovalCardView>(
            """
            {
              "token_id": "tok_1",
              "tool_name": "filesystem.write",
              "risk_class": "change",
              "reviewer_assessment": {
                "signal": "caution",
                "summary": "Writes to config file",
                "matched_rule_ids": ["rule_1", "rule_2"]
              }
            }
            """.trimIndent(),
        )
        assertNotNull(withAssessment.reviewerAssessment)
        assertEquals("caution", withAssessment.reviewerAssessment?.signal)
        assertEquals("Writes to config file", withAssessment.reviewerAssessment?.summary)
        assertEquals(listOf("rule_1", "rule_2"), withAssessment.reviewerAssessment?.matchedRuleIds)

        val legacy = AuraWireJson.decodeFromString<ApprovalCardView>(
            """{"token_id":"tok_2","tool_name":"shell.exec","risk_class":"destructive"}""",
        )
        assertNull(legacy.reviewerAssessment)
    }

    @Test
    fun reviewerResumeSigningVectorMatchesGoExactBytes() {
        val msg = AuraCrypto.buildReviewerResumeMessage("dev_12345678", "nonce_abcdef0123456789abcdef01234567")
        val expected = "aura-reviewer-resume-v1\u0000dev_12345678\u0000nonce_abcdef0123456789abcdef01234567".encodeToByteArray()
        assertContentEquals(expected, msg)

        val opMsg = AuraCrypto.buildOperationUnlockMessage(
            operationId = "reviewer.resume",
            deviceId = "dev_12345678",
            requestDigest = "a".repeat(64),
            previewDigest = "",
            nonce = "nonce_abcdef0123456789abcdef01234567",
        )
        assertNotEquals(msg.decodeToString(), opMsg.decodeToString())
    }

    @Test
    fun reviewerCoordinatorPauseUndoAndBiometricResume() = runBlocking {
        val hw = FakeGovHardwareKeyStore()
        var rejectResume = false
        val engine = MockEngine { req ->
            val path = req.url.encodedPath
            when {
                path == "/v1/app/reviewer/pause" -> respond(
                    content = """{"paused":true,"paused_at":"2026-12-19T12:00:00Z"}""",
                    status = HttpStatusCode.OK,
                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
                path == "/v1/app/reviewer/rules/rule_42/undo" -> respond(
                    content = """{"rule_id":"rule_42","enabled":false,"revoked_at":"2026-12-19T12:01:00Z"}""",
                    status = HttpStatusCode.OK,
                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
                path == "/v1/app/reviewer/resume/challenge" -> respond(
                    content = """{"device_id":"dev_test_0001","nonce":"0123456789abcdef0123456789abcdef","expires_at":"2026-12-19T12:05:00Z"}""",
                    status = HttpStatusCode.OK,
                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
                path == "/v1/app/reviewer/resume" && !rejectResume -> respond(
                    content = """{"paused":false}""",
                    status = HttpStatusCode.OK,
                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
                path == "/v1/app/reviewer/resume" && rejectResume -> respond(
                    content = """{"error":{"code":"unlock_proof_invalid","message":"invalid proof"}}""",
                    status = HttpStatusCode.Forbidden,
                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
                else -> respond("", HttpStatusCode.NotFound)
            }
        }
        val coord = ReviewerCoordinator(AuraApiClient(engine), hw, FakeGovCredentialStore())

        val paused = coord.pause()
        assertTrue(paused.paused)
        assertEquals(0, hw.signCount)

        val undone = coord.undoRule("rule_42", "false positive")
        assertFalse(undone.enabled)
        assertEquals(0, hw.signCount)

        val resumed = coord.resumeWithBiometric()
        assertFalse(resumed.paused)
        assertEquals(1, hw.signCount)
        assertContentEquals(
            "aura-reviewer-resume-v1\u0000dev_test_0001\u00000123456789abcdef0123456789abcdef".encodeToByteArray(),
            hw.lastMessage,
        )

        rejectResume = true
        val err = assertFailsWith<AppApiException> { coord.resumeWithBiometric() }
        assertEquals("unlock_proof_invalid", err.errorCode)
    }

    @Test
    fun securityDowngradeAndUncappedUsagePools() {
        assertTrue(GovernanceParsers.isApprovalModeDowngrade("strict", "auto_safe"))
        assertTrue(GovernanceParsers.isApprovalModeDowngrade("auto_safe", "bypass"))
        assertFalse(GovernanceParsers.isApprovalModeDowngrade("auto_safe", "strict"))
        assertTrue(GovernanceParsers.isSandboxModeDowngrade("enforce", "none"))
        assertFalse(GovernanceParsers.isSandboxModeDowngrade("none", "enforce"))

        val usageJson = AuraWireJson.parseToJsonElement(
            """
            {
              "day": "2026-12-19",
              "month": "2026-12",
              "day_used_micros": 1250000,
              "daily_cap_micros": null,
              "pools": {
                "reviewer": { "day_used_micros": 500000, "daily_cap_micros": 2000000 },
                "proactive": { "day_used_micros": 0, "daily_cap_micros": null }
              }
            }
            """.trimIndent(),
        )
        val parsed = GovernanceParsers.parseUsageStatus(usageJson)
        assertTrue(parsed.global.isDayUncapped)
        assertEquals("$1.25", GovernanceParsers.formatMicrosUsd(parsed.global.dayUsedMicros))
        val revPool = parsed.pools.first { it.pool == "reviewer" }
        assertFalse(revPool.isDayUncapped)
        val proPool = parsed.pools.first { it.pool == "proactive" }
        assertTrue(proPool.isDayUncapped)
    }

    @Test
    fun federationAndHealthEvolutionParsersSanitizeUntrustedText() {
        val peersJson = AuraWireJson.parseToJsonElement(
            """
            {"rows":[{"id":"peer_1","name":"Remote\u202EBot","card_url":"https://peer.test/card.json","card_digest":"sha256:abcdef123456","status":"quarantined"}]}
            """.trimIndent(),
        )
        val peers = GovernanceParsers.parseFederationPeers(peersJson)
        assertEquals(1, peers.size)
        assertEquals("RemoteBot", peers[0].name)
        assertEquals("sha256:abcdef123456", peers[0].cardDigest)

        val clean = sanitizeUntrustedDisplay("Hello\u202EWorld\u0000!", 64)
        assertEquals("HelloWorld!", clean)
    }

    @Test
    fun smartHomeSafetyGuardrailsAndParsers() {
        val status = GovernanceParsers.parseSmartHomeStatus(
            AuraWireJson.parseToJsonElement("""{"online":false,"offline_since":"2026-12-19T10:00:00Z","allowed_entities":3}"""),
        )
        assertFalse(status.online)
        assertEquals("2026-12-19T10:00:00Z", status.offlineSince)

        val entities = GovernanceParsers.parseSmartHomeEntities(
            AuraWireJson.parseToJsonElement(
                """
                {"rows":[
                  {"entity_id":"lock.front_door","friendly_name":"Front\u202EDoor","area_name":"Entry","state":"locked","hazard_class":"security_critical","hazard_floor":"security_critical","access_mode":"control","status":"allowed","online":true},
                  {"entity_id":"light.desk","friendly_name":"Desk Lamp","area_name":"Office","state":"off","hazard_class":"reversible_env","hazard_floor":"reversible_env","access_mode":"control","status":"allowed","online":true}
                ]}
                """.trimIndent(),
            ),
        )
        assertEquals("FrontDoor", entities[0].friendlyName)
        assertTrue(entities[0].isHighHazard)
        assertFalse(entities[1].isHighHazard)

        assertFalse(GovernanceParsers.isHazardAllowedForFloor("security_critical", "reversible_env"))
        assertTrue(GovernanceParsers.isHazardAllowedForFloor("security_critical", "security_critical"))
        assertTrue(GovernanceParsers.isHazardAllowedForFloor("security_critical", "physical_irreversible"))

        val actuate = GovernanceParsers.parseSmartHomeActuateResult(
            AuraWireJson.parseToJsonElement(
                """{"entity_id":"light.desk","domain":"light","service":"turn_on","state":"on","overridden_rules":[{"id":"r1","name":"Night Off","paused_until":"2026-12-19T23:00:00Z"}]}""",
            ),
        )
        assertEquals(1, actuate.overriddenRules.size)
        assertEquals("Night Off", actuate.overriddenRules[0].name)
    }

    @Test
    fun canonicalJsonMatchesGoHtmlEscapingAndNodeRuntimePolicyDrift() = runBlocking {
        val raw = buildJsonObject {
            put("z", 1)
            put("a", buildJsonObject { put("b", true); put("a", "ok & <tag>") })
        }
        assertEquals("""{"a":{"a":"ok \u0026 \u003ctag\u003e","b":true},"z":1}""", canonicalizeJsonElement(raw))

        val priv = Ed25519PrivateKeyParameters(SecureRandom())
        val pubBytes = priv.generatePublicKey().encoded
        val store = FakeGovLocalStore()
        val api = FakeGovNodeApiPort()
        val ctrl = NodeRuntimeController(
            api = api,
            localStore = store,
            deviceId = "dev_test_0001",
            serverPubKey32 = pubBytes,
            clockEpochMs = { 1_700_000_000_000L },
        )
        val unsigned = NodeCommandFrame(
            protocolVersion = "node.v1",
            intentId = "int_1",
            commandId = "cmd_1",
            deviceId = "dev_test_0001",
            capabilityId = "camera.capture",
            action = "photo",
            params = buildJsonObject { put("lens", "rear") },
            visibleIndicator = true,
            policyMode = "while_in_use",
            issuedAt = "2023-11-14T22:13:20Z",
            expiresAt = "2023-11-14T22:14:00Z",
            sigAlg = "ed25519",
            serverSignatureB64 = "",
        )
        val canon = canonicalizeJsonElement(unsigned.params)
        val payload = NodeCommandLeaseVerifier.canonicalPayload(unsigned, canon)
        val signer = Ed25519Signer().apply { init(true, priv); update(payload, 0, payload.size) }
        val signed = unsigned.copy(serverSignatureB64 = PlatformCrypto.base64Encode(signer.generateSignature()))

        val res = ctrl.handleIncomingCommandSuspend(
            cmd = signed,
            canonicalParamsJson = canon,
            issuedAtEpochMs = 1_700_000_000_000L,
            expiresAtEpochMs = 1_700_000_040_000L,
            appForeground = true,
        ) { cmd ->
            assertTrue(ctrl.state.value.visibleUse.active)
            NodeCommandResultFrame(cmd.commandId, cmd.intentId, "succeeded")
        }
        assertEquals("succeeded", res.status)
        assertTrue(res.visibleIndicatorShown)
        assertFalse(ctrl.state.value.visibleUse.active)

        val drift = ctrl.applyPolicyUpdate(
            NodePolicyUpdatedPayload(
                deviceId = "dev_test_0001",
                capabilities = listOf(NodePolicyUpdatedCapability(id = "camera.capture", ownerEnabled = false, policy = "ask_each_time")),
                reason = "manifest_drift",
            ),
        )
        assertTrue(drift)
    }

    @Test
    fun hardwareExecutorGuardrailsAndFlavorGating() = runBlocking {
        val api = FakeGovNodeApiPort()
        val camCmd = NodeCommandFrame(
            protocolVersion = "node.v1",
            intentId = "int_cam",
            commandId = "cmd_cam",
            deviceId = "dev_test_0001",
            capabilityId = "camera.capture",
            action = "photo",
            issuedAt = "2026-12-19T00:00:00Z",
            expiresAt = "2026-12-19T00:00:30Z",
            sigAlg = "ed25519",
            serverSignatureB64 = "",
        )
        assertNotNull(CameraXNodeExecutor.validateCaptureCaps("photo", null, CameraXNodeExecutor.MAX_PHOTO_BYTES + 1))
        assertNotNull(CameraXNodeExecutor.validateCaptureCaps("clip", 16, 1024))
        assertNull(CameraXNodeExecutor.validateCaptureCaps("clip", 15, CameraXNodeExecutor.MAX_CLIP_BYTES))

        val (capped, truncated) = ClipboardNodeExecutor.capUtf8Bytes("a".repeat(ClipboardNodeExecutor.MAX_CLIPBOARD_BYTES + 100))
        assertTrue(truncated)
        assertEquals(ClipboardNodeExecutor.MAX_CLIPBOARD_BYTES, capped.encodeToByteArray().size)

        assertTrue(ContactsAndDeviceCommandsExecutor.isAllowedOpenUrl("https://aura.example.com/path"))
        assertTrue(ContactsAndDeviceCommandsExecutor.isAllowedOpenUrl("http://localhost:8080"))
        assertFalse(ContactsAndDeviceCommandsExecutor.isAllowedOpenUrl("javascript:alert(1)"))
        assertFalse(ContactsAndDeviceCommandsExecutor.isAllowedOpenUrl("file:///etc/passwd"))
        assertFalse(ContactsAndDeviceCommandsExecutor.isAllowedOpenUrl("intent://foo#Intent;end"))

        val filters = listOf(NodeNotificationFilter("com.chat.app", "allow"))
        assertFalse(NotificationRelayFilter.shouldRelay("dev.aura.mobile", "dev.aura.mobile", filters))
        assertTrue(NotificationRelayFilter.shouldRelay("com.chat.app", "dev.aura.mobile", filters))
        assertFalse(NotificationRelayFilter.shouldRelay("com.other.app", "dev.aura.mobile", filters))

        val ev1 = NotificationRelayFilter.buildRelayedEvent("com.chat.app", "k1", 1_700_000_000_000L, "Hi", "a".repeat(20_000))
        val ev2 = NotificationRelayFilter.buildRelayedEvent("com.chat.app", "k1", 1_700_000_000_000L, "Hi", "a".repeat(20_000))
        assertEquals(ev1.dedupeKey, ev2.dedupeKey)
        assertTrue(ev1.payload.toString().encodeToByteArray().size <= NotificationRelayFilter.MAX_JSON_BYTES)

        val geo1 = LocationNodeExecutor.computeGeofenceDedupeKey("home", "arrive", 1_700_000_000_000L)
        val geo2 = LocationNodeExecutor.computeGeofenceDedupeKey("home", "arrive", 1_700_000_000_000L)
        assertEquals(geo1, geo2)

        assertEquals(
            "art_node_1",
            api.uploadArtifact(camCmd.intentId, camCmd.commandId, "image/jpeg", byteArrayOf(1, 2, 3)).artifactId,
        )
        assertEquals("int_cam", api.uploadedIntentId)
        assertEquals("cmd_cam", api.uploadedCommandId)
    }
}
