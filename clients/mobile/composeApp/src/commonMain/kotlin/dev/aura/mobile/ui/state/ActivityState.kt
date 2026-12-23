package dev.aura.mobile.ui.state

import androidx.compose.runtime.Immutable
import dev.aura.mobile.protocol.ActivityCenterMessagePayload
import dev.aura.mobile.protocol.ActivityCenterSnapshotPayload
import dev.aura.mobile.protocol.ActivityChildUpdatedPayload
import dev.aura.mobile.protocol.ActivityRunItem
import dev.aura.mobile.protocol.ActivityStaffClarificationPayload
import dev.aura.mobile.protocol.ActivityTraceResponse
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.CanvasPanel
import dev.aura.mobile.protocol.ChildDiffOutput
import dev.aura.mobile.protocol.CommandBoardMessage
import dev.aura.mobile.protocol.RewindCheckpointSummary
import dev.aura.mobile.protocol.StaffClarificationItem
import dev.aura.mobile.protocol.WorkspaceCheckpointDiff
import kotlin.math.roundToLong

enum class ActivityFilterKind(val label: String) {
    ALL("All"),
    CENTER("Command Runs"),
    STAFF("Delegated"),
    CHILD("Sub-agents"),
}

enum class ActivityScopeFilter(val label: String) {
    THIS_CHAT("This Chat"),
    ALL_CHATS("All Chats"),
}

enum class RunDetailTab(val label: String) {
    TIMELINE("Timeline"),
    WORKERS("Workers"),
    BOARD("Board"),
    OUTPUT("Output"),
}

@Immutable
data class ActivityUiState(
    val runs: List<ActivityRunItem> = emptyList(),
    val pendingStaffClarifications: List<StaffClarificationItem> = emptyList(),
    val loading: Boolean = false,
    val showingCachedOffline: Boolean = false,
    val lastSyncedAt: String = "",
    val error: String? = null,
    val filterKind: ActivityFilterKind = ActivityFilterKind.ALL,
    val scopeFilter: ActivityScopeFilter = ActivityScopeFilter.ALL_CHATS,
    val showTerminal: Boolean = true,
    val dismissedFailureRunKeys: Set<String> = emptySet(),
    val detail: RunDetailSheetState? = null,
) {
    val activeRunCount: Int
        get() = runs.count { !isTerminalActivityState(it.state) }

    val failedRunCount: Int
        get() = runs.count { isFailureActivityState(it.state) && it.stableKey !in dismissedFailureRunKeys }

    val waitingKeys: Set<String>
        get() {
            val keys = LinkedHashSet<String>()
            pendingStaffClarifications.forEach { cl ->
                if (cl.state.equals("pending", ignoreCase = true)) {
                    val key = cl.childId.ifBlank { if (cl.tokenId.isNotBlank()) "clar:${cl.tokenId}" else "" }
                    if (key.isNotBlank()) keys.add(key)
                }
            }
            runs.forEach { run ->
                if (run.state.equals("awaiting_clarification", ignoreCase = true) ||
                    run.state.equals("awaiting_approval", ignoreCase = true)
                ) {
                    if (run.id.isNotBlank()) keys.add(run.id)
                }
            }
            return keys
        }

    val waitingCount: Int
        get() = waitingKeys.size

    val liveAgentsBadgeCount: Int
        get() {
            val activeCenterIds = runs
                .filter { it.kind.equals("center", ignoreCase = true) && !isTerminalActivityState(it.state) }
                .map { it.id }
                .toSet()
            val ids = LinkedHashSet<String>()
            runs.forEach { run ->
                val isNestedActiveWorker = run.kind.equals("worker", ignoreCase = true) &&
                    run.parentRunId.isNotBlank() &&
                    run.parentRunId in activeCenterIds
                if (!isTerminalActivityState(run.state) && !isNestedActiveWorker && run.id.isNotBlank()) {
                    ids.add(run.id)
                }
                if (isFailureActivityState(run.state) && run.stableKey !in dismissedFailureRunKeys && run.id.isNotBlank()) {
                    ids.add(run.id)
                }
            }
            ids.addAll(waitingKeys)
            return ids.size
        }

    val drawerStatusLabel: String?
        get() = when {
            failedRunCount > 0 -> if (failedRunCount == 1) "1 failed" else "$failedRunCount failed"
            waitingCount > 0 -> if (waitingCount == 1) "1 waiting" else "$waitingCount waiting"
            activeRunCount > 0 -> if (activeRunCount == 1) "1 running" else "$activeRunCount running"
            else -> null
        }
}

@Immutable
data class RunDetailSheetState(
    val run: ActivityRunItem,
    val selectedTab: RunDetailTab = RunDetailTab.TIMELINE,
    val parentRun: ActivityRunItem? = null,
    val selectedSteerTarget: String = "",
    val trace: ActivityTraceResponse? = null,
    val traceLoading: Boolean = false,
    val traceError: String? = null,
    val boardMessages: List<CommandBoardMessage> = emptyList(),
    val diff: ChildDiffOutput? = null,
    val diffLoading: Boolean = false,
    val diffError: String? = null,
    val selectedHarvestStrategy: String = "squash",
    val busyAction: Boolean = false,
    val actionMessage: String? = null,
    val actionIsError: Boolean = false,
    val steerSuccessSeq: Long = 0L,
    val traceRequestSeq: Long = 0L,
    val diffRequestSeq: Long = 0L,
)

@Immutable
data class LiveAgentsDisplayModel(
    val pendingClarifications: List<StaffClarificationItem> = emptyList(),
    val awaitingApprovalRuns: List<ActivityRunItem> = emptyList(),
    val failedRuns: List<ActivityRunItem> = emptyList(),
    val harvestableRuns: List<ActivityRunItem> = emptyList(),
    val attentionKeys: Set<String> = emptySet(),
    val topLevelRuns: List<ActivityRunItem> = emptyList(),
    val workersByCenterId: Map<String, List<ActivityRunItem>> = emptyMap(),
    val showErrorBanner: Boolean = false,
    val errorMessage: String? = null,
    val showSkeleton: Boolean = false,
    val showEmptyState: Boolean = false,
) {
    val hasAttentionItems: Boolean
        get() = pendingClarifications.isNotEmpty() ||
            awaitingApprovalRuns.isNotEmpty() ||
            failedRuns.isNotEmpty() ||
            harvestableRuns.isNotEmpty()
}

enum class LiveBannerPriority {
    NEEDS_ACTION,
    FAILED,
    RUNNING_AGENTS,
    ACTIVE_CANVAS,
}

@Immutable
data class LiveActivityBannerState(
    val priority: LiveBannerPriority,
    val headline: String,
    val detail: String = "",
    val runs: List<ActivityRunItem> = emptyList(),
    val canvasPanels: List<CanvasPanel> = emptyList(),
    val costLabel: String = "",
    val hasActiveRuns: Boolean = false,
)

@Immutable
data class InlineFailureGroup(
    val turnId: String,
    val errorCode: String,
    val runs: List<ActivityRunItem>,
    val primarySpecialist: String,
    val primaryFailedTool: String,
    val primarySummary: String,
    val explanation: String,
)

@Immutable
data class RewindSheetState(
    val sessionId: String,
    val checkpoints: List<RewindCheckpointSummary> = emptyList(),
    val loading: Boolean = false,
    val error: String? = null,
    val selectedCheckpointId: String? = null,
    val mode: String = "both",
    val previewLoading: Boolean = false,
    val previewDiff: WorkspaceCheckpointDiff? = null,
    val previewError: String? = null,
)

fun isTerminalActivityState(state: String): Boolean = when (state.trim().lowercase()) {
    "succeeded", "failed", "cancelled", "deadline_exceeded", "interrupted" -> true
    else -> false
}

fun isFailureActivityState(state: String): Boolean = when (state.trim().lowercase()) {
    "failed", "deadline_exceeded", "interrupted" -> true
    else -> false
}

fun isHarvestableWorktree(run: ActivityRunItem): Boolean {
    val wt = run.worktreeSummary ?: return false
    if (wt.branch.isBlank()) return false
    if (wt.harvestState.isNotBlank()) return false
    return wt.commitsAhead > 0 || wt.dirty
}

fun humanFailureExplanation(errorCode: String): String = when (errorCode.trim().lowercase()) {
    "budget_exceeded" -> "This run hit its token budget before finishing. Retry with a higher budget or narrower scope."
    "tool_budget_exceeded" -> "This run hit its tool call limit before finishing."
    "deadline_exceeded" -> "This run exceeded its time limit before completing."
    "provider_rate_limited" -> "The model provider rate-limited this specialist. Retry shortly."
    "provider_error", "model_unavailable" -> "The model provider returned an error while running this specialist."
    "tool_denied" -> "A required tool call was blocked by policy."
    "approval_denied" -> "A required approval was denied or expired."
    "cancelled" -> "This run was cancelled."
    "interrupted" -> "This run was interrupted before completion."
    else -> "The delegated run ended with an error. Inspect the trace for exact details."
}

fun formatCostMicros(costMicros: Long): String {
    if (costMicros <= 0L) return ""
    val dollars = costMicros.toDouble() / 1_000_000.0
    return if (dollars < 0.01) {
        val rounded = (dollars * 1000.0).roundToLong() / 1000.0
        "$$rounded"
    } else {
        val cents = (dollars * 100.0).roundToLong()
        val whole = cents / 100
        val rem = cents % 100
        "$$whole.${rem.toString().padStart(2, '0')}"
    }
}

fun formatElapsedCompact(seconds: Int): String = formatElapsedCompact(seconds.toLong())

fun formatElapsedCompact(seconds: Long): String = when {
    seconds >= 3600L -> "${seconds / 3600L}h ${((seconds % 3600L) / 60L).toString().padStart(2, '0')}m"
    seconds >= 60L -> "${seconds / 60L}m ${(seconds % 60L).toString().padStart(2, '0')}s"
    seconds > 0L -> "${seconds}s"
    else -> "0s"
}

fun computeElapsedSeconds(createdAt: String, nowEpochMillis: Long): Long? {
    if (createdAt.isBlank()) return null
    val createdMs = parseIsoEpochMillis(createdAt) ?: return null
    return ((nowEpochMillis - createdMs) / 1_000L).coerceAtLeast(0L)
}

fun mergeBoardMessages(
    existing: List<CommandBoardMessage>,
    incoming: List<CommandBoardMessage>,
): List<CommandBoardMessage> {
    if (existing.isEmpty()) return incoming.sortedBy { it.seq }
    if (incoming.isEmpty()) return existing.sortedBy { it.seq }
    val bySeq = LinkedHashMap<Long, CommandBoardMessage>(existing.size + incoming.size)
    existing.forEach { msg -> bySeq[msg.seq] = msg }
    incoming.forEach { inc ->
        val cur = bySeq[inc.seq]
        bySeq[inc.seq] = if (cur == null) {
            inc
        } else {
            CommandBoardMessage(
                runId = inc.runId.ifBlank { cur.runId },
                seq = inc.seq,
                senderRole = inc.senderRole.ifBlank { cur.senderRole },
                senderName = inc.senderName.ifBlank { cur.senderName },
                mentions = inc.mentions.ifEmpty { cur.mentions },
                body = inc.body.ifBlank { cur.body },
                tainted = inc.tainted || cur.tainted,
                taintSource = inc.taintSource.ifBlank { cur.taintSource },
                createdAt = inc.createdAt.ifBlank { cur.createdAt },
            )
        }
    }
    return bySeq.values.sortedBy { it.seq }
}

fun resolvePendingClarification(
    clarifications: List<StaffClarificationItem>,
    run: ActivityRunItem,
): StaffClarificationItem? {
    val pending = clarifications.filter { it.state.equals("pending", ignoreCase = true) }
    if (pending.isEmpty()) return null
    pending.firstOrNull { it.childId.isNotBlank() && it.childId == run.id }?.let { return it }
    val actionId = run.pendingAction?.actionId.orEmpty()
    if (actionId.isNotBlank()) {
        pending.firstOrNull { it.tokenId == actionId }?.let { return it }
    }
    pending.firstOrNull { it.childId.isBlank() && it.tokenId.isNotBlank() && it.tokenId == run.id }?.let { return it }
    if (run.state.equals("awaiting_clarification", ignoreCase = true) && run.agentId.isNotBlank()) {
        pending.firstOrNull {
            it.childId.isBlank() &&
                it.specialistId.equals(run.agentId, ignoreCase = true) &&
                (it.parentSessionId.isBlank() || it.parentSessionId == run.parentSessionId)
        }?.let { return it }
    }
    return null
}

fun resolveLinkedApproval(
    approvals: List<ApprovalCardView>,
    run: ActivityRunItem,
): ApprovalCardView? {
    val open = approvals.filter {
        it.state.equals("pending", ignoreCase = true) || it.state.equals("opening", ignoreCase = true)
    }
    if (open.isEmpty()) return null
    val actionId = run.pendingAction?.actionId.orEmpty()
    if (actionId.isNotBlank()) {
        open.firstOrNull { it.tokenId == actionId || it.approvalId == actionId }?.let { return it }
    }
    if (run.childSessionId.isNotBlank()) {
        open.firstOrNull { it.sessionId == run.childSessionId }?.let { return it }
    }
    if (run.state.equals("awaiting_approval", ignoreCase = true) && run.parentSessionId.isNotBlank()) {
        if (run.parentTurnId.isNotBlank()) {
            open.firstOrNull { it.sessionId == run.parentSessionId && it.turnId == run.parentTurnId }?.let { return it }
        }
        open.firstOrNull { it.sessionId == run.parentSessionId }?.let { return it }
    }
    return null
}

fun syntheticClarificationRun(clarification: StaffClarificationItem): ActivityRunItem = ActivityRunItem(
    kind = "staff",
    id = clarification.childId.ifBlank { clarification.tokenId },
    parentSessionId = clarification.parentSessionId,
    agentId = clarification.specialistId,
    name = clarification.specialistName.ifBlank { clarification.specialistId },
    taskSummary = clarification.contextSummary,
    state = "awaiting_clarification",
    createdAt = clarification.createdAt,
)

fun findRunForDeepLink(
    runs: List<ActivityRunItem>,
    clarifications: List<StaffClarificationItem>,
    refId: String,
): ActivityRunItem? {
    val trimmed = refId.trim()
    if (trimmed.isBlank()) return null
    runs.firstOrNull { it.id == trimmed }?.let { return it }
    runs.firstOrNull { it.childSessionId == trimmed }?.let { return it }
    clarifications.firstOrNull { it.tokenId == trimmed }?.let { cl ->
        if (cl.childId.isNotBlank()) {
            runs.firstOrNull { it.id == cl.childId }?.let { return it }
        }
        return syntheticClarificationRun(cl)
    }
    return null
}

fun buildLiveAgentsDisplayModel(
    activity: ActivityUiState,
    activeSessionId: String,
): LiveAgentsDisplayModel {
    val scopedRuns = when (activity.scopeFilter) {
        ActivityScopeFilter.THIS_CHAT -> activity.runs.filter {
            activeSessionId.isBlank() || it.parentSessionId == activeSessionId
        }
        ActivityScopeFilter.ALL_CHATS -> activity.runs
    }
    val scopedClarifications = activity.pendingStaffClarifications.filter { cl ->
        cl.state.equals("pending", ignoreCase = true) && when (activity.scopeFilter) {
            ActivityScopeFilter.THIS_CHAT -> activeSessionId.isBlank() ||
                cl.parentSessionId.isBlank() ||
                cl.parentSessionId == activeSessionId
            ActivityScopeFilter.ALL_CHATS -> true
        }
    }

    val attentionKeys = LinkedHashSet<String>()
    scopedClarifications.forEach { cl ->
        val matched = scopedRuns.firstOrNull {
            (cl.childId.isNotBlank() && it.id == cl.childId) ||
                (cl.childId.isBlank() && cl.tokenId.isNotBlank() && it.id == cl.tokenId)
        }
        if (matched != null) {
            attentionKeys.add(matched.stableKey)
        }
    }

    val awaitingApprovalRuns = scopedRuns.filter {
        it.state.equals("awaiting_approval", ignoreCase = true) && it.stableKey !in attentionKeys
    }
    awaitingApprovalRuns.forEach { attentionKeys.add(it.stableKey) }

    val failedRuns = scopedRuns
        .filter {
            isFailureActivityState(it.state) &&
                it.stableKey !in activity.dismissedFailureRunKeys &&
                it.stableKey !in attentionKeys
        }
        .take(3)
    failedRuns.forEach { attentionKeys.add(it.stableKey) }

    val harvestableRuns = scopedRuns
        .filter { isHarvestableWorktree(it) && it.stableKey !in attentionKeys }
        .take(3)
    harvestableRuns.forEach { attentionKeys.add(it.stableKey) }

    val terminalFiltered = scopedRuns.filter { run ->
        activity.showTerminal || !isTerminalActivityState(run.state)
    }

    val excludeAttention = activity.filterKind == ActivityFilterKind.ALL
    val visibleCenters = terminalFiltered.filter { run ->
        run.kind.equals("center", ignoreCase = true) &&
            (!excludeAttention || run.stableKey !in attentionKeys)
    }
    val visibleCenterIds = visibleCenters.map { it.id }.toSet()

    val workersByCenterId = LinkedHashMap<String, MutableList<ActivityRunItem>>()
    if (activity.filterKind == ActivityFilterKind.ALL || activity.filterKind == ActivityFilterKind.CENTER) {
        terminalFiltered.forEach { run ->
            if (run.kind.equals("worker", ignoreCase = true) &&
                run.parentRunId.isNotBlank() &&
                run.parentRunId in visibleCenterIds
            ) {
                workersByCenterId.getOrPut(run.parentRunId) { mutableListOf() }.add(run)
            }
        }
    }
    val nestedWorkerKeys = workersByCenterId.values.flatten().map { it.stableKey }.toSet()

    val topLevelRuns = terminalFiltered.filter { run ->
        if (excludeAttention && run.stableKey in attentionKeys) return@filter false
        if (run.stableKey in nestedWorkerKeys) return@filter false
        when (activity.filterKind) {
            ActivityFilterKind.ALL -> true
            ActivityFilterKind.CENTER -> run.kind.equals("center", ignoreCase = true)
            ActivityFilterKind.STAFF -> run.kind.equals("staff", ignoreCase = true)
            ActivityFilterKind.CHILD -> run.kind.equals("child", ignoreCase = true) || run.kind.equals("worker", ignoreCase = true)
        }
    }

    val showErrorBanner = !activity.error.isNullOrBlank() && !activity.showingCachedOffline
    val hasAttentionVisible = activity.filterKind == ActivityFilterKind.ALL &&
        (scopedClarifications.isNotEmpty() || awaitingApprovalRuns.isNotEmpty() || failedRuns.isNotEmpty() || harvestableRuns.isNotEmpty())
    val hasVisibleContent = topLevelRuns.isNotEmpty() || hasAttentionVisible
    val showSkeleton = activity.loading && !hasVisibleContent && !showErrorBanner
    val showEmptyState = !activity.loading && !showErrorBanner && !hasVisibleContent

    return LiveAgentsDisplayModel(
        pendingClarifications = scopedClarifications,
        awaitingApprovalRuns = awaitingApprovalRuns,
        failedRuns = failedRuns,
        harvestableRuns = harvestableRuns,
        attentionKeys = attentionKeys,
        topLevelRuns = topLevelRuns,
        workersByCenterId = workersByCenterId.mapValues { it.value.toList() },
        showErrorBanner = showErrorBanner,
        errorMessage = if (showErrorBanner) activity.error else null,
        showSkeleton = showSkeleton,
        showEmptyState = showEmptyState,
    )
}

fun applyChildUpdated(
    runs: List<ActivityRunItem>,
    payload: ActivityChildUpdatedPayload,
): List<ActivityRunItem> {
    if (payload.childId.isBlank()) return runs
    val kind = payload.kind.ifBlank { "child" }.lowercase()
    val existing = runs.firstOrNull { it.id == payload.childId && it.kind.equals(kind, ignoreCase = true) }
        ?: runs.firstOrNull { it.id == payload.childId }
    val updated = ActivityRunItem(
        kind = existing?.kind ?: kind,
        id = payload.childId,
        childSessionId = payload.childSessionId.ifBlank { existing?.childSessionId.orEmpty() },
        parentSessionId = payload.parentSessionId.ifBlank { existing?.parentSessionId.orEmpty() },
        parentTurnId = payload.parentTurnId.ifBlank { existing?.parentTurnId.orEmpty() },
        parentRunId = existing?.parentRunId.orEmpty(),
        agentId = payload.agentId.ifBlank { existing?.agentId.orEmpty() },
        name = payload.name.ifBlank { existing?.name.orEmpty() },
        title = existing?.title.orEmpty(),
        taskSummary = payload.taskSummary.ifBlank { existing?.taskSummary.orEmpty() },
        state = payload.state.ifBlank { existing?.state ?: "running" },
        focus = existing?.focus.orEmpty(),
        focusTool = payload.focusTool,
        background = payload.background,
        tokensUsed = payload.tokensUsed,
        budgetTokens = if (payload.budgetTokens > 0L) payload.budgetTokens else existing?.budgetTokens ?: 0L,
        costMicros = payload.costMicros,
        tainted = payload.tainted || (existing?.tainted == true),
        errorCode = payload.errorCode.ifBlank { existing?.errorCode.orEmpty() },
        errorMessage = payload.errorMessage.ifBlank { existing?.errorMessage.orEmpty() },
        failedTool = payload.failedTool.ifBlank { existing?.failedTool.orEmpty() },
        steps = existing?.steps.orEmpty(),
        workers = existing?.workers.orEmpty(),
        verification = existing?.verification,
        pendingAction = existing?.pendingAction,
        worktreeSummary = payload.worktreeSummary ?: existing?.worktreeSummary,
        createdAt = existing?.createdAt?.ifBlank { payload.updatedAt } ?: payload.updatedAt,
        updatedAt = payload.updatedAt.ifBlank { existing?.updatedAt.orEmpty() },
        completedAt = if (isTerminalActivityState(payload.state)) {
            payload.updatedAt.ifBlank { existing?.completedAt }
        } else {
            existing?.completedAt
        },
    )
    val next = runs.filterNot { it.id == updated.id && it.kind.equals(updated.kind, ignoreCase = true) }
    return (listOf(updated) + next).sortedByDescending { it.updatedAt.ifBlank { it.createdAt } }
}

fun applyCenterSnapshot(
    runs: List<ActivityRunItem>,
    payload: ActivityCenterSnapshotPayload,
): List<ActivityRunItem> {
    if (payload.runId.isBlank()) return runs
    val existing = runs.firstOrNull { it.id == payload.runId && it.kind.equals("center", ignoreCase = true) }
    val updated = ActivityRunItem(
        kind = "center",
        id = payload.runId,
        childSessionId = existing?.childSessionId.orEmpty(),
        parentSessionId = payload.parentSessionId.ifBlank { existing?.parentSessionId.orEmpty() },
        parentTurnId = existing?.parentTurnId.orEmpty(),
        parentRunId = existing?.parentRunId.orEmpty(),
        agentId = existing?.agentId.orEmpty(),
        name = payload.title.ifBlank { existing?.name.orEmpty() },
        title = payload.title.ifBlank { existing?.title.orEmpty() },
        taskSummary = payload.focus.ifBlank { existing?.taskSummary.orEmpty() },
        state = payload.state.ifBlank { existing?.state ?: "running" },
        focus = payload.focus,
        focusTool = existing?.focusTool.orEmpty(),
        background = true,
        tokensUsed = payload.tokensUsed,
        budgetTokens = existing?.budgetTokens ?: 0L,
        costMicros = payload.costMicros,
        tainted = payload.tainted || (existing?.tainted == true),
        errorCode = existing?.errorCode.orEmpty(),
        errorMessage = existing?.errorMessage.orEmpty(),
        failedTool = existing?.failedTool.orEmpty(),
        steps = payload.steps,
        workers = payload.workers,
        verification = payload.verification ?: existing?.verification,
        pendingAction = payload.pendingAction,
        worktreeSummary = existing?.worktreeSummary,
        createdAt = existing?.createdAt?.ifBlank { payload.updatedAt } ?: payload.updatedAt,
        updatedAt = payload.updatedAt.ifBlank { existing?.updatedAt.orEmpty() },
        completedAt = if (isTerminalActivityState(payload.state)) {
            payload.updatedAt.ifBlank { existing?.completedAt }
        } else {
            existing?.completedAt
        },
    )
    val next = runs.filterNot { it.id == updated.id && it.kind.equals("center", ignoreCase = true) }
    return (listOf(updated) + next).sortedByDescending { it.updatedAt.ifBlank { it.createdAt } }
}

fun applyStaffClarification(
    items: List<StaffClarificationItem>,
    payload: ActivityStaffClarificationPayload,
): List<StaffClarificationItem> {
    if (payload.tokenId.isBlank()) return items
    val isPending = payload.state.equals("pending", ignoreCase = true)
    val filtered = items.filterNot { it.tokenId == payload.tokenId }
    if (!isPending) return filtered
    val entry = StaffClarificationItem(
        tokenId = payload.tokenId,
        childId = payload.childId,
        parentSessionId = payload.parentSessionId,
        specialistId = payload.specialistId,
        specialistName = payload.specialistName,
        question = payload.question,
        contextSummary = payload.contextSummary,
        state = payload.state,
        createdAt = "",
        expiresAt = payload.expiresAt,
    )
    return listOf(entry) + filtered
}

fun appendBoardMessage(
    existing: List<CommandBoardMessage>,
    payload: ActivityCenterMessagePayload,
): List<CommandBoardMessage> {
    if (existing.any { it.seq == payload.seq && it.runId == payload.runId }) return existing
    val added = CommandBoardMessage(
        runId = payload.runId,
        seq = payload.seq,
        senderRole = payload.senderRole,
        senderName = payload.sender,
        mentions = payload.recipients,
        body = payload.body,
        tainted = payload.tainted,
        createdAt = payload.createdAt,
    )
    return (existing + added).sortedBy { it.seq }
}

fun resolveLiveActivityBanner(
    runs: List<ActivityRunItem>,
    pendingClarifications: List<StaffClarificationItem>,
    activeCanvasPanels: List<CanvasPanel>,
    activeSessionId: String,
    dismissedFailureRunKeys: Set<String> = emptySet(),
): LiveActivityBannerState? {
    val sessionRuns = runs.filter { run ->
        activeSessionId.isBlank() || run.parentSessionId == activeSessionId
    }
    val sessionClarifications = pendingClarifications.filter { cl ->
        cl.state.equals("pending", ignoreCase = true) &&
            (activeSessionId.isBlank() || cl.parentSessionId.isBlank() || cl.parentSessionId == activeSessionId)
    }
    val activeRuns = sessionRuns.filter { !isTerminalActivityState(it.state) }
    val failedRuns = sessionRuns.filter { isFailureActivityState(it.state) && it.stableKey !in dismissedFailureRunKeys }

    if (sessionClarifications.isNotEmpty()) {
        val first = sessionClarifications.first()
        val count = sessionClarifications.size
        val headline = if (count == 1) {
            "Specialist question · ${first.specialistName.ifBlank { first.specialistId }}"
        } else {
            "$count specialist questions waiting"
        }
        return LiveActivityBannerState(
            priority = LiveBannerPriority.NEEDS_ACTION,
            headline = headline,
            detail = first.question,
            runs = (activeRuns + failedRuns).distinctBy { it.stableKey },
            canvasPanels = activeCanvasPanels,
            hasActiveRuns = activeRuns.isNotEmpty(),
        )
    }

    if (failedRuns.isNotEmpty()) {
        val first = failedRuns.first()
        val count = failedRuns.size
        val headline = if (count == 1) {
            "1 delegation failed · ${first.displayName}"
        } else {
            "$count delegations failed · ${first.displayName}"
        }
        val detail = first.errorCode.ifBlank { first.state }
        return LiveActivityBannerState(
            priority = LiveBannerPriority.FAILED,
            headline = headline,
            detail = detail,
            runs = (failedRuns + activeRuns).distinctBy { it.stableKey },
            canvasPanels = activeCanvasPanels,
            hasActiveRuns = activeRuns.isNotEmpty(),
        )
    }

    if (activeRuns.isNotEmpty()) {
        val totalCost = activeRuns.sumOf { it.costMicros }
        val centerRun = activeRuns.firstOrNull { it.kind.equals("center", ignoreCase = true) }
        val stepSuffix = if (centerRun != null && centerRun.steps.isNotEmpty()) {
            val done = centerRun.steps.count { it.status.equals("done", ignoreCase = true) }
            " · $done/${centerRun.steps.size} steps"
        } else {
            ""
        }
        val count = activeRuns.size
        val headline = if (count == 1) {
            "1 agent working$stepSuffix"
        } else {
            "$count agents working$stepSuffix"
        }
        val focus = activeRuns.firstNotNullOfOrNull { it.focusTool.takeIf(String::isNotBlank) ?: it.focus.takeIf(String::isNotBlank) }
            .orEmpty()
        return LiveActivityBannerState(
            priority = LiveBannerPriority.RUNNING_AGENTS,
            headline = headline,
            detail = focus,
            runs = activeRuns,
            canvasPanels = activeCanvasPanels,
            costLabel = formatCostMicros(totalCost),
            hasActiveRuns = true,
        )
    }

    if (activeCanvasPanels.isNotEmpty()) {
        val top = activeCanvasPanels.first()
        return LiveActivityBannerState(
            priority = LiveBannerPriority.ACTIVE_CANVAS,
            headline = top.title.ifBlank { "Live Canvas" },
            detail = panelHudSubtitle(top),
            runs = emptyList(),
            canvasPanels = activeCanvasPanels,
            hasActiveRuns = false,
        )
    }

    return null
}

fun groupTurnFailures(
    runs: List<ActivityRunItem>,
    sessionId: String,
): Map<String, InlineFailureGroup> {
    if (sessionId.isBlank()) return emptyMap()
    val failedByTurn = runs
        .filter { it.parentSessionId == sessionId && it.parentTurnId.isNotBlank() && isFailureActivityState(it.state) }
        .groupBy { it.parentTurnId }

    return failedByTurn.mapValues { (turnId, turnRuns) ->
        val primary = turnRuns.first()
        val dominantCode = turnRuns
            .map { it.errorCode.ifBlank { it.state } }
            .groupingBy { it }
            .eachCount()
            .maxByOrNull { it.value }
            ?.key
            ?: primary.state
        val specialist = primary.displayName
        val failedTool = turnRuns.firstNotNullOfOrNull { it.failedTool.takeIf(String::isNotBlank) }.orEmpty()
        val summary = primary.errorMessage.ifBlank { humanFailureExplanation(dominantCode) }
        InlineFailureGroup(
            turnId = turnId,
            errorCode = dominantCode,
            runs = turnRuns,
            primarySpecialist = specialist,
            primaryFailedTool = failedTool,
            primarySummary = summary,
            explanation = humanFailureExplanation(dominantCode),
        )
    }
}

fun formatFailureDiagnosticsBundle(group: InlineFailureGroup): String = buildString {
    appendLine("## Aura Delegation Failure Diagnostics")
    appendLine("- Turn ID: `${group.turnId}`")
    appendLine("- Error Code: `${group.errorCode}`")
    appendLine("- Count: ${group.runs.size}")
    if (group.primaryFailedTool.isNotBlank()) {
        appendLine("- Failed Tool: `${group.primaryFailedTool}`")
    }
    appendLine("- Summary: ${group.primarySummary}")
    appendLine()
    appendLine("### Runs")
    group.runs.forEach { run ->
        val budget = if (run.budgetTokens > 0L) " (${run.tokensUsed}/${run.budgetTokens} tokens)" else ""
        val tool = if (run.failedTool.isNotBlank()) " during `${run.failedTool}`" else ""
        appendLine("- `${run.kind}:${run.id}` (${run.displayName}) — `${run.errorCode.ifBlank { run.state }}`$tool$budget: ${run.errorMessage.ifBlank { "no detail" }}")
    }
}.trimEnd()

fun formatRunDiagnosticsBundle(run: ActivityRunItem, trace: ActivityTraceResponse? = null): String = buildString {
    appendLine("## Aura Run Diagnostics")
    appendLine("- Run: `${run.kind}:${run.id}` (${run.displayName})")
    appendLine("- State: `${run.state}`")
    if (run.errorCode.isNotBlank()) appendLine("- Error Code: `${run.errorCode}`")
    if (run.failedTool.isNotBlank()) appendLine("- Failed Tool: `${run.failedTool}`")
    if (run.errorMessage.isNotBlank()) appendLine("- Message: ${run.errorMessage}")
    if (run.budgetTokens > 0L) appendLine("- Tokens: ${run.tokensUsed} / ${run.budgetTokens}")
    if (run.costMicros > 0L) appendLine("- Cost: ${formatCostMicros(run.costMicros)}")
    val events = trace?.events.orEmpty().takeLast(10)
    if (events.isNotEmpty()) {
        appendLine()
        appendLine("### Tail Trace")
        events.forEach { ev ->
            val tool = if (ev.toolName.isNotBlank()) " [${ev.toolName}]" else ""
            appendLine("- #${ev.sequence} ${ev.kind}$tool: ${ev.summary}")
        }
    }
}.trimEnd()
