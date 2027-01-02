package dev.aura.mobile.protocol

import androidx.compose.runtime.Immutable
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
data class BroadcastDeliveredPayload(
    val id: String = "",
    val producer: String = "",
    val priority: String = "info",
    @SerialName("destination_alias") val destinationAlias: String = "",
    @SerialName("origin_key") val originKey: String = "",
    val text: String = "",
    val tainted: Boolean = false,
    @SerialName("delivered_at") val deliveredAt: String = "",
)

@Immutable
@Serializable
data class ChildDiffOutput(
    val id: String = "",
    val branch: String = "",
    @SerialName("base_commit") val baseCommit: String = "",
    @SerialName("commits_ahead") val commitsAhead: Int = 0,
    val dirty: Boolean = false,
    @SerialName("changed_files") val changedFiles: List<String> = emptyList(),
    @SerialName("diff_stat") val diffStat: String = "",
    val patch: String = "",
    val truncated: Boolean = false,
    @SerialName("harvest_state") val harvestState: String = "",
)

@Immutable
@Serializable
data class RewindCheckpointSummary(
    val id: String = "",
    val kind: String = "",
    @SerialName("turn_id") val turnId: String = "",
    @SerialName("event_sequence") val eventSequence: Long = 0L,
    @SerialName("file_count") val fileCount: Int = 0,
    val label: String = "",
    @SerialName("created_at") val createdAt: String = "",
)

@Immutable
@Serializable
data class WorkspaceCheckpointDiff(
    val added: List<String> = emptyList(),
    val modified: List<String> = emptyList(),
    val deleted: List<String> = emptyList(),
    @SerialName("total_changes") val totalChanges: Int = 0,
    @SerialName("diff_stat") val diffStat: String = "",
)

@Immutable
@Serializable
data class RewindResult(
    @SerialName("session_id") val sessionId: String = "",
    val mode: String = "both",
    @SerialName("dry_run") val dryRun: Boolean = false,
    @SerialName("checkpoint_id") val checkpointId: String = "",
    @SerialName("event_sequence") val eventSequence: Long = 0L,
    @SerialName("new_session_id") val newSessionId: String = "",
    @SerialName("fork_id") val forkId: String = "",
    @SerialName("safety_checkpoint_id") val safetyCheckpointId: String = "",
    @SerialName("restored_files") val restoredFiles: List<String> = emptyList(),
    @SerialName("deleted_files") val deletedFiles: List<String> = emptyList(),
    val tainted: Boolean = false,
    @SerialName("workspace_diff") val workspaceDiff: WorkspaceCheckpointDiff? = null,
    val checkpoints: List<RewindCheckpointSummary> = emptyList(),
)
