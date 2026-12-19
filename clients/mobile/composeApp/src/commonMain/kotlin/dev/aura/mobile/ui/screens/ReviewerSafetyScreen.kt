package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.GovernanceParsers
import dev.aura.mobile.protocol.ReviewerDecisionItem
import dev.aura.mobile.protocol.ReviewerDigestView
import dev.aura.mobile.protocol.ReviewerRuleDetail
import dev.aura.mobile.protocol.ReviewerRuleSummary
import dev.aura.mobile.protocol.ReviewerSuggestionItem
import dev.aura.mobile.protocol.SecurityStatusView
import dev.aura.mobile.protocol.UsageEntryItem
import dev.aura.mobile.protocol.UsagePoolStatusView
import dev.aura.mobile.protocol.UsageStatusView
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ReviewerSafetyState
import dev.aura.mobile.ui.state.ReviewerSafetyTab
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Composable
fun ReviewerSafetyScreen(
    state: ReviewerSafetyState,
    onBack: () -> Unit,
    onRefresh: () -> Unit,
    onSelectTab: (ReviewerSafetyTab) -> Unit,
    onPauseReviewer: () -> Unit,
    onResumeReviewer: () -> Unit,
    onFilterRuleEffect: (String) -> Unit,
    onToggleRuleEnabledOnly: (Boolean) -> Unit,
    onInspectRule: (String) -> Unit,
    onDismissRuleDetail: () -> Unit,
    onUndoRule: (String) -> Unit,
    onDeleteRule: (String) -> Unit,
    onAcceptSuggestion: (ReviewerSuggestionItem) -> Unit,
    onDismissSuggestion: (String) -> Unit,
    onSendDigestNow: () -> Unit,
    onRequestApprovalMode: (String) -> Unit,
    onRequestSandboxMode: (String) -> Unit,
    onConfirmSecurityDowngrade: () -> Unit,
    onDismissSecurityDowngrade: () -> Unit,
    onResetSecurityModes: () -> Unit,
    onToggleUsageEntries: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val tabs = if (state.reviewerAvailable && state.status.enabled) {
        ReviewerSafetyTab.entries
    } else {
        listOf(ReviewerSafetyTab.SECURITY_BUDGET)
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 8.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                IconButton(onClick = onBack, modifier = Modifier.size(48.dp)) {
                    Icon(AuraIcons.ChevronLeft, contentDescription = "Back", tint = c.ink, modifier = Modifier.size(22.dp))
                }
                Text(
                    text = "Reviewer & Safety",
                    style = MaterialTheme.typography.titleMedium,
                    color = c.ink,
                )
            }
            IconButton(onClick = onRefresh, modifier = Modifier.size(48.dp)) {
                Icon(AuraIcons.Retry, contentDescription = "Refresh", tint = c.ink2, modifier = Modifier.size(18.dp))
            }
        }

        if (state.reviewerAvailable && state.status.enabled) {
            val paused = state.status.paused
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 6.dp)
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(if (paused) c.warnBg else c.surface)
                    .border(
                        1.dp,
                        if (paused) c.warn.copy(alpha = 0.5f) else c.hairline,
                        RoundedCornerShape(AuraRadius.Lg),
                    )
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        Text(
                            text = if (paused) "Action Reviewer Paused" else "Action Reviewer Active",
                            style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                            color = c.ink,
                        )
                        val spendLabel = buildString {
                            append("${state.status.activeRules} active rules")
                            append(" · ")
                            append(GovernanceParsers.formatMicrosUsd(state.status.poolSpendDayMicros))
                            val cap = state.status.poolCapDayMicros
                            if (cap != null && cap > 0L) {
                                append(" / ${GovernanceParsers.formatMicrosUsd(cap)}")
                            } else {
                                append(" / Uncapped")
                            }
                        }
                        Text(
                            text = spendLabel,
                            fontFamily = mono,
                            fontSize = 11.sp,
                            color = c.ink2,
                        )
                    }
                    StatusChip(
                        text = if (paused) "Paused" else "Active",
                        fg = if (paused) c.warn else c.ok,
                        bg = if (paused) c.surface else c.surface2,
                    )
                }

                if (paused) {
                    HubActionButton(
                        label = if (state.busyAction == "resume") "Verifying Biometrics…" else "Resume Reviewer (Biometric)",
                        primary = true,
                        enabled = state.busyAction == null,
                        onClick = onResumeReviewer,
                        modifier = Modifier.fillMaxWidth(),
                    )
                } else {
                    HubActionButton(
                        label = if (state.busyAction == "pause") "Pausing…" else "Pause Reviewer",
                        destructive = true,
                        enabled = state.busyAction == null,
                        onClick = onPauseReviewer,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }
        }

        if (tabs.size > 1) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .padding(horizontal = 16.dp, vertical = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                for (tab in tabs) {
                    val selected = tab == state.activeTab
                    Row(
                        modifier = Modifier
                            .heightIn(min = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(if (selected) c.primaryBg else c.surface)
                            .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(AuraRadius.Md))
                            .clickable(role = Role.Tab) { onSelectTab(tab) }
                            .padding(horizontal = 14.dp, vertical = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(
                            text = tab.label,
                            style = MaterialTheme.typography.labelLarge.copy(
                                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                            ),
                            color = if (selected) c.primaryFg else c.ink2,
                        )
                    }
                }
            }
        }

        HorizontalDivider(color = c.hairline)

        if (!state.error.isNullOrBlank()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 10.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .border(1.dp, c.danger.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Md))
                    .padding(12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(16.dp))
                Text(text = state.error, style = MaterialTheme.typography.bodySmall, color = c.ink)
            }
        }

        if (state.loading) {
            HubLoadingSkeleton()
        } else {
            val effectiveTab = if (tabs.contains(state.activeTab)) state.activeTab else ReviewerSafetyTab.SECURITY_BUDGET
            when (effectiveTab) {
                ReviewerSafetyTab.RULES -> ReviewerRulesTab(
                    rules = state.rules,
                    effectFilter = state.ruleEffectFilter,
                    enabledOnly = state.ruleEnabledOnly,
                    busyAction = state.busyAction,
                    onFilterEffect = onFilterRuleEffect,
                    onToggleEnabledOnly = onToggleRuleEnabledOnly,
                    onInspect = onInspectRule,
                    onUndo = onUndoRule,
                    onDelete = onDeleteRule,
                )
                ReviewerSafetyTab.SUGGESTIONS -> ReviewerSuggestionsTab(
                    suggestions = state.suggestions,
                    busyAction = state.busyAction,
                    onAccept = onAcceptSuggestion,
                    onDismiss = onDismissSuggestion,
                )
                ReviewerSafetyTab.DECISIONS -> ReviewerDecisionsTab(
                    decisions = state.decisions,
                    digest = state.digest,
                    busyAction = state.busyAction,
                    onSendDigestNow = onSendDigestNow,
                    onUndoRule = onUndoRule,
                )
                ReviewerSafetyTab.SECURITY_BUDGET -> SecurityBudgetTab(
                    security = state.securityStatus,
                    usage = state.usageStatus,
                    entries = state.usageEntries,
                    showEntries = state.showUsageEntries,
                    busyAction = state.busyAction,
                    onSelectApprovalMode = onRequestApprovalMode,
                    onSelectSandboxMode = onRequestSandboxMode,
                    onResetSecurity = onResetSecurityModes,
                    onToggleEntries = onToggleUsageEntries,
                )
            }
        }
    }

    state.selectedRuleDetail?.let { detail ->
        RuleDetailDialog(
            detail = detail,
            onDismiss = onDismissRuleDetail,
            onUndo = { onUndoRule(detail.id) },
            onDelete = { onDeleteRule(detail.id) },
        )
    }

    state.pendingDowngradePrompt?.let { prompt ->
        AlertDialog(
            onDismissRequest = onDismissSecurityDowngrade,
            title = { Text("Lower Protection Level?") },
            text = { Text(prompt.summary) },
            confirmButton = {
                TextButton(onClick = onConfirmSecurityDowngrade) {
                    Text("Apply Lower Protection", color = c.danger)
                }
            },
            dismissButton = {
                TextButton(onClick = onDismissSecurityDowngrade) {
                    Text("Cancel")
                }
            },
        )
    }
}

@Composable
private fun ReviewerRulesTab(
    rules: List<ReviewerRuleSummary>,
    effectFilter: String,
    enabledOnly: Boolean,
    busyAction: String?,
    onFilterEffect: (String) -> Unit,
    onToggleEnabledOnly: (Boolean) -> Unit,
    onInspect: (String) -> Unit,
    onUndo: (String) -> Unit,
    onDelete: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        item {
            Row(
                modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                for (effect in listOf("all", "allow", "escalate", "deny")) {
                    val selected = effectFilter == effect
                    FilterChipButton(
                        label = effect.replaceFirstChar { it.uppercase() },
                        selected = selected,
                        onClick = { onFilterEffect(effect) },
                    )
                }
                FilterChipButton(
                    label = if (enabledOnly) "Enabled only" else "All states",
                    selected = enabledOnly,
                    onClick = { onToggleEnabledOnly(!enabledOnly) },
                )
            }
        }
        if (rules.isEmpty()) {
            item {
                HubEmptyState(
                    title = "No reviewer rules",
                    subtitle = "Owner-authored reviewer rules and their daily hit quotas appear here.",
                )
            }
        } else {
            items(rules, key = { it.id }) { rule ->
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Lg))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                        .clickable { onInspect(rule.id) }
                        .padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Column(modifier = Modifier.weight(1f)) {
                            Text(rule.name, style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                            Text(
                                text = "v${rule.version} · ${rule.dailyHits} hits today · ${rule.id}",
                                fontFamily = mono,
                                fontSize = 11.sp,
                                color = c.ink3,
                            )
                        }
                        val fg = when (rule.effect) {
                            "deny" -> c.danger
                            "escalate" -> c.warn
                            else -> c.ok
                        }
                        StatusChip(
                            text = if (rule.enabled) rule.effect else "${rule.effect} · off",
                            fg = if (rule.enabled) fg else c.ink3,
                            bg = c.surface2,
                        )
                    }
                    Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        if (rule.enabled) {
                            HubActionButton(
                                label = "Undo Rule",
                                enabled = busyAction == null,
                                onClick = { onUndo(rule.id) },
                                modifier = Modifier.weight(1f),
                            )
                        }
                        HubActionButton(
                            label = "Delete",
                            destructive = true,
                            enabled = busyAction == null,
                            onClick = { onDelete(rule.id) },
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun ReviewerSuggestionsTab(
    suggestions: List<ReviewerSuggestionItem>,
    busyAction: String?,
    onAccept: (ReviewerSuggestionItem) -> Unit,
    onDismiss: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    if (suggestions.isEmpty()) {
        HubEmptyState(
            title = "No pending suggestions",
            subtitle = "Repeated clean manual approvals generate bounded rule suggestions here.",
        )
        return
    }
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        items(suggestions, key = { it.id }) { sug ->
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Text(sug.draftName.ifBlank { sug.id }, style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                Text(
                    text = "${sug.evidenceCount} clean approvals · ${sug.createdAt}",
                    fontFamily = mono,
                    fontSize = 11.sp,
                    color = c.ink3,
                )
                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    HubActionButton(
                        label = "Accept as Rule",
                        primary = true,
                        enabled = busyAction == null,
                        onClick = { onAccept(sug) },
                        modifier = Modifier.weight(1f),
                    )
                    HubActionButton(
                        label = "Dismiss (90d)",
                        enabled = busyAction == null,
                        onClick = { onDismiss(sug.id) },
                        modifier = Modifier.weight(1f),
                    )
                }
            }
        }
    }
}

@Composable
private fun ReviewerDecisionsTab(
    decisions: List<ReviewerDecisionItem>,
    digest: ReviewerDigestView,
    busyAction: String?,
    onSendDigestNow: () -> Unit,
    onUndoRule: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        item {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text("Daily Digest", style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                    Text("${digest.totalCount} pending", fontFamily = mono, fontSize = 11.sp, color = c.ink3)
                }
                Text(
                    text = if (digest.empty || digest.text.isBlank()) "No undigested reviewer actions." else digest.text,
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink2,
                )
                HubActionButton(
                    label = if (busyAction == "digest_send") "Sending…" else "Send Digest Now",
                    enabled = busyAction == null && !digest.empty,
                    onClick = onSendDigestNow,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
        }
        items(decisions, key = { it.id }) { dec ->
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(dec.toolName.ifBlank { dec.id }, style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                    StatusChip(
                        text = dec.verdict,
                        fg = when (dec.verdict) {
                            "allow", "approved" -> c.ok
                            "deny", "rejected" -> c.danger
                            else -> c.warn
                        },
                        bg = c.surface2,
                    )
                }
                val meta = buildList {
                    if (dec.ruleId.isNotBlank()) add("rule:${dec.ruleId}")
                    if (dec.effectIntentId.isNotBlank()) add("intent:${dec.effectIntentId}")
                    if (dec.costMicros > 0L) add(GovernanceParsers.formatMicrosUsd(dec.costMicros))
                }.joinToString(" · ")
                if (meta.isNotBlank()) {
                    Text(meta, fontFamily = mono, fontSize = 11.sp, color = c.ink3)
                }
                if (dec.fallbackReason.isNotBlank()) {
                    Text(dec.fallbackReason, style = MaterialTheme.typography.bodySmall, color = c.warn)
                }
                if (dec.ruleId.isNotBlank()) {
                    HubActionButton(
                        label = "Undo Rule",
                        enabled = busyAction == null,
                        onClick = { onUndoRule(dec.ruleId) },
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }
        }
    }
}

@Composable
private fun SecurityBudgetTab(
    security: SecurityStatusView,
    usage: UsageStatusView,
    entries: List<UsageEntryItem>,
    showEntries: Boolean,
    busyAction: String?,
    onSelectApprovalMode: (String) -> Unit,
    onSelectSandboxMode: (String) -> Unit,
    onResetSecurity: () -> Unit,
    onToggleEntries: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        item {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Text("Security Modes", style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                Text(
                    text = "Approval: ${security.approvalMode} (${security.approvalSource}) · Sandbox: ${security.sandboxMode} (${security.sandboxSource})",
                    fontFamily = mono,
                    fontSize = 11.sp,
                    color = c.ink3,
                )
                Text("Approval Mode", style = MaterialTheme.typography.labelMedium, color = c.ink2)
                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    for (mode in listOf("strict", "auto_safe", "bypass")) {
                        FilterChipButton(
                            label = mode.replace("_", " "),
                            selected = security.approvalMode == mode,
                            onClick = { if (busyAction == null && security.approvalMode != mode) onSelectApprovalMode(mode) },
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
                Text("Sandbox Mode", style = MaterialTheme.typography.labelMedium, color = c.ink2)
                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    for (mode in listOf("enforce", "none")) {
                        FilterChipButton(
                            label = mode.replaceFirstChar { it.uppercase() },
                            selected = security.sandboxMode == mode,
                            onClick = { if (busyAction == null && security.sandboxMode != mode) onSelectSandboxMode(mode) },
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
                if (security.approvalSource != "config" || security.sandboxSource != "config") {
                    HubActionButton(
                        label = "Reset to Config Defaults",
                        enabled = busyAction == null,
                        onClick = onResetSecurity,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }
        }

        item {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text("Usage & Budget Pools", style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                    if (usage.day.isNotBlank()) {
                        Text(usage.day, fontFamily = mono, fontSize = 11.sp, color = c.ink3)
                    }
                }
                val pools = usage.pools.ifEmpty { listOf(usage.global) }
                for (pool in pools) {
                    BudgetPoolMeter(pool = pool)
                }
                HubActionButton(
                    label = if (showEntries) "Hide Recent Spend Entries" else "Show Recent Spend Entries",
                    enabled = busyAction == null,
                    onClick = onToggleEntries,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
        }

        if (showEntries && entries.isNotEmpty()) {
            items(entries, key = { "${it.reservationId}:${it.recordedAt}" }) { entry ->
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .padding(12.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(modifier = Modifier.weight(1f)) {
                        Text(entry.model.ifBlank { entry.reservationId }, style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium), color = c.ink)
                        Text("${entry.input} in / ${entry.output} out · ${entry.recordedAt}", fontFamily = mono, fontSize = 11.sp, color = c.ink3)
                    }
                    Text(
                        text = GovernanceParsers.formatMicrosUsd(entry.costMicros),
                        fontFamily = mono,
                        fontSize = 12.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = c.ink,
                    )
                }
            }
        }
    }
}

@Composable
private fun BudgetPoolMeter(pool: UsagePoolStatusView) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val dayUsed = GovernanceParsers.formatMicrosUsd(pool.dayUsedMicros)
    val dayCapLabel = if (pool.isDayUncapped) "Uncapped" else GovernanceParsers.formatMicrosUsd(pool.dailyCapMicros ?: 0L)
    val fraction = if (pool.isDayUncapped) {
        0f
    } else {
        (pool.dayUsedMicros.toFloat() / (pool.dailyCapMicros ?: 1L).toFloat()).coerceIn(0f, 1f)
    }
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
            Text(
                text = pool.pool.replace("_", " ").replaceFirstChar { it.uppercase() },
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
            )
            Text(
                text = "$dayUsed / $dayCapLabel",
                fontFamily = mono,
                fontSize = 11.sp,
                color = c.ink2,
            )
        }
        if (!pool.isDayUncapped) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(6.dp)
                    .clip(RoundedCornerShape(99.dp))
                    .background(c.surface2),
            ) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth(fraction)
                        .height(6.dp)
                        .clip(RoundedCornerShape(99.dp))
                        .background(if (fraction > 0.85f) c.warn else c.primaryBg),
                )
            }
        }
    }
}

@Composable
private fun RuleDetailDialog(
    detail: ReviewerRuleDetail,
    onDismiss: () -> Unit,
    onUndo: () -> Unit,
    onDelete: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(detail.name) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                if (detail.description.isNotBlank()) {
                    Text(detail.description, style = MaterialTheme.typography.bodySmall, color = c.ink)
                }
                Text("Effect: ${detail.effect} · v${detail.version}", fontFamily = mono, fontSize = 11.sp, color = c.ink2)
                if (detail.ruleSha256.isNotBlank()) {
                    Text("SHA-256: ${detail.ruleSha256.take(16)}…", fontFamily = mono, fontSize = 11.sp, color = c.ink3)
                }
                Text("Scope: ${detail.scope}", fontFamily = mono, fontSize = 11.sp, color = c.ink2)
                Text("Limits: ${detail.limits}", fontFamily = mono, fontSize = 11.sp, color = c.ink2)
                Text("Revisions: ${detail.revisions.size}", fontFamily = mono, fontSize = 11.sp, color = c.ink3)
            }
        },
        confirmButton = {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                if (detail.enabled) {
                    TextButton(onClick = onUndo) { Text("Undo") }
                }
                TextButton(onClick = onDelete) { Text("Delete", color = c.danger) }
                TextButton(onClick = onDismiss) { Text("Close") }
            }
        },
    )
}

@Composable
internal fun FilterChipButton(
    label: String,
    selected: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    Box(
        modifier = modifier
            .heightIn(min = 48.dp)
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(if (selected) c.primaryBg else c.surface)
            .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(AuraRadius.Md))
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 10.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = MaterialTheme.typography.labelMedium.copy(fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium),
            color = if (selected) c.primaryFg else c.ink2,
        )
    }
}
