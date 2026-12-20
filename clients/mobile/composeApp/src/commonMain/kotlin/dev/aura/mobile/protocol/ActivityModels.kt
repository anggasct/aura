package dev.aura.mobile.protocol

import androidx.compose.runtime.Immutable
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Immutable
@Serializable
data class ActivityWorktreeSummary(
    val branch: String = "",
    @SerialName("commits_ahead") val commitsAhead: Int = 0,
    val dirty: Boolean = false,
    @SerialName("harvest_state") val harvestState: String = "",
)

@Immutable
@Serializable
data class CommandRunStep(
    val position: Int = 0,
    val title: String = "",
    val status: String = "pending",
    @SerialName("owner_worker") val ownerWorker: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
)

@Immutable
@Serializable
data class CommandWorkerSummary(
    val name: String = "",
    val role: String = "specialist",
    @SerialName("child_id") val childId: String = "",
    @SerialName("child_session_id") val childSessionId: String = "",
    @SerialName("agent_id") val agentId: String = "",
    val state: String = "running",
    val tainted: Boolean = false,
    @SerialName("tokens_used") val tokensUsed: Long = 0L,
    @SerialName("cost_micros") val costMicros: Long = 0L,
    @SerialName("workspace_root") val workspaceRoot: String = "",
    @SerialName("worktree_branch") val worktreeBranch: String = "",
    @SerialName("error_code") val errorCode: String = "",
    @SerialName("error_message") val errorMessage: String = "",
    @SerialName("failed_tool") val failedTool: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
)

@Immutable
@Serializable
data class CommandVerificationFinding(
    val severity: String = "P1",
    val location: String = "",
    val issue: String = "",
    val suggestion: String = "",
)

@Immutable
@Serializable
data class CommandVerificationVerdict(
    val round: Int = 0,
    val status: String = "pending",
    val summary: String = "",
    val findings: List<CommandVerificationFinding> = emptyList(),
    @SerialName("verifier_id") val verifierId: String = "",
    @SerialName("completed_at") val completedAt: String = "",
)

@Immutable
@Serializable
data class CommandPendingAction(
    val kind: String = "",
    @SerialName("action_id") val actionId: String = "",
    val summary: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
)

@Immutable
@Serializable
data class CommandBoardMessage(
    @SerialName("run_id") val runId: String = "",
    val seq: Long = 0L,
    @SerialName("sender_role") val senderRole: String = "",
    @SerialName("sender_name") val senderName: String = "",
    val mentions: List<String> = emptyList(),
    val body: String = "",
    val tainted: Boolean = false,
    @SerialName("taint_source") val taintSource: String = "",
    @SerialName("created_at") val createdAt: String = "",
)

@Immutable
@Serializable
data class ActivityRunItem(
    val kind: String = "child",
    val id: String = "",
    @SerialName("child_session_id") val childSessionId: String = "",
    @SerialName("parent_session_id") val parentSessionId: String = "",
    @SerialName("parent_turn_id") val parentTurnId: String = "",
    @SerialName("parent_run_id") val parentRunId: String = "",
    @SerialName("agent_id") val agentId: String = "",
    val name: String = "",
    val title: String = "",
    @SerialName("task_summary") val taskSummary: String = "",
    val state: String = "running",
    val focus: String = "",
    @SerialName("focus_tool") val focusTool: String = "",
    val background: Boolean = true,
    @SerialName("tokens_used") val tokensUsed: Long = 0L,
    @SerialName("budget_tokens") val budgetTokens: Long = 0L,
    @SerialName("cost_micros") val costMicros: Long = 0L,
    val tainted: Boolean = false,
    @SerialName("error_code") val errorCode: String = "",
    @SerialName("error_message") val errorMessage: String = "",
    @SerialName("failed_tool") val failedTool: String = "",
    val steps: List<CommandRunStep> = emptyList(),
    val workers: List<CommandWorkerSummary> = emptyList(),
    val verification: CommandVerificationVerdict? = null,
    @SerialName("pending_action") val pendingAction: CommandPendingAction? = null,
    @SerialName("worktree_summary") val worktreeSummary: ActivityWorktreeSummary? = null,
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
    @SerialName("completed_at") val completedAt: String? = null,
) {
    val stableKey: String
        get() = "$kind:$id"

    val displayName: String
        get() = title.ifBlank { name.ifBlank { agentId.ifBlank { id.take(16) } } }
}

@Immutable
@Serializable
data class ActivityTraceEvent(
    val sequence: Long = 0L,
    val kind: String = "",
    val phase: String = "",
    @SerialName("tool_name") val toolName: String = "",
    @SerialName("is_error") val isError: Boolean = false,
    val summary: String = "",
    val untrusted: Boolean = false,
    @SerialName("created_at") val createdAt: String = "",
)

@Immutable
@Serializable
data class ActivityTraceResponse(
    val kind: String = "",
    val id: String = "",
    @SerialName("child_session_id") val childSessionId: String = "",
    @SerialName("parent_session_id") val parentSessionId: String = "",
    val state: String = "",
    @SerialName("error_code") val errorCode: String = "",
    @SerialName("error_message") val errorMessage: String = "",
    @SerialName("failed_tool") val failedTool: String = "",
    @SerialName("worktree_summary") val worktreeSummary: ActivityWorktreeSummary? = null,
    val events: List<ActivityTraceEvent> = emptyList(),
    @SerialName("board_messages") val boardMessages: List<CommandBoardMessage> = emptyList(),
)

@Immutable
@Serializable
data class StaffClarificationItem(
    @SerialName("token_id") val tokenId: String = "",
    @SerialName("child_id") val childId: String = "",
    @SerialName("parent_session_id") val parentSessionId: String = "",
    @SerialName("specialist_id") val specialistId: String = "",
    @SerialName("specialist_name") val specialistName: String = "",
    val question: String = "",
    @SerialName("context_summary") val contextSummary: String = "",
    val state: String = "pending",
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
)

@Immutable
@Serializable
data class ActivityRunsResponse(
    @SerialName("generated_at") val generatedAt: String = "",
    val runs: List<ActivityRunItem> = emptyList(),
    @SerialName("pending_staff_clarifications") val pendingStaffClarifications: List<StaffClarificationItem> = emptyList(),
)

@Serializable
data class ActivityChildUpdatedPayload(
    @SerialName("child_id") val childId: String = "",
    @SerialName("child_session_id") val childSessionId: String = "",
    @SerialName("parent_session_id") val parentSessionId: String = "",
    @SerialName("parent_turn_id") val parentTurnId: String = "",
    val kind: String = "child",
    @SerialName("agent_id") val agentId: String = "",
    val name: String = "",
    @SerialName("task_summary") val taskSummary: String = "",
    val state: String = "running",
    val background: Boolean = true,
    @SerialName("focus_tool") val focusTool: String = "",
    @SerialName("tokens_used") val tokensUsed: Long = 0L,
    @SerialName("budget_tokens") val budgetTokens: Long = 0L,
    @SerialName("cost_micros") val costMicros: Long = 0L,
    val tainted: Boolean = false,
    @SerialName("error_code") val errorCode: String = "",
    @SerialName("error_message") val errorMessage: String = "",
    @SerialName("failed_tool") val failedTool: String = "",
    @SerialName("worktree_summary") val worktreeSummary: ActivityWorktreeSummary? = null,
    @SerialName("updated_at") val updatedAt: String = "",
)

@Serializable
data class ActivityCenterSnapshotPayload(
    @SerialName("run_id") val runId: String = "",
    @SerialName("parent_session_id") val parentSessionId: String = "",
    val title: String = "",
    val state: String = "running",
    val focus: String = "",
    val tainted: Boolean = false,
    val steps: List<CommandRunStep> = emptyList(),
    val workers: List<CommandWorkerSummary> = emptyList(),
    val verification: CommandVerificationVerdict? = null,
    @SerialName("pending_action") val pendingAction: CommandPendingAction? = null,
    @SerialName("last_seq") val lastSeq: Long = 0L,
    @SerialName("tokens_used") val tokensUsed: Long = 0L,
    @SerialName("cost_micros") val costMicros: Long = 0L,
    @SerialName("updated_at") val updatedAt: String = "",
)

@Serializable
data class ActivityCenterMessagePayload(
    @SerialName("run_id") val runId: String = "",
    val seq: Long = 0L,
    val sender: String = "",
    @SerialName("sender_role") val senderRole: String = "",
    val recipients: List<String> = emptyList(),
    val body: String = "",
    val tainted: Boolean = false,
    @SerialName("created_at") val createdAt: String = "",
)

@Serializable
data class ActivityStaffClarificationPayload(
    @SerialName("token_id") val tokenId: String = "",
    @SerialName("child_id") val childId: String = "",
    @SerialName("parent_session_id") val parentSessionId: String = "",
    @SerialName("specialist_id") val specialistId: String = "",
    @SerialName("specialist_name") val specialistName: String = "",
    val question: String = "",
    @SerialName("context_summary") val contextSummary: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
    val state: String = "pending",
)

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
