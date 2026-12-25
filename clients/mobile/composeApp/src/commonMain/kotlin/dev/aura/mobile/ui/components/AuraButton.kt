package dev.aura.mobile.ui.components

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.disabled
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTokens
import dev.aura.mobile.ui.theme.LocalAuraColors
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

enum class AuraButtonStyle {
    Solid,
    Line,
    Ghost,
    Danger,
}

enum class AuraButtonSize {
    Row,
    Card,
}

@Immutable
data class AuraButtonSpec(
    val label: String,
    val style: AuraButtonStyle = AuraButtonStyle.Line,
    val size: AuraButtonSize = AuraButtonSize.Card,
    val busy: Boolean = false,
    val busyLabel: String? = null,
    val disabled: Boolean = false,
    val disabledReason: String? = null,
    val fullWidth: Boolean = false,
    val leadingIcon: ImageVector? = null,
    val contentDescription: String? = null,
)

@Immutable
internal data class AuraButtonMetrics(
    val visualHeight: Dp,
    val touchMinSize: Dp,
    val horizontalPadding: Dp,
    val iconSize: Dp,
)

@Immutable
internal data class AuraButtonVisuals(
    val background: Color,
    val foreground: Color,
    val border: Color,
    val fontWeight: FontWeight,
    val contentAlpha: Float,
)

@Immutable
internal data class AuraButtonAccessibility(
    val displayLabel: String,
    val disabledReason: String?,
    val isBlocked: Boolean,
    val stateDescription: String?,
    val contentDescription: String?,
)

@Stable
internal class AuraButtonActionGate {
    private var inFlightState by mutableStateOf(false)
    private var activeJob: Job? = null

    val isInFlight: Boolean
        get() = inFlightState

    fun tryInvoke(
        busy: Boolean,
        disabled: Boolean,
        action: () -> Unit,
    ): Boolean {
        if (busy || disabled || inFlightState || activeJob?.isActive == true) return false
        inFlightState = true
        return try {
            action()
            true
        } finally {
            inFlightState = false
        }
    }

    fun tryLaunch(
        scope: CoroutineScope,
        busy: Boolean,
        disabled: Boolean,
        action: suspend () -> Unit,
    ): Boolean {
        if (busy || disabled || inFlightState || activeJob?.isActive == true || !scope.isActive) {
            return false
        }
        inFlightState = true
        val launched = try {
            scope.launch {
                try {
                    action()
                } catch (e: CancellationException) {
                    throw e
                }
            }
        } catch (e: Throwable) {
            inFlightState = false
            throw e
        }
        activeJob = launched
        launched.invokeOnCompletion {
            if (activeJob === launched) {
                activeJob = null
            }
            inFlightState = false
        }
        if (launched.isCompleted) {
            if (activeJob === launched) {
                activeJob = null
            }
            inFlightState = false
        }
        return true
    }
}

internal fun resolveAuraMotionDurationMs(
    requestedMs: Int,
    reducedMotion: Boolean,
): Int = if (reducedMotion) 0 else requestedMs.coerceIn(0, AuraTokens.Motion.MaxMs)

@Composable
internal fun rememberAuraAnimatedColor(
    targetColor: Color,
    durationMs: Int,
    reducedMotion: Boolean,
    label: String,
): Color {
    val resolvedMs = resolveAuraMotionDurationMs(durationMs, reducedMotion)
    if (resolvedMs == 0) return targetColor
    val animated by animateColorAsState(
        targetValue = targetColor,
        animationSpec = tween(durationMillis = resolvedMs),
        label = label,
    )
    return animated
}

internal fun resolveAuraButtonMetrics(size: AuraButtonSize): AuraButtonMetrics = when (size) {
    AuraButtonSize.Row -> AuraButtonMetrics(
        visualHeight = AuraTokens.Control.RowHeight,
        touchMinSize = AuraTokens.Control.TouchMin,
        horizontalPadding = AuraSpacing.Md,
        iconSize = AuraIconSize.Sm,
    )
    AuraButtonSize.Card -> AuraButtonMetrics(
        visualHeight = AuraTokens.Control.CardHeight,
        touchMinSize = AuraTokens.Control.TouchMin,
        horizontalPadding = AuraSpacing.Xl,
        iconSize = AuraIconSize.Sm,
    )
}

internal fun resolveAuraButtonVisuals(
    style: AuraButtonStyle,
    colors: AuraColors,
    busy: Boolean,
    disabled: Boolean,
): AuraButtonVisuals {
    val alpha = when {
        busy -> 0.72f
        disabled -> 0.56f
        else -> 1f
    }
    return when (style) {
        AuraButtonStyle.Solid -> AuraButtonVisuals(
            background = colors.primaryBg,
            foreground = colors.primaryFg,
            border = Color.Transparent,
            fontWeight = FontWeight.SemiBold,
            contentAlpha = alpha,
        )
        AuraButtonStyle.Line -> AuraButtonVisuals(
            background = Color.Transparent,
            foreground = colors.ink,
            border = colors.hairlineStrong,
            fontWeight = FontWeight.Medium,
            contentAlpha = alpha,
        )
        AuraButtonStyle.Ghost -> AuraButtonVisuals(
            background = Color.Transparent,
            foreground = colors.ink2,
            border = Color.Transparent,
            fontWeight = FontWeight.Medium,
            contentAlpha = alpha,
        )
        AuraButtonStyle.Danger -> AuraButtonVisuals(
            background = Color.Transparent,
            foreground = colors.danger,
            border = colors.danger.copy(alpha = 0.4f),
            fontWeight = FontWeight.Medium,
            contentAlpha = alpha,
        )
    }
}

internal fun resolveAuraButtonAccessibility(spec: AuraButtonSpec): AuraButtonAccessibility {
    val trimmedBusy = spec.busyLabel?.trim()?.takeIf { it.isNotEmpty() }
    val trimmedReason = spec.disabledReason?.trim()?.takeIf { it.isNotEmpty() }
    val effectiveReason = if (spec.disabled) trimmedReason else null
    val displayLabel = if (spec.busy && trimmedBusy != null) trimmedBusy else spec.label
    val stateDesc = when {
        spec.busy -> "Busy"
        effectiveReason != null -> effectiveReason
        else -> null
    }
    return AuraButtonAccessibility(
        displayLabel = displayLabel,
        disabledReason = effectiveReason,
        isBlocked = spec.busy || spec.disabled,
        stateDescription = stateDesc,
        contentDescription = spec.contentDescription?.trim()?.takeIf { it.isNotEmpty() },
    )
}

@Composable
fun AuraButton(
    spec: AuraButtonSpec,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val gate = remember { AuraButtonActionGate() }
    val effectiveSpec = remember(spec, gate.isInFlight) {
        if (gate.isInFlight && !spec.busy) spec.copy(busy = true) else spec
    }
    AuraButtonContent(
        spec = effectiveSpec,
        onClick = { gate.tryInvoke(effectiveSpec.busy, effectiveSpec.disabled, onClick) },
        modifier = modifier,
    )
}

@Composable
fun AuraButton(
    spec: AuraButtonSpec,
    modifier: Modifier = Modifier,
    onClickSuspend: suspend () -> Unit,
) {
    val scope = rememberCoroutineScope()
    val gate = remember { AuraButtonActionGate() }
    val effectiveSpec = remember(spec, gate.isInFlight) {
        if (gate.isInFlight && !spec.busy) spec.copy(busy = true) else spec
    }
    AuraButtonContent(
        spec = effectiveSpec,
        onClick = { gate.tryLaunch(scope, effectiveSpec.busy, effectiveSpec.disabled, onClickSuspend) },
        modifier = modifier,
    )
}

@Composable
private fun AuraButtonContent(
    spec: AuraButtonSpec,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = LocalAuraColors.current
    val reducedMotion = rememberReducedMotionEnabled()
    val metrics = remember(spec.size) { resolveAuraButtonMetrics(spec.size) }
    val visuals = remember(spec.style, colors, spec.busy, spec.disabled) {
        resolveAuraButtonVisuals(spec.style, colors, spec.busy, spec.disabled)
    }
    val accessibility = remember(spec) { resolveAuraButtonAccessibility(spec) }

    val animatedBg = rememberAuraAnimatedColor(
        targetColor = visuals.background,
        durationMs = AuraTokens.Motion.FastMs,
        reducedMotion = reducedMotion,
        label = "aura-btn-bg",
    )
    val animatedFg = rememberAuraAnimatedColor(
        targetColor = visuals.foreground,
        durationMs = AuraTokens.Motion.FastMs,
        reducedMotion = reducedMotion,
        label = "aura-btn-fg",
    )
    val animatedBorder = rememberAuraAnimatedColor(
        targetColor = visuals.border,
        durationMs = AuraTokens.Motion.FastMs,
        reducedMotion = reducedMotion,
        label = "aura-btn-border",
    )

    val animatedVisuals = visuals.copy(
        background = animatedBg,
        foreground = animatedFg,
        border = animatedBorder,
    )

    if (accessibility.disabledReason == null) {
        AuraButtonHitbox(
            spec = spec,
            metrics = metrics,
            accessibility = accessibility,
            visuals = animatedVisuals,
            onClick = onClick,
            modifier = modifier,
        )
    } else {
        Column(
            modifier = modifier.then(if (spec.fullWidth) Modifier.fillMaxWidth() else Modifier),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
            horizontalAlignment = Alignment.Start,
        ) {
            AuraButtonHitbox(
                spec = spec,
                metrics = metrics,
                accessibility = accessibility,
                visuals = animatedVisuals,
                onClick = onClick,
            )
            Text(
                text = accessibility.disabledReason,
                style = MaterialTheme.typography.bodySmall,
                color = colors.ink2,
            )
        }
    }
}

@Composable
fun AuraButton(
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    style: AuraButtonStyle = AuraButtonStyle.Line,
    size: AuraButtonSize = AuraButtonSize.Card,
    busy: Boolean = false,
    busyLabel: String? = null,
    disabled: Boolean = false,
    disabledReason: String? = null,
    fullWidth: Boolean = false,
    leadingIcon: ImageVector? = null,
    contentDescription: String? = null,
) {
    AuraButton(
        spec = AuraButtonSpec(
            label = label,
            style = style,
            size = size,
            busy = busy,
            busyLabel = busyLabel,
            disabled = disabled,
            disabledReason = disabledReason,
            fullWidth = fullWidth,
            leadingIcon = leadingIcon,
            contentDescription = contentDescription,
        ),
        onClick = onClick,
        modifier = modifier,
    )
}

@Composable
private fun AuraButtonHitbox(
    spec: AuraButtonSpec,
    metrics: AuraButtonMetrics,
    accessibility: AuraButtonAccessibility,
    visuals: AuraButtonVisuals,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val shape = RoundedCornerShape(AuraRadius.Md)
    Box(
        modifier = modifier
            .then(if (spec.fullWidth) Modifier.fillMaxWidth() else Modifier.widthIn(min = metrics.touchMinSize))
            .heightIn(min = metrics.touchMinSize)
            .clickable(
                enabled = !accessibility.isBlocked,
                role = Role.Button,
                onClick = onClick,
            )
            .semantics(mergeDescendants = true) {
                if (accessibility.isBlocked) {
                    disabled()
                }
                val stateDesc = accessibility.stateDescription
                if (stateDesc != null) {
                    stateDescription = stateDesc
                }
                val desc = accessibility.contentDescription
                if (desc != null) {
                    contentDescription = desc
                }
            }
            .alpha(visuals.contentAlpha),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            modifier = Modifier
                .then(if (spec.fullWidth) Modifier.fillMaxWidth() else Modifier)
                .height(metrics.visualHeight)
                .clip(shape)
                .background(visuals.background)
                .then(if (visuals.border != Color.Transparent) Modifier.border(1.dp, visuals.border, shape) else Modifier)
                .padding(horizontal = metrics.horizontalPadding),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm, Alignment.CenterHorizontally),
        ) {
            val icon = spec.leadingIcon
            if (icon != null) {
                Icon(
                    imageVector = icon,
                    contentDescription = null,
                    tint = visuals.foreground,
                    modifier = Modifier.size(metrics.iconSize),
                )
            }
            Text(
                text = accessibility.displayLabel,
                style = MaterialTheme.typography.labelLarge.copy(fontWeight = visuals.fontWeight),
                color = visuals.foreground,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}
