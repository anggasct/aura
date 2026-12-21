package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.WebQrLoginInspectResponse
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.IndeterminateProgressBar
import dev.aura.mobile.ui.components.currentEpochMillis
import dev.aura.mobile.ui.components.rememberReducedMotionEnabled
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.LinkWebSessionSheetState
import dev.aura.mobile.ui.state.LinkWebSessionStep
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTouchTarget
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import kotlinx.coroutines.delay

@Immutable
data class LinkWebSessionCallbacks(
    val qrScannerSlot: @Composable (onScanned: (String) -> Unit, onClose: () -> Unit) -> Unit,
    val onUpdateUriInput: (String) -> Unit,
    val onSubmitQrUri: (String) -> Unit,
    val onUpdateCode: (String) -> Unit,
    val onApprove: () -> Unit,
    val onReject: () -> Unit,
    val onScanAgain: () -> Unit,
    val onDismiss: () -> Unit,
)

@Composable
fun LinkWebSessionSheet(
    state: LinkWebSessionSheetState,
    callbacks: LinkWebSessionCallbacks,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .imePadding()
            .navigationBarsPadding(),
    ) {
        LinkWebSessionHeader(onDismiss = callbacks.onDismiss)
        HorizontalDivider(color = c.hairline)
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .weight(1f, fill = false)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 20.dp, vertical = 16.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            when (state.step) {
                LinkWebSessionStep.SCAN -> LinkWebSessionScanBody(state = state, callbacks = callbacks)
                LinkWebSessionStep.INSPECTING -> LinkWebSessionInspectingBody()
                LinkWebSessionStep.VERIFY -> LinkWebSessionVerifyBody(state = state, callbacks = callbacks)
                LinkWebSessionStep.APPROVED -> LinkWebSessionOutcomeBody(
                    title = "Web browser signed in",
                    detail = "${state.inspected?.displayBrowserLabel ?: "Your browser"} is now connected to Aura.",
                    isWarning = false,
                    onScanAgain = null,
                    onDone = callbacks.onDismiss,
                )
                LinkWebSessionStep.REJECTED -> LinkWebSessionOutcomeBody(
                    title = "Sign-in request rejected",
                    detail = "The browser was blocked from signing in and no session was created.",
                    isWarning = false,
                    onScanAgain = callbacks.onScanAgain,
                    onDone = callbacks.onDismiss,
                )
                LinkWebSessionStep.EXPIRED_OR_CANCELLED -> LinkWebSessionOutcomeBody(
                    title = "QR code expired or cancelled",
                    detail = state.error ?: "Refresh the QR code on Aura Web /login and scan again.",
                    isWarning = true,
                    onScanAgain = callbacks.onScanAgain,
                    onDone = callbacks.onDismiss,
                )
            }
        }
    }
}

@Composable
private fun LinkWebSessionHeader(onDismiss: () -> Unit) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 20.dp, end = 8.dp, top = 4.dp, bottom = 6.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(modifier = Modifier.weight(1f)) {
            Text("Link Web Session", style = MaterialTheme.typography.titleMedium, color = c.ink)
            Text(
                text = "Scan the QR code shown on Aura Web /login",
                style = MaterialTheme.typography.labelMedium,
                color = c.ink3,
            )
        }
        IconButton(onClick = onDismiss, modifier = Modifier.size(AuraTouchTarget)) {
            Icon(AuraIcons.Close, contentDescription = "Close", tint = c.ink2, modifier = Modifier.size(19.dp))
        }
    }
}

@Composable
private fun LinkWebSessionScanBody(
    state: LinkWebSessionSheetState,
    callbacks: LinkWebSessionCallbacks,
) {
    val c = LocalAuraColors.current
    var showScanner by remember { mutableStateOf(true) }

    if (!state.error.isNullOrBlank()) {
        LinkWebSessionErrorBanner(
            title = if (state.fingerprintMismatch) "Station Fingerprint Mismatch" else null,
            message = state.error,
        )
    }

    if (showScanner) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(260.dp)
                .clip(RoundedCornerShape(AuraRadius.Lg))
                .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Lg)),
        ) {
            callbacks.qrScannerSlot(
                { scanned ->
                    showScanner = false
                    callbacks.onSubmitQrUri(scanned)
                },
                { showScanner = false },
            )
        }
    } else {
        AuraActionButton(
            label = "Open Camera QR Scanner",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            leadingIcon = AuraIcons.QrCode,
            onClick = { showScanner = true },
        )
    }

    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        AuraTextField(
            value = state.rawUriInput,
            onValueChange = callbacks.onUpdateUriInput,
            label = "OR PASTE WEB LOGIN QR URI",
            placeholder = "aura://web-login?fp=sha256:...&id=...",
            monospace = true,
            singleLine = false,
            maxLines = 3,
        )
        AuraActionButton(
            label = "Verify QR Link",
            variant = AuraButtonVariant.Secondary,
            fullWidth = true,
            enabled = state.rawUriInput.isNotBlank() && !state.busy,
            onClick = { callbacks.onSubmitQrUri(state.rawUriInput) },
        )
    }
}

@Composable
private fun LinkWebSessionInspectingBody() {
    val c = LocalAuraColors.current
    val reducedMotion = rememberReducedMotionEnabled()
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 20.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text(
            text = "Station fingerprint verified",
            style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
            color = c.ok,
        )
        Text(
            text = "Fetching browser session details…",
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink2,
        )
        if (!reducedMotion) {
            IndeterminateProgressBar(
                trackColor = c.surface2,
                fillColor = c.primaryBg,
                modifier = Modifier.fillMaxWidth().height(3.dp),
            )
        }
    }
}

@Composable
private fun LinkWebSessionVerifyBody(
    state: LinkWebSessionSheetState,
    callbacks: LinkWebSessionCallbacks,
) {
    val c = LocalAuraColors.current
    val inspected = state.inspected
    val expiresAtMs = remember(inspected?.expiresAt) {
        inspected?.expiresAt?.takeIf { it.isNotBlank() }?.let(::parseIsoTimestampMillis)
    }
    var nowEpoch by remember(state.scannedLoginId) { mutableLongStateOf(currentEpochMillis()) }
    LaunchedEffect(state.scannedLoginId, expiresAtMs) {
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

    if (inspected != null) {
        LinkWebSessionPreviewCard(
            inspected = inspected,
            remainingMs = remainingMs,
            isExpired = isExpired,
        )
    }

    Text(
        text = "Confirm this browser is yours, then enter the 4-digit verification code displayed on its screen.",
        style = MaterialTheme.typography.bodySmall,
        color = c.ink2,
    )

    if (!state.error.isNullOrBlank()) {
        LinkWebSessionErrorBanner(title = null, message = state.error)
    }

    AuraTextField(
        value = state.verificationCode,
        onValueChange = callbacks.onUpdateCode,
        label = "4-DIGIT VERIFICATION CODE",
        placeholder = "1234",
        monospace = true,
        singleLine = true,
    )

    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        AuraActionButton(
            label = "Reject",
            variant = AuraButtonVariant.Destructive,
            fullWidth = true,
            enabled = !state.busy,
            onClick = callbacks.onReject,
            modifier = Modifier.weight(1f),
        )
        AuraActionButton(
            label = if (state.busy) "Approving…" else "Approve Sign-In",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            leadingIcon = AuraIcons.Lock,
            enabled = !state.busy && !isExpired && state.verificationCode.length == 4,
            onClick = callbacks.onApprove,
            modifier = Modifier.weight(1.4f),
        )
    }
}

@Composable
private fun LinkWebSessionPreviewCard(
    inspected: WebQrLoginInspectResponse,
    remainingMs: Long?,
    isExpired: Boolean,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                modifier = Modifier.weight(1f),
            ) {
                Icon(AuraIcons.Globe, contentDescription = null, tint = c.ink2, modifier = Modifier.size(18.dp))
                Text(
                    text = inspected.displayBrowserLabel,
                    style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink,
                )
            }
            if (remainingMs != null) {
                Text(
                    text = formatPairingCountdown(remainingMs),
                    style = MaterialTheme.typography.labelMedium.copy(fontFamily = mono),
                    color = if (isExpired) c.danger else c.warn,
                )
            }
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("Network", style = MaterialTheme.typography.labelMedium, color = c.ink3)
            Text(
                text = inspected.displayIpPrefix,
                fontFamily = mono,
                fontSize = 12.sp,
                color = c.ink,
            )
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("Station Pin", style = MaterialTheme.typography.labelMedium, color = c.ink3)
            StatusChip(text = "Verified", fg = c.ok, bg = c.surface2)
        }
    }
}

@Composable
private fun LinkWebSessionOutcomeBody(
    title: String,
    detail: String,
    isWarning: Boolean,
    onScanAgain: (() -> Unit)?,
    onDone: () -> Unit,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(if (isWarning) c.warnBg else c.surface)
            .border(
                1.dp,
                if (isWarning) c.warn.copy(alpha = 0.45f) else c.hairline,
                RoundedCornerShape(AuraRadius.Lg),
            )
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Text(
            text = title,
            style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
            color = if (isWarning) c.warn else c.ink,
        )
        Text(
            text = detail,
            style = MaterialTheme.typography.bodySmall,
            color = c.ink2,
        )
    }
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        if (onScanAgain != null) {
            AuraActionButton(
                label = "Scan New QR",
                variant = AuraButtonVariant.Secondary,
                fullWidth = true,
                leadingIcon = AuraIcons.QrCode,
                onClick = onScanAgain,
                modifier = Modifier.weight(1f),
            )
        }
        AuraActionButton(
            label = "Done",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            onClick = onDone,
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
private fun LinkWebSessionErrorBanner(
    title: String?,
    message: String,
) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.dangerBg)
            .border(1.dp, c.danger.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
            .padding(12.dp),
        verticalAlignment = Alignment.Top,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(16.dp))
        Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
            if (!title.isNullOrBlank()) {
                Text(
                    text = title,
                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.danger,
                )
            }
            Text(text = message, style = MaterialTheme.typography.bodySmall, color = c.danger)
        }
    }
}
