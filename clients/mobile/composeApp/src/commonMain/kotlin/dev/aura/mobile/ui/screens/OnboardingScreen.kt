package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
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
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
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
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Composable
fun OnboardingScreen(
    state: AuraUiState,
    qrScannerSlot: @Composable (onScanned: (String) -> Unit, onClose: () -> Unit) -> Unit,
    onSubmitUri: (String) -> Unit,
    onCancelPairing: () -> Unit = {},
    onRequestNotificationsAndFinish: () -> Unit,
    onSkipNotificationsAndFinish: () -> Unit,
) {
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    var manualUri by remember { mutableStateOf("") }
    var showScanner by remember { mutableStateOf(false) }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars))
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 20.dp, vertical = 18.dp),
        verticalArrangement = Arrangement.spacedBy(20.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("Pair Device", style = MaterialTheme.typography.titleMedium, color = c.ink)
            Text("${state.onboardingStep} / 3", style = MaterialTheme.typography.labelMedium, color = c.ink3)
        }
        HorizontalDivider(color = c.hairline)

        when (state.onboardingStep) {
            1 -> {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text("Scan setup QR code", style = MaterialTheme.typography.headlineSmall, color = c.ink)
                    Text(
                        text = "Run aura devices pair or /devices pair on Discord or Telegram, then scan the QR code or paste the aura://pair URI.",
                        style = MaterialTheme.typography.bodyMedium,
                        color = c.ink2,
                    )
                }

                if (showScanner) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(280.dp)
                            .clip(RoundedCornerShape(AuraRadius.Lg))
                            .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Lg)),
                    ) {
                        qrScannerSlot(
                            { scanned ->
                                showScanner = false
                                manualUri = scanned
                                onSubmitUri(scanned)
                            },
                            { showScanner = false },
                        )
                    }
                } else {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.primaryBg)
                            .clickable(role = Role.Button) { showScanner = true },
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            text = "Open Camera QR Scanner",
                            style = MaterialTheme.typography.bodyLarge.copy(fontWeight = FontWeight.SemiBold),
                            color = c.primaryFg,
                        )
                    }
                }

                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text("OR PASTE PAIRING URI", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.surface)
                            .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                            .padding(12.dp),
                    ) {
                        if (manualUri.isEmpty()) {
                            Text(
                                text = "aura://pair?code=...&fp=sha256:...&url=https://...&v=1",
                                fontFamily = monoFont,
                                fontSize = 12.sp,
                                color = c.ink3,
                            )
                        }
                        BasicTextField(
                            value = manualUri,
                            onValueChange = { manualUri = it },
                            textStyle = MaterialTheme.typography.bodyMedium.copy(
                                fontFamily = monoFont,
                                color = c.ink,
                            ),
                            cursorBrush = SolidColor(c.ink),
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }

                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                            .clickable(enabled = manualUri.isNotBlank() && !state.onboardingBusy, role = Role.Button) {
                                onSubmitUri(manualUri)
                            },
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            text = if (state.onboardingBusy) "Verifying server identity…" else "Verify & Pair",
                            style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                            color = c.ink,
                        )
                    }
                }

                if (!state.onboardingError.isNullOrBlank()) {
                    Text(text = state.onboardingError, style = MaterialTheme.typography.bodyMedium, color = c.danger)
                }
            }

            2 -> {
                Text("Approve on existing surface", style = MaterialTheme.typography.headlineSmall, color = c.ink)
                Text(
                    text = "Hardware unlock key registered. Confirm this pairing request on your CLI, Discord DM, or Telegram private chat.",
                    style = MaterialTheme.typography.bodyMedium,
                    color = c.ink2,
                )
                Column {
                    HorizontalDivider(color = c.hairline)
                    PairingInfoRow("Request", state.pendingPairing?.requestId ?: "—")
                    PairingInfoRow("Server Pin", state.verifiedServer?.serverFingerprint?.take(22)?.plus("…") ?: "—")
                    PairingInfoRow("Unlock Key", state.pendingPairing?.publicKeyAlg ?: "ecdsa_p256")
                }
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    CircularProgressIndicator(
                        modifier = Modifier.size(18.dp),
                        strokeWidth = 2.dp,
                        color = c.ink2,
                    )
                    Text("Waiting for owner confirmation…", style = MaterialTheme.typography.bodyMedium, color = c.ink3)
                }
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.surface)
                        .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                        .clickable(role = Role.Button, onClick = onCancelPairing),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = "Cancel",
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                        color = c.ink2,
                    )
                }
            }

            3 -> {
                Text("Content-free notifications", style = MaterialTheme.typography.headlineSmall, color = c.ink)
                Text(
                    text = "Allow notifications so Aura can alert you for approvals and completed tasks. Push payloads contain zero message text or tool arguments.",
                    style = MaterialTheme.typography.bodyMedium,
                    color = c.ink2,
                )
                Spacer(modifier = Modifier.height(6.dp))
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.primaryBg)
                        .clickable(role = Role.Button, onClick = onRequestNotificationsAndFinish),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = "Allow Notifications",
                        style = MaterialTheme.typography.bodyLarge.copy(fontWeight = FontWeight.SemiBold),
                        color = c.primaryFg,
                    )
                }
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                        .clickable(role = Role.Button, onClick = onSkipNotificationsAndFinish),
                    contentAlignment = Alignment.Center,
                ) {
                    Text("Not Now", style = MaterialTheme.typography.bodyMedium, color = c.ink2)
                }
            }
        }
    }
}

@Composable
private fun PairingInfoRow(label: String, value: String) {
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    Row(
        modifier = Modifier.fillMaxWidth().padding(vertical = 10.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Text(label, style = MaterialTheme.typography.bodyMedium, color = c.ink3)
        Text(value, fontFamily = monoFont, fontSize = 12.sp, color = c.ink)
    }
    HorizontalDivider(color = c.hairline)
}
