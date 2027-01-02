package dev.aura.mobile.protocol

import androidx.compose.runtime.Immutable
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Immutable
@Serializable
data class TeamGroupCounts(
    val total: Int = 0,
    val done: Int = 0,
    val failed: Int = 0,
)

@Immutable
@Serializable
data class TeamPersonaRef(
    val id: String = "",
    val name: String = "",
    @SerialName("is_builtin") val isBuiltin: Boolean = false,
)

@Immutable
@Serializable
data class TeamTaskError(
    val code: String = "",
    val message: String = "",
    val retryable: Boolean = false,
)

@Immutable
@Serializable
data class TeamTaskChanges(
    val state: String = "none",
    val branch: String = "",
    val files: Int = 0,
)

@Immutable
@Serializable
data class TeamTaskQuestion(
    @SerialName("token_id") val tokenId: String = "",
    val text: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
)

@Immutable
@Serializable
data class TeamTaskApproval(
    @SerialName("token_id") val tokenId: String = "",
    val summary: String = "",
)

@Immutable
@Serializable
data class TeamTask(
    val position: Int = 0,
    val title: String = "",
    val state: String = "running",
    val attempt: Int = 1,
    val after: List<Int> = emptyList(),
    val persona: TeamPersonaRef = TeamPersonaRef(),
    @SerialName("child_id") val childId: String = "",
    @SerialName("focus_tool") val focusTool: String = "",
    @SerialName("started_at") val startedAt: String? = null,
    @SerialName("completed_at") val completedAt: String? = null,
    @SerialName("cost_micros") val costMicros: Long = 0L,
    @SerialName("private") val isPrivate: Boolean = false,
    @SerialName("stale_input") val staleInput: Boolean = false,
    val preview: String = "",
    val error: TeamTaskError? = null,
    val changes: TeamTaskChanges = TeamTaskChanges(),
    val question: TeamTaskQuestion? = null,
    val approval: TeamTaskApproval? = null,
)

@Immutable
@Serializable
data class TeamCheckFinding(
    val severity: String = "P1",
    val location: String = "",
    val issue: String = "",
    val suggestion: String = "",
)

@Immutable
@Serializable
data class TeamCheck(
    val state: String = "none",
    val summary: String = "",
    val findings: List<TeamCheckFinding> = emptyList(),
)

@Immutable
@Serializable
data class TeamGroup(
    val id: String = "",
    @SerialName("session_id") val sessionId: String = "",
    @SerialName("session_title") val sessionTitle: String = "",
    val title: String = "",
    val state: String = "working",
    val round: Int = 1,
    val queued: Boolean = false,
    @SerialName("needs_you") val needsYou: Boolean = false,
    val tainted: Boolean = false,
    val counts: TeamGroupCounts = TeamGroupCounts(),
    @SerialName("spent_micros") val spentMicros: Long = 0L,
    @SerialName("max_cost_micros") val maxCostMicros: Long = 0L,
    @SerialName("cost_known") val costKnown: Boolean = false,
    val tasks: List<TeamTask> = emptyList(),
    val check: TeamCheck = TeamCheck(),
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
    @SerialName("completed_at") val completedAt: String? = null,
)

@Immutable
@Serializable
data class TeamGroupsResponse(
    @SerialName("generated_at") val generatedAt: String = "",
    val groups: List<TeamGroup> = emptyList(),
)

@Immutable
@Serializable
data class TeamTraceEvent(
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
data class TeamTaskDetailResponse(
    @SerialName("group_id") val groupId: String = "",
    val task: TeamTask = TeamTask(),
    val asked: String = "",
    val output: String = "",
    val events: List<TeamTraceEvent> = emptyList(),
)

@Immutable
@Serializable
data class TeamCachedSnapshot(
    @SerialName("generated_at") val generatedAt: String = "",
    val groups: List<TeamGroup> = emptyList(),
    @SerialName("owner_timezone") val ownerTimezone: String? = null,
    @SerialName("recent_capped") val recentCapped: Boolean = false,
    @SerialName("updated_at_ms") val updatedAtMs: Long = 0L,
)

@Serializable
data class MemoryAboutTimezoneInfo(
    val timezone: String = "",
)

@Serializable
data class MemoryAboutTimezoneResponse(
    val about: MemoryAboutTimezoneInfo? = null,
)
