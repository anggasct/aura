package dev.aura.mobile.protocol

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

@Serializable
data class SessionTeamCounts(
    val working: Int = 0,
    @SerialName("needs_you") val needsYou: Int = 0,
)

@Serializable
data class SendMessageAboutPayload(
    @SerialName("inbox_update") val inboxUpdate: String? = null,
    val automation: String? = null,
)

@Serializable
data class InboxQuestionOption(
    val label: String = "",
    val description: String = "",
)

@Serializable
data class InboxQuestionStep(
    val id: String = "",
    val header: String = "",
    val prompt: String = "",
    val options: List<InboxQuestionOption> = emptyList(),
    @SerialName("multi_select") val multiSelect: Boolean = false,
    @SerialName("allow_free_text") val allowFreeText: Boolean = false,
    @SerialName("recommended_index") val recommendedIndex: Int? = null,
)

@Serializable
data class InboxQuestionDetail(
    val kind: String = "",
    @SerialName("token_id") val tokenId: String = "",
    val prompt: String = "",
    val questions: List<InboxQuestionStep> = emptyList(),
    val role: String = "",
    @SerialName("delegation_id") val delegationId: String = "",
    @SerialName("group_id") val groupId: String = "",
    val answer: String = "",
    @SerialName("timed_out") val timedOut: Boolean = false,
    @SerialName("delivery_status") val deliveryStatus: String = "",
)

@Serializable
data class InboxVisitorDetail(
    @SerialName("session_id") val sessionId: String = "",
    val channel: String = "",
    val account: String = "",
    @SerialName("principal_id") val principalId: String = "",
    val reason: String = "",
    @SerialName("reply_channel_id") val replyChannelId: String = "",
    @SerialName("reply_thread_id") val replyThreadId: String = "",
)

@Serializable
data class InboxTeamLimitDetail(
    @SerialName("group_id") val groupId: String = "",
    val title: String = "",
    val goal: String = "",
    @SerialName("spent_micros") val spentMicros: Long = 0L,
    @SerialName("budget_micros") val budgetMicros: Long = 0L,
    val reason: String = "",
    @SerialName("extend_prompt") val extendPrompt: String = "",
    @SerialName("spent_usd") val spentUsd: Double = 0.0,
    @SerialName("cap_usd") val capUsd: Double = 0.0,
)

@Serializable
data class InboxWorkflowDetail(
    @SerialName("proposal_id") val proposalId: String = "",
    @SerialName("run_id") val runId: String = "",
    @SerialName("step_id") val stepId: String = "",
    @SerialName("definition_id") val definitionId: String = "",
    val version: Int = 0,
    val name: String = "",
    @SerialName("plan_text") val planText: String = "",
    val goal: String = "",
)

@Serializable
data class InboxGoalDetail(
    @SerialName("goal_id") val goalId: String = "",
    @SerialName("plan_revision") val planRevision: Int = 0,
    @SerialName("plan_digest") val planDigest: String = "",
    val status: String = "",
    val summary: String = "",
    @SerialName("pause_reason") val pauseReason: String = "",
    @SerialName("budget_micros") val budgetMicros: Long = 0L,
)

@Serializable
data class InboxImprovementDetail(
    @SerialName("proposal_id") val proposalId: String = "",
    val kind: String = "",
    val zone: String = "",
    @SerialName("target_key") val targetKey: String = "",
    val rationale: String = "",
    @SerialName("approval_token") val approvalToken: String = "",
)

@Serializable
data class InboxPurchaseDetail(
    val merchant: String = "",
    val amount: String = "",
    val currency: String = "",
    val summary: String = "",
    val destination: String = "",
)

@Serializable
data class InboxDeviceDetail(
    @SerialName("device_id") val deviceId: String = "",
    @SerialName("device_name") val deviceName: String = "",
    @SerialName("device_class") val deviceClass: String = "",
    val channel: String = "",
    @SerialName("principal_id") val principalId: String = "",
    @SerialName("match_number") val matchNumber: String = "",
    val abilities: List<String> = emptyList(),
    @SerialName("code_required") val codeRequired: Boolean = false,
)

@Serializable
data class InboxUnsureDetail(
    @SerialName("intent_id") val intentId: String = "",
    @SerialName("tool_name") val toolName: String = "",
    val target: String = "",
    val state: String = "",
    val resolution: String = "",
    val reason: String = "",
    @SerialName("stuck_since") val stuckSince: String? = null,
)

@Serializable
data class InboxAutomationDetail(
    @SerialName("job_id") val jobId: String = "",
    val name: String = "",
    val prompt: String = "",
    @SerialName("workflow_id") val workflowId: String = "",
    @SerialName("consecutive_failures") val consecutiveFailures: Int = 0,
    @SerialName("last_error") val lastError: String = "",
    @SerialName("last_run_at") val lastRunAt: String? = null,
)

@Serializable
data class InboxMeetingExpiringDetail(
    @SerialName("meeting_id") val meetingId: String = "",
    val title: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
    val confidential: Boolean = false,
)

@Serializable
data class InboxUpdateDetail(
    val kind: String = "",
    val ref: String = "",
    val text: String = "",
    val private: Boolean = false,
    @SerialName("seen_at") val seenAt: String? = null,
    val unseen: Boolean = false,
)

@Serializable
data class InboxReviewerSummary(
    val signal: String = "",
    val summary: String = "",
    @SerialName("matched_rule_ids") val matchedRuleIds: List<String> = emptyList(),
    val flagged: Boolean = false,
)

@Serializable
data class InboxRewindInfo(
    @SerialName("session_id") val sessionId: String = "",
    @SerialName("turn_id") val turnId: String = "",
    @SerialName("checkpoint_id") val checkpointId: String = "",
    @SerialName("event_sequence") val eventSequence: Long = 0L,
    @SerialName("workspace_root") val workspaceRoot: String = "",
    val label: String = "",
    @SerialName("created_at") val createdAt: String = "",
)

@Serializable
data class InboxTechnicalDetails(
    @SerialName("token_id") val tokenId: String = "",
    @SerialName("tool_name") val toolName: String = "",
    @SerialName("effect_id") val effectId: String = "",
    val digest: String = "",
    @SerialName("preview_digest") val previewDigest: String = "",
    @SerialName("session_id") val sessionId: String = "",
    @SerialName("turn_id") val turnId: String = "",
    @SerialName("checkpoint_id") val checkpointId: String = "",
    val producer: String = "",
    val extra: String = "",
)

@Serializable
data class InboxItem(
    val id: String = "",
    val kind: String = "",
    val group: String = "",
    val status: String = "",
    val title: String = "",
    val subtitle: String = "",
    val summary: String = "",
    val why: String = "",
    val risk: String = "",
    val impact: String = "",
    val note: String = "",
    @SerialName("preview_lines") val previewLines: List<String> = emptyList(),
    @SerialName("outside_content") val outsideContent: Boolean = false,
    @SerialName("outside_label") val outsideLabel: String = "",
    @SerialName("full_view_required") val fullViewRequired: Boolean = false,
    @SerialName("unlock_required") val unlockRequired: Boolean = false,
    @SerialName("can_allow_standing") val canAllowStanding: Boolean = false,
    @SerialName("rule_label") val ruleLabel: String = "",
    @SerialName("standing_rule_kind") val standingRuleKind: String = "",
    @SerialName("actor_name") val actorName: String = "",
    @SerialName("project_id") val projectId: String = "",
    @SerialName("project_name") val projectName: String = "",
    @SerialName("session_id") val sessionId: String = "",
    @SerialName("session_title") val sessionTitle: String = "",
    @SerialName("session_missing") val sessionMissing: Boolean = false,
    @SerialName("turn_id") val turnId: String = "",
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("expires_at") val expiresAt: String? = null,
    @SerialName("decided_at") val decidedAt: String? = null,
    @SerialName("decided_by_device") val decidedByDevice: String = "",
    @SerialName("token_id") val tokenId: String = "",
    @SerialName("preview_digest") val previewDigest: String = "",
    @SerialName("request_digest") val requestDigest: String = "",
    val question: InboxQuestionDetail? = null,
    val visitor: InboxVisitorDetail? = null,
    @SerialName("team_limit") val teamLimit: InboxTeamLimitDetail? = null,
    val workflow: InboxWorkflowDetail? = null,
    val goal: InboxGoalDetail? = null,
    val improvement: InboxImprovementDetail? = null,
    val purchase: InboxPurchaseDetail? = null,
    val device: InboxDeviceDetail? = null,
    val unsure: InboxUnsureDetail? = null,
    val automation: InboxAutomationDetail? = null,
    @SerialName("meeting_expiring") val meetingExpiring: InboxMeetingExpiringDetail? = null,
    val update: InboxUpdateDetail? = null,
    val reviewer: InboxReviewerSummary? = null,
    val rewind: InboxRewindInfo? = null,
    val technical: InboxTechnicalDetails? = null,
    @SerialName("full_arguments") val fullArguments: String? = null,
) {
    val stableKey: String
        get() = "$kind:$id"
}

@Serializable
data class InboxStandingRule(
    val id: String = "",
    val kind: String = "",
    val rule: String = "",
    val scope: String = "",
    val label: String = "",
    @SerialName("project_id") val projectId: String = "",
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("expires_at") val expiresAt: String? = null,
    val revocable: Boolean = false,
    @SerialName("tool_name") val toolName: String = "",
    val pattern: String = "",
    @SerialName("grant_key_id") val grantKeyId: String = "",
)

@Serializable
data class InboxDoneSummary(
    @SerialName("standing_rules") val standingRules: List<InboxStandingRule> = emptyList(),
    @SerialName("reviewer_decisions_30d") val reviewerDecisions30d: Int = 0,
)

@Serializable
data class InboxListResponse(
    val view: String = "",
    val needs: Int = 0,
    @SerialName("updates_unseen") val updatesUnseen: Int = 0,
    val items: List<InboxItem> = emptyList(),
    @SerialName("next_cursor") val nextCursor: String? = null,
    val unavailable: List<String> = emptyList(),
    @SerialName("done_summary") val doneSummary: InboxDoneSummary? = null,
)

@Serializable
data class InboxItemResponse(
    val item: InboxItem? = null,
    val settled: Boolean = false,
)

@Serializable
data class InboxSeenRequest(
    val ids: List<String>? = null,
    @SerialName("all_before") val allBefore: String? = null,
)

@Serializable
data class InboxChangedPayload(
    val needs: Int = 0,
    @SerialName("updates_unseen") val updatesUnseen: Int = 0,
)

@Serializable
data class InboxEffectChallengeRequest(
    val outcome: String? = null,
    val succeeded: Boolean? = null,
)

@Serializable
data class InboxEffectChallengeResponse(
    val nonce: String = "",
    @SerialName("operation_id") val operationId: String = "",
    @SerialName("device_id") val deviceId: String = "",
    @SerialName("request_digest") val requestDigest: String = "",
    @SerialName("preview_digest") val previewDigest: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
)

@Serializable
data class InboxEffectMarkRequest(
    val outcome: String? = null,
    val succeeded: Boolean? = null,
    @SerialName("request_digest") val requestDigest: String? = null,
    @SerialName("preview_digest") val previewDigest: String? = null,
    @SerialName("unlock_proof") val unlockProof: UnlockProof? = null,
)

@Serializable
data class InboxEffectMarkResponse(
    val resolved: Boolean = false,
    @SerialName("intent_id") val intentId: String = "",
    val state: String = "",
    val succeeded: Boolean = false,
    val reason: String = "",
)

@Serializable
data class InboxReviewerDecisionItem(
    val id: String = "",
    @SerialName("tool_name") val toolName: String = "",
    val verdict: String = "",
    @SerialName("created_at") val createdAt: String = "",
    val summary: String = "",
)

@Serializable
data class InboxCachedSnapshot(
    val items: List<InboxItem> = emptyList(),
    val needs: Int = 0,
    val updatesUnseen: Int = 0,
    val doneSummary: InboxDoneSummary? = null,
    val updatedAtMs: Long = 0L,
)

object InboxParsers {
    fun parseReviewerDecisions(data: JsonElement?): List<InboxReviewerDecisionItem> {
        val obj = data as? JsonObject ?: return emptyList()
        val rows = obj["rows"] as? JsonArray ?: return emptyList()
        return rows.mapNotNull { el ->
            val row = el as? JsonObject ?: return@mapNotNull null
            InboxReviewerDecisionItem(
                id = (row["id"] as? JsonPrimitive)?.contentOrNull.orEmpty(),
                toolName = (row["tool_name"] as? JsonPrimitive)?.contentOrNull.orEmpty(),
                verdict = (row["verdict"] as? JsonPrimitive)?.contentOrNull.orEmpty(),
                createdAt = (row["created_at"] as? JsonPrimitive)?.contentOrNull.orEmpty(),
                summary = (row["summary"] as? JsonPrimitive)?.contentOrNull
                    ?: (row["rationale"] as? JsonPrimitive)?.contentOrNull.orEmpty(),
            )
        }
    }

    fun parseWorkspaceDiff(data: JsonElement?): Triple<List<String>, List<String>, List<String>> {
        val obj = data as? JsonObject ?: return Triple(emptyList(), emptyList(), emptyList())
        val diff = obj["workspace_diff"] as? JsonObject ?: return Triple(emptyList(), emptyList(), emptyList())
        fun strList(key: String): List<String> = (diff[key] as? JsonArray)
            ?.mapNotNull { (it as? JsonPrimitive)?.contentOrNull?.trim()?.takeIf { s -> s.isNotEmpty() } }
            .orEmpty()
        return Triple(strList("added"), strList("modified"), strList("deleted"))
    }

    fun parseRewindDiffStat(data: JsonElement?): String {
        val obj = data as? JsonObject ?: return ""
        val diff = obj["workspace_diff"] as? JsonObject ?: return ""
        return (diff["diff_stat"] as? JsonPrimitive)?.contentOrNull.orEmpty()
    }
}
