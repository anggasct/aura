package dev.aura.mobile.ui.components

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.NodeTargetItem
import dev.aura.mobile.protocol.ProjectSummary
import dev.aura.mobile.protocol.SkillListItem
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.CommandTimelineEntry
import dev.aura.mobile.ui.state.DeliveryModeOptions
import dev.aura.mobile.ui.state.ProjectTargetStatus
import dev.aura.mobile.ui.state.SlashSuggestion
import dev.aura.mobile.ui.state.SlashSuggestionSection
import dev.aura.mobile.ui.state.projectAccentColor
import dev.aura.mobile.ui.state.projectIconVector
import dev.aura.mobile.ui.state.resolveActiveProjectTargetState
import dev.aura.mobile.ui.state.sortProjectsForDisplay
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTouchTarget
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Composable
fun SlashAutocompleteSheet(
    sections: List<SlashSuggestionSection>,
    onSelect: (SlashSuggestion) -> Unit,
    modifier: Modifier = Modifier,
) {
    if (sections.isEmpty()) return
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    Column(
        modifier = modifier
            .fillMaxWidth()
            .heightIn(max = 260.dp)
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Lg)),
    ) {
        LazyColumn(modifier = Modifier.fillMaxWidth()) {
            for (section in sections) {
                item(key = "hdr:${section.title}") {
                    Text(
                        text = section.title.uppercase(),
                        style = MaterialTheme.typography.labelSmall.copy(
                            fontWeight = FontWeight.SemiBold,
                            letterSpacing = 0.6.sp,
                        ),
                        color = c.ink3,
                        modifier = Modifier
                            .fillMaxWidth()
                            .background(c.surface2.copy(alpha = 0.6f))
                            .padding(horizontal = 14.dp, vertical = 6.dp),
                    )
                }
                items(items = section.items, key = { it.id }) { item ->
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 48.dp)
                            .clickable(role = Role.Button) { onSelect(item) }
                            .padding(horizontal = 14.dp, vertical = 9.dp),
                        verticalArrangement = Arrangement.spacedBy(2.dp),
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Text(
                                text = item.displayCommand,
                                style = MaterialTheme.typography.bodyMedium.copy(
                                    fontFamily = mono,
                                    fontWeight = FontWeight.SemiBold,
                                ),
                                color = c.ink,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f, fill = false),
                            )
                            if (item.unlockRequired) {
                                Row(
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(99.dp))
                                        .background(if (item.risk == "destructive") c.dangerBg else c.warnBg)
                                        .padding(horizontal = 6.dp, vertical = 2.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(3.dp),
                                ) {
                                    Icon(
                                        imageVector = AuraIcons.Lock,
                                        contentDescription = "Biometric confirmation required",
                                        tint = if (item.risk == "destructive") c.danger else c.warn,
                                        modifier = Modifier.size(10.dp),
                                    )
                                    Text(
                                        text = if (item.risk == "destructive") "Destructive" else "Biometric",
                                        style = MaterialTheme.typography.labelSmall.copy(fontSize = 10.sp),
                                        color = if (item.risk == "destructive") c.danger else c.warn,
                                    )
                                }
                            } else if (item.longRunning) {
                                Text(
                                    text = "Async",
                                    style = MaterialTheme.typography.labelSmall.copy(fontSize = 10.sp),
                                    color = c.ink3,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(99.dp))
                                        .background(c.surface2)
                                        .padding(horizontal = 6.dp, vertical = 2.dp),
                                )
                            }
                        }
                        if (item.summary.isNotBlank()) {
                            Text(
                                text = item.summary,
                                style = MaterialTheme.typography.bodySmall,
                                color = c.ink2,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                        if (item.usage.isNotBlank() && item.usage != item.displayCommand) {
                            Text(
                                text = item.usage,
                                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono, fontSize = 11.sp),
                                color = c.ink3,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }
                    HorizontalDivider(color = c.hairline)
                }
            }
        }
    }
}

enum class TurnOverrideKind {
    TIER,
    EFFORT,
    DELIVERY_MODE,
    SKILL,
}

data class ActiveOverrideChip(
    val kind: TurnOverrideKind,
    val label: String,
)

private val EffortHintOptions = listOf(
    null to "Auto",
    "off" to "Off",
    "low" to "Low",
    "medium" to "Med",
    "high" to "High",
    "max" to "Max",
)

private const val FallbackDeliveryMode = "queue"

fun hasDeliveryModeOverride(deliveryModeOverride: String?): Boolean =
    !deliveryModeOverride.isNullOrBlank()

fun hasActiveTurnOverrides(
    selectedTierHint: String?,
    selectedEffortHint: String?,
    selectedSkill: String?,
    deliveryModeOverride: String? = null,
): Boolean = !selectedTierHint.isNullOrBlank() ||
    !selectedEffortHint.isNullOrBlank() ||
    !selectedSkill.isNullOrBlank() ||
    hasDeliveryModeOverride(deliveryModeOverride)

fun buildActiveOverrideChips(
    selectedTierHint: String?,
    selectedEffortHint: String?,
    selectedSkill: String?,
    deliveryModeOverride: String? = null,
): List<ActiveOverrideChip> = buildList {
    when (selectedTierHint?.lowercase()) {
        "fast" -> add(ActiveOverrideChip(TurnOverrideKind.TIER, "Fast"))
        "deep" -> add(ActiveOverrideChip(TurnOverrideKind.TIER, "Deep"))
    }
    if (!selectedEffortHint.isNullOrBlank()) {
        val label = EffortHintOptions.firstOrNull { it.first == selectedEffortHint }?.second
            ?: selectedEffortHint.replaceFirstChar { it.uppercase() }
        add(ActiveOverrideChip(TurnOverrideKind.EFFORT, "Effort: $label"))
    }
    if (hasDeliveryModeOverride(deliveryModeOverride)) {
        val mode = deliveryModeOverride.orEmpty().trim()
        val option = DeliveryModeOptions.firstOrNull { it.mode.equals(mode, ignoreCase = true) }
        val label = option?.title ?: mode.replaceFirstChar { it.uppercase() }
        add(ActiveOverrideChip(TurnOverrideKind.DELIVERY_MODE, "Follow-up: $label"))
    }
    if (!selectedSkill.isNullOrBlank()) {
        add(ActiveOverrideChip(TurnOverrideKind.SKILL, selectedSkill))
    }
}

@Composable
fun ActiveTurnOverridesStrip(
    selectedTierHint: String?,
    selectedEffortHint: String?,
    selectedSkill: String?,
    onClearTier: () -> Unit,
    onClearEffort: () -> Unit,
    onClearSkill: () -> Unit,
    modifier: Modifier = Modifier,
    deliveryModeOverride: String? = null,
    onClearDeliveryMode: () -> Unit = {},
) {
    val chips = buildActiveOverrideChips(
        selectedTierHint = selectedTierHint,
        selectedEffortHint = selectedEffortHint,
        selectedSkill = selectedSkill,
        deliveryModeOverride = deliveryModeOverride,
    )
    if (chips.isEmpty()) return

    Row(
        modifier = modifier
            .fillMaxWidth()
            .horizontalScroll(rememberScrollState()),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        chips.forEach { chip ->
            val onClear = when (chip.kind) {
                TurnOverrideKind.TIER -> onClearTier
                TurnOverrideKind.EFFORT -> onClearEffort
                TurnOverrideKind.DELIVERY_MODE -> onClearDeliveryMode
                TurnOverrideKind.SKILL -> onClearSkill
            }
            val leading = when (chip.kind) {
                TurnOverrideKind.TIER -> AuraIcons.Flash
                TurnOverrideKind.EFFORT -> AuraIcons.Gauge
                TurnOverrideKind.DELIVERY_MODE -> AuraIcons.Sliders
                TurnOverrideKind.SKILL -> AuraIcons.Sparkles
            }
            AuraPillChip(
                label = chip.label,
                selected = true,
                compact = true,
                leadingIcon = leading,
                trailingIcon = AuraIcons.Close,
                contentDescription = "Clear ${chip.label}",
                onClick = onClear,
            )
        }
    }
}

@Immutable
data class TurnControlsSheetState(
    val selectedTierHint: String?,
    val selectedEffortHint: String?,
    val selectedSkill: String?,
    val hasTimeline: Boolean,
    val deliveryMode: String = FallbackDeliveryMode,
    val deliveryModeOverride: String? = null,
    val activeProjectId: String? = null,
    val projects: List<ProjectSummary> = emptyList(),
    val nodeTargets: List<NodeTargetItem> = emptyList(),
    val sessionApprovalMode: String? = null,
    val sessionApprovalSource: String? = null,
    val sessionApprovalOverride: String? = null,
    val sessionSandboxMode: String? = null,
    val sessionSandboxSource: String? = null,
    val sessionSandboxOverride: String? = null,
    val sessionSandboxExpiresAt: String? = null,
)

@Immutable
data class TurnControlsSheetCallbacks(
    val onSelectTierHint: (String?) -> Unit,
    val onSelectEffortHint: (String?) -> Unit,
    val onOpenSkillPicker: () -> Unit,
    val onClearSkill: () -> Unit,
    val onOpenRewind: () -> Unit,
    val onResetAll: () -> Unit,
    val onSelectDeliveryMode: (String) -> Unit = {},
    val onSelectProject: (String?) -> Unit = {},
    val onOpenAddProject: () -> Unit = {},
    val onSelectSessionApprovalMode: (String?) -> Unit = {},
    val onSelectSessionSandboxMode: (String?, String?) -> Unit = { _, _ -> },
    val onRefreshSecurityExpiry: () -> Unit = {},
)

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun TurnControlsSheetContent(
    state: TurnControlsSheetState,
    callbacks: TurnControlsSheetCallbacks,
) {
    val c = LocalAuraColors.current
    val hasOverrides = hasActiveTurnOverrides(
        selectedTierHint = state.selectedTierHint,
        selectedEffortHint = state.selectedEffortHint,
        selectedSkill = state.selectedSkill,
        deliveryModeOverride = state.deliveryModeOverride,
    )
    val selectedDelivery = DeliveryModeOptions.firstOrNull {
        it.mode.equals(state.deliveryMode, ignoreCase = true)
    } ?: DeliveryModeOptions.first()
    val activeProjects = remember(state.projects) {
        sortProjectsForDisplay(state.projects.filter { !it.archived })
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = AuraSpacing.Xl)
            .padding(bottom = AuraSpacing.Xl)
            .navigationBarsPadding(),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Lg),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = "Turn Controls",
                style = MaterialTheme.typography.titleMedium,
                color = c.ink,
            )
            if (hasOverrides) {
                AuraPillChip(
                    label = "Reset to Auto",
                    compact = true,
                    onClick = callbacks.onResetAll,
                )
            }
        }

        TurnControlsProjectSection(
            activeProjectId = state.activeProjectId,
            activeProjects = activeProjects,
            allProjects = state.projects,
            nodeTargets = state.nodeTargets,
            onSelectProject = callbacks.onSelectProject,
            onOpenAddProject = callbacks.onOpenAddProject,
        )

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("MODEL SPEED", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            AuraSegmentedControl(
                options = listOf(
                    AuraSegmentOption("fast", "Fast"),
                    AuraSegmentOption(null, "Auto"),
                    AuraSegmentOption("deep", "Deep"),
                ),
                selected = state.selectedTierHint,
                onSelect = callbacks.onSelectTierHint,
            )
        }

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("REASONING EFFORT", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                EffortHintOptions.forEach { (value, label) ->
                    AuraPillChip(
                        label = label,
                        selected = state.selectedEffortHint == value,
                        onClick = { callbacks.onSelectEffortHint(value) },
                    )
                }
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            val isDeliveryOverridden = hasDeliveryModeOverride(state.deliveryModeOverride)
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = if (isDeliveryOverridden) "FOLLOW-UP DELIVERY · OVERRIDE" else "FOLLOW-UP DELIVERY · DEFAULT",
                    style = MaterialTheme.typography.labelSmall,
                    color = c.ink3,
                )
                if (isDeliveryOverridden) {
                    AuraPillChip(
                        label = "Use default",
                        compact = true,
                        onClick = { callbacks.onSelectDeliveryMode("default") },
                    )
                }
            }
            AuraSegmentedControl(
                options = DeliveryModeOptions.map { AuraSegmentOption(it.mode, it.title) },
                selected = selectedDelivery.mode,
                onSelect = callbacks.onSelectDeliveryMode,
            )
            Text(
                text = selectedDelivery.subtitle,
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
            )
        }

        TurnControlsSecuritySection(
            state = state,
            onSelectSessionApprovalMode = callbacks.onSelectSessionApprovalMode,
            onSelectSessionSandboxMode = callbacks.onSelectSessionSandboxMode,
            onRefreshSecurityExpiry = callbacks.onRefreshSecurityExpiry,
        )

        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Text("PINNED SKILL", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = AuraTouchTarget)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                    .clickable(role = Role.Button, onClick = callbacks.onOpenSkillPicker)
                    .padding(horizontal = AuraSpacing.Md, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                Icon(AuraIcons.Sparkles, contentDescription = null, tint = c.ink2, modifier = Modifier.size(AuraIconSize.Sm))
                Text(
                    text = state.selectedSkill?.takeIf { it.isNotBlank() } ?: "None",
                    style = MaterialTheme.typography.bodyMedium,
                    color = if (state.selectedSkill.isNullOrBlank()) c.ink3 else c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (!state.selectedSkill.isNullOrBlank()) {
                    AuraPillChip(
                        label = "Clear",
                        compact = true,
                        onClick = callbacks.onClearSkill,
                    )
                }
                Icon(AuraIcons.ChevronRight, contentDescription = null, tint = c.ink3, modifier = Modifier.size(AuraIconSize.Sm))
            }
        }

        if (state.hasTimeline) {
            HorizontalDivider(color = c.hairline)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = AuraTouchTarget)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .clickable(role = Role.Button, onClick = callbacks.onOpenRewind)
                    .padding(horizontal = AuraSpacing.Xs),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
            ) {
                Icon(AuraIcons.History, contentDescription = null, tint = c.ink2, modifier = Modifier.size(AuraIconSize.Md))
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        text = "Rewind conversation…",
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                        color = c.ink,
                    )
                    Text(
                        text = "Restore a previous checkpoint in this chat",
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink3,
                    )
                }
                Icon(AuraIcons.ChevronRight, contentDescription = null, tint = c.ink3, modifier = Modifier.size(AuraIconSize.Sm))
            }
        }
    }
}

@Composable
private fun TurnControlsProjectSection(
    activeProjectId: String?,
    activeProjects: List<ProjectSummary>,
    allProjects: List<ProjectSummary>,
    nodeTargets: List<NodeTargetItem>,
    onSelectProject: (String?) -> Unit,
    onOpenAddProject: () -> Unit,
) {
    val c = LocalAuraColors.current
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("PROJECT", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            AuraPillChip(
                label = "New Project",
                compact = true,
                leadingIcon = AuraIcons.Plus,
                onClick = onOpenAddProject,
            )
        }
        val isGeneralSelected = activeProjectId.isNullOrBlank()
        ProjectSelectorOptionRow(
            title = "General",
            subtitle = "Unscoped daily chats · No host folders",
            icon = AuraIcons.Sparkles,
            iconTint = c.ink2,
            hostBadge = null,
            statusDotColor = null,
            statusLabel = null,
            selected = isGeneralSelected,
            onClick = { onSelectProject(null) },
        )
        activeProjects.forEach { project ->
            val isSelected = activeProjectId == project.id
            val resolved = resolveActiveProjectTargetState(project.id, allProjects, nodeTargets)
            val accent = projectAccentColor(project.color, c.isDark) ?: c.ink2
            val dotColor = when (resolved.status) {
                ProjectTargetStatus.NODE_ONLINE -> c.ok
                ProjectTargetStatus.NODE_HALTED -> c.danger
                ProjectTargetStatus.NODE_OFFLINE, ProjectTargetStatus.NODE_DRIFT -> c.warn
                ProjectTargetStatus.STATION_READY -> c.ok
                else -> null
            }
            val statusLabel = when (resolved.status) {
                ProjectTargetStatus.NODE_ONLINE -> "Online"
                ProjectTargetStatus.NODE_OFFLINE -> "Offline"
                ProjectTargetStatus.NODE_HALTED -> "Halted"
                ProjectTargetStatus.NODE_DRIFT -> "Drift"
                else -> null
            }
            val subtitle = when {
                !project.hasFolders -> "0 folders · Instructions & defaults"
                project.isNodeHosted -> {
                    val folderWord = if (project.folders.size == 1) "folder" else "folders"
                    val host = project.deviceName?.takeIf { it.isNotBlank() } ?: project.deviceId ?: "Remote Node"
                    "$host · ${project.folders.size} $folderWord"
                }
                else -> {
                    val folderWord = if (project.folders.size == 1) "folder" else "folders"
                    "Station · ${project.folders.size} $folderWord"
                }
            }
            ProjectSelectorOptionRow(
                title = project.name.ifBlank { project.slug.ifBlank { project.id } },
                subtitle = subtitle,
                icon = projectIconVector(project.icon),
                iconTint = accent,
                hostBadge = project.hostBadgeLabel,
                statusDotColor = dotColor,
                statusLabel = statusLabel,
                selected = isSelected,
                onClick = { onSelectProject(project.id) },
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun TurnControlsSecuritySection(
    state: TurnControlsSheetState,
    onSelectSessionApprovalMode: (String?) -> Unit,
    onSelectSessionSandboxMode: (String?, String?) -> Unit,
    onRefreshSecurityExpiry: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val sandboxExpiry = rememberSandboxExpiryCountdown(
        sandboxMode = state.sessionSandboxMode,
        sandboxExpiresAt = state.sessionSandboxExpiresAt,
        onExpired = onRefreshSecurityExpiry,
    )
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        val approvalHint = state.sessionApprovalMode?.takeIf { it.isNotBlank() }?.let {
            " · $it (${state.sessionApprovalSource ?: "config"})"
        }.orEmpty()
        Text("APPROVAL (THIS CHAT)$approvalHint", style = MaterialTheme.typography.labelSmall, color = c.ink3)
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            listOf(
                null to "Inherit",
                "strict" to "Strict",
                "auto_safe" to "Auto Safe",
                "bypass" to "Bypass",
            ).forEach { (value, label) ->
                AuraPillChip(
                    label = label,
                    selected = (state.sessionApprovalOverride?.takeIf { it.isNotBlank() }) == value,
                    onClick = { onSelectSessionApprovalMode(value) },
                )
            }
        }
    }

    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        val effectiveSandboxMode = if (state.sessionSandboxMode == "none" && sandboxExpiry.isExpired) {
            "enforce"
        } else {
            state.sessionSandboxMode
        }
        val sandboxHint = effectiveSandboxMode?.takeIf { it.isNotBlank() }?.let {
            " · $it (${state.sessionSandboxSource ?: "config"})"
        }.orEmpty()
        Text("SANDBOX (THIS CHAT)$sandboxHint", style = MaterialTheme.typography.labelSmall, color = c.ink3)
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            AuraPillChip(
                label = "Inherit",
                selected = state.sessionSandboxOverride.isNullOrBlank(),
                onClick = { onSelectSessionSandboxMode(null, null) },
            )
            AuraPillChip(
                label = "Enforce",
                selected = state.sessionSandboxOverride == "enforce",
                onClick = { onSelectSessionSandboxMode("enforce", null) },
            )
            listOf("15m", "30m", "1h").forEach { ttl ->
                AuraPillChip(
                    label = "Admin $ttl",
                    selected = false,
                    onClick = { onSelectSessionSandboxMode("none", ttl) },
                )
            }
        }
        val rawExpiresAt = state.sessionSandboxExpiresAt?.trim().orEmpty()
        if (state.sessionSandboxMode == "none" && rawExpiresAt.isNotEmpty() && !sandboxExpiry.isExpired) {
            val expiryMessage = if (sandboxExpiry.compactLabel.isNotBlank()) {
                "Auto-reverts to enforce in ${sandboxExpiry.compactLabel} ($rawExpiresAt)"
            } else {
                "Auto-reverts to enforce at $rawExpiresAt"
            }
            Text(
                text = expiryMessage,
                fontFamily = mono,
                fontSize = 11.sp,
                color = c.warn,
            )
        }
    }
}

@Composable
private fun ProjectSelectorOptionRow(
    title: String,
    subtitle: String,
    icon: androidx.compose.ui.graphics.vector.ImageVector,
    iconTint: androidx.compose.ui.graphics.Color,
    hostBadge: String?,
    statusDotColor: androidx.compose.ui.graphics.Color?,
    statusLabel: String?,
    selected: Boolean,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = AuraTouchTarget)
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(if (selected) c.surface2 else c.surface)
            .border(
                width = if (selected) 1.5.dp else 1.dp,
                color = if (selected) c.ink else c.hairline,
                shape = RoundedCornerShape(AuraRadius.Md),
            )
            .clickable(role = Role.RadioButton, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 9.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Icon(
            imageVector = icon,
            contentDescription = null,
            tint = iconTint,
            modifier = Modifier.size(AuraIconSize.Sm),
        )
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Text(
                    text = title,
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (!hostBadge.isNullOrBlank()) {
                    Text(
                        text = hostBadge,
                        style = MaterialTheme.typography.labelSmall.copy(fontSize = 10.sp),
                        color = c.ink2,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier
                            .clip(CircleShape)
                            .background(c.bg)
                            .padding(horizontal = 6.dp, vertical = 1.dp),
                    )
                }
            }
            Text(
                text = subtitle,
                style = MaterialTheme.typography.labelSmall,
                color = c.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        if (statusDotColor != null && !statusLabel.isNullOrBlank()) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Box(
                    modifier = Modifier
                        .size(7.dp)
                        .clip(CircleShape)
                        .background(statusDotColor),
                )
                Text(
                    text = statusLabel,
                    style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
                    color = statusDotColor,
                )
            }
        }
        if (selected) {
            Icon(
                imageVector = AuraIcons.Check,
                contentDescription = "Selected",
                tint = c.ok,
                modifier = Modifier.size(AuraIconSize.Sm),
            )
        }
    }
}

@Composable
fun CommandTimelineCard(
    entry: CommandTimelineEntry,
    onCopy: (String) -> Unit,
    onReviewAndConfirm: (CommandTimelineEntry) -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var showUntrustedBody by remember(entry.commandId) { mutableStateOf(!entry.untrustedOutput) }

    val borderColor = when {
        entry.diagnostic -> c.danger.copy(alpha = 0.45f)
        entry.confirmationRequired -> c.warn.copy(alpha = 0.5f)
        else -> c.hairlineStrong
    }
    val headerBg = when {
        entry.diagnostic -> c.dangerBg
        entry.confirmationRequired -> c.warnBg
        else -> c.surface2.copy(alpha = 0.65f)
    }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.surface)
            .border(1.dp, borderColor, RoundedCornerShape(AuraRadius.Md)),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(headerBg)
                .padding(horizontal = 12.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(7.dp),
                modifier = Modifier.weight(1f),
            ) {
                Icon(
                    imageVector = if (entry.diagnostic) AuraIcons.AlertTriangle else AuraIcons.Terminal,
                    contentDescription = null,
                    tint = if (entry.diagnostic) c.danger else c.ink2,
                    modifier = Modifier.size(15.dp),
                )
                Text(
                    text = entry.operationId?.takeIf { it.isNotBlank() } ?: "/${entry.command.removePrefix("/")}",
                    style = MaterialTheme.typography.labelMedium.copy(
                        fontFamily = mono,
                        fontWeight = FontWeight.SemiBold,
                    ),
                    color = c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                if (entry.inProgress) {
                    Text(
                        text = "Running",
                        style = MaterialTheme.typography.labelSmall,
                        color = c.ink3,
                    )
                }
            }

            if (!entry.inProgress && entry.lines.isNotEmpty()) {
                AuraPillChip(
                    label = "Copy",
                    compact = true,
                    leadingIcon = AuraIcons.Copy,
                    contentDescription = "Copy output",
                    onClick = { onCopy(entry.lines.joinToString("\n")) },
                )
            }
        }

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 12.dp, vertical = 10.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            if (entry.inProgress) {
                Text(
                    text = entry.progressMessage.ifBlank { "Executing command…" },
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink2,
                )
                IndeterminateProgressBar(
                    fillColor = c.ink2,
                    trackColor = c.surface2,
                    modifier = Modifier.fillMaxWidth().height(3.dp),
                )
            } else {
                if (entry.untrustedOutput) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = AuraTouchTarget)
                            .clickable(role = Role.Button) { showUntrustedBody = !showUntrustedBody },
                        contentAlignment = Alignment.Center,
                    ) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .height(32.dp)
                                .clip(RoundedCornerShape(AuraRadius.Sm))
                                .background(c.warnBg)
                                .border(1.dp, c.warn.copy(alpha = 0.35f), RoundedCornerShape(AuraRadius.Sm))
                                .padding(horizontal = 10.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.warn, modifier = Modifier.size(14.dp))
                            Text(
                                text = if (showUntrustedBody) "Untrusted output (hide)" else "Untrusted output (tap to view)",
                                style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
                                color = c.ink,
                            )
                        }
                        Icon(
                            imageVector = if (showUntrustedBody) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                            contentDescription = null,
                            tint = c.ink2,
                            modifier = Modifier.size(14.dp),
                        )
                        }
                    }
                }

                AnimatedVisibility(visible = showUntrustedBody) {
                    SelectionContainer {
                        Column(verticalArrangement = Arrangement.spacedBy(3.dp)) {
                            for (line in entry.lines) {
                                Text(
                                    text = line,
                                    style = MaterialTheme.typography.bodySmall.copy(
                                        fontFamily = mono,
                                        fontSize = 12.5.sp,
                                        lineHeight = 18.sp,
                                    ),
                                    color = if (entry.diagnostic) c.danger else c.ink,
                                )
                            }
                        }
                    }
                }

                if (entry.confirmationRequired && !entry.operationId.isNullOrBlank()) {
                    AuraActionButton(
                        label = "Review & Confirm",
                        variant = AuraButtonVariant.Primary,
                        compact = true,
                        fullWidth = true,
                        leadingIcon = if (entry.unlockRequired) AuraIcons.Lock else AuraIcons.Shield,
                        onClick = { onReviewAndConfirm(entry) },
                    )
                }
            }
        }
    }
}

@Composable
fun SkillPickerSheet(
    visible: Boolean,
    skills: List<SkillListItem>,
    selectedSkill: String?,
    loading: Boolean,
    onSelect: (String?) -> Unit,
    onDismiss: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    AuraModalBottomSheet(visible = visible, onDismiss = onDismiss) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 20.dp)
                .padding(bottom = 24.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = "Pin a skill",
                    style = MaterialTheme.typography.titleMedium,
                    color = c.ink,
                )
                if (!selectedSkill.isNullOrBlank()) {
                    Box(
                        modifier = Modifier
                            .heightIn(min = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .clickable(role = Role.Button) {
                                onSelect(null)
                                onDismiss()
                            }
                            .padding(horizontal = 12.dp, vertical = 8.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            text = "Clear",
                            style = MaterialTheme.typography.labelLarge,
                            color = c.ink2,
                        )
                    }
                }
            }

            if (loading) {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    repeat(3) {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .height(54.dp)
                                .clip(RoundedCornerShape(AuraRadius.Md))
                                .background(c.surface),
                        )
                    }
                }
            } else if (skills.isEmpty()) {
                Text(
                    text = "No active skills available on this Aura host.",
                    style = MaterialTheme.typography.bodyMedium,
                    color = c.ink3,
                    modifier = Modifier.padding(vertical = 12.dp),
                )
            } else {
                LazyColumn(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(max = 360.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    itemsIndexed(
                        items = skills,
                        key = { idx, skill -> skill.id.ifBlank { "${skill.name}:$idx" } },
                    ) { _, skill ->
                        val isSelected = skill.name.equals(selectedSkill, ignoreCase = true)
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .heightIn(min = 52.dp)
                                .clip(RoundedCornerShape(AuraRadius.Md))
                                .background(if (isSelected) c.surface2 else c.surface)
                                .border(
                                    1.dp,
                                    if (isSelected) c.hairlineStrong else c.hairline,
                                    RoundedCornerShape(AuraRadius.Md),
                                )
                                .clickable(role = Role.Button) {
                                    onSelect(skill.name)
                                    onDismiss()
                                }
                                .padding(horizontal = 14.dp, vertical = 10.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            Icon(AuraIcons.Sparkles, contentDescription = null, tint = c.ink2, modifier = Modifier.size(16.dp))
                            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                Text(
                                    text = skill.name,
                                    style = MaterialTheme.typography.bodyMedium.copy(
                                        fontFamily = mono,
                                        fontWeight = FontWeight.SemiBold,
                                    ),
                                    color = c.ink,
                                )
                                if (skill.description.isNotBlank()) {
                                    Text(
                                        text = skill.description,
                                        style = MaterialTheme.typography.bodySmall,
                                        color = c.ink2,
                                        maxLines = 2,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                }
                            }
                            if (isSelected) {
                                Icon(AuraIcons.Check, contentDescription = "Selected", tint = c.ok, modifier = Modifier.size(18.dp))
                            }
                        }
                    }
                }
            }
        }
    }
}
