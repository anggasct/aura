package dev.aura.mobile.protocol

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.longOrNull

fun sanitizeUntrustedDisplay(text: String, maxChars: Int = 512): String {
    if (text.isEmpty() || maxChars <= 0) return ""
    val sb = StringBuilder(minOf(text.length, maxChars))
    for (ch in text) {
        if (sb.length >= maxChars) break
        val code = ch.code
        val isBidi = code in 0x202A..0x202E || code in 0x2066..0x2069 || code == 0x200E || code == 0x200F || code == 0x061C
        val isControl = (code in 0x0000..0x001F && ch != '\n' && ch != '\t') || code == 0x007F || code in 0x0080..0x009F
        if (isBidi || isControl) continue
        sb.append(if (ch == '\t') ' ' else ch)
    }
    return sb.toString().trim()
}

@Serializable
data class ReviewerPauseResult(
    val paused: Boolean = false,
    @SerialName("paused_at") val pausedAt: String = "",
)

@Serializable
data class ReviewerResumeChallengeResponse(
    @SerialName("device_id") val deviceId: String,
    val nonce: String,
    @SerialName("expires_at") val expiresAt: String = "",
)

@Serializable
data class ReviewerResumeRequest(
    @SerialName("unlock_proof") val unlockProof: UnlockProof,
)

@Serializable
data class ReviewerRuleUndoRequest(
    val reason: String = "",
)

@Serializable
data class ReviewerRuleUndoResult(
    @SerialName("rule_id") val ruleId: String,
    val enabled: Boolean = false,
    @SerialName("revoked_at") val revokedAt: String = "",
)

@Serializable
data class ReviewerStatusView(
    val enabled: Boolean = false,
    val paused: Boolean = false,
    @SerialName("paused_at") val pausedAt: String = "",
    @SerialName("active_rules") val activeRules: Int = 0,
    @SerialName("last_digest_at") val lastDigestAt: String = "",
    @SerialName("pool_spend_day_micros") val poolSpendDayMicros: Long = 0L,
    @SerialName("pool_cap_day_micros") val poolCapDayMicros: Long? = null,
)

@Serializable
data class ReviewerRuleSummary(
    val id: String,
    val name: String,
    val effect: String = "allow",
    val enabled: Boolean = true,
    val version: Int = 1,
    @SerialName("daily_hits") val dailyHits: Int = 0,
    @SerialName("updated_at") val updatedAt: String = "",
)

@Serializable
data class ReviewerRuleDetail(
    val id: String,
    val name: String,
    val description: String = "",
    val effect: String = "allow",
    val enabled: Boolean = true,
    val version: Int = 1,
    @SerialName("rule_sha256") val ruleSha256: String = "",
    val scope: JsonObject = JsonObject(emptyMap()),
    val limits: JsonObject = JsonObject(emptyMap()),
    val revisions: List<JsonObject> = emptyList(),
)

@Serializable
data class ReviewerSuggestionItem(
    val id: String,
    val status: String = "pending",
    @SerialName("draft_name") val draftName: String = "",
    @SerialName("evidence_count") val evidenceCount: Int = 0,
    @SerialName("created_at") val createdAt: String = "",
)

@Serializable
data class ReviewerDecisionItem(
    val id: String,
    @SerialName("tool_name") val toolName: String = "",
    val verdict: String = "",
    @SerialName("rule_id") val ruleId: String = "",
    @SerialName("effect_intent_id") val effectIntentId: String = "",
    @SerialName("fallback_reason") val fallbackReason: String = "",
    @SerialName("cost_micros") val costMicros: Long = 0L,
    @SerialName("created_at") val createdAt: String = "",
)

@Serializable
data class ReviewerDigestView(
    val empty: Boolean = true,
    @SerialName("total_count") val totalCount: Int = 0,
    val text: String = "",
)

@Serializable
data class SecurityStatusView(
    @SerialName("approval_mode") val approvalMode: String = "strict",
    @SerialName("approval_source") val approvalSource: String = "config",
    @SerialName("configured_approval_mode") val configuredApprovalMode: String = "strict",
    @SerialName("sandbox_mode") val sandboxMode: String = "enforce",
    @SerialName("sandbox_source") val sandboxSource: String = "config",
    @SerialName("configured_sandbox_mode") val configuredSandboxMode: String = "enforce",
    @SerialName("sandbox_expires_at") val sandboxExpiresAt: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
    @SerialName("updated_by") val updatedBy: String = "",
)

@Serializable
data class UsagePoolStatusView(
    val pool: String,
    @SerialName("day_used_micros") val dayUsedMicros: Long = 0L,
    @SerialName("daily_cap_micros") val dailyCapMicros: Long? = null,
    @SerialName("day_remaining_micros") val dayRemainingMicros: Long? = null,
    @SerialName("month_used_micros") val monthUsedMicros: Long = 0L,
    @SerialName("monthly_cap_micros") val monthlyCapMicros: Long? = null,
    @SerialName("month_remaining_micros") val monthRemainingMicros: Long? = null,
    @SerialName("active_reservations") val activeReservations: Int = 0,
) {
    val isDayUncapped: Boolean get() = dailyCapMicros == null || dailyCapMicros <= 0L
    val isMonthUncapped: Boolean get() = monthlyCapMicros == null || monthlyCapMicros <= 0L
}

@Serializable
data class UsageStatusView(
    val day: String = "",
    val month: String = "",
    val global: UsagePoolStatusView = UsagePoolStatusView(pool = "chat"),
    val pools: List<UsagePoolStatusView> = emptyList(),
)

@Serializable
data class UsageEntryItem(
    @SerialName("recorded_at") val recordedAt: String = "",
    @SerialName("reservation_id") val reservationId: String = "",
    val model: String = "",
    val input: Long = 0L,
    val output: Long = 0L,
    @SerialName("cost_micros") val costMicros: Long = 0L,
    val accounting: String = "",
)

@Serializable
data class PairedDevicePushStatus(
    val state: String = "off",
    val provider: String = "",
    @SerialName("checked_at") val checkedAt: String = "",
    @SerialName("check_result") val checkResult: String = "",
)

@Serializable
data class PairedDeviceItem(
    val id: String,
    val name: String = "",
    val platform: String = "",
    val via: String = "",
    val push: PairedDevicePushStatus? = null,
    val capabilities: List<String> = emptyList(),
    @SerialName("paired_at") val pairedAt: String = "",
    @SerialName("last_seen_at") val lastSeenAt: String = "",
    val status: String = "active",
)

@Serializable
data class FederationPeerItem(
    val id: String,
    val name: String = "",
    @SerialName("card_url") val cardUrl: String = "",
    @SerialName("card_digest") val cardDigest: String = "",
    val status: String = "quarantined",
)

@Serializable
data class FederationTaskItem(
    val id: String,
    val direction: String = "",
    @SerialName("persona_id") val personaId: String = "",
    val state: String = "",
    @SerialName("taint_source") val taintSource: String = "",
)

@Serializable
data class LimitationSummaryView(
    val window: String = "168h",
    val countsByStatus: Map<String, Int> = emptyMap(),
    val quarantinedTaintedCount: Int = 0,
)

@Serializable
data class LimitationItem(
    val id: String,
    val status: String = "open",
    val category: String = "",
    @SerialName("capability_group") val capabilityGroup: String = "",
    val severity: String = "medium",
    val count: Int = 0,
    val origin: String = "",
    val tainted: Boolean = false,
    val summary: String = "",
    @SerialName("eval_case_id") val evalCaseId: String = "",
    @SerialName("last_seen_at") val lastSeenAt: String = "",
)

@Serializable
data class LimitationDetailView(
    val id: String,
    val status: String = "open",
    val category: String = "",
    @SerialName("capability_group") val capabilityGroup: String = "",
    val severity: String = "medium",
    val count: Int = 0,
    val origin: String = "",
    val tainted: Boolean = false,
    val summary: String = "",
    val detail: String = "",
    @SerialName("triage_note") val triageNote: String = "",
    @SerialName("eval_case_id") val evalCaseId: String = "",
    val recentOccurrences: List<String> = emptyList(),
)

@Serializable
data class ImproveStatusView(
    val enabled: Boolean = false,
    val paused: Boolean = false,
    @SerialName("pause_reason") val pauseReason: String = "",
    val zones: Map<String, String> = emptyMap(),
    @SerialName("active_proposals") val activeProposals: Int = 0,
    @SerialName("awaiting_approval") val awaitingApproval: Int = 0,
    @SerialName("promoted_total") val promotedTotal: Int = 0,
    @SerialName("last_cycle_at") val lastCycleAt: String = "",
)

@Serializable
data class ImproveProposalItem(
    val id: String,
    val status: String = "",
    val zone: String = "",
    val kind: String = "",
    @SerialName("target_key") val targetKey: String = "",
    @SerialName("limitation_id") val limitationId: String = "",
    @SerialName("reviewer_verdict") val reviewerVerdict: String = "",
    @SerialName("requires_owner_approval") val requiresOwnerApproval: Boolean = false,
    @SerialName("cost_micros") val costMicros: Long = 0L,
    val title: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
)

@Serializable
data class ImproveProposalDetail(
    val id: String,
    val status: String = "",
    val zone: String = "",
    val kind: String = "",
    @SerialName("target_key") val targetKey: String = "",
    val title: String = "",
    val rationale: String = "",
    val reviewerVerdict: String = "",
    val reviewerRationale: String = "",
    val artifactPreview: String = "",
    val evalCompareSummary: String = "",
)

@Serializable
data class ImproveRunItem(
    val id: String,
    val kind: String = "",
    val outcome: String = "",
    @SerialName("proposals_created") val proposalsCreated: Int = 0,
    @SerialName("proposals_promoted") val proposalsPromoted: Int = 0,
    @SerialName("cost_micros") val costMicros: Long = 0L,
    val reason: String = "",
    @SerialName("created_at") val createdAt: String = "",
)

@Serializable
data class EvalCaseItem(
    val id: String,
    val slug: String = "",
    val status: String = "",
    val kind: String = "",
    @SerialName("capability_group") val capabilityGroup: String = "",
    @SerialName("agent_id") val agentId: String = "",
    @SerialName("limitation_id") val limitationId: String = "",
    val version: Int = 1,
    val tainted: Boolean = false,
    val title: String = "",
)

@Serializable
data class EvalRunItem(
    val id: String,
    val label: String = "",
    @SerialName("agent_id") val agentId: String = "",
    val mode: String = "",
    val status: String = "",
    @SerialName("cases_total") val casesTotal: Int = 0,
    @SerialName("cases_passed") val casesPassed: Int = 0,
    @SerialName("cases_failed") val casesFailed: Int = 0,
    @SerialName("mean_score") val meanScore: Double = 0.0,
    @SerialName("cost_micros") val costMicros: Long = 0L,
    @SerialName("created_at") val createdAt: String = "",
)

@Serializable
data class EvalCompareView(
    val verdict: String = "",
    @SerialName("baseline_id") val baselineId: String = "",
    @SerialName("candidate_id") val candidateId: String = "",
    @SerialName("mean_score_delta") val meanScoreDelta: Double = 0.0,
    val improved: Int = 0,
    val regressed: Int = 0,
    val unchanged: Int = 0,
)

@Serializable
data class SmartHomeStatusView(
    val online: Boolean = false,
    @SerialName("offline_since") val offlineSince: String = "",
    val reason: String = "",
    @SerialName("ha_version") val haVersion: String = "",
    val presence: String = "unknown",
    @SerialName("open_doors") val openDoors: List<String> = emptyList(),
    @SerialName("unlocked_locks") val unlockedLocks: List<String> = emptyList(),
    @SerialName("allowed_entities") val allowedEntities: Int = 0,
    @SerialName("active_rules") val activeRules: Int = 0,
)

@Serializable
data class SmartHomeEntityItem(
    @SerialName("entity_id") val entityId: String,
    @SerialName("friendly_name") val friendlyName: String = "",
    @SerialName("area_name") val areaName: String = "",
    val state: String = "",
    @SerialName("hazard_class") val hazardClass: String = "informational",
    @SerialName("hazard_floor") val hazardFloor: String = "informational",
    @SerialName("access_mode") val accessMode: String = "read_only",
    val status: String = "allowed",
    val online: Boolean = true,
) {
    val domain: String get() = entityId.substringBefore('.', "")
    val isHighHazard: Boolean
        get() = hazardClass == "security_critical" || hazardClass == "physical_irreversible"
}

@Serializable
data class SmartHomeOverriddenRule(
    val id: String = "",
    val name: String = "",
    @SerialName("paused_until") val pausedUntil: String = "",
)

@Serializable
data class SmartHomeActuateResult(
    @SerialName("entity_id") val entityId: String = "",
    val domain: String = "",
    val service: String = "",
    val state: String = "",
    @SerialName("overridden_rules") val overriddenRules: List<SmartHomeOverriddenRule> = emptyList(),
)

@Serializable
data class SmartHomeRuleItem(
    val id: String,
    val name: String = "",
    val priority: Int = 0,
    @SerialName("event_kind") val eventKind: String = "",
    @SerialName("action_kind") val actionKind: String = "noop",
    @SerialName("cooldown_seconds") val cooldownSeconds: Int = 0,
    val enabled: Boolean = true,
    @SerialName("fire_count") val fireCount: Long = 0L,
)

@Serializable
data class SmartHomeOverrideItem(
    @SerialName("entity_id") val entityId: String = "",
    val reason: String = "",
    @SerialName("override_until") val overrideUntil: String = "",
)

object GovernanceParsers {
    private val HAZARD_ORDER = listOf(
        "informational",
        "reversible_env",
        "security_critical",
        "physical_irreversible",
    )

    fun hazardRank(hazardClass: String): Int = HAZARD_ORDER.indexOf(hazardClass).let { if (it < 0) 0 else it }

    fun allowedHazardUpgrades(hazardFloor: String): List<String> {
        val floorIdx = hazardRank(hazardFloor)
        return HAZARD_ORDER.subList(floorIdx, HAZARD_ORDER.size)
    }

    fun isHazardAllowedForFloor(hazardFloor: String, candidate: String): Boolean =
        hazardRank(candidate) >= hazardRank(hazardFloor)

    fun isApprovalModeDowngrade(current: String, target: String): Boolean {
        val rank = mapOf("strict" to 2, "auto_safe" to 1, "bypass" to 0)
        return (rank[target] ?: 2) < (rank[current] ?: 2)
    }

    fun isSandboxModeDowngrade(current: String, target: String): Boolean =
        current == "enforce" && target == "none"

    fun formatMicrosUsd(micros: Long): String {
        val abs = if (micros < 0) -micros else micros
        val cents = (abs + 5_000L) / 10_000L
        val dollars = cents / 100L
        val remCents = cents % 100L
        val sign = if (micros < 0) "-" else ""
        return "$sign$$dollars.${remCents.toString().padStart(2, '0')}"
    }

    fun parseReviewerStatus(data: JsonElement?): ReviewerStatusView {
        val obj = data as? JsonObject ?: return ReviewerStatusView()
        return ReviewerStatusView(
            enabled = obj.bool("enabled"),
            paused = obj.bool("paused"),
            pausedAt = obj.str("paused_at"),
            activeRules = obj.int("active_rules"),
            lastDigestAt = obj.str("last_digest_at"),
            poolSpendDayMicros = obj.long("pool_spend_day_micros"),
            poolCapDayMicros = obj.longOrNull("pool_cap_day_micros"),
        )
    }

    fun parseReviewerRules(data: JsonElement?): List<ReviewerRuleSummary> {
        val rows = extractRows(data)
        return rows.mapNotNull { row ->
            val id = row.str("id").ifBlank { return@mapNotNull null }
            ReviewerRuleSummary(
                id = id,
                name = sanitizeUntrustedDisplay(row.str("name"), 140),
                effect = row.str("effect").ifBlank { "allow" },
                enabled = row.bool("enabled", true),
                version = row.int("version", 1),
                dailyHits = row.int("daily_hits"),
                updatedAt = row.str("updated_at"),
            )
        }
    }

    fun parseReviewerRuleDetail(data: JsonElement?): ReviewerRuleDetail? {
        val obj = data as? JsonObject ?: return null
        val id = obj.str("id").ifBlank { return null }
        val revisions = (obj["revisions"] as? JsonArray)?.mapNotNull { it as? JsonObject } ?: emptyList()
        return ReviewerRuleDetail(
            id = id,
            name = sanitizeUntrustedDisplay(obj.str("name"), 140),
            description = sanitizeUntrustedDisplay(obj.str("description"), 600),
            effect = obj.str("effect").ifBlank { "allow" },
            enabled = obj.bool("enabled", true),
            version = obj.int("version", 1),
            ruleSha256 = obj.str("rule_sha256"),
            scope = obj["scope"] as? JsonObject ?: JsonObject(emptyMap()),
            limits = obj["limits"] as? JsonObject ?: JsonObject(emptyMap()),
            revisions = revisions,
        )
    }

    fun parseReviewerSuggestions(data: JsonElement?): List<ReviewerSuggestionItem> {
        return extractRows(data).mapNotNull { row ->
            val id = row.str("id").ifBlank { return@mapNotNull null }
            ReviewerSuggestionItem(
                id = id,
                status = row.str("status").ifBlank { "pending" },
                draftName = sanitizeUntrustedDisplay(row.str("draft_name"), 140),
                evidenceCount = row.int("evidence_count"),
                createdAt = row.str("created_at"),
            )
        }
    }

    fun parseReviewerDecisions(data: JsonElement?): List<ReviewerDecisionItem> {
        return extractRows(data).mapNotNull { row ->
            val id = row.str("id").ifBlank { return@mapNotNull null }
            ReviewerDecisionItem(
                id = id,
                toolName = sanitizeUntrustedDisplay(row.str("tool_name"), 120),
                verdict = row.str("verdict"),
                ruleId = row.str("rule_id"),
                effectIntentId = row.str("effect_intent_id"),
                fallbackReason = sanitizeUntrustedDisplay(row.str("fallback_reason"), 200),
                costMicros = row.long("cost_micros"),
                createdAt = row.str("created_at"),
            )
        }
    }

    fun parseReviewerDigest(data: JsonElement?): ReviewerDigestView {
        val obj = data as? JsonObject ?: return ReviewerDigestView()
        return ReviewerDigestView(
            empty = obj.bool("empty", true),
            totalCount = obj.int("total_count"),
            text = sanitizeUntrustedDisplay(obj.str("text"), 4096),
        )
    }

    fun parseSecurityStatus(data: JsonElement?): SecurityStatusView {
        val obj = data as? JsonObject ?: return SecurityStatusView()
        return SecurityStatusView(
            approvalMode = obj.str("approval_mode").ifBlank { "strict" },
            approvalSource = obj.str("approval_source").ifBlank { "config" },
            configuredApprovalMode = obj.str("configured_approval_mode").ifBlank { "strict" },
            sandboxMode = obj.str("sandbox_mode").ifBlank { "enforce" },
            sandboxSource = obj.str("sandbox_source").ifBlank { "config" },
            configuredSandboxMode = obj.str("configured_sandbox_mode").ifBlank { "enforce" },
            sandboxExpiresAt = obj.str("sandbox_expires_at"),
            updatedAt = obj.str("updated_at"),
            updatedBy = obj.str("updated_by"),
        )
    }

    fun parseUsageStatus(data: JsonElement?): UsageStatusView {
        val obj = data as? JsonObject ?: return UsageStatusView()
        val global = parsePool("chat", obj)
        val poolsObj = obj["pools"] as? JsonObject
        val poolList = buildList {
            add(global)
            poolsObj?.entries?.sortedBy { it.key }?.forEach { (name, el) ->
                val pObj = el as? JsonObject ?: return@forEach
                add(parsePool(name, pObj))
            }
        }
        return UsageStatusView(
            day = obj.str("day"),
            month = obj.str("month"),
            global = global,
            pools = poolList,
        )
    }

    private fun parsePool(name: String, obj: JsonObject): UsagePoolStatusView = UsagePoolStatusView(
        pool = name,
        dayUsedMicros = obj.long("day_used_micros"),
        dailyCapMicros = obj.longOrNull("daily_cap_micros"),
        dayRemainingMicros = obj.longOrNull("day_remaining_micros"),
        monthUsedMicros = obj.long("month_used_micros"),
        monthlyCapMicros = obj.longOrNull("monthly_cap_micros"),
        monthRemainingMicros = obj.longOrNull("month_remaining_micros"),
        activeReservations = obj.int("active_reservations"),
    )

    fun parseUsageEntries(data: JsonElement?): List<UsageEntryItem> {
        return extractRows(data).map { row ->
            UsageEntryItem(
                recordedAt = row.str("recorded_at"),
                reservationId = row.str("reservation_id"),
                model = sanitizeUntrustedDisplay(row.str("model"), 120),
                input = row.long("input"),
                output = row.long("output"),
                costMicros = row.long("cost_micros"),
                accounting = row.str("accounting"),
            )
        }
    }

    fun parsePairedDevices(data: JsonElement?): List<PairedDeviceItem> {
        return extractRows(data).mapNotNull { row ->
            val id = row.str("id").ifBlank { return@mapNotNull null }
            val caps = when (val raw = row["capabilities"]) {
                is JsonArray -> raw.mapNotNull { it.jsonPrimitive.contentOrNull?.trim() }.filter { it.isNotEmpty() }
                is JsonPrimitive -> raw.contentOrNull.orEmpty().split(",").map { it.trim() }.filter { it.isNotEmpty() }
                else -> emptyList()
            }
            val pushObj = row["push"] as? JsonObject
            val pushStatus = pushObj?.let { p ->
                PairedDevicePushStatus(
                    state = p.str("state").ifBlank { "off" },
                    provider = p.str("provider"),
                    checkedAt = p.str("checked_at"),
                    checkResult = p.str("check_result"),
                )
            }
            PairedDeviceItem(
                id = id,
                name = sanitizeUntrustedDisplay(row.str("name"), 80),
                platform = row.str("platform"),
                via = row.str("via"),
                push = pushStatus,
                capabilities = caps,
                pairedAt = row.str("paired_at"),
                lastSeenAt = row.str("last_seen_at"),
                status = row.str("status").ifBlank { "active" },
            )
        }
    }

    fun parseFederationPeers(data: JsonElement?): List<FederationPeerItem> {
        return extractRows(data).mapNotNull { row ->
            val id = row.str("id").ifBlank { return@mapNotNull null }
            FederationPeerItem(
                id = id,
                name = sanitizeUntrustedDisplay(row.str("name"), 120),
                cardUrl = sanitizeUntrustedDisplay(row.str("card_url"), 256),
                cardDigest = row.str("card_digest"),
                status = row.str("status").ifBlank { "quarantined" },
            )
        }
    }

    fun parseFederationTasks(data: JsonElement?): List<FederationTaskItem> {
        return extractRows(data).mapNotNull { row ->
            val id = row.str("id").ifBlank { return@mapNotNull null }
            FederationTaskItem(
                id = id,
                direction = row.str("direction"),
                personaId = sanitizeUntrustedDisplay(row.str("persona_id"), 64),
                state = row.str("state"),
                taintSource = sanitizeUntrustedDisplay(row.str("taint_source"), 120),
            )
        }
    }

    fun parseLimitationSummary(data: JsonElement?): LimitationSummaryView {
        val obj = data as? JsonObject ?: return LimitationSummaryView()
        val counts = (obj["counts_by_status"] as? JsonObject)?.entries?.associate { (k, v) ->
            k to (v.jsonPrimitive.intOrNull ?: 0)
        } ?: emptyMap()
        return LimitationSummaryView(
            window = obj.str("window").ifBlank { "168h" },
            countsByStatus = counts,
            quarantinedTaintedCount = obj.int("quarantined_tainted_count"),
        )
    }

    fun parseLimitations(data: JsonElement?): List<LimitationItem> {
        return extractRows(data).mapNotNull { row ->
            val id = row.str("id").ifBlank { return@mapNotNull null }
            LimitationItem(
                id = id,
                status = row.str("status").ifBlank { "open" },
                category = row.str("category"),
                capabilityGroup = sanitizeUntrustedDisplay(row.str("capability_group"), 64),
                severity = row.str("severity").ifBlank { "medium" },
                count = row.int("count"),
                origin = row.str("origin"),
                tainted = row.bool("tainted"),
                summary = sanitizeUntrustedDisplay(row.str("summary"), 240),
                evalCaseId = row.str("eval_case_id"),
                lastSeenAt = row.str("last_seen_at"),
            )
        }
    }

    fun parseLimitationDetail(data: JsonElement?): LimitationDetailView? {
        val obj = data as? JsonObject ?: return null
        val id = obj.str("id").ifBlank { return null }
        val occurrences = (obj["recent_occurrences"] as? JsonArray)?.map {
            sanitizeUntrustedDisplay(it.toString(), 240)
        } ?: emptyList()
        return LimitationDetailView(
            id = id,
            status = obj.str("status").ifBlank { "open" },
            category = obj.str("category"),
            capabilityGroup = sanitizeUntrustedDisplay(obj.str("capability_group"), 64),
            severity = obj.str("severity").ifBlank { "medium" },
            count = obj.int("count"),
            origin = obj.str("origin"),
            tainted = obj.bool("tainted"),
            summary = sanitizeUntrustedDisplay(obj.str("summary"), 240),
            detail = sanitizeUntrustedDisplay(obj.str("detail"), 1024),
            triageNote = sanitizeUntrustedDisplay(obj.str("triage_note"), 512),
            evalCaseId = obj.str("eval_case_id"),
            recentOccurrences = occurrences,
        )
    }

    fun parseImproveStatus(data: JsonElement?): ImproveStatusView {
        val obj = data as? JsonObject ?: return ImproveStatusView()
        val zones = (obj["zones"] as? JsonObject)?.entries?.associate { (k, v) ->
            k to (v.jsonPrimitive.contentOrNull ?: "off")
        } ?: emptyMap()
        return ImproveStatusView(
            enabled = obj.bool("enabled"),
            paused = obj.bool("paused"),
            pauseReason = sanitizeUntrustedDisplay(obj.str("pause_reason"), 200),
            zones = zones,
            activeProposals = obj.int("active_proposals"),
            awaitingApproval = obj.int("awaiting_approval"),
            promotedTotal = obj.int("promoted_total"),
            lastCycleAt = obj.str("last_cycle_at"),
        )
    }

    fun parseImproveProposals(data: JsonElement?): List<ImproveProposalItem> {
        return extractRows(data).mapNotNull { row ->
            val id = row.str("id").ifBlank { return@mapNotNull null }
            ImproveProposalItem(
                id = id,
                status = row.str("status"),
                zone = row.str("zone"),
                kind = row.str("kind"),
                targetKey = sanitizeUntrustedDisplay(row.str("target_key"), 120),
                limitationId = row.str("limitation_id"),
                reviewerVerdict = row.str("reviewer_verdict"),
                requiresOwnerApproval = row.bool("requires_owner_approval"),
                costMicros = row.long("cost_micros"),
                title = sanitizeUntrustedDisplay(row.str("title"), 200),
                updatedAt = row.str("updated_at"),
            )
        }
    }

    fun parseImproveProposalDetail(data: JsonElement?): ImproveProposalDetail? {
        val obj = data as? JsonObject ?: return null
        val id = obj.str("id").ifBlank { return null }
        val artifact = obj["artifact"]?.toString()?.let { sanitizeUntrustedDisplay(it, 2048) } ?: ""
        val evalCompare = obj["eval_compare"]?.toString()?.let { sanitizeUntrustedDisplay(it, 512) } ?: ""
        return ImproveProposalDetail(
            id = id,
            status = obj.str("status"),
            zone = obj.str("zone"),
            kind = obj.str("kind"),
            targetKey = sanitizeUntrustedDisplay(obj.str("target_key"), 120),
            title = sanitizeUntrustedDisplay(obj.str("title"), 200),
            rationale = sanitizeUntrustedDisplay(obj.str("rationale"), 1024),
            reviewerVerdict = obj.str("reviewer_verdict"),
            reviewerRationale = sanitizeUntrustedDisplay(obj.str("reviewer_rationale"), 512),
            artifactPreview = artifact,
            evalCompareSummary = evalCompare,
        )
    }

    fun parseImproveRuns(data: JsonElement?): List<ImproveRunItem> {
        return extractRows(data).mapNotNull { row ->
            val id = row.str("id").ifBlank { return@mapNotNull null }
            ImproveRunItem(
                id = id,
                kind = row.str("kind"),
                outcome = row.str("outcome"),
                proposalsCreated = row.int("proposals_created"),
                proposalsPromoted = row.int("proposals_promoted"),
                costMicros = row.long("cost_micros"),
                reason = sanitizeUntrustedDisplay(row.str("reason"), 200),
                createdAt = row.str("created_at"),
            )
        }
    }

    fun parseEvalCases(data: JsonElement?): List<EvalCaseItem> {
        return extractRows(data).mapNotNull { row ->
            val id = row.str("id").ifBlank { return@mapNotNull null }
            EvalCaseItem(
                id = id,
                slug = sanitizeUntrustedDisplay(row.str("slug"), 64),
                status = row.str("status"),
                kind = row.str("kind"),
                capabilityGroup = sanitizeUntrustedDisplay(row.str("capability_group"), 64),
                agentId = sanitizeUntrustedDisplay(row.str("agent_id"), 64),
                limitationId = row.str("limitation_id"),
                version = row.int("version", 1),
                tainted = row.bool("tainted"),
                title = sanitizeUntrustedDisplay(row.str("title"), 160),
            )
        }
    }

    fun parseEvalRuns(data: JsonElement?): List<EvalRunItem> {
        return extractRows(data).mapNotNull { row ->
            val id = row.str("id").ifBlank { return@mapNotNull null }
            EvalRunItem(
                id = id,
                label = sanitizeUntrustedDisplay(row.str("label"), 128),
                agentId = sanitizeUntrustedDisplay(row.str("agent_id"), 64),
                mode = row.str("mode"),
                status = row.str("status"),
                casesTotal = row.int("cases_total"),
                casesPassed = row.int("cases_passed"),
                casesFailed = row.int("cases_failed"),
                meanScore = row["mean_score"]?.jsonPrimitive?.doubleOrNull ?: 0.0,
                costMicros = row.long("cost_micros"),
                createdAt = row.str("created_at"),
            )
        }
    }

    fun parseEvalCompare(data: JsonElement?): EvalCompareView? {
        val obj = data as? JsonObject ?: return null
        return EvalCompareView(
            verdict = obj.str("verdict"),
            baselineId = obj.str("baseline_id"),
            candidateId = obj.str("candidate_id"),
            meanScoreDelta = obj["mean_score_delta"]?.jsonPrimitive?.doubleOrNull ?: 0.0,
            improved = (obj["improved"] as? JsonArray)?.size ?: obj.int("improved"),
            regressed = (obj["regressed"] as? JsonArray)?.size ?: obj.int("regressed"),
            unchanged = (obj["unchanged"] as? JsonArray)?.size ?: obj.int("unchanged"),
        )
    }

    fun parseSmartHomeStatus(data: JsonElement?): SmartHomeStatusView {
        val obj = data as? JsonObject ?: return SmartHomeStatusView()
        return SmartHomeStatusView(
            online = obj.bool("online"),
            offlineSince = obj.str("offline_since"),
            reason = sanitizeUntrustedDisplay(obj.str("reason"), 200),
            haVersion = sanitizeUntrustedDisplay(obj.str("ha_version"), 64),
            presence = obj.str("presence").ifBlank { "unknown" },
            openDoors = (obj["open_doors"] as? JsonArray)?.mapNotNull { it.jsonPrimitive.contentOrNull } ?: emptyList(),
            unlockedLocks = (obj["unlocked_locks"] as? JsonArray)?.mapNotNull { it.jsonPrimitive.contentOrNull } ?: emptyList(),
            allowedEntities = obj.int("allowed_entities"),
            activeRules = obj.int("active_rules"),
        )
    }

    fun parseSmartHomeEntities(data: JsonElement?): List<SmartHomeEntityItem> {
        return extractRows(data).mapNotNull { row ->
            val entityId = row.str("entity_id").ifBlank { return@mapNotNull null }
            SmartHomeEntityItem(
                entityId = entityId,
                friendlyName = sanitizeUntrustedDisplay(row.str("friendly_name").ifBlank { entityId }, 120),
                areaName = sanitizeUntrustedDisplay(row.str("area_name").ifBlank { "Other" }, 80),
                state = sanitizeUntrustedDisplay(row.str("state"), 80),
                hazardClass = row.str("hazard_class").ifBlank { "informational" },
                hazardFloor = row.str("hazard_floor").ifBlank { row.str("hazard_class").ifBlank { "informational" } },
                accessMode = row.str("access_mode").ifBlank { "read_only" },
                status = row.str("status").ifBlank { "allowed" },
                online = row.bool("online", true),
            )
        }
    }

    fun parseSmartHomeActuateResult(data: JsonElement?): SmartHomeActuateResult {
        val obj = data as? JsonObject ?: return SmartHomeActuateResult()
        val overrides = (obj["overridden_rules"] as? JsonArray)?.mapNotNull { el ->
            val o = el as? JsonObject ?: return@mapNotNull null
            SmartHomeOverriddenRule(
                id = o.str("id"),
                name = sanitizeUntrustedDisplay(o.str("name"), 120),
                pausedUntil = o.str("paused_until"),
            )
        } ?: emptyList()
        return SmartHomeActuateResult(
            entityId = obj.str("entity_id"),
            domain = obj.str("domain"),
            service = obj.str("service"),
            state = sanitizeUntrustedDisplay(obj.str("state"), 80),
            overriddenRules = overrides,
        )
    }

    fun parseSmartHomeRules(data: JsonElement?): Pair<List<SmartHomeRuleItem>, List<SmartHomeOverrideItem>> {
        val obj = data as? JsonObject ?: return emptyList<SmartHomeRuleItem>() to emptyList()
        val rules = (obj["rules"] as? JsonArray)?.mapNotNull { el ->
            val r = el as? JsonObject ?: return@mapNotNull null
            val id = r.str("id").ifBlank { return@mapNotNull null }
            SmartHomeRuleItem(
                id = id,
                name = sanitizeUntrustedDisplay(r.str("name"), 120),
                priority = r.int("priority"),
                eventKind = r.str("event_kind"),
                actionKind = r.str("action_kind").ifBlank { "noop" },
                cooldownSeconds = r.int("cooldown_seconds"),
                enabled = r.bool("enabled", true),
                fireCount = r.long("fire_count"),
            )
        } ?: emptyList()
        val overrides = (obj["overrides"] as? JsonArray)?.mapNotNull { el ->
            val o = el as? JsonObject ?: return@mapNotNull null
            SmartHomeOverrideItem(
                entityId = o.str("entity_id"),
                reason = sanitizeUntrustedDisplay(o.str("reason"), 160),
                overrideUntil = o.str("override_until"),
            )
        } ?: emptyList()
        return rules to overrides
    }

    private fun extractRows(data: JsonElement?): List<JsonObject> = when (data) {
        is JsonArray -> data.mapNotNull { it as? JsonObject }
        is JsonObject -> {
            val arr = (data["rows"] ?: data["items"] ?: data["entries"]) as? JsonArray
            arr?.mapNotNull { it as? JsonObject } ?: emptyList()
        }
        else -> emptyList()
    }

    private fun JsonObject.str(key: String): String =
        (this[key] as? JsonPrimitive)?.contentOrNull.orEmpty()

    private fun JsonObject.bool(key: String, default: Boolean = false): Boolean =
        (this[key] as? JsonPrimitive)?.booleanOrNull ?: default

    private fun JsonObject.int(key: String, default: Int = 0): Int =
        (this[key] as? JsonPrimitive)?.intOrNull ?: default

    private fun JsonObject.long(key: String, default: Long = 0L): Long =
        (this[key] as? JsonPrimitive)?.longOrNull ?: default

    private fun JsonObject.longOrNull(key: String): Long? =
        (this[key] as? JsonPrimitive)?.longOrNull
}
