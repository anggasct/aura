package dev.aura.mobile.protocol

import androidx.compose.runtime.Immutable
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

const val MIN_SERVER_API_LEVEL: Int = 1

@Serializable
data class ClientUpgradeRequiredEnvelope(
    val error: ApiErrorBody? = null,
    @SerialName("min_version") val minVersion: String = "",
    @SerialName("current_version") val currentVersion: String = "",
    val platform: String = "",
    @SerialName("download_url") val downloadUrl: String = "",
)

class ClientUpgradeRequiredException(
    val minVersion: String,
    val currentVersion: String,
    val platform: String,
    val downloadUrl: String,
    override val message: String,
) : AppApiException(
    statusCode = 426,
    errorCode = "client_upgrade_required",
    message = message,
)

@Immutable
@Serializable
data class ClientCompatView(
    val status: String = "unknown",
    val platform: String = "",
    @SerialName("current_version") val currentVersion: String = "",
    @SerialName("min_version") val minVersion: String = "",
    @SerialName("download_url") val downloadUrl: String = "",
)

@Immutable
@Serializable
data class SystemCapabilitiesResponse(
    @SerialName("server_version") val serverVersion: String = "",
    @SerialName("server_commit") val serverCommit: String = "",
    @SerialName("server_built") val serverBuilt: String = "",
    @SerialName("server_profile") val serverProfile: String = "",
    @SerialName("api_level") val apiLevel: Int = 0,
    @SerialName("min_client_version") val minClientVersion: Map<String, String> = emptyMap(),
    @SerialName("update_mode") val updateMode: String = "unsupported",
    @SerialName("update_supported") val updateSupported: Boolean = false,
    @SerialName("update_guidance") val updateGuidance: String = "",
    val features: List<String> = emptyList(),
    @SerialName("client_compat") val clientCompat: ClientCompatView = ClientCompatView(),
) {
    fun hasFeature(tag: String): Boolean = features.any { it.equals(tag, ignoreCase = true) }

    val isServerBelowFloor: Boolean
        get() = apiLevel > 0 && apiLevel < MIN_SERVER_API_LEVEL
}

@Immutable
@Serializable
data class AvailableBackupView(
    val version: String = "",
    val commit: String = "",
    val sha256: String = "",
)

@Immutable
@Serializable
data class SystemUpdateCheckResponse(
    @SerialName("update_mode") val updateMode: String = "unsupported",
    @SerialName("update_supported") val updateSupported: Boolean = false,
    @SerialName("update_guidance") val updateGuidance: String = "",
    @SerialName("current_version") val currentVersion: String = "",
    @SerialName("current_commit") val currentCommit: String = "",
    @SerialName("latest_version") val latestVersion: String = "",
    @SerialName("latest_commit") val latestCommit: String = "",
    @SerialName("target_tag") val targetTag: String = "",
    @SerialName("asset_name") val assetName: String = "",
    val sha256: String = "",
    @SerialName("release_notes") val releaseNotes: String = "",
    @SerialName("published_at") val publishedAt: String? = null,
    @SerialName("update_available") val updateAvailable: Boolean = false,
    @SerialName("signature_verified") val signatureVerified: Boolean = false,
    @SerialName("rollback_available") val rollbackAvailable: Boolean = false,
    @SerialName("rollback_target_version") val rollbackTargetVersion: String? = null,
    @SerialName("rollback_target_sha256") val rollbackTargetSha256: String? = null,
    @SerialName("available_backups") val availableBackups: List<AvailableBackupView> = emptyList(),
)

@Serializable
data class SystemUpdateChallengeRequest(
    val action: String,
    @SerialName("target_version") val targetVersion: String,
    val sha256: String,
)

@Serializable
data class SystemUpdateChallengeResponse(
    val nonce: String,
    val domain: String = "aura-system-update-v1",
    @SerialName("device_id") val deviceId: String = "",
    val action: String = "apply",
    @SerialName("target_version") val targetVersion: String = "",
    @SerialName("target_sha256") val targetSha256: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
)

@Serializable
data class SystemUpdateApplyRequest(
    @SerialName("target_version") val targetVersion: String,
    @SerialName("target_tag") val targetTag: String? = null,
    val sha256: String,
    val channel: String? = null,
    @SerialName("unlock_proof") val unlockProof: ConfigUnlockProof,
)

@Serializable
data class SystemUpdateRollbackRequest(
    @SerialName("target_version") val targetVersion: String,
    val sha256: String,
    @SerialName("unlock_proof") val unlockProof: ConfigUnlockProof,
)

@Immutable
@Serializable
data class SystemUpdateJobAcceptedResponse(
    @SerialName("job_id") val jobId: String = "",
    val action: String = "apply",
    val state: String = "downloading",
    @SerialName("target_version") val targetVersion: String = "",
    @SerialName("started_at") val startedAt: String = "",
)

@Immutable
@Serializable
data class SystemUpdateStatusResponse(
    @SerialName("job_id") val jobId: String? = null,
    val action: String? = null,
    val state: String = "idle",
    @SerialName("previous_version") val previousVersion: String? = null,
    @SerialName("target_version") val targetVersion: String? = null,
    @SerialName("target_commit") val targetCommit: String? = null,
    @SerialName("expected_version") val expectedVersion: String? = null,
    @SerialName("expected_commit") val expectedCommit: String? = null,
    @SerialName("backup_dir") val backupDir: String? = null,
    @SerialName("binary_backup_path") val binaryBackupPath: String? = null,
    @SerialName("progress_pct") val progressPct: Int = 0,
    @SerialName("failure_code") val failureCode: String? = null,
    @SerialName("failure_reason") val failureReason: String? = null,
    @SerialName("started_at") val startedAt: String? = null,
    @SerialName("updated_at") val updatedAt: String? = null,
    @SerialName("completed_at") val completedAt: String? = null,
    @SerialName("notified_at") val notifiedAt: String? = null,
    @SerialName("rollback_available") val rollbackAvailable: Boolean = false,
    @SerialName("rollback_target_version") val rollbackTargetVersion: String? = null,
    @SerialName("rollback_target_sha256") val rollbackTargetSha256: String? = null,
)

@Serializable
data class WsSystemUpdateProgressPayload(
    @SerialName("job_id") val jobId: String = "",
    val action: String = "apply",
    val state: String = "",
    @SerialName("previous_version") val previousVersion: String = "",
    @SerialName("target_version") val targetVersion: String = "",
    @SerialName("progress_pct") val progressPct: Int = 0,
    val message: String = "",
)

@Serializable
data class WsSystemUpdateCompletedPayload(
    @SerialName("job_id") val jobId: String = "",
    val action: String = "apply",
    val state: String = "",
    @SerialName("previous_version") val previousVersion: String = "",
    @SerialName("current_version") val currentVersion: String = "",
    @SerialName("failure_code") val failureCode: String? = null,
    @SerialName("failure_reason") val failureReason: String? = null,
)
