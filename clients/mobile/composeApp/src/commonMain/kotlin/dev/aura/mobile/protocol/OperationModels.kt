package dev.aura.mobile.protocol

import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.longOrNull

data class SkillListItem(
    val name: String,
    val description: String = "",
    val state: String = "active",
    val source: String = "",
    val tainted: Boolean = false,
)

data class HandoffItem(
    val id: String,
    val sessionId: String = "",
    val channel: String = "",
    val summary: String = "",
    val reason: String = "",
    val state: String = "open",
    val createdAt: String = "",
    val untrusted: Boolean = true,
)

data class WorkflowRunItem(
    val id: String,
    val workflowName: String = "",
    val status: String = "",
    val currentStep: String = "",
    val waitingApproval: Boolean = false,
    val createdAt: String = "",
    val updatedAt: String = "",
    val summary: String = "",
)

data class WorkflowProposalItem(
    val id: String,
    val name: String = "",
    val summary: String = "",
    val status: String = "pending",
    val risk: String = "",
    val createdAt: String = "",
)

data class CronJobItem(
    val id: String,
    val name: String = "",
    val schedule: String = "",
    val timezone: String = "",
    val state: String = "",
    val paused: Boolean = false,
    val tainted: Boolean = false,
    val nextRunAt: String = "",
    val lastRunAt: String = "",
    val prompt: String = "",
)

data class CronRunItem(
    val id: String,
    val jobId: String = "",
    val status: String = "",
    val startedAt: String = "",
    val finishedAt: String = "",
    val summary: String = "",
    val error: String = "",
)

data class MemoryEntryItem(
    val id: String,
    val kind: String = "",
    val content: String = "",
    val source: String = "",
    val score: String = "",
    val createdAt: String = "",
)

data class ProfileFactItem(
    val id: String,
    val key: String = "",
    val value: String = "",
    val status: String = "",
    val conflict: Boolean = false,
    val confidence: String = "",
    val source: String = "",
    val updatedAt: String = "",
)

data class PluginItem(
    val name: String,
    val version: String = "",
    val status: String = "",
    val summary: String = "",
    val pendingApproval: Boolean = false,
    val enabled: Boolean = true,
)

data class McpServerItem(
    val name: String,
    val transport: String = "",
    val trustState: String = "",
    val digestPrefix: String = "",
    val pinnedToolCount: Int = 0,
    val status: String = "",
)

object OperationDataParser {
    fun parseSkills(data: JsonElement?): List<SkillListItem> =
        extractArray(data, "skills", "items").mapNotNull { obj ->
            val name = obj.str("name", "id", "skill_id") ?: return@mapNotNull null
            SkillListItem(
                name = name,
                description = obj.str("description", "summary").orEmpty(),
                state = obj.str("state", "status") ?: "active",
                source = obj.str("source", "origin").orEmpty(),
                tainted = obj.bool("tainted", "quarantined") ?: false,
            )
        }

    fun parseHandoffs(data: JsonElement?): List<HandoffItem> =
        extractArray(data, "handoffs", "items").mapNotNull { obj ->
            val id = obj.str("id", "handoff_id") ?: return@mapNotNull null
            HandoffItem(
                id = id,
                sessionId = obj.str("session_id", "conversation_key").orEmpty(),
                channel = obj.str("channel", "origin").orEmpty(),
                summary = obj.str("summary", "message", "note", "reason").orEmpty(),
                reason = obj.str("reason", "kind").orEmpty(),
                state = obj.str("state", "status") ?: "open",
                createdAt = obj.str("created_at", "updated_at").orEmpty(),
                untrusted = true,
            )
        }

    fun parseWorkflowRuns(data: JsonElement?): List<WorkflowRunItem> =
        extractArray(data, "runs", "workflows", "items").mapNotNull { obj ->
            val id = obj.str("id", "run_id") ?: return@mapNotNull null
            val status = obj.str("status", "state").orEmpty()
            WorkflowRunItem(
                id = id,
                workflowName = obj.str("workflow_name", "workflow", "name") ?: id,
                status = status,
                currentStep = obj.str("current_step", "step", "active_step").orEmpty(),
                waitingApproval = obj.bool("waiting_approval", "needs_approval")
                    ?: status.contains("approval", ignoreCase = true) || status.equals("waiting", ignoreCase = true),
                createdAt = obj.str("created_at", "started_at").orEmpty(),
                updatedAt = obj.str("updated_at", "finished_at").orEmpty(),
                summary = obj.str("summary", "detail", "error").orEmpty(),
            )
        }

    fun parseWorkflowProposals(data: JsonElement?): List<WorkflowProposalItem> =
        extractArray(data, "proposals", "items").mapNotNull { obj ->
            val id = obj.str("id", "proposal_id") ?: return@mapNotNull null
            WorkflowProposalItem(
                id = id,
                name = obj.str("name", "workflow_name", "title") ?: id,
                summary = obj.str("summary", "description", "rationale").orEmpty(),
                status = obj.str("status", "state") ?: "pending",
                risk = obj.str("risk", "risk_class").orEmpty(),
                createdAt = obj.str("created_at", "updated_at").orEmpty(),
            )
        }

    fun parseCronJobs(data: JsonElement?): List<CronJobItem> =
        extractArray(data, "jobs", "schedules", "items").mapNotNull { obj ->
            val id = obj.str("id", "job_id", "name") ?: return@mapNotNull null
            val state = obj.str("state", "status").orEmpty()
            val paused = obj.bool("paused") ?: state.equals("paused", ignoreCase = true)
            CronJobItem(
                id = id,
                name = obj.str("name", "title") ?: id,
                schedule = obj.str("schedule", "cron", "expr").orEmpty(),
                timezone = obj.str("timezone", "tz").orEmpty(),
                state = state.ifBlank { if (paused) "paused" else "active" },
                paused = paused,
                tainted = obj.bool("tainted", "needs_confirmation") ?: state.contains("taint", ignoreCase = true),
                nextRunAt = obj.str("next_run_at", "next_run").orEmpty(),
                lastRunAt = obj.str("last_run_at", "last_run").orEmpty(),
                prompt = obj.str("prompt", "summary", "task").orEmpty(),
            )
        }

    fun parseCronRuns(data: JsonElement?): List<CronRunItem> =
        extractArray(data, "runs", "history", "items").mapNotNull { obj ->
            val id = obj.str("id", "run_id") ?: return@mapNotNull null
            CronRunItem(
                id = id,
                jobId = obj.str("job_id", "job").orEmpty(),
                status = obj.str("status", "state", "outcome").orEmpty(),
                startedAt = obj.str("started_at", "created_at").orEmpty(),
                finishedAt = obj.str("finished_at", "completed_at").orEmpty(),
                summary = obj.str("summary", "output").orEmpty(),
                error = obj.str("error", "error_code").orEmpty(),
            )
        }

    fun parseMemoryEntries(data: JsonElement?): List<MemoryEntryItem> =
        extractArray(data, "entries", "memories", "results", "hits", "items").mapNotNull { obj ->
            val id = obj.str("id", "memory_id", "key") ?: return@mapNotNull null
            MemoryEntryItem(
                id = id,
                kind = obj.str("kind", "type", "category").orEmpty(),
                content = obj.str("content", "text", "summary", "value").orEmpty(),
                source = obj.str("source", "session_id", "origin").orEmpty(),
                score = obj.str("score", "relevance").orEmpty(),
                createdAt = obj.str("created_at", "updated_at").orEmpty(),
            )
        }

    fun parseProfileFacts(data: JsonElement?): List<ProfileFactItem> {
        val raw = extractArray(data, "facts", "items", "entries", "candidates", "conflicts")
        val parsed = raw.mapNotNull { obj ->
            val id = obj.str("id", "fact_id", "key") ?: return@mapNotNull null
            val status = obj.str("status", "state").orEmpty()
            val conflict = obj.bool("conflict", "has_conflict") ?: status.contains("conflict", ignoreCase = true)
            ProfileFactItem(
                id = id,
                key = obj.str("key", "attribute", "field") ?: id,
                value = obj.str("value", "content", "summary").orEmpty(),
                status = status.ifBlank { if (conflict) "conflict" else "pending" },
                conflict = conflict,
                confidence = obj.str("confidence").orEmpty(),
                source = obj.str("source", "origin").orEmpty(),
                updatedAt = obj.str("updated_at", "created_at").orEmpty(),
            )
        }
        return parsed.sortedWith(compareByDescending<ProfileFactItem> { it.conflict }.thenBy { it.key.lowercase() })
    }

    fun parsePlugins(data: JsonElement?): List<PluginItem> =
        extractArray(data, "plugins", "items").mapNotNull { obj ->
            val name = obj.str("name", "id", "plugin_id") ?: return@mapNotNull null
            val status = obj.str("status", "state").orEmpty()
            PluginItem(
                name = name,
                version = obj.str("version").orEmpty(),
                status = status.ifBlank { "installed" },
                summary = obj.str("summary", "description").orEmpty(),
                pendingApproval = obj.bool("pending_approval", "needs_approval")
                    ?: status.contains("pending", ignoreCase = true) || status.contains("unapproved", ignoreCase = true),
                enabled = obj.bool("enabled") ?: !status.equals("disabled", ignoreCase = true),
            )
        }

    fun parseMcpServers(data: JsonElement?): List<McpServerItem> =
        extractArray(data, "servers", "mcp_servers", "items").mapNotNull { obj ->
            val name = obj.str("name", "id", "server") ?: return@mapNotNull null
            val digest = obj.str("digest", "manifest_digest", "trust_digest").orEmpty()
            val toolsCount = obj.int("pinned_tool_count", "tool_count", "tools_count")
                ?: (obj["tools"] as? JsonArray)?.size
                ?: 0
            McpServerItem(
                name = name,
                transport = obj.str("transport", "kind", "protocol").orEmpty(),
                trustState = obj.str("trust_state", "trust", "state", "status") ?: "unknown",
                digestPrefix = if (digest.length > 12) digest.take(12) else digest,
                pinnedToolCount = toolsCount,
                status = obj.str("status", "health").orEmpty(),
            )
        }

    private fun extractArray(data: JsonElement?, vararg keys: String): List<JsonObject> {
        if (data == null) return emptyList()
        if (data is JsonArray) {
            return data.mapNotNull { it as? JsonObject }
        }
        if (data is JsonObject) {
            for (k in keys) {
                val arr = data[k] as? JsonArray
                if (arr != null) {
                    return arr.mapNotNull { it as? JsonObject }
                }
            }
            for ((_, value) in data) {
                if (value is JsonArray) {
                    return value.mapNotNull { it as? JsonObject }
                }
            }
        }
        return emptyList()
    }

    private fun JsonObject.str(vararg keys: String): String? {
        for (k in keys) {
            val v = (this[k] as? JsonPrimitive)?.contentOrNull?.trim()
            if (!v.isNullOrEmpty()) return v
        }
        return null
    }

    private fun JsonObject.bool(vararg keys: String): Boolean? {
        for (k in keys) {
            val v = (this[k] as? JsonPrimitive)?.booleanOrNull
            if (v != null) return v
        }
        return null
    }

    private fun JsonObject.int(vararg keys: String): Int? {
        for (k in keys) {
            val p = this[k] as? JsonPrimitive
            val v = p?.intOrNull ?: p?.longOrNull?.toInt()
            if (v != null) return v
        }
        return null
    }
}
