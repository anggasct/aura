package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.TalkMode
import dev.aura.mobile.protocol.TalkPreferences
import dev.aura.mobile.protocol.TalkTtsMode
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.QuietHoursPolicy
import dev.aura.mobile.ui.components.DeliveryModeSelector
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import dev.aura.mobile.ui.theme.auraColorsFor

private val QuietHoursStartChoices = listOf(21 * 60, 22 * 60, 23 * 60, 0)
private val QuietHoursEndChoices = listOf(6 * 60, 7 * 60, 8 * 60, 9 * 60)

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun SettingsScreen(
    state: AuraUiState,
    appVersion: String = "0.1.0",
    onBack: () -> Unit,
    onOpenIntegrations: () -> Unit = {},
    onSelectPalette: (AuraPalette) -> Unit,
    onSelectThemeMode: (AuraThemeMode) -> Unit,
    onToggleAppLock: (Boolean) -> Unit,
    onToggleQuietHours: (Boolean) -> Unit,
    onUpdateQuietHoursSchedule: (Int, Int) -> Unit = { _, _ -> },
    onSelectDefaultDeliveryMode: (String) -> Unit = {},
    onUpdateTalkPreferences: ((TalkPreferences) -> TalkPreferences) -> Unit = {},
    onReconnect: () -> Unit = {},
    onRegisterUnifiedPush: (String) -> Unit,
    onUnregisterPush: () -> Unit,
    onRotateCredential: () -> Unit,
    onRequestSignOut: () -> Unit,
    onOpenDeviceCapabilities: () -> Unit = {},
    onOpenPairedDevices: () -> Unit = {},
    onOpenReviewerSafety: () -> Unit = {},
    onOpenConfigControl: (dev.aura.mobile.ui.state.ConfigSectionTab) -> Unit = {},
) {
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    val paired = state.paired
    var pushUrl by remember(paired?.pushTarget) { mutableStateOf(paired?.pushTarget.orEmpty()) }
    var showSecurityDetails by remember { mutableStateOf(false) }

    val connectionLabel = when (state.connectionState) {
        RealtimeConnectionState.CONNECTED -> "Connected"
        RealtimeConnectionState.CONNECTING -> "Reconnecting…"
        RealtimeConnectionState.DISCONNECTED -> "Offline"
        RealtimeConnectionState.REVOKED -> "Signed out"
    }
    val connectionColor = when (state.connectionState) {
        RealtimeConnectionState.CONNECTED -> c.ok
        RealtimeConnectionState.CONNECTING -> c.warn
        RealtimeConnectionState.DISCONNECTED,
        RealtimeConnectionState.REVOKED,
        -> c.danger
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(54.dp)
                .padding(horizontal = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            IconButton(onClick = onBack, modifier = Modifier.size(48.dp)) {
                Icon(AuraIcons.ChevronLeft, contentDescription = "Back", tint = c.ink2, modifier = Modifier.size(21.dp))
            }
            Text("Settings", style = MaterialTheme.typography.titleMedium, color = c.ink)
            Spacer(modifier = Modifier.width(48.dp))
        }
        HorizontalDivider(color = c.hairline)

        Column(
            modifier = Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 18.dp, vertical = 18.dp),
            verticalArrangement = Arrangement.spacedBy(20.dp),
        ) {
            SettingsSection("CONNECTION") {
                SettingsRow(
                    title = paired?.deviceName ?: "Unpaired",
                    subtitle = paired?.baseUrl ?: "Not connected",
                    trailing = {
                        Text(connectionLabel, style = MaterialTheme.typography.labelMedium, color = connectionColor)
                    },
                )
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                SettingsRow(
                    title = "Live Sync",
                    subtitle = "Reconnect websocket and refresh sessions",
                    trailing = {
                        Box(
                            modifier = Modifier
                                .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                .clip(RoundedCornerShape(AuraRadius.Sm))
                                .clickable(role = Role.Button, onClick = onReconnect)
                                .padding(horizontal = 10.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = "Reconnect",
                                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                color = c.ink,
                            )
                        }
                    },
                )
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .sizeIn(minHeight = 48.dp)
                        .clickable(role = Role.Button, onClick = onOpenIntegrations)
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        Text(
                            text = "Integrations & Trust",
                            style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                            color = c.ink,
                        )
                        Text(
                            text = "Manage installed plugins and MCP trust",
                            style = MaterialTheme.typography.bodySmall,
                            color = c.ink3,
                        )
                    }
                    Icon(AuraIcons.ChevronRight, contentDescription = null, tint = c.ink3, modifier = Modifier.size(16.dp))
                }
            }

            SettingsSection("SERVER CONTROL PLANE") {
                dev.aura.mobile.ui.state.ConfigSectionTab.entries.forEachIndexed { idx, tab ->
                    if (idx > 0) {
                        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                    }
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .sizeIn(minHeight = 48.dp)
                            .clickable(role = Role.Button) { onOpenConfigControl(tab) }
                            .padding(horizontal = 14.dp, vertical = 12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            Text(
                                text = tab.label,
                                style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                                color = c.ink,
                            )
                            Text(
                                text = tab.subtitle,
                                style = MaterialTheme.typography.bodySmall,
                                color = c.ink3,
                            )
                        }
                        if (tab == dev.aura.mobile.ui.state.ConfigSectionTab.ADVANCED_INSPECTOR && state.configControl.pendingRestart) {
                            Text(
                                text = "Restart",
                                style = MaterialTheme.typography.labelSmall,
                                color = c.warn,
                                modifier = Modifier.padding(end = 8.dp),
                            )
                        }
                        Icon(AuraIcons.ChevronRight, contentDescription = null, tint = c.ink3, modifier = Modifier.size(16.dp))
                    }
                }
            }

            SettingsSection("CHAT BEHAVIOR") {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 14.dp, vertical = 14.dp),
                ) {
                    DeliveryModeSelector(
                        selected = state.defaultDeliveryMode,
                        onSelect = onSelectDefaultDeliveryMode,
                    )
                }
            }

            SettingsSection("APPEARANCE") {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 14.dp, vertical = 14.dp),
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Text("Palette", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        listOf(
                            AuraPalette.MONOCHROME to "Graphite",
                            AuraPalette.STONE to "Warm Stone",
                            AuraPalette.PINE to "Deep Pine",
                        ).forEach { (pal, label) ->
                            val selected = state.palette == pal
                            val preview = auraColorsFor(pal, c.isDark)
                            Row(
                                modifier = Modifier
                                    .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                    .clip(RoundedCornerShape(AuraRadius.Md))
                                    .background(if (selected) c.primaryBg else c.surface2)
                                    .clickable(role = Role.Button) { onSelectPalette(pal) }
                                    .padding(horizontal = 12.dp, vertical = 10.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                Row(horizontalArrangement = Arrangement.spacedBy(3.dp)) {
                                    Box(
                                        modifier = Modifier
                                            .size(8.dp)
                                            .clip(CircleShape)
                                            .background(preview.bg)
                                            .border(0.75.dp, if (selected) c.primaryFg.copy(alpha = 0.45f) else c.hairlineStrong, CircleShape),
                                    )
                                    Box(
                                        modifier = Modifier
                                            .size(8.dp)
                                            .clip(CircleShape)
                                            .background(preview.primaryBg)
                                            .border(0.75.dp, if (selected) c.primaryFg.copy(alpha = 0.45f) else c.hairlineStrong, CircleShape),
                                    )
                                }
                                Text(
                                    text = label,
                                    style = MaterialTheme.typography.labelMedium,
                                    color = if (selected) c.primaryFg else c.ink2,
                                )
                            }
                        }
                    }

                    HorizontalDivider(color = c.hairline)

                    Text("Theme", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        listOf(
                            AuraThemeMode.SYSTEM to "System",
                            AuraThemeMode.DARK to "Dark",
                            AuraThemeMode.LIGHT to "Light",
                        ).forEach { (mode, label) ->
                            val selected = state.themeMode == mode
                            Box(
                                modifier = Modifier
                                    .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                    .clip(RoundedCornerShape(AuraRadius.Md))
                                    .background(if (selected) c.primaryBg else c.surface2)
                                    .clickable(role = Role.Button) { onSelectThemeMode(mode) }
                                    .padding(horizontal = 14.dp, vertical = 10.dp),
                                contentAlignment = Alignment.Center,
                            ) {
                                Text(
                                    text = label,
                                    style = MaterialTheme.typography.labelMedium,
                                    color = if (selected) c.primaryFg else c.ink2,
                                )
                            }
                        }
                    }
                }
            }

            SettingsSection("TALK PREFERENCES") {
                val talkPrefs = state.talkPreferences
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 14.dp, vertical = 14.dp),
                    verticalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Text("Conversation Mode", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        TalkMode.entries.forEach { mode ->
                            val selected = talkPrefs.mode == mode
                            Box(
                                modifier = Modifier
                                    .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                    .clip(RoundedCornerShape(AuraRadius.Md))
                                    .background(if (selected) c.primaryBg else c.surface2)
                                    .clickable(role = Role.Button) {
                                        onUpdateTalkPreferences { it.copy(mode = mode) }
                                    }
                                    .padding(horizontal = 12.dp, vertical = 10.dp),
                                contentAlignment = Alignment.Center,
                            ) {
                                Text(
                                    text = mode.label,
                                    style = MaterialTheme.typography.labelMedium,
                                    color = if (selected) c.primaryFg else c.ink2,
                                )
                            }
                        }
                    }
                    Text("Voice Output", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        listOf(
                            TalkTtsMode.DEVICE to "Device voice",
                            TalkTtsMode.SERVER to "Server voice",
                        ).forEach { (ttsMode, label) ->
                            val selected = talkPrefs.ttsMode == ttsMode
                            Box(
                                modifier = Modifier
                                    .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                    .clip(RoundedCornerShape(AuraRadius.Md))
                                    .background(if (selected) c.primaryBg else c.surface2)
                                    .clickable(role = Role.Button) {
                                        onUpdateTalkPreferences { it.copy(ttsMode = ttsMode) }
                                    }
                                    .padding(horizontal = 12.dp, vertical = 10.dp),
                                contentAlignment = Alignment.Center,
                            ) {
                                Text(
                                    text = label,
                                    style = MaterialTheme.typography.labelMedium,
                                    color = if (selected) c.primaryFg else c.ink2,
                                )
                            }
                        }
                    }
                }
            }

            SettingsSection("SECURITY & NOTIFICATIONS") {
                SettingsRow(
                    title = "App Lock",
                    subtitle = "Require biometric unlock on open",
                    trailing = {
                        Switch(
                            checked = paired?.appLockEnabled ?: false,
                            onCheckedChange = onToggleAppLock,
                        )
                    },
                )
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                val quietEnabled = paired?.quietHoursEnabled ?: true
                val startMin = paired?.quietHoursStartMinutes ?: QuietHoursPolicy.DEFAULT_START_MINUTES
                val endMin = paired?.quietHoursEndMinutes ?: QuietHoursPolicy.DEFAULT_END_MINUTES
                SettingsRow(
                    title = "Quiet Hours",
                    subtitle = if (quietEnabled) {
                        "Silence alerts from ${QuietHoursPolicy.formatMinutes(startMin)} to ${QuietHoursPolicy.formatMinutes(endMin)}"
                    } else {
                        "Alerts play sound and heads-up normally"
                    },
                    trailing = {
                        Switch(
                            checked = quietEnabled,
                            onCheckedChange = onToggleQuietHours,
                        )
                    },
                )
                if (quietEnabled) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(start = 14.dp, end = 14.dp, bottom = 12.dp),
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        Box(
                            modifier = Modifier
                                .weight(1f)
                                .heightIn(min = 48.dp)
                                .clip(RoundedCornerShape(AuraRadius.Md))
                                .background(c.surface2)
                                .clickable(role = Role.Button) {
                                    val idx = QuietHoursStartChoices.indexOf(startMin)
                                    val next = QuietHoursStartChoices[(idx + 1) % QuietHoursStartChoices.size]
                                    onUpdateQuietHoursSchedule(next, endMin)
                                }
                                .padding(horizontal = 12.dp, vertical = 10.dp),
                            contentAlignment = Alignment.CenterStart,
                        ) {
                            Text(
                                text = "Start · ${QuietHoursPolicy.formatMinutes(startMin)}",
                                style = MaterialTheme.typography.labelMedium,
                                color = c.ink,
                            )
                        }
                        Box(
                            modifier = Modifier
                                .weight(1f)
                                .heightIn(min = 48.dp)
                                .clip(RoundedCornerShape(AuraRadius.Md))
                                .background(c.surface2)
                                .clickable(role = Role.Button) {
                                    val idx = QuietHoursEndChoices.indexOf(endMin)
                                    val next = QuietHoursEndChoices[(idx + 1) % QuietHoursEndChoices.size]
                                    onUpdateQuietHoursSchedule(startMin, next)
                                }
                                .padding(horizontal = 12.dp, vertical = 10.dp),
                            contentAlignment = Alignment.CenterStart,
                        ) {
                            Text(
                                text = "End · ${QuietHoursPolicy.formatMinutes(endMin)}",
                                style = MaterialTheme.typography.labelMedium,
                                color = c.ink,
                            )
                        }
                    }
                }
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Column(modifier = Modifier.weight(1f)) {
                            Text("Private Push Notifications", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
                            Text(
                                text = if (!paired?.pushTarget.isNullOrBlank()) {
                                    "Registered · ${paired?.pushProvider ?: "unifiedpush"}"
                                } else {
                                    "No message content leaves Aura; paste your UnifiedPush HTTPS URL"
                                },
                                style = MaterialTheme.typography.labelMedium,
                                color = if (!paired?.pushTarget.isNullOrBlank()) c.ok else c.ink3,
                            )
                        }
                        if (!paired?.pushTarget.isNullOrBlank()) {
                            Box(
                                modifier = Modifier
                                    .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                    .clip(RoundedCornerShape(AuraRadius.Sm))
                                    .clickable(role = Role.Button, onClick = onUnregisterPush)
                                    .padding(horizontal = 8.dp),
                                contentAlignment = Alignment.Center,
                            ) {
                                Text(
                                    text = "Disable",
                                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                    color = c.danger,
                                )
                            }
                        }
                    }
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.surface2)
                            .padding(start = 10.dp, end = 4.dp, top = 4.dp, bottom = 4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Box(modifier = Modifier.weight(1f)) {
                            if (pushUrl.isEmpty()) {
                                Text("https://ntfy.example.com/aura-wakeup", fontFamily = monoFont, fontSize = 11.5.sp, color = c.ink3)
                            }
                            BasicTextField(
                                value = pushUrl,
                                onValueChange = { pushUrl = it },
                                textStyle = MaterialTheme.typography.bodyMedium.copy(fontFamily = monoFont, fontSize = 11.5.sp, color = c.ink),
                                cursorBrush = SolidColor(c.ink),
                                singleLine = true,
                                modifier = Modifier.fillMaxWidth(),
                            )
                        }
                        Box(
                            modifier = Modifier
                                .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                .clip(RoundedCornerShape(AuraRadius.Sm))
                                .clickable(enabled = pushUrl.startsWith("https://"), role = Role.Button) {
                                    onRegisterUnifiedPush(pushUrl.trim())
                                }
                                .padding(horizontal = 10.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = "Save",
                                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                color = if (pushUrl.startsWith("https://")) c.ink else c.ink3,
                            )
                        }
                    }
                }
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                SettingsRow(
                    title = "Refresh Access Key",
                    subtitle = "Issues a new device access key without signing out",
                    trailing = {
                        Box(
                            modifier = Modifier
                                .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                .clip(RoundedCornerShape(AuraRadius.Sm))
                                .clickable(enabled = !state.rotatingCredential, role = Role.Button, onClick = onRotateCredential)
                                .padding(horizontal = 10.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = if (state.rotatingCredential) "Rotating…" else "Rotate",
                                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                color = if (state.rotatingCredential) c.ink3 else c.ink,
                            )
                        }
                    },
                )
            }

            SettingsSection("DEVICE NODE") {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 48.dp)
                        .clickable(role = Role.Button, onClick = onOpenPairedDevices)
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text("Paired Devices", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
                    Text("Manage", style = MaterialTheme.typography.labelMedium, color = c.ink3)
                }
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 48.dp)
                        .clickable(role = Role.Button, onClick = onOpenReviewerSafety)
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text("Reviewer, Security & Budget", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
                    Text("Configure", style = MaterialTheme.typography.labelMedium, color = c.ink3)
                }
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 48.dp)
                        .clickable(role = Role.Button, onClick = onOpenDeviceCapabilities)
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text("Device Capabilities", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
                    Text("Manage", style = MaterialTheme.typography.labelMedium, color = c.ink3)
                }
            }

            SettingsSection("ABOUT & SECURITY") {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 48.dp)
                        .clickable(role = Role.Button) { showSecurityDetails = !showSecurityDetails }
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text("Security details", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
                    Icon(
                        imageVector = if (showSecurityDetails) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                        contentDescription = if (showSecurityDetails) "Collapse security details" else "Expand security details",
                        tint = c.ink3,
                        modifier = Modifier.size(16.dp),
                    )
                }
                if (showSecurityDetails) {
                    HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                    SettingsRow(
                        title = "Device Key",
                        subtitle = "${paired?.publicKeyAlg ?: "ecdsa_p256"} · ID ${paired?.deviceId ?: "—"}",
                        monoSubtitle = true,
                        trailing = { Text("Active", style = MaterialTheme.typography.labelMedium, color = c.ok) },
                    )
                    HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                    SettingsRow(
                        title = "Server Fingerprint",
                        subtitle = paired?.serverFingerprint?.take(26)?.plus("…") ?: "—",
                        monoSubtitle = true,
                        trailing = { Text("Pinned", style = MaterialTheme.typography.labelSmall, color = c.ink3) },
                    )
                }
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                SettingsRow(
                    title = "App Version",
                    subtitle = "Aura Mobile",
                    trailing = { Text(appVersion, style = MaterialTheme.typography.labelMedium, color = c.ink3) },
                )
            }

            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .clickable(role = Role.Button, onClick = onRequestSignOut),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = "Sign Out & Wipe Local Cache",
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.danger,
                )
            }
        }
    }
}

@Composable
private fun SettingsSection(
    title: String,
    content: @Composable ColumnScope.() -> Unit,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(
            text = title,
            style = MaterialTheme.typography.labelSmall,
            color = c.ink3,
            modifier = Modifier.padding(start = 4.dp),
        )
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(AuraRadius.Lg))
                .background(c.surface),
            content = content,
        )
    }
}

@Composable
private fun SettingsRow(
    title: String,
    subtitle: String,
    monoSubtitle: Boolean = false,
    trailing: @Composable () -> Unit,
) {
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 52.dp)
            .padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Column(modifier = Modifier.weight(1f).padding(end = 12.dp)) {
            Text(title, style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
            Text(
                text = subtitle,
                style = if (monoSubtitle) {
                    MaterialTheme.typography.labelSmall.copy(fontFamily = monoFont, fontSize = 11.sp)
                } else {
                    MaterialTheme.typography.labelMedium
                },
                color = c.ink3,
            )
        }
        trailing()
    }
}
