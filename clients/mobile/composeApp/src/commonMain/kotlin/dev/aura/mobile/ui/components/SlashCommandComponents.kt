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
import dev.aura.mobile.protocol.ExecutionTarget
import dev.aura.mobile.protocol.NodeTargetItem
import dev.aura.mobile.protocol.SkillListItem
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.CommandTimelineEntry
import dev.aura.mobile.ui.state.DeliveryModeOptions
import dev.aura.mobile.ui.state.RemoteTargetStatus
import dev.aura.mobile.ui.state.SlashSuggestion
import dev.aura.mobile.ui.state.SlashSuggestionSection
import dev.aura.mobile.ui.state.resolveComposerTargetState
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
    EXECUTION_TARGET,
    TIER,
    EFFORT,
    DELIVERY_MODE,
    SKILL,
}

data class ActiveOverrideChip(
    val kind: TurnOverrideKind,
    val label: String,
    val targetStatus: RemoteTargetStatus = RemoteTargetStatus.STATION,
)

private val EffortHintOptions = listOf(
    null to "Auto",
    "off" to "Off",
    "low" to "Low",
    "medium" to "Med",
    "high" to "High",
    "max" to "Max",
)

private val DefaultDeliveryMode = DeliveryModeOptions.first().mode

fun isNonDefaultDeliveryMode(deliveryMode: String): Boolean =
    deliveryMode.isNotBlank() && !deliveryMode.equals(DefaultDeliveryMode, ignoreCase = true)

fun hasActiveTurnOverrides(
    selectedTierHint: String?,
    selectedEffortHint: String?,
    selectedSkill: String?,
    deliveryMode: String = DefaultDeliveryMode,
    executionTarget: ExecutionTarget = ExecutionTarget.Station,
): Boolean = executionTarget.isRemoteNode ||
    !selectedTierHint.isNullOrBlank() ||
    !selectedEffortHint.isNullOrBlank() ||
    !selectedSkill.isNullOrBlank() ||
    isNonDefaultDeliveryMode(deliveryMode)

fun buildActiveOverrideChips(
    selectedTierHint: String?,
    selectedEffortHint: String?,
    selectedSkill: String?,
    deliveryMode: String = DefaultDeliveryMode,
    executionTarget: ExecutionTarget = ExecutionTarget.Station,
    nodeTargets: List<NodeTargetItem> = emptyList(),
): List<ActiveOverrideChip> = buildList {
    if (executionTarget.isRemoteNode) {
        val resolved = resolveComposerTargetState(executionTarget, nodeTargets)
        add(
            ActiveOverrideChip(
                kind = TurnOverrideKind.EXECUTION_TARGET,
                label = resolved.chipLabel,
                targetStatus = resolved.status,
            ),
        )
    }
    when (selectedTierHint?.lowercase()) {
        "fast" -> add(ActiveOverrideChip(TurnOverrideKind.TIER, "Fast"))
        "deep" -> add(ActiveOverrideChip(TurnOverrideKind.TIER, "Deep"))
    }
    if (!selectedEffortHint.isNullOrBlank()) {
        val label = EffortHintOptions.firstOrNull { it.first == selectedEffortHint }?.second
            ?: selectedEffortHint.replaceFirstChar { it.uppercase() }
        add(ActiveOverrideChip(TurnOverrideKind.EFFORT, "Effort: $label"))
    }
    if (isNonDefaultDeliveryMode(deliveryMode)) {
        val option = DeliveryModeOptions.firstOrNull { it.mode.equals(deliveryMode, ignoreCase = true) }
        val label = option?.title ?: deliveryMode.replaceFirstChar { it.uppercase() }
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
    deliveryMode: String = DefaultDeliveryMode,
    onClearDeliveryMode: () -> Unit = {},
    executionTarget: ExecutionTarget = ExecutionTarget.Station,
    nodeTargets: List<NodeTargetItem> = emptyList(),
    onClearExecutionTarget: () -> Unit = {},
) {
    val chips = buildActiveOverrideChips(
        selectedTierHint = selectedTierHint,
        selectedEffortHint = selectedEffortHint,
        selectedSkill = selectedSkill,
        deliveryMode = deliveryMode,
        executionTarget = executionTarget,
        nodeTargets = nodeTargets,
    )
    if (chips.isEmpty()) return

    val c = LocalAuraColors.current
    Row(
        modifier = modifier
            .fillMaxWidth()
            .horizontalScroll(rememberScrollState()),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        chips.forEach { chip ->
            if (chip.kind == TurnOverrideKind.EXECUTION_TARGET) {
                val dotColor = when (chip.targetStatus) {
                    RemoteTargetStatus.ONLINE -> c.ok
                    RemoteTargetStatus.HALTED -> c.danger
                    else -> c.warn
                }
                val pillBg = when (chip.targetStatus) {
                    RemoteTargetStatus.ONLINE -> c.surface2
                    RemoteTargetStatus.HALTED -> c.dangerBg
                    else -> c.warnBg
                }
                val pillBorder = when (chip.targetStatus) {
                    RemoteTargetStatus.ONLINE -> c.hairlineStrong
                    RemoteTargetStatus.HALTED -> c.danger.copy(alpha = 0.55f)
                    else -> c.warn.copy(alpha = 0.55f)
                }
                val pillFg = when (chip.targetStatus) {
                    RemoteTargetStatus.ONLINE -> c.ink
                    RemoteTargetStatus.HALTED -> c.danger
                    else -> c.warn
                }
                Box(
                    modifier = Modifier
                        .heightIn(min = AuraTouchTarget)
                        .clickable(role = Role.Button, onClick = onClearExecutionTarget)
                        .semantics { contentDescription = "Clear execution target ${chip.label}" },
                    contentAlignment = Alignment.Center,
                ) {
                    Row(
                        modifier = Modifier
                            .height(28.dp)
                            .clip(CircleShape)
                            .background(pillBg)
                            .border(1.dp, pillBorder, CircleShape)
                            .padding(horizontal = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Box(
                            modifier = Modifier
                                .size(7.dp)
                                .clip(CircleShape)
                                .background(dotColor),
                        )
                        Text(
                            text = chip.label,
                            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                            color = pillFg,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                        Icon(
                            imageVector = AuraIcons.Close,
                            contentDescription = null,
                            tint = pillFg,
                            modifier = Modifier.size(AuraIconSize.Xs),
                        )
                    }
                }
            } else {
                val onClear = when (chip.kind) {
                    TurnOverrideKind.EXECUTION_TARGET -> onClearExecutionTarget
                    TurnOverrideKind.TIER -> onClearTier
                    TurnOverrideKind.EFFORT -> onClearEffort
                    TurnOverrideKind.DELIVERY_MODE -> onClearDeliveryMode
                    TurnOverrideKind.SKILL -> onClearSkill
                }
                val leading = when (chip.kind) {
                    TurnOverrideKind.EXECUTION_TARGET -> AuraIcons.Terminal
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
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun TurnControlsSheetContent(
    selectedTierHint: String?,
    selectedEffortHint: String?,
    selectedSkill: String?,
    hasTimeline: Boolean,
    onSelectTierHint: (String?) -> Unit,
    onSelectEffortHint: (String?) -> Unit,
    onOpenSkillPicker: () -> Unit,
    onClearSkill: () -> Unit,
    onOpenRewind: () -> Unit,
    onResetAll: () -> Unit,
    deliveryMode: String = DefaultDeliveryMode,
    onSelectDeliveryMode: (String) -> Unit = {},
    executionTarget: ExecutionTarget = ExecutionTarget.Station,
    nodeTargets: List<NodeTargetItem> = emptyList(),
    onSelectExecutionTarget: (ExecutionTarget) -> Unit = {},
) {
    val c = LocalAuraColors.current
    val hasOverrides = hasActiveTurnOverrides(
        selectedTierHint = selectedTierHint,
        selectedEffortHint = selectedEffortHint,
        selectedSkill = selectedSkill,
        deliveryMode = deliveryMode,
        executionTarget = executionTarget,
    )
    val selectedDelivery = DeliveryModeOptions.firstOrNull {
        it.mode.equals(deliveryMode, ignoreCase = true)
    } ?: DeliveryModeOptions.first()
    val selectableNodes = remember(nodeTargets) {
        nodeTargets.filter { it.isSelectableRemoteTarget }
    }
    val selectedNode = remember(executionTarget, selectableNodes) {
        if (executionTarget.isRemoteNode) {
            selectableNodes.firstOrNull { it.deviceId == executionTarget.deviceId }
        } else {
            null
        }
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
                    onClick = onResetAll,
                )
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Text("EXECUTION TARGET", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            val stationSelected = !executionTarget.isRemoteNode
            ExecutionTargetOptionRow(
                title = "Station (Default)",
                subtitle = "Primary Station workspace & tools",
                statusDotColor = c.ok,
                roleBadge = "Primary",
                statusLabel = "Ready",
                selected = stationSelected,
                onClick = { onSelectExecutionTarget(ExecutionTarget.Station) },
            )
            selectableNodes.forEach { node ->
                val isSelected = executionTarget.isRemoteNode && executionTarget.deviceId == node.deviceId
                val dotColor = when {
                    node.panicHalted -> c.danger
                    node.manifestDrift -> c.warn
                    node.online -> c.ok
                    else -> c.ink3
                }
                val statusLabel = when {
                    node.panicHalted -> "Halted"
                    node.manifestDrift -> "Drift"
                    node.online -> "Online"
                    else -> "Offline"
                }
                val postureHint = if (node.sandboxPosture.equals("linux_landlock", ignoreCase = true)) {
                    "Landlock"
                } else {
                    "OS Core"
                }
                val subtitle = buildString {
                    append(node.osPlatform.ifBlank { "node" })
                    append(" · ")
                    append(postureHint)
                    val wsCount = node.approvedWorkspaces.size
                    if (wsCount > 0) {
                        append(" · $wsCount workspace${if (wsCount == 1) "" else "s"}")
                    }
                }
                ExecutionTargetOptionRow(
                    title = node.displayName,
                    subtitle = subtitle,
                    statusDotColor = dotColor,
                    roleBadge = node.roleLabel,
                    statusLabel = statusLabel,
                    selected = isSelected,
                    onClick = {
                        val defaultWs = node.approvedWorkspaces.singleOrNull()?.alias
                            ?: node.approvedWorkspaces.firstOrNull()?.alias
                        onSelectExecutionTarget(ExecutionTarget.node(node.deviceId, defaultWs))
                    },
                )
            }
            if (selectedNode != null && selectedNode.approvedWorkspaces.size > 1) {
                Column(
                    modifier = Modifier.padding(top = 4.dp),
                    verticalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Text("WORKSPACE", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                        verticalArrangement = Arrangement.spacedBy(2.dp),
                    ) {
                        selectedNode.approvedWorkspaces.forEach { ws ->
                            val wsSelected = executionTarget.workspaceAlias.equals(ws.alias, ignoreCase = true)
                            AuraPillChip(
                                label = ws.alias + if (ws.readOnly) " (RO)" else "",
                                selected = wsSelected,
                                compact = true,
                                onClick = {
                                    onSelectExecutionTarget(ExecutionTarget.node(selectedNode.deviceId, ws.alias))
                                },
                            )
                        }
                    }
                }
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("MODEL SPEED", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            AuraSegmentedControl(
                options = listOf(
                    AuraSegmentOption("fast", "Fast"),
                    AuraSegmentOption(null, "Auto"),
                    AuraSegmentOption("deep", "Deep"),
                ),
                selected = selectedTierHint,
                onSelect = onSelectTierHint,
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
                        selected = selectedEffortHint == value,
                        onClick = { onSelectEffortHint(value) },
                    )
                }
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("FOLLOW-UP DELIVERY", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            AuraSegmentedControl(
                options = DeliveryModeOptions.map { AuraSegmentOption(it.mode, it.title) },
                selected = selectedDelivery.mode,
                onSelect = onSelectDeliveryMode,
            )
            Text(
                text = selectedDelivery.subtitle,
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
            )
        }

        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Text("PINNED SKILL", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = AuraTouchTarget)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                    .clickable(role = Role.Button, onClick = onOpenSkillPicker)
                    .padding(horizontal = AuraSpacing.Md, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                Icon(AuraIcons.Sparkles, contentDescription = null, tint = c.ink2, modifier = Modifier.size(AuraIconSize.Sm))
                Text(
                    text = selectedSkill?.takeIf { it.isNotBlank() } ?: "None",
                    style = MaterialTheme.typography.bodyMedium,
                    color = if (selectedSkill.isNullOrBlank()) c.ink3 else c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (!selectedSkill.isNullOrBlank()) {
                    AuraPillChip(
                        label = "Clear",
                        compact = true,
                        onClick = onClearSkill,
                    )
                }
                Icon(AuraIcons.ChevronRight, contentDescription = null, tint = c.ink3, modifier = Modifier.size(AuraIconSize.Sm))
            }
        }

        if (hasTimeline) {
            HorizontalDivider(color = c.hairline)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = AuraTouchTarget)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .clickable(role = Role.Button, onClick = onOpenRewind)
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
private fun ExecutionTargetOptionRow(
    title: String,
    subtitle: String,
    statusDotColor: androidx.compose.ui.graphics.Color,
    roleBadge: String,
    statusLabel: String,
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
        Box(
            modifier = Modifier
                .size(8.dp)
                .clip(CircleShape)
                .background(statusDotColor),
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
                Text(
                    text = roleBadge,
                    style = MaterialTheme.typography.labelSmall.copy(fontSize = 10.sp),
                    color = c.ink2,
                    modifier = Modifier
                        .clip(CircleShape)
                        .background(c.bg)
                        .padding(horizontal = 6.dp, vertical = 1.dp),
                )
            }
            Text(
                text = subtitle,
                style = MaterialTheme.typography.labelSmall,
                color = c.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Text(
            text = statusLabel,
            style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
            color = statusDotColor,
        )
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
