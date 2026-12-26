package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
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
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.disabled
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.WebQrLoginInspectResponse
import dev.aura.mobile.ui.components.AuraButton
import dev.aura.mobile.ui.components.AuraButtonSize
import dev.aura.mobile.ui.components.AuraButtonStyle
import dev.aura.mobile.ui.components.AuraSkeleton
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.currentEpochMillis
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.LinkWebSessionSheetState
import dev.aura.mobile.ui.state.LinkWebSessionStep
import dev.aura.mobile.ui.state.SignApproveOutcomeTone
import dev.aura.mobile.ui.state.SignApproveTechnicalCopy
import dev.aura.mobile.ui.state.formatWebQrCountdown
import dev.aura.mobile.ui.state.formatWebQrWhenAndWhere
import dev.aura.mobile.ui.state.resolveSignApproveHeaderCopy
import dev.aura.mobile.ui.state.resolveSignApproveOutcomeCopy
import dev.aura.mobile.ui.state.resolveSignApproveStayCopy
import dev.aura.mobile.ui.state.resolveSignApproveTechnicalCopy
import dev.aura.mobile.ui.state.resolveWebQrRemainingSeconds
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTokens
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import kotlinx.coroutines.delay

@Immutable
data class LinkWebSessionCallbacks(
    val qrScannerSlot: @Composable (onScanned: (String) -> Unit, onClose: () -> Unit) -> Unit,
    val onUpdateUriInput: (String) -> Unit,
    val onSubmitQrUri: (String) -> Unit,
    val onSelectChoice: (String) -> Unit,
    val onReject: () -> Unit,
    val onScanAgain: () -> Unit,
    val onShowSignedInDevices: () -> Unit,
    val onDismiss: () -> Unit,
)

@Composable
fun LinkWebSessionSheet(
    state: LinkWebSessionSheetState,
    callbacks: LinkWebSessionCallbacks,
) {
    val c = LocalAuraColors.current
    val header = remember(state.step) { resolveSignApproveHeaderCopy(state.step) }
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .imePadding()
            .navigationBarsPadding(),
    ) {
        LinkWebSessionHeader(
            title = header.title,
            subtitle = header.subtitle,
            onDismiss = callbacks.onDismiss,
        )
        HorizontalDivider(color = c.hairline)
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .weight(1f, fill = false)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp, vertical = 16.dp),
            verticalArrangement = Arrangement.spacedBy(20.dp),
        ) {
            when (state.step) {
                LinkWebSessionStep.SCAN -> LinkWebSessionScanBody(state = state, callbacks = callbacks)
                LinkWebSessionStep.INSPECTING -> LinkWebSessionInspectingBody()
                LinkWebSessionStep.VERIFY -> SignApproveVerifyBody(state = state, callbacks = callbacks)
                LinkWebSessionStep.APPROVED,
                LinkWebSessionStep.REJECTED,
                LinkWebSessionStep.WRONG_CHOICE,
                LinkWebSessionStep.EXPIRED_OR_CANCELLED,
                -> LinkWebSessionOutcomeBody(state = state, callbacks = callbacks)
            }
        }
        if (state.step == LinkWebSessionStep.VERIFY) {
            SignApproveFooter(
                busy = state.busy,
                rejecting = state.busy && state.selectedChoice == null,
                onReject = callbacks.onReject,
            )
        }
    }
}

@Composable
private fun LinkWebSessionHeader(
    title: String,
    subtitle: String?,
    onDismiss: () -> Unit,
) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 16.dp, end = 4.dp, top = 4.dp, bottom = 6.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = title,
                style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
                modifier = Modifier.semantics { heading() },
            )
            if (!subtitle.isNullOrBlank()) {
                Text(
                    text = subtitle,
                    style = MaterialTheme.typography.labelMedium,
                    color = c.ink3,
                )
            }
        }
        IconButton(
            onClick = onDismiss,
            modifier = Modifier.size(AuraTokens.Control.TouchMin),
        ) {
            Icon(
                imageVector = AuraIcons.Close,
                contentDescription = "Close",
                tint = c.ink2,
                modifier = Modifier.size(AuraIconSize.Md),
            )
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
    var showPasteField by remember { mutableStateOf(state.rawUriInput.isNotBlank()) }

    if (!state.error.isNullOrBlank()) {
        LinkWebSessionErrorBanner(
            title = if (state.fingerprintMismatch) "Different Aura" else null,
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
        AuraButton(
            label = "Open camera",
            style = AuraButtonStyle.Solid,
            size = AuraButtonSize.Card,
            fullWidth = true,
            leadingIcon = AuraIcons.QrCode,
            onClick = { showScanner = true },
        )
    }

    if (!showPasteField) {
        AuraButton(
            label = "Paste a link instead",
            style = AuraButtonStyle.Line,
            size = AuraButtonSize.Card,
            fullWidth = true,
            onClick = { showPasteField = true },
        )
    } else {
        Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
            AuraTextField(
                value = state.rawUriInput,
                onValueChange = callbacks.onUpdateUriInput,
                label = "PASTE LINK",
                placeholder = "https://... or aura://web-login?...",
                monospace = true,
                singleLine = false,
                maxLines = 3,
            )
            AuraButton(
                label = "Continue",
                style = AuraButtonStyle.Line,
                size = AuraButtonSize.Card,
                fullWidth = true,
                disabled = state.rawUriInput.isBlank() || state.busy,
                onClick = { callbacks.onSubmitQrUri(state.rawUriInput) },
            )
        }
    }
}

@Composable
private fun LinkWebSessionInspectingBody() {
    AuraSkeleton(
        rows = 3,
        showAvatar = true,
        label = "Checking browser sign-in request",
    )
}

@Composable
private fun SignApproveVerifyBody(
    state: LinkWebSessionSheetState,
    callbacks: LinkWebSessionCallbacks,
) {
    val c = LocalAuraColors.current
    val inspected = state.inspected ?: return
    val baseReceivedAt = remember(state.scannedLoginId, state.inspectedReceivedAtMs) {
        if (state.inspectedReceivedAtMs > 0L) state.inspectedReceivedAtMs else currentEpochMillis()
    }
    var nowEpochMs by remember(state.scannedLoginId) { mutableLongStateOf(currentEpochMillis()) }
    LaunchedEffect(state.scannedLoginId, inspected.expiresInSeconds, inspected.expiresAt) {
        while (true) {
            nowEpochMs = currentEpochMillis()
            val remaining = resolveWebQrRemainingSeconds(inspected, baseReceivedAt, nowEpochMs)
            if (remaining != null && remaining <= 0L) break
            delay(1_000L)
        }
    }
    val remainingSec = resolveWebQrRemainingSeconds(inspected, baseReceivedAt, nowEpochMs)
    val isExpired = remainingSec != null && remainingSec <= 0L
    val whenAndWhere = formatWebQrWhenAndWhere(inspected, baseReceivedAt, nowEpochMs)
    val stayCopy = remember(inspected.stay) { resolveSignApproveStayCopy(inspected.stay) }
    val technical = remember(inspected, state.scannedServerFingerprint) {
        resolveSignApproveTechnicalCopy(inspected, state.scannedServerFingerprint)
    }

    SignApproveBrowserCard(
        browserLabel = inspected.displayBrowserLabel,
        whenAndWhere = whenAndWhere,
        remainingSec = remainingSec,
        isExpired = isExpired,
    )

    if (!state.error.isNullOrBlank()) {
        LinkWebSessionErrorBanner(title = null, message = state.error)
    }

    Column(verticalArrangement = Arrangement.spacedBy(14.dp)) {
        Text(
            text = "Which number does it show?",
            style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.SemiBold),
            color = c.ink,
            modifier = Modifier.semantics { heading() },
        )
        SignApproveChoicesRow(
            choices = inspected.choices,
            selectedChoice = state.selectedChoice,
            busy = state.busy,
            disabled = state.busy || isExpired,
            onSelectChoice = callbacks.onSelectChoice,
        )
        Text(
            text = if (isExpired) {
                "This code has expired. Show a new code on your browser and scan again."
            } else {
                "If you see no number, somebody else is trying."
            },
            style = MaterialTheme.typography.bodyMedium,
            color = if (isExpired) c.warn else c.ink2,
        )
        if (isExpired) {
            AuraButton(
                label = "Scan again",
                style = AuraButtonStyle.Solid,
                size = AuraButtonSize.Card,
                fullWidth = true,
                onClick = callbacks.onScanAgain,
            )
        }
    }

    SignApproveStayRow(
        title = stayCopy.title,
        subtitle = stayCopy.subtitle,
    )

    SignApproveTechnicalDetails(
        loginId = inspected.loginId,
        technical = technical,
    )
}

@Composable
private fun SignApproveBrowserCard(
    browserLabel: String,
    whenAndWhere: String,
    remainingSec: Long?,
    isExpired: Boolean,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape)
            .padding(20.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            Icon(
                imageVector = AuraIcons.Monitor,
                contentDescription = null,
                tint = c.ink2,
                modifier = Modifier.size(24.dp),
            )
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                Text(
                    text = browserLabel,
                    style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink,
                )
                Text(
                    text = "wants to open your Aura",
                    style = MaterialTheme.typography.bodyMedium,
                    color = c.ink2,
                )
            }
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = whenAndWhere,
                style = MaterialTheme.typography.bodyMedium,
                color = c.ink2,
                modifier = Modifier.weight(1f),
            )
            if (remainingSec != null) {
                Text(
                    text = formatWebQrCountdown(remainingSec),
                    style = MaterialTheme.typography.labelMedium.copy(fontFamily = mono),
                    color = if (isExpired) c.danger else c.ink3,
                )
            }
        }
    }
}

@Composable
private fun SignApproveChoicesRow(
    choices: List<String>,
    selectedChoice: String?,
    busy: Boolean,
    disabled: Boolean,
    onSelectChoice: (String) -> Unit,
) {
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        choices.forEach { choice ->
            val isSelected = selectedChoice == choice
            SignApproveChoiceButton(
                number = choice,
                selected = isSelected,
                confirming = isSelected && busy,
                disabled = disabled,
                onClick = { onSelectChoice(choice) },
                modifier = Modifier.weight(1f),
            )
        }
    }
}

@Composable
private fun SignApproveChoiceButton(
    number: String,
    selected: Boolean,
    confirming: Boolean,
    disabled: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    val bg = if (selected) c.primaryBg else Color.Transparent
    val fg = if (selected) c.primaryFg else c.ink
    val borderColor = if (selected) c.primaryBg else c.hairlineStrong
    val alpha = when {
        confirming -> 0.85f
        disabled -> 0.56f
        else -> 1f
    }
    Box(
        modifier = modifier
            .height(72.dp)
            .clip(shape)
            .background(bg)
            .border(1.dp, borderColor, shape)
            .clickable(
                enabled = !disabled,
                role = Role.Button,
                onClick = onClick,
            )
            .semantics(mergeDescendants = true) {
                contentDescription = "Choose number $number"
                if (confirming) {
                    stateDescription = "Confirming"
                }
                if (disabled) {
                    disabled()
                }
            }
            .alpha(alpha),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = number,
            fontSize = 28.sp,
            fontWeight = FontWeight.SemiBold,
            color = fg,
        )
    }
}

@Composable
private fun SignApproveStayRow(
    title: String,
    subtitle: String,
) {
    val c = LocalAuraColors.current
    Column(modifier = Modifier.fillMaxWidth()) {
        HorizontalDivider(color = c.hairline)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 68.dp)
                .padding(horizontal = 4.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            Icon(
                imageVector = AuraIcons.Clock,
                contentDescription = null,
                tint = c.ink2,
                modifier = Modifier.size(20.dp),
            )
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                Text(
                    text = title,
                    style = MaterialTheme.typography.bodyLarge.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink,
                )
                Text(
                    text = subtitle,
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink2,
                )
            }
        }
    }
}

@Composable
private fun SignApproveFooter(
    busy: Boolean,
    rejecting: Boolean,
    onReject: () -> Unit,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(c.bg)
            .padding(horizontal = 16.dp, vertical = 12.dp),
    ) {
        AuraButton(
            label = "It's not me",
            busyLabel = "Blocking…",
            style = AuraButtonStyle.Danger,
            size = AuraButtonSize.Card,
            fullWidth = true,
            busy = rejecting,
            disabled = busy && !rejecting,
            onClick = onReject,
        )
    }
}

@Composable
private fun LinkWebSessionOutcomeBody(
    state: LinkWebSessionSheetState,
    callbacks: LinkWebSessionCallbacks,
) {
    val c = LocalAuraColors.current
    val outcome = remember(state.step, state.inspected, state.error) {
        resolveSignApproveOutcomeCopy(state.step, state.inspected, state.error)
    }
    val shape = RoundedCornerShape(AuraRadius.Lg)
    val bgColor = when (outcome.tone) {
        SignApproveOutcomeTone.NEUTRAL -> c.surface
        SignApproveOutcomeTone.WARN -> c.warnBg
        SignApproveOutcomeTone.DANGER -> c.dangerBg
    }
    val borderColor = when (outcome.tone) {
        SignApproveOutcomeTone.NEUTRAL -> c.hairline
        SignApproveOutcomeTone.WARN -> c.warn.copy(alpha = 0.45f)
        SignApproveOutcomeTone.DANGER -> c.danger.copy(alpha = 0.45f)
    }
    val titleColor = when (outcome.tone) {
        SignApproveOutcomeTone.NEUTRAL -> c.ink
        SignApproveOutcomeTone.WARN -> c.warn
        SignApproveOutcomeTone.DANGER -> c.danger
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(bgColor)
            .border(1.dp, borderColor, shape)
            .semantics { liveRegion = LiveRegionMode.Polite }
            .padding(18.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(
            text = outcome.title,
            style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.SemiBold),
            color = titleColor,
            modifier = Modifier.semantics { heading() },
        )
        Text(
            text = outcome.detail,
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink2,
        )
    }

    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        AuraButton(
            label = outcome.primaryLabel,
            style = AuraButtonStyle.Solid,
            size = AuraButtonSize.Card,
            fullWidth = true,
            onClick = when {
                outcome.showsSignedInDevicesAction -> callbacks.onShowSignedInDevices
                outcome.showsScanAgainAction -> callbacks.onScanAgain
                else -> callbacks.onDismiss
            },
        )
        val secondary = outcome.secondaryLabel
        if (secondary != null) {
            AuraButton(
                label = secondary,
                style = AuraButtonStyle.Line,
                size = AuraButtonSize.Card,
                fullWidth = true,
                onClick = callbacks.onDismiss,
            )
        }
    }
}

@Composable
private fun LinkWebSessionErrorBanner(
    title: String?,
    message: String,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Md)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.dangerBg)
            .border(1.dp, c.danger.copy(alpha = 0.45f), shape)
            .semantics { liveRegion = LiveRegionMode.Assertive }
            .padding(12.dp),
        verticalAlignment = Alignment.Top,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Icon(
            imageVector = AuraIcons.AlertTriangle,
            contentDescription = null,
            tint = c.danger,
            modifier = Modifier.size(AuraIconSize.Sm),
        )
        Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
            if (!title.isNullOrBlank()) {
                Text(
                    text = title,
                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.danger,
                )
            }
            Text(
                text = message,
                style = MaterialTheme.typography.bodySmall,
                color = c.danger,
            )
        }
    }
}

@Composable
private fun SignApproveTechnicalDetails(
    loginId: String,
    technical: SignApproveTechnicalCopy,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var expanded by remember(loginId) { mutableStateOf(false) }

    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        HorizontalDivider(color = c.hairline)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = AuraTokens.Control.TouchMin)
                .clip(RoundedCornerShape(AuraRadius.Sm))
                .clickable(role = Role.Button) { expanded = !expanded }
                .semantics(mergeDescendants = true) {
                    stateDescription = if (expanded) "Expanded" else "Collapsed"
                }
                .padding(horizontal = 4.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = "Technical details",
                style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.Medium),
                color = c.ink2,
            )
            Icon(
                imageVector = if (expanded) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                contentDescription = null,
                tint = c.ink3,
                modifier = Modifier.size(AuraIconSize.Sm),
            )
        }
        if (expanded) {
            val shape = RoundedCornerShape(AuraRadius.Md)
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(shape)
                    .background(c.surface)
                    .border(1.dp, c.hairline, shape)
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                SignApproveTechnicalRow(label = "Network address", value = technical.networkAddress, monospace = true, mono = mono)
                SignApproveTechnicalRow(label = "Network check", value = technical.networkCheck, monospace = false, mono = mono)
                SignApproveTechnicalRow(label = "Request ID", value = technical.requestId, monospace = true, mono = mono)
                SignApproveTechnicalRow(label = "Server identity", value = technical.serverIdentityStatus, monospace = true, mono = mono)
            }
        }
    }
}

@Composable
private fun SignApproveTechnicalRow(
    label: String,
    value: String,
    monospace: Boolean,
    mono: androidx.compose.ui.text.font.FontFamily,
) {
    val c = LocalAuraColors.current
    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Text(
            text = label,
            style = MaterialTheme.typography.labelSmall,
            color = c.ink3,
        )
        Text(
            text = value,
            style = if (monospace) {
                MaterialTheme.typography.bodySmall.copy(fontFamily = mono)
            } else {
                MaterialTheme.typography.bodySmall
            },
            color = c.ink,
        )
    }
}
