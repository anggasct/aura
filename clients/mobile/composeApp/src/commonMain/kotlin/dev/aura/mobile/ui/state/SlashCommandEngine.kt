package dev.aura.mobile.ui.state

import dev.aura.mobile.protocol.CatalogCommand
import dev.aura.mobile.protocol.CatalogOperation
import dev.aura.mobile.protocol.CatalogParam
import dev.aura.mobile.protocol.CommandCatalog
import kotlinx.serialization.json.JsonElement

enum class SlashSuggestionKind {
    QUICK_ACTION,
    OPERATION,
}

data class SlashSuggestion(
    val id: String,
    val insertText: String,
    val displayCommand: String,
    val usage: String,
    val summary: String,
    val groupName: String,
    val kind: SlashSuggestionKind,
    val risk: String = "read",
    val unlockRequired: Boolean = false,
    val longRunning: Boolean = false,
    val turnStarting: Boolean = false,
    val params: List<CatalogParam> = emptyList(),
)

data class SlashSuggestionSection(
    val title: String,
    val items: List<SlashSuggestion>,
)

data class CommandTimelineEntry(
    val commandId: String,
    val sessionId: String,
    val command: String,
    val operationId: String? = null,
    val lines: List<String> = emptyList(),
    val code: String? = null,
    val diagnostic: Boolean = false,
    val inProgress: Boolean = false,
    val progressMessage: String = "",
    val confirmationRequired: Boolean = false,
    val unlockRequired: Boolean = false,
    val requestDigest: String? = null,
    val previewDigest: String? = null,
    val operationInput: JsonElement? = null,
    val untrustedOutput: Boolean = false,
    val teamGroupId: String? = null,
    val createdAtMs: Long = 0L,
    val afterSequence: Long? = null,
)

object SlashCommandEngine {
    fun shouldShowAutocomplete(draft: String): Boolean {
        if (!draft.startsWith("/")) return false
        if (draft.contains('\n')) return false
        return true
    }

    fun isRecognizedSlashCommand(draft: String, catalog: CommandCatalog?): Boolean {
        val trimmed = draft.trim()
        if (!trimmed.startsWith("/") || trimmed.length < 2) return false
        val token = trimmed.substring(1).takeWhile { !it.isWhitespace() }.lowercase()
        if (token.isEmpty()) return false
        if (catalog == null || (catalog.commands.isEmpty() && catalog.groups.isEmpty())) {
            return token in DEFAULT_CORE_COMMANDS
        }
        if (catalog.commands.any { it.name.equals(token, ignoreCase = true) }) return true
        return catalog.groups.any { it.name.equals(token, ignoreCase = true) }
    }

    fun filterSuggestions(draft: String, catalog: CommandCatalog?, maxItems: Int = 24): List<SlashSuggestionSection> {
        if (!shouldShowAutocomplete(draft) || catalog == null) return emptyList()
        val rawQuery = draft.removePrefix("/").trim().lowercase()
        val queryTokens = rawQuery.split(Regex("\\s+")).filter { it.isNotEmpty() }

        val quickActions = catalog.commands
            .map { it.toSuggestion() }
            .filter { matchesQuery(it, rawQuery, queryTokens) }
            .sortedByDescending { scoreMatch(it, rawQuery) }

        val operationItems = catalog.groups
            .flatMap { group -> group.operations.map { op -> op.toSuggestion(group.name) } }
            .filter { matchesQuery(it, rawQuery, queryTokens) }
            .sortedWith(
                compareByDescending<SlashSuggestion> { scoreMatch(it, rawQuery) }
                    .thenBy { it.groupName }
                    .thenBy { it.displayCommand },
            )
            .take(maxItems)

        val sections = mutableListOf<SlashSuggestionSection>()
        if (quickActions.isNotEmpty()) {
            sections.add(SlashSuggestionSection(title = "Quick Actions", items = quickActions))
        }
        if (operationItems.isNotEmpty()) {
            sections.add(SlashSuggestionSection(title = "Operation Groups", items = operationItems))
        }
        return sections
    }

    private fun CatalogCommand.toSuggestion(): SlashSuggestion {
        val prefix = "/$name"
        val needsSpace = turnStarting || usage.contains('<') || usage.contains('[')
        return SlashSuggestion(
            id = "cmd:$name",
            insertText = if (needsSpace) "$prefix " else prefix,
            displayCommand = prefix,
            usage = usage.ifBlank { prefix },
            summary = summary,
            groupName = "Quick Actions",
            kind = SlashSuggestionKind.QUICK_ACTION,
            turnStarting = turnStarting,
        )
    }

    private fun CatalogOperation.toSuggestion(group: String): SlashSuggestion {
        val cmdText = command.ifBlank {
            if (verb.isBlank()) "/$group" else "/$group $verb"
        }
        val normalized = if (cmdText.startsWith("/")) cmdText else "/$cmdText"
        val needsArgs = params.any { it.required }
        return SlashSuggestion(
            id = "op:$id",
            insertText = if (needsArgs) "$normalized " else normalized,
            displayCommand = normalized,
            usage = usage.ifBlank { normalized },
            summary = summary,
            groupName = group,
            kind = SlashSuggestionKind.OPERATION,
            risk = risk,
            unlockRequired = unlockRequired,
            longRunning = longRunning,
            params = params,
        )
    }

    private fun matchesQuery(item: SlashSuggestion, rawQuery: String, tokens: List<String>): Boolean {
        if (rawQuery.isEmpty()) return true
        val haystack = "${item.displayCommand} ${item.groupName} ${item.summary} ${item.usage}".lowercase()
        if (tokens.all { haystack.contains(it) }) return true
        return fuzzySubsequence(rawQuery.replace(" ", ""), item.displayCommand.removePrefix("/").replace(" ", "").lowercase())
    }

    private fun scoreMatch(item: SlashSuggestion, rawQuery: String): Int {
        if (rawQuery.isEmpty()) return if (item.kind == SlashSuggestionKind.QUICK_ACTION) 100 else 50
        val cmd = item.displayCommand.removePrefix("/").lowercase()
        return when {
            cmd == rawQuery -> 1000
            cmd.startsWith(rawQuery) -> 700
            cmd.contains(rawQuery) -> 400
            item.groupName.lowercase().startsWith(rawQuery) -> 300
            item.summary.lowercase().contains(rawQuery) -> 200
            else -> 100
        }
    }

    private fun fuzzySubsequence(needle: String, haystack: String): Boolean {
        if (needle.isEmpty()) return true
        var i = 0
        for (ch in haystack) {
            if (ch == needle[i]) {
                i++
                if (i == needle.length) return true
            }
        }
        return false
    }

    private val DEFAULT_CORE_COMMANDS = setOf(
        "help", "status", "session", "new", "cancel", "skill", "fast", "deep", "effort",
    )
}
