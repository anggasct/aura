package dev.aura.mobile.ui.state

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import dev.aura.mobile.protocol.NodeTargetItem
import dev.aura.mobile.protocol.OperationChallengeView
import dev.aura.mobile.protocol.ProjectChangedPayload
import dev.aura.mobile.protocol.ProjectFolderSummary
import dev.aura.mobile.protocol.ProjectSummary
import dev.aura.mobile.protocol.ValidatePathResponse
import dev.aura.mobile.ui.icons.AuraIcons

enum class ProjectTargetStatus {
    GENERAL,
    NO_FOLDERS,
    STATION_READY,
    NODE_ONLINE,
    NODE_OFFLINE,
    NODE_HALTED,
    NODE_DRIFT,
    ARCHIVED,
}

data class ActiveProjectTargetState(
    val project: ProjectSummary? = null,
    val status: ProjectTargetStatus = ProjectTargetStatus.GENERAL,
    val pillLabel: String = "General",
    val pillBadge: String? = null,
    val sendBlocked: Boolean = false,
    val blockReason: String? = null,
) {
    val isGeneral: Boolean get() = status == ProjectTargetStatus.GENERAL
    val isNodeHosted: Boolean get() = project?.isNodeHosted == true
    val isAlert: Boolean
        get() = status == ProjectTargetStatus.NODE_OFFLINE ||
            status == ProjectTargetStatus.NODE_HALTED ||
            status == ProjectTargetStatus.NODE_DRIFT ||
            status == ProjectTargetStatus.ARCHIVED
}

fun resolveActiveProjectTargetState(
    activeProjectId: String?,
    projects: List<ProjectSummary>,
    nodeTargets: List<NodeTargetItem>,
    fallbackProjectName: String? = null,
    fallbackProjectSlug: String? = null,
): ActiveProjectTargetState {
    val cleanId = activeProjectId?.trim()?.takeIf { it.isNotEmpty() }
        ?: return ActiveProjectTargetState(
            project = null,
            status = ProjectTargetStatus.GENERAL,
            pillLabel = "General",
            pillBadge = null,
            sendBlocked = false,
            blockReason = null,
        )

    val project = projects.firstOrNull { it.id == cleanId }
        ?: return ActiveProjectTargetState(
            project = null,
            status = ProjectTargetStatus.NO_FOLDERS,
            pillLabel = fallbackProjectName?.trim()?.takeIf { it.isNotEmpty() }
                ?: fallbackProjectSlug?.trim()?.takeIf { it.isNotEmpty() }
                ?: "Project",
            pillBadge = null,
            sendBlocked = false,
            blockReason = null,
        )

    val label = project.name.ifBlank { project.slug.ifBlank { "Project" } }

    if (project.archived) {
        return ActiveProjectTargetState(
            project = project,
            status = ProjectTargetStatus.ARCHIVED,
            pillLabel = label,
            pillBadge = "Archived",
            sendBlocked = true,
            blockReason = "$label is archived. Unarchive it in Settings -> Projects or switch to General.",
        )
    }

    if (!project.hasFolders) {
        return ActiveProjectTargetState(
            project = project,
            status = ProjectTargetStatus.NO_FOLDERS,
            pillLabel = label,
            pillBadge = null,
            sendBlocked = false,
            blockReason = null,
        )
    }

    if (project.isNodeHosted) {
        val node = project.deviceId?.let { id -> nodeTargets.firstOrNull { it.deviceId == id } }
        val hostName = node?.displayName ?: project.deviceName?.takeIf { it.isNotBlank() } ?: project.deviceId ?: "Node"
        val isHalted = node?.panicHalted == true
        val isDrift = project.manifestDrift || node?.manifestDrift == true
        val isOnline = if (node != null) node.online else project.online
        val isExecDisabled = node != null && !node.remoteExecEnabled

        return when {
            isHalted -> ActiveProjectTargetState(
                project = project,
                status = ProjectTargetStatus.NODE_HALTED,
                pillLabel = label,
                pillBadge = "$hostName · Halted",
                sendBlocked = true,
                blockReason = "$hostName is halted by Panic Kill-Switch. Resume with biometrics or switch to General.",
            )
            isDrift -> ActiveProjectTargetState(
                project = project,
                status = ProjectTargetStatus.NODE_DRIFT,
                pillLabel = label,
                pillBadge = "$hostName · Drift",
                sendBlocked = true,
                blockReason = "$hostName folder configuration drifted. Re-approve folders in Devices & Nodes.",
            )
            !isOnline || isExecDisabled -> ActiveProjectTargetState(
                project = project,
                status = ProjectTargetStatus.NODE_OFFLINE,
                pillLabel = label,
                pillBadge = "$hostName · Offline",
                sendBlocked = true,
                blockReason = "$hostName is offline. Remote project turns fail closed and will not run on Primary Station.",
            )
            else -> ActiveProjectTargetState(
                project = project,
                status = ProjectTargetStatus.NODE_ONLINE,
                pillLabel = label,
                pillBadge = project.hostBadgeLabel,
                sendBlocked = false,
                blockReason = null,
            )
        }
    }

    return ActiveProjectTargetState(
        project = project,
        status = ProjectTargetStatus.STATION_READY,
        pillLabel = label,
        pillBadge = if (project.folders.size == 1) "1 folder" else "${project.folders.size} folders",
        sendBlocked = false,
        blockReason = null,
    )
}

fun sortProjectsForDisplay(projects: List<ProjectSummary>): List<ProjectSummary> =
    projects.sortedWith(
        compareBy<ProjectSummary> { it.archived }
            .thenByDescending { it.pinned }
            .thenByDescending { it.lastSessionAt?.takeIf { ts -> ts.isNotBlank() } ?: it.updatedAt }
            .thenBy { it.name.lowercase() }
            .thenBy { it.id },
    )

fun applyProjectChanged(
    existing: List<ProjectSummary>,
    payload: ProjectChangedPayload,
): List<ProjectSummary> {
    val action = payload.action.trim().lowercase()
    val targetId = payload.projectId.ifBlank { payload.project?.id.orEmpty() }
    if (targetId.isBlank()) return existing
    if (action == "deleted") {
        return existing.filterNot { it.id == targetId }
    }
    val incoming = payload.project ?: return existing
    val idx = existing.indexOfFirst { it.id == incoming.id }
    val next = if (idx >= 0) {
        existing.toMutableList().apply { this[idx] = incoming }
    } else {
        existing + incoming
    }
    return sortProjectsForDisplay(next)
}

data class DraftProjectFolder(
    val alias: String,
    val location: String,
    val rootPath: String? = null,
    val deviceId: String? = null,
    val workspaceAlias: String? = null,
    val readOnly: Boolean = false,
    val isPrimary: Boolean = false,
    val sandboxPosture: String = "host_os_core",
    val isGitRepo: Boolean = false,
    val requestDigest: String? = null,
    val rootDigestSha256: String? = null,
    val unlockChallenge: OperationChallengeView? = null,
) {
    val isStation: Boolean
        get() = location.equals(ProjectFolderSummary.LOCATION_STATION, ignoreCase = true)

    val isNode: Boolean
        get() = location.equals(ProjectFolderSummary.LOCATION_NODE, ignoreCase = true)
}

enum class ProjectFolderHostOption(val label: String, val wireValue: String) {
    STATION("Primary Station", ProjectFolderSummary.LOCATION_STATION),
    NODE("Remote Node", ProjectFolderSummary.LOCATION_NODE),
}

data class AddProjectSheetState(
    val visible: Boolean = false,
    val editingProjectId: String? = null,
    val name: String = "",
    val instructions: String = "",
    val defaultPersonaId: String = "",
    val defaultModelRoute: String = "",
    val defaultApprovalMode: String = "",
    val defaultSandboxMode: String = "",
    val color: String = "",
    val icon: String = "",
    val pinned: Boolean = false,
    val draftFolders: List<DraftProjectFolder> = emptyList(),
    val selectedHostOption: ProjectFolderHostOption = ProjectFolderHostOption.STATION,
    val stationPathInput: String = "",
    val stationAliasInput: String = "",
    val stationReadOnly: Boolean = false,
    val validatingPath: Boolean = false,
    val pathValidation: ValidatePathResponse? = null,
    val submitting: Boolean = false,
    val error: String? = null,
) {
    val isEditing: Boolean get() = !editingProjectId.isNullOrBlank()

    val lockedHostLocation: String?
        get() = draftFolders.firstOrNull()?.location?.lowercase()

    val lockedDeviceId: String?
        get() = draftFolders.firstOrNull { it.isNode }?.deviceId

    val requiresBiometricOnSubmit: Boolean
        get() = !isEditing && draftFolders.any { it.isStation }

    val canSubmit: Boolean
        get() = name.trim().isNotEmpty() && !submitting && !validatingPath
}

data class ProjectsManagementState(
    val loading: Boolean = false,
    val error: String? = null,
    val showArchived: Boolean = false,
    val busyProjectId: String? = null,
    val busyFolderId: String? = null,
    val addingFolderForProjectId: String? = null,
    val folderPathInput: String = "",
    val folderAliasInput: String = "",
    val folderReadOnly: Boolean = false,
    val validatingFolderPath: Boolean = false,
    val folderPathValidation: ValidatePathResponse? = null,
)

val PROJECT_ICON_OPTIONS: List<Pair<String, String>> = listOf(
    "" to "Default",
    "folder" to "Folder",
    "code" to "Code",
    "terminal" to "Terminal",
    "globe" to "Globe",
    "cpu" to "Compute",
    "book" to "Docs",
    "layers" to "Layers",
)

val PROJECT_COLOR_OPTIONS: List<Pair<String, String>> = listOf(
    "" to "Neutral",
    "cobalt" to "Cobalt",
    "emerald" to "Emerald",
    "amber" to "Amber",
    "violet" to "Violet",
    "rose" to "Rose",
    "slate" to "Slate",
)

fun projectIconVector(iconKey: String): ImageVector = when (iconKey.trim().lowercase()) {
    "code" -> AuraIcons.Code
    "terminal" -> AuraIcons.Terminal
    "globe" -> AuraIcons.Globe
    "cpu" -> AuraIcons.Cpu
    "book" -> AuraIcons.Book
    "layers" -> AuraIcons.Layers
    else -> AuraIcons.Folder
}

fun projectAccentColor(colorKey: String, isDark: Boolean): Color? = when (colorKey.trim().lowercase()) {
    "cobalt" -> if (isDark) Color(0xFF60A5FA) else Color(0xFF2563EB)
    "emerald" -> if (isDark) Color(0xFF34D399) else Color(0xFF059669)
    "amber" -> if (isDark) Color(0xFFFBBF24) else Color(0xFFD97706)
    "violet" -> if (isDark) Color(0xFFA78BFA) else Color(0xFF7C3AED)
    "rose" -> if (isDark) Color(0xFFFB7185) else Color(0xFFE11D48)
    "slate" -> if (isDark) Color(0xFF94A3B8) else Color(0xFF475569)
    else -> null
}
