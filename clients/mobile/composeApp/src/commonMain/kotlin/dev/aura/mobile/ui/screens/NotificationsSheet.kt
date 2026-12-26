package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import dev.aura.mobile.domain.PushCopy
import dev.aura.mobile.domain.PushUiStatus
import dev.aura.mobile.ui.components.AuraButton
import dev.aura.mobile.ui.components.AuraButtonSize
import dev.aura.mobile.ui.components.AuraButtonStyle
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.PushNotificationsUiState
import dev.aura.mobile.ui.state.PushTestPhase
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors

@Immutable
data class NotificationsSheetCallbacks(
    val onEnable: () -> Unit,
    val onTurnOff: () -> Unit,
    val onSendTest: () -> Unit,
    val onToggleServerQuietHours: (Boolean) -> Unit,
    val onOpenBroadcastSettings: () -> Unit,
    val onOpenAppSettings: () -> Unit,
    val onToggleLearnMore: () -> Unit,
)

@Composable
fun NotificationsSheetContent(
    state: PushNotificationsUiState,
    callbacks: NotificationsSheetCallbacks,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = AuraSpacing.Xl)
            .padding(bottom = AuraSpacing.Xl)
            .navigationBarsPadding(),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Lg),
    ) {
        Text(
            text = "Notifications",
            style = MaterialTheme.typography.titleMedium,
            color = c.ink,
        )

        NotificationsStatusBlock(state = state, callbacks = callbacks)

        if (state.status == PushUiStatus.ACTIVE) {
            NotificationsTestBlock(state = state, onSendTest = callbacks.onSendTest)
        }

        if (state.quietHours.loaded) {
            HorizontalDivider(color = c.hairline)
            NotificationsServerQuietHoursBlock(state = state, callbacks = callbacks)
        }

        HorizontalDivider(color = c.hairline)
        NotificationsDisclosureBlock(
            summary = state.disclosure.summary,
            learnMore = state.disclosure.learnMore,
            expanded = state.showLearnMore,
            onToggle = callbacks.onToggleLearnMore,
        )
    }
}

@Composable
private fun NotificationsStatusBlock(
    state: PushNotificationsUiState,
    callbacks: NotificationsSheetCallbacks,
) {
    val c = LocalAuraColors.current
    when (state.status) {
        PushUiStatus.ACTIVE -> {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
            ) {
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(
                        text = "Allow notifications on this phone",
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                        color = c.ink,
                    )
                    Text(
                        text = activeProviderSubtitle(state),
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ok,
                    )
                }
                Switch(
                    checked = true,
                    enabled = !state.busy,
                    onCheckedChange = { checked ->
                        if (!checked) callbacks.onTurnOff()
                    },
                )
            }
        }
        PushUiStatus.OFF_BY_OWNER, PushUiStatus.READY_TO_ASK -> {
            NotificationsInlineCard(
                message = PushCopy.OFF_BY_OWNER_BODY,
                actionLabel = "Turn on",
                busy = state.busy,
                onAction = callbacks.onEnable,
            )
        }
        PushUiStatus.PERMISSION_DENIED -> {
            NotificationsInlineCard(
                message = PushCopy.PERMISSION_DENIED_BODY,
                actionLabel = "Open settings",
                busy = false,
                onAction = callbacks.onOpenAppSettings,
            )
        }
        PushUiStatus.REGISTRATION_LOST -> {
            NotificationsInlineCard(
                message = PushCopy.REGISTRATION_LOST_BODY,
                actionLabel = "Turn on",
                busy = state.busy,
                onAction = callbacks.onEnable,
            )
        }
        PushUiStatus.SERVICE_UNREACHABLE -> {
            NotificationsInlineCard(
                message = PushCopy.SERVICE_UNREACHABLE_BODY,
                actionLabel = "Try again",
                busy = state.busy,
                onAction = callbacks.onEnable,
            )
        }
        PushUiStatus.GATEWAY_FORBIDDEN -> {
            NotificationsInlineCard(
                message = PushCopy.GATEWAY_FORBIDDEN_BODY,
                actionLabel = null,
                busy = false,
                onAction = {},
            )
        }
        PushUiStatus.UNAVAILABLE -> {
            NotificationsInlineCard(
                message = PushCopy.UNAVAILABLE_BODY,
                actionLabel = null,
                busy = false,
                onAction = {},
            )
        }
    }
}

@Composable
private fun NotificationsInlineCard(
    message: String,
    actionLabel: String?,
    busy: Boolean,
    onAction: () -> Unit,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.surface2)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
            .padding(AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Text(
            text = message,
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink2,
        )
        if (actionLabel != null) {
            AuraButton(
                label = actionLabel,
                style = AuraButtonStyle.Solid,
                size = AuraButtonSize.Card,
                busy = busy,
                fullWidth = true,
                onClick = onAction,
            )
        }
    }
}

@Composable
private fun NotificationsTestBlock(
    state: PushNotificationsUiState,
    onSendTest: () -> Unit,
) {
    val c = LocalAuraColors.current
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        when (state.testPhase) {
            PushTestPhase.IDLE -> {
                AuraButton(
                    label = "Send a test",
                    style = AuraButtonStyle.Line,
                    size = AuraButtonSize.Card,
                    fullWidth = true,
                    onClick = onSendTest,
                )
            }
            PushTestPhase.SENDING -> {
                AuraButton(
                    label = "Sending a test",
                    style = AuraButtonStyle.Line,
                    size = AuraButtonSize.Card,
                    busy = true,
                    fullWidth = true,
                    onClick = {},
                )
            }
            PushTestPhase.ARRIVED -> {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Icon(
                        imageVector = AuraIcons.Check,
                        contentDescription = null,
                        tint = c.ok,
                        modifier = Modifier.size(AuraIconSize.Md),
                    )
                    Text(
                        text = "Test notification arrived",
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                        color = c.ok,
                    )
                }
                AuraButton(
                    label = "Send another test",
                    style = AuraButtonStyle.Line,
                    size = AuraButtonSize.Card,
                    fullWidth = true,
                    onClick = onSendTest,
                )
            }
            PushTestPhase.NOT_ARRIVED -> {
                Text(
                    text = "The test hasn't arrived yet",
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                    color = c.warn,
                )
                AuraButton(
                    label = "Send another test",
                    style = AuraButtonStyle.Solid,
                    size = AuraButtonSize.Card,
                    fullWidth = true,
                    onClick = onSendTest,
                )
            }
        }
    }
}

@Composable
private fun NotificationsServerQuietHoursBlock(
    state: PushNotificationsUiState,
    callbacks: NotificationsSheetCallbacks,
) {
    val c = LocalAuraColors.current
    val qh = state.quietHours
    val tzSuffix = if (qh.timezone.isNotBlank()) " (${qh.timezone})" else ""
    val title = if (qh.enabled) {
        "Quiet from ${qh.start} to ${qh.end}$tzSuffix"
    } else {
        "Quiet hours are off"
    }
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text(
                    text = title,
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                    color = c.ink,
                )
                Text(
                    text = "Except questions that stop Aura\u2019s work",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink3,
                )
            }
            if (qh.canEdit) {
                Switch(
                    checked = qh.enabled,
                    onCheckedChange = callbacks.onToggleServerQuietHours,
                )
            }
        }
        if (qh.canEdit) {
            AuraButton(
                label = "Change quiet hours on server",
                style = AuraButtonStyle.Ghost,
                size = AuraButtonSize.Card,
                fullWidth = true,
                onClick = callbacks.onOpenBroadcastSettings,
            )
        }
    }
}

@Composable
internal fun NotificationsDisclosureBlock(
    summary: String,
    learnMore: String,
    expanded: Boolean,
    onToggle: () -> Unit,
) {
    val c = LocalAuraColors.current
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs)) {
        Text(
            text = summary,
            style = MaterialTheme.typography.bodySmall,
            color = c.ink2,
        )
        Row(
            modifier = Modifier
                .heightIn(min = 48.dp)
                .clickable(role = Role.Button, onClick = onToggle),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            Text(
                text = if (expanded) "Hide details" else "Learn more",
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.Medium),
                color = c.ink,
            )
            Icon(
                imageVector = if (expanded) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                contentDescription = null,
                tint = c.ink2,
                modifier = Modifier.size(AuraIconSize.Sm),
            )
        }
        if (expanded) {
            Text(
                text = learnMore,
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
            )
        }
    }
}

private fun activeProviderSubtitle(state: PushNotificationsUiState): String =
    when (state.disclosure.providerKind) {
        "unifiedpush" -> "On \u00B7 ${state.disclosure.distributorName ?: "UnifiedPush"}"
        "fcm" -> "On \u00B7 Google"
        else -> "On \u00B7 Aura\u2019s service and Google"
    }

internal fun notificationsRowSummary(state: PushNotificationsUiState): String = when (state.status) {
    PushUiStatus.ACTIVE -> "On"
    PushUiStatus.OFF_BY_OWNER, PushUiStatus.READY_TO_ASK -> "Off"
    PushUiStatus.PERMISSION_DENIED -> "Off on phone"
    PushUiStatus.REGISTRATION_LOST -> "Not reaching phone"
    PushUiStatus.SERVICE_UNREACHABLE -> "Retrying"
    PushUiStatus.GATEWAY_FORBIDDEN -> "Turned off on computer"
    PushUiStatus.UNAVAILABLE -> "Unavailable"
}
