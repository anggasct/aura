package dev.aura.mobile

import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.node.NodeApiPort
import dev.aura.mobile.node.NodeRuntimeController
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.NodeArtifactUploadResponse
import dev.aura.mobile.protocol.NodeCapabilitiesResponse
import dev.aura.mobile.protocol.NodeCapabilityDisableResponse
import dev.aura.mobile.protocol.NodeCapabilityEnableResponse
import dev.aura.mobile.protocol.NodeCapabilityRecord
import dev.aura.mobile.protocol.NodeCommandFrame
import dev.aura.mobile.protocol.NodeCommandLeaseVerifier
import dev.aura.mobile.protocol.NodeCommandResultFrame
import dev.aura.mobile.protocol.NodeEventAck
import dev.aura.mobile.protocol.NodeEventBatchResponse
import dev.aura.mobile.protocol.NodeEventFrame
import dev.aura.mobile.protocol.NodeUsageLogEntry
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.bouncycastle.crypto.params.Ed25519PrivateKeyParameters
import org.bouncycastle.crypto.signers.Ed25519Signer
import java.security.SecureRandom
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

private class FakeNodeLocalStore : AuraLocalStore {
    val nodeEvents = linkedMapOf<String, NodeEventFrame>()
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
    override suspend fun enqueueNodeEvent(event: NodeEventFrame) {
        nodeEvents.putIfAbsent(event.dedupeKey, event)
    }
    override suspend fun listPendingNodeEvents(limit: Int): List<NodeEventFrame> =
        nodeEvents.values.take(limit)
    override suspend fun deleteNodeEvent(dedupeKey: String) {
        nodeEvents.remove(dedupeKey)
    }
    override suspend fun wipeAll() {
        nodeEvents.clear()
    }
}

private class FakeNodeApiPort : NodeApiPort {
    val capabilities = mutableListOf(
        NodeCapabilityRecord(
            deviceId = "devmob000001",
            capabilityId = "camera.capture",
            osSupported = true,
            osPermission = "granted",
            ownerEnabled = false,
            policy = "ask_each_time",
        ),
        NodeCapabilityRecord(
            deviceId = "devmob000001",
            capabilityId = "messages.send",
            osSupported = true,
            osPermission = "granted",
            ownerEnabled = false,
            policy = "ask_each_time",
        ),
    )
    val auditEntries = listOf(
        NodeUsageLogEntry(
            id = "nlog_1",
            deviceId = "devmob000001",
            capabilityId = "camera.capture",
            action = "photo",
            status = "succeeded",
            visibleIndicator = true,
            requestedAt = "2026-12-19T10:00:00Z",
        ),
    )
    val flushedBatches = mutableListOf<List<NodeEventFrame>>()
    var lastRequestedPolicy: String? = null

    override suspend fun getCapabilities(deviceId: String?): NodeCapabilitiesResponse =
        NodeCapabilitiesResponse(deviceId = "devmob000001", capabilities = capabilities.toList())

    override suspend fun enableCapability(capabilityId: String, policy: String?, config: JsonObject?): NodeCapabilityEnableResponse {
        lastRequestedPolicy = policy
        return NodeCapabilityEnableResponse(
            requestId = "nreq_1",
            approvalTokenId = "aprncap_biometric_1",
            deviceId = "devmob000001",
            capabilityId = capabilityId,
            policy = policy ?: "ask_each_time",
            state = "pending",
        )
    }

    override suspend fun disableCapability(capabilityId: String): NodeCapabilityDisableResponse =
        NodeCapabilityDisableResponse(deviceId = "devmob000001", capabilityId = capabilityId, ownerEnabled = false)

    override suspend fun getAudit(deviceId: String?, capability: String?, limit: Int): List<NodeUsageLogEntry> =
        auditEntries.take(limit)

    override suspend fun uploadArtifact(intentId: String, commandId: String, mediaType: String, bytes: ByteArray): NodeArtifactUploadResponse =
        NodeArtifactUploadResponse("art_1", "abc", mediaType, bytes.size.toLong())

    override suspend fun postEvents(events: List<NodeEventFrame>): NodeEventBatchResponse {
        flushedBatches += events
        return NodeEventBatchResponse(events.map { NodeEventAck(it.dedupeKey, accepted = true) })
    }
}

class NodeRuntimeAndUiTest {
    private fun generateEd25519Pair(): Pair<Ed25519PrivateKeyParameters, ByteArray> {
        val priv = Ed25519PrivateKeyParameters(SecureRandom())
        val pub = priv.generatePublicKey().encoded
        return priv to pub
    }

    private fun signEd25519(priv: Ed25519PrivateKeyParameters, payload: ByteArray): String {
        val signer = Ed25519Signer()
        signer.init(true, priv)
        signer.update(payload, 0, payload.size)
        return PlatformCrypto.base64Encode(signer.generateSignature())
    }

    @Test
    fun capabilitiesOptInTriggersBiometricSheetAndDisableClearsImmediately() = runBlocking {
        val (_, pub) = generateEd25519Pair()
        val api = FakeNodeApiPort()
        val store = FakeNodeLocalStore()
        val controller = NodeRuntimeController(api, store, "devmob000001", pub, clockEpochMs = { 1_000_000L })

        controller.refreshCapabilities()
        assertEquals(2, controller.state.value.capabilities.size)

        val enableResp = controller.requestEnableCapability("camera.capture", "ask_each_time")
        assertEquals("aprncap_biometric_1", enableResp.approvalTokenId)
        assertEquals("aprncap_biometric_1", controller.state.value.pendingBiometricTokenId)

        controller.clearPendingBiometricSheet()
        assertNull(controller.state.value.pendingBiometricTokenId)

        controller.requestEnableCapability("messages.send", "allowed")
        assertEquals("ask_each_time", api.lastRequestedPolicy)

        controller.disableCapability("camera.capture")
        assertFalse(controller.state.value.capabilities.first { it.capabilityId == "camera.capture" }.ownerEnabled)

        controller.refreshAudit()
        assertEquals(1, controller.state.value.auditEntries.size)
        assertEquals("camera.capture", controller.state.value.auditEntries.first().capabilityId)
    }

    @Test
    fun commandLeaseVerificationVisibleUseBannerAndReplayGuard() {
        val (priv, pub) = generateEd25519Pair()
        val api = FakeNodeApiPort()
        val store = FakeNodeLocalStore()
        var nowMs = 1_700_000_005_000L
        val controller = NodeRuntimeController(api, store, "devmob000001", pub, clockEpochMs = { nowMs })

        val issuedMs = 1_700_000_000_000L
        val expiresMs = 1_700_000_020_000L
        val baseCmd = NodeCommandFrame(
            protocolVersion = "node.v1",
            intentId = "int_mobile_1",
            commandId = "cmd_mobile_1",
            deviceId = "devmob000001",
            capabilityId = "camera.capture",
            action = "photo",
            visibleIndicator = true,
            policyMode = "while_in_use",
            issuedAt = "2026-12-19T10:00:00Z",
            expiresAt = "2026-12-19T10:00:20Z",
            sigAlg = "ed25519",
            serverSignatureB64 = "",
        )
        val signedCmd = baseCmd.copy(
            serverSignatureB64 = signEd25519(priv, NodeCommandLeaseVerifier.canonicalPayload(baseCmd, "{}")),
        )

        var bannerWasActiveDuringExec = false
        val okRes = controller.handleIncomingCommand(
            cmd = signedCmd,
            canonicalParamsJson = "{}",
            issuedAtEpochMs = issuedMs,
            expiresAtEpochMs = expiresMs,
            appForeground = true,
        ) { cmd ->
            bannerWasActiveDuringExec = controller.state.value.visibleUse.active &&
                controller.state.value.visibleUse.capabilityId == "camera.capture"
            NodeCommandResultFrame(cmd.commandId, cmd.intentId, "succeeded", artifactId = "art_1")
        }
        assertEquals("succeeded", okRes.status)
        assertTrue(okRes.visibleIndicatorShown)
        assertTrue(bannerWasActiveDuringExec)
        assertFalse(controller.state.value.visibleUse.active)

        val replayRes = controller.handleIncomingCommand(
            cmd = signedCmd,
            canonicalParamsJson = "{}",
            issuedAtEpochMs = issuedMs,
            expiresAtEpochMs = expiresMs,
            appForeground = true,
        ) { cmd -> NodeCommandResultFrame(cmd.commandId, cmd.intentId, "succeeded") }
        assertEquals("denied", replayRes.status)
        assertEquals("lease_replayed", replayRes.errorCode)

        val wrongDevice = baseCmd.copy(intentId = "int_wrong_dev", deviceId = "otherdev0001")
        val wrongDevSigned = wrongDevice.copy(
            serverSignatureB64 = signEd25519(priv, NodeCommandLeaseVerifier.canonicalPayload(wrongDevice, "{}")),
        )
        val wrongDevRes = controller.handleIncomingCommand(
            cmd = wrongDevSigned,
            canonicalParamsJson = "{}",
            issuedAtEpochMs = issuedMs,
            expiresAtEpochMs = expiresMs,
            appForeground = true,
        ) { cmd -> NodeCommandResultFrame(cmd.commandId, cmd.intentId, "succeeded") }
        assertEquals("denied", wrongDevRes.status)
        assertEquals("invalid_command_lease", wrongDevRes.errorCode)

        val badAlg = signedCmd.copy(intentId = "int_bad_alg", sigAlg = "ml_dsa_65")
        val algRes = controller.handleIncomingCommand(
            cmd = badAlg,
            canonicalParamsJson = "{}",
            issuedAtEpochMs = issuedMs,
            expiresAtEpochMs = expiresMs,
            appForeground = true,
        ) { cmd -> NodeCommandResultFrame(cmd.commandId, cmd.intentId, "succeeded") }
        assertEquals("denied", algRes.status)
        assertEquals("unsupported_sig_alg", algRes.errorCode)

        nowMs = expiresMs + 1_000L
        val expCmd = baseCmd.copy(intentId = "int_exp")
        val expSigned = expCmd.copy(
            serverSignatureB64 = signEd25519(priv, NodeCommandLeaseVerifier.canonicalPayload(expCmd, "{}")),
        )
        val expRes = controller.handleIncomingCommand(
            cmd = expSigned,
            canonicalParamsJson = "{}",
            issuedAtEpochMs = issuedMs,
            expiresAtEpochMs = expiresMs,
            appForeground = true,
        ) { cmd -> NodeCommandResultFrame(cmd.commandId, cmd.intentId, "succeeded") }
        assertEquals("denied", expRes.status)
        assertEquals("lease_expired", expRes.errorCode)
    }

    @Test
    fun offlineEventOutboxBuffersAndFlushesOnReconnect() = runBlocking {
        val (_, pub) = generateEd25519Pair()
        val api = FakeNodeApiPort()
        val store = FakeNodeLocalStore()
        val controller = NodeRuntimeController(api, store, "devmob000001", pub, clockEpochMs = { System.currentTimeMillis() })

        controller.enqueueOfflineEvent(
            NodeEventFrame(
                eventKind = "location.arrive",
                dedupeKey = "dk-home-1",
                occurredAt = "2026-12-19T10:00:00Z",
                payload = JsonObject(mapOf("place" to JsonPrimitive("home"))),
            ),
        )
        controller.enqueueOfflineEvent(
            NodeEventFrame(
                eventKind = "notification.relayed",
                dedupeKey = "dk-notif-1",
                occurredAt = "2026-12-19T10:01:00Z",
                payload = JsonObject(mapOf("app" to JsonPrimitive("sms"))),
            ),
        )
        assertEquals(2, store.nodeEvents.size)

        val flushed = controller.flushOfflineEvents()
        assertEquals(2, flushed)
        assertTrue(store.nodeEvents.isEmpty())
        assertEquals(1, api.flushedBatches.size)
        assertEquals(2, api.flushedBatches.first().size)
    }
}
