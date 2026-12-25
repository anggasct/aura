package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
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
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.path
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTokens
import dev.aura.mobile.ui.theme.LocalAuraColors

enum class AttentionCardKind {
    Question,
    Permission,
}

enum class AttentionSecondaryStyle {
    Line,
    Ghost,
    Danger,
}

@Immutable
data class AttentionAction(
    val label: String,
    val onClick: () -> Unit,
    val busy: Boolean = false,
    val busyLabel: String? = null,
    val disabled: Boolean = false,
    val disabledReason: String? = null,
    val contentDescription: String? = null,
)

@Immutable
data class AttentionSecondaryAction(
    val label: String,
    val onClick: () -> Unit,
    val style: AttentionSecondaryStyle = AttentionSecondaryStyle.Line,
    val busy: Boolean = false,
    val busyLabel: String? = null,
    val disabled: Boolean = false,
    val disabledReason: String? = null,
    val contentDescription: String? = null,
)

@Immutable
data class AttentionCardModel(
    val kind: AttentionCardKind,
    val title: String,
    val body: String? = null,
    val source: String? = null,
    val badgeLabel: String? = null,
    val details: List<String> = emptyList(),
    val helperText: String? = null,
    val primaryAction: AttentionAction? = null,
    val secondaryActions: List<AttentionSecondaryAction> = emptyList(),
)

@Immutable
internal data class AttentionCardPresentation(
    val badgeLabel: String,
    val icon: ImageVector,
    val surfaceColor: Color,
    val borderColor: Color,
    val badgeBgColor: Color,
    val accentInkColor: Color,
    val solidActionCount: Int,
)

internal fun AttentionSecondaryStyle.toButtonStyle(): AuraButtonStyle = when (this) {
    AttentionSecondaryStyle.Line -> AuraButtonStyle.Line
    AttentionSecondaryStyle.Ghost -> AuraButtonStyle.Ghost
    AttentionSecondaryStyle.Danger -> AuraButtonStyle.Danger
}

internal fun resolveAttentionCardPresentation(
    model: AttentionCardModel,
    colors: AuraColors,
): AttentionCardPresentation {
    val customBadge = model.badgeLabel?.trim()?.takeIf { it.isNotEmpty() }
    val defaultBadge = when (model.kind) {
        AttentionCardKind.Question -> "Question"
        AttentionCardKind.Permission -> "Permission needed"
    }
    val icon = when (model.kind) {
        AttentionCardKind.Question -> QuestionBubbleIcon
        AttentionCardKind.Permission -> AuraIcons.Shield
    }
    return AttentionCardPresentation(
        badgeLabel = customBadge ?: defaultBadge,
        icon = icon,
        surfaceColor = colors.bgAttention,
        borderColor = colors.warn,
        badgeBgColor = colors.warnBg,
        accentInkColor = colors.warn,
        solidActionCount = if (model.primaryAction != null) 1 else 0,
    )
}

@Composable
fun AttentionCard(
    model: AttentionCardModel,
    modifier: Modifier = Modifier,
) {
    val colors = LocalAuraColors.current
    val reducedMotion = rememberReducedMotionEnabled()
    val presentation = remember(model, colors) { resolveAttentionCardPresentation(model, colors) }
    val surfaceColor = rememberAuraAnimatedColor(
        targetColor = presentation.surfaceColor,
        durationMs = AuraTokens.Motion.NormalMs,
        reducedMotion = reducedMotion,
        label = "attention-card-surface",
    )
    val borderColor = rememberAuraAnimatedColor(
        targetColor = presentation.borderColor,
        durationMs = AuraTokens.Motion.NormalMs,
        reducedMotion = reducedMotion,
        label = "attention-card-border",
    )
    val shape = RoundedCornerShape(AuraRadius.Lg)

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(surfaceColor)
            .border(1.5.dp, borderColor, shape)
            .padding(horizontal = AuraSpacing.Xl, vertical = AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        AttentionCardChromeHeader(
            badgeLabel = presentation.badgeLabel,
            icon = presentation.icon,
            source = model.source,
            badgeBgColor = presentation.badgeBgColor,
            accentInkColor = presentation.accentInkColor,
            colors = colors,
        )
        AttentionCardPlainBody(
            icon = presentation.icon,
            accentInkColor = presentation.accentInkColor,
            title = model.title,
            body = model.body,
            details = model.details,
            colors = colors,
        )
        if (model.primaryAction != null || model.secondaryActions.isNotEmpty()) {
            AttentionCardActionsRow(
                primaryAction = model.primaryAction,
                secondaryActions = model.secondaryActions,
            )
        }
        val helper = model.helperText
        if (!helper.isNullOrBlank()) {
            Text(
                text = helper,
                style = MaterialTheme.typography.bodySmall,
                color = colors.ink2,
            )
        }
    }
}

@Composable
private fun AttentionCardChromeHeader(
    badgeLabel: String,
    icon: ImageVector,
    source: String?,
    badgeBgColor: Color,
    accentInkColor: Color,
    colors: AuraColors,
) {
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Row(
            modifier = Modifier
                .clip(RoundedCornerShape(AuraRadius.Pill))
                .background(badgeBgColor)
                .padding(horizontal = AuraSpacing.Sm, vertical = AuraSpacing.Xs),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
        ) {
            Icon(
                imageVector = icon,
                contentDescription = null,
                tint = accentInkColor,
                modifier = Modifier.size(AuraIconSize.Xs),
            )
            Text(
                text = badgeLabel,
                style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
                color = accentInkColor,
            )
        }
        if (!source.isNullOrBlank()) {
            Text(
                text = source,
                style = MaterialTheme.typography.bodySmall,
                color = colors.ink2,
                textAlign = TextAlign.End,
                modifier = Modifier.weight(1f),
            )
        }
    }
}

@Composable
private fun AttentionCardPlainBody(
    icon: ImageVector,
    accentInkColor: Color,
    title: String,
    body: String?,
    details: List<String>,
    colors: AuraColors,
) {
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        verticalAlignment = Alignment.Top,
    ) {
        Box(
            modifier = Modifier.padding(top = AuraSpacing.Xs),
            contentAlignment = Alignment.Center,
        ) {
            Icon(
                imageVector = icon,
                contentDescription = null,
                tint = accentInkColor,
                modifier = Modifier.size(AuraIconSize.Lg),
            )
        }
        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
        ) {
            Text(
                text = title,
                style = MaterialTheme.typography.titleMedium,
                color = colors.ink,
                modifier = Modifier.semantics { heading() },
            )
            if (!body.isNullOrBlank()) {
                Text(
                    text = body,
                    style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.Normal),
                    color = colors.ink2,
                )
            }
            if (details.isNotEmpty()) {
                Column(
                    modifier = Modifier.padding(top = AuraSpacing.Xs),
                    verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
                ) {
                    details.forEach { line ->
                        Text(
                            text = "• $line",
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.ink2,
                        )
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun AttentionCardActionsRow(
    primaryAction: AttentionAction?,
    secondaryActions: List<AttentionSecondaryAction>,
) {
    FlowRow(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        secondaryActions.forEach { action ->
            AuraButton(
                spec = AuraButtonSpec(
                    label = action.label,
                    style = action.style.toButtonStyle(),
                    size = AuraButtonSize.Card,
                    busy = action.busy,
                    busyLabel = action.busyLabel,
                    disabled = action.disabled,
                    disabledReason = action.disabledReason,
                    contentDescription = action.contentDescription,
                ),
                onClick = action.onClick,
            )
        }
        if (primaryAction != null) {
            AuraButton(
                spec = AuraButtonSpec(
                    label = primaryAction.label,
                    style = AuraButtonStyle.Solid,
                    size = AuraButtonSize.Card,
                    busy = primaryAction.busy,
                    busyLabel = primaryAction.busyLabel,
                    disabled = primaryAction.disabled,
                    disabledReason = primaryAction.disabledReason,
                    contentDescription = primaryAction.contentDescription,
                ),
                onClick = primaryAction.onClick,
            )
        }
    }
}

private val QuestionBubbleIcon: ImageVector by lazy {
    ImageVector.Builder(
        name = "QuestionBubble",
        defaultWidth = 24.dp,
        defaultHeight = 24.dp,
        viewportWidth = 24f,
        viewportHeight = 24f,
    ).apply {
        path(
            stroke = SolidColor(Color.Black),
            strokeLineWidth = 1.7f,
            strokeLineCap = StrokeCap.Round,
            strokeLineJoin = StrokeJoin.Round,
        ) {
            moveTo(20f, 14f)
            curveTo(20f, 15.1f, 19.1f, 16f, 18f, 16f)
            lineTo(8f, 16f)
            lineTo(4f, 20f)
            lineTo(4f, 6f)
            curveTo(4f, 4.9f, 4.9f, 4f, 6f, 4f)
            lineTo(18f, 4f)
            curveTo(19.1f, 4f, 20f, 4.9f, 20f, 6f)
            close()
        }
    }.build()
}
