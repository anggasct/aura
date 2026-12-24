package dev.aura.mobile.ui.screens

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import dev.aura.mobile.protocol.AvailableBackupView
import dev.aura.mobile.protocol.SystemUpdateCheckResponse
import dev.aura.mobile.protocol.SystemUpdateStatusResponse
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraSegmentOption
import dev.aura.mobile.ui.components.AuraSegmentedControl
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.components.rememberReducedMotionEnabled
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ServerUpdateUiState
import dev.aura.mobile.ui.state.humanServerUpdatePhaseLabel
import dev.aura.mobile.ui.state.manualServerUpdateCommand
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Immutable
data class ServerUpdateScreenCallbacks(
    val onBack: () -> Unit,
    val onSelectChannel: (String) -> Unit,
    val onCheckNow: () -> Unit,
    val onApplyUpdate: () -> Unit,
    val onRollback: (version: String, sha256: String) -> Unit,
    val onCopyCommand: (String) -> Unit,
)

@Composable
fun ServerUpdateScreen(
    updateState: ServerUpdateUiState,
    callbacks: ServerUpdateScreenCallbacks,
) {
    val c = LocalAuraColors.current

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .windowInsetsPadding(WindowInsets.navigationBars),
    ) {
        AuraTopBar(
            title = "Server Updates",
            onNavigateBack = callbacks.onBack,
        )

        Column(
            modifier = Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 18.dp, vertical = 18.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            ServerVersionHeaderCard(
                updateState = updateState,
                onSelectChannel = callbacks.onSelectChannel,
                onCheckNow = callbacks.onCheckNow,
            )

            if (!updateState.errorMessage.isNullOrBlank()) {
                ServerUpdateErrorCard(message = updateState.errorMessage)
            }

            val job = updateState.jobStatus
            if (job != null && job.state != "idle") {
                ServerUpdatePhaseCard(job = job, active = updateState.isJobActive)
            }

            if (updateState.ownerRestricted) {
                ServerUpdateOwnerNoticeCard()
            } else if (updateState.loading && updateState.capabilities == null && updateState.checkResult == null) {
                ServerUpdateLoadingCard()
            } else {
                ServerUpdateModeContent(
                    updateState = updateState,
                    onApplyUpdate = callbacks.onApplyUpdate,
                    onRollback = callbacks.onRollback,
                    onCopyCommand = callbacks.onCopyCommand,
                )
            }
        }
    }
}

@Composable
private fun ServerVersionHeaderCard(
    updateState: ServerUpdateUiState,
    onSelectChannel: (String) -> Unit,
    onCheckNow: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    val showCheckControls = !updateState.ownerRestricted &&
        updateState.hostingMode != "desktop_sidecar" &&
        !(updateState.loading && updateState.capabilities == null && updateState.checkResult == null)

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text(
                    text = "Aura Server",
                    style = MaterialTheme.typography.titleSmall,
                    color = c.ink,
                )
                Text(
                    text = "Installed: ${updateState.currentVersion}",
                    style = MaterialTheme.typography.labelMedium.copy(fontFamily = mono),
                    color = c.ink3,
                )
            }
            if (showCheckControls) {
                AuraActionButton(
                    label = if (updateState.checking) "Checking…" else "Check Now",
                    dense = true,
                    enabled = !updateState.checking && !updateState.isJobActive,
                    onClick = onCheckNow,
                )
            }
        }

        if (showCheckControls) {
            AuraSegmentedControl(
                options = listOf(
                    AuraSegmentOption("stable", "Stable"),
                    AuraSegmentOption("preview", "Preview"),
                ),
                selected = updateState.channel,
                onSelect = { next ->
                    if (!updateState.isJobActive && !updateState.checking) {
                        onSelectChannel(next)
                    }
                },
            )
        }
    }
}

@Composable
private fun ServerUpdateLoadingCard() {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Text(
            text = "Checking Aura Server status…",
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink2,
        )
    }
}

@Composable
private fun ServerUpdateErrorCard(message: String) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.dangerBg)
            .padding(14.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(18.dp))
        Text(text = message, style = MaterialTheme.typography.bodySmall, color = c.danger)
    }
}

@Composable
private fun ServerUpdateOwnerNoticeCard() {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Text(
            text = "Owner permission required",
            style = MaterialTheme.typography.titleSmall,
            color = c.ink,
        )
        Text(
            text = "Ask the server owner to update Aura Server.",
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink2,
        )
    }
}

@Composable
private fun ServerUpdatePhaseCard(
    job: SystemUpdateStatusResponse,
    active: Boolean,
) {
    val c = LocalAuraColors.current
    val reducedMotion = rememberReducedMotionEnabled()
    val targetFraction = (job.progressPct.coerceIn(5, 100)) / 100f
    val animatedFraction by animateFloatAsState(
        targetValue = if (active) targetFraction else 1f,
        animationSpec = tween(durationMillis = if (reducedMotion) 0 else 280),
        label = "serverUpdateProgress",
    )
    val accentColor = when (job.state) {
        "succeeded" -> c.ok
        "rolled_back" -> c.warn
        "failed" -> c.danger
        else -> c.ink
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = humanServerUpdatePhaseLabel(job.state),
                style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                color = accentColor,
                modifier = Modifier.weight(1f),
            )
            if (active) {
                Text(
                    text = "${job.progressPct.coerceIn(0, 100)}%",
                    style = MaterialTheme.typography.labelMedium,
                    color = c.ink3,
                )
            }
        }
        if (active) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(6.dp)
                    .clip(RoundedCornerShape(999.dp))
                    .background(c.surface2),
            ) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth(animatedFraction)
                        .fillMaxHeight()
                        .clip(RoundedCornerShape(999.dp))
                        .background(c.ink),
                )
            }
        }
        if (!job.failureReason.isNullOrBlank()) {
            Text(
                text = job.failureReason,
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
            )
        }
    }
}

@Composable
private fun ServerUpdateModeContent(
    updateState: ServerUpdateUiState,
    onApplyUpdate: () -> Unit,
    onRollback: (version: String, sha256: String) -> Unit,
    onCopyCommand: (String) -> Unit,
) {
    when {
        updateState.hostingMode == "desktop_sidecar" -> {
            ServerUpdateDesktopGuidedCard()
        }
        updateState.hostingMode == "container" || !updateState.updateSupported -> {
            ServerUpdateManualGuidedCard(
                hostingMode = updateState.hostingMode,
                check = updateState.checkResult,
                onCopyCommand = onCopyCommand,
            )
        }
        else -> {
            ServerUpdateManagedCard(
                check = updateState.checkResult,
                errorMessage = updateState.errorMessage,
                busy = updateState.submitting || updateState.isJobActive,
                onApplyUpdate = onApplyUpdate,
            )
            if (updateState.availableBackups.isNotEmpty()) {
                ServerUpdateRollbackCard(
                    backups = updateState.availableBackups,
                    busy = updateState.submitting || updateState.isJobActive,
                    onRollback = onRollback,
                )
            }
        }
    }
}

@Composable
private fun ServerUpdateDesktopGuidedCard() {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(
            text = "Managed by Aura Desktop",
            style = MaterialTheme.typography.titleSmall,
            color = c.ink,
        )
        Text(
            text = "This Aura Server is bundled with Aura Desktop. Install updates from Aura Desktop's Settings screen to keep the app and local server in sync.",
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink2,
        )
    }
}

@Composable
private fun ServerUpdateManualGuidedCard(
    hostingMode: String,
    check: SystemUpdateCheckResponse?,
    onCopyCommand: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val cmd = manualServerUpdateCommand(hostingMode)

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Text(
            text = if (hostingMode == "container") "Update your container image" else "Update from the server terminal",
            style = MaterialTheme.typography.titleSmall,
            color = c.ink,
        )
        if (check?.updateAvailable == true && check.latestVersion.isNotBlank()) {
            Text(
                text = "New version available: ${check.latestVersion}",
                style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
                color = c.ok,
            )
        }
        Text(
            text = cmd,
            style = MaterialTheme.typography.bodySmall.copy(fontFamily = mono),
            color = c.ink,
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(AuraRadius.Md))
                .background(c.surface2)
                .padding(12.dp),
        )
        AuraActionButton(
            label = "Copy Command",
            variant = AuraButtonVariant.Secondary,
            fullWidth = true,
            onClick = { onCopyCommand(cmd) },
        )
    }
}

@Composable
private fun ServerUpdateManagedCard(
    check: SystemUpdateCheckResponse?,
    errorMessage: String?,
    busy: Boolean,
    onApplyUpdate: () -> Unit,
) {
    val c = LocalAuraColors.current
    if (check == null && !errorMessage.isNullOrBlank()) {
        return
    }
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        if (check?.updateAvailable == true) {
            Text(
                text = "Update available: ${check.latestVersion}",
                style = MaterialTheme.typography.titleSmall,
                color = c.ink,
            )
            if (check.releaseNotes.isNotBlank()) {
                Text(
                    text = check.releaseNotes.trim(),
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink2,
                )
            }
            Text(
                text = "Confirm once with biometrics. Aura verifies the release signature, backs up your database and binary, restarts safely, and rolls back automatically if startup fails.",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
            )
            AuraActionButton(
                label = if (busy) "Updating Server…" else "Update Server Now",
                variant = AuraButtonVariant.Primary,
                fullWidth = true,
                enabled = !busy && check.signatureVerified,
                onClick = onApplyUpdate,
            )
        } else if (check != null && errorMessage.isNullOrBlank()) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(AuraIcons.Check, contentDescription = null, tint = c.ok, modifier = Modifier.size(18.dp))
                Text(
                    text = "Aura Server is up to date.",
                    style = MaterialTheme.typography.bodyMedium,
                    color = c.ink,
                )
            }
        } else {
            Text(
                text = "Tap Check Now to check for signed Aura Server updates.",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
            )
        }
    }
}

@Composable
private fun ServerUpdateRollbackCard(
    backups: List<AvailableBackupView>,
    busy: Boolean,
    onRollback: (version: String, sha256: String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Text(
            text = "Rollback to Previous Version",
            style = MaterialTheme.typography.titleSmall,
            color = c.ink,
        )
        Text(
            text = "Restore a verified backup of an earlier Aura Server version with a single biometric confirmation.",
            style = MaterialTheme.typography.bodySmall,
            color = c.ink3,
        )
        for (backup in backups) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface2)
                    .padding(horizontal = 12.dp, vertical = 10.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(
                        text = backup.version,
                        style = MaterialTheme.typography.bodyMedium.copy(fontFamily = mono, fontWeight = FontWeight.Medium),
                        color = c.ink,
                    )
                    Text(
                        text = backup.sha256.take(12),
                        style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                        color = c.ink3,
                    )
                }
                AuraActionButton(
                    label = "Restore",
                    dense = true,
                    enabled = !busy,
                    onClick = { onRollback(backup.version, backup.sha256) },
                )
            }
        }
    }
}
