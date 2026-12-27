package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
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
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.ui.components.AuraBrandMark
import dev.aura.mobile.ui.components.AuraButton
import dev.aura.mobile.ui.components.AuraButtonSize
import dev.aura.mobile.ui.components.AuraButtonStyle
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.IndeterminateProgressBar
import dev.aura.mobile.ui.components.rememberReducedMotionEnabled
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.domain.PushCopy
import dev.aura.mobile.domain.PushUiStatus
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.PairingProblem
import dev.aura.mobile.ui.state.PairingProblemAction
import dev.aura.mobile.ui.state.PairingProblemTone
import dev.aura.mobile.ui.state.resolvePairingProblemCopy
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors

@Immutable
data class OnboardingCallbacks(
    val onSubmitUri: (String) -> Unit,
    val onCancelPairing: () -> Unit,
    val onTogglePasteLink: (Boolean) -> Unit,
    val onNoAuraYet: () -> Unit,
    val onScanAgain: () -> Unit,
    val onRetryPairing: () -> Unit,
    val onOpenAppSettings: () -> Unit,
    val onSendInstallLink: () -> Unit,
    val onOpenUpdateUrl: (String) -> Unit,
    val onRequestNotificationsAndFinish: () -> Unit,
    val onSkipNotificationsAndFinish: () -> Unit,
    val onTogglePairQuietHours: (Boolean) -> Unit = {},
    val onTogglePushLearnMore: () -> Unit = {},
)

@Composable
fun OnboardingScreen(
    state: AuraUiState,
    qrScannerSlot: @Composable (onScanned: (String) -> Unit, onClose: () -> Unit) -> Unit,
    callbacks: OnboardingCallbacks,
) {
    val c = LocalAuraColors.current

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars))
            .verticalScroll(rememberScrollState())
            .padding(horizontal = AuraSpacing.Xl, vertical = AuraSpacing.Xl),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xl),
    ) {
        PairingBrandHeader()

        when (state.onboardingStep) {
            1 -> PairingScanStep(
                state = state,
                qrScannerSlot = qrScannerSlot,
                callbacks = callbacks,
            )
            2 -> PairingWaitStep(
                state = state,
                callbacks = callbacks,
            )
            else -> PairingDoneNotificationsStep(
                state = state,
                callbacks = callbacks,
            )
        }
    }
}

@Composable
private fun PairingBrandHeader() {
    val c = LocalAuraColors.current
    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        AuraBrandMark(size = 32.dp)
        Text(
            text = "Aura",
            style = MaterialTheme.typography.titleLarge,
            color = c.ink,
        )
    }
}

@Composable
private fun PairingScanStep(
    state: AuraUiState,
    qrScannerSlot: @Composable (onScanned: (String) -> Unit, onClose: () -> Unit) -> Unit,
    callbacks: OnboardingCallbacks,
) {
    val c = LocalAuraColors.current
    val reducedMotion = rememberReducedMotionEnabled()
    var pastedLink by remember { mutableStateOf("") }
    val problem = state.pairingProblem

    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        Text(
            text = "Connect to your Aura",
            style = MaterialTheme.typography.headlineSmall,
            color = c.ink,
            modifier = Modifier.semantics { heading() },
        )
        Text(
            text = "On your computer, open Aura, then Settings, Phones and computers.",
            style = MaterialTheme.typography.bodyLarge,
            color = c.ink2,
        )
    }

    if (problem != null) {
        PairingProblemCard(
            problem = problem,
            busy = state.onboardingBusy,
            callbacks = callbacks,
        )
    } else if (state.onboardingBusy) {
        PairingConnectingCard(
            viaRelay = state.onboardingViaRelay,
            reducedMotion = reducedMotion,
        )
    } else if (state.pairingShowPasteLink) {
        PairingPasteLinkSection(
            value = pastedLink,
            onValueChange = { pastedLink = it },
            onConnect = { callbacks.onSubmitUri(pastedLink) },
            onBackToCamera = { callbacks.onTogglePasteLink(false) },
        )
    } else {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(300.dp)
                .clip(RoundedCornerShape(AuraRadius.Lg))
                .background(c.surface2)
                .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Lg)),
        ) {
            qrScannerSlot(
                { scanned -> callbacks.onSubmitUri(scanned) },
                { callbacks.onTogglePasteLink(true) },
            )
        }
    }

    if (!state.onboardingError.isNullOrBlank() && problem == null) {
        Text(
            text = state.onboardingError,
            style = MaterialTheme.typography.bodyMedium,
            color = c.danger,
        )
    }

    if (problem == null && !state.pairingShowPasteLink && !state.onboardingBusy) {
        Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
            AuraButton(
                label = "Paste a link instead",
                style = AuraButtonStyle.Ghost,
                size = AuraButtonSize.Card,
                fullWidth = true,
                onClick = { callbacks.onTogglePasteLink(true) },
            )
            AuraButton(
                label = "I don\u2019t have Aura on a computer yet",
                style = AuraButtonStyle.Ghost,
                size = AuraButtonSize.Card,
                fullWidth = true,
                onClick = callbacks.onNoAuraYet,
            )
        }
    }
}

@Composable
private fun PairingConnectingCard(
    viaRelay: Boolean,
    reducedMotion: Boolean,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(AuraSpacing.Xl),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Text(
            text = if (viaRelay) "Connecting via encrypted relay…" else "Connecting to your Aura…",
            style = MaterialTheme.typography.titleMedium,
            color = c.ink,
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
private fun PairingPasteLinkSection(
    value: String,
    onValueChange: (String) -> Unit,
    onConnect: () -> Unit,
    onBackToCamera: () -> Unit,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(AuraSpacing.Xl),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        AuraTextField(
            value = value,
            onValueChange = onValueChange,
            label = "Link from your computer",
            placeholder = "Paste the link here",
            monospace = false,
            singleLine = false,
            maxLines = 4,
            containerColor = c.bg,
        )
        AuraButton(
            label = "Connect",
            style = AuraButtonStyle.Solid,
            size = AuraButtonSize.Card,
            fullWidth = true,
            disabled = value.isBlank(),
            disabledReason = if (value.isBlank()) "Paste the link from your computer" else null,
            onClick = onConnect,
        )
        AuraButton(
            label = "Scan with camera",
            style = AuraButtonStyle.Line,
            size = AuraButtonSize.Card,
            fullWidth = true,
            onClick = onBackToCamera,
        )
    }
}

@Composable
private fun PairingWaitStep(
    state: AuraUiState,
    callbacks: OnboardingCallbacks,
) {
    val c = LocalAuraColors.current
    val computerName = state.verifiedServer?.uri?.computerName?.takeIf { it.isNotBlank() } ?: "your computer"
    val matchNum = state.pendingPairing?.matchNumber.orEmpty()
    val transientProblem = state.pairingProblem

    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        Text(
            text = "Now say yes on your computer",
            style = MaterialTheme.typography.headlineSmall,
            color = c.ink,
            modifier = Modifier.semantics { heading() },
        )
        Text(
            text = "Your computer is asking whether this phone is yours.",
            style = MaterialTheme.typography.bodyLarge,
            color = c.ink2,
        )
    }

    if (transientProblem != null) {
        PairingProblemCard(
            problem = transientProblem,
            busy = false,
            callbacks = callbacks,
        )
    } else {
        PairingFoundServerRow(computerName = computerName)
    }

    if (matchNum.isNotEmpty()) {
        PairingMatchNumberRow(matchNumber = matchNum)
    }

    Spacer(modifier = Modifier.height(AuraSpacing.Sm))

    AuraButton(
        label = "Cancel",
        style = AuraButtonStyle.Line,
        size = AuraButtonSize.Card,
        fullWidth = true,
        onClick = callbacks.onCancelPairing,
    )
}

@Composable
private fun PairingFoundServerRow(computerName: String) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .padding(AuraSpacing.Lg),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Box(
            modifier = Modifier
                .size(9.dp)
                .clip(CircleShape)
                .background(c.ok),
        )
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = "Found Aura on $computerName",
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
            )
            Text(
                text = "Encrypted connection ready",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
            )
        }
    }
}

@Composable
private fun PairingMatchNumberRow(matchNumber: String) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .padding(horizontal = AuraSpacing.Xl, vertical = 18.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Xl),
    ) {
        Text(
            text = matchNumber,
            fontSize = 36.sp,
            lineHeight = 44.sp,
            fontWeight = FontWeight.SemiBold,
            letterSpacing = 2.sp,
            color = c.ink,
        )
        Text(
            text = "Your computer must show the same number.",
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink2,
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
private fun PairingDoneNotificationsStep(
    state: AuraUiState,
    callbacks: OnboardingCallbacks,
) {
    val c = LocalAuraColors.current
    val pn = state.pushNotifications

    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        Text(
            text = "Can Aura notify you?",
            style = MaterialTheme.typography.headlineSmall,
            color = c.ink,
            modifier = Modifier.semantics { heading() },
        )
        Text(
            text = "When it needs you, when a long job is done, or when something you asked it to watch happens.",
            style = MaterialTheme.typography.bodyLarge,
            color = c.ink2,
        )
    }

    PairNotifyPreviewCard()

    PairNotifyQuietHoursRow(
        state = pn,
        onToggle = callbacks.onTogglePairQuietHours,
    )

    when (pn.status) {
        PushUiStatus.PERMISSION_DENIED -> {
            PairNotifyProblemBlock(
                title = PushCopy.PERMISSION_DENIED_TITLE,
                body = PushCopy.PERMISSION_DENIED_BODY,
                primaryLabel = "Open settings",
                onPrimary = callbacks.onOpenAppSettings,
                secondaryLabel = "Not now",
                onSecondary = callbacks.onSkipNotificationsAndFinish,
            )
        }
        PushUiStatus.UNAVAILABLE -> {
            PairNotifyProblemBlock(
                title = null,
                body = PushCopy.UNAVAILABLE_BODY,
                primaryLabel = "Continue",
                onPrimary = callbacks.onSkipNotificationsAndFinish,
            )
        }
        PushUiStatus.SERVICE_UNREACHABLE -> {
            PairNotifyProblemBlock(
                title = null,
                body = PushCopy.SERVICE_UNREACHABLE_BODY,
                primaryLabel = "Continue",
                onPrimary = callbacks.onSkipNotificationsAndFinish,
            )
        }
        PushUiStatus.GATEWAY_FORBIDDEN -> {
            PairNotifyProblemBlock(
                title = null,
                body = PushCopy.GATEWAY_FORBIDDEN_BODY,
                primaryLabel = "Continue",
                onPrimary = callbacks.onSkipNotificationsAndFinish,
            )
        }
        PushUiStatus.READY_TO_ASK,
        PushUiStatus.ACTIVE,
        PushUiStatus.OFF_BY_OWNER,
        PushUiStatus.REGISTRATION_LOST,
        -> {
            NotificationsDisclosureBlock(
                summary = pn.disclosure.summary,
                learnMore = pn.disclosure.learnMore,
                expanded = pn.showLearnMore,
                onToggle = callbacks.onTogglePushLearnMore,
            )
            Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
                AuraButton(
                    label = "Allow notifications",
                    style = AuraButtonStyle.Solid,
                    size = AuraButtonSize.Card,
                    busy = pn.busy,
                    fullWidth = true,
                    onClick = callbacks.onRequestNotificationsAndFinish,
                )
                AuraButton(
                    label = "Not now",
                    style = AuraButtonStyle.Ghost,
                    size = AuraButtonSize.Card,
                    disabled = pn.busy,
                    fullWidth = true,
                    onClick = callbacks.onSkipNotificationsAndFinish,
                )
            }
        }
    }
}

@Composable
private fun PairNotifyPreviewCard() {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(20.dp))
            .background(c.surface2)
            .padding(AuraSpacing.Lg),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        AuraBrandMark(size = 36.dp)
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = "Aura needs your OK",
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
            )
            Text(
                text = "Run a command, in Move nightly backups",
                style = MaterialTheme.typography.bodyMedium,
                color = c.ink2,
            )
        }
    }
}

@Composable
private fun PairNotifyQuietHoursRow(
    state: dev.aura.mobile.ui.state.PushNotificationsUiState,
    onToggle: (Boolean) -> Unit,
) {
    val qh = state.quietHours
    if (!qh.loaded) return
    val c = LocalAuraColors.current
    val showSwitch = qh.canEdit && qh.isFromDefault
    val title = when {
        showSwitch -> "Quiet from 22:00 to 07:00"
        qh.enabled -> "Quiet from ${qh.start} to ${qh.end}"
        else -> "Quiet hours are off"
    }
    Column(modifier = Modifier.fillMaxWidth()) {
        HorizontalDivider(color = c.hairline)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(vertical = AuraSpacing.Md),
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
                    color = c.ink2,
                )
            }
            if (showSwitch) {
                Switch(
                    checked = state.pairQuietHoursChecked,
                    onCheckedChange = onToggle,
                )
            }
        }
        HorizontalDivider(color = c.hairline)
    }
}

@Composable
private fun PairNotifyProblemBlock(
    title: String?,
    body: String,
    primaryLabel: String,
    onPrimary: () -> Unit,
    secondaryLabel: String? = null,
    onSecondary: (() -> Unit)? = null,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape)
            .padding(AuraSpacing.Xl),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        if (!title.isNullOrBlank()) {
            Text(
                text = title,
                style = MaterialTheme.typography.titleMedium,
                color = c.ink,
                modifier = Modifier.semantics { heading() },
            )
        }
        Text(
            text = body,
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink2,
        )
        Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
            AuraButton(
                label = primaryLabel,
                style = AuraButtonStyle.Solid,
                size = AuraButtonSize.Card,
                fullWidth = true,
                onClick = onPrimary,
            )
            if (secondaryLabel != null && onSecondary != null) {
                AuraButton(
                    label = secondaryLabel,
                    style = AuraButtonStyle.Line,
                    size = AuraButtonSize.Card,
                    fullWidth = true,
                    onClick = onSecondary,
                )
            }
        }
    }
}

@Composable
fun PairingProblemCard(
    problem: PairingProblem,
    busy: Boolean,
    callbacks: OnboardingCallbacks,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val presentation = remember(problem) { resolvePairingProblemCopy(problem) }
    val accent = when (presentation.tone) {
        PairingProblemTone.WARN -> c.warn
        PairingProblemTone.DANGER -> c.danger
        PairingProblemTone.NEUTRAL -> c.ink2
    }
    val icon = pairingProblemIcon(problem)
    val shape = RoundedCornerShape(AuraRadius.Lg)

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape)
            .padding(AuraSpacing.Xl),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Icon(
                imageVector = icon,
                contentDescription = null,
                tint = accent,
                modifier = Modifier.size(AuraIconSize.Lg),
            )
            Text(
                text = presentation.title,
                style = MaterialTheme.typography.titleMedium,
                color = c.ink,
                modifier = Modifier.semantics { heading() },
            )
        }
        Text(
            text = presentation.body,
            style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.Normal),
            color = c.ink2,
        )
        Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
            AuraButton(
                label = presentation.primaryLabel,
                style = AuraButtonStyle.Solid,
                size = AuraButtonSize.Card,
                busy = busy,
                fullWidth = true,
                onClick = { dispatchPairingProblemAction(presentation.primaryAction, problem, callbacks) },
            )
            val secondaryLabel = presentation.secondaryLabel
            val secondaryAction = presentation.secondaryAction
            if (secondaryLabel != null && secondaryAction != null) {
                AuraButton(
                    label = secondaryLabel,
                    style = AuraButtonStyle.Line,
                    size = AuraButtonSize.Card,
                    fullWidth = true,
                    onClick = { dispatchPairingProblemAction(secondaryAction, problem, callbacks) },
                )
            }
        }
    }
}

private fun pairingProblemIcon(problem: PairingProblem): ImageVector = when (problem) {
    PairingProblem.CodeExpired,
    PairingProblem.NobodyAnswered,
    -> AuraIcons.Clock
    PairingProblem.CodeAlreadyUsed,
    PairingProblem.NotAuraCode,
    PairingProblem.IdentityMismatch,
    -> AuraIcons.AlertTriangle
    PairingProblem.CameraNotAllowed -> AuraIcons.Camera
    is PairingProblem.ComputerOffline,
    PairingProblem.RelayNotReachable,
    is PairingProblem.DisconnectedLater,
    -> AuraIcons.WifiOff
    PairingProblem.RejectedOnComputer -> AuraIcons.Close
    PairingProblem.NoAuraYet -> AuraIcons.Cpu
    is PairingProblem.AppTooOld -> AuraIcons.Download
}

private fun dispatchPairingProblemAction(
    action: PairingProblemAction,
    problem: PairingProblem,
    callbacks: OnboardingCallbacks,
) {
    when (action) {
        PairingProblemAction.SCAN_AGAIN,
        PairingProblemAction.BACK_TO_SCAN,
        -> callbacks.onScanAgain()
        PairingProblemAction.TRY_AGAIN -> callbacks.onRetryPairing()
        PairingProblemAction.OPEN_SETTINGS -> callbacks.onOpenAppSettings()
        PairingProblemAction.PASTE_LINK -> callbacks.onTogglePasteLink(true)
        PairingProblemAction.SEND_INSTALL_LINK -> callbacks.onSendInstallLink()
        PairingProblemAction.OPEN_UPDATE_URL -> {
            val url = (problem as? PairingProblem.AppTooOld)?.downloadUrl.orEmpty()
            if (url.isNotBlank()) {
                callbacks.onOpenUpdateUrl(url)
            } else {
                callbacks.onScanAgain()
            }
        }
    }
}
