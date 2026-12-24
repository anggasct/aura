package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.TalkMode
import dev.aura.mobile.protocol.TalkPreferences
import dev.aura.mobile.protocol.TalkTtsMode
import dev.aura.mobile.relay.ActiveTransportMode
import dev.aura.mobile.relay.RelayProtocol
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.QuietHoursPolicy
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraModalBottomSheet
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraSegmentOption
import dev.aura.mobile.ui.components.AuraSegmentedControl
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.components.DeliveryModeSelector
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.ConfigSectionTab
import dev.aura.mobile.ui.state.DeliveryModeOptions
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import dev.aura.mobile.ui.theme.auraColorsFor
import dev.aura.mobile.update.AppUpdatePhase
import dev.aura.mobile.update.AppUpdateUiState

private val QuietHoursStartChoices = listOf(21 * 60, 22 * 60, 23 * 60, 0)
private val QuietHoursEndChoices = listOf(6 * 60, 7 * 60, 8 * 60, 9 * 60)

@Immutable
data class SettingsScreenCallbacks(
    val onBack: () -> Unit,
    val onOpenIntegrations: () -> Unit = {},
    val onSelectPalette: (AuraPalette) -> Unit,
    val onSelectThemeMode: (AuraThemeMode) -> Unit,
    val onToggleAppLock: (Boolean) -> Unit,
    val onToggleQuietHours: (Boolean) -> Unit,
    val onUpdateQuietHoursSchedule: (Int, Int) -> Unit = { _, _ -> },
    val onSelectDefaultDeliveryMode: (String) -> Unit = {},
    val onUpdateTalkPreferences: ((TalkPreferences) -> TalkPreferences) -> Unit = {},
    val onReconnect: () -> Unit = {},
    val onRegisterUnifiedPush: (String) -> Unit,
    val onUnregisterPush: () -> Unit,
    val onRotateCredential: () -> Unit,
    val onRequestSignOut: () -> Unit,
    val onOpenDevicesAndNodes: () -> Unit = {},
    val onOpenLinkWebSession: () -> Unit = {},
    val onOpenProjects: () -> Unit = {},
    val onOpenReviewerSafety: () -> Unit = {},
    val onOpenConfigControl: (ConfigSectionTab) -> Unit = {},
    val onOpenFiduciaryCenter: () -> Unit = {},
    val onOpenPrivacyEdge: () -> Unit = {},
    val onOpenMeshSync: () -> Unit = {},
    val onOpenServerUpdates: () -> Unit = {},
    val onCheckForAppUpdate: () -> Unit = {},
    val onDownloadAppUpdate: () -> Unit = {},
    val onInstallAppUpdate: () -> Unit = {},
)

@Composable
fun SettingsScreen(
    state: AuraUiState,
    callbacks: SettingsScreenCallbacks,
    appVersion: String = "0.1.0",
) {
    val c = LocalAuraColors.current
    val paired = state.paired
    var pushUrl by remember(paired?.pushTarget) { mutableStateOf(paired?.pushTarget.orEmpty()) }
    var showSecurityDetails by remember { mutableStateOf(false) }
    var showDeliverySheet by remember { mutableStateOf(false) }
    var showTalkSheet by remember { mutableStateOf(false) }
    var showPushSheet by remember { mutableStateOf(false) }

    val connectionLabel = when (state.connectionState) {
        RealtimeConnectionState.CONNECTED -> "Connected"
        RealtimeConnectionState.CONNECTING -> "Reconnecting…"
        RealtimeConnectionState.DISCONNECTED -> "Offline"
        RealtimeConnectionState.REVOKED -> "Signed out"
        RealtimeConnectionState.UPGRADE_REQUIRED -> "Update required"
    }
    val connectionColor = when (state.connectionState) {
        RealtimeConnectionState.CONNECTED -> c.ok
        RealtimeConnectionState.CONNECTING -> c.warn
        RealtimeConnectionState.DISCONNECTED,
        RealtimeConnectionState.REVOKED,
        RealtimeConnectionState.UPGRADE_REQUIRED,
        -> c.danger
    }
    val activeDeliveryTitle = DeliveryModeOptions.firstOrNull {
        it.mode.equals(state.defaultDeliveryMode.trim(), ignoreCase = true)
    }?.title ?: "Queue"
    val talkSummary = buildString {
        append(state.talkPreferences.mode.label)
        append(" · ")
        append(
            when (state.talkPreferences.ttsMode) {
                TalkTtsMode.AUTO -> "Auto voice"
                TalkTtsMode.DEVICE -> "Device voice"
                TalkTtsMode.SERVER -> "Server voice"
            },
        )
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        AuraTopBar(
            title = "Settings",
            onNavigateBack = callbacks.onBack,
        )

        Column(
            modifier = Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 18.dp, vertical = 18.dp),
            verticalArrangement = Arrangement.spacedBy(20.dp),
        ) {
            SettingsSection("THIS DEVICE") {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                        Text(
                            text = paired?.deviceName ?: "Unpaired",
                            style = MaterialTheme.typography.titleSmall,
                            color = c.ink,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            Box(
                                modifier = Modifier
                                    .size(7.dp)
                                    .clip(CircleShape)
                                    .background(connectionColor),
                            )
                            Text(
                                text = "$connectionLabel · ${formatConnectionEndpointLabel(paired)}",
                                style = MaterialTheme.typography.labelMedium,
                                color = c.ink3,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                        if (paired != null) {
                            DeviceTransportModeBadge(
                                paired = paired,
                                activeTransportMode = state.activeTransportMode,
                            )
                        }
                    }
                    AuraActionButton(
                        label = "Reconnect",
                        dense = true,
                        onClick = callbacks.onReconnect,
                    )
                }
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                SettingsNavigationRow(
                    icon = AuraIcons.QrCode,
                    title = "Link Web Session",
                    subtitle = "Scan QR code on Aura Web /login to sign in a browser",
                    onClick = callbacks.onOpenLinkWebSession,
                )
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                SettingsRow(
                    title = "App Lock",
                    subtitle = "Require biometric unlock on open",
                    trailing = {
                        Switch(
                            checked = paired?.appLockEnabled ?: false,
                            onCheckedChange = callbacks.onToggleAppLock,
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
                            onCheckedChange = callbacks.onToggleQuietHours,
                        )
                    },
                )
                if (quietEnabled) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(start = 14.dp, end = 14.dp, bottom = 8.dp),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        AuraPillChip(
                            label = "Start · ${QuietHoursPolicy.formatMinutes(startMin)}",
                            onClick = {
                                val idx = QuietHoursStartChoices.indexOf(startMin)
                                val next = QuietHoursStartChoices[(idx + 1) % QuietHoursStartChoices.size]
                                callbacks.onUpdateQuietHoursSchedule(next, endMin)
                            },
                        )
                        AuraPillChip(
                            label = "End · ${QuietHoursPolicy.formatMinutes(endMin)}",
                            onClick = {
                                val idx = QuietHoursEndChoices.indexOf(endMin)
                                val next = QuietHoursEndChoices[(idx + 1) % QuietHoursEndChoices.size]
                                callbacks.onUpdateQuietHoursSchedule(startMin, next)
                            },
                        )
                    }
                }
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                SettingsDrillRow(
                    title = "Private Push Notifications",
                    value = if (!paired?.pushTarget.isNullOrBlank()) {
                        "Active · ${paired?.pushProvider ?: "UnifiedPush"}"
                    } else {
                        "Not configured"
                    },
                    valueColor = if (!paired?.pushTarget.isNullOrBlank()) c.ok else c.ink3,
                    onClick = { showPushSheet = true },
                )
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                SettingsRow(
                    title = "Refresh Access Key",
                    subtitle = "Issues a new device access key without signing out",
                    trailing = {
                        AuraActionButton(
                            label = if (state.rotatingCredential) "Rotating…" else "Rotate",
                            dense = true,
                            enabled = !state.rotatingCredential,
                            onClick = callbacks.onRotateCredential,
                        )
                    },
                )
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 14.dp, vertical = 10.dp),
                    verticalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Text(
                            text = "Palette",
                            style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                            color = c.ink,
                        )
                        Row(
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            listOf(
                                AuraPalette.MONOCHROME to "Graphite",
                                AuraPalette.STONE to "Stone",
                                AuraPalette.PINE to "Pine",
                            ).forEach { (pal, label) ->
                                val selected = state.palette == pal
                                val preview = auraColorsFor(pal, c.isDark)
                                Column(
                                    modifier = Modifier
                                        .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                        .clip(RoundedCornerShape(AuraRadius.Sm))
                                        .clickable(role = Role.RadioButton) { callbacks.onSelectPalette(pal) }
                                        .padding(horizontal = 4.dp, vertical = 4.dp),
                                    horizontalAlignment = Alignment.CenterHorizontally,
                                    verticalArrangement = Arrangement.spacedBy(4.dp, Alignment.CenterVertically),
                                ) {
                                    Box(
                                        modifier = Modifier
                                            .size(22.dp)
                                            .clip(CircleShape)
                                            .background(preview.bg)
                                            .border(
                                                width = if (selected) 2.dp else 1.dp,
                                                color = if (selected) c.ink else c.hairlineStrong,
                                                shape = CircleShape,
                                            ),
                                        contentAlignment = Alignment.Center,
                                    ) {
                                        Box(
                                            modifier = Modifier
                                                .size(10.dp)
                                                .clip(CircleShape)
                                                .background(preview.primaryBg),
                                        )
                                    }
                                    Text(
                                        text = label,
                                        style = MaterialTheme.typography.labelSmall.copy(
                                            fontSize = 10.5.sp,
                                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                                        ),
                                        color = if (selected) c.ink else c.ink3,
                                    )
                                }
                            }
                        }
                    }

                    HorizontalDivider(color = c.hairline)

                    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        Text(
                            text = "Theme",
                            style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                            color = c.ink,
                        )
                        AuraSegmentedControl(
                            options = listOf(
                                AuraSegmentOption(AuraThemeMode.SYSTEM, "System"),
                                AuraSegmentOption(AuraThemeMode.DARK, "Dark"),
                                AuraSegmentOption(AuraThemeMode.LIGHT, "Light"),
                            ),
                            selected = state.themeMode,
                            onSelect = callbacks.onSelectThemeMode,
                        )
                    }
                }
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                SettingsDrillRow(
                    title = "Default Follow-up Mode",
                    value = activeDeliveryTitle,
                    onClick = { showDeliverySheet = true },
                )
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                SettingsDrillRow(
                    title = "Talk Preferences",
                    value = talkSummary,
                    onClick = { showTalkSheet = true },
                )
            }

            SettingsServerGroupsSection(
                state = state,
                callbacks = callbacks,
            )

            if (state.appUpdate.supported) {
                SettingsSection("APP UPDATE") {
                    AppUpdateCardContent(
                        updateState = state.appUpdate,
                        appVersion = appVersion,
                        onCheckForUpdate = callbacks.onCheckForAppUpdate,
                        onDownloadUpdate = callbacks.onDownloadAppUpdate,
                        onInstallUpdate = callbacks.onInstallAppUpdate,
                    )
                }
            }

            SettingsSection("ABOUT") {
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
                        modifier = Modifier.size(AuraIconSize.Sm),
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

            AuraActionButton(
                label = "Sign Out & Wipe Local Cache",
                variant = AuraButtonVariant.Destructive,
                fullWidth = true,
                onClick = callbacks.onRequestSignOut,
            )
        }
    }

    AuraModalBottomSheet(
        visible = showDeliverySheet,
        onDismiss = { showDeliverySheet = false },
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = AuraSpacing.Xl)
                .padding(bottom = AuraSpacing.Xl)
                .navigationBarsPadding(),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            Text("Default Follow-up Mode", style = MaterialTheme.typography.titleMedium, color = c.ink)
            Text(
                text = "Used locally before a session syncs. Sessions without a per-chat override follow the server's runtime.delivery_mode.",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
            )
            DeliveryModeSelector(
                selected = state.defaultDeliveryMode,
                onSelect = callbacks.onSelectDefaultDeliveryMode,
            )
        }
    }

    AuraModalBottomSheet(
        visible = showTalkSheet,
        onDismiss = { showTalkSheet = false },
    ) {
        val talkPrefs = state.talkPreferences
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = AuraSpacing.Xl)
                .padding(bottom = AuraSpacing.Xl)
                .navigationBarsPadding(),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            Text("Talk Preferences", style = MaterialTheme.typography.titleMedium, color = c.ink)
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text("Conversation Mode", style = MaterialTheme.typography.labelMedium, color = c.ink2)
                AuraSegmentedControl(
                    options = TalkMode.entries.map { AuraSegmentOption(it, it.label) },
                    selected = talkPrefs.mode,
                    onSelect = { mode -> callbacks.onUpdateTalkPreferences { it.copy(mode = mode) } },
                )
            }
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text("Voice Output", style = MaterialTheme.typography.labelMedium, color = c.ink2)
                AuraSegmentedControl(
                    options = listOf(
                        AuraSegmentOption(TalkTtsMode.AUTO, "Auto"),
                        AuraSegmentOption(TalkTtsMode.DEVICE, "Device"),
                        AuraSegmentOption(TalkTtsMode.SERVER, "Server"),
                    ),
                    selected = talkPrefs.ttsMode,
                    onSelect = { ttsMode -> callbacks.onUpdateTalkPreferences { it.copy(ttsMode = ttsMode) } },
                )
            }
        }
    }

    AuraModalBottomSheet(
        visible = showPushSheet,
        onDismiss = { showPushSheet = false },
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = AuraSpacing.Xl)
                .padding(bottom = AuraSpacing.Xl)
                .imePadding()
                .navigationBarsPadding(),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            Text("Private Push Notifications", style = MaterialTheme.typography.titleMedium, color = c.ink)
            Text(
                text = "No message content leaves Aura. Paste your UnifiedPush HTTPS endpoint URL to receive silent wakeups.",
                style = MaterialTheme.typography.bodyMedium,
                color = c.ink2,
            )
            AuraTextField(
                value = pushUrl,
                onValueChange = { pushUrl = it },
                label = "UNIFIEDPUSH HTTPS URL",
                placeholder = "https://ntfy.example.com/aura-wakeup",
                monospace = true,
                singleLine = true,
            )
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                if (!paired?.pushTarget.isNullOrBlank()) {
                    AuraActionButton(
                        label = "Disable",
                        variant = AuraButtonVariant.Destructive,
                        fullWidth = true,
                        onClick = {
                            callbacks.onUnregisterPush()
                            showPushSheet = false
                        },
                        modifier = Modifier.weight(1f),
                    )
                }
                AuraActionButton(
                    label = "Save",
                    variant = AuraButtonVariant.Primary,
                    fullWidth = true,
                    enabled = pushUrl.trim().startsWith("https://"),
                    onClick = {
                        callbacks.onRegisterUnifiedPush(pushUrl.trim())
                        showPushSheet = false
                    },
                    modifier = Modifier.weight(1f),
                )
            }
        }
    }
}

@Composable
private fun SettingsServerGroupsSection(
    state: AuraUiState,
    callbacks: SettingsScreenCallbacks,
) {
    val c = LocalAuraColors.current
    val restartBadge = if (state.configControl.pendingRestart) "Restart" else null
    val activeProjectCount = state.projects.count { !it.archived }
    val projectSubtitle = if (activeProjectCount > 0) {
        "$activeProjectCount active · Instructions, defaults & attached folders"
    } else {
        "Organize chats, standing instructions & attached folders"
    }

    SettingsSection("WORKSPACE") {
        SettingsNavigationRow(
            icon = AuraIcons.Folder,
            title = "Projects",
            subtitle = projectSubtitle,
            onClick = callbacks.onOpenProjects,
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.Sliders,
            title = ConfigSectionTab.MODELS_BUDGET.label,
            subtitle = ConfigSectionTab.MODELS_BUDGET.subtitle,
            badgeText = restartBadge,
            onClick = { callbacks.onOpenConfigControl(ConfigSectionTab.MODELS_BUDGET) },
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.Sparkles,
            title = ConfigSectionTab.PERSONAS_STAFF.label,
            subtitle = ConfigSectionTab.PERSONAS_STAFF.subtitle,
            onClick = { callbacks.onOpenConfigControl(ConfigSectionTab.PERSONAS_STAFF) },
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.Layers,
            title = ConfigSectionTab.MEMORY_KNOWLEDGE.label,
            subtitle = ConfigSectionTab.MEMORY_KNOWLEDGE.subtitle,
            onClick = { callbacks.onOpenConfigControl(ConfigSectionTab.MEMORY_KNOWLEDGE) },
        )
    }

    SettingsSection("CONNECTIVITY") {
        SettingsNavigationRow(
            icon = AuraIcons.Plug,
            title = ConfigSectionTab.CHANNELS.label,
            subtitle = ConfigSectionTab.CHANNELS.subtitle,
            onClick = { callbacks.onOpenConfigControl(ConfigSectionTab.CHANNELS) },
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.Sparkles,
            title = ConfigSectionTab.VOICE_MEDIA.label,
            subtitle = ConfigSectionTab.VOICE_MEDIA.subtitle,
            onClick = { callbacks.onOpenConfigControl(ConfigSectionTab.VOICE_MEDIA) },
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.Plug,
            title = ConfigSectionTab.TOOLS_EXTENSIONS.label,
            subtitle = ConfigSectionTab.TOOLS_EXTENSIONS.subtitle,
            onClick = { callbacks.onOpenConfigControl(ConfigSectionTab.TOOLS_EXTENSIONS) },
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.Sliders,
            title = ConfigSectionTab.BROADCAST_QUIET_HOURS.label,
            subtitle = ConfigSectionTab.BROADCAST_QUIET_HOURS.subtitle,
            onClick = { callbacks.onOpenConfigControl(ConfigSectionTab.BROADCAST_QUIET_HOURS) },
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.Plug,
            title = "Integrations & Trust",
            subtitle = "Plugins, MCP servers & A2A peers",
            onClick = callbacks.onOpenIntegrations,
        )
    }

    SettingsGovernanceAndFleetSections(state = state, callbacks = callbacks)
}

@Composable
private fun SettingsGovernanceAndFleetSections(
    state: AuraUiState,
    callbacks: SettingsScreenCallbacks,
) {
    val c = LocalAuraColors.current
    val computeNodes = state.nodeTargets.filter { it.isComputeNode }
    val onlineCount = computeNodes.count { it.online }
    val totalNodes = computeNodes.size
    val haltedCount = computeNodes.count { it.panicHalted }
    val webCount = state.webSessions.sessions.size
    val devicesSubtitle = when {
        haltedCount > 0 -> "$haltedCount halted · Web sessions, paired apps & nodes"
        webCount > 0 && totalNodes > 0 -> "$webCount web · $onlineCount/$totalNodes nodes online"
        webCount > 0 -> "$webCount active web session${if (webCount == 1) "" else "s"} · Paired apps"
        totalNodes > 0 -> "$onlineCount/$totalNodes nodes online · Paired apps & web sessions"
        else -> "Active web sessions, paired apps & device access"
    }

    SettingsSection("GOVERNANCE & SAFETY") {
        SettingsNavigationRow(
            icon = AuraIcons.Lock,
            title = ConfigSectionTab.SECRETS_VAULT.label,
            subtitle = ConfigSectionTab.SECRETS_VAULT.subtitle,
            onClick = { callbacks.onOpenConfigControl(ConfigSectionTab.SECRETS_VAULT) },
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.Shield,
            title = ConfigSectionTab.SECURITY_APPROVALS.label,
            subtitle = ConfigSectionTab.SECURITY_APPROVALS.subtitle,
            onClick = { callbacks.onOpenConfigControl(ConfigSectionTab.SECURITY_APPROVALS) },
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.Shield,
            title = "Reviewer & Guardrail Rules",
            subtitle = "Live approval posture, sandbox rules & spend caps",
            onClick = callbacks.onOpenReviewerSafety,
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.Lock,
            title = ConfigSectionTab.FIDUCIARY_PRIVACY.label,
            subtitle = "Constitution, emergency halt, trust ladder & receipts",
            badgeText = if (state.fiduciaryCenter.attentionCount > 0) "${state.fiduciaryCenter.attentionCount}" else null,
            onClick = callbacks.onOpenFiduciaryCenter,
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.Sparkles,
            title = "Privacy & Edge AI",
            subtitle = "PII scrub status, tester & on-device SLM",
            onClick = callbacks.onOpenPrivacyEdge,
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.Sparkles,
            title = ConfigSectionTab.SELF_IMPROVEMENT.label,
            subtitle = ConfigSectionTab.SELF_IMPROVEMENT.subtitle,
            onClick = { callbacks.onOpenConfigControl(ConfigSectionTab.SELF_IMPROVEMENT) },
        )
    }

    SettingsSection("FLEET & DEVICES") {
        SettingsNavigationRow(
            icon = AuraIcons.Layers,
            title = "Active Sessions & Apps",
            subtitle = devicesSubtitle,
            badgeText = if (haltedCount > 0) "$haltedCount halted" else null,
            onClick = callbacks.onOpenDevicesAndNodes,
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.Sliders,
            title = ConfigSectionTab.NODES.label,
            subtitle = ConfigSectionTab.NODES.subtitle,
            onClick = { callbacks.onOpenConfigControl(ConfigSectionTab.NODES) },
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.GitBranch,
            title = ConfigSectionTab.MESH_SYNC.label,
            subtitle = "E2EE peers, leader lease, failover & blind relay",
            badgeText = if (state.meshSync.withholdingAlert) "Alert" else null,
            onClick = callbacks.onOpenMeshSync,
        )
    }

    SettingsSection("SYSTEM") {
        SettingsNavigationRow(
            icon = AuraIcons.Download,
            title = "Server Updates",
            subtitle = "Check for signed server updates or restore a backup",
            badgeText = if (state.serverUpdate.checkResult?.updateAvailable == true) "Update" else null,
            onClick = callbacks.onOpenServerUpdates,
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.Sliders,
            title = ConfigSectionTab.OPERATIONS_RUNTIME.label,
            subtitle = ConfigSectionTab.OPERATIONS_RUNTIME.subtitle,
            onClick = { callbacks.onOpenConfigControl(ConfigSectionTab.OPERATIONS_RUNTIME) },
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.Layers,
            title = ConfigSectionTab.ADVANCED_INSPECTOR.label,
            subtitle = ConfigSectionTab.ADVANCED_INSPECTOR.subtitle,
            onClick = { callbacks.onOpenConfigControl(ConfigSectionTab.ADVANCED_INSPECTOR) },
        )
        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
        SettingsNavigationRow(
            icon = AuraIcons.GitBranch,
            title = ConfigSectionTab.REVISIONS.label,
            subtitle = ConfigSectionTab.REVISIONS.subtitle,
            onClick = { callbacks.onOpenConfigControl(ConfigSectionTab.REVISIONS) },
        )
    }
}

@Composable
private fun SettingsNavigationRow(
    icon: ImageVector,
    title: String,
    subtitle: String,
    badgeText: String? = null,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .sizeIn(minHeight = 52.dp)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        SettingsLeadingIcon(icon)
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(
                text = title,
                style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = subtitle,
                style = MaterialTheme.typography.labelMedium,
                color = c.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        if (!badgeText.isNullOrBlank()) {
            Box(
                modifier = Modifier
                    .clip(CircleShape)
                    .background(c.warnBg)
                    .padding(horizontal = 8.dp, vertical = 2.dp),
            ) {
                Text(
                    text = badgeText,
                    style = MaterialTheme.typography.labelSmall,
                    color = c.warn,
                )
            }
        }
        Icon(AuraIcons.ChevronRight, contentDescription = null, tint = c.ink3, modifier = Modifier.size(AuraIconSize.Sm))
    }
}

@Composable
private fun SettingsDrillRow(
    title: String,
    value: String,
    valueColor: androidx.compose.ui.graphics.Color = LocalAuraColors.current.ink3,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 48.dp)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(
            text = title,
            style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
            color = c.ink,
            modifier = Modifier.weight(1f),
        )
        Text(
            text = value,
            style = MaterialTheme.typography.labelMedium,
            color = valueColor,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Icon(AuraIcons.ChevronRight, contentDescription = null, tint = c.ink3, modifier = Modifier.size(AuraIconSize.Sm))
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

@Composable
private fun AppUpdateCardContent(
    updateState: AppUpdateUiState,
    appVersion: String,
    onCheckForUpdate: () -> Unit,
    onDownloadUpdate: () -> Unit,
    onInstallUpdate: () -> Unit,
) {
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    val installedVersion = updateState.currentVersionName.ifBlank { appVersion }
    val statusSubtitle = when (updateState.phase) {
        AppUpdatePhase.IDLE -> "Signed GitHub Releases · v$installedVersion"
        AppUpdatePhase.CHECKING -> "Checking signed release manifest…"
        AppUpdatePhase.UP_TO_DATE -> "Up to date · v$installedVersion"
        AppUpdatePhase.AVAILABLE -> {
            val remote = updateState.availableUpdate
            if (remote != null) "v${remote.versionName} available" else "Update available"
        }
        AppUpdatePhase.DOWNLOADING -> "Downloading & verifying SHA-256…"
        AppUpdatePhase.READY_TO_INSTALL -> "Verified & ready to install"
        AppUpdatePhase.ERROR -> "Update verification stopped"
    }
    val actionLabel = when (updateState.phase) {
        AppUpdatePhase.CHECKING -> "Checking…"
        AppUpdatePhase.DOWNLOADING -> "Working…"
        AppUpdatePhase.ERROR -> "Retry"
        else -> "Check"
    }
    val canCheck = updateState.phase != AppUpdatePhase.CHECKING &&
        updateState.phase != AppUpdatePhase.DOWNLOADING

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            SettingsLeadingIcon(AuraIcons.Download)
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                Text(
                    text = "Aura Mobile Updates",
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                    color = c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    text = statusSubtitle,
                    style = MaterialTheme.typography.labelMedium,
                    color = when (updateState.phase) {
                        AppUpdatePhase.UP_TO_DATE, AppUpdatePhase.READY_TO_INSTALL -> c.ok
                        AppUpdatePhase.ERROR -> c.danger
                        else -> c.ink3
                    },
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            AuraActionButton(
                label = actionLabel,
                dense = true,
                enabled = canCheck,
                onClick = onCheckForUpdate,
            )
        }

        when (updateState.phase) {
            AppUpdatePhase.IDLE, AppUpdatePhase.CHECKING -> Unit

            AppUpdatePhase.UP_TO_DATE -> {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface2)
                        .padding(horizontal = 10.dp, vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Icon(
                        imageVector = AuraIcons.Check,
                        contentDescription = null,
                        tint = c.ok,
                        modifier = Modifier.size(AuraIconSize.Sm),
                    )
                    Text(
                        text = "Installed build v$installedVersion matches the latest signed release.",
                        style = MaterialTheme.typography.labelMedium,
                        color = c.ink2,
                    )
                }
            }

            AppUpdatePhase.AVAILABLE -> {
                val remote = updateState.availableUpdate
                if (remote != null) {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .background(c.surface2)
                            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
                            .padding(12.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Text(
                                text = "v${remote.versionName} (${remote.tag})",
                                style = MaterialTheme.typography.labelMedium.copy(
                                    fontFamily = monoFont,
                                    fontWeight = FontWeight.SemiBold,
                                ),
                                color = c.ink,
                            )
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(4.dp),
                            ) {
                                Icon(
                                    imageVector = AuraIcons.Shield,
                                    contentDescription = null,
                                    tint = c.ok,
                                    modifier = Modifier.size(AuraIconSize.Xs),
                                )
                                Text(
                                    text = "Signed Release",
                                    style = MaterialTheme.typography.labelSmall,
                                    color = c.ok,
                                )
                            }
                        }
                        if (remote.notes.isNotBlank()) {
                            Text(
                                text = remote.notes,
                                style = MaterialTheme.typography.bodySmall,
                                color = c.ink2,
                                maxLines = 6,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                        AuraActionButton(
                            label = "Download & Verify",
                            variant = AuraButtonVariant.Primary,
                            fullWidth = true,
                            onClick = onDownloadUpdate,
                        )
                    }
                }
            }

            AppUpdatePhase.DOWNLOADING -> {
                val progress = updateState.downloadProgress
                val fraction = progress?.fraction
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface2)
                        .padding(12.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(
                            text = "Verifying APK integrity",
                            style = MaterialTheme.typography.labelMedium,
                            color = c.ink2,
                        )
                        Text(
                            text = formatUpdateBytesProgress(progress?.bytesDownloaded ?: 0L, progress?.totalBytes),
                            style = MaterialTheme.typography.labelSmall.copy(fontFamily = monoFont),
                            color = c.ink3,
                        )
                    }
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(4.dp)
                            .clip(CircleShape)
                            .background(c.hairlineStrong),
                    ) {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth(fraction ?: 0.25f)
                                .height(4.dp)
                                .clip(CircleShape)
                                .background(c.ink),
                        )
                    }
                }
            }

            AppUpdatePhase.READY_TO_INSTALL -> {
                val remote = updateState.availableUpdate
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface2)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
                        .padding(12.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Icon(
                            imageVector = AuraIcons.Shield,
                            contentDescription = null,
                            tint = c.ok,
                            modifier = Modifier.size(AuraIconSize.Sm),
                        )
                        Text(
                            text = "SHA-256 & signing certificate verified",
                            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.Medium),
                            color = c.ok,
                        )
                    }
                    if (remote != null && remote.notes.isNotBlank()) {
                        Text(
                            text = remote.notes,
                            style = MaterialTheme.typography.bodySmall,
                            color = c.ink2,
                            maxLines = 5,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    AuraActionButton(
                        label = "Install Update",
                        variant = AuraButtonVariant.Primary,
                        fullWidth = true,
                        onClick = onInstallUpdate,
                    )
                }
            }

            AppUpdatePhase.ERROR -> {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.dangerBg)
                        .padding(12.dp),
                    verticalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Icon(
                            imageVector = AuraIcons.AlertTriangle,
                            contentDescription = null,
                            tint = c.danger,
                            modifier = Modifier.size(AuraIconSize.Sm),
                        )
                        Text(
                            text = updateState.errorMessage ?: "Update failed verification.",
                            style = MaterialTheme.typography.labelMedium,
                            color = c.danger,
                        )
                    }
                    if (!updateState.errorCode.isNullOrBlank()) {
                        Text(
                            text = updateState.errorCode,
                            style = MaterialTheme.typography.labelSmall.copy(fontFamily = monoFont),
                            color = c.ink3,
                        )
                    }
                }
            }
        }
    }
}

private fun formatUpdateBytesProgress(downloaded: Long, total: Long?): String {
    val mbDown = downloaded / (1024.0 * 1024.0)
    val downStr = formatTenths(mbDown)
    return if (total != null && total > 0L) {
        val mbTotal = total / (1024.0 * 1024.0)
        "$downStr / ${formatTenths(mbTotal)} MB"
    } else {
        "$downStr MB"
    }
}

private fun formatTenths(value: Double): String {
    val scaled = kotlin.math.round(value * 10.0).toLong()
    val whole = scaled / 10L
    val frac = kotlin.math.abs(scaled % 10L)
    return "$whole.$frac"
}

@Composable
private fun DeviceTransportModeBadge(
    paired: PairedDeviceState,
    activeTransportMode: ActiveTransportMode,
) {
    val c = LocalAuraColors.current
    val usingRelay = activeTransportMode == ActiveTransportMode.ENCRYPTED_RELAY_E2EE ||
        (activeTransportMode == ActiveTransportMode.OFFLINE && RelayProtocol.isRelaySyntheticUrl(paired.baseUrl))
    val label = if (usingRelay) "Encrypted Relay · E2EE" else "Direct HTTPS"
    val tint = if (usingRelay) c.ok else c.ink2
    Box(
        modifier = Modifier
            .padding(top = 2.dp)
            .clip(CircleShape)
            .background(c.surface2)
            .border(1.dp, c.hairline, CircleShape)
            .padding(horizontal = 8.dp, vertical = 2.dp),
    ) {
        Text(
            text = label,
            style = MaterialTheme.typography.labelSmall,
            color = tint,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

private fun formatConnectionEndpointLabel(paired: PairedDeviceState?): String {
    if (paired == null) return "Not connected"
    return if (RelayProtocol.isRelaySyntheticUrl(paired.baseUrl)) {
        "Aura Encrypted Relay"
    } else {
        paired.baseUrl
    }
}

@Composable
private fun SettingsLeadingIcon(icon: ImageVector) {
    val c = LocalAuraColors.current
    Box(
        modifier = Modifier
            .size(32.dp)
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(c.surface2)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm)),
        contentAlignment = Alignment.Center,
    ) {
        Icon(icon, contentDescription = null, tint = c.ink2, modifier = Modifier.size(17.dp))
    }
}
