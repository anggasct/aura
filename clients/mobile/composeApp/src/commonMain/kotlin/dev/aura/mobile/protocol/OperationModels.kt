package dev.aura.mobile.protocol

import androidx.compose.runtime.Immutable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.longOrNull

data class SkillListItem(
    val id: String = "",
    val name: String,
    val description: String = "",
    val state: String = "active",
    val source: String = "",
    val tainted: Boolean = false,
)

data class HandoffItem(
    val id: String,
    val sessionId: String = "",
    val principal: String = "",
    val persona: String = "",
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
    val awaitingStepKind: String = "",
    val waitingApproval: Boolean = false,
    val createdAt: String = "",
    val updatedAt: String = "",
    val summary: String = "",
) {
    val isActive: Boolean
        get() = status.trim().lowercase() in ACTIVE_STATUSES

    val isWaitingApproval: Boolean
        get() = when {
            waitingApproval -> true
            awaitingStepKind.isNotBlank() -> awaitingStepKind.trim().equals("approval", ignoreCase = true)
            else -> status.trim().equals("suspended", ignoreCase = true) ||
                status.trim().contains("approval", ignoreCase = true) ||
                status.trim().equals("waiting", ignoreCase = true)
        }

    companion object {
        private val ACTIVE_STATUSES = setOf(
            "queued",
            "running",
            "suspended",
            "pending",
            "waiting",
            "waiting_approval",
        )
    }
}

data class WorkflowProposalItem(
    val id: String,
    val name: String = "",
    val summary: String = "",
    val status: String = "pending",
    val risk: String = "",
    val createdAt: String = "",
) {
    val isPendingDecision: Boolean
        get() = status.trim().lowercase() in AWAITING_DECISION_STATUSES

    companion object {
        private val AWAITING_DECISION_STATUSES = setOf("pending", "proposed")
    }
}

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
) {
    val isInFlight: Boolean
        get() = status.trim().lowercase() in IN_FLIGHT_STATUSES

    companion object {
        private val IN_FLIGHT_STATUSES = setOf("", "fired", "running", "pending", "queued")
    }
}

data class GoalItem(
    val id: String,
    val title: String = "",
    val status: String = "active",
    val budgetMicros: Long = 0L,
    val activePlanRevision: Int = 0,
    val deadlineAt: String = "",
    val summary: String = "",
) {
    val isPaused: Boolean
        get() = status.trim().equals("paused", ignoreCase = true)
}

@Immutable
data class BroadcastInboxItem(
    val id: String,
    val producer: String = "",
    val priority: String = "info",
    val destination: String = "",
    val state: String = "succeeded",
    val text: String = "",
    val tainted: Boolean = false,
    val createdAt: String = "",
    val age: String = "",
    val unread: Boolean = false,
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
    val id: String,
    val name: String = id,
    val version: String = "",
    val approvedVersion: String = "",
    val digestPrefix: String = "",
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
        extractArray(data, "rows", "skills", "items").mapNotNull { obj ->
            val name = obj.str("name", "id", "skill_id") ?: return@mapNotNull null
            val id = obj.str("id", "skill_id") ?: name
            SkillListItem(
                id = id,
                name = name,
                description = obj.str("description", "summary").orEmpty(),
                state = obj.str("state", "status") ?: "active",
                source = obj.str("origin", "source").orEmpty(),
                tainted = obj.bool("tainted", "quarantined") ?: false,
            )
        }

    fun parseHandoffs(data: JsonElement?): List<HandoffItem> =
        extractArray(data, "rows", "handoffs", "items").mapNotNull { obj ->
            val session = obj.str("session", "session_id", "conversation_key", "id", "handoff_id") ?: return@mapNotNull null
            val reason = obj.str("reason", "kind").orEmpty()
            val principal = obj.str("principal", "principal_id").orEmpty()
            val persona = obj.str("persona", "agent_id").orEmpty()
            val summary = obj.str("summary", "message", "note") ?: reason
            HandoffItem(
                id = session,
                sessionId = session,
                principal = principal,
                persona = persona,
                channel = obj.str("channel", "origin") ?: persona,
                summary = summary,
                reason = reason,
                state = obj.str("state", "status") ?: "open",
                createdAt = obj.str("opened", "created_at", "updated_at").orEmpty(),
                untrusted = true,
            )
        }

    fun parseWorkflowRuns(data: JsonElement?): List<WorkflowRunItem> =
        extractArray(data, "rows", "runs", "workflows", "items").mapNotNull { obj ->
            val id = obj.str("id", "run_id") ?: return@mapNotNull null
            val status = obj.str("status", "state").orEmpty()
            val awaitingStepKind = obj.str("awaiting_step_kind").orEmpty()
            val explicitWaitingApproval = obj.bool("waiting_approval", "needs_approval")
            val waitingApproval = explicitWaitingApproval ?: when {
                awaitingStepKind.isNotBlank() -> awaitingStepKind.equals("approval", ignoreCase = true)
                else -> status.equals("suspended", ignoreCase = true) ||
                    status.contains("approval", ignoreCase = true) ||
                    status.equals("waiting", ignoreCase = true)
            }
            WorkflowRunItem(
                id = id,
                workflowName = obj.str("definition", "workflow_name", "workflow", "name") ?: id,
                status = status,
                currentStep = obj.str("awaiting_step_id", "current_step", "step", "active_step").orEmpty(),
                awaitingStepKind = awaitingStepKind,
                waitingApproval = waitingApproval,
                createdAt = obj.str("created_at", "started_at", "created").orEmpty(),
                updatedAt = obj.str("updated_at", "finished_at").orEmpty(),
                summary = obj.str("goal", "summary", "detail", "error").orEmpty(),
            )
        }

    fun parseWaitingWorkflowStep(data: JsonElement?): String? {
        val root = data as? JsonObject
        val awaitingStepId = root?.str("awaiting_step_id")
        val awaitingStepKind = root?.str("awaiting_step_kind")
        if (!awaitingStepId.isNullOrBlank()) {
            if (awaitingStepKind.isNullOrBlank() || awaitingStepKind.equals("approval", ignoreCase = true)) {
                return awaitingStepId
            }
            return null
        }

        val steps = extractArray(data, "steps")
        val terminalStatuses = setOf("succeeded", "failed", "skipped", "cancelled", "completed")
        val activeApproval = steps.firstOrNull { step ->
            val kind = step.str("kind").orEmpty().lowercase()
            val st = step.str("status", "state").orEmpty().lowercase()
            kind == "approval" && st !in terminalStatuses
        }
        if (activeApproval != null) {
            return activeApproval.str("id", "step_id", "step")
        }
        val explicitWaiting = steps.firstOrNull { step ->
            val st = step.str("status", "state").orEmpty().lowercase()
            st.contains("approval") || st.contains("waiting") || st == "suspended"
        }
        if (explicitWaiting != null) {
            return explicitWaiting.str("id", "step_id", "step")
        }
        val runningStep = steps.firstOrNull { step ->
            val kind = step.str("kind").orEmpty().lowercase()
            val st = step.str("status", "state").orEmpty().lowercase()
            st == "running" && (kind.isEmpty() || kind == "approval")
        }
        return runningStep?.str("id", "step_id", "step")
    }

    fun parseWorkflowProposals(data: JsonElement?): List<WorkflowProposalItem> =
        extractArray(data, "rows", "proposals", "items").mapNotNull { obj ->
            val id = obj.str("id", "proposal_id") ?: return@mapNotNull null
            WorkflowProposalItem(
                id = id,
                name = obj.str("name", "workflow_name", "title") ?: id,
                summary = obj.str("goal", "summary", "description", "rationale").orEmpty(),
                status = obj.str("status", "state") ?: "pending",
                risk = obj.str("risk", "risk_class").orEmpty(),
                createdAt = obj.str("created", "created_at", "updated_at").orEmpty(),
            )
        }

    fun parseCronJobs(data: JsonElement?): List<CronJobItem> =
        extractArray(data, "rows", "jobs", "schedules", "items").mapNotNull { obj ->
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
                nextRunAt = obj.str("next_fire", "next_run_at", "next_run").orEmpty(),
                lastRunAt = obj.str("last_run_at", "last_run").orEmpty(),
                prompt = obj.str("prompt", "summary", "task").orEmpty(),
            )
        }

    fun parseCronRuns(data: JsonElement?): List<CronRunItem> =
        extractArray(data, "rows", "runs", "history", "items").mapNotNull { obj ->
            val id = obj.str("id", "run_id") ?: return@mapNotNull null
            CronRunItem(
                id = id,
                jobId = obj.str("job_id", "job").orEmpty(),
                status = obj.str("status", "state", "outcome").orEmpty(),
                startedAt = obj.str("scheduled_for", "started_at", "created_at").orEmpty(),
                finishedAt = obj.str("finished_at", "completed_at").orEmpty(),
                summary = obj.str("summary", "output").orEmpty(),
                error = obj.str("error", "error_code").orEmpty(),
            )
        }

    fun parseTriggeredCronOccurrenceId(data: JsonElement?): String? =
        (data as? JsonObject)?.str("occurrence", "occurrence_id", "run_id")

    fun parseGoals(data: JsonElement?): List<GoalItem> =
        extractArray(data, "rows", "goals", "items").mapNotNull { obj ->
            val id = obj.str("id", "goal_id") ?: return@mapNotNull null
            GoalItem(
                id = id,
                title = obj.str("title", "name") ?: id,
                status = obj.str("status", "state") ?: "active",
                budgetMicros = obj.long("budget_micros") ?: 0L,
                activePlanRevision = obj.int("active_plan_revision") ?: 0,
                deadlineAt = obj.str("deadline_at", "deadline").orEmpty(),
                summary = obj.str("summary", "intent").orEmpty(),
            )
        }

    fun parseBroadcastItems(data: JsonElement?): List<BroadcastInboxItem> =
        extractArray(data, "rows", "items", "broadcasts").mapNotNull { obj ->
            val id = obj.str("id", "item_id") ?: return@mapNotNull null
            val rawContent = obj.str("content", "text", "message").orEmpty()
            BroadcastInboxItem(
                id = id,
                producer = obj.str("producer").orEmpty(),
                priority = obj.str("priority") ?: "info",
                destination = obj.str("destination", "destination_alias").orEmpty(),
                state = obj.str("state", "status") ?: "succeeded",
                text = extractBroadcastText(rawContent),
                tainted = obj.bool("tainted") ?: false,
                createdAt = obj.str("created_at", "delivered_at", "not_before").orEmpty(),
                age = obj.str("age").orEmpty(),
            )
        }

    fun extractBroadcastText(rawContent: String): String {
        val trimmed = rawContent.trim()
        if (trimmed.isEmpty()) return ""
        val parsed = runCatching { Json.parseToJsonElement(trimmed) }.getOrNull() ?: return trimmed
        return renderBroadcastElement(parsed).ifBlank { trimmed }
    }

    private fun renderBroadcastElement(element: JsonElement): String = when (element) {
        is JsonPrimitive -> element.contentOrNull.orEmpty().trim()
        is JsonObject -> {
            val direct = (element["text"] as? JsonPrimitive)?.contentOrNull?.trim()
            if (!direct.isNullOrEmpty()) {
                direct
            } else {
                val parts = element["items"] as? JsonArray
                if (parts != null) {
                    parts.mapNotNull { part ->
                        val partObj = part as? JsonObject ?: return@mapNotNull null
                        val inner = partObj["content"] ?: return@mapNotNull null
                        renderBroadcastElement(inner).takeIf { it.isNotBlank() }
                    }.joinToString("\n---\n")
                } else {
                    ""
                }
            }
        }
        else -> ""
    }

    fun parseMemoryEntries(data: JsonElement?): List<MemoryEntryItem> =
        extractArray(data, "rows", "entries", "memories", "results", "hits", "items").mapNotNull { obj ->
            val id = obj.str("id", "memory_id", "key") ?: return@mapNotNull null
            val source = obj.str("source", "session", "session_id", "agent", "origin").orEmpty()
            MemoryEntryItem(
                id = id,
                kind = obj.str("kind", "type", "category").orEmpty(),
                content = obj.str("content", "text", "summary", "value").orEmpty(),
                source = source,
                score = obj.str("score", "relevance").orEmpty(),
                createdAt = obj.str("created_at", "updated_at").orEmpty(),
            )
        }

    fun parseProfileFacts(data: JsonElement?): List<ProfileFactItem> {
        val raw = extractArray(data, "rows", "facts", "items", "entries", "candidates", "conflicts")
        val parsed = raw.mapNotNull { obj ->
            val id = obj.str("id", "fact_id", "key") ?: return@mapNotNull null
            val status = obj.str("status", "state").orEmpty()
            val conflictsWith = obj.str("conflicts_with").orEmpty()
            val conflict = conflictsWith.isNotBlank() ||
                (obj.bool("conflict", "has_conflict") ?: status.contains("conflict", ignoreCase = true))
            ProfileFactItem(
                id = id,
                key = obj.str("key", "attribute", "field") ?: id,
                value = obj.str("value", "content", "summary").orEmpty(),
                status = status.ifBlank { if (conflict) "conflict" else "candidate" },
                conflict = conflict,
                confidence = obj.str("confidence").orEmpty(),
                source = obj.str("source", "origin").orEmpty(),
                updatedAt = obj.str("updated_at", "created_at").orEmpty(),
            )
        }
        return parsed.sortedWith(compareByDescending<ProfileFactItem> { it.conflict }.thenBy { it.key.lowercase() })
    }

    fun parsePlugins(data: JsonElement?): List<PluginItem> =
        extractArray(data, "rows", "plugins", "items").mapNotNull { obj ->
            val id = obj.str("id", "plugin_id", "name") ?: return@mapNotNull null
            val name = obj.str("name", "id", "plugin_id") ?: id
            val status = obj.str("state", "status").orEmpty()
            PluginItem(
                id = id,
                name = name,
                version = obj.str("version").orEmpty(),
                approvedVersion = obj.str("approved_version").orEmpty(),
                digestPrefix = obj.str("digest_prefix", "digest").orEmpty(),
                status = status.ifBlank { "installed" },
                summary = obj.str("summary", "description").orEmpty(),
                pendingApproval = obj.bool("pending_approval", "needs_approval")
                    ?: status.equals("quarantined", ignoreCase = true) ||
                    status.contains("pending", ignoreCase = true) ||
                    status.contains("unapproved", ignoreCase = true) ||
                    status.equals("staged", ignoreCase = true),
                enabled = obj.bool("enabled") ?: status.equals("active", ignoreCase = true),
            )
        }

    fun parseMcpServers(data: JsonElement?): List<McpServerItem> =
        extractArray(data, "rows", "servers", "mcp_servers", "items").mapNotNull { obj ->
            val name = obj.str("server", "name", "id") ?: return@mapNotNull null
            val rawDigest = obj.str("digest_prefix", "digest", "manifest_digest", "trust_digest").orEmpty()
            val digestPrefix = if (rawDigest == "-") "" else if (rawDigest.length > 12) rawDigest.take(12) else rawDigest
            val toolsCount = obj.int("pinned_tool_count", "tool_count", "tools_count")
                ?: when (val toolsEl = obj["tools"]) {
                    is JsonArray -> toolsEl.size
                    is JsonPrimitive -> {
                        val raw = toolsEl.contentOrNull?.trim().orEmpty()
                        if (raw.isEmpty() || raw == "-") 0 else raw.split(',').count { it.isNotBlank() }
                    }
                    else -> 0
                }
            McpServerItem(
                name = name,
                transport = obj.str("transport", "kind", "protocol").orEmpty(),
                trustState = obj.str("trust_state", "trust", "state", "status") ?: "unknown",
                digestPrefix = digestPrefix,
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

    private fun JsonObject.long(vararg keys: String): Long? {
        for (k in keys) {
            val p = this[k] as? JsonPrimitive
            val v = p?.longOrNull ?: p?.intOrNull?.toLong()
            if (v != null) return v
        }
        return null
    }
}
