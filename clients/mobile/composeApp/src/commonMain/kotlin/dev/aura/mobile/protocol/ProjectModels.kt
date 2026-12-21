package dev.aura.mobile.protocol

import kotlinx.serialization.EncodeDefault
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
data class ProjectFolderSummary(
    val id: String = "",
    val alias: String = "",
    val location: String = LOCATION_STATION,
    @SerialName("device_id") val deviceId: String? = null,
    @SerialName("root_path") val rootPath: String? = null,
    @SerialName("workspace_alias") val workspaceAlias: String? = null,
    @SerialName("read_only") val readOnly: Boolean = false,
    @SerialName("is_primary") val isPrimary: Boolean = false,
    @SerialName("sandbox_posture") val sandboxPosture: String = "host_os_core",
    val online: Boolean = true,
    @SerialName("manifest_drift") val manifestDrift: Boolean = false,
    @SerialName("sort_order") val sortOrder: Int = 0,
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
) {
    val isStation: Boolean
        get() = location.equals(LOCATION_STATION, ignoreCase = true)

    val isNode: Boolean
        get() = location.equals(LOCATION_NODE, ignoreCase = true)

    val displayLocationPath: String
        get() = when {
            isStation -> rootPath.orEmpty()
            !workspaceAlias.isNullOrBlank() && !deviceId.isNullOrBlank() -> "$deviceId · $workspaceAlias"
            !workspaceAlias.isNullOrBlank() -> workspaceAlias
            else -> deviceId.orEmpty()
        }

    companion object {
        const val LOCATION_STATION = "station"
        const val LOCATION_NODE = "node"
    }
}

@Serializable
data class ProjectSummary(
    val id: String = "",
    val slug: String = "",
    val name: String = "",
    val instructions: String = "",
    @SerialName("default_persona_id") val defaultPersonaId: String? = null,
    @SerialName("default_model_route") val defaultModelRoute: String? = null,
    @SerialName("default_approval_mode") val defaultApprovalMode: String? = null,
    @SerialName("default_sandbox_mode") val defaultSandboxMode: String? = null,
    val color: String = "",
    val icon: String = "",
    val pinned: Boolean = false,
    val archived: Boolean = false,
    @SerialName("host_kind") val hostKind: String = HOST_NONE,
    @SerialName("device_id") val deviceId: String? = null,
    @SerialName("device_name") val deviceName: String? = null,
    val online: Boolean = true,
    @SerialName("manifest_drift") val manifestDrift: Boolean = false,
    val folders: List<ProjectFolderSummary> = emptyList(),
    @SerialName("session_count") val sessionCount: Int = 0,
    @SerialName("last_session_at") val lastSessionAt: String? = null,
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
) {
    val hasFolders: Boolean
        get() = folders.isNotEmpty()

    val primaryFolder: ProjectFolderSummary?
        get() = folders.firstOrNull { it.isPrimary } ?: folders.firstOrNull()

    val isStationHosted: Boolean
        get() = hostKind.equals(HOST_STATION, ignoreCase = true) ||
            (hostKind.isBlank() && folders.any { it.isStation })

    val isNodeHosted: Boolean
        get() = hostKind.equals(HOST_NODE, ignoreCase = true) ||
            (hostKind.isBlank() && folders.any { it.isNode })

    val hostBadgeLabel: String?
        get() {
            if (folders.isEmpty()) return null
            val countSuffix = if (folders.size == 1) "1 folder" else "${folders.size} folders"
            return when {
                isNodeHosted -> {
                    val host = deviceName?.takeIf { it.isNotBlank() } ?: deviceId?.takeIf { it.isNotBlank() } ?: "Node"
                    if (folders.size == 1) host else "$host · $countSuffix"
                }
                else -> "Station · $countSuffix"
            }
        }

    companion object {
        const val HOST_NONE = "none"
        const val HOST_STATION = "station"
        const val HOST_NODE = "node"
        const val MAX_FOLDERS_PER_PROJECT = 8
    }
}

@Serializable
data class ListProjectsResponse(
    val projects: List<ProjectSummary> = emptyList(),
    @SerialName("general_session_count") val generalSessionCount: Int = 0,
)

@Serializable
data class ProjectEnvelopeResponse(
    val project: ProjectSummary,
)

@Serializable
data class ProjectFolderEnvelopeResponse(
    val project: ProjectSummary,
    val folder: ProjectFolderSummary? = null,
)

@Serializable
data class DeleteProjectResponse(
    val deleted: Boolean = false,
    @SerialName("detached_sessions") val detachedSessions: Int = 0,
)

@Serializable
data class ValidatePathRequest(
    @SerialName("root_path") val rootPath: String,
    @SerialName("project_id") val projectId: String? = null,
)

@Serializable
data class ValidatePathResponse(
    val valid: Boolean = false,
    @SerialName("canonical_path") val canonicalPath: String? = null,
    @SerialName("suggested_alias") val suggestedAlias: String? = null,
    @SerialName("suggested_name") val suggestedName: String? = null,
    @SerialName("suggested_slug") val suggestedSlug: String? = null,
    @SerialName("is_git_repo") val isGitRepo: Boolean = false,
    @SerialName("sandbox_posture") val sandboxPosture: String = "host_os_core",
    @SerialName("request_digest") val requestDigest: String? = null,
    @SerialName("root_digest_sha256") val rootDigestSha256: String? = null,
    @SerialName("unlock_challenge") val unlockChallenge: OperationChallengeView? = null,
    @SerialName("error_code") val errorCode: String? = null,
    val reason: String? = null,
)

@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class StationGrantFolderSpec(
    @SerialName("root_path") val rootPath: String,
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    @SerialName("read_only") val readOnly: Boolean = false,
)

@Serializable
data class StationGrantChallengeRequest(
    val action: String,
    @SerialName("project_id") val projectId: String? = null,
    @SerialName("folder_id") val folderId: String? = null,
    val folders: List<StationGrantFolderSpec>,
)

@Serializable
data class StationGrantChallengeResponse(
    @SerialName("request_digest") val requestDigest: String = "",
    @SerialName("preview_digest") val previewDigest: String = "",
    @SerialName("unlock_challenge") val unlockChallenge: OperationChallengeView? = null,
)

@Serializable
data class ProjectFolderInput(
    val alias: String? = null,
    val location: String,
    @SerialName("root_path") val rootPath: String? = null,
    @SerialName("device_id") val deviceId: String? = null,
    @SerialName("workspace_alias") val workspaceAlias: String? = null,
    @SerialName("read_only") val readOnly: Boolean = false,
    @SerialName("is_primary") val isPrimary: Boolean = false,
)

@Serializable
data class CreateProjectRequest(
    val name: String,
    val slug: String? = null,
    val instructions: String? = null,
    @SerialName("default_persona_id") val defaultPersonaId: String? = null,
    @SerialName("default_model_route") val defaultModelRoute: String? = null,
    @SerialName("default_approval_mode") val defaultApprovalMode: String? = null,
    @SerialName("default_sandbox_mode") val defaultSandboxMode: String? = null,
    val color: String? = null,
    val icon: String? = null,
    val pinned: Boolean? = null,
    val folders: List<ProjectFolderInput>? = null,
    @SerialName("request_digest") val requestDigest: String? = null,
    @SerialName("preview_digest") val previewDigest: String? = null,
    @SerialName("unlock_proof") val unlockProof: UnlockProof? = null,
)

@Serializable
data class UpdateProjectRequest(
    val name: String? = null,
    val slug: String? = null,
    val instructions: String? = null,
    @SerialName("default_persona_id") val defaultPersonaId: String? = null,
    @SerialName("default_model_route") val defaultModelRoute: String? = null,
    @SerialName("default_approval_mode") val defaultApprovalMode: String? = null,
    @SerialName("default_sandbox_mode") val defaultSandboxMode: String? = null,
    val color: String? = null,
    val icon: String? = null,
    val pinned: Boolean? = null,
)

@Serializable
data class ArchiveProjectRequest(
    val archived: Boolean,
)

@Serializable
data class AddProjectFolderRequest(
    val alias: String? = null,
    val location: String,
    @SerialName("root_path") val rootPath: String? = null,
    @SerialName("device_id") val deviceId: String? = null,
    @SerialName("workspace_alias") val workspaceAlias: String? = null,
    @SerialName("read_only") val readOnly: Boolean = false,
    @SerialName("is_primary") val isPrimary: Boolean = false,
    @SerialName("request_digest") val requestDigest: String? = null,
    @SerialName("preview_digest") val previewDigest: String? = null,
    @SerialName("unlock_proof") val unlockProof: UnlockProof? = null,
)

@Serializable
data class UpdateProjectFolderRequest(
    val alias: String? = null,
    @SerialName("root_path") val rootPath: String? = null,
    @SerialName("read_only") val readOnly: Boolean? = null,
    @SerialName("is_primary") val isPrimary: Boolean? = null,
    @SerialName("sort_order") val sortOrder: Int? = null,
    @SerialName("request_digest") val requestDigest: String? = null,
    @SerialName("preview_digest") val previewDigest: String? = null,
    @SerialName("unlock_proof") val unlockProof: UnlockProof? = null,
)

@Serializable
data class CreateSessionRequest(
    @SerialName("project_id") val projectId: String? = null,
    @SerialName("agent_id") val agentId: String? = null,
    val title: String? = null,
)

@Serializable
data class CreateSessionResponse(
    val session: SessionSummary,
)

@Serializable
data class ProjectChangedPayload(
    val action: String = "",
    @SerialName("project_id") val projectId: String = "",
    val project: ProjectSummary? = null,
)
