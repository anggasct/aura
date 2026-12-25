package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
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
import androidx.compose.foundation.shape.CircleShape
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
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTokens
import dev.aura.mobile.ui.theme.LocalAuraColors

enum class WorkCardState {
    Working,
    Queued,
    NeedsYou,
    Checking,
    ChangesReady,
    Done,
    Partial,
    Mixed,
    PausedLimit,
    Failed,
    Cancelled,
}

enum class WorkTaskState {
    Waiting,
    Starting,
    Running,
    NeedsYou,
    Paused,
    Done,
    Failed,
    Cancelled,
    Skipped,
}

enum class WorkCardCheckStatus {
    Approved,
    ChangesRequested,
    Unavailable,
}

enum class WorkCardSecondaryStyle {
    Line,
    Ghost,
    Danger,
}

@Immutable
data class WorkCardTask(
    val id: String,
    val title: String,
    val state: WorkTaskState,
    val personaName: String? = null,
    val detail: String? = null,
    val statusLabel: String? = null,
    val isPrivate: Boolean = false,
    val onSelect: (() -> Unit)? = null,
)

@Immutable
data class WorkCardAction(
    val label: String,
    val onClick: () -> Unit,
    val busy: Boolean = false,
    val busyLabel: String? = null,
    val disabled: Boolean = false,
    val disabledReason: String? = null,
    val contentDescription: String? = null,
)

@Immutable
data class WorkCardSecondaryAction(
    val label: String,
    val onClick: () -> Unit,
    val style: WorkCardSecondaryStyle = WorkCardSecondaryStyle.Line,
    val busy: Boolean = false,
    val busyLabel: String? = null,
    val disabled: Boolean = false,
    val disabledReason: String? = null,
    val contentDescription: String? = null,
)

@Immutable
data class WorkCardHeaderAction(
    val label: String,
    val onClick: () -> Unit,
    val contentDescription: String? = null,
)

@Immutable
data class WorkCardModel(
    val title: String,
    val state: WorkCardState,
    val stateLabel: String? = null,
    val summary: String? = null,
    val progressLabel: String? = null,
    val costLabel: String? = null,
    val checkStatus: WorkCardCheckStatus? = null,
    val checkSummary: String? = null,
    val isPrivate: Boolean = false,
    val tasks: List<WorkCardTask> = emptyList(),
    val headerAction: WorkCardHeaderAction? = null,
    val primaryAction: WorkCardAction? = null,
    val secondaryActions: List<WorkCardSecondaryAction> = emptyList(),
)

@Immutable
internal data class WorkStatusPresentation(
    val label: String,
    val color: Color,
    val icon: ImageVector?,
    val showLiveDot: Boolean,
)

@Immutable
internal data class WorkCheckPresentation(
    val label: String,
    val color: Color,
    val icon: ImageVector,
)

@Immutable
internal data class WorkCardSurfaceColors(
    val background: Color,
    val border: Color,
)

internal const val WORK_PRIVATE_LABEL: String = "Kept on this computer"

internal fun WorkCardSecondaryStyle.toButtonStyle(): AuraButtonStyle = when (this) {
    WorkCardSecondaryStyle.Line -> AuraButtonStyle.Line
    WorkCardSecondaryStyle.Ghost -> AuraButtonStyle.Ghost
    WorkCardSecondaryStyle.Danger -> AuraButtonStyle.Danger
}

internal fun resolveWorkCardSurfaceColors(
    state: WorkCardState,
    colors: AuraColors,
): WorkCardSurfaceColors = when (state) {
    WorkCardState.NeedsYou,
    WorkCardState.PausedLimit,
    -> WorkCardSurfaceColors(
        background = colors.bgAttention,
        border = colors.warn,
    )
    WorkCardState.Failed -> WorkCardSurfaceColors(
        background = colors.surface,
        border = colors.danger.copy(alpha = 0.4f),
    )
    WorkCardState.Working,
    WorkCardState.Queued,
    WorkCardState.Checking,
    WorkCardState.ChangesReady,
    WorkCardState.Done,
    WorkCardState.Partial,
    WorkCardState.Mixed,
    WorkCardState.Cancelled,
    -> WorkCardSurfaceColors(
        background = colors.surface,
        border = colors.hairline,
    )
}

internal fun resolveWorkGroupStatus(
    state: WorkCardState,
    override: String?,
    colors: AuraColors,
): WorkStatusPresentation {
    val custom = override?.trim()?.takeIf { it.isNotEmpty() }
    return when (state) {
        WorkCardState.Working -> WorkStatusPresentation(
            label = custom ?: "Working",
            color = colors.ok,
            icon = null,
            showLiveDot = true,
        )
        WorkCardState.Queued -> WorkStatusPresentation(
            label = custom ?: "Starts in a moment",
            color = colors.ink2,
            icon = AuraIcons.Clock,
            showLiveDot = false,
        )
        WorkCardState.NeedsYou -> WorkStatusPresentation(
            label = custom ?: "Needs you",
            color = colors.warn,
            icon = AuraIcons.Shield,
            showLiveDot = false,
        )
        WorkCardState.Checking -> WorkStatusPresentation(
            label = custom ?: "Checking",
            color = colors.ink2,
            icon = AuraIcons.Search,
            showLiveDot = false,
        )
        WorkCardState.ChangesReady -> WorkStatusPresentation(
            label = custom ?: "Changes ready",
            color = colors.ok,
            icon = WorkCheckCircleIcon,
            showLiveDot = false,
        )
        WorkCardState.Done -> WorkStatusPresentation(
            label = custom ?: "Done",
            color = colors.ok,
            icon = WorkCheckCircleIcon,
            showLiveDot = false,
        )
        WorkCardState.Partial,
        WorkCardState.Mixed,
        -> WorkStatusPresentation(
            label = custom ?: "Partially ready",
            color = colors.warn,
            icon = AuraIcons.AlertTriangle,
            showLiveDot = false,
        )
        WorkCardState.PausedLimit -> WorkStatusPresentation(
            label = custom ?: "Paused at limit",
            color = colors.warn,
            icon = AuraIcons.Pause,
            showLiveDot = false,
        )
        WorkCardState.Failed -> WorkStatusPresentation(
            label = custom ?: "Failed",
            color = colors.danger,
            icon = AuraIcons.AlertTriangle,
            showLiveDot = false,
        )
        WorkCardState.Cancelled -> WorkStatusPresentation(
            label = custom ?: "Stopped",
            color = colors.ink2,
            icon = WorkStopCircleIcon,
            showLiveDot = false,
        )
    }
}

internal fun resolveWorkTaskStatus(
    state: WorkTaskState,
    override: String?,
    colors: AuraColors,
): WorkStatusPresentation {
    val custom = override?.trim()?.takeIf { it.isNotEmpty() }
    return when (state) {
        WorkTaskState.Running -> WorkStatusPresentation(
            label = custom ?: "Working",
            color = colors.ok,
            icon = null,
            showLiveDot = true,
        )
        WorkTaskState.Starting -> WorkStatusPresentation(
            label = custom ?: "Starting",
            color = colors.ok,
            icon = null,
            showLiveDot = true,
        )
        WorkTaskState.Waiting -> WorkStatusPresentation(
            label = custom ?: "Waiting",
            color = colors.ink2,
            icon = AuraIcons.Clock,
            showLiveDot = false,
        )
        WorkTaskState.NeedsYou -> WorkStatusPresentation(
            label = custom ?: "Needs you",
            color = colors.warn,
            icon = AuraIcons.Shield,
            showLiveDot = false,
        )
        WorkTaskState.Paused -> WorkStatusPresentation(
            label = custom ?: "Paused",
            color = colors.warn,
            icon = AuraIcons.Pause,
            showLiveDot = false,
        )
        WorkTaskState.Done -> WorkStatusPresentation(
            label = custom ?: "Done",
            color = colors.ok,
            icon = WorkCheckCircleIcon,
            showLiveDot = false,
        )
        WorkTaskState.Failed -> WorkStatusPresentation(
            label = custom ?: "Failed",
            color = colors.danger,
            icon = AuraIcons.AlertTriangle,
            showLiveDot = false,
        )
        WorkTaskState.Cancelled -> WorkStatusPresentation(
            label = custom ?: "Stopped",
            color = colors.ink2,
            icon = WorkStopCircleIcon,
            showLiveDot = false,
        )
        WorkTaskState.Skipped -> WorkStatusPresentation(
            label = custom ?: "Skipped",
            color = colors.ink2,
            icon = WorkSkipCircleIcon,
            showLiveDot = false,
        )
    }
}

internal fun resolveWorkCheckPresentation(
    status: WorkCardCheckStatus,
    colors: AuraColors,
): WorkCheckPresentation = when (status) {
    WorkCardCheckStatus.Approved -> WorkCheckPresentation(
        label = "Checked",
        color = colors.ok,
        icon = WorkCheckCircleIcon,
    )
    WorkCardCheckStatus.ChangesRequested -> WorkCheckPresentation(
        label = "Check found issues",
        color = colors.warn,
        icon = AuraIcons.AlertTriangle,
    )
    WorkCardCheckStatus.Unavailable -> WorkCheckPresentation(
        label = "Not checked",
        color = colors.ink2,
        icon = AuraIcons.Clock,
    )
}

internal fun formatWorkTaskSubtitle(
    personaName: String?,
    detail: String?,
): String? {
    val parts = listOfNotNull(
        personaName?.trim()?.takeIf { it.isNotEmpty() },
        detail?.trim()?.takeIf { it.isNotEmpty() },
    )
    return if (parts.isEmpty()) null else parts.joinToString(" · ")
}

@Composable
fun WorkCard(
    model: WorkCardModel,
    modifier: Modifier = Modifier,
) {
    val colors = LocalAuraColors.current
    val reducedMotion = rememberReducedMotionEnabled()
    val surfaces = remember(model.state, colors) { resolveWorkCardSurfaceColors(model.state, colors) }
    val bgColor = rememberAuraAnimatedColor(
        targetColor = surfaces.background,
        durationMs = AuraTokens.Motion.NormalMs,
        reducedMotion = reducedMotion,
        label = "work-card-bg",
    )
    val borderColor = rememberAuraAnimatedColor(
        targetColor = surfaces.border,
        durationMs = AuraTokens.Motion.NormalMs,
        reducedMotion = reducedMotion,
        label = "work-card-border",
    )
    val shape = RoundedCornerShape(AuraRadius.Lg)

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(bgColor)
            .border(1.dp, borderColor, shape)
            .padding(horizontal = AuraSpacing.Xl, vertical = AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        WorkCardHeader(model = model, colors = colors)
        val summary = model.summary
        if (!summary.isNullOrBlank()) {
            Text(
                text = summary,
                style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.Normal),
                color = colors.ink2,
            )
        }
        val checkStatus = model.checkStatus
        if (checkStatus != null) {
            WorkCardCheckBanner(
                status = checkStatus,
                summary = model.checkSummary,
                colors = colors,
            )
        }
        if (model.tasks.isNotEmpty()) {
            Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
                model.tasks.forEach { task ->
                    WorkCardTaskRow(task = task, colors = colors)
                }
            }
        }
        if (model.primaryAction != null || model.secondaryActions.isNotEmpty()) {
            WorkCardActionsRow(
                primaryAction = model.primaryAction,
                secondaryActions = model.secondaryActions,
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun WorkCardHeader(
    model: WorkCardModel,
    colors: AuraColors,
) {
    val groupStatus = remember(model.state, model.stateLabel, colors) {
        resolveWorkGroupStatus(model.state, model.stateLabel, colors)
    }
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        verticalAlignment = Alignment.Top,
    ) {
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
                    style = MaterialTheme.typography.titleMedium,
                    color = colors.ink,
                    modifier = Modifier.semantics { heading() },
                )
                WorkCardStatusBadge(presentation = groupStatus)
            }
            val hasMeta = !model.progressLabel.isNullOrBlank() || !model.costLabel.isNullOrBlank() || model.isPrivate
            if (hasMeta) {
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
                    verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
                ) {
                    val progress = model.progressLabel
                    if (!progress.isNullOrBlank()) {
                        Text(
                            text = progress,
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.ink2,
                        )
                    }
                    val cost = model.costLabel
                    if (!cost.isNullOrBlank()) {
                        Text(
                            text = cost,
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.ink2,
                        )
                    }
                    if (model.isPrivate) {
                        WorkCardPrivateChip(colors = colors)
                    }
                }
            }
        }
        val headerAction = model.headerAction
        if (headerAction != null) {
            AuraButton(
                spec = AuraButtonSpec(
                    label = headerAction.label,
                    style = AuraButtonStyle.Ghost,
                    size = AuraButtonSize.Row,
                    contentDescription = headerAction.contentDescription,
                ),
                onClick = headerAction.onClick,
            )
        }
    }
}

@Composable
private fun WorkCardStatusBadge(
    presentation: WorkStatusPresentation,
) {
    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
    ) {
        val icon = presentation.icon
        if (presentation.showLiveDot) {
            Box(
                modifier = Modifier
                    .size(AuraSpacing.Sm)
                    .clip(CircleShape)
                    .background(presentation.color),
            )
        } else if (icon != null) {
            Icon(
                imageVector = icon,
                contentDescription = null,
                tint = presentation.color,
                modifier = Modifier.size(AuraIconSize.Xs),
            )
        }
        Text(
            text = presentation.label,
            style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
            color = presentation.color,
        )
    }
}

@Composable
private fun WorkCardPrivateChip(
    colors: AuraColors,
) {
    Row(
        modifier = Modifier
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(colors.surface2)
            .padding(horizontal = AuraSpacing.Sm, vertical = AuraSpacing.Xs),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
    ) {
        Icon(
            imageVector = AuraIcons.Lock,
            contentDescription = null,
            tint = colors.ink2,
            modifier = Modifier.size(AuraIconSize.Xs),
        )
        Text(
            text = WORK_PRIVATE_LABEL,
            style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
            color = colors.ink2,
        )
    }
}

@Composable
private fun WorkCardCheckBanner(
    status: WorkCardCheckStatus,
    summary: String?,
    colors: AuraColors,
) {
    val presentation = remember(status, colors) { resolveWorkCheckPresentation(status, colors) }
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(colors.surface2)
            .padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        verticalAlignment = Alignment.Top,
    ) {
        Icon(
            imageVector = presentation.icon,
            contentDescription = null,
            tint = presentation.color,
            modifier = Modifier
                .padding(top = 2.dp)
                .size(AuraIconSize.Sm),
        )
        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
        ) {
            Text(
                text = presentation.label,
                style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold),
                color = colors.ink,
            )
            if (!summary.isNullOrBlank()) {
                Text(
                    text = summary,
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.ink2,
                )
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun WorkCardTaskRow(
    task: WorkCardTask,
    colors: AuraColors,
) {
    val status = remember(task.state, task.statusLabel, colors) {
        resolveWorkTaskStatus(task.state, task.statusLabel, colors)
    }
    val subtitle = remember(task.personaName, task.detail) {
        formatWorkTaskSubtitle(task.personaName, task.detail)
    }
    val onSelect = task.onSelect
    val rowModifier = if (onSelect != null) {
        Modifier
            .fillMaxWidth()
            .heightIn(min = AuraTokens.Control.TouchMin)
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .clickable(role = Role.Button, onClick = onSelect)
            .semantics(mergeDescendants = true) {}
            .padding(vertical = AuraSpacing.Xs)
    } else {
        Modifier
            .fillMaxWidth()
            .heightIn(min = AuraTokens.Control.CardHeight)
            .padding(vertical = AuraSpacing.Xs)
    }

    Column(modifier = Modifier.fillMaxWidth()) {
        HorizontalDivider(thickness = 1.dp, color = colors.hairline)
        Row(
            modifier = rowModifier,
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
            ) {
                Text(
                    text = task.title,
                    style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                    color = colors.ink,
                )
                if (subtitle != null) {
                    Text(
                        text = subtitle,
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.ink2,
                    )
                }
                if (task.isPrivate) {
                    FlowRow {
                        WorkCardPrivateChip(colors = colors)
                    }
                }
            }
            WorkCardStatusBadge(presentation = status)
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun WorkCardActionsRow(
    primaryAction: WorkCardAction?,
    secondaryActions: List<WorkCardSecondaryAction>,
) {
    FlowRow(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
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
    }
}

private val WorkCheckCircleIcon: ImageVector by lazy {
    ImageVector.Builder(
        name = "WorkCheckCircle",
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
            moveTo(12f, 3f)
            arcTo(9f, 9f, 0f, true, true, 11.99f, 3f)
            moveTo(8.5f, 12.2f)
            lineTo(10.8f, 14.5f)
            lineTo(15.8f, 9.5f)
        }
    }.build()
}

private val WorkStopCircleIcon: ImageVector by lazy {
    ImageVector.Builder(
        name = "WorkStopCircle",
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
            moveTo(12f, 3f)
            arcTo(9f, 9f, 0f, true, true, 11.99f, 3f)
            moveTo(9f, 9f)
            lineTo(15f, 9f)
            lineTo(15f, 15f)
            lineTo(9f, 15f)
            close()
        }
    }.build()
}

private val WorkSkipCircleIcon: ImageVector by lazy {
    ImageVector.Builder(
        name = "WorkSkipCircle",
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
            moveTo(12f, 3f)
            arcTo(9f, 9f, 0f, true, true, 11.99f, 3f)
            moveTo(8f, 12f)
            lineTo(16f, 12f)
        }
    }.build()
}
