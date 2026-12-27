package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.disabled
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTokens
import dev.aura.mobile.ui.theme.LocalAuraColors

@Immutable
data class ViewTabItem<T>(
    val id: T,
    val label: String,
    val count: Int? = null,
    val disabled: Boolean = false,
    val showDot: Boolean = false,
    val dotContentDescription: String? = null,
)

internal enum class ViewTabNavigationDirection {
    Next,
    Previous,
    First,
    Last,
}

internal fun <T> resolveNextViewTabIndex(
    tabs: List<ViewTabItem<T>>,
    currentIndex: Int,
    direction: ViewTabNavigationDirection,
): Int? {
    val enabledIndices = tabs.indices.filter { !tabs[it].disabled }
    if (enabledIndices.isEmpty()) return null
    val currentPos = enabledIndices.indexOf(currentIndex)
    return when (direction) {
        ViewTabNavigationDirection.Next -> {
            val nextPos = if (currentPos == -1) 0 else (currentPos + 1) % enabledIndices.size
            enabledIndices[nextPos]
        }
        ViewTabNavigationDirection.Previous -> {
            val prevPos = if (currentPos == -1) {
                enabledIndices.lastIndex
            } else {
                (currentPos - 1 + enabledIndices.size) % enabledIndices.size
            }
            enabledIndices[prevPos]
        }
        ViewTabNavigationDirection.First -> enabledIndices.first()
        ViewTabNavigationDirection.Last -> enabledIndices.last()
    }
}

@Composable
fun <T> ViewTabs(
    tabs: List<ViewTabItem<T>>,
    activeId: T,
    onSelect: (T) -> Unit,
    contentDescription: String,
    modifier: Modifier = Modifier,
) {
    val colors = LocalAuraColors.current
    val reducedMotion = rememberReducedMotionEnabled()
    val focusRequesters = remember(tabs.size) { List(tabs.size) { FocusRequester() } }

    Column(modifier = modifier.fillMaxWidth()) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState())
                .selectableGroup()
                .semantics { this.contentDescription = contentDescription },
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Xl),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            tabs.forEachIndexed { index, tab ->
                val isSelected = tab.id == activeId
                ViewTabTrigger(
                    tab = tab,
                    isSelected = isSelected,
                    colors = colors,
                    reducedMotion = reducedMotion,
                    focusRequester = focusRequesters[index],
                    onClick = {
                        if (!tab.disabled) {
                            onSelect(tab.id)
                        }
                    },
                    onNavigate = { direction ->
                        val nextIdx = resolveNextViewTabIndex(tabs, index, direction)
                        if (nextIdx != null) {
                            focusRequesters[nextIdx].requestFocus()
                            onSelect(tabs[nextIdx].id)
                            true
                        } else {
                            false
                        }
                    },
                )
            }
        }
        HorizontalDivider(thickness = 1.dp, color = colors.hairline)
    }
}

@Composable
private fun <T> ViewTabTrigger(
    tab: ViewTabItem<T>,
    isSelected: Boolean,
    colors: AuraColors,
    reducedMotion: Boolean,
    focusRequester: FocusRequester,
    onClick: () -> Unit,
    onNavigate: (ViewTabNavigationDirection) -> Boolean,
) {
    val targetLabelColor = if (isSelected) colors.ink else colors.ink2
    val targetIndicatorColor = if (isSelected) colors.ink else Color.Transparent
    val labelColor = rememberAuraAnimatedColor(
        targetColor = targetLabelColor,
        durationMs = AuraTokens.Motion.FastMs,
        reducedMotion = reducedMotion,
        label = "view-tab-label",
    )
    val indicatorColor = rememberAuraAnimatedColor(
        targetColor = targetIndicatorColor,
        durationMs = AuraTokens.Motion.FastMs,
        reducedMotion = reducedMotion,
        label = "view-tab-indicator",
    )

    Box(
        modifier = Modifier
            .heightIn(min = AuraTokens.Control.TouchMin)
            .widthIn(min = AuraTokens.Control.TouchMin)
            .onPreviewKeyEvent { keyEvent ->
                if (tab.disabled || keyEvent.type != KeyEventType.KeyDown) {
                    return@onPreviewKeyEvent false
                }
                val direction = when (keyEvent.key) {
                    Key.DirectionRight -> ViewTabNavigationDirection.Next
                    Key.DirectionLeft -> ViewTabNavigationDirection.Previous
                    Key.MoveHome -> ViewTabNavigationDirection.First
                    Key.MoveEnd -> ViewTabNavigationDirection.Last
                    else -> null
                }
                if (direction != null) {
                    onNavigate(direction)
                } else {
                    false
                }
            }
            .focusRequester(focusRequester)
            .selectable(
                selected = isSelected,
                enabled = !tab.disabled,
                role = Role.Tab,
                onClick = onClick,
            )
            .semantics(mergeDescendants = true) {
                if (tab.disabled) {
                    disabled()
                }
            }
            .alpha(if (tab.disabled) 0.5f else 1f),
        contentAlignment = Alignment.BottomCenter,
    ) {
        Column(
            modifier = Modifier
                .width(IntrinsicSize.Max)
                .height(AuraTokens.Control.RowHeight)
                .padding(horizontal = AuraSpacing.Xs),
            verticalArrangement = Arrangement.SpaceBetween,
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Row(
                modifier = Modifier.weight(1f),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                Text(
                    text = tab.label,
                    style = MaterialTheme.typography.bodyMedium.copy(
                        fontWeight = if (isSelected) FontWeight.SemiBold else FontWeight.Normal,
                    ),
                    color = labelColor,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                ViewTabIndicatorAccessory(
                    count = tab.count,
                    showDot = tab.showDot,
                    dotContentDescription = tab.dotContentDescription,
                    colors = colors,
                )
            }
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(2.dp)
                    .background(indicatorColor),
            )
        }
    }
}

@Composable
private fun ViewTabIndicatorAccessory(
    count: Int?,
    showDot: Boolean,
    dotContentDescription: String?,
    colors: AuraColors,
) {
    if (count != null) {
        Text(
            text = count.toString(),
            style = MaterialTheme.typography.bodySmall,
            color = colors.ink3,
            maxLines = 1,
        )
    } else if (showDot) {
        Box(
            modifier = Modifier
                .size(7.dp)
                .clip(CircleShape)
                .background(colors.warn)
                .semantics {
                    if (!dotContentDescription.isNullOrBlank()) {
                        contentDescription = dotContentDescription
                    }
                },
        )
    }
}
