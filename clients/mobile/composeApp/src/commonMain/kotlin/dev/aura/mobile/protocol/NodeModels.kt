package dev.aura.mobile.protocol

import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject

@Serializable
data class NodeCapabilityRecord(
    @SerialName("device_id") val deviceId: String,
    @SerialName("capability_id") val capabilityId: String,
    @SerialName("os_supported") val osSupported: Boolean,
    @SerialName("os_permission") val osPermission: String,
    @SerialName("owner_enabled") val ownerEnabled: Boolean,
    val policy: String,
    @SerialName("default_policy") val defaultPolicy: String = policy,
    @SerialName("hazard_class") val hazardClass: String = "informational",
    @SerialName("config_json") val config: JsonObject = JsonObject(emptyMap()),
    @SerialName("manifest_sha256") val manifestSha256: String = "",
    @SerialName("manifest_drift") val manifestDrift: Boolean = false,
    @SerialName("pending_approval_token_id") val pendingApprovalTokenId: String = "",
)

@Serializable
data class NodeCapabilitiesResponse(
    @SerialName("device_id") val deviceId: String,
    val capabilities: List<NodeCapabilityRecord> = emptyList(),
)

@Serializable
data class NodeCapabilityEnableRequest(
    @SerialName("device_id") val deviceId: String? = null,
    val policy: String? = null,
    val config: JsonObject? = null,
)

@Serializable
data class NodeCapabilityEnableResponse(
    @SerialName("request_id") val requestId: String,
    @SerialName("approval_token_id") val approvalTokenId: String,
    @SerialName("device_id") val deviceId: String,
    @SerialName("capability_id") val capabilityId: String,
    val policy: String,
    @SerialName("manifest_sha256") val manifestSha256: String = "",
    val state: String,
)

@Serializable
data class NodeCapabilityDisableRequest(
    @SerialName("device_id") val deviceId: String? = null,
)

@Serializable
data class NodeCapabilityDisableResponse(
    @SerialName("device_id") val deviceId: String,
    @SerialName("capability_id") val capabilityId: String,
    @SerialName("owner_enabled") val ownerEnabled: Boolean,
)

@Serializable
data class NodeUsageLogEntry(
    val id: String,
    @SerialName("owner_id") val ownerId: String = "",
    @SerialName("device_id") val deviceId: String,
    @SerialName("capability_id") val capabilityId: String,
    val action: String,
    @SerialName("intent_id") val intentId: String = "",
    val status: String,
    @SerialName("visible_indicator") val visibleIndicator: Boolean = false,
    @SerialName("tainted_output") val taintedOutput: Boolean = false,
    @SerialName("summary_redacted") val summaryRedacted: String = "",
    @SerialName("artifact_id") val artifactId: String = "",
    @SerialName("requested_at") val requestedAt: String,
    @SerialName("completed_at") val completedAt: String = "",
)

@Serializable
data class NodeAuditResponse(
    val entries: List<NodeUsageLogEntry> = emptyList(),
)

@Serializable
data class NodeCommandFrame(
    @SerialName("protocol_version") val protocolVersion: String,
    @SerialName("intent_id") val intentId: String,
    @SerialName("command_id") val commandId: String,
    @SerialName("device_id") val deviceId: String,
    @SerialName("capability_id") val capabilityId: String,
    val action: String,
    val params: JsonElement = JsonObject(emptyMap()),
    @SerialName("visible_indicator") val visibleIndicator: Boolean = false,
    @SerialName("policy_mode") val policyMode: String = "ask_each_time",
    @SerialName("issued_at") val issuedAt: String,
    @SerialName("expires_at") val expiresAt: String,
    @SerialName("sig_alg") val sigAlg: String,
    @SerialName("server_signature_b64") val serverSignatureB64: String,
)

@Serializable
data class NodeCommandResultFrame(
    @SerialName("command_id") val commandId: String,
    @SerialName("intent_id") val intentId: String,
    val status: String,
    @SerialName("error_code") val errorCode: String? = null,
    @SerialName("error_message") val errorMessage: String? = null,
    @SerialName("visible_indicator_shown") val visibleIndicatorShown: Boolean = false,
    @SerialName("artifact_id") val artifactId: String? = null,
    val data: JsonElement? = null,
)

@Serializable
data class NodeEventFrame(
    @SerialName("protocol_version") val protocolVersion: String = "node.v1",
    @SerialName("event_kind") val eventKind: String,
    @SerialName("dedupe_key") val dedupeKey: String,
    @SerialName("occurred_at") val occurredAt: String,
    val payload: JsonObject = JsonObject(emptyMap()),
)

@Serializable
data class NodeEventBatchRequest(
    val events: List<NodeEventFrame>,
)

@Serializable
data class NodeEventAck(
    @SerialName("dedupe_key") val dedupeKey: String,
    val accepted: Boolean,
    val duplicate: Boolean = false,
    val code: String? = null,
)

@Serializable
data class NodeEventBatchResponse(
    val results: List<NodeEventAck> = emptyList(),
)

@Serializable
data class NodeArtifactUploadResponse(
    @SerialName("artifact_id") val artifactId: String,
    val sha256: String,
    @SerialName("media_type") val mediaType: String,
    @SerialName("size_bytes") val sizeBytes: Long,
)

sealed class NodeLeaseVerifyResult {
    data object Valid : NodeLeaseVerifyResult()
    data class Rejected(val code: String, val reason: String) : NodeLeaseVerifyResult()
}

class NodeReplayCache(private val maxEntries: Int = 2048) {
    private val seen = LinkedHashMap<String, Long>()

    fun claim(intentId: String, expiresAtEpochMs: Long, nowEpochMs: Long): Boolean {
        val it = seen.entries.iterator()
        while (it.hasNext()) {
            if (it.next().value <= nowEpochMs) {
                it.remove()
            }
        }
        if (seen.containsKey(intentId)) {
            return false
        }
        if (seen.size >= maxEntries) {
            return false
        }
        seen[intentId] = expiresAtEpochMs + 60_000L
        return true
    }
}

object NodeCommandLeaseVerifier {
    private const val MAX_LEASE_MS = 60_000L

    fun canonicalPayload(cmd: NodeCommandFrame, canonicalParamsJson: String): ByteArray {
        val paramsHash = HexCodec.encodeLower(PlatformCrypto.sha256(canonicalParamsJson.encodeToByteArray()))
        val joined = listOf(
            "aura-node-cmd-v1",
            cmd.deviceId,
            cmd.intentId,
            cmd.capabilityId,
            cmd.action,
            paramsHash,
            cmd.issuedAt,
            cmd.expiresAt,
        ).joinToString("\u0000")
        return joined.encodeToByteArray()
    }

    fun verify(
        cmd: NodeCommandFrame,
        expectedDeviceId: String,
        canonicalParamsJson: String,
        serverPubKey32: ByteArray,
        issuedAtEpochMs: Long,
        expiresAtEpochMs: Long,
        nowEpochMs: Long,
        replayCache: NodeReplayCache? = null,
    ): NodeLeaseVerifyResult {
        if (cmd.protocolVersion != "node.v1") {
            return NodeLeaseVerifyResult.Rejected("invalid_command_lease", "unsupported protocol_version")
        }
        if (cmd.intentId.isBlank() || cmd.commandId.isBlank() || cmd.deviceId.isBlank()) {
            return NodeLeaseVerifyResult.Rejected("invalid_command_lease", "missing required identifiers")
        }
        if (expectedDeviceId.isNotBlank() && cmd.deviceId != expectedDeviceId) {
            return NodeLeaseVerifyResult.Rejected("invalid_command_lease", "device_id mismatch")
        }
        val ttlMs = expiresAtEpochMs - issuedAtEpochMs
        if (ttlMs <= 0L || ttlMs > MAX_LEASE_MS) {
            return NodeLeaseVerifyResult.Rejected("lease_expired", "lease TTL exceeds 60s ceiling")
        }
        if (nowEpochMs >= expiresAtEpochMs) {
            return NodeLeaseVerifyResult.Rejected("lease_expired", "command lease expired")
        }
        val sig = runCatching { PlatformCrypto.base64Decode(cmd.serverSignatureB64) }.getOrNull()
            ?: return NodeLeaseVerifyResult.Rejected("invalid_signature", "invalid base64 signature")
        val payload = canonicalPayload(cmd, canonicalParamsJson)
        when (cmd.sigAlg) {
            "ed25519" -> {
                if (serverPubKey32.size != 32 || sig.size != 64 || !PlatformCrypto.verifyEd25519(serverPubKey32, payload, sig)) {
                    return NodeLeaseVerifyResult.Rejected("invalid_signature", "ed25519 verification failed")
                }
            }
            else -> return NodeLeaseVerifyResult.Rejected("unsupported_sig_alg", "unsupported sig_alg: ${cmd.sigAlg}")
        }
        if (replayCache != null && !replayCache.claim(cmd.intentId, expiresAtEpochMs, nowEpochMs)) {
            return NodeLeaseVerifyResult.Rejected("lease_replayed", "intent_id already executed")
        }
        return NodeLeaseVerifyResult.Valid
    }
}
