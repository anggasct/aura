package dev.aura.mobile.protocol

import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.longOrNull

internal fun JsonElement?.asStringOrNull(): String? =
    (this as? JsonPrimitive)?.contentOrNull

data class FileAttachmentRef(
    val artifactId: String,
    val filename: String,
    val mediaType: String = "application/octet-stream",
    val sizeBytes: Long = 0L,
)

data class BudgetLimitFailure(
    val code: String,
    val reason: String,
    val limitMicros: Long = 0L,
    val resetsAt: String = "",
    val provider: String = "",
)

data class WakeupEventInfo(
    val source: String,
    val childId: String? = null,
    val specialistId: String? = null,
    val specialistName: String? = null,
    val childState: String? = null,
    val tokenId: String? = null,
    val jobId: String? = null,
    val jobState: String? = null,
    val groupId: String? = null,
    val groupTitle: String? = null,
    val groupState: String? = null,
) {
    val isError: Boolean
        get() = when (source) {
            "group_result" -> groupState.equals("failed", ignoreCase = true)
            "child_result" -> childState.equals("failed", ignoreCase = true) ||
                childState.equals("deadline_exceeded", ignoreCase = true)
            "exec_result" -> jobState.equals("failed", ignoreCase = true) ||
                jobState.equals("deadline_exceeded", ignoreCase = true)
            else -> false
        }
}

object TurnEventExtractor {
    private const val EXTRACTED_CONTENT_START = "--- extracted_content ---"
    private const val EXTRACTED_CONTENT_END = "--- end_extracted_content ---"
    private val ATTACHED_FILE_LINE_REGEX = Regex(
        """^\[attached file:\s*(.+)\s*\(([^()]+)\)\s+artifact_id=([^\s\]]+)\]\s*$""",
    )
    private val MEDIA_TYPE_WITH_SIZE_REGEX = Regex(
        """^(.+?),\s*(\d+)\s*bytes$""",
        RegexOption.IGNORE_CASE,
    )

    private val nonChatKinds = setOf(
        "turn.accepted",
        "turn.completed",
        "turn.cancelled",
        "turn.steered",
        "kb.retrieved.v1",
        "kb.owner_action.v1",
        "context.summary.v1",
        "health.transition",
        "session.tainted.v1",
        "todo.updated",
        "tool.requested",
        "channel.requested",
    )

    fun extractWakeup(event: TurnEvent): WakeupEventInfo? {
        val obj = event.payload as? JsonObject ?: return null
        val wakeupObj = obj["wakeup"] as? JsonObject ?: return null
        val source = wakeupObj["source"].asStringOrNull()?.trim().orEmpty()
        if (source.isBlank()) return null
        return WakeupEventInfo(
            source = source,
            childId = wakeupObj["child_id"].asStringOrNull()?.trim()?.ifBlank { null },
            specialistId = wakeupObj["specialist_id"].asStringOrNull()?.trim()?.ifBlank { null },
            specialistName = wakeupObj["specialist_name"].asStringOrNull()?.trim()?.ifBlank { null },
            childState = wakeupObj["child_state"].asStringOrNull()?.trim()?.ifBlank { null },
            tokenId = wakeupObj["token_id"].asStringOrNull()?.trim()?.ifBlank { null },
            jobId = wakeupObj["job_id"].asStringOrNull()?.trim()?.ifBlank { null },
            jobState = wakeupObj["job_state"].asStringOrNull()?.trim()?.ifBlank { null },
            groupId = wakeupObj["group_id"].asStringOrNull()?.trim()?.ifBlank { null },
            groupTitle = (wakeupObj["group_title"] ?: wakeupObj["title"]).asStringOrNull()?.trim()?.ifBlank { null },
            groupState = (wakeupObj["group_state"] ?: wakeupObj["state"]).asStringOrNull()?.trim()?.ifBlank { null },
        )
    }

    fun formatWakeupSummary(wakeup: WakeupEventInfo): String {
        if (wakeup.source == "group_result") {
            val title = wakeup.groupTitle ?: "Team work"
            return when (wakeup.groupState?.lowercase()) {
                null, "", "done" -> "$title finished"
                "partial" -> "$title finished with some issues"
                "failed" -> "$title didn't finish"
                "cancelled" -> "$title stopped"
                else -> "$title updated"
            }
        }
        val label = wakeup.specialistName
            ?: wakeup.specialistId
            ?: "Specialist"
        return when (wakeup.source) {
            "staff_clarification" -> "$label has a question"
            "child_result" -> when (wakeup.childState?.lowercase()) {
                null, "", "succeeded" -> "$label finished"
                "failed" -> "$label failed"
                "cancelled" -> "$label was cancelled"
                "deadline_exceeded" -> "$label timed out"
                "interrupted" -> "$label was interrupted"
                else -> "$label finished (${wakeup.childState})"
            }
            "exec_result" -> when (wakeup.jobState?.lowercase()) {
                null, "", "succeeded" -> "Background command finished"
                "failed" -> "Background command failed"
                "cancelled" -> "Background command was cancelled"
                "deadline_exceeded" -> "Background command timed out"
                else -> "Background command finished (${wakeup.jobState})"
            }
            else -> "Background update"
        }
    }

    fun isUser(event: TurnEvent): Boolean {
        if (event.kind == "file.shared") return false
        if (extractWakeup(event) != null) return false
        val obj = event.payload as? JsonObject
        val contentRole = (obj?.get("content") as? JsonObject)?.get("role").asStringOrNull()
        if (contentRole != null) {
            return contentRole.equals("user", ignoreCase = true)
        }
        return event.author.equals("user", ignoreCase = true) ||
            event.author.equals("owner", ignoreCase = true)
    }

    fun isTurnFailed(event: TurnEvent): Boolean =
        event.kind == "turn.failed"

    fun extractBudgetLimitFailure(event: TurnEvent): BudgetLimitFailure? {
        if (!isTurnFailed(event)) return null
        val obj = event.payload as? JsonObject ?: return null
        val code = obj["code"].asStringOrNull()?.trim()?.lowercase().orEmpty()
        if (code != "budget_exhausted" && code != "scope_budget_exhausted") {
            return null
        }
        val rawReason = obj["reason"].asStringOrNull()?.trim()?.lowercase().orEmpty()
        val reason = when {
            rawReason.isNotEmpty() -> rawReason
            code == "scope_budget_exhausted" -> "scope"
            else -> "daily"
        }
        val limitMicros = ((obj["limit_micros"] as? JsonPrimitive)?.longOrNull ?: 0L).coerceAtLeast(0L)
        val resetsAt = obj["resets_at"].asStringOrNull()?.trim().orEmpty()
        val provider = obj["provider"].asStringOrNull()?.trim().orEmpty()
        return BudgetLimitFailure(
            code = code,
            reason = reason,
            limitMicros = limitMicros,
            resetsAt = resetsAt,
            provider = provider,
        )
    }

    fun extractFailureDetail(event: TurnEvent): String {
        val obj = event.payload as? JsonObject ?: return "Turn failed"
        val detail = obj["detail"].asStringOrNull()
            ?: obj["message"].asStringOrNull()
            ?: obj["code"].asStringOrNull()
        return detail?.trim()?.ifBlank { null } ?: "Turn failed"
    }

    fun extractText(event: TurnEvent): String {
        if (event.kind in nonChatKinds) return ""
        val obj = event.payload as? JsonObject ?: return ""

        if (event.kind == "file.shared") {
            return obj["caption"].asStringOrNull().orEmpty().trim()
        }

        if (isTurnFailed(event)) {
            val detail = obj["detail"].asStringOrNull()
                ?: obj["message"].asStringOrNull()
                ?: obj["code"].asStringOrNull()
            return if (!detail.isNullOrBlank()) "Turn failed: $detail" else ""
        }

        val contentObj = obj["content"] as? JsonObject
        if (contentObj != null) {
            val partsText = extractPartsText(contentObj["parts"] as? JsonArray)
            if (partsText.isNotBlank()) return partsText
        }

        val topPartsText = extractPartsText(obj["parts"] as? JsonArray)
        if (topPartsText.isNotBlank()) return topPartsText

        val rawFallback = obj["text"].asStringOrNull()
            ?: obj["content"].asStringOrNull()
            ?: obj["message"].asStringOrNull()
            ?: obj["input_text"].asStringOrNull()
            ?: ""
        return stripAttachmentMetadata(rawFallback)
    }

    fun extractFileAttachments(event: TurnEvent): List<FileAttachmentRef> {
        if (event.kind in nonChatKinds) return emptyList()
        val obj = event.payload as? JsonObject ?: return emptyList()

        if (event.kind == "file.shared") {
            val artifactId = obj["artifact_id"].asStringOrNull()?.trim().orEmpty()
            if (artifactId.isBlank()) return emptyList()
            val filename = obj["filename"].asStringOrNull()?.trim()?.ifBlank { null } ?: artifactId
            val mediaType = obj["media_type"].asStringOrNull()?.trim()?.ifBlank { null }
                ?: "application/octet-stream"
            val sizeBytes = ((obj["size_bytes"] as? JsonPrimitive)?.longOrNull ?: 0L).coerceAtLeast(0L)
            return listOf(
                FileAttachmentRef(
                    artifactId = artifactId,
                    filename = filename,
                    mediaType = mediaType,
                    sizeBytes = sizeBytes,
                ),
            )
        }

        val refs = mutableListOf<FileAttachmentRef>()
        val contentObj = obj["content"] as? JsonObject
        if (contentObj != null) {
            collectPartFileAttachments(contentObj["parts"] as? JsonArray, refs)
        }
        collectPartFileAttachments(obj["parts"] as? JsonArray, refs)
        if (refs.isEmpty()) {
            val rawFallback = obj["text"].asStringOrNull()
                ?: obj["content"].asStringOrNull()
                ?: obj["message"].asStringOrNull()
                ?: obj["input_text"].asStringOrNull()
            if (!rawFallback.isNullOrBlank()) {
                collectFileHeadersFromText(rawFallback, refs)
            }
        }
        return refs.distinctBy { it.artifactId }
    }

    fun extractToolCalls(event: TurnEvent): List<String> {
        val obj = event.payload as? JsonObject ?: return emptyList()
        val names = mutableListOf<String>()
        val contentObj = obj["content"] as? JsonObject
        if (contentObj != null) {
            collectPartTools(contentObj["parts"] as? JsonArray, "functionCall", names)
        }
        collectPartTools(obj["parts"] as? JsonArray, "functionCall", names)
        if (names.isEmpty() && event.kind == "tool.requested") {
            val name = obj["tool_name"].asStringOrNull()
                ?: obj["name"].asStringOrNull()
                ?: obj["operation"].asStringOrNull()
            if (!name.isNullOrBlank()) {
                names.add(name.trim())
            }
        }
        return names
    }

    fun extractToolResponses(event: TurnEvent): List<String> {
        val obj = event.payload as? JsonObject ?: return emptyList()
        val names = mutableListOf<String>()
        val contentObj = obj["content"] as? JsonObject
        if (contentObj != null) {
            collectPartTools(contentObj["parts"] as? JsonArray, "functionResponse", names)
        }
        collectPartTools(obj["parts"] as? JsonArray, "functionResponse", names)
        if (names.isEmpty() && event.kind == "tool.completed") {
            val name = obj["tool_name"].asStringOrNull()
                ?: obj["name"].asStringOrNull()
                ?: obj["operation"].asStringOrNull()
            if (!name.isNullOrBlank()) {
                names.add(name.trim())
            }
        }
        return names
    }

    fun extractDelegatedGroupIds(event: TurnEvent): List<String> {
        if (event.kind == "tool.completed") return emptyList()
        val obj = event.payload as? JsonObject ?: return emptyList()
        val ids = mutableListOf<String>()
        val contentObj = obj["content"] as? JsonObject
        if (contentObj != null) {
            collectDelegatedGroupIdsFromParts(contentObj["parts"] as? JsonArray, ids)
        }
        collectDelegatedGroupIdsFromParts(obj["parts"] as? JsonArray, ids)
        return ids.distinct()
    }

    fun extractGroupIdFromJson(element: JsonElement?): String? {
        val obj = element as? JsonObject ?: return null
        obj["group_id"].asStringOrNull()?.trim()?.takeIf { it.isNotEmpty() }?.let { return it }
        (obj["data"] as? JsonObject)?.get("group_id").asStringOrNull()?.trim()?.takeIf { it.isNotEmpty() }?.let { return it }
        (obj["result"] as? JsonObject)?.get("group_id").asStringOrNull()?.trim()?.takeIf { it.isNotEmpty() }?.let { return it }
        for (field in listOf("output", "result")) {
            val raw = obj[field].asStringOrNull()?.trim()
            if (!raw.isNullOrEmpty() && raw.startsWith("{")) {
                val parsed = runCatching { AuraWireJson.parseToJsonElement(raw) as? JsonObject }.getOrNull()
                parsed?.get("group_id").asStringOrNull()?.trim()?.takeIf { it.isNotEmpty() }?.let { return it }
            }
        }
        return null
    }

    private fun collectDelegatedGroupIdsFromParts(parts: JsonArray?, out: MutableList<String>) {
        if (parts == null) return
        for (part in parts) {
            val po = part as? JsonObject ?: continue
            val respObj = po["functionResponse"] as? JsonObject ?: continue
            val name = respObj["name"].asStringOrNull()?.trim()?.lowercase().orEmpty()
            if (name != "aura_staff_delegate" && name != "staff.delegate" && name != "spawn_child") continue
            val groupId = extractGroupIdFromJson(respObj["response"])
                ?: extractGroupIdFromJson(respObj)
            if (!groupId.isNullOrBlank()) {
                out.add(groupId)
            }
        }
    }

    fun extractImageArtifactIds(event: TurnEvent): List<String> {
        val obj = event.payload as? JsonObject ?: return emptyList()
        val ids = mutableListOf<String>()
        (obj["image"] as? JsonObject)?.get("artifact_id").asStringOrNull()?.let { ids.add(it) }
        collectPartImages(obj["parts"] as? JsonArray, ids)
        val contentObj = obj["content"] as? JsonObject
        if (contentObj != null) {
            collectPartImages(contentObj["parts"] as? JsonArray, ids)
        }
        return ids.distinct()
    }

    private fun extractPartsText(parts: JsonArray?): String {
        if (parts == null) return ""
        val chunks = mutableListOf<String>()
        for (part in parts) {
            val po = part as? JsonObject ?: continue
            if ((po["thought"] as? JsonPrimitive)?.booleanOrNull == true) continue
            val text = po["text"].asStringOrNull()
            if (!text.isNullOrBlank()) {
                val cleaned = stripAttachmentMetadata(text)
                if (cleaned.isNotBlank()) {
                    chunks.add(cleaned)
                }
            }
        }
        return chunks.joinToString("\n\n")
    }

    private fun collectPartFileAttachments(parts: JsonArray?, out: MutableList<FileAttachmentRef>) {
        if (parts == null) return
        for (part in parts) {
            val po = part as? JsonObject ?: continue
            if ((po["thought"] as? JsonPrimitive)?.booleanOrNull == true) continue
            val text = po["text"].asStringOrNull() ?: continue
            collectFileHeadersFromText(text, out)
        }
    }

    private fun collectFileHeadersFromText(raw: String, out: MutableList<FileAttachmentRef>) {
        var inExtractedBlock = false
        for (line in raw.lines()) {
            val trimmed = line.trim()
            if (inExtractedBlock) {
                if (trimmed == EXTRACTED_CONTENT_END) {
                    inExtractedBlock = false
                }
                continue
            }
            if (trimmed == EXTRACTED_CONTENT_START) {
                inExtractedBlock = true
                continue
            }
            val match = ATTACHED_FILE_LINE_REGEX.matchEntire(trimmed) ?: continue
            val filename = match.groupValues[1].trim()
            val meta = match.groupValues[2].trim()
            val artifactId = match.groupValues[3].trim()
            if (artifactId.isBlank() || filename.isBlank()) continue

            val sizeMatch = MEDIA_TYPE_WITH_SIZE_REGEX.matchEntire(meta)
            val mediaType: String
            val sizeBytes: Long
            if (sizeMatch != null) {
                mediaType = sizeMatch.groupValues[1].trim().ifBlank { "application/octet-stream" }
                sizeBytes = (sizeMatch.groupValues[2].toLongOrNull() ?: 0L).coerceAtLeast(0L)
            } else {
                mediaType = meta.ifBlank { "application/octet-stream" }
                sizeBytes = 0L
            }

            out.add(
                FileAttachmentRef(
                    artifactId = artifactId,
                    filename = filename,
                    mediaType = mediaType,
                    sizeBytes = sizeBytes,
                ),
            )
        }
    }

    private fun stripAttachmentMetadata(raw: String): String {
        if (raw.isEmpty()) return ""
        if (!raw.contains("[attached file:") && !raw.contains(EXTRACTED_CONTENT_START)) {
            return raw
        }
        val kept = mutableListOf<String>()
        var inExtractedBlock = false
        var strippedAny = false
        for (line in raw.lines()) {
            val trimmed = line.trim()
            if (inExtractedBlock) {
                if (trimmed == EXTRACTED_CONTENT_END) {
                    inExtractedBlock = false
                }
                strippedAny = true
                continue
            }
            if (trimmed == EXTRACTED_CONTENT_START) {
                inExtractedBlock = true
                strippedAny = true
                continue
            }
            if (ATTACHED_FILE_LINE_REGEX.matches(trimmed)) {
                strippedAny = true
                continue
            }
            kept.add(line)
        }
        if (!strippedAny) return raw
        return kept.joinToString("\n")
            .replace(Regex("\n{3,}"), "\n\n")
            .trim()
    }

    private fun collectPartTools(parts: JsonArray?, field: String, out: MutableList<String>) {
        if (parts == null) return
        for (part in parts) {
            val po = part as? JsonObject ?: continue
            val toolObj = po[field] as? JsonObject ?: continue
            val name = toolObj["name"].asStringOrNull()?.trim()
            if (!name.isNullOrBlank()) {
                out.add(name)
            }
        }
    }

    private fun collectPartImages(parts: JsonArray?, out: MutableList<String>) {
        if (parts == null) return
        for (p in parts) {
            val po = p as? JsonObject ?: continue
            (po["image"] as? JsonObject)?.get("artifact_id").asStringOrNull()?.let { out.add(it) }
            val source = po["source"].asStringOrNull()
            if (source == "attachment" && po["image"] != null) {
                po["detail"].asStringOrNull()?.let { if (it !in out) out.add(it) }
            }
        }
    }
}
