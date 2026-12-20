package dev.aura.mobile.ui.state

import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ExecutionTarget
import dev.aura.mobile.protocol.IssuePairCodeResponse
import dev.aura.mobile.protocol.NodePresenceChangedPayload
import dev.aura.mobile.protocol.NodeTargetItem

enum class AddNodeRoleOption(
    val title: String,
    val badge: String,
    val description: String,
    val requestedRole: String,
    val includeMesh: Boolean,
) {
    EXECUTOR(
        title = "Executor Node",
        badge = "Lightweight",
        description = "Zero local LLM or database. Executes authorized remote workspace tasks over an outbound tunnel.",
        requestedRole = "executor",
        includeMesh = false,
    ),
    STANDALONE_MESH(
        title = "Standalone + E2EE Mesh",
        badge = "Offline + Sync",
        description = "Runs a full local Aura backend with E2EE Mesh standby sync (single-leader fenced) and optional remote execution.",
        requestedRole = "standalone",
        includeMesh = true,
    ),
    COMPANION(
        title = "Companion",
        badge = "Senses & Hands",
        description = "Mobile phone, tablet, or sensor-only companion device.",
        requestedRole = "companion",
        includeMesh = false,
    ),
}

data class AddNodeWizardState(
    val visible: Boolean = false,
    val selectedRole: AddNodeRoleOption = AddNodeRoleOption.EXECUTOR,
    val suggestedName: String = "",
    val loading: Boolean = false,
    val error: String? = null,
    val issuedCode: IssuePairCodeResponse? = null,
)

enum class DevicesAndNodesTab(val label: String) {
    ALL_NODES("All Nodes"),
    THIS_DEVICE("This Device"),
    ACTIVITY_LOG("Activity Log"),
}

enum class ActiveNodesTab(val label: String) {
    REMOTE_TARGETS("Remote Targets"),
    SPATIAL_BUS("Spatial Bus"),
}

enum class RemoteTargetStatus {
    STATION,
    ONLINE,
    OFFLINE,
    HALTED,
    DRIFT,
    UNAPPROVED,
}

data class ComposerTargetState(
    val target: ExecutionTarget = ExecutionTarget.Station,
    val node: NodeTargetItem? = null,
    val status: RemoteTargetStatus = RemoteTargetStatus.STATION,
    val sendBlocked: Boolean = false,
    val chipLabel: String = "",
    val blockReason: String? = null,
) {
    val isRemote: Boolean get() = target.isRemoteNode
}

fun resolveComposerTargetState(
    target: ExecutionTarget,
    nodeTargets: List<NodeTargetItem>,
): ComposerTargetState {
    if (!target.isRemoteNode) {
        return ComposerTargetState(
            target = ExecutionTarget.Station,
            node = null,
            status = RemoteTargetStatus.STATION,
            sendBlocked = false,
            chipLabel = "",
            blockReason = null,
        )
    }
    val deviceId = target.deviceId.orEmpty()
    val node = nodeTargets.firstOrNull { it.deviceId == deviceId }
    val name = node?.displayName ?: deviceId
    val workspace = target.workspaceAlias?.takeIf { it.isNotBlank() }
        ?: node?.approvedWorkspaces?.singleOrNull()?.alias

    if (node == null || !node.online) {
        return ComposerTargetState(
            target = target,
            node = node,
            status = RemoteTargetStatus.OFFLINE,
            sendBlocked = true,
            chipLabel = "$name · Offline",
            blockReason = "$name is offline. Remote execution fails closed and will not run on Primary Station.",
        )
    }
    if (node.panicHalted) {
        return ComposerTargetState(
            target = target,
            node = node,
            status = RemoteTargetStatus.HALTED,
            sendBlocked = true,
            chipLabel = "$name · Halted",
            blockReason = "$name is halted by Panic Kill-Switch. Resume with biometrics or switch to Station.",
        )
    }
    if (node.manifestDrift) {
        return ComposerTargetState(
            target = target,
            node = node,
            status = RemoteTargetStatus.DRIFT,
            sendBlocked = true,
            chipLabel = "$name · Drift",
            blockReason = "$name workspace configuration changed. Re-approve workspaces in Devices & Nodes.",
        )
    }
    if (!node.remoteExecEnabled) {
        return ComposerTargetState(
            target = target,
            node = node,
            status = RemoteTargetStatus.UNAPPROVED,
            sendBlocked = true,
            chipLabel = "$name · Disabled",
            blockReason = "Remote execution is disabled on $name.",
        )
    }
    val label = if (!workspace.isNullOrBlank()) "$name · $workspace" else name
    return ComposerTargetState(
        target = target,
        node = node,
        status = RemoteTargetStatus.ONLINE,
        sendBlocked = false,
        chipLabel = label,
        blockReason = null,
    )
}

fun applyNodePresenceChanged(
    existing: List<NodeTargetItem>,
    payload: NodePresenceChangedPayload,
): List<NodeTargetItem> {
    if (payload.deviceId.isBlank()) return existing
    val idx = existing.indexOfFirst { it.deviceId == payload.deviceId }
    if (idx < 0) {
        val added = NodeTargetItem(
            deviceId = payload.deviceId,
            name = payload.name,
            deviceRole = payload.deviceRole.ifBlank { "companion" },
            online = payload.online,
            remoteExecEnabled = payload.remoteExecEnabled,
            panicHalted = payload.panicHalted,
            sandboxPosture = payload.sandboxPosture.ifBlank { "host_os_core" },
            manifestDrift = payload.manifestDrift ?: false,
            workspaces = payload.workspaces.orEmpty(),
        )
        return existing + added
    }
    val current = existing[idx]
    val updated = current.copy(
        name = payload.name.ifBlank { current.name },
        deviceRole = payload.deviceRole.ifBlank { current.deviceRole },
        online = payload.online,
        remoteExecEnabled = payload.remoteExecEnabled,
        panicHalted = payload.panicHalted,
        sandboxPosture = payload.sandboxPosture.ifBlank { current.sandboxPosture },
        manifestDrift = payload.manifestDrift ?: current.manifestDrift,
        workspaces = payload.workspaces ?: current.workspaces,
    )
    return existing.toMutableList().apply { this[idx] = updated }
}

data class ApprovalTargetMetadata(
    val targetNode: String? = null,
    val workspace: String? = null,
    val containmentRaw: String? = null,
    val pairingRole: String? = null,
    val meshNodeId: String? = null,
    val meshFingerprint: String? = null,
) {
    val hasAny: Boolean
        get() = !targetNode.isNullOrBlank() ||
            !workspace.isNullOrBlank() ||
            !containmentRaw.isNullOrBlank() ||
            !pairingRole.isNullOrBlank() ||
            !meshNodeId.isNullOrBlank() ||
            !meshFingerprint.isNullOrBlank()

    val isLinuxLandlock: Boolean
        get() = containmentRaw.equals("linux_landlock", ignoreCase = true)

    val containmentLabel: String?
        get() = when (containmentRaw?.trim()?.lowercase()) {
            "linux_landlock" -> "Linux Landlock Sandbox"
            "host_os_core" -> "Host OS Containment"
            null, "" -> null
            else -> containmentRaw
        }
}

private val LINE_PREFIX_TARGET_NODE = Regex("""(?im)^\s*Target\s+Node\s*:\s*(.+)$""")
private val LINE_PREFIX_WORKSPACE = Regex("""(?im)^\s*Workspace\s*:\s*(.+)$""")
private val LINE_PREFIX_CONTAINMENT = Regex("""(?im)^\s*(?:Containment|Sandbox(?:\s+Posture)?)\s*:\s*(.+)$""")
private val LINE_PREFIX_ROLE = Regex("""(?im)^\s*(?:Device\s+)?Role\s*:\s*(.+)$""")
private val LINE_PREFIX_MESH_NODE = Regex("""(?im)^\s*Mesh\s+Node(?:\s+ID)?\s*:\s*(.+)$""")
private val LINE_PREFIX_MESH_FP = Regex("""(?im)^\s*Mesh\s+(?:Key\s+)?Fingerprint(?:s)?\s*:\s*(.+)$""")

fun parseApprovalTargetMetadata(card: ApprovalCardView): ApprovalTargetMetadata {
    val combinedText = buildString {
        if (card.cardText.isNotBlank()) appendLine(card.cardText)
        if (!card.fullArguments.isNullOrBlank() && card.fullArguments != card.cardText) {
            appendLine(card.fullArguments)
        }
    }

    val targetNode = when {
        !card.targetDeviceName.isNullOrBlank() && !card.targetDeviceId.isNullOrBlank() ->
            "${card.targetDeviceName} (${card.targetDeviceId})"
        !card.targetDeviceName.isNullOrBlank() -> card.targetDeviceName
        !card.targetDeviceId.isNullOrBlank() -> card.targetDeviceId
        else -> LINE_PREFIX_TARGET_NODE.find(combinedText)?.groupValues?.getOrNull(1)?.trim()
    }

    val workspace = when {
        !card.workspaceAlias.isNullOrBlank() && !card.workspacePath.isNullOrBlank() ->
            "${card.workspaceAlias} (${card.workspacePath})"
        !card.workspaceAlias.isNullOrBlank() -> card.workspaceAlias
        !card.workspacePath.isNullOrBlank() -> card.workspacePath
        else -> LINE_PREFIX_WORKSPACE.find(combinedText)?.groupValues?.getOrNull(1)?.trim()
    }

    val containmentRaw = card.sandboxPosture?.takeIf { it.isNotBlank() }
        ?: LINE_PREFIX_CONTAINMENT.find(combinedText)?.groupValues?.getOrNull(1)?.trim()

    val pairingRole = card.requestedRole?.takeIf { it.isNotBlank() }?.let { formatRoleLabel(it) }
        ?: LINE_PREFIX_ROLE.find(combinedText)?.groupValues?.getOrNull(1)?.trim()

    val meshNodeId = card.meshNodeId?.takeIf { it.isNotBlank() }
        ?: LINE_PREFIX_MESH_NODE.find(combinedText)?.groupValues?.getOrNull(1)?.trim()

    val meshFingerprint = card.meshFingerprint?.takeIf { it.isNotBlank() }
        ?: LINE_PREFIX_MESH_FP.find(combinedText)?.groupValues?.getOrNull(1)?.trim()

    return ApprovalTargetMetadata(
        targetNode = targetNode?.takeIf { it.isNotBlank() },
        workspace = workspace?.takeIf { it.isNotBlank() },
        containmentRaw = containmentRaw?.takeIf { it.isNotBlank() },
        pairingRole = pairingRole?.takeIf { it.isNotBlank() },
        meshNodeId = meshNodeId?.takeIf { it.isNotBlank() },
        meshFingerprint = meshFingerprint?.takeIf { it.isNotBlank() },
    )
}

private fun formatRoleLabel(raw: String): String = when (raw.trim().lowercase()) {
    "executor" -> "Executor Node"
    "standalone" -> "Standalone + E2EE Mesh Standby"
    "companion" -> "Companion"
    else -> raw.trim()
}

enum class SettingsDestinationId {
    SERVER_CONTROL_PLANE,
    DEVICES_AND_NODES,
    MESH_SYNC,
    REVIEWER_SAFETY,
    FIDUCIARY_CENTER,
    PRIVACY_EDGE,
    INTEGRATIONS,
}

fun buildSettingsNavigationDestinations(): List<SettingsDestinationId> = listOf(
    SettingsDestinationId.SERVER_CONTROL_PLANE,
    SettingsDestinationId.DEVICES_AND_NODES,
    SettingsDestinationId.MESH_SYNC,
    SettingsDestinationId.REVIEWER_SAFETY,
    SettingsDestinationId.FIDUCIARY_CENTER,
    SettingsDestinationId.PRIVACY_EDGE,
    SettingsDestinationId.INTEGRATIONS,
)

fun defaultBackRouteFor(route: AppRoute): AppRoute = when (route) {
    AppRoute.LIVE_AGENTS,
    AppRoute.OPERATIONS,
    AppRoute.ACTIVE_NODES,
    AppRoute.AMBIENT_FLEET,
    AppRoute.SMART_HOME,
    AppRoute.HEALTH_EVOLUTION,
    -> AppRoute.WORKSPACE_HUB

    AppRoute.DEVICES_AND_NODES,
    AppRoute.DEVICE_CAPABILITIES,
    AppRoute.MESH_SYNC,
    AppRoute.CONFIG_CONTROL,
    AppRoute.INTEGRATIONS,
    AppRoute.REVIEWER_SAFETY,
    AppRoute.FIDUCIARY_CENTER,
    AppRoute.PRIVACY_EDGE,
    -> AppRoute.SETTINGS

    AppRoute.DEVICE_ACTIVITY_LOG -> AppRoute.DEVICES_AND_NODES

    else -> AppRoute.CHAT
}

fun resolveBackRoute(
    route: AppRoute,
    recordedParent: AppRoute? = null,
): AppRoute = recordedParent?.takeIf { it != route } ?: defaultBackRouteFor(route)
