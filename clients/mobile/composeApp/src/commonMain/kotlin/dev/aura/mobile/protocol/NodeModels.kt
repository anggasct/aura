package dev.aura.mobile.protocol

import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNames
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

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

@Serializable
data class NodeEdgeFeatures(
    @SerialName("local_slm") val localSlm: Boolean = false,
    @SerialName("offline_triage") val offlineTriage: Boolean = false,
    val models: List<String> = emptyList(),
)

@Serializable
data class NodeManifestCapability(
    val id: String,
    @SerialName("os_supported") val osSupported: Boolean,
    @SerialName("os_permission") val osPermission: String,
    @SerialName("hazard_class") val hazardClass: String = "",
    val constraints: JsonElement? = null,
)

@Serializable
data class NodeManifestPayload(
    @SerialName("protocol_version") val protocolVersion: String = "node.v1",
    @SerialName("node_class") val nodeClass: String = "mobile",
    @SerialName("os_platform") val osPlatform: String = "android",
    @SerialName("os_version") val osVersion: String = "",
    @SerialName("app_version") val appVersion: String = "",
    @SerialName("app_foreground") val appForeground: Boolean = true,
    @SerialName("edge_features") val edgeFeatures: NodeEdgeFeatures = NodeEdgeFeatures(),
    val capabilities: List<NodeManifestCapability> = emptyList(),
)

@Serializable
data class NodeForegroundUpdatePayload(
    @SerialName("app_foreground") val appForeground: Boolean,
    @SerialName("active_surface_at") val activeSurfaceAt: String = "",
)

@Serializable
data class NodePolicyUpdatedCapability(
    val id: String,
    @SerialName("owner_enabled") val ownerEnabled: Boolean = false,
    val policy: String = "ask_each_time",
    val config: JsonElement? = null,
    @SerialName("manifest_sha256") val manifestSha256: String = "",
)

@Serializable
data class NodePolicyUpdatedPayload(
    @SerialName("device_id") val deviceId: String = "",
    val capabilities: List<NodePolicyUpdatedCapability> = emptyList(),
    val reason: String = "",
)

@Serializable
data class NodeGeofence(
    @SerialName("place_id") val placeId: String,
    val name: String,
    val latitude: Double,
    val longitude: Double,
    @SerialName("radius_meters") val radiusMeters: Double,
    @SerialName("updated_at_ms") val updatedAtMs: Long = 0L,
)

@Serializable
data class NodeNotificationFilter(
    @SerialName("package_name") val packageName: String,
    val mode: String,
    @SerialName("updated_at_ms") val updatedAtMs: Long = 0L,
)

@Serializable
data class IssuePairCodeRequest(
    @SerialName("requested_role") val requestedRole: String = "companion",
    @SerialName("include_mesh") val includeMesh: Boolean = false,
    @SerialName("suggested_name") val suggestedName: String? = null,
)

@Serializable
data class IssuePairCodeResponse(
    @SerialName("code_id") val codeId: String = "",
    val code: String = "",
    val link: String = "",
    val uri: String = "",
    @SerialName("phone_ready") val phoneReady: Boolean = false,
    @SerialName("relay_url") val relayUrl: String = "",
    @SerialName("relay_route_id") val relayRouteId: String = "",
    @SerialName("transport_mode") val transportMode: String = "",
    @SerialName("cli_command") val cliCommand: String = "",
    @SerialName("requested_role") val requestedRole: String = "companion",
    @SerialName("include_mesh") val includeMesh: Boolean = false,
    val fingerprint: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
)

@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class NodeWorkspaceSummary(
    @JsonNames("alias")
    @SerialName("workspace_alias") val alias: String = "",
    val label: String = "",
    @SerialName("root_path") val rootPath: String = "",
    @SerialName("read_only") val readOnly: Boolean = false,
    @SerialName("sandbox_posture") val sandboxPosture: String = "host_os_core",
    @SerialName("owner_enabled") val ownerEnabled: Boolean = false,
    @SerialName("manifest_sha256") val manifestSha256: String = "",
) {
    val displayLabel: String
        get() = label.ifBlank { alias }
}

@Serializable
data class NodeTargetItem(
    @SerialName("device_id") val deviceId: String,
    val name: String = "",
    @SerialName("device_role") val deviceRole: String = "companion",
    @SerialName("os_platform") val osPlatform: String = "",
    val online: Boolean = false,
    @SerialName("remote_exec_enabled") val remoteExecEnabled: Boolean = false,
    @SerialName("panic_halted") val panicHalted: Boolean = false,
    @SerialName("sandbox_posture") val sandboxPosture: String = "host_os_core",
    @SerialName("manifest_drift") val manifestDrift: Boolean = false,
    @SerialName("last_heartbeat_at") val lastHeartbeatAt: String = "",
    @SerialName("mesh_node_id") val meshNodeId: String = "",
    @SerialName("mesh_status") val meshStatus: String = "",
    @SerialName("approved_capabilities") val approvedCapabilities: List<String> = emptyList(),
    val workspaces: List<NodeWorkspaceSummary> = emptyList(),
) {
    val displayName: String
        get() = name.ifBlank { deviceId }

    val normalizedRole: String
        get() = when (deviceRole.trim().lowercase()) {
            "station", "primary" -> "station"
            "executor" -> "executor"
            "standalone" -> "standalone"
            "web" -> "web"
            else -> "companion"
        }

    val roleLabel: String
        get() = when (normalizedRole) {
            "station" -> "Primary Station"
            "executor" -> "Executor"
            "standalone" -> "Standalone"
            "web" -> "Web"
            else -> "Companion"
        }

    val isWebPlatform: Boolean
        get() = osPlatform.trim().equals("web", ignoreCase = true) || normalizedRole == "web"

    val isComputeNode: Boolean
        get() = !isWebPlatform && (
            normalizedRole == "station" ||
                normalizedRole == "executor" ||
                normalizedRole == "standalone" ||
                remoteExecEnabled
            )

    val isSelectableRemoteTarget: Boolean
        get() = !isWebPlatform && (remoteExecEnabled || normalizedRole == "executor" || normalizedRole == "standalone")

    val approvedWorkspaces: List<NodeWorkspaceSummary>
        get() = workspaces.filter { it.ownerEnabled }

    val isReadyForExecution: Boolean
        get() = !isWebPlatform && online && !panicHalted && remoteExecEnabled && !manifestDrift
}

fun filterComputeNodeTargets(targets: List<NodeTargetItem>): List<NodeTargetItem> =
    targets.filter { it.isComputeNode }

@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class NodeTargetsResponse(
    @JsonNames("nodes")
    val targets: List<NodeTargetItem> = emptyList(),
)

@Serializable
data class NodePresenceChangedPayload(
    @SerialName("device_id") val deviceId: String,
    val name: String = "",
    @SerialName("device_role") val deviceRole: String = "",
    val online: Boolean = false,
    @SerialName("remote_exec_enabled") val remoteExecEnabled: Boolean = false,
    @SerialName("panic_halted") val panicHalted: Boolean = false,
    @SerialName("sandbox_posture") val sandboxPosture: String = "",
    @SerialName("manifest_drift") val manifestDrift: Boolean? = null,
    val workspaces: List<NodeWorkspaceSummary>? = null,
)

@Serializable
data class NodeWorkspaceApproveResponse(
    @SerialName("approval_token_id") val approvalTokenId: String = "",
    @SerialName("device_id") val deviceId: String = "",
    @SerialName("workspace_alias") val workspaceAlias: String = "",
    val state: String = "pending",
)

@Serializable
data class NodeWorkspaceDisableResponse(
    @SerialName("device_id") val deviceId: String = "",
    @SerialName("workspace_alias") val workspaceAlias: String = "",
    @SerialName("owner_enabled") val ownerEnabled: Boolean = false,
)

@Serializable
data class NodePanicResponse(
    @SerialName("device_id") val deviceId: String = "",
    @SerialName("panic_halted") val panicHalted: Boolean = true,
)

@Serializable
data class NodeResumeRequest(
    @SerialName("request_digest") val requestDigest: String,
    @SerialName("preview_digest") val previewDigest: String,
    @SerialName("unlock_proof") val unlockProof: UnlockProof,
)

@Serializable
data class NodeResumeResponse(
    @SerialName("device_id") val deviceId: String = "",
    @SerialName("panic_halted") val panicHalted: Boolean = false,
)

fun canonicalizeJsonElement(element: JsonElement?): String {
    if (element == null || element is JsonNull) return "{}"
    return buildCanonicalJson(element)
}

private fun buildCanonicalJson(el: JsonElement): String = when (el) {
    is JsonNull -> "null"
    is JsonPrimitive -> if (el.isString) escapeGoJsonString(el.toString()) else el.toString()
    is JsonArray -> el.joinToString(prefix = "[", postfix = "]", separator = ",") { buildCanonicalJson(it) }
    is JsonObject -> el.entries
        .sortedBy { it.key }
        .joinToString(prefix = "{", postfix = "}", separator = ",") { (k, v) ->
            "${escapeGoJsonString(JsonPrimitive(k).toString())}:${buildCanonicalJson(v)}"
        }
}

private fun escapeGoJsonString(quoted: String): String {
    val sb = StringBuilder(quoted.length)
    for (ch in quoted) {
        when (ch) {
            '<' -> sb.append("\\u003c")
            '>' -> sb.append("\\u003e")
            '&' -> sb.append("\\u0026")
            '\u2028' -> sb.append("\\u2028")
            '\u2029' -> sb.append("\\u2029")
            else -> sb.append(ch)
        }
    }
    return sb.toString()
}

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
