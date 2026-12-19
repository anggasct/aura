package dev.aura.mobile.node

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
import dev.aura.mobile.protocol.NodeLeaseVerifyResult
import dev.aura.mobile.protocol.NodePolicyUpdatedPayload
import dev.aura.mobile.protocol.NodeReplayCache
import dev.aura.mobile.protocol.NodeUsageLogEntry
import dev.aura.mobile.storage.AuraLocalStore
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.serialization.json.JsonObject

interface NodeApiPort {
    suspend fun getCapabilities(deviceId: String? = null): NodeCapabilitiesResponse
    suspend fun enableCapability(capabilityId: String, policy: String?, config: JsonObject?): NodeCapabilityEnableResponse
    suspend fun disableCapability(capabilityId: String): NodeCapabilityDisableResponse
    suspend fun getAudit(deviceId: String? = null, capability: String? = null, limit: Int = 50): List<NodeUsageLogEntry>
    suspend fun uploadArtifact(intentId: String, commandId: String, mediaType: String, bytes: ByteArray): NodeArtifactUploadResponse
    suspend fun postEvents(events: List<NodeEventFrame>): NodeEventBatchResponse
}

data class VisibleUseState(
    val active: Boolean = false,
    val capabilityId: String = "",
    val label: String = "",
)

data class DeviceCapabilitiesUiState(
    val deviceId: String = "",
    val capabilities: List<NodeCapabilityRecord> = emptyList(),
    val auditEntries: List<NodeUsageLogEntry> = emptyList(),
    val visibleUse: VisibleUseState = VisibleUseState(),
    val pendingBiometricTokenId: String? = null,
    val errorMessage: String? = null,
)

class NodeRuntimeController(
    private val api: NodeApiPort,
    private val localStore: AuraLocalStore,
    private val deviceId: String,
    private val serverPubKey32: ByteArray,
    private val clockEpochMs: () -> Long,
    private val replayCache: NodeReplayCache = NodeReplayCache(),
) {
    private val _state = MutableStateFlow(DeviceCapabilitiesUiState())
    val state: StateFlow<DeviceCapabilitiesUiState> = _state.asStateFlow()

    suspend fun refreshCapabilities() {
        val resp = api.getCapabilities()
        _state.update {
            it.copy(deviceId = resp.deviceId, capabilities = resp.capabilities, errorMessage = null)
        }
    }

    suspend fun refreshAudit(limit: Int = 50) {
        val entries = api.getAudit(limit = limit)
        _state.update { it.copy(auditEntries = entries, errorMessage = null) }
    }

    suspend fun requestEnableCapability(
        capabilityId: String,
        policy: String?,
        config: JsonObject? = null,
    ): NodeCapabilityEnableResponse {
        val effectivePolicy = if (capabilityId == "messages.send") "ask_each_time" else policy
        val resp = api.enableCapability(capabilityId, effectivePolicy, config)
        _state.update { current ->
            val updated = current.capabilities.map { cap ->
                if (cap.capabilityId == capabilityId) {
                    cap.copy(policy = resp.policy, pendingApprovalTokenId = resp.approvalTokenId)
                } else {
                    cap
                }
            }
            current.copy(
                capabilities = updated,
                pendingBiometricTokenId = resp.approvalTokenId,
                errorMessage = null,
            )
        }
        return resp
    }

    suspend fun disableCapability(capabilityId: String): NodeCapabilityDisableResponse {
        val resp = api.disableCapability(capabilityId)
        _state.update { current ->
            val updated = current.capabilities.map { cap ->
                if (cap.capabilityId == capabilityId) {
                    cap.copy(ownerEnabled = false, pendingApprovalTokenId = "")
                } else {
                    cap
                }
            }
            current.copy(capabilities = updated, errorMessage = null)
        }
        return resp
    }

    fun clearPendingBiometricSheet() {
        _state.update { it.copy(pendingBiometricTokenId = null) }
    }

    fun setVisibleUse(capabilityId: String, active: Boolean) {
        val label = when (capabilityId) {
            "camera.capture" -> "Aura is using Camera"
            "screen.snapshot" -> "Aura is capturing Screen"
            "location.current", "location.places" -> "Aura is reading Location"
            else -> "Aura is using $capabilityId"
        }
        _state.update {
            it.copy(
                visibleUse = if (active) VisibleUseState(true, capabilityId, label) else VisibleUseState(),
            )
        }
    }

    fun handleIncomingCommand(
        cmd: NodeCommandFrame,
        canonicalParamsJson: String,
        issuedAtEpochMs: Long,
        expiresAtEpochMs: Long,
        appForeground: Boolean,
        executor: (NodeCommandFrame) -> NodeCommandResultFrame,
    ): NodeCommandResultFrame {
        val verify = NodeCommandLeaseVerifier.verify(
            cmd = cmd,
            expectedDeviceId = deviceId,
            canonicalParamsJson = canonicalParamsJson,
            serverPubKey32 = serverPubKey32,
            issuedAtEpochMs = issuedAtEpochMs,
            expiresAtEpochMs = expiresAtEpochMs,
            nowEpochMs = clockEpochMs(),
            replayCache = replayCache,
        )
        if (verify is NodeLeaseVerifyResult.Rejected) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "denied",
                errorCode = verify.code,
                errorMessage = verify.reason,
            )
        }
        if (cmd.policyMode == "while_in_use" && !appForeground) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "foreground_required",
                errorCode = "node_not_in_use",
                errorMessage = "app must be in foreground",
            )
        }
        if (cmd.visibleIndicator) {
            setVisibleUse(cmd.capabilityId, true)
        }
        return try {
            executor(cmd).copy(visibleIndicatorShown = cmd.visibleIndicator)
        } finally {
            if (cmd.visibleIndicator) {
                setVisibleUse(cmd.capabilityId, false)
            }
        }
    }

    suspend fun handleIncomingCommandSuspend(
        cmd: NodeCommandFrame,
        canonicalParamsJson: String,
        issuedAtEpochMs: Long,
        expiresAtEpochMs: Long,
        appForeground: Boolean,
        executor: suspend (NodeCommandFrame) -> NodeCommandResultFrame,
    ): NodeCommandResultFrame {
        val verify = NodeCommandLeaseVerifier.verify(
            cmd = cmd,
            expectedDeviceId = deviceId,
            canonicalParamsJson = canonicalParamsJson,
            serverPubKey32 = serverPubKey32,
            issuedAtEpochMs = issuedAtEpochMs,
            expiresAtEpochMs = expiresAtEpochMs,
            nowEpochMs = clockEpochMs(),
            replayCache = replayCache,
        )
        if (verify is NodeLeaseVerifyResult.Rejected) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "denied",
                errorCode = verify.code,
                errorMessage = verify.reason,
            )
        }
        if (cmd.policyMode == "while_in_use" && !appForeground) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "foreground_required",
                errorCode = "node_not_in_use",
                errorMessage = "app must be in foreground",
            )
        }
        if (cmd.visibleIndicator) {
            setVisibleUse(cmd.capabilityId, true)
        }
        return try {
            executor(cmd).copy(visibleIndicatorShown = cmd.visibleIndicator)
        } finally {
            if (cmd.visibleIndicator) {
                setVisibleUse(cmd.capabilityId, false)
            }
        }
    }

    fun applyPolicyUpdate(payload: NodePolicyUpdatedPayload): Boolean {
        val drift = payload.reason == "manifest_drift"
        val byId = payload.capabilities.associateBy { it.id }
        _state.update { current ->
            val updated = current.capabilities.map { cap ->
                val incoming = byId[cap.capabilityId] ?: return@map cap
                cap.copy(
                    ownerEnabled = incoming.ownerEnabled,
                    policy = incoming.policy,
                    manifestSha256 = incoming.manifestSha256.ifBlank { cap.manifestSha256 },
                    manifestDrift = drift || cap.manifestDrift,
                )
            }
            current.copy(
                capabilities = updated,
                errorMessage = if (drift) "Device capability manifest drifted — re-approve affected capabilities." else current.errorMessage,
            )
        }
        return drift
    }

    suspend fun acknowledgeEvent(dedupeKey: String) {
        if (dedupeKey.isNotBlank()) {
            localStore.deleteNodeEvent(dedupeKey)
        }
    }

    suspend fun enqueueOfflineEvent(event: NodeEventFrame) {
        localStore.enqueueNodeEvent(event)
    }

    suspend fun flushOfflineEvents(): Int {
        val queued = localStore.listPendingNodeEvents(100)
        if (queued.isEmpty()) return 0
        val resp = api.postEvents(queued)
        var flushed = 0
        for (ack in resp.results) {
            if (ack.accepted) {
                localStore.deleteNodeEvent(ack.dedupeKey)
                flushed++
            }
        }
        return flushed
    }
}
