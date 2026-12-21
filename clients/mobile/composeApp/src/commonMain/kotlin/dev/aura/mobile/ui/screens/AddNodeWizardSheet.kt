package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.QrCodeDisplay
import dev.aura.mobile.ui.components.currentEpochMillis
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AddNodeRoleOption
import dev.aura.mobile.ui.state.AddNodeWizardState
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTouchTarget
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import kotlinx.coroutines.delay

fun parseIsoTimestampMillis(iso: String): Long? {
    val regex = Regex("""^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.(\d+))?Z$""")
    val match = regex.matchEntire(iso.trim()) ?: return null
    val year = match.groupValues[1].toIntOrNull() ?: return null
    val month = match.groupValues[2].toIntOrNull() ?: return null
    val day = match.groupValues[3].toIntOrNull() ?: return null
    val hour = match.groupValues[4].toIntOrNull() ?: return null
    val minute = match.groupValues[5].toIntOrNull() ?: return null
    val second = match.groupValues[6].toIntOrNull() ?: return null
    val days = daysSinceEpoch(year, month, day)
    return (((days * 24L + hour) * 60L + minute) * 60L + second) * 1000L
}

private fun daysSinceEpoch(year: Int, month: Int, day: Int): Long {
    val y = if (month <= 2) year - 1 else year
    val era = if (y >= 0) y / 400 else (y - 399) / 400
    val yoe = y - era * 400
    val m = if (month > 2) month - 3 else month + 9
    val doy = (153 * m + 2) / 5 + day - 1
    val doe = yoe * 365 + yoe / 4 - yoe / 100 + doy
    return era.toLong() * 146097L + doe.toLong() - 719468L
}

fun formatPairingCountdown(remainingMs: Long): String {
    if (remainingMs <= 0L) return "Expired"
    val totalSec = remainingMs / 1000L
    val mins = totalSec / 60L
    val secs = totalSec % 60L
    val secStr = if (secs < 10L) "0$secs" else secs.toString()
    return "$mins:$secStr remaining"
}

@Composable
fun AddNodeWizardSheet(
    state: AddNodeWizardState,
    onSelectRole: (AddNodeRoleOption) -> Unit,
    onUpdateSuggestedName: (String) -> Unit,
    onGenerateCode: () -> Unit,
    onCopyText: (String) -> Unit,
    onDismiss: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val issued = state.issuedCode

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .imePadding()
            .navigationBarsPadding(),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 20.dp, end = 8.dp, top = 4.dp, bottom = 6.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text("Pair Device or Node", style = MaterialTheme.typography.titleMedium, color = c.ink)
                Text(
                    text = "Issue a single-use pairing code for a browser, mobile companion, or remote node",
                    style = MaterialTheme.typography.labelMedium,
                    color = c.ink3,
                )
            }
            IconButton(onClick = onDismiss, modifier = Modifier.size(AuraTouchTarget)) {
                Icon(AuraIcons.Close, contentDescription = "Close", tint = c.ink2, modifier = Modifier.size(19.dp))
            }
        }
        HorizontalDivider(color = c.hairline)

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .weight(1f, fill = false)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 20.dp, vertical = 16.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            if (!state.error.isNullOrBlank()) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.dangerBg)
                        .border(1.dp, c.danger.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Md))
                        .padding(12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(16.dp))
                    Text(state.error, style = MaterialTheme.typography.bodySmall, color = c.danger)
                }
            }

            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text("DEVICE ROLE", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                AddNodeRoleOption.entries.forEach { option ->
                    val selected = state.selectedRole == option
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = AuraTouchTarget)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(if (selected) c.surface2 else c.surface)
                            .border(
                                width = if (selected) 1.5.dp else 1.dp,
                                color = if (selected) c.ink else c.hairline,
                                shape = RoundedCornerShape(AuraRadius.Md),
                            )
                            .clickable(role = Role.RadioButton) { onSelectRole(option) }
                            .padding(horizontal = 14.dp, vertical = 11.dp),
                        verticalAlignment = Alignment.Top,
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        Box(
                            modifier = Modifier
                                .padding(top = 3.dp)
                                .size(16.dp)
                                .clip(CircleShape)
                                .border(
                                    width = if (selected) 5.dp else 1.5.dp,
                                    color = if (selected) c.ink else c.ink3,
                                    shape = CircleShape,
                                ),
                        )
                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text(
                                    text = option.title,
                                    style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                                    color = c.ink,
                                )
                                StatusChip(text = option.badge, fg = c.ink2, bg = c.bg)
                            }
                            Text(
                                text = option.description,
                                style = MaterialTheme.typography.bodySmall,
                                color = c.ink2,
                            )
                        }
                    }
                }
            }

            if (issued == null) {
                AuraTextField(
                    value = state.suggestedName,
                    onValueChange = onUpdateSuggestedName,
                    label = "DEVICE NAME (OPTIONAL)",
                    placeholder = when (state.selectedRole) {
                        AddNodeRoleOption.COMPANION -> "Web Browser"
                        AddNodeRoleOption.EXECUTOR -> "MacBook Pro"
                        AddNodeRoleOption.STANDALONE_MESH -> "Home Workstation"
                    },
                    singleLine = true,
                )

                AuraActionButton(
                    label = if (state.loading) "Generating Pairing Code…" else "Generate Pairing Code",
                    variant = AuraButtonVariant.Primary,
                    fullWidth = true,
                    enabled = !state.loading,
                    onClick = onGenerateCode,
                )
            } else {
                val expiresAtMs = remember(issued.expiresAt) { parseIsoTimestampMillis(issued.expiresAt) }
                var nowEpoch by remember(issued.code) { mutableLongStateOf(currentEpochMillis()) }
                LaunchedEffect(issued.code, expiresAtMs) {
                    if (expiresAtMs != null) {
                        while (true) {
                            nowEpoch = currentEpochMillis()
                            if (nowEpoch >= expiresAtMs) break
                            delay(1_000L)
                        }
                    }
                }
                val remainingMs = expiresAtMs?.let { it - nowEpoch }
                val isExpired = remainingMs != null && remainingMs <= 0L

                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Lg))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                        .padding(AuraSpacing.Lg),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        StatusChip(
                            text = if (issued.includeMesh) "${issued.requestedRole} + E2EE Mesh" else issued.requestedRole,
                            fg = c.ok,
                            bg = c.surface2,
                        )
                        if (remainingMs != null) {
                            Text(
                                text = formatPairingCountdown(remainingMs),
                                style = MaterialTheme.typography.labelMedium.copy(fontFamily = mono),
                                color = if (isExpired) c.danger else c.warn,
                            )
                        }
                    }

                    if (issued.uri.isNotBlank()) {
                        QrCodeDisplay(content = issued.uri)
                    }

                    Column(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Text("SETUP CODE", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                        SelectionContainer {
                            Text(
                                text = issued.code,
                                style = MaterialTheme.typography.titleMedium.copy(
                                    fontFamily = mono,
                                    fontWeight = FontWeight.SemiBold,
                                    letterSpacing = 1.sp,
                                ),
                                color = c.ink,
                                textAlign = TextAlign.Center,
                            )
                        }
                    }

                    if (issued.cliCommand.isNotBlank()) {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Md))
                                .background(c.bg)
                                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                                .padding(10.dp),
                            verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text("CLI COMMAND", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                                AuraPillChip(
                                    label = "Copy CLI",
                                    compact = true,
                                    leadingIcon = AuraIcons.Copy,
                                    onClick = { onCopyText(issued.cliCommand) },
                                )
                            }
                            SelectionContainer {
                                Text(
                                    text = issued.cliCommand,
                                    style = MaterialTheme.typography.bodySmall.copy(
                                        fontFamily = mono,
                                        fontSize = 11.5.sp,
                                        lineHeight = 16.sp,
                                    ),
                                    color = c.ink,
                                )
                            }
                        }
                    }

                    if (issued.fingerprint.isNotBlank()) {
                        Text(
                            text = "Station Pin: ${issued.fingerprint}",
                            style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                            color = c.ink3,
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }

                    Text(
                        text = when {
                            issued.includeMesh ->
                                "Approve once with biometrics when the device connects to enroll both node tunnel and E2EE Mesh standby."
                            issued.requestedRole == "companion" ->
                                "Enter the setup code in Aura Web or scan the QR code on another device, then approve once with biometrics."
                            else ->
                                "Approve once with biometrics when the device connects to finish pairing."
                        },
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink2,
                        textAlign = TextAlign.Center,
                    )

                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                    ) {
                        AuraActionButton(
                            label = "Copy Code",
                            variant = AuraButtonVariant.Secondary,
                            fullWidth = true,
                            leadingIcon = AuraIcons.Copy,
                            onClick = { onCopyText(issued.code) },
                            modifier = Modifier.weight(1f),
                        )
                        AuraActionButton(
                            label = if (state.loading) "Issuing…" else "New Code",
                            variant = if (isExpired) AuraButtonVariant.Primary else AuraButtonVariant.Secondary,
                            fullWidth = true,
                            enabled = !state.loading,
                            leadingIcon = AuraIcons.Retry,
                            onClick = onGenerateCode,
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
            }
        }
    }
}
