package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTokens
import dev.aura.mobile.ui.theme.LocalAuraColors

enum class AuraListRowState {
    Normal,
    Failed,
    NeedsYou,
}

@Immutable
data class AuraListRowTrailingAction(
    val label: String,
    val onClick: () -> Unit,
    val style: AuraButtonStyle = AuraButtonStyle.Line,
    val busy: Boolean = false,
    val busyLabel: String? = null,
    val disabled: Boolean = false,
    val disabledReason: String? = null,
    val contentDescription: String? = null,
)

@Immutable
data class AuraListRowModel(
    val title: String,
    val meta: String? = null,
    val state: AuraListRowState = AuraListRowState.Normal,
    val statusLabel: String? = null,
    val leadingIcon: ImageVector? = null,
    val contentDescription: String? = null,
)

@Immutable
internal data class AuraListRowPresentation(
    val containerColor: Color,
    val showTopDivider: Boolean,
    val horizontalPadding: Dp,
    val statusLabel: String?,
    val statusColor: Color?,
    val statusIcon: ImageVector?,
)

internal fun resolveAuraListRowPresentation(
    state: AuraListRowState,
    statusLabel: String?,
    colors: AuraColors,
): AuraListRowPresentation {
    val customLabel = statusLabel?.trim()?.takeIf { it.isNotEmpty() }
    return when (state) {
        AuraListRowState.Normal -> AuraListRowPresentation(
            containerColor = Color.Transparent,
            showTopDivider = true,
            horizontalPadding = AuraSpacing.Xs,
            statusLabel = null,
            statusColor = null,
            statusIcon = null,
        )
        AuraListRowState.Failed -> AuraListRowPresentation(
            containerColor = colors.dangerBg,
            showTopDivider = false,
            horizontalPadding = AuraSpacing.Md,
            statusLabel = customLabel ?: "Failed",
            statusColor = colors.danger,
            statusIcon = AuraIcons.AlertTriangle,
        )
        AuraListRowState.NeedsYou -> AuraListRowPresentation(
            containerColor = colors.warnBg,
            showTopDivider = false,
            horizontalPadding = AuraSpacing.Md,
            statusLabel = customLabel ?: "Needs you",
            statusColor = colors.warn,
            statusIcon = AuraIcons.Shield,
        )
    }
}

@Composable
fun AuraListRow(
    model: AuraListRowModel,
    modifier: Modifier = Modifier,
    onClick: (() -> Unit)? = null,
    action: AuraListRowTrailingAction? = null,
) {
    val colors = LocalAuraColors.current
    val reducedMotion = rememberReducedMotionEnabled()
    val presentation = remember(model.state, model.statusLabel, colors) {
        resolveAuraListRowPresentation(model.state, model.statusLabel, colors)
    }
    val containerBg = rememberAuraAnimatedColor(
        targetColor = presentation.containerColor,
        durationMs = AuraTokens.Motion.FastMs,
        reducedMotion = reducedMotion,
        label = "aura-list-row-bg",
    )
    val rowShape = RoundedCornerShape(AuraRadius.Md)
    val groupDesc = if (onClick == null) {
        model.contentDescription?.trim()?.takeIf { it.isNotEmpty() }
    } else {
        null
    }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .then(
                if (groupDesc != null) {
                    Modifier.semantics { contentDescription = groupDesc }
                } else {
                    Modifier
                },
            ),
    ) {
        if (presentation.showTopDivider) {
            HorizontalDivider(thickness = 1.dp, color = colors.hairline)
        }
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = AuraTokens.Control.TouchMin)
                .clip(rowShape)
                .background(containerBg)
                .padding(horizontal = presentation.horizontalPadding, vertical = AuraSpacing.Sm),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            AuraListRowBody(
                model = model,
                presentation = presentation,
                colors = colors,
                onClick = onClick,
                modifier = Modifier.weight(1f),
            )
            if (action != null) {
                AuraButton(
                    spec = AuraButtonSpec(
                        label = action.label,
                        style = action.style,
                        size = AuraButtonSize.Row,
                        busy = action.busy,
                        busyLabel = action.busyLabel,
                        disabled = action.disabled,
                        disabledReason = action.disabledReason,
                        contentDescription = action.contentDescription,
                    ),
                    onClick = action.onClick,
                )
            }
        }
    }
}

@Composable
fun AuraListRow(
    title: String,
    modifier: Modifier = Modifier,
    meta: String? = null,
    state: AuraListRowState = AuraListRowState.Normal,
    statusLabel: String? = null,
    leadingIcon: ImageVector? = null,
    onClick: (() -> Unit)? = null,
    action: AuraListRowTrailingAction? = null,
    contentDescription: String? = null,
) {
    AuraListRow(
        model = AuraListRowModel(
            title = title,
            meta = meta,
            state = state,
            statusLabel = statusLabel,
            leadingIcon = leadingIcon,
            contentDescription = contentDescription,
        ),
        modifier = modifier,
        onClick = onClick,
        action = action,
    )
}

@Composable
private fun AuraListRowIconBox(
    icon: ImageVector,
    colors: AuraColors,
) {
    Box(
        modifier = Modifier
            .size(36.dp)
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(colors.surface2),
        contentAlignment = Alignment.Center,
    ) {
        Icon(
            imageVector = icon,
            contentDescription = null,
            tint = colors.ink,
            modifier = Modifier.size(AuraIconSize.Lg),
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun AuraListRowBody(
    model: AuraListRowModel,
    presentation: AuraListRowPresentation,
    colors: AuraColors,
    onClick: (() -> Unit)?,
    modifier: Modifier = Modifier,
) {
    val desc = model.contentDescription?.trim()?.takeIf { it.isNotEmpty() }
    val bodyModifier = if (onClick != null) {
        modifier
            .heightIn(min = AuraTokens.Control.TouchMin)
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .clickable(role = Role.Button, onClick = onClick)
            .semantics(mergeDescendants = true) {
                if (desc != null) {
                    contentDescription = desc
                }
            }
    } else {
        modifier.semantics(mergeDescendants = true) {}
    }

    Box(
        modifier = bodyModifier,
        contentAlignment = Alignment.CenterStart,
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            val icon = model.leadingIcon
            if (icon != null) {
                AuraListRowIconBox(icon = icon, colors = colors)
            }
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
            ) {
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                    verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
                ) {
                    Text(
                        text = model.title,
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = colors.ink,
                    )
                    val statusLabel = presentation.statusLabel
                    val statusColor = presentation.statusColor
                    val statusIcon = presentation.statusIcon
                    if (statusLabel != null && statusColor != null && statusIcon != null) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
                        ) {
                            Icon(
                                imageVector = statusIcon,
                                contentDescription = null,
                                tint = statusColor,
                                modifier = Modifier.size(AuraIconSize.Xs),
                            )
                            Text(
                                text = statusLabel,
                                style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
                                color = statusColor,
                            )
                        }
                    }
                }
                val meta = model.meta
                if (!meta.isNullOrBlank()) {
                    Text(
                        text = meta,
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.ink2,
                    )
                }
            }
        }
    }
}
