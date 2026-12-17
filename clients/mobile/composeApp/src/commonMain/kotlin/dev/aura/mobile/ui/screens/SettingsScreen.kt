package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.text.BasicTextField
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
    onSignOutAndWipe: () -> Unit,
) {
    val c = LocalAuraColors.current
    val paired = state.paired
    var pushUrl by remember(paired?.pushTarget) { mutableStateOf(paired?.pushTarget.orEmpty()) }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .navigationBarsPadding(),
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
                .padding(horizontal = 18.dp, vertical = 16.dp),
            verticalArrangement = Arrangement.spacedBy(22.dp),
        ) {
            SettingsSection("THIS DEVICE") {
                SettingsRow(
                    title = paired?.deviceName ?: "Unpaired",
                    subtitle = "Hardware ${paired?.publicKeyAlg ?: "ecdsa_p256"} · ID ${paired?.deviceId ?: "—"}",
                    trailing = { Text("Active", style = MaterialTheme.typography.labelMedium, color = c.ok) },
                )
                SettingsRow(
                    title = "Server Identity Pin",
                    subtitle = paired?.serverFingerprint?.take(26)?.plus("…") ?: "—",
                    monoSubtitle = true,
                    trailing = { Text("Ed25519", style = MaterialTheme.typography.labelSmall, color = c.ink3) },
                )
            }

            SettingsSection("APPEARANCE") {
                Column(
                    modifier = Modifier.fillMaxWidth().padding(vertical = 10.dp),
                    verticalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Text("Palette", style = MaterialTheme.typography.bodyMedium, color = c.ink)
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        listOf(
                            AuraPalette.MONOCHROME to "Graphite",
                            AuraPalette.STONE to "Warm Stone",
                            AuraPalette.PINE to "Deep Pine",
                        ).forEach { (pal, label) ->
                            val selected = state.palette == pal
                            Box(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(9.dp))
                                    .background(if (selected) c.primaryBg else c.surface)
                                    .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(9.dp))
                                    .clickable { onSelectPalette(pal) }
                                    .padding(horizontal = 11.dp, vertical = 7.dp),
                            ) {
                                Text(label, style = MaterialTheme.typography.labelMedium, color = if (selected) c.primaryFg else c.ink2)
                            }
                        }
                    }

                    Text("Theme", style = MaterialTheme.typography.bodyMedium, color = c.ink, modifier = Modifier.padding(top = 4.dp))
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        listOf(
                            AuraThemeMode.SYSTEM to "System",
                            AuraThemeMode.DARK to "Dark",
                            AuraThemeMode.LIGHT to "Light",
                        ).forEach { (mode, label) ->
                            val selected = state.themeMode == mode
                            Box(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(9.dp))
                                    .background(if (selected) c.primaryBg else c.surface)
                                    .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(9.dp))
                                    .clickable { onSelectThemeMode(mode) }
                                    .padding(horizontal = 11.dp, vertical = 7.dp),
                            ) {
                                Text(label, style = MaterialTheme.typography.labelMedium, color = if (selected) c.primaryFg else c.ink2)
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
                Column(
                    modifier = Modifier.fillMaxWidth().padding(vertical = 12.dp),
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
                            .background(c.surface)
                            .border(1.dp, c.hairlineStrong, RoundedCornerShape(10.dp))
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
                HorizontalDivider(color = c.hairline)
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
                SettingsRow(
                    title = "Microphone (Voice)",
                    subtitle = "Used only while Voice Mode is open",
                    trailing = { Text("Just-in-time", style = MaterialTheme.typography.labelSmall, color = c.ink3) },
                )
            }

            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(46.dp)
                    .clip(RoundedCornerShape(13.dp))
                    .border(1.dp, c.hairlineStrong, RoundedCornerShape(13.dp))
                    .clickable(onClick = onSignOutAndWipe),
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
    content: @Composable () -> Unit,
) {
    val c = LocalAuraColors.current
    Column(modifier = Modifier.fillMaxWidth()) {
        Text(title, style = MaterialTheme.typography.labelSmall, color = c.ink3, modifier = Modifier.padding(bottom = 8.dp))
        HorizontalDivider(color = c.hairline)
        content()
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
        modifier = Modifier.fillMaxWidth().padding(vertical = 12.dp),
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
    HorizontalDivider(color = c.hairline)
}
