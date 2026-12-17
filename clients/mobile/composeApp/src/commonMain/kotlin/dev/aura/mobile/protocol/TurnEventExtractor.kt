package dev.aura.mobile.protocol

import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull

internal fun JsonElement?.asStringOrNull(): String? =
    (this as? JsonPrimitive)?.contentOrNull

object TurnEventExtractor {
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

    fun isUser(event: TurnEvent): Boolean {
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

        return obj["text"].asStringOrNull()
            ?: obj["content"].asStringOrNull()
            ?: obj["message"].asStringOrNull()
            ?: obj["input_text"].asStringOrNull()
            ?: ""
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
                chunks.add(text)
            }
        }
        return chunks.joinToString("\n\n")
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
