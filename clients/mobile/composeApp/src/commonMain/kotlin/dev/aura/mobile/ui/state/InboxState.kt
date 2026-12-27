package dev.aura.mobile.ui.state

import androidx.compose.runtime.Immutable
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.InboxDoneSummary
import dev.aura.mobile.protocol.InboxItem
import dev.aura.mobile.protocol.InboxReviewerDecisionItem
import dev.aura.mobile.protocol.InboxStandingRule
import dev.aura.mobile.protocol.OperationChallengeView
import dev.aura.mobile.protocol.SendMessageAboutPayload
import dev.aura.mobile.ui.components.localTimezoneOffsetMillis
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

object InboxCopy {
    const val EMPTY_FOCUS_TARGET_KEY = "__empty__"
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
    const val UNSURE_MARKED_NOT_SENT = "Marked as not sent. Aura will not send it again by itself."
    const val OPEN_SHOW_EVERYTHING_FIRST = "Open Show everything first"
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

    fun decidedElsewhere(deviceLabel: String?, isQuestion: Boolean = false): String {
        val clean = deviceLabel?.trim()?.takeIf { it.isNotEmpty() }
        val verb = if (isQuestion) "answered" else "allowed"
        return if (clean != null) "Already $verb on $clean" else "Already $verb on another device"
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
data class InboxUnsureFollowUpState(
    val sessionId: String,
    val itemTitle: String,
    val showOpenChat: Boolean,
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
    val unsureFollowUp: InboxUnsureFollowUpState? = null,
    val settledDeepLinkNotice: String? = null,
    val singleItem: InboxSingleItemState? = null,
    val sessionInboxItems: Map<String, List<InboxItem>> = emptyMap(),
    val rewindPreview: InboxRewindPreviewState? = null,
    val rewindUndo: InboxRewindUndoState? = null,
    val askAboutDraftBySession: Map<String, InboxAskAboutDraft> = emptyMap(),
    val pendingFocusTargetKey: String? = null,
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
        "proactive_alert" -> when {
            cleanRef.startsWith("live_agents:") -> emptyList()
            cleanRef.startsWith("team_group:") -> {
                val groupId = cleanRef.removePrefix("team_group:").substringBefore(':').trim()
                if (groupId.isNotEmpty()) listOf("team_limit" to groupId) else emptyList()
            }
            else -> listOf("update" to cleanRef)
        }
        "reminder", "update_failed", "job_failed", "turn_completed" -> {
            if (cleanRef.startsWith("live_agents:") || cleanRef.startsWith("team_group:")) {
                emptyList()
            } else {
                listOf("update" to cleanRef)
            }
        }
        else -> emptyList()
    }
}

private val RAW_INTERNAL_TOKEN_REGEX = Regex("""\btok_[A-Za-z0-9_-]{4,}\b""")
private val RAW_INTERNAL_WORD_REGEX = Regex("""\b(?:clarification|handoff|effect_intent|durable_approval_card)\b""", RegexOption.IGNORE_CASE)
private const val MAX_COMBINING_MARKS = 2

private fun isDisplayEscapedCodePoint(cp: Int): Boolean {
    if (cp == '\n'.code || cp == '\t'.code) return false
    if (cp in 0x0000..0x001F || cp in 0x007F..0x009F) return true
    if (cp == 0x00AD || cp == 0x061C || cp == 0x200B || cp == 0x200C || cp == 0x200D ||
        cp == 0x200E || cp == 0x200F || cp == 0x2028 || cp == 0x2029 || cp == 0xFEFF
    ) {
        return true
    }
    if (cp in 0x202A..0x202E || cp in 0x2060..0x206F || cp in 0xFE00..0xFE0F || cp in 0xE0100..0xE01EF) {
        return true
    }
    if (cp in 0xD800..0xDFFF) return true
    if (cp in 0xE000..0xF8FF || cp in 0xF0000..0xFFFFD || cp in 0x100000..0x10FFFD) return true
    if (cp <= 0xFFFF) {
        val cat = cp.toChar().category
        if (cat == CharCategory.CONTROL ||
            cat == CharCategory.FORMAT ||
            cat == CharCategory.PRIVATE_USE ||
            cat == CharCategory.SURROGATE ||
            cat == CharCategory.UNASSIGNED
        ) {
            return true
        }
    }
    return false
}

private fun isCombiningMarkCodePoint(cp: Int): Boolean {
    if (cp > 0xFFFF) return false
    val cat = cp.toChar().category
    return cat == CharCategory.NON_SPACING_MARK ||
        cat == CharCategory.COMBINING_SPACING_MARK ||
        cat == CharCategory.ENCLOSING_MARK
}

private fun formatUnicodeEscape(cp: Int): String =
    "\\u{${cp.toString(16).padStart(4, '0')}}"

/**
 * Visibly escapes control characters, ANSI escapes, Unicode bidi overrides/isolates,
 * zero-width format characters, and excessive combining marks (matching Go's
 * tools.EscapeDisplayText) without silently deleting argument content.
 */
fun escapeVisibleInboxDisplayText(raw: String, maxChars: Int = 8000): String {
    if (raw.isEmpty()) return ""
    val normalized = raw.replace("\r\n", "\n")
    val out = StringBuilder(minOf(normalized.length, maxChars))
    var marks = 0
    var i = 0
    while (i < normalized.length && out.length < maxChars) {
        val ch = normalized[i]
        val cp: Int
        val step: Int
        if (ch.isHighSurrogate() && i + 1 < normalized.length && normalized[i + 1].isLowSurrogate()) {
            val high = ch.code
            val low = normalized[i + 1].code
            cp = 0x10000 + ((high - 0xD800) shl 10) + (low - 0xDC00)
            step = 2
        } else {
            cp = ch.code
            step = 1
        }
        val piece = when {
            isCombiningMarkCodePoint(cp) && !isDisplayEscapedCodePoint(cp) -> {
                marks++
                if (marks > MAX_COMBINING_MARKS) formatUnicodeEscape(cp) else ch.toString()
            }
            else -> {
                marks = 0
                when {
                    cp == '\r'.code -> "\\r"
                    isDisplayEscapedCodePoint(cp) -> formatUnicodeEscape(cp)
                    step == 2 -> normalized.substring(i, i + 2)
                    else -> ch.toString()
                }
            }
        }
        if (maxChars - out.length < piece.length) {
            break
        }
        out.append(piece)
        i += step
    }
    return out.toString()
}

/**
 * Escapes full-view approval arguments without truncating payloads up to the
 * server's full-view limit, so approving never unlocks on truncated text.
 */
fun escapeFullViewArgumentsText(raw: String): String =
    escapeVisibleInboxDisplayText(raw, maxChars = Int.MAX_VALUE)

private val LEGACY_JSON_KEY_LABELS: Map<String, String> = mapOf(
    "cmd" to "Command",
    "command" to "Command",
    "argv" to "Command",
    "args" to "Arguments",
    "cwd" to "Folder",
    "dir" to "Folder",
    "path" to "Path",
    "file" to "File",
    "file_path" to "File",
    "url" to "URL",
    "uri" to "URL",
    "to" to "To",
    "recipient" to "To",
    "subject" to "Subject",
    "body" to "Message",
    "text" to "Message",
    "query" to "Query",
    "host" to "Host",
    "target" to "Target",
)

private fun humanizeLegacyJsonKey(rawKey: String): String {
    val clean = rawKey.trim()
    LEGACY_JSON_KEY_LABELS[clean.lowercase()]?.let { return it }
    val words = clean.split(Regex("""[_\-./]+""")).filter { it.isNotBlank() }
    if (words.isEmpty()) return "Value"
    return words.mapIndexed { idx, w ->
        if (idx == 0) w.replaceFirstChar { it.uppercase() } else w.lowercase()
    }.joinToString(" ")
}

private fun formatLegacyJsonValue(el: JsonElement, depth: Int = 0): String = when (el) {
    is JsonNull -> ""
    is JsonPrimitive -> el.contentOrNull.orEmpty()
    is JsonArray -> {
        val parts = el.map { formatLegacyJsonValue(it, depth + 1) }.filter { it.isNotBlank() }
        parts.joinToString(", ")
    }
    is JsonObject -> {
        if (depth >= 2) {
            el.entries.mapNotNull { (k, v) ->
                val text = formatLegacyJsonValue(v, depth + 1)
                if (text.isBlank()) null else "${humanizeLegacyJsonKey(k)}: $text"
            }.joinToString(", ")
        } else {
            el.entries.mapNotNull { (k, v) ->
                val text = formatLegacyJsonValue(v, depth + 1)
                if (text.isBlank()) null else "${humanizeLegacyJsonKey(k)}: $text"
            }.joinToString("; ")
        }
    }
}

/**
 * Formats legacy JSON CardText payloads (from upgraded pre-ask approval cards)
 * into plain readable key-value lines. Returns null if the input is not valid JSON
 * so normal shell commands containing braces or brackets are preserved intact.
 */
fun formatLegacyJsonCardDetail(raw: String): String? {
    val trimmed = raw.trim()
    if (trimmed.length < 2) return null
    val startsLikeObject = trimmed.startsWith('{') && trimmed.endsWith('}')
    val startsLikeArray = trimmed.startsWith('[') && trimmed.endsWith(']')
    if (!startsLikeObject && !startsLikeArray) return null
    val parsed = runCatching { Json.parseToJsonElement(trimmed) }.getOrNull() ?: return null
    return when (parsed) {
        is JsonObject -> {
            if (parsed.isEmpty()) return null
            parsed.entries.mapNotNull { (k, v) ->
                val value = formatLegacyJsonValue(v)
                if (value.isBlank()) null else "${humanizeLegacyJsonKey(k)}: $value"
            }.joinToString("\n").takeIf { it.isNotBlank() }
        }
        is JsonArray -> {
            if (parsed.isEmpty()) return null
            parsed.mapNotNull { el ->
                val value = formatLegacyJsonValue(el)
                if (value.isBlank()) null else "• $value"
            }.joinToString("\n").takeIf { it.isNotBlank() }
        }
        else -> null
    }
}

/**
 * Formats approval details and preview lines without wiping shell arguments,
 * 40-char git SHAs, or image digests, while converting legacy JSON blobs into
 * readable key-value lines and visibly escaping control/bidi characters.
 */
fun formatInboxDetailText(raw: String, maxChars: Int = 4000): String {
    val trimmed = raw.trim()
    if (trimmed.isEmpty()) return ""
    val readable = formatLegacyJsonCardDetail(trimmed) ?: trimmed
    return escapeVisibleInboxDisplayText(readable, maxChars).trim()
}

fun sanitizePlainInboxText(raw: String, maxChars: Int = 4000): String {
    val trimmed = raw.trim()
    if (trimmed.isEmpty()) return ""
    val unjson = formatLegacyJsonCardDetail(trimmed) ?: trimmed
    val escaped = escapeVisibleInboxDisplayText(unjson, maxChars).trim()
    if (escaped.isEmpty()) return ""
    return escaped
        .replace(RAW_INTERNAL_TOKEN_REGEX, "")
        .replace(RAW_INTERNAL_WORD_REGEX) { match ->
            when (match.value.lowercase()) {
                "clarification" -> "question"
                "handoff" -> "visitor request"
                else -> "request"
            }
        }
        .replace(Regex("""[ \t]{2,}"""), " ")
        .trim()
}

fun filterDeduplicatedSessionClarifications(
    clarifications: List<ClarificationView>,
    activeSessionId: String,
    sessionInboxItems: List<InboxItem>,
): List<ClarificationView> {
    val coveredTokenIds = buildSet {
        for (item in sessionInboxItems) {
            if (item.tokenId.isNotBlank()) add(item.tokenId)
            if (item.id.isNotBlank()) add(item.id)
            val qTok = item.question?.tokenId.orEmpty()
            if (qTok.isNotBlank()) add(qTok)
        }
    }
    return clarifications.filter { cl ->
        cl.sessionId == activeSessionId &&
            (cl.state == "opening" || cl.state == "pending") &&
            cl.tokenId !in coveredTokenIds
    }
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
    val cleanedDetail = formatInboxDetailText(rawDetail, 4000)
    val detail = if (cleanedDetail.equals(title, ignoreCase = true)) "" else cleanedDetail

    val moreLines = item.previewLines
        .map { formatInboxDetailText(it, 500) }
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
    val clean = formatInboxDetailText(raw, 400)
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
    if (nowEpochMs <= 0L) return formatInboxEpochClock(ts)
    val diffSec = ((nowEpochMs - ts) / 1_000L).coerceAtLeast(0L)
    return when {
        diffSec < 60L -> "Just now"
        diffSec < 3_600L -> "${diffSec / 60L} min ago"
        diffSec < 86_400L -> "${diffSec / 3_600L} h ago"
        else -> "${diffSec / 86_400L} d ago"
    }
}

private fun floorDivLong(a: Long, b: Long): Long {
    var q = a / b
    if ((a xor b) < 0L && q * b != a) {
        q -= 1L
    }
    return q
}

private fun floorModLong(a: Long, b: Long): Long = a - floorDivLong(a, b) * b

private fun formatLocalDayMonthFromEpochDay(epochDay: Long): String {
    val z = epochDay + 719_468L
    val era = (if (z >= 0L) z else z - 146_096L) / 146_097L
    val doe = z - era * 146_097L
    val yoe = (doe - doe / 1_460L + doe / 36_524L - doe / 146_096L) / 365L
    val doy = doe - (365L * yoe + yoe / 4L - yoe / 100L)
    val mp = (5L * doy + 2L) / 153L
    val day = (doy - (153L * mp + 2L) / 5L + 1L).toInt()
    val monthNum = (mp + (if (mp < 10L) 3L else -9L)).toInt()
    val months = listOf(
        "Jan", "Feb", "Mar", "Apr", "May", "Jun",
        "Jul", "Aug", "Sep", "Oct", "Nov", "Dec",
    )
    val month = months.getOrNull(monthNum - 1) ?: return ""
    return "$day $month"
}

private fun formatClockFromLocalMillis(localMs: Long): String {
    val minuteOfDay = floorModLong(floorDivLong(localMs, 60_000L), 24L * 60L)
    val h = (minuteOfDay / 60L).toInt().coerceIn(0, 23)
    val m = (minuteOfDay % 60L).toInt().coerceIn(0, 59)
    return "${h.toString().padStart(2, '0')}:${m.toString().padStart(2, '0')}"
}

fun formatInboxClockOrDate(
    iso: String?,
    nowEpochMs: Long,
    tzOffsetProvider: (Long) -> Long = ::localTimezoneOffsetMillis,
): String {
    val raw = iso?.trim().orEmpty()
    if (raw.isEmpty()) return ""
    val ts = parseRfc3339EpochMs(raw)
    if (ts != null) {
        val localTs = ts + tzOffsetProvider(ts)
        val hhmm = formatClockFromLocalMillis(localTs)
        val itemDay = floorDivLong(localTs, 86_400_000L)
        if (nowEpochMs > 0L) {
            val localNow = nowEpochMs + tzOffsetProvider(nowEpochMs)
            val todayDay = floorDivLong(localNow, 86_400_000L)
            if (itemDay == todayDay) return "Today $hhmm"
            if (itemDay == todayDay - 1L) return "Yesterday $hhmm"
        }
        val date = formatLocalDayMonthFromEpochDay(itemDay)
        return if (date.isNotBlank()) "$date $hhmm" else hhmm
    }
    val hhmm = extractClockHhMm(raw)
    val date = formatInboxShortDate(raw, tzOffsetProvider)
    return when {
        date.isNotBlank() && hhmm.isNotBlank() -> "$date $hhmm"
        date.isNotBlank() -> date
        else -> hhmm
    }
}

fun formatInboxEpochClock(
    epochMs: Long,
    tzOffsetMs: Long = localTimezoneOffsetMillis(epochMs),
): String {
    if (epochMs <= 0L) return ""
    return formatClockFromLocalMillis(epochMs + tzOffsetMs)
}

fun formatInboxShortDate(
    iso: String?,
    tzOffsetProvider: (Long) -> Long = ::localTimezoneOffsetMillis,
): String {
    val raw = iso?.trim().orEmpty()
    if (raw.length < 10) return ""
    val ts = parseRfc3339EpochMs(raw)
    if (ts != null) {
        val localDay = floorDivLong(ts + tzOffsetProvider(ts), 86_400_000L)
        val formatted = formatLocalDayMonthFromEpochDay(localDay)
        if (formatted.isNotBlank()) return formatted
    }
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
