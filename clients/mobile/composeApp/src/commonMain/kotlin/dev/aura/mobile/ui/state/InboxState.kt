package dev.aura.mobile.ui.state

import androidx.compose.runtime.Immutable
import dev.aura.mobile.protocol.InboxDoneSummary
import dev.aura.mobile.protocol.InboxItem
import dev.aura.mobile.protocol.InboxReviewerDecisionItem
import dev.aura.mobile.protocol.InboxStandingRule
import dev.aura.mobile.protocol.OperationChallengeView
import dev.aura.mobile.protocol.SendMessageAboutPayload
import dev.aura.mobile.protocol.sanitizeUntrustedDisplay

object InboxCopy {
    const val EMPTY_NEEDS_TITLE = "Nothing needs you"
    const val EMPTY_NEEDS_BODY = "Aura will ask here when it needs a yes, a no, or an answer. You also get a notification on your phone."
    const val EMPTY_UPDATES_TITLE = "Nothing new"
    const val EMPTY_UPDATES_BODY = "Finished work, briefs, and notices will show up here."
    const val EMPTY_DONE_TITLE = "No decisions in the last 30 days"
    const val EMPTY_DONE_BODY = "Decisions you make, answers you send, and checks you mark appear here for 30 days."

    const val COULD_NOT_LOAD = "Couldn't load your Inbox. Nothing is lost."
    const val PARTIAL_SOURCE_MISSING = "Some things couldn't be loaded"
    const val OFFLINE_TITLE = "Can't reach Aura"
    const val CONFIRMATION_CANCELLED = "Nothing was decided"
    const val DECISION_FAILED = "That didn't work. Aura is still waiting."
    const val TOO_LATE_TITLE = "Nobody answered in time"
    const val TOO_LATE_BODY = "Aura went on without it. You can ask for it again in the chat."
    const val REWIND_CONFLICT = "Work is running in this folder right now. Try again when it finishes."
    const val REWIND_STALE = "Files changed since you checked. Review the updated list first."
    const val OUTSIDE_TEXT_WARNING = "This includes text from outside. Read it carefully."
    const val DECIDE_ON_COMPUTER = "Decide this on your computer"
    const val ALREADY_DECIDED_NOTICE = "This was already decided"
    const val ITEM_NOT_FOUND = "This request is no longer in your Inbox."
    const val TELL_AURA_INSTEAD_LABEL = "Tell Aura what to do instead"
    const val TECHNICAL_DETAILS = "Technical details"
    const val SHOW_EVERYTHING = "Show everything"
    const val OPEN_THE_CHAT = "Open the chat"
    const val ASK_ABOUT_IT = "Ask about it"
    const val STOP_ALLOWING = "Stop allowing"
    const val GO_BACK_TO_BEFORE_THIS = "Go back to before this"
    const val MARK_ALL_READ = "Mark all read"
    const val SHOW_THOSE = "Show those"
    const val TRY_AGAIN = "Try again"
    const val REFRESH_PREVIEW = "Refresh preview"
    const val UNDO = "Undo"

    fun offlineDetail(timeLabel: String): String =
        if (timeLabel.isNotBlank()) {
            "This is how it looked at $timeLabel. You can read everything, but answer only when you are connected again."
        } else {
            "You can read everything, but answer only when you are connected again."
        }

    fun decidedElsewhere(deviceLabel: String?): String {
        val clean = deviceLabel?.trim()?.takeIf { it.isNotEmpty() }
        return if (clean != null) "Already allowed on $clean" else "Already allowed on another device"
    }

    fun rewindWholeFolderWarning(timeLabel: String): String =
        if (timeLabel.isNotBlank()) {
            "This brings the whole folder back to $timeLabel"
        } else {
            "This brings the whole folder back to how it looked before this step"
        }

    fun counterAnnouncement(needsCount: Int): String = when {
        needsCount <= 0 -> EMPTY_NEEDS_TITLE
        needsCount == 1 -> "1 item needs you"
        else -> "$needsCount items need you"
    }

    fun reviewerDecisionsSummary(count: Int): String =
        "Allowed by the reviewer: $count routine ${if (count == 1) "thing" else "things"} in the last 30 days."
}

@Immutable
data class InboxAskAboutDraft(
    val about: SendMessageAboutPayload,
    val title: String,
    val preview: String,
    val outside: Boolean = false,
)

@Immutable
data class InboxCardFeedbackState(
    val busy: Boolean = false,
    val busyAction: String? = null,
    val cancelledNotice: Boolean = false,
    val failedMessage: String? = null,
    val decidedElsewhereText: String? = null,
    val timedOut: Boolean = false,
    val unsureMarkedNotSent: Boolean = false,
)

@Immutable
data class InboxInsteadFollowUpState(
    val sessionId: String,
    val itemTitle: String,
    val draft: String = "",
    val sending: Boolean = false,
    val error: String? = null,
)

@Immutable
data class InboxSingleItemState(
    val kind: String,
    val id: String,
    val loading: Boolean = false,
    val item: InboxItem? = null,
    val settled: Boolean = false,
    val notFound: Boolean = false,
    val error: String? = null,
)

@Immutable
data class InboxRewindPreviewState(
    val item: InboxItem,
    val sessionId: String,
    val checkpointId: String,
    val capturedAt: String,
    val previewDigest: String = "",
    val requestDigest: String = "",
    val unlockChallenge: OperationChallengeView? = null,
    val unlockRequired: Boolean = true,
    val added: List<String> = emptyList(),
    val modified: List<String> = emptyList(),
    val deleted: List<String> = emptyList(),
    val diffStat: String = "",
    val loading: Boolean = false,
    val confirming: Boolean = false,
    val blockedConflictMessage: String? = null,
    val staleMessage: String? = null,
    val error: String? = null,
)

@Immutable
data class InboxRewindUndoState(
    val sessionId: String,
    val safetyCheckpointId: String,
    val restoredCount: Int = 0,
    val deletedCount: Int = 0,
    val busy: Boolean = false,
    val error: String? = null,
)

@Immutable
data class InboxUiState(
    val needsItems: List<InboxItem> = emptyList(),
    val needsCursor: String? = null,
    val needsLoading: Boolean = false,
    val needsLoadedOnce: Boolean = false,
    val needsError: String? = null,
    val needsTotal: Int = 0,
    val updatesItems: List<InboxItem> = emptyList(),
    val updatesCursor: String? = null,
    val updatesLoading: Boolean = false,
    val updatesLoadedOnce: Boolean = false,
    val updatesError: String? = null,
    val updatesActionError: String? = null,
    val updatesUnseen: Int = 0,
    val markingAllRead: Boolean = false,
    val doneItems: List<InboxItem> = emptyList(),
    val doneCursor: String? = null,
    val doneLoading: Boolean = false,
    val doneLoadedOnce: Boolean = false,
    val doneError: String? = null,
    val doneSummary: InboxDoneSummary? = null,
    val revokingRuleId: String? = null,
    val reviewerDecisions: List<InboxReviewerDecisionItem>? = null,
    val reviewerLoading: Boolean = false,
    val unavailableSources: List<String> = emptyList(),
    val noApprovalsPermission: Boolean = false,
    val hasServerCounts: Boolean = false,
    val lastSyncedAtMs: Long = 0L,
    val expandedItemKeys: Set<String> = emptySet(),
    val expandedUpdateIds: Set<String> = emptySet(),
    val fullArgumentsByTokenId: Map<String, String> = emptyMap(),
    val fullArgumentsLoadingTokenIds: Set<String> = emptySet(),
    val fullArgumentsViewedTokenIds: Set<String> = emptySet(),
    val fullArgumentsErrorByTokenId: Map<String, String> = emptyMap(),
    val cardFeedback: Map<String, InboxCardFeedbackState> = emptyMap(),
    val insteadFollowUp: InboxInsteadFollowUpState? = null,
    val settledDeepLinkNotice: String? = null,
    val singleItem: InboxSingleItemState? = null,
    val sessionInboxItems: Map<String, List<InboxItem>> = emptyMap(),
    val rewindPreview: InboxRewindPreviewState? = null,
    val rewindUndo: InboxRewindUndoState? = null,
    val askAboutDraftBySession: Map<String, InboxAskAboutDraft> = emptyMap(),
    val liveAnnouncement: String = "",
)

@Immutable
data class InboxVisibleCopy(
    val title: String,
    val provenanceLine: String,
    val detail: String,
    val moreLines: List<String>,
    val saysLine: String?,
    val outsideWarning: String?,
    val reviewerLine: String?,
    val standingGrantLabel: String?,
    val showOpenChat: Boolean,
    val isCodeLikeDetail: Boolean,
)

val KNOWN_INBOX_KINDS: Set<String> = setOf(
    "permission",
    "device",
    "guest_pairing",
    "purchase",
    "question",
    "visitor",
    "team_limit",
    "workflow",
    "goal",
    "improvement",
    "unsure",
    "automation",
    "meeting_expiring",
    "update",
)

fun resolveInboxDeepLinkTargets(eventType: String, refId: String): List<Pair<String, String>> {
    val cleanEvent = eventType.trim().lowercase()
    val cleanRef = refId.trim()
    if (cleanRef.isEmpty()) return emptyList()

    if (cleanEvent == "inbox") {
        val slashIdx = cleanRef.indexOf('/')
        if (slashIdx > 0 && slashIdx < cleanRef.lastIndex) {
            val k = cleanRef.substring(0, slashIdx).lowercase()
            val id = cleanRef.substring(slashIdx + 1)
            if (k in KNOWN_INBOX_KINDS && id.isNotBlank()) return listOf(k to id)
        }
        val colonIdx = cleanRef.indexOf(':')
        if (colonIdx > 0 && colonIdx < cleanRef.lastIndex) {
            val k = cleanRef.substring(0, colonIdx).lowercase()
            val id = cleanRef.substring(colonIdx + 1)
            if (k in KNOWN_INBOX_KINDS && id.isNotBlank()) return listOf(k to id)
        }
        return listOf("permission" to cleanRef)
    }

    if (cleanEvent in KNOWN_INBOX_KINDS) {
        return listOf(cleanEvent to cleanRef)
    }

    return when (cleanEvent) {
        "approval" -> {
            val prefix = cleanRef.substringBefore(':', "")
            val suffix = cleanRef.substringAfter(':', "")
            if (prefix in setOf("permission", "device", "purchase", "improvement") && suffix.isNotBlank()) {
                listOf(prefix to suffix)
            } else {
                listOf(
                    "permission" to cleanRef,
                    "device" to cleanRef,
                    "purchase" to cleanRef,
                    "improvement" to cleanRef,
                )
            }
        }
        "clarification" -> listOf("question" to cleanRef)
        "proactive_alert", "reminder", "update_failed", "job_failed", "turn_completed" -> {
            if (cleanRef.startsWith("live_agents:") || cleanRef.startsWith("team_group:")) {
                emptyList()
            } else {
                listOf("update" to cleanRef)
            }
        }
        else -> emptyList()
    }
}

private val BANNED_INLINE_JSON_REGEX = Regex("""^\s*[\{\[].*[\}\]]\s*$""", RegexOption.DOT_MATCHES_ALL)
private val RAW_TOKEN_OR_HASH_REGEX = Regex("""\b(?:sha256:[a-fA-F0-9]{12,}|[a-fA-F0-9]{40,}|tok_[A-Za-z0-9_-]{4,})\b""")
private val RAW_INTERNAL_WORD_REGEX = Regex("""\b(?:clarification|handoff|effect_intent|durable_approval_card)\b""", RegexOption.IGNORE_CASE)

fun sanitizePlainInboxText(raw: String, maxChars: Int = 4000): String {
    val clean = sanitizeUntrustedDisplay(raw, maxChars).trim()
    if (clean.isEmpty()) return ""
    if (BANNED_INLINE_JSON_REGEX.matches(clean)) return ""
    return clean
        .replace(RAW_TOKEN_OR_HASH_REGEX, "")
        .replace(RAW_INTERNAL_WORD_REGEX) { match ->
            when (match.value.lowercase()) {
                "clarification" -> "question"
                "handoff" -> "visitor request"
                else -> "request"
            }
        }
        .replace(Regex("""\s{2,}"""), " ")
        .trim()
}

fun buildInboxVisibleCopy(
    item: InboxItem,
    nowEpochMs: Long = 0L,
): InboxVisibleCopy {
    val rawTitle = sanitizePlainInboxText(item.title, 280)
    val title = rawTitle.ifBlank { fallbackTitleForInboxKind(item.kind) }

    val relativeAge = formatInboxRelativeTime(item.createdAt, nowEpochMs)
    val provenanceParts = buildList {
        val subtitle = sanitizePlainInboxText(item.subtitle, 160)
        val sessionTitle = if (!item.sessionMissing) sanitizePlainInboxText(item.sessionTitle, 120) else ""
        val projectName = sanitizePlainInboxText(item.projectName, 80)
        val actor = sanitizePlainInboxText(item.actorName, 80)
        if (subtitle.isNotBlank()) {
            add(subtitle)
        } else {
            val who = actor.takeIf { it.isNotBlank() && !it.equals("main", ignoreCase = true) && !it.equals("aura", ignoreCase = true) }
            when {
                who != null && sessionTitle.isNotBlank() -> add("$who, in $sessionTitle")
                sessionTitle.isNotBlank() -> add("From $sessionTitle")
                who != null -> add(who)
                projectName.isNotBlank() -> add(projectName)
            }
        }
        if (relativeAge.isNotBlank()) {
            add(relativeAge)
        }
    }

    val rawDetail = when {
        item.kind == "update" && !item.update?.text.isNullOrBlank() -> item.update?.text.orEmpty()
        item.kind == "purchase" && !item.purchase?.summary.isNullOrBlank() -> item.purchase?.summary.orEmpty()
        item.kind == "improvement" && item.summary.isBlank() && !item.improvement?.rationale.isNullOrBlank() ->
            item.improvement?.rationale.orEmpty()
        else -> item.summary
    }
    val cleanedDetail = sanitizePlainInboxText(rawDetail, 4000)
    val detail = if (cleanedDetail.equals(title, ignoreCase = true)) "" else cleanedDetail

    val moreLines = item.previewLines
        .map { sanitizePlainInboxText(it, 500) }
        .filter { it.isNotBlank() }

    val saysClean = if (!item.outsideContent) sanitizePlainInboxText(item.why, 240) else ""
    val saysLine = saysClean.takeIf { it.isNotBlank() }?.let { "Aura says: '$it'" }

    val outsideWarning = if (item.outsideContent) InboxCopy.OUTSIDE_TEXT_WARNING else null

    val reviewerLine = item.reviewer?.let { formatReviewerAdvisoryLine(it.signal, it.summary, it.flagged) }

    val standingGrantLabel = if (item.kind == "permission" && item.canAllowStanding) {
        val ruleLabel = sanitizePlainInboxText(item.ruleLabel, 240)
        when {
            item.standingRuleKind == "exec_allow_rule" ->
                ruleLabel.ifBlank { "Always allow this exact command" }
            ruleLabel.isNotBlank() -> ruleLabel
            else -> null
        }
    } else {
        null
    }

    val showOpenChat = item.sessionId.isNotBlank() &&
        !item.sessionMissing &&
        item.kind != "update"

    val isCodeLike = item.kind == "permission" && detail.isNotBlank() && (
        detail.contains("--") || detail.contains("/") || detail.contains("\n") || detail.startsWith("$")
    )

    return InboxVisibleCopy(
        title = title,
        provenanceLine = provenanceParts.joinToString(", "),
        detail = detail,
        moreLines = moreLines,
        saysLine = saysLine,
        outsideWarning = outsideWarning,
        reviewerLine = reviewerLine,
        standingGrantLabel = standingGrantLabel,
        showOpenChat = showOpenChat,
        isCodeLikeDetail = isCodeLike,
    )
}

fun fallbackTitleForInboxKind(kind: String): String = when (kind.lowercase()) {
    "permission" -> "Allow this action?"
    "device" -> "Allow this device?"
    "guest_pairing" -> "Allow this person?"
    "purchase" -> "Approve this purchase?"
    "question" -> "Aura has a question"
    "visitor" -> "Someone wants to talk to you"
    "team_limit" -> "Work paused at the spending limit"
    "workflow" -> "Review this routine"
    "goal" -> "Review this goal"
    "improvement" -> "Use this improvement?"
    "unsure" -> "Did this go out?"
    "automation" -> "An automation stopped working"
    "update" -> "Update from Aura"
    else -> "Review this request"
}

fun formatReviewerAdvisoryLine(signal: String, summary: String, flagged: Boolean): String {
    val cleanSummary = sanitizePlainInboxText(summary, 240)
    val sig = signal.trim().lowercase()
    val caution = flagged || sig == "caution" || sig == "high_risk" || sig == "deny" || sig == "advisory"
    return when {
        caution && cleanSummary.isNotBlank() -> "The reviewer suggests: be careful, $cleanSummary"
        caution -> "The reviewer suggests: be careful."
        cleanSummary.isNotBlank() -> "The reviewer suggests: looks routine, $cleanSummary"
        else -> "The reviewer suggests: looks routine."
    }
}

fun formatDoneHeadline(item: InboxItem): String {
    val cleanTitle = sanitizePlainInboxText(item.title, 200)
        .removeSuffix("?")
        .trim()
        .ifBlank { fallbackTitleForInboxKind(item.kind).removeSuffix("?") }
    val lowerStart = cleanTitle.replaceFirstChar { it.lowercase() }
    return when (item.status.trim().lowercase()) {
        "approved" -> "You allowed: $lowerStart"
        "denied" -> "You said no: $lowerStart"
        "expired" -> "Nobody answered: $lowerStart"
        "answered" -> {
            val answer = sanitizePlainInboxText(item.question?.answer.orEmpty(), 120)
            if (answer.isNotBlank()) "You answered: $answer" else "You answered: $lowerStart"
        }
        "returned" -> "Returned to the bot: $lowerStart"
        "resolved" -> "You confirmed: $lowerStart"
        "failed" -> "You marked not sent: $lowerStart"
        "seen" -> cleanTitle
        else -> cleanTitle
    }
}

fun formatDoneMetaLine(item: InboxItem, nowEpochMs: Long = 0L): String {
    val whenIso = item.decidedAt?.takeIf { it.isNotBlank() } ?: item.createdAt
    val timeText = formatInboxClockOrDate(whenIso, nowEpochMs)
    val place = sanitizePlainInboxText(item.decidedByDevice, 80)
    val parts = buildList {
        if (timeText.isNotBlank()) add(timeText)
        when {
            place.isNotBlank() -> add("on $place")
            item.status.equals("expired", ignoreCase = true) -> add("Aura went on without it")
            item.actorName.isNotBlank() && !item.actorName.equals("main", ignoreCase = true) ->
                add("for ${sanitizePlainInboxText(item.actorName, 60)}")
        }
    }
    return parts.joinToString(", ")
}

fun formatStandingRuleSubtitle(rule: InboxStandingRule, nowEpochMs: Long = 0L): String {
    val expires = rule.expiresAt?.takeIf { it.isNotBlank() }
    if (expires != null) {
        val dateText = formatInboxShortDate(expires)
        if (dateText.isNotBlank()) return "Ends $dateText"
    }
    val created = formatInboxShortDate(rule.createdAt)
    return if (created.isNotBlank()) "Since $created" else "Active"
}

fun humanizeReviewerToolName(rawName: String): String {
    val cleaned = rawName.trim()
    if (cleaned.isEmpty()) return "Routine check"
    val known = mapOf(
        "files.read" to "Read file",
        "files.write" to "Write file",
        "files.edit" to "Edit file",
        "read_file" to "Read file",
        "write_file" to "Write file",
        "edit_file" to "Edit file",
        "multi_edit" to "Edit files",
        "exec" to "Run command",
        "shell_exec" to "Run command",
        "code_execute" to "Run code",
        "browser_navigate" to "Open webpage",
        "web_fetch" to "Read webpage",
        "email.send" to "Send email",
        "send_email" to "Send email",
    )
    known[cleaned.lowercase()]?.let { return it }
    val stripped = cleaned.replace(Regex("""^(?:mcp|plugin)_[a-z0-9]+_""", RegexOption.IGNORE_CASE), "")
    val words = stripped.split(Regex("""[_\-./]+""")).filter { it.isNotBlank() }
    if (words.isEmpty()) return "Routine check"
    return words.mapIndexed { idx, w ->
        if (idx == 0) w.replaceFirstChar { it.uppercase() } else w.lowercase()
    }.joinToString(" ")
}

fun formatReviewerVerdictPlain(verdict: String): String = when (verdict.trim().lowercase()) {
    "approve" -> "Allowed"
    "escalate" -> "Asked you"
    "deny" -> "Blocked"
    "advisory" -> "Flagged"
    "error_fallback" -> "Checked manually"
    else -> "Checked"
}

fun formatUpdateFirstLine(raw: String): String {
    val clean = sanitizePlainInboxText(raw, 400)
    if (clean.isBlank()) return ""
    return clean.lineSequence()
        .map { it.trim() }
        .firstOrNull { it.isNotEmpty() }
        .orEmpty()
}

fun formatInboxRelativeTime(iso: String?, nowEpochMs: Long): String {
    val raw = iso?.trim().orEmpty()
    if (raw.isEmpty()) return ""
    val ts = parseRfc3339EpochMs(raw) ?: return ""
    if (nowEpochMs <= 0L) return extractClockHhMm(raw)
    val diffSec = ((nowEpochMs - ts) / 1_000L).coerceAtLeast(0L)
    return when {
        diffSec < 60L -> "Just now"
        diffSec < 3_600L -> "${diffSec / 60L} min ago"
        diffSec < 86_400L -> "${diffSec / 3_600L} h ago"
        else -> "${diffSec / 86_400L} d ago"
    }
}

fun formatInboxClockOrDate(iso: String?, nowEpochMs: Long): String {
    val raw = iso?.trim().orEmpty()
    if (raw.isEmpty()) return ""
    val hhmm = extractClockHhMm(raw)
    val ts = parseRfc3339EpochMs(raw)
    if (ts != null && nowEpochMs > 0L) {
        val todayDay = nowEpochMs / 86_400_000L
        val itemDay = ts / 86_400_000L
        if (itemDay == todayDay && hhmm.isNotBlank()) return "Today $hhmm"
        if (itemDay == todayDay - 1L && hhmm.isNotBlank()) return "Yesterday $hhmm"
    }
    val date = formatInboxShortDate(raw)
    return when {
        date.isNotBlank() && hhmm.isNotBlank() -> "$date $hhmm"
        date.isNotBlank() -> date
        else -> hhmm
    }
}

fun formatInboxEpochClock(epochMs: Long): String {
    if (epochMs <= 0L) return ""
    val totalMinutes = (epochMs / 60_000L) % (24L * 60L)
    val h = (totalMinutes / 60L).toInt().coerceIn(0, 23)
    val m = (totalMinutes % 60L).toInt().coerceIn(0, 59)
    return "${h.toString().padStart(2, '0')}:${m.toString().padStart(2, '0')}"
}

fun formatInboxShortDate(iso: String?): String {
    val raw = iso?.trim().orEmpty()
    if (raw.length < 10) return ""
    val monthNum = raw.substring(5, 7).toIntOrNull() ?: return ""
    val dayNum = raw.substring(8, 10).toIntOrNull() ?: return ""
    val months = listOf(
        "Jan", "Feb", "Mar", "Apr", "May", "Jun",
        "Jul", "Aug", "Sep", "Oct", "Nov", "Dec",
    )
    val month = months.getOrNull(monthNum - 1) ?: return ""
    return "$dayNum $month"
}

private fun extractClockHhMm(iso: String): String {
    val tIdx = iso.indexOf('T')
    if (tIdx < 0 || iso.length < tIdx + 6) return ""
    return iso.substring(tIdx + 1, tIdx + 6)
}

fun formatPurchaseButtonLabel(item: InboxItem): String {
    val amount = sanitizePlainInboxText(item.purchase?.amount.orEmpty(), 40)
    val currency = sanitizePlainInboxText(item.purchase?.currency.orEmpty(), 12)
    return when {
        amount.isNotBlank() && (amount.startsWith("$") || amount.startsWith("€") || amount.startsWith("£")) ->
            "Pay $amount"
        amount.isNotBlank() && currency.isNotBlank() -> "Pay $currency $amount"
        amount.isNotBlank() -> "Pay $amount"
        else -> "Pay"
    }
}
