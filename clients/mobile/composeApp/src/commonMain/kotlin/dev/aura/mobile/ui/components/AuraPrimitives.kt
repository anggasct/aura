package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTouchTarget
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Retention(AnnotationRetention.RUNTIME)
@Target(AnnotationTarget.FUNCTION, AnnotationTarget.CLASS)
annotation class LegacyAuraPrimitive(
    val replacement: String,
)

@LegacyAuraPrimitive(replacement = "AuraButtonStyle")
enum class AuraButtonVariant {
    Primary,
    Secondary,
    Destructive,
    Subtle,
}

data class AuraSegmentOption<T>(
    val value: T,
    val label: String,
    val leadingIcon: ImageVector? = null,
    val accentColor: Color? = null,
)

@LegacyAuraPrimitive(replacement = "ViewTabItem")
data class AuraTabItem<T>(
    val id: T,
    val label: String,
    val badgeCount: Int = 0,
    val leadingIcon: ImageVector? = null,
)

@Composable
fun AuraTopBar(
    title: String,
    modifier: Modifier = Modifier,
    subtitle: String? = null,
    onNavigateBack: (() -> Unit)? = null,
    navigationIcon: ImageVector = AuraIcons.ChevronLeft,
    navigationContentDescription: String = "Back",
    includeStatusBarPadding: Boolean = true,
    showBottomDivider: Boolean = true,
    titleContent: (@Composable RowScope.() -> Unit)? = null,
    actions: @Composable RowScope.() -> Unit = {},
) {
    val c = LocalAuraColors.current
    Column(
        modifier = modifier
            .fillMaxWidth()
            .background(c.bg)
            .then(if (includeStatusBarPadding) Modifier.statusBarsPadding() else Modifier),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(52.dp)
                .padding(horizontal = AuraSpacing.Xs),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (onNavigateBack != null) {
                AuraIconAction(
                    icon = navigationIcon,
                    contentDescription = navigationContentDescription,
                    onClick = onNavigateBack,
                    tint = c.ink,
                )
            } else {
                Spacer(Modifier.width(AuraSpacing.Md))
            }

            Row(
                modifier = Modifier
                    .weight(1f)
                    .padding(end = AuraSpacing.Xs),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (titleContent != null) {
                    titleContent()
                } else {
                    Column(verticalArrangement = Arrangement.Center) {
                        Text(
                            text = title,
                            style = MaterialTheme.typography.titleMedium,
                            color = c.ink,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                        if (!subtitle.isNullOrBlank()) {
                            Text(
                                text = subtitle,
                                style = MaterialTheme.typography.labelSmall,
                                color = c.ink3,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }
                }
            }

            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.End,
                content = actions,
            )
        }
        if (showBottomDivider) {
            HorizontalDivider(thickness = 1.dp, color = c.hairline)
        }
    }
}

@Composable
fun AuraIconAction(
    icon: ImageVector,
    contentDescription: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    tint: Color = LocalAuraColors.current.ink,
    iconSize: Dp = AuraIconSize.Lg,
    enabled: Boolean = true,
    badgeCount: Int = 0,
    showDot: Boolean = false,
    dotColor: Color = LocalAuraColors.current.ok,
) {
    val c = LocalAuraColors.current
    Box(
        modifier = modifier
            .size(AuraTouchTarget)
            .clip(CircleShape)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .semantics { this.contentDescription = contentDescription }
            .alpha(if (enabled) 1f else 0.4f),
        contentAlignment = Alignment.Center,
    ) {
        Icon(
            imageVector = icon,
            contentDescription = null,
            tint = tint,
            modifier = Modifier.size(iconSize),
        )
        if (badgeCount > 0) {
            Box(
                modifier = Modifier
                    .align(Alignment.TopEnd)
                    .padding(top = 7.dp, end = 6.dp)
                    .defaultMinSize(minWidth = 16.dp, minHeight = 16.dp)
                    .clip(CircleShape)
                    .background(c.warn)
                    .padding(horizontal = 4.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = if (badgeCount > 99) "99+" else badgeCount.toString(),
                    style = MaterialTheme.typography.labelSmall,
                    color = c.primaryFg,
                    maxLines = 1,
                )
            }
        } else if (showDot) {
            Box(
                modifier = Modifier
                    .align(Alignment.TopEnd)
                    .padding(top = 11.dp, end = 11.dp)
                    .size(6.dp)
                    .clip(CircleShape)
                    .background(dotColor),
            )
        }
    }
}

@Composable
fun AuraPillChip(
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    selected: Boolean = false,
    compact: Boolean = false,
    enabled: Boolean = true,
    leadingIcon: ImageVector? = null,
    trailingIcon: ImageVector? = null,
    accentColor: Color? = null,
    contentDescription: String? = null,
) {
    val c = LocalAuraColors.current
    val visualHeight = if (compact) 28.dp else 32.dp
    val horizontalPad = if (compact) 10.dp else 12.dp
    val bg = when {
        selected && accentColor != null -> accentColor.copy(alpha = if (c.isDark) 0.22f else 0.14f)
        selected -> c.primaryBg
        else -> c.surface
    }
    val fg = when {
        selected && accentColor != null -> accentColor
        selected -> c.primaryFg
        else -> c.ink2
    }
    val borderColor = when {
        selected && accentColor != null -> accentColor.copy(alpha = 0.5f)
        selected -> c.primaryBg
        else -> c.hairline
    }

    Box(
        modifier = modifier
            .heightIn(min = AuraTouchTarget)
            .widthIn(min = AuraTouchTarget)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .semantics {
                this.selected = selected
                if (contentDescription != null) {
                    this.contentDescription = contentDescription
                }
            }
            .alpha(if (enabled) 1f else 0.45f),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            modifier = Modifier
                .height(visualHeight)
                .clip(CircleShape)
                .background(bg)
                .border(1.dp, borderColor, CircleShape)
                .padding(horizontal = horizontalPad),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(5.dp),
        ) {
            if (leadingIcon != null) {
                Icon(
                    imageVector = leadingIcon,
                    contentDescription = null,
                    tint = fg,
                    modifier = Modifier.size(AuraIconSize.Xs),
                )
            }
            Text(
                text = label,
                style = MaterialTheme.typography.labelMedium,
                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                color = fg,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (trailingIcon != null) {
                Icon(
                    imageVector = trailingIcon,
                    contentDescription = null,
                    tint = fg,
                    modifier = Modifier.size(AuraIconSize.Xs),
                )
            }
        }
    }
}

@Composable
fun <T> AuraSegmentedControl(
    options: List<AuraSegmentOption<T>>,
    selected: T,
    onSelect: (T) -> Unit,
    modifier: Modifier = Modifier,
    compact: Boolean = false,
    enabled: Boolean = true,
) {
    val c = LocalAuraColors.current
    val trackHeight = if (compact) 32.dp else 34.dp
    val trackShape = RoundedCornerShape(AuraRadius.Md)
    val segmentShape = RoundedCornerShape(AuraRadius.Md - 2.dp)

    Box(
        modifier = modifier
            .fillMaxWidth()
            .heightIn(min = AuraTouchTarget)
            .alpha(if (enabled) 1f else 0.45f),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(trackHeight)
                .clip(trackShape)
                .background(c.surface)
                .border(1.dp, c.hairline, trackShape),
        )
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = AuraTouchTarget)
                .padding(horizontal = 2.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            options.forEach { option ->
                val isSelected = option.value == selected
                val activeBg = option.accentColor?.copy(alpha = if (c.isDark) 0.24f else 0.14f) ?: c.primaryBg
                val activeFg = option.accentColor ?: c.primaryFg

                Box(
                    modifier = Modifier
                        .weight(1f)
                        .heightIn(min = AuraTouchTarget)
                        .clickable(
                            enabled = enabled,
                            role = Role.RadioButton,
                            onClick = { onSelect(option.value) },
                        )
                        .semantics { this.selected = isSelected },
                    contentAlignment = Alignment.Center,
                ) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(trackHeight - 4.dp)
                            .clip(segmentShape)
                            .background(if (isSelected) activeBg else Color.Transparent)
                            .padding(horizontal = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp, Alignment.CenterHorizontally),
                    ) {
                        if (option.leadingIcon != null) {
                            Icon(
                                imageVector = option.leadingIcon,
                                contentDescription = null,
                                tint = if (isSelected) activeFg else c.ink2,
                                modifier = Modifier.size(AuraIconSize.Xs),
                            )
                        }
                        Text(
                            text = option.label,
                            style = MaterialTheme.typography.labelMedium,
                            fontWeight = if (isSelected) FontWeight.SemiBold else FontWeight.Medium,
                            color = if (isSelected) activeFg else c.ink2,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
            }
        }
    }
}

@LegacyAuraPrimitive(replacement = "ViewTabs")
@Composable
fun <T> AuraTabStrip(
    tabs: List<AuraTabItem<T>>,
    selected: T,
    onSelect: (T) -> Unit,
    modifier: Modifier = Modifier,
    contentPadding: PaddingValues = PaddingValues(horizontal = AuraSpacing.Lg),
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Md)

    Row(
        modifier = modifier
            .fillMaxWidth()
            .horizontalScroll(rememberScrollState())
            .padding(contentPadding),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        tabs.forEach { tab ->
            val isSelected = tab.id == selected
            Box(
                modifier = Modifier
                    .heightIn(min = AuraTouchTarget)
                    .widthIn(min = AuraTouchTarget)
                    .clickable(role = Role.Tab, onClick = { onSelect(tab.id) })
                    .semantics { this.selected = isSelected },
                contentAlignment = Alignment.Center,
            ) {
                Row(
                    modifier = Modifier
                        .height(34.dp)
                        .clip(shape)
                        .background(if (isSelected) c.primaryBg else c.surface)
                        .border(1.dp, if (isSelected) c.primaryBg else c.hairline, shape)
                        .padding(horizontal = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    if (tab.leadingIcon != null) {
                        Icon(
                            imageVector = tab.leadingIcon,
                            contentDescription = null,
                            tint = if (isSelected) c.primaryFg else c.ink2,
                            modifier = Modifier.size(AuraIconSize.Xs),
                        )
                    }
                    Text(
                        text = tab.label,
                        style = if (isSelected) MaterialTheme.typography.labelLarge else MaterialTheme.typography.labelMedium,
                        color = if (isSelected) c.primaryFg else c.ink2,
                        maxLines = 1,
                    )
                    if (tab.badgeCount > 0) {
                        Box(
                            modifier = Modifier
                                .clip(CircleShape)
                                .background(
                                    if (isSelected) c.primaryFg.copy(alpha = 0.18f) else c.surface2,
                                )
                                .padding(horizontal = 5.dp, vertical = 1.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = tab.badgeCount.toString(),
                                style = MaterialTheme.typography.labelSmall,
                                color = if (isSelected) c.primaryFg else c.ink2,
                                maxLines = 1,
                            )
                        }
                    }
                }
            }
        }
    }
}

@LegacyAuraPrimitive(replacement = "AuraButton")
@Composable
fun AuraActionButton(
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    variant: AuraButtonVariant = AuraButtonVariant.Secondary,
    compact: Boolean = false,
    dense: Boolean = false,
    fullWidth: Boolean = false,
    enabled: Boolean = true,
    leadingIcon: ImageVector? = null,
) {
    val c = LocalAuraColors.current
    val visualHeight = when {
        dense -> 30.dp
        compact -> 34.dp
        else -> 44.dp
    }
    val horizontalPad = when {
        dense -> 10.dp
        compact -> 12.dp
        else -> 16.dp
    }
    val shape = RoundedCornerShape(AuraRadius.Md)
    val bg = when (variant) {
        AuraButtonVariant.Primary -> c.primaryBg
        AuraButtonVariant.Secondary -> c.surface
        AuraButtonVariant.Destructive -> c.dangerBg
        AuraButtonVariant.Subtle -> Color.Transparent
    }
    val fg = when (variant) {
        AuraButtonVariant.Primary -> c.primaryFg
        AuraButtonVariant.Secondary -> c.ink
        AuraButtonVariant.Destructive -> c.danger
        AuraButtonVariant.Subtle -> c.ink2
    }
    val borderColor = when (variant) {
        AuraButtonVariant.Primary -> c.primaryBg
        AuraButtonVariant.Secondary -> c.hairlineStrong
        AuraButtonVariant.Destructive -> c.danger.copy(alpha = 0.4f)
        AuraButtonVariant.Subtle -> c.hairline
    }

    Box(
        modifier = modifier
            .then(if (fullWidth) Modifier.fillMaxWidth() else Modifier.widthIn(min = AuraTouchTarget))
            .heightIn(min = AuraTouchTarget)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .alpha(if (enabled) 1f else 0.45f),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            modifier = Modifier
                .then(if (fullWidth) Modifier.fillMaxWidth() else Modifier)
                .height(visualHeight)
                .clip(shape)
                .background(bg)
                .border(1.dp, borderColor, shape)
                .padding(horizontal = horizontalPad),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterHorizontally),
        ) {
            if (leadingIcon != null) {
                Icon(
                    imageVector = leadingIcon,
                    contentDescription = null,
                    tint = fg,
                    modifier = Modifier.size(if (dense || compact) AuraIconSize.Xs else AuraIconSize.Sm),
                )
            }
            Text(
                text = label,
                style = if (dense || compact) MaterialTheme.typography.labelMedium else MaterialTheme.typography.labelLarge,
                color = fg,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

@Composable
fun AuraTextField(
    value: String,
    onValueChange: (String) -> Unit,
    modifier: Modifier = Modifier,
    label: String? = null,
    placeholder: String = "",
    singleLine: Boolean = true,
    minLines: Int = 1,
    maxLines: Int = if (singleLine) 1 else 6,
    enabled: Boolean = true,
    isError: Boolean = false,
    monospace: Boolean = false,
    containerColor: Color = LocalAuraColors.current.surface,
    leadingIcon: ImageVector? = null,
    trailingContent: (@Composable () -> Unit)? = null,
    keyboardOptions: KeyboardOptions = KeyboardOptions.Default,
    keyboardActions: KeyboardActions = KeyboardActions.Default,
    visualTransformation: VisualTransformation = VisualTransformation.None,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val shape = RoundedCornerShape(AuraRadius.Md)
    val textStyle = MaterialTheme.typography.bodyMedium.copy(
        color = c.ink,
        fontFamily = if (monospace) mono else MaterialTheme.typography.bodyMedium.fontFamily,
    )

    Column(
        modifier = modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        if (!label.isNullOrBlank()) {
            Text(
                text = label,
                style = MaterialTheme.typography.labelSmall,
                color = if (isError) c.danger else c.ink3,
            )
        }
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = AuraTouchTarget),
            contentAlignment = Alignment.CenterStart,
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = 44.dp)
                    .clip(shape)
                    .background(containerColor)
                    .border(1.dp, if (isError) c.danger else c.hairlineStrong, shape)
                    .padding(horizontal = AuraSpacing.Md, vertical = 10.dp),
                verticalAlignment = if (singleLine) Alignment.CenterVertically else Alignment.Top,
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                if (leadingIcon != null) {
                    Icon(
                        imageVector = leadingIcon,
                        contentDescription = null,
                        tint = c.ink3,
                        modifier = Modifier.size(AuraIconSize.Sm),
                    )
                }
                Box(modifier = Modifier.weight(1f)) {
                    if (value.isEmpty() && placeholder.isNotEmpty()) {
                        Text(
                            text = placeholder,
                            style = textStyle.copy(color = c.ink3),
                            maxLines = if (singleLine) 1 else maxLines,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    BasicTextField(
                        value = value,
                        onValueChange = onValueChange,
                        modifier = Modifier.fillMaxWidth(),
                        enabled = enabled,
                        singleLine = singleLine,
                        minLines = minLines,
                        maxLines = maxLines,
                        textStyle = textStyle,
                        cursorBrush = SolidColor(c.ink),
                        keyboardOptions = keyboardOptions,
                        keyboardActions = keyboardActions,
                        visualTransformation = visualTransformation,
                    )
                }
                if (trailingContent != null) {
                    trailingContent()
                }
            }
        }
    }
}

@Composable
fun AuraConfirmSheet(
    visible: Boolean,
    title: String,
    onDismiss: () -> Unit,
    confirmLabel: String,
    onConfirm: () -> Unit,
    modifier: Modifier = Modifier,
    message: String? = null,
    cancelLabel: String = "Cancel",
    confirmVariant: AuraButtonVariant = AuraButtonVariant.Primary,
    confirmEnabled: Boolean = true,
    content: (@Composable ColumnScope.() -> Unit)? = null,
) {
    val c = LocalAuraColors.current
    AuraModalBottomSheet(
        visible = visible,
        onDismiss = onDismiss,
    ) {
        Column(
            modifier = modifier
                .fillMaxWidth()
                .padding(horizontal = AuraSpacing.Xl)
                .padding(bottom = AuraSpacing.Xl)
                .imePadding()
                .navigationBarsPadding(),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            Text(
                text = title,
                style = MaterialTheme.typography.titleMedium,
                color = c.ink,
            )
            if (!message.isNullOrBlank()) {
                Text(
                    text = message,
                    style = MaterialTheme.typography.bodyMedium,
                    color = c.ink2,
                )
            }
            if (content != null) {
                content()
            }
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(top = AuraSpacing.Xs),
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                AuraActionButton(
                    label = cancelLabel,
                    onClick = onDismiss,
                    variant = AuraButtonVariant.Secondary,
                    fullWidth = true,
                    modifier = Modifier.weight(1f),
                )
                AuraActionButton(
                    label = confirmLabel,
                    onClick = onConfirm,
                    variant = confirmVariant,
                    fullWidth = true,
                    enabled = confirmEnabled,
                    modifier = Modifier.weight(1f),
                )
            }
        }
    }
}
