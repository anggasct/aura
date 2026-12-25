package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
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
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.path
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTokens
import dev.aura.mobile.ui.theme.LocalAuraColors

@Immutable
data class AuraEmptyStateAction(
    val label: String,
    val onClick: () -> Unit,
    val busy: Boolean = false,
    val busyLabel: String? = null,
    val disabled: Boolean = false,
    val disabledReason: String? = null,
)

enum class AuraLoadErrorVariant {
    Failed,
    Offline,
}

@Immutable
internal data class AuraSkeletonRowWidths(
    val primaryFraction: Float,
    val secondaryFraction: Float,
)

@Immutable
internal data class AuraLoadErrorPresentation(
    val badgeLabel: String,
    val title: String,
    val surfaceColor: Color,
    val borderColor: Color,
    val badgeBgColor: Color,
    val accentInkColor: Color,
    val icon: ImageVector,
    val liveRegionMode: LiveRegionMode,
    val lastUpdatedLabel: String?,
)

@Immutable
internal data class AuraEmptyStateVisuals(
    val surfaceColor: Color,
    val borderColor: Color,
    val iconTint: Color,
)

private val SkeletonRowPatterns: List<AuraSkeletonRowWidths> = listOf(
    AuraSkeletonRowWidths(primaryFraction = 0.72f, secondaryFraction = 0.38f),
    AuraSkeletonRowWidths(primaryFraction = 0.54f, secondaryFraction = 0.54f),
    AuraSkeletonRowWidths(primaryFraction = 0.72f, secondaryFraction = 0.38f),
)

internal fun resolveSkeletonRows(requestedRows: Int): List<AuraSkeletonRowWidths> {
    val safeCount = requestedRows.coerceAtLeast(1)
    return List(safeCount) { index ->
        SkeletonRowPatterns[index % SkeletonRowPatterns.size]
    }
}

internal fun resolveEmptyStateVisuals(colors: AuraColors): AuraEmptyStateVisuals = AuraEmptyStateVisuals(
    surfaceColor = colors.surface,
    borderColor = colors.hairline,
    iconTint = colors.ink2,
)

internal fun resolveLoadErrorPresentation(
    variant: AuraLoadErrorVariant,
    title: String?,
    lastUpdated: String?,
    colors: AuraColors,
): AuraLoadErrorPresentation {
    val customTitle = title?.trim()?.takeIf { it.isNotEmpty() }
    val trimmedLastUpdated = lastUpdated?.trim()?.takeIf { it.isNotEmpty() }
    return when (variant) {
        AuraLoadErrorVariant.Failed -> AuraLoadErrorPresentation(
            badgeLabel = "Problem loading",
            title = customTitle ?: "Couldn't load this right now",
            surfaceColor = colors.surface,
            borderColor = colors.danger.copy(alpha = 0.4f),
            badgeBgColor = colors.dangerBg,
            accentInkColor = colors.danger,
            icon = AuraIcons.AlertTriangle,
            liveRegionMode = LiveRegionMode.Assertive,
            lastUpdatedLabel = null,
        )
        AuraLoadErrorVariant.Offline -> AuraLoadErrorPresentation(
            badgeLabel = "Offline",
            title = customTitle ?: "Can't reach Aura",
            surfaceColor = colors.bgAttention,
            borderColor = colors.warn.copy(alpha = 0.45f),
            badgeBgColor = colors.warnBg,
            accentInkColor = colors.warn,
            icon = WifiOffIcon,
            liveRegionMode = LiveRegionMode.Polite,
            lastUpdatedLabel = trimmedLastUpdated?.let { "Last updated $it" },
        )
    }
}

@Composable
fun AuraSkeleton(
    modifier: Modifier = Modifier,
    rows: Int = 3,
    showAvatar: Boolean = true,
    label: String = "Loading",
) {
    val colors = LocalAuraColors.current
    val reducedMotion = rememberReducedMotionEnabled()
    val rowSpecs = remember(rows) { resolveSkeletonRows(rows) }
    val barColor = rememberAuraAnimatedColor(
        targetColor = colors.surface2,
        durationMs = AuraTokens.Motion.NormalMs,
        reducedMotion = reducedMotion,
        label = "skeleton-bar",
    )

    Column(
        modifier = modifier
            .fillMaxWidth()
            .semantics(mergeDescendants = true) {
                contentDescription = label
                stateDescription = "Loading"
                liveRegion = LiveRegionMode.Polite
            },
    ) {
        rowSpecs.forEach { widths ->
            AuraSkeletonRow(
                widths = widths,
                showAvatar = showAvatar,
                dividerColor = colors.hairline,
                barColor = barColor,
            )
        }
    }
}

@Composable
private fun AuraSkeletonRow(
    widths: AuraSkeletonRowWidths,
    showAvatar: Boolean,
    dividerColor: Color,
    barColor: Color,
) {
    val blockShape = RoundedCornerShape(AuraRadius.Sm)
    Column(modifier = Modifier.fillMaxWidth()) {
        HorizontalDivider(thickness = 1.dp, color = dividerColor)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = AuraTokens.Control.CardHeight + AuraSpacing.Lg)
                .padding(vertical = AuraSpacing.Sm),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            if (showAvatar) {
                Box(
                    modifier = Modifier
                        .size(36.dp)
                        .clip(blockShape)
                        .background(barColor),
                )
            }
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth(widths.primaryFraction)
                        .height(AuraSpacing.Md)
                        .clip(blockShape)
                        .background(barColor),
                )
                Box(
                    modifier = Modifier
                        .fillMaxWidth(widths.secondaryFraction)
                        .height(AuraSpacing.Md)
                        .clip(blockShape)
                        .background(barColor),
                )
            }
        }
    }
}

@Composable
fun AuraEmptyState(
    title: String,
    modifier: Modifier = Modifier,
    description: String? = null,
    icon: ImageVector? = null,
    action: AuraEmptyStateAction? = null,
) {
    val colors = LocalAuraColors.current
    val visuals = remember(colors) { resolveEmptyStateVisuals(colors) }
    val shape = RoundedCornerShape(AuraRadius.Lg)

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(visuals.surfaceColor)
            .border(1.dp, visuals.borderColor, shape)
            .padding(AuraSpacing.Xl),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
            verticalAlignment = Alignment.Top,
        ) {
            Icon(
                imageVector = icon ?: EmptyUsersIcon,
                contentDescription = null,
                tint = visuals.iconTint,
                modifier = Modifier
                    .padding(top = AuraSpacing.Xs)
                    .size(AuraIconSize.Lg),
            )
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
                if (!description.isNullOrBlank()) {
                    Text(
                        text = description,
                        style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.Normal),
                        color = colors.ink2,
                    )
                }
            }
        }
        if (action != null) {
            AuraButton(
                spec = AuraButtonSpec(
                    label = action.label,
                    style = AuraButtonStyle.Line,
                    size = AuraButtonSize.Card,
                    busy = action.busy,
                    busyLabel = action.busyLabel,
                    disabled = action.disabled,
                    disabledReason = action.disabledReason,
                ),
                onClick = action.onClick,
            )
        }
    }
}

@Composable
fun AuraLoadError(
    modifier: Modifier = Modifier,
    variant: AuraLoadErrorVariant = AuraLoadErrorVariant.Failed,
    title: String? = null,
    description: String? = null,
    lastUpdated: String? = null,
    retryLabel: String = "Try again",
    retryBusy: Boolean = false,
    onRetry: (() -> Unit)? = null,
) {
    val colors = LocalAuraColors.current
    val reducedMotion = rememberReducedMotionEnabled()
    val presentation = remember(variant, title, lastUpdated, colors) {
        resolveLoadErrorPresentation(variant, title, lastUpdated, colors)
    }
    val surfaceColor = rememberAuraAnimatedColor(
        targetColor = presentation.surfaceColor,
        durationMs = AuraTokens.Motion.NormalMs,
        reducedMotion = reducedMotion,
        label = "load-error-surface",
    )
    val borderColor = rememberAuraAnimatedColor(
        targetColor = presentation.borderColor,
        durationMs = AuraTokens.Motion.NormalMs,
        reducedMotion = reducedMotion,
        label = "load-error-border",
    )
    val shape = RoundedCornerShape(AuraRadius.Lg)

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(surfaceColor)
            .border(1.dp, borderColor, shape)
            .semantics { liveRegion = presentation.liveRegionMode }
            .padding(AuraSpacing.Xl),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        AuraLoadErrorHeader(
            presentation = presentation,
            description = description,
            colors = colors,
        )
        if (onRetry != null) {
            AuraButton(
                spec = AuraButtonSpec(
                    label = retryLabel,
                    style = AuraButtonStyle.Solid,
                    size = AuraButtonSize.Card,
                    busy = retryBusy,
                ),
                onClick = onRetry,
            )
        }
    }
}

@Composable
private fun AuraLoadErrorHeader(
    presentation: AuraLoadErrorPresentation,
    description: String?,
    colors: AuraColors,
) {
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        verticalAlignment = Alignment.Top,
    ) {
        Icon(
            imageVector = presentation.icon,
            contentDescription = null,
            tint = presentation.accentInkColor,
            modifier = Modifier
                .padding(top = AuraSpacing.Xs)
                .size(AuraIconSize.Lg),
        )
        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
        ) {
            Box(
                modifier = Modifier
                    .clip(RoundedCornerShape(AuraRadius.Pill))
                    .background(presentation.badgeBgColor)
                    .padding(horizontal = AuraSpacing.Sm, vertical = AuraSpacing.Xs),
            ) {
                Text(
                    text = presentation.badgeLabel,
                    style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
                    color = presentation.accentInkColor,
                )
            }
            Text(
                text = presentation.title,
                style = MaterialTheme.typography.titleMedium,
                color = colors.ink,
                modifier = Modifier.semantics { heading() },
            )
            if (!description.isNullOrBlank()) {
                Text(
                    text = description,
                    style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.Normal),
                    color = colors.ink2,
                )
            }
            val updated = presentation.lastUpdatedLabel
            if (updated != null) {
                Text(
                    text = updated,
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.ink3,
                )
            }
        }
    }
}

private val WifiOffIcon: ImageVector by lazy {
    ImageVector.Builder(
        name = "WifiOff",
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
            moveTo(3f, 3f)
            lineTo(21f, 21f)
            moveTo(8.5f, 15.5f)
            curveTo(10.4f, 13.7f, 13.6f, 13.7f, 15.5f, 15.5f)
            moveTo(5.5f, 12.2f)
            curveTo(6.7f, 11.1f, 8.1f, 10.3f, 9.5f, 9.9f)
            moveTo(14.5f, 9.9f)
            curveTo(15.9f, 10.3f, 17.3f, 11.1f, 18.5f, 12.2f)
            moveTo(12f, 19f)
            lineTo(12.01f, 19f)
        }
    }.build()
}

private val EmptyUsersIcon: ImageVector by lazy {
    ImageVector.Builder(
        name = "EmptyUsers",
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
            moveTo(9f, 7f)
            arcTo(3f, 3f, 0f, true, true, 8.99f, 7f)
            moveTo(3f, 19f)
            curveTo(3f, 16.2f, 5.7f, 14f, 9f, 14f)
            curveTo(12.3f, 14f, 15f, 16.2f, 15f, 19f)
            moveTo(16f, 8f)
            arcTo(2.5f, 2.5f, 0f, true, true, 15.99f, 8f)
            moveTo(17f, 14.3f)
            curveTo(19.3f, 14.8f, 21f, 16.7f, 21f, 19f)
        }
    }.build()
}
