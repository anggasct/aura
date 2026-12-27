package dev.aura.mobile.ui.state

import dev.aura.mobile.protocol.BudgetLimitFailure
import dev.aura.mobile.protocol.FileAttachmentRef
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.protocol.TurnEventExtractor
import dev.aura.mobile.ui.components.resolveBudgetLimitCardPresentation

data class CompletedToolCall(
    val name: String,
    val count: Int = 1,
)

sealed interface AssistantSegment {
    data class Text(
        val markdown: String,
        val isPrelude: Boolean = false,
    ) : AssistantSegment

    data class Images(
        val artifactIds: List<String>,
    ) : AssistantSegment

    data class Files(
        val files: List<FileAttachmentRef>,
    ) : AssistantSegment

    data class ToolsSummary(
        val tools: List<CompletedToolCall>,
        val totalCalls: Int,
    ) : AssistantSegment
}

sealed interface ChatTimelineItem {
    val key: String

    data class UserMessage(
        override val key: String,
        val text: String,
        val imageArtifactIds: List<String>,
        val fileAttachments: List<FileAttachmentRef> = emptyList(),
    ) : ChatTimelineItem

    data class AssistantTurn(
        override val key: String,
        val turnId: String = "",
        val segments: List<AssistantSegment>,
        val copyableText: String,
        val retryPrompt: String?,
        val isInProgress: Boolean = false,
    ) : ChatTimelineItem

    data class FailureNotice(
        override val key: String,
        val detail: String,
        val retryPrompt: String?,
    ) : ChatTimelineItem

    data class BudgetLimitCard(
        override val key: String,
        val failure: BudgetLimitFailure,
        val keptMessage: String?,
    ) : ChatTimelineItem

    data class CommandResult(
        override val key: String,
        val entry: CommandTimelineEntry,
    ) : ChatTimelineItem

    data class TeamWork(
        override val key: String,
        val groupId: String,
    ) : ChatTimelineItem

    data class SystemNotice(
        override val key: String,
        val text: String,
        val isError: Boolean = false,
    ) : ChatTimelineItem
}

fun buildChatTimeline(
    events: List<TurnEvent>,
    commandEntries: List<CommandTimelineEntry> = emptyList(),
    activeTurnRunning: Boolean = false,
): List<ChatTimelineItem> {
    if (events.isEmpty() && commandEntries.isEmpty()) return emptyList()

    val timeline = mutableListOf<ChatTimelineItem>()
    var lastUserPrompt: String? = null

    val anchoredCommands = commandEntries
        .withIndex()
        .filter { it.value.afterSequence != null }
        .sortedWith(
            compareBy<IndexedValue<CommandTimelineEntry>> { it.value.afterSequence ?: Long.MAX_VALUE }
                .thenBy { it.index },
        )
        .map { it.value }
    val trailingCommands = commandEntries.filter { it.afterSequence == null }
    var nextCommandIdx = 0

    var activeAssistantKey: String? = null
    var activeAssistantTurnId: String = ""
    var activeRetryPrompt: String? = null
    val activeSegments = mutableListOf<AssistantSegment>()
    val pendingToolNames = mutableListOf<String>()
    val unmatchedToolCalls = mutableListOf<String>()
    val seenTeamGroups = LinkedHashSet<String>()

    fun flushToolBatch(excludeUnmatched: Boolean = false) {
        if (pendingToolNames.isEmpty()) return
        val namesToFlush = if (excludeUnmatched && unmatchedToolCalls.isNotEmpty()) {
            val remainingExclusions = unmatchedToolCalls.toMutableList()
            val matched = ArrayList<String>(pendingToolNames.size)
            for (rawName in pendingToolNames) {
                val exclIdx = remainingExclusions.indexOfFirst { it.equals(rawName, ignoreCase = true) }
                if (exclIdx >= 0) {
                    remainingExclusions.removeAt(exclIdx)
                } else {
                    matched.add(rawName)
                }
            }
            matched
        } else {
            pendingToolNames
        }
        val counts = LinkedHashMap<String, Int>()
        for (rawName in namesToFlush) {
            val formatted = formatToolDisplayName(rawName)
            if (formatted.isNotEmpty()) {
                counts[formatted] = (counts[formatted] ?: 0) + 1
            }
        }
        val totalCalls = counts.values.sum()
        if (totalCalls > 0) {
            val summaries = counts.map { (name, count) -> CompletedToolCall(name = name, count = count) }
            activeSegments.add(AssistantSegment.ToolsSummary(tools = summaries, totalCalls = totalCalls))
        }
        pendingToolNames.clear()
    }

    fun flushAssistantTurn(inProgress: Boolean = false) {
        val hasTrailingUnmatchedTools = unmatchedToolCalls.isNotEmpty()
        flushToolBatch(excludeUnmatched = inProgress)
        val key = activeAssistantKey
        if (key != null && activeSegments.isNotEmpty()) {
            val normalized = activeSegments.mapIndexed { idx, segment ->
                if (segment is AssistantSegment.Text) {
                    val hasToolsAfter = activeSegments.subList(idx + 1, activeSegments.size).any {
                        it is AssistantSegment.ToolsSummary
                    }
                    val isPreludeText = hasToolsAfter || (inProgress && hasTrailingUnmatchedTools)
                    if (isPreludeText) segment.copy(isPrelude = true) else segment
                } else {
                    segment
                }
            }
            val primaryTexts = normalized
                .filterIsInstance<AssistantSegment.Text>()
                .filterNot { it.isPrelude }
                .map { it.markdown }
            val allTexts = normalized
                .filterIsInstance<AssistantSegment.Text>()
                .map { it.markdown }
            val copyable = (if (primaryTexts.isNotEmpty()) primaryTexts else allTexts)
                .joinToString("\n\n")
                .trim()

            timeline.add(
                ChatTimelineItem.AssistantTurn(
                    key = key,
                    turnId = activeAssistantTurnId,
                    segments = normalized,
                    copyableText = copyable,
                    retryPrompt = activeRetryPrompt,
                    isInProgress = inProgress,
                ),
            )
        }
        activeAssistantKey = null
        activeAssistantTurnId = ""
        activeRetryPrompt = null
        activeSegments.clear()
        pendingToolNames.clear()
        unmatchedToolCalls.clear()
    }

    fun ensureAssistantTurn(key: String, turnId: String) {
        if (activeAssistantKey == null) {
            activeAssistantKey = key
            activeAssistantTurnId = turnId
            activeRetryPrompt = lastUserPrompt
        } else if (activeAssistantTurnId.isBlank() && turnId.isNotBlank()) {
            activeAssistantTurnId = turnId
        }
    }

    fun emitCommand(cmd: CommandTimelineEntry) {
        flushAssistantTurn()
        val groupId = cmd.teamGroupId?.trim()?.takeIf { !cmd.diagnostic && it.isNotEmpty() }
        if (groupId != null) {
            if (seenTeamGroups.add(groupId)) {
                timeline.add(
                    ChatTimelineItem.TeamWork(
                        key = "team:$groupId",
                        groupId = groupId,
                    ),
                )
            }
            return
        }
        timeline.add(
            ChatTimelineItem.CommandResult(
                key = "cmd:${cmd.commandId}",
                entry = cmd,
            ),
        )
    }

    fun emitCommandsBefore(eventSequence: Long) {
        while (nextCommandIdx < anchoredCommands.size) {
            val cmd = anchoredCommands[nextCommandIdx]
            val anchor = cmd.afterSequence ?: break
            if (anchor >= eventSequence) break
            emitCommand(cmd)
            nextCommandIdx++
        }
    }

    val latestActionableBudgetEventIndex: Int = run {
        var found = -1
        for (i in events.indices.reversed()) {
            val ev = events[i]
            if (TurnEventExtractor.extractBudgetLimitFailure(ev) != null) {
                found = i
                break
            }
            if (ev.kind == "turn.completed" || ev.kind == "turn.failed") {
                break
            }
            val isUser = TurnEventExtractor.isUser(ev)
            val hasText = TurnEventExtractor.extractText(ev).isNotBlank()
            val hasMedia = TurnEventExtractor.extractImageArtifactIds(ev).isNotEmpty() ||
                TurnEventExtractor.extractFileAttachments(ev).isNotEmpty()
            val hasTools = TurnEventExtractor.extractToolCalls(ev).isNotEmpty() ||
                TurnEventExtractor.extractToolResponses(ev).isNotEmpty()
            if ((isUser && (hasText || hasMedia)) || (!isUser && (hasText || hasMedia || hasTools))) {
                break
            }
        }
        found
    }

    events.forEachIndexed { idx, ev ->
        emitCommandsBefore(ev.sequence)
        val evKey = "${ev.sessionId}:${ev.sequence}:${ev.id}:$idx"

        if (TurnEventExtractor.isTurnFailed(ev)) {
            flushAssistantTurn(inProgress = false)
            val budgetFailure = TurnEventExtractor.extractBudgetLimitFailure(ev)
            if (budgetFailure != null) {
                if (idx == latestActionableBudgetEventIndex) {
                    timeline.add(
                        ChatTimelineItem.BudgetLimitCard(
                            key = "budget:$evKey",
                            failure = budgetFailure,
                            keptMessage = lastUserPrompt,
                        ),
                    )
                } else {
                    val summary = resolveBudgetLimitCardPresentation(budgetFailure).title
                    timeline.add(
                        ChatTimelineItem.SystemNotice(
                            key = "sys-budget:$evKey",
                            text = summary,
                            isError = true,
                        ),
                    )
                }
            } else {
                timeline.add(
                    ChatTimelineItem.FailureNotice(
                        key = "fail:$evKey",
                        detail = TurnEventExtractor.extractFailureDetail(ev),
                        retryPrompt = lastUserPrompt,
                    ),
                )
            }
            return@forEachIndexed
        }

        if (ev.kind == "turn.completed" || ev.kind == "turn.cancelled") {
            flushAssistantTurn(inProgress = false)
            return@forEachIndexed
        }

        val wakeup = TurnEventExtractor.extractWakeup(ev)
        if (wakeup != null) {
            flushAssistantTurn()
            timeline.add(
                ChatTimelineItem.SystemNotice(
                    key = "sys:$evKey",
                    text = TurnEventExtractor.formatWakeupSummary(wakeup),
                    isError = wakeup.isError,
                ),
            )
            return@forEachIndexed
        }

        val text = TurnEventExtractor.extractText(ev).trim()
        val images = TurnEventExtractor.extractImageArtifactIds(ev)
        val files = TurnEventExtractor.extractFileAttachments(ev)
        val isUser = TurnEventExtractor.isUser(ev)

        if (isUser && (text.isNotBlank() || images.isNotEmpty() || files.isNotEmpty())) {
            flushAssistantTurn()
            timeline.add(
                ChatTimelineItem.UserMessage(
                    key = "usr:$evKey",
                    text = text,
                    imageArtifactIds = images,
                    fileAttachments = files,
                ),
            )
            if (text.isNotBlank()) {
                lastUserPrompt = text
            }
            return@forEachIndexed
        }

        val toolCalls = TurnEventExtractor.extractToolCalls(ev)
        val toolResponses = TurnEventExtractor.extractToolResponses(ev)
        val delegatedGroupIds = TurnEventExtractor.extractDelegatedGroupIds(ev)

        if (text.isBlank() && images.isEmpty() && files.isEmpty() && toolCalls.isEmpty() && toolResponses.isEmpty() && delegatedGroupIds.isEmpty()) {
            return@forEachIndexed
        }

        if (delegatedGroupIds.isNotEmpty()) {
            // Strip matching delegation tool calls from the pending tool summary batch so
            // the anchored WorkCard replaces raw delegation tool noise cleanly.
            val delegateToolNames = setOf("aura_staff_delegate", "staff.delegate", "spawn_child")
            pendingToolNames.removeAll { it.trim().lowercase() in delegateToolNames }
            unmatchedToolCalls.removeAll { it.trim().lowercase() in delegateToolNames }
            if (text.isNotBlank()) {
                ensureAssistantTurn("ast:$evKey", ev.turnId)
                flushToolBatch()
                activeSegments.add(AssistantSegment.Text(markdown = text, isPrelude = false))
            }
            flushAssistantTurn(inProgress = false)
            for (groupId in delegatedGroupIds) {
                if (seenTeamGroups.add(groupId)) {
                    timeline.add(
                        ChatTimelineItem.TeamWork(
                            key = "team:$groupId",
                            groupId = groupId,
                        ),
                    )
                }
            }
            return@forEachIndexed
        }

        ensureAssistantTurn("ast:$evKey", ev.turnId)

        if (text.isNotBlank()) {
            flushToolBatch()
            activeSegments.add(AssistantSegment.Text(markdown = text, isPrelude = false))
        }

        if (images.isNotEmpty()) {
            flushToolBatch()
            activeSegments.add(AssistantSegment.Images(artifactIds = images))
        }

        if (files.isNotEmpty()) {
            flushToolBatch()
            activeSegments.add(AssistantSegment.Files(files = files))
        }

        if (toolCalls.isNotEmpty()) {
            for (name in toolCalls) {
                pendingToolNames.add(name)
                unmatchedToolCalls.add(name)
            }
        }

        if (toolResponses.isNotEmpty()) {
            for (name in toolResponses) {
                val matchIdx = unmatchedToolCalls.indexOfFirst { it.equals(name, ignoreCase = true) }
                if (matchIdx >= 0) {
                    unmatchedToolCalls.removeAt(matchIdx)
                } else {
                    pendingToolNames.add(name)
                }
            }
        }
    }

    flushAssistantTurn(inProgress = activeTurnRunning)
    while (nextCommandIdx < anchoredCommands.size) {
        emitCommand(anchoredCommands[nextCommandIdx])
        nextCommandIdx++
    }
    for (cmd in trailingCommands) {
        emitCommand(cmd)
    }
    return timeline
}
