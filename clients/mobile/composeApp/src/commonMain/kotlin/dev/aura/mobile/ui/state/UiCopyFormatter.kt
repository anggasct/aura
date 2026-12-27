package dev.aura.mobile.ui.state

private val KnownToolLabels: Map<String, String> = mapOf(
    "web_search" to "Searching the web",
    "web_fetch" to "Fetching web page",
    "read_file" to "Reading workspace",
    "write_file" to "Writing file",
    "edit_file" to "Editing file",
    "list_dir" to "Listing files",
    "search_files" to "Searching workspace",
    "exec" to "Running command",
    "shell" to "Running command",
    "code_execute" to "Running script",
    "browser_open" to "Opening browser",
    "browser_navigate" to "Browsing page",
    "memory_search" to "Searching memory",
    "kb_search" to "Searching knowledge base",
    "operation_search" to "Finding tools",
    "cron_list" to "Checking schedules",
    "cron_add" to "Creating schedule",
    "workflow_start" to "Starting workflow",
    "workflow_list" to "Checking workflows",
    "email_send" to "Sending email",
    "spawn_child" to "Start team work",
    "staff_delegate" to "Start team work",
    "staff_message" to "Message worker",
)

fun formatToolDisplayName(rawName: String): String {
    val trimmed = rawName.trim()
    if (trimmed.isEmpty()) return "Running tool"
    val stripped = trimmed
        .removePrefix("aura_")
        .removePrefix("plugin_")
        .removePrefix("mcp_")
        .lowercase()
    KnownToolLabels[stripped]?.let { return it }
    val words = stripped
        .split('_', '-', '.', '/')
        .filter { it.isNotBlank() }
    if (words.isEmpty()) return "Running tool"
    return words.joinToString(" ") { w ->
        w.replaceFirstChar { it.uppercase() }
    }
}

fun formatApprovalCountLabel(count: Int): String =
    if (count == 1) "1 approval" else "$count approvals"

fun formatApprovalBadgeText(count: Int): String =
    if (count > 99) "99+" else count.coerceAtLeast(0).toString()

fun formatRiskClassLabel(riskClass: String): String = when (riskClass.trim().lowercase()) {
    "destructive" -> "Destructive action"
    "trust_grant" -> "Permission grant"
    "external" -> "External action"
    "change" -> "State change"
    "read" -> "Read-only"
    else -> riskClass.trim().replace('_', ' ').replaceFirstChar { it.uppercase() }.ifBlank { "Action" }
}

private val FencedCodeRegex = Regex("```[\\s\\S]*?```|~~~[\\s\\S]*?~~~")
private val InlineCodeRegex = Regex("`([^`]+)`")
private val MarkdownLinkRegex = Regex("\\[([^\\]]+)]\\(([^)]+)\\)")
private val RawUrlRegex = Regex("https?://\\S+")
private val HeadingPrefixRegex = Regex("(?m)^\\s{0,3}#{1,6}\\s+")
private val BulletPrefixRegex = Regex("(?m)^\\s*[-*+]\\s+")
private val BoldItalicRegex = Regex("\\*{1,3}([^*]+)\\*{1,3}|_{1,3}([^_]+)_{1,3}")
private val MultiSpaceRegex = Regex("[ \\t]{2,}")
private val MultiNewlineRegex = Regex("\\n{3,}")

fun stripMarkdownForCaptions(raw: String): String {
    if (raw.isBlank()) return ""
    var out = FencedCodeRegex.replace(raw, " (code block) ")
    out = MarkdownLinkRegex.replace(out) { m -> m.groupValues[1] }
    out = RawUrlRegex.replace(out, "")
    out = InlineCodeRegex.replace(out) { m -> m.groupValues[1] }
    out = HeadingPrefixRegex.replace(out, "")
    out = BulletPrefixRegex.replace(out, "")
    out = BoldItalicRegex.replace(out) { m ->
        m.groupValues[1].ifEmpty { m.groupValues[2] }
    }
    out = MultiSpaceRegex.replace(out, " ")
    out = MultiNewlineRegex.replace(out, "\n\n")
    return out.trim()
}

data class DeliveryModeOption(
    val mode: String,
    val title: String,
    val subtitle: String,
)

val DeliveryModeOptions: List<DeliveryModeOption> = listOf(
    DeliveryModeOption("steer", "Steer", "Add your message to the reply in progress"),
    DeliveryModeOption("queue", "Queue", "Send it after the current reply finishes"),
    DeliveryModeOption("interrupt", "Interrupt", "Stop the current reply and answer this instead"),
)

fun followUpPlaceholder(deliveryMode: String): String = when (deliveryMode.trim().lowercase()) {
    "steer" -> "Add to this reply…"
    "interrupt" -> "Interrupt with…"
    else -> "Queue a follow-up…"
}
