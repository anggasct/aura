package dev.aura.mobile.ui.components

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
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
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.SkillListItem
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.CommandTimelineEntry
import dev.aura.mobile.ui.state.SlashSuggestion
import dev.aura.mobile.ui.state.SlashSuggestionSection
import dev.aura.mobile.ui.theme.AuraRadius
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

private val EffortHintOptions = listOf(
    null to "Auto",
    "off" to "Off",
    "low" to "Low",
    "medium" to "Med",
    "high" to "High",
    "max" to "Max",
)

@Composable
fun ComposerControlsBar(
    selectedTierHint: String?,
    selectedEffortHint: String? = null,
    selectedSkill: String?,
    onSelectTierHint: (String?) -> Unit,
    onSelectEffortHint: (String?) -> Unit = {},
    onOpenSkillPicker: () -> Unit,
    onClearSkill: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val nextEffort = remember(selectedEffortHint) {
        val idx = EffortHintOptions.indexOfFirst { it.first == selectedEffortHint }
        EffortHintOptions[(idx + 1) % EffortHintOptions.size].first
    }
    val effortLabel = remember(selectedEffortHint) {
        EffortHintOptions.firstOrNull { it.first == selectedEffortHint }?.second ?: "Auto"
    }

    Row(
        modifier = modifier
            .fillMaxWidth()
            .horizontalScroll(rememberScrollState()),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier
                .heightIn(min = 48.dp)
                .clip(RoundedCornerShape(AuraRadius.Md))
                .background(c.surface)
                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                .padding(3.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            TierOptionPill(
                label = "Fast",
                selected = selectedTierHint == "fast",
                onClick = { onSelectTierHint("fast") },
            )
            TierOptionPill(
                label = "Auto",
                selected = selectedTierHint == null,
                onClick = { onSelectTierHint(null) },
            )
            TierOptionPill(
                label = "Deep",
                selected = selectedTierHint == "deep",
                onClick = { onSelectTierHint("deep") },
            )
        }

        val effortCustom = selectedEffortHint != null
        Row(
            modifier = Modifier
                .heightIn(min = 48.dp)
                .clip(RoundedCornerShape(AuraRadius.Md))
                .background(if (effortCustom) c.primaryBg else c.surface)
                .border(1.dp, if (effortCustom) c.primaryBg else c.hairline, RoundedCornerShape(AuraRadius.Md))
                .clickable(role = Role.Button) { onSelectEffortHint(nextEffort) }
                .padding(horizontal = 12.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Icon(
                AuraIcons.Gauge,
                contentDescription = "Reasoning effort",
                tint = if (effortCustom) c.primaryFg else c.ink2,
                modifier = Modifier.size(15.dp),
            )
            Text(
                text = "Effort: $effortLabel",
                style = MaterialTheme.typography.labelMedium.copy(
                    fontWeight = if (effortCustom) FontWeight.SemiBold else FontWeight.Medium,
                ),
                color = if (effortCustom) c.primaryFg else c.ink2,
                maxLines = 1,
            )
        }

        if (selectedSkill.isNullOrBlank()) {
            Row(
                modifier = Modifier
                    .heightIn(min = 48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                    .clickable(role = Role.Button, onClick = onOpenSkillPicker)
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Icon(AuraIcons.Sparkles, contentDescription = null, tint = c.ink2, modifier = Modifier.size(15.dp))
                Text(
                    text = "Skill",
                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.Medium),
                    color = c.ink2,
                )
            }
        } else {
            Row(
                modifier = Modifier
                    .heightIn(min = 48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.primaryBg)
                    .clickable(role = Role.Button, onClick = onClearSkill)
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Icon(AuraIcons.Sparkles, contentDescription = null, tint = c.primaryFg, modifier = Modifier.size(14.dp))
                Text(
                    text = selectedSkill,
                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.primaryFg,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Icon(AuraIcons.Close, contentDescription = "Remove skill", tint = c.primaryFg, modifier = Modifier.size(13.dp))
            }
        }
    }
}

@Composable
private fun TierOptionPill(
    label: String,
    selected: Boolean,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    Box(
        modifier = Modifier
            .heightIn(min = 48.dp)
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(if (selected) c.primaryBg else c.surface)
            .clickable(role = Role.RadioButton, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 8.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = MaterialTheme.typography.labelMedium.copy(
                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
            ),
            color = if (selected) c.primaryFg else c.ink2,
        )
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
                Row(
                    modifier = Modifier
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .clickable(role = Role.Button) { onCopy(entry.lines.joinToString("\n")) }
                        .padding(horizontal = 10.dp, vertical = 4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Icon(AuraIcons.Copy, contentDescription = "Copy output", tint = c.ink2, modifier = Modifier.size(13.dp))
                    Text("Copy", style = MaterialTheme.typography.labelSmall, color = c.ink2)
                }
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
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .background(c.warnBg)
                            .border(1.dp, c.warn.copy(alpha = 0.35f), RoundedCornerShape(AuraRadius.Sm))
                            .clickable(role = Role.Button) { showUntrustedBody = !showUntrustedBody }
                            .padding(horizontal = 10.dp, vertical = 6.dp),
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
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.primaryBg)
                            .clickable(role = Role.Button) { onReviewAndConfirm(entry) }
                            .padding(horizontal = 14.dp, vertical = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally),
                    ) {
                        Icon(
                            imageVector = if (entry.unlockRequired) AuraIcons.Lock else AuraIcons.Shield,
                            contentDescription = null,
                            tint = c.primaryFg,
                            modifier = Modifier.size(16.dp),
                        )
                        Text(
                            text = "Review & Confirm",
                            style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                            color = c.primaryFg,
                        )
                    }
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
