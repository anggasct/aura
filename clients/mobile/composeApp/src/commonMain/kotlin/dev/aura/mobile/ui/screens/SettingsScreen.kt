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
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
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
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.auraColorsFor

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun SettingsScreen(
    state: AuraUiState,
    onBack: () -> Unit,
    onSelectPalette: (AuraPalette) -> Unit,
    onSelectThemeMode: (AuraThemeMode) -> Unit,
    onToggleAppLock: (Boolean) -> Unit,
    onToggleQuietHours: (Boolean) -> Unit,
    onRegisterUnifiedPush: (String) -> Unit,
    onUnregisterPush: () -> Unit,
    onRotateCredential: () -> Unit,
    onRequestSignOut: () -> Unit,
) {
    val c = LocalAuraColors.current
    val paired = state.paired
    var pushUrl by remember(paired?.pushTarget) { mutableStateOf(paired?.pushTarget.orEmpty()) }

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
                .height(52.dp)
                .padding(horizontal = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            IconButton(onClick = onBack) {
                Icon(AuraIcons.ChevronLeft, contentDescription = "Back", tint = c.ink2, modifier = Modifier.size(21.dp))
            }
            Text("Devices & Security", style = MaterialTheme.typography.titleMedium, color = c.ink)
            Spacer(modifier = Modifier.width(44.dp))
        }
        HorizontalDivider(color = c.hairline)

        Column(
            modifier = Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 18.dp, vertical = 18.dp),
            verticalArrangement = Arrangement.spacedBy(20.dp),
        ) {
            SettingsSection("THIS DEVICE") {
                SettingsRow(
                    title = paired?.deviceName ?: "Unpaired",
                    subtitle = "Hardware ${paired?.publicKeyAlg ?: "ecdsa_p256"} · ID ${paired?.deviceId ?: "—"}",
                    trailing = { Text("Active", style = MaterialTheme.typography.labelMedium, color = c.ok) },
                )
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                SettingsRow(
                    title = "Server Identity Pin",
                    subtitle = paired?.serverFingerprint?.take(26)?.plus("…") ?: "—",
                    monoSubtitle = true,
                    trailing = { Text("Ed25519", style = MaterialTheme.typography.labelSmall, color = c.ink3) },
                )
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
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(if (selected) c.primaryBg else c.surface2)
                                    .clickable { onSelectPalette(pal) }
                                    .padding(horizontal = 11.dp, vertical = 7.dp),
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
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(if (selected) c.primaryBg else c.surface2)
                                    .clickable { onSelectThemeMode(mode) }
                                    .padding(horizontal = 12.dp, vertical = 7.dp),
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
                SettingsRow(
                    title = "Quiet Hours",
                    subtitle = "Urgent approvals bypass quiet hours",
                    trailing = {
                        Switch(
                            checked = paired?.quietHoursEnabled ?: true,
                            onCheckedChange = onToggleQuietHours,
                        )
                    },
                )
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
                            Text("Content-Free Push (UnifiedPush)", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
                            Text(
                                text = if (!paired?.pushTarget.isNullOrBlank()) {
                                    "Registered · ${paired?.pushProvider ?: "unifiedpush"}"
                                } else {
                                    "Zero message text leaves Aura; paste your ntfy / UnifiedPush HTTPS URL"
                                },
                                style = MaterialTheme.typography.labelMedium,
                                color = if (!paired?.pushTarget.isNullOrBlank()) c.ok else c.ink3,
                            )
                        }
                        if (!paired?.pushTarget.isNullOrBlank()) {
                            Text(
                                text = "Disable",
                                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                color = c.danger,
                                modifier = Modifier.clickable(onClick = onUnregisterPush).padding(4.dp),
                            )
                        }
                    }
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(10.dp))
                            .background(c.surface2)
                            .padding(horizontal = 10.dp, vertical = 9.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Box(modifier = Modifier.weight(1f)) {
                            if (pushUrl.isEmpty()) {
                                Text("https://ntfy.example.com/aura-wakeup", fontFamily = FontFamily.Monospace, fontSize = 11.5.sp, color = c.ink3)
                            }
                            BasicTextField(
                                value = pushUrl,
                                onValueChange = { pushUrl = it },
                                textStyle = MaterialTheme.typography.bodyMedium.copy(fontFamily = FontFamily.Monospace, fontSize = 11.5.sp, color = c.ink),
                                cursorBrush = SolidColor(c.ink),
                                singleLine = true,
                                modifier = Modifier.fillMaxWidth(),
                            )
                        }
                        Text(
                            text = "Save",
                            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                            color = if (pushUrl.startsWith("https://")) c.ink else c.ink3,
                            modifier = Modifier.clickable(enabled = pushUrl.startsWith("https://")) {
                                onRegisterUnifiedPush(pushUrl.trim())
                            },
                        )
                    }
                }
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                SettingsRow(
                    title = "Rotate Device Credential",
                    subtitle = "Issues a fresh bearer token with grace window",
                    trailing = {
                        Text(
                            text = "Rotate",
                            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                            color = c.ink,
                            modifier = Modifier.clickable(onClick = onRotateCredential).padding(4.dp),
                        )
                    },
                )
            }

            SettingsSection("DEVICE CAPABILITIES") {
                SettingsRow(
                    title = "Camera & Photos",
                    subtitle = "Asked just in time on first use",
                    trailing = { Text("Just-in-time", style = MaterialTheme.typography.labelSmall, color = c.ink3) },
                )
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                SettingsRow(
                    title = "Microphone (Voice)",
                    subtitle = "Used only while Voice Mode is open",
                    trailing = { Text("Just-in-time", style = MaterialTheme.typography.labelSmall, color = c.ink3) },
                )
            }

            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(48.dp)
                    .clip(RoundedCornerShape(14.dp))
                    .background(c.dangerBg)
                    .clickable(onClick = onRequestSignOut),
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
                .clip(RoundedCornerShape(16.dp))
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
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 14.dp, vertical = 13.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Column(modifier = Modifier.weight(1f).padding(end = 12.dp)) {
            Text(title, style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
            Text(
                text = subtitle,
                style = if (monoSubtitle) {
                    MaterialTheme.typography.labelSmall.copy(fontFamily = FontFamily.Monospace, fontSize = 11.sp)
                } else {
                    MaterialTheme.typography.labelMedium
                },
                color = c.ink3,
            )
        }
        trailing()
    }
}
