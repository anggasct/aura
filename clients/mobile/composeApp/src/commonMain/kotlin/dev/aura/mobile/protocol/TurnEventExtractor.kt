package dev.aura.mobile.protocol

import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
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

    fun extractText(event: TurnEvent): String {
        if (event.kind in nonChatKinds) return ""
        val obj = event.payload as? JsonObject ?: return ""

        if (event.kind == "turn.failed") {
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
            val text = po["text"].asStringOrNull()
            if (!text.isNullOrBlank()) {
                chunks.add(text)
            }
        }
        return chunks.joinToString("\n\n")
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
