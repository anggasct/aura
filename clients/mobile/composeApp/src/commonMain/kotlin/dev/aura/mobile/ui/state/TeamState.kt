package dev.aura.mobile.ui.state

import androidx.compose.runtime.Immutable
import dev.aura.mobile.network.ClientRuntimeInfo
import dev.aura.mobile.protocol.AppApiException
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ChildDiffOutput
import dev.aura.mobile.protocol.CommandResponsePayload
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.SessionTeamCounts
import dev.aura.mobile.protocol.TeamCheck
import dev.aura.mobile.protocol.TeamGroup
import dev.aura.mobile.protocol.TeamTask
import dev.aura.mobile.protocol.TeamTaskDetailResponse
import dev.aura.mobile.protocol.TeamTaskError
import dev.aura.mobile.protocol.TurnEventExtractor
import dev.aura.mobile.protocol.sanitizeUntrustedDisplay
import dev.aura.mobile.ui.components.WorkCardCheckStatus
import dev.aura.mobile.ui.components.WorkCardState
import dev.aura.mobile.ui.components.WorkTaskState
import dev.aura.mobile.ui.components.currentEpochMillis
import kotlin.math.floor
import kotlin.math.max
import kotlin.math.min

const val TEAM_FINISHED_COLLAPSED_LIMIT: Int = 5
const val TEAM_RECENT_SERVER_LIMIT: Int = 100
const val DEFAULT_TEAM_EXTEND_MICROS: Long = 1_000_000L

private val SETTLED_GROUP_STATES: Set<String> = setOf("done", "partial", "failed", "cancelled")
private val ACTIVE_GROUP_STATES: Set<String> = setOf("working", "checking", "paused_limit")

val BANNED_TEAM_EVERYDAY_REGEX: Regex = Regex(
    """command center|command runs|live agents|delegated?|\bstaff\b|sub-?agent|worktree|child_run|staff_group|\bsteer\b""",
    RegexOption.IGNORE_CASE,
)

val TEAM_FOCUS_TOOL_LABELS: Map<String, String> = mapOf(
    "web_search" to "Web search",
    "web_fetch" to "Read webpage",
    "read_file" to "Read file",
    "write_file" to "Write file",
    "edit_file" to "Edit file",
    "multi_edit" to "Edit files",
    "delete_file" to "Delete file",
    "move_file" to "Move file",
    "list_dir" to "List folder",
    "grep_search" to "Search files",
    "find_files" to "Find files",
    "exec" to "Run command",
    "shell_exec" to "Run command",
    "code_execute" to "Run code",
    "code_mode_run" to "Run code",
    "memory_search" to "Search memory",
    "memory_save" to "Save memory",
    "kb_search" to "Search knowledge",
    "inspect_image" to "Inspect image",
    "browser_navigate" to "Open webpage",
    "browser_snapshot" to "Inspect webpage",
    "browser_click" to "Interact with page",
    "todo_update" to "Update checklist",
    "plan_submit" to "Create plan",
    "plan_step" to "Update plan",
    "aura_operation_search" to "Check Aura tools",
)

val KNOWN_TEAM_ERROR_MESSAGES: Map<String, String> = mapOf(
    "budget_exceeded" to "Ran out of its token limit.",
    "group_budget_exceeded" to "Reached the spending limit.",
    "tool_budget_exceeded" to "Reached its step limit.",
    "deadline_exceeded" to "Ran out of time.",
    "provider_rate_limited" to "The AI service was busy.",
    "provider_error" to "Lost connection to the AI model.",
    "model_unavailable" to "The AI model is unavailable right now.",
    "tool_denied" to "Blocked by your safety settings.",
    "approval_denied" to "You did not allow that step.",
    "cancelled" to "Stopped before finishing.",
    "interrupted" to "Interrupted before finishing.",
    "spawn_failed" to "Could not start this part.",
    "file_not_found" to "Could not open a required file.",
    "permission_denied" to "Not allowed to do that.",
    "network_error" to "Could not reach that site.",
    "timeout" to "Timed out before finishing.",
)

private val TEAM_RFC3339_REGEX = Regex(
    """^(\d{4})-(\d{2})-(\d{2})[Tt ](\d{2}):(\d{2}):(\d{2})(?:\.(\d+))?(?:([Zz])|([+-])(\d{2}):?(\d{2}))$""",
)

data class ParsedTeamTimestamp(
    val epochMs: Long,
    val subMsNanos: Int,
)

private fun civilDaysFromYmd(year: Int, month: Int, day: Int): Long {
    val y = if (month <= 2) year - 1 else year
    val era = if (y >= 0) y / 400 else (y - 399) / 400
    val yoe = y - era * 400
    val doy = (153 * (month + if (month > 2) -3 else 9) + 2) / 5 + day - 1
    val doe = yoe * 365 + yoe / 4 - yoe / 100 + doy
    return era * 146_097L + doe - 719_468L
}

private fun ymdFromCivilDays(zDays: Long): Triple<Int, Int, Int> {
    val z = zDays + 719_468L
    val era = if (z >= 0) z / 146_097L else (z - 146_096L) / 146_097L
    val doe = z - era * 146_097L
    val yoe = (doe - doe / 1460L + doe / 36524L - doe / 146_096L) / 365L
    val y = yoe + era * 400L
    val doy = doe - (365L * yoe + yoe / 4L - yoe / 100L)
    val mp = (5L * doy + 2L) / 153L
    val d = (doy - (153L * mp + 2L) / 5L + 1L).toInt()
    val m = (mp + if (mp < 10L) 3L else -9L).toInt()
    val year = (y + if (m <= 2) 1L else 0L).toInt()
    return Triple(year, m, d)
}

fun parseTeamRfc3339(raw: String?): ParsedTeamTimestamp? {
    val trimmed = raw?.trim().orEmpty()
    if (trimmed.isEmpty()) return null
    val m = TEAM_RFC3339_REGEX.matchEntire(trimmed) ?: return null
    val year = m.groupValues[1].toIntOrNull() ?: return null
    val month = m.groupValues[2].toIntOrNull() ?: return null
    val day = m.groupValues[3].toIntOrNull() ?: return null
    val hour = m.groupValues[4].toIntOrNull() ?: return null
    val minute = m.groupValues[5].toIntOrNull() ?: return null
    val second = m.groupValues[6].toIntOrNull() ?: return null
    if (month !in 1..12 || day !in 1..31 || hour !in 0..23 || minute !in 0..59 || second !in 0..59) {
        return null
    }
    val fracRaw = m.groupValues[7]
    val frac9 = if (fracRaw.isNotEmpty()) fracRaw.take(9).padEnd(9, '0') else "000000000"
    val msPart = frac9.substring(0, 3).toLongOrNull() ?: 0L
    val subMsNanos = frac9.substring(3, 9).toIntOrNull() ?: 0
    var offsetMs = 0L
    if (m.groupValues[8].isEmpty() && m.groupValues[9].isNotEmpty()) {
        val sign = if (m.groupValues[9] == "+") 1L else -1L
        val offH = m.groupValues[10].toLongOrNull() ?: 0L
        val offM = m.groupValues[11].toLongOrNull() ?: 0L
        offsetMs = sign * (offH * 60L + offM) * 60_000L
    }
    val days = civilDaysFromYmd(year, month, day)
    val utcMs = ((days * 86_400L) + (hour * 3_600L) + (minute * 60L) + second) * 1_000L + msPart
    return ParsedTeamTimestamp(epochMs = utcMs - offsetMs, subMsNanos = subMsNanos)
}

fun compareTeamRfc3339(a: String?, b: String?): Int {
    val pa = parseTeamRfc3339(a)
    val pb = parseTeamRfc3339(b)
    if (pa == null && pb == null) return 0
    if (pa == null) return -1
    if (pb == null) return 1
    if (pa.epochMs != pb.epochMs) return if (pa.epochMs < pb.epochMs) -1 else 1
    if (pa.subMsNanos != pb.subMsNanos) return if (pa.subMsNanos < pb.subMsNanos) -1 else 1
    return 0
}

fun sortTeamGroups(groups: List<TeamGroup>): List<TeamGroup> =
    groups.sortedWith { a, b ->
        val cmp = compareTeamRfc3339(b.updatedAt, a.updatedAt)
        if (cmp != 0) cmp else b.id.compareTo(a.id)
    }

fun teamGroupFinishedTimestamp(group: TeamGroup): String {
    val completed = group.completedAt?.trim().orEmpty()
    if (completed.isNotEmpty()) return completed
    return group.updatedAt.trim()
}

fun sortFinishedTeamGroups(groups: List<TeamGroup>): List<TeamGroup> =
    groups.sortedWith { a, b ->
        val cmp = compareTeamRfc3339(teamGroupFinishedTimestamp(b), teamGroupFinishedTimestamp(a))
        if (cmp != 0) {
            cmp
        } else {
            val updCmp = compareTeamRfc3339(b.updatedAt, a.updatedAt)
            if (updCmp != 0) updCmp else b.id.compareTo(a.id)
        }
    }

fun resolveOwnerTimeZone(ownerTimezone: String?): String? =
    ClientRuntimeInfo.resolveTimeZoneId(ownerTimezone)

fun calendarDateKeyInTimeZone(
    epochMs: Long,
    ownerTimezone: String? = null,
    tzOffsetProvider: ((Long) -> Long)? = null,
): String {
    val offsetMs = tzOffsetProvider?.invoke(epochMs)
        ?: ClientRuntimeInfo.timezoneOffsetMillis(resolveOwnerTimeZone(ownerTimezone), epochMs)
    val localMs = epochMs + offsetMs
    val dayNumber = floor(localMs.toDouble() / 86_400_000.0).toLong()
    val (year, month, day) = ymdFromCivilDays(dayNumber)
    val yStr = year.toString().padStart(4, '0')
    val mStr = month.toString().padStart(2, '0')
    val dStr = day.toString().padStart(2, '0')
    return "$yStr-$mStr-$dStr"
}

fun isTeamGroupFinishedToday(
    group: TeamGroup,
    ownerTimezone: String? = null,
    nowMs: Long = currentEpochMillis(),
    tzOffsetProvider: ((Long) -> Long)? = null,
): Boolean {
    val parsed = parseTeamRfc3339(teamGroupFinishedTimestamp(group)) ?: return false
    val tz = resolveOwnerTimeZone(ownerTimezone)
    val groupKey = calendarDateKeyInTimeZone(parsed.epochMs, tz, tzOffsetProvider)
    val todayKey = calendarDateKeyInTimeZone(nowMs, tz, tzOffsetProvider)
    return groupKey == todayKey
}

fun msUntilNextOwnerMidnight(
    nowMs: Long = currentEpochMillis(),
    ownerTimezone: String? = null,
    tzOffsetProvider: ((Long) -> Long)? = null,
): Long {
    val tz = resolveOwnerTimeZone(ownerTimezone)
    val todayKey = calendarDateKeyInTimeZone(nowMs, tz, tzOffsetProvider)
    val maxWindowMs = 26L * 3_600_000L
    val stepMs = 3_600_000L
    var hi = nowMs + stepMs
    while (hi - nowMs < maxWindowMs && calendarDateKeyInTimeZone(hi, tz, tzOffsetProvider) == todayKey) {
        hi += stepMs
    }
    if (calendarDateKeyInTimeZone(hi, tz, tzOffsetProvider) == todayKey) {
        return maxWindowMs
    }
    var lo = max(nowMs, hi - stepMs)
    while (hi - lo > 1_000L) {
        val mid = lo + (hi - lo) / 2L
        if (calendarDateKeyInTimeZone(mid, tz, tzOffsetProvider) == todayKey) {
            lo = mid
        } else {
            hi = mid
        }
    }
    return min(maxWindowMs, max(1_000L, hi - nowMs + 1_000L))
}

fun mergeTeamGroup(prev: List<TeamGroup>, incoming: TeamGroup): List<TeamGroup> {
    if (incoming.id.isBlank()) return prev
    val idx = prev.indexOfFirst { it.id == incoming.id }
    if (idx >= 0) {
        val existing = prev[idx]
        if (compareTeamRfc3339(incoming.updatedAt, existing.updatedAt) < 0) {
            return prev
        }
        val next = prev.toMutableList()
        next[idx] = incoming
        return sortTeamGroups(next)
    }
    return sortTeamGroups(listOf(incoming) + prev)
}

fun mergeTeamGroups(prev: List<TeamGroup>, incoming: List<TeamGroup>): List<TeamGroup> {
    val byId = LinkedHashMap<String, TeamGroup>()
    for (g in prev) {
        if (g.id.isNotBlank()) byId[g.id] = g
    }
    for (g in incoming) {
        if (g.id.isBlank()) continue
        val existing = byId[g.id]
        if (existing != null && compareTeamRfc3339(g.updatedAt, existing.updatedAt) < 0) {
            continue
        }
        byId[g.id] = g
    }
    return sortTeamGroups(byId.values.toList())
}

fun reconcileTeamGroups(
    prev: List<TeamGroup>,
    authoritative: List<TeamGroup>,
    retainedIds: Set<String> = emptySet(),
): List<TeamGroup> {
    val prevById = LinkedHashMap<String, TeamGroup>()
    for (g in prev) {
        if (g.id.isNotBlank()) prevById[g.id] = g
    }
    val nextById = LinkedHashMap<String, TeamGroup>()
    for (g in authoritative) {
        if (g.id.isBlank()) continue
        val existing = prevById[g.id]
        if (existing != null && compareTeamRfc3339(g.updatedAt, existing.updatedAt) < 0) {
            nextById[g.id] = existing
        } else {
            nextById[g.id] = g
        }
    }
    for (id in retainedIds) {
        if (id !in nextById) {
            prevById[id]?.let { nextById[id] = it }
        }
    }
    return sortTeamGroups(nextById.values.toList())
}

fun isSettledTeamGroup(group: TeamGroup): Boolean =
    group.state.trim().lowercase() in SETTLED_GROUP_STATES

/** Tasks a worker is doing right now, over all chats. */
fun runningTeamTaskCount(groups: List<TeamGroup>): Int =
    groups.sumOf { group -> group.tasks.count { it.state.equals("running", ignoreCase = true) } }

fun isActiveTeamGroup(group: TeamGroup): Boolean =
    group.state.trim().lowercase() in ACTIVE_GROUP_STATES

fun isSyntheticChildGroup(groupId: String): Boolean =
    groupId.startsWith("child:")

fun extractChildIdFromSyntheticGroup(groupId: String): String? {
    if (!isSyntheticChildGroup(groupId)) return null
    return groupId.removePrefix("child:").trim().takeIf { it.isNotEmpty() }
}

private val INVISIBLE_TEAM_FORMAT_CHARS = setOf(
    '\u00AD', '\u200B', '\u200C', '\u200D', '\u2028', '\u2029', '\uFEFF',
)

fun sanitizeTeamText(raw: String?, maxChars: Int = 512): String {
    if (raw.isNullOrEmpty() || maxChars <= 0) return ""
    val flattened = buildString(raw.length) {
        for (ch in raw) {
            val code = ch.code
            if (ch in INVISIBLE_TEAM_FORMAT_CHARS || code in 0x2060..0x2065) continue
            append(if (ch == '\r' || ch == '\n') ' ' else ch)
        }
    }
    return sanitizeUntrustedDisplay(flattened, maxChars)
}

fun sanitizeTeamMultiline(raw: String?, maxChars: Int = 16_000): String {
    if (raw.isNullOrEmpty() || maxChars <= 0) return ""
    return escapeVisibleInboxDisplayText(raw, maxChars)
}

fun visibleTaskPersonaName(task: TeamTask): String? {
    if (task.persona.isBuiltin) return null
    val name = sanitizeTeamText(task.persona.name, 80)
    if (name.isEmpty() || BANNED_TEAM_EVERYDAY_REGEX.containsMatchIn(name)) return null
    return name
}

fun formatTeamFocusTool(focusTool: String?): String {
    val cleaned = focusTool?.trim().orEmpty()
    if (cleaned.isEmpty()) return "Working"
    return TEAM_FOCUS_TOOL_LABELS[cleaned] ?: "Working"
}

fun formatTeamMicrosUsd(micros: Long): String {
    if (micros <= 0L) return "$0.00"
    if (micros < 10_000L) return "<$0.01"
    val cents = (micros + 5_000L) / 10_000L
    val dollars = cents / 100L
    val remCents = (cents % 100L).toString().padStart(2, '0')
    return "$$dollars.$remCents"
}

fun formatElapsedCompact(seconds: Int): String = formatElapsedCompact(seconds.toLong())

fun formatElapsedCompact(seconds: Long): String = when {
    seconds >= 3600L -> "${seconds / 3600L}h ${((seconds % 3600L) / 60L).toString().padStart(2, '0')}m"
    seconds >= 60L -> "${seconds / 60L}m ${(seconds % 60L).toString().padStart(2, '0')}s"
    seconds > 0L -> "${seconds}s"
    else -> "0s"
}

fun formatTeamDuration(
    startedAt: String?,
    completedAt: String?,
    nowMs: Long = currentEpochMillis(),
): String {
    val start = parseTeamRfc3339(startedAt) ?: return ""
    val end = parseTeamRfc3339(completedAt)
    val diffSec = max(0L, ((end?.epochMs ?: nowMs) - start.epochMs) / 1_000L)
    if (diffSec < 60L) return "${max(1L, diffSec)}s"
    val diffMin = diffSec / 60L
    if (diffMin < 60L) return "$diffMin min"
    val diffHr = diffMin / 60L
    val remMin = diffMin % 60L
    return if (remMin > 0L) "${diffHr}h ${remMin}m" else "${diffHr}h"
}

fun formatTeamClockTime(
    iso: String?,
    ownerTimezone: String? = null,
    tzOffsetProvider: ((Long) -> Long)? = null,
): String {
    val parsed = parseTeamRfc3339(iso) ?: return ""
    val offsetMs = tzOffsetProvider?.invoke(parsed.epochMs)
        ?: ClientRuntimeInfo.timezoneOffsetMillis(resolveOwnerTimeZone(ownerTimezone), parsed.epochMs)
    val localMs = parsed.epochMs + offsetMs
    val modDay = ((localMs % 86_400_000L) + 86_400_000L) % 86_400_000L
    val totalMinutes = modDay / 60_000L
    val hh = (totalMinutes / 60L).toInt().coerceIn(0, 23).toString().padStart(2, '0')
    val mm = (totalMinutes % 60L).toInt().coerceIn(0, 59).toString().padStart(2, '0')
    return "$hh:$mm"
}

@Immutable
data class FormattedTeamErrorMessage(
    val text: String,
    val isUnknownCode: Boolean,
)

fun formatTeamErrorMessage(err: TeamTaskError?): FormattedTeamErrorMessage {
    if (err == null) return FormattedTeamErrorMessage(text = "", isUnknownCode = false)
    val code = err.code.trim().lowercase()
    val knownFallback = KNOWN_TEAM_ERROR_MESSAGES[code]
        ?: return FormattedTeamErrorMessage(text = "Something went wrong", isUnknownCode = true)
    val msg = sanitizeTeamText(err.message, 400)
    if (msg.isNotEmpty() && !BANNED_TEAM_EVERYDAY_REGEX.containsMatchIn(msg)) {
        return FormattedTeamErrorMessage(text = msg, isUnknownCode = false)
    }
    return FormattedTeamErrorMessage(text = knownFallback, isUnknownCode = false)
}

@Immutable
data class FormattedTeamActionError(
    val userMessage: String,
    val rawDetail: String,
)

fun formatTeamActionError(err: Throwable): FormattedTeamActionError {
    if (err is AppApiException) {
        val code = err.errorCode.trim().lowercase()
        val rawDetail = listOf(err.errorCode.trim(), err.message.orEmpty().trim())
            .filter { it.isNotEmpty() }
            .joinToString(": ")
        val userMessage = when (code) {
            "staff_group_paused" -> "Paused at its limit. Allow more or finish first."
            "staff_group_closed" -> "This work has already finished."
            "staff_task_not_messageable" -> "This part cannot take new notes."
            "staff_check_required" -> "Changes need a check first."
            "approval_expired", "clarification_expired" -> "That request expired."
            "rate_limited" -> "Too many requests. Try again in a moment."
            "unauthorized" -> "Sign in again to continue."
            "staff_unavailable", "operation_not_exposed", "unavailable" -> "Not available right now."
            "staff_permission_denied" -> "Not allowed."
            "staff_group_not_found", "staff_not_found", "not_found" -> "No longer available."
            "conflict" -> "Already updated. Try again."
            else -> when (err.statusCode) {
                409 -> "Already updated. Try again."
                404 -> "No longer available."
                401, 403 -> "Not allowed."
                else -> "Something went wrong. Try again."
            }
        }
        return FormattedTeamActionError(userMessage = userMessage, rawDetail = rawDetail)
    }
    return FormattedTeamActionError(
        userMessage = "Something went wrong. Try again.",
        rawDetail = err.message?.trim().orEmpty().ifBlank { "unknown error" },
    )
}

fun formatTeamCheckStatus(
    check: TeamCheck?,
    settled: Boolean,
): WorkCardCheckStatus? = when (check?.state?.trim()?.lowercase()) {
    "approved", "passed" -> WorkCardCheckStatus.Approved
    "changes_requested" -> WorkCardCheckStatus.ChangesRequested
    "unavailable" -> WorkCardCheckStatus.Unavailable
    "skipped" -> if (settled) WorkCardCheckStatus.Unavailable else null
    else -> null
}

fun mapTeamTaskState(task: TeamTask): WorkTaskState {
    if (task.question != null || task.approval != null) return WorkTaskState.NeedsYou
    return when (task.state.trim().lowercase()) {
        "waiting" -> WorkTaskState.Waiting
        "starting" -> WorkTaskState.Starting
        "running" -> WorkTaskState.Running
        "paused" -> WorkTaskState.Paused
        "done" -> WorkTaskState.Done
        "failed" -> WorkTaskState.Failed
        "cancelled" -> WorkTaskState.Cancelled
        "skipped" -> WorkTaskState.Skipped
        else -> WorkTaskState.Running
    }
}

@Immutable
data class TeamGroupPresentation(
    val cardState: WorkCardState,
    val stateLabel: String,
    val headline: String,
    val summary: String,
    val hasUnknownError: Boolean,
)

fun describeTeamGroup(group: TeamGroup): TeamGroupPresentation {
    val tasks = group.tasks
    val total = if (group.counts.total > 0) group.counts.total else tasks.size
    val done = if (group.counts.total > 0) group.counts.done else tasks.count { it.state == "done" }
    val state = group.state.trim().lowercase()
    val hasUnknownError = tasks.any { t -> t.error != null && formatTeamErrorMessage(t.error).isUnknownCode }

    if ((state == "working" || state == "checking") && group.queued) {
        return TeamGroupPresentation(
            cardState = WorkCardState.Queued,
            stateLabel = "Starts in a moment",
            headline = "Starts in a moment",
            summary = "Other work is still running. This starts by itself.",
            hasUnknownError = hasUnknownError,
        )
    }

    if (state == "paused_limit") {
        val limitLabel = formatTeamMicrosUsd(if (group.maxCostMicros > 0L) group.maxCostMicros else group.spentMicros)
        val remaining = max(0, total - done)
        val summary = if (done > 0) {
            "$done of $total parts are done. $remaining left."
        } else {
            "$remaining ${if (remaining == 1) "part is" else "parts are"} waiting."
        }
        return TeamGroupPresentation(
            cardState = WorkCardState.PausedLimit,
            stateLabel = "Paused at $limitLabel",
            headline = "Paused at $limitLabel",
            summary = summary,
            hasUnknownError = hasUnknownError,
        )
    }

    if (state == "checking") {
        return TeamGroupPresentation(
            cardState = WorkCardState.Checking,
            stateLabel = "Checking the result",
            headline = "Checking the result",
            summary = "You get the answer when the check is finished.",
            hasUnknownError = hasUnknownError,
        )
    }

    if (state == "working") {
        val workLabel = if (total == 1) "Working on 1 thing" else "Working on $total things"
        if (group.needsYou) {
            return TeamGroupPresentation(
                cardState = WorkCardState.NeedsYou,
                stateLabel = "Needs you",
                headline = workLabel,
                summary = "",
                hasUnknownError = hasUnknownError,
            )
        }
        return TeamGroupPresentation(
            cardState = WorkCardState.Working,
            stateLabel = workLabel,
            headline = workLabel,
            summary = "",
            hasUnknownError = hasUnknownError,
        )
    }

    if (state == "partial") {
        val unfinished = tasks
            .filter { it.state != "done" }
            .map { t ->
                val safeTitle = sanitizeTeamText(t.title, 160).ifBlank { "Task ${t.position}" }
                when {
                    t.error != null -> "$safeTitle: ${formatTeamErrorMessage(t.error).text}"
                    t.state == "skipped" -> "$safeTitle: skipped after an earlier step stopped."
                    t.state == "cancelled" -> "$safeTitle: stopped before finishing."
                    else -> "$safeTitle: did not finish."
                }
            }
        val label = "$done of $total parts are ready"
        return TeamGroupPresentation(
            cardState = WorkCardState.Partial,
            stateLabel = label,
            headline = label,
            summary = unfinished.joinToString(" "),
            hasUnknownError = hasUnknownError,
        )
    }

    if (state == "failed") {
        val reasons = tasks
            .filter { it.error != null || it.state == "failed" }
            .map { t ->
                val safeTitle = sanitizeTeamText(t.title, 160).ifBlank { "Task ${t.position}" }
                val msg = if (t.error != null) formatTeamErrorMessage(t.error).text else "Something went wrong"
                if (tasks.size > 1) "$safeTitle: $msg" else msg
            }
        return TeamGroupPresentation(
            cardState = WorkCardState.Failed,
            stateLabel = "This didn't work out",
            headline = "This didn't work out",
            summary = if (reasons.isNotEmpty()) reasons.joinToString(" ") else "Something went wrong.",
            hasUnknownError = hasUnknownError,
        )
    }

    if (state == "cancelled") {
        val kept = tasks
            .filter { it.state == "done" }
            .mapNotNull { sanitizeTeamText(it.title, 160).takeIf { s -> s.isNotEmpty() } }
        val summary = if (kept.isNotEmpty()) {
            "Kept: ${kept.joinToString(", ")}."
        } else {
            "Nothing was kept from this job."
        }
        return TeamGroupPresentation(
            cardState = WorkCardState.Cancelled,
            stateLabel = "Stopped",
            headline = "Stopped",
            summary = summary,
            hasUnknownError = hasUnknownError,
        )
    }

    val readyChanges = tasks.filter { it.changes.state == "ready" }
    if (readyChanges.isNotEmpty()) {
        val totalFiles = readyChanges.sumOf { it.changes.files }
        return TeamGroupPresentation(
            cardState = WorkCardState.ChangesReady,
            stateLabel = "Changes ready",
            headline = "Changes ready",
            summary = if (totalFiles > 0) {
                "$totalFiles ${if (totalFiles == 1) "file" else "files"} changed, in a separate copy."
            } else {
                "Changes are ready in a separate copy."
            },
            hasUnknownError = hasUnknownError,
        )
    }

    return TeamGroupPresentation(
        cardState = WorkCardState.Done,
        stateLabel = "Done",
        headline = "Done",
        summary = "",
        hasUnknownError = hasUnknownError,
    )
}

@Immutable
data class GroupAttentionSummary(
    val kind: String,
    val prompt: String,
    val personaName: String? = null,
    val taskPosition: Int = 1,
    val tokenId: String? = null,
)

fun findGroupAttention(group: TeamGroup): GroupAttentionSummary? {
    for (task in group.tasks) {
        val q = task.question
        if (q != null) {
            return GroupAttentionSummary(
                kind = "question",
                prompt = sanitizeTeamText(q.text, 400),
                personaName = visibleTaskPersonaName(task),
                taskPosition = task.position,
                tokenId = q.tokenId,
            )
        }
        val a = task.approval
        if (a != null) {
            return GroupAttentionSummary(
                kind = "approval",
                prompt = sanitizeTeamText(a.summary, 400),
                personaName = visibleTaskPersonaName(task),
                taskPosition = task.position,
                tokenId = a.tokenId,
            )
        }
    }
    if (group.state.trim().lowercase() == "paused_limit") {
        val limitLabel = formatTeamMicrosUsd(if (group.maxCostMicros > 0L) group.maxCostMicros else group.spentMicros)
        val firstPos = group.tasks.firstOrNull()?.position ?: 1
        return GroupAttentionSummary(
            kind = "limit",
            prompt = "Paused at $limitLabel",
            taskPosition = firstPos,
        )
    }
    return null
}

fun computeSessionTeamCounts(
    groups: List<TeamGroup>,
    sessionId: String,
    serverCounts: SessionTeamCounts? = null,
): SessionTeamCounts {
    val sessionGroups = groups.filter { it.sessionId == sessionId }
    if (sessionGroups.isEmpty()) {
        return SessionTeamCounts(
            working = serverCounts?.working ?: 0,
            needsYou = serverCounts?.needsYou ?: 0,
        )
    }
    var working = 0
    var needsYou = 0
    for (g in sessionGroups) {
        val st = g.state.trim().lowercase()
        if (st == "working" || st == "checking") {
            working += 1
        }
        if (g.needsYou) {
            needsYou += 1
        }
    }
    return SessionTeamCounts(working = working, needsYou = needsYou)
}

fun resolveTeamSessionTitle(
    sessionId: String,
    groupSessionTitle: String?,
    sessions: List<SessionSummary>,
): String {
    val fromGroup = sanitizeTeamText(groupSessionTitle, 160)
    if (fromGroup.isNotEmpty()) return fromGroup
    val found = sessions.firstOrNull { it.id == sessionId }
    val fromSession = sanitizeTeamText(found?.title, 160)
    if (fromSession.isNotEmpty()) return fromSession
    return "another chat"
}

@Immutable
data class TeamApprovalPolicy(
    val canDecide: Boolean,
    val tainted: Boolean,
    val taintWarning: String?,
    val requiresFullInspection: Boolean,
    val directAllowEnabled: Boolean,
)

fun evaluateTeamApprovalPolicy(
    fullCard: ApprovalCardView?,
    groupTainted: Boolean,
    canDecideApprovals: Boolean,
): TeamApprovalPolicy {
    val rawSource = sanitizeTeamText(fullCard?.taintSource, 120)
    val tainted = groupTainted || rawSource.isNotEmpty()
    val taintWarning = when {
        rawSource.isNotEmpty() -> "Outside content ($rawSource) was in this chat — check carefully before allowing."
        tainted -> "Outside content was in this chat — check carefully before allowing."
        else -> null
    }
    val requiresFullInspection = fullCard == null || fullCard.fullViewRequired
    val directAllowEnabled = canDecideApprovals && !requiresFullInspection
    return TeamApprovalPolicy(
        canDecide = canDecideApprovals,
        tainted = tainted,
        taintWarning = taintWarning,
        requiresFullInspection = requiresFullInspection,
        directAllowEnabled = directAllowEnabled,
    )
}

private val TRAILING_ROUND_SUFFIX_REGEX = Regex(""":[0-9]+$""")

fun extractTeamGroupIdFromRef(rawRef: String): String? {
    val clean = rawRef.trim()
    if (!clean.startsWith("team_group:")) return null
    val rest = clean.removePrefix("team_group:").trim()
    if (rest.isEmpty()) return null
    val stripped = TRAILING_ROUND_SUFFIX_REGEX.replace(rest, "").trim()
    return stripped.takeIf { it.isNotEmpty() }
}

fun extractCommandDelegatedGroupId(payload: CommandResponsePayload): String? {
    if (payload.diagnostic) return null
    val opId = payload.operationId?.trim().orEmpty()
    val cmd = payload.command.trim().lowercase()
    if (opId != "staff.delegate" && cmd != "staff delegate") return null
    return TurnEventExtractor.extractGroupIdFromJson(payload.data)
}

fun isStaffCommandPayload(payload: CommandResponsePayload): Boolean {
    val opId = payload.operationId?.trim().orEmpty()
    val cmd = payload.command.trim().lowercase()
    return opId.startsWith("staff.") || cmd == "staff" || cmd.startsWith("staff ")
}

fun parseTeamGroupDeepLink(refId: String): Pair<String, Int?>? {
    val clean = refId.trim()
    if (clean.isEmpty()) return null
    if (clean.startsWith("team_group:")) {
        val groupId = extractTeamGroupIdFromRef(clean)
        return if (groupId != null) groupId to null else null
    }
    val slashIdx = clean.indexOf('/')
    if (slashIdx > 0 && slashIdx < clean.lastIndex) {
        val gid = clean.substring(0, slashIdx).trim()
        val pos = clean.substring(slashIdx + 1).trim().toIntOrNull()
        if (gid.isNotEmpty()) return gid to pos
    }
    return clean to null
}

@Immutable
data class TeamScreenPartition(
    val activeGroups: List<TeamGroup>,
    val needsYouGroups: List<TeamGroup>,
    val workingGroups: List<TeamGroup>,
    val finishedTodayGroups: List<TeamGroup>,
    val visibleFinishedGroups: List<TeamGroup>,
    val hasMoreFinished: Boolean,
    val isFinishedCountCapped: Boolean,
    val finishedToggleLabel: String?,
    val visibleGroupCount: Int,
)

fun partitionTeamGroups(
    groups: List<TeamGroup>,
    ownerTimezone: String?,
    nowMs: Long = currentEpochMillis(),
    showAllFinished: Boolean = false,
    recentCapped: Boolean = false,
    sessionFilterId: String? = null,
    tzOffsetProvider: ((Long) -> Long)? = null,
): TeamScreenPartition {
    val scopedGroups = if (!sessionFilterId.isNullOrBlank()) {
        groups.filter { it.sessionId == sessionFilterId }
    } else {
        groups
    }
    val activeGroups = scopedGroups.filter { isActiveTeamGroup(it) }
    val needsYouGroups = scopedGroups.filter { it.needsYou }
    val workingGroups = scopedGroups.filter { isActiveTeamGroup(it) && !it.needsYou }
    val finishedTodayGroups = sortFinishedTeamGroups(
        scopedGroups.filter {
            isSettledTeamGroup(it) &&
                !it.needsYou &&
                isTeamGroupFinishedToday(it, ownerTimezone, nowMs, tzOffsetProvider)
        },
    )
    val hasMoreFinished = finishedTodayGroups.size > TEAM_FINISHED_COLLAPSED_LIMIT
    val visibleFinishedGroups = if (showAllFinished) {
        finishedTodayGroups
    } else {
        finishedTodayGroups.take(TEAM_FINISHED_COLLAPSED_LIMIT)
    }
    val isFinishedCountCapped = (sessionFilterId.isNullOrBlank() && recentCapped) ||
        finishedTodayGroups.size >= TEAM_RECENT_SERVER_LIMIT
    val finishedToggleLabel = if (!hasMoreFinished) {
        null
    } else if (showAllFinished) {
        "Show fewer"
    } else if (isFinishedCountCapped) {
        "Show all"
    } else {
        "Show all ${finishedTodayGroups.size}"
    }
    val visibleGroupCount = needsYouGroups.size + workingGroups.size + finishedTodayGroups.size
    return TeamScreenPartition(
        activeGroups = activeGroups,
        needsYouGroups = needsYouGroups,
        workingGroups = workingGroups,
        finishedTodayGroups = finishedTodayGroups,
        visibleFinishedGroups = visibleFinishedGroups,
        hasMoreFinished = hasMoreFinished,
        isFinishedCountCapped = isFinishedCountCapped,
        finishedToggleLabel = finishedToggleLabel,
        visibleGroupCount = visibleGroupCount,
    )
}

@Immutable
data class TeamSelectedTask(
    val groupId: String,
    val position: Int,
)

@Immutable
data class TeamInlinePrivateOutput(
    val groupId: String,
    val title: String,
    val output: String,
)

@Immutable
data class TeamDiffSheetState(
    val childId: String,
    val title: String,
    val loading: Boolean = false,
    val diff: ChildDiffOutput? = null,
    val error: String? = null,
)

@Immutable
data class TeamUiState(
    val groups: List<TeamGroup> = emptyList(),
    val loading: Boolean = false,
    val loadError: String? = null,
    val showingCachedOffline: Boolean = false,
    val lastUpdatedAt: String? = null,
    val recentCapped: Boolean = false,
    val ownerTimezone: String? = null,
    val ownerTimezoneLoaded: Boolean = false,
    val selectedTask: TeamSelectedTask? = null,
    val detailLoading: Boolean = false,
    val detailResponse: TeamTaskDetailResponse? = null,
    val detailLoadError: FormattedTeamActionError? = null,
    val detailError: FormattedTeamActionError? = null,
    val detailActionNotice: String? = null,
    val detailActionError: FormattedTeamActionError? = null,
    val busyActionKey: String? = null,
    val stoppingAll: Boolean = false,
    val stopAllError: FormattedTeamActionError? = null,
    val deepLinkError: String? = null,
    val actionErrorsByGroup: Map<String, FormattedTeamActionError> = emptyMap(),
    val inlinePrivateOutputs: Map<String, TeamInlinePrivateOutput> = emptyMap(),
    val questionAnswerSeqByToken: Map<String, Int> = emptyMap(),
    val followUpSentSeqByChild: Map<String, Int> = emptyMap(),
    val highlightedGroupId: String? = null,
    val diffSheet: TeamDiffSheetState? = null,
    val showAllFinished: Boolean = false,
    val foregroundTick: Long = 0L,
) {
    val activeCount: Int
        get() = groups.count { isActiveTeamGroup(it) }

    val needsYouCount: Int
        get() = groups.count { it.needsYou }

    val badgeCount: Int
        get() = if (needsYouCount > 0) needsYouCount else activeCount

    val drawerStatusLabel: String?
        get() = when {
            needsYouCount > 0 -> "$needsYouCount need you"
            activeCount > 0 -> "$activeCount working"
            else -> null
        }
}
