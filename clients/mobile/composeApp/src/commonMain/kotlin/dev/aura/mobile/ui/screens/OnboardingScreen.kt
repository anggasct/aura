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
import androidx.compose.foundation.verticalScroll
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
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraBrandMark
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.IndeterminateProgressBar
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
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                AuraBrandMark(size = 26.dp)
                Text("Pair Device", style = MaterialTheme.typography.titleMedium, color = c.ink)
            }
            Text("${state.onboardingStep} / 3", style = MaterialTheme.typography.labelMedium, color = c.ink3)
        }
        HorizontalDivider(color = c.hairline)

        when (state.onboardingStep) {
            1 -> {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text("Scan setup QR code", style = MaterialTheme.typography.headlineSmall, color = c.ink)
                    Text(
                        text = "Open Settings → This Device → Remote Access on Aura Desktop, or run aura devices pair, then scan the QR code or paste the pairing link.",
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
                    AuraActionButton(
                        label = "Open Camera QR Scanner",
                        onClick = { showScanner = true },
                        variant = AuraButtonVariant.Primary,
                        fullWidth = true,
                    )
                }

                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    AuraTextField(
                        value = manualUri,
                        onValueChange = { manualUri = it },
                        label = "OR PASTE PAIRING URI",
                        placeholder = "aura://pair?code=...&fp=sha256:...&url=https://...&v=1",
                        monospace = true,
                        singleLine = false,
                        maxLines = 4,
                    )

                    AuraActionButton(
                        label = when {
                            state.onboardingBusy && state.onboardingViaRelay -> "Connecting via Encrypted Relay (E2EE)…"
                            state.onboardingBusy -> "Verifying server identity…"
                            else -> "Verify & Pair"
                        },
                        onClick = { onSubmitUri(manualUri) },
                        variant = AuraButtonVariant.Secondary,
                        fullWidth = true,
                        enabled = manualUri.isNotBlank() && !state.onboardingBusy,
                    )
                }

                if (!state.onboardingError.isNullOrBlank()) {
                    Text(text = state.onboardingError, style = MaterialTheme.typography.bodyMedium, color = c.danger)
                }
            }

            2 -> {
                Text("Approve on existing surface", style = MaterialTheme.typography.headlineSmall, color = c.ink)
                Text(
                    text = "Hardware unlock key registered. Confirm this pairing request on Aura Desktop or Web (or via CLI, Discord DM, or Telegram private chat).",
                    style = MaterialTheme.typography.bodyMedium,
                    color = c.ink2,
                )
                val matchNum = state.pendingPairing?.matchNumber.orEmpty()
                if (matchNum.isNotEmpty()) {
                    PairingMatchNumberCard(matchNum)
                }
                Column {
                    HorizontalDivider(color = c.hairline)
                    PairingInfoRow("Request", state.pendingPairing?.requestId ?: "—")
                    PairingInfoRow("Server Pin", state.verifiedServer?.serverFingerprint?.take(22)?.plus("…") ?: "—")
                    if (state.verifiedServer?.uri?.hasRelay == true) {
                        PairingInfoRow("Transport", "Encrypted Relay · E2EE")
                    }
                    PairingInfoRow("Unlock Key", state.pendingPairing?.publicKeyAlg ?: "ecdsa_p256")
                }
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    IndeterminateProgressBar(
                        trackColor = c.surface2,
                        fillColor = c.primaryBg,
                        modifier = Modifier.fillMaxWidth().height(3.dp),
                    )
                    Text("Waiting for owner confirmation…", style = MaterialTheme.typography.bodyMedium, color = c.ink3)
                }
                AuraActionButton(
                    label = "Cancel",
                    onClick = onCancelPairing,
                    variant = AuraButtonVariant.Secondary,
                    fullWidth = true,
                )
            }

            3 -> {
                Text("Content-free notifications", style = MaterialTheme.typography.headlineSmall, color = c.ink)
                Text(
                    text = "Allow notifications so Aura can alert you for approvals and completed tasks. Push payloads contain zero message text or tool arguments.",
                    style = MaterialTheme.typography.bodyMedium,
                    color = c.ink2,
                )
                Spacer(modifier = Modifier.height(6.dp))
                AuraActionButton(
                    label = "Allow Notifications",
                    onClick = onRequestNotificationsAndFinish,
                    variant = AuraButtonVariant.Primary,
                    fullWidth = true,
                )
                AuraActionButton(
                    label = "Not Now",
                    onClick = onSkipNotificationsAndFinish,
                    variant = AuraButtonVariant.Secondary,
                    fullWidth = true,
                )
            }
        }
    }
}

@Composable
private fun PairingMatchNumberCard(matchNumber: String) {
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface2)
            .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Lg))
            .padding(horizontal = 20.dp, vertical = 16.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Text("Compare this number on your computer", style = MaterialTheme.typography.labelMedium, color = c.ink2)
        Text(
            text = matchNumber,
            fontFamily = monoFont,
            fontSize = 40.sp,
            color = c.ink,
        )
        Text("Both screens must show the same number.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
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
