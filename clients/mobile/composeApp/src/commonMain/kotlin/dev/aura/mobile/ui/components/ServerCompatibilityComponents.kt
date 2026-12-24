package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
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
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import dev.aura.mobile.protocol.SystemCapabilitiesResponse
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ClientUpgradeRequiredState
import dev.aura.mobile.ui.state.ServerUpdateUiState
import dev.aura.mobile.ui.state.ServerUpgradeGuidanceKind
import dev.aura.mobile.ui.state.humanServerUpdatePhaseLabel
import dev.aura.mobile.ui.state.manualServerUpdateCommand
import dev.aura.mobile.ui.state.resolveServerUpgradeGuidanceKind
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Composable
fun ServerFeatureGateCard(
    featureTag: String,
    featureTitle: String,
    requiredServerVersion: String,
    capabilities: SystemCapabilitiesResponse?,
    onUpdateServerNow: () -> Unit,
    modifier: Modifier = Modifier,
) {
    if (capabilities != null && capabilities.hasFeature(featureTag)) {
        return
    }
    val c = LocalAuraColors.current
    val canOneTapUpdate = capabilities?.updateMode == "systemd_binary" && capabilities.updateSupported
    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(
                imageVector = AuraIcons.Download,
                contentDescription = null,
                tint = c.ink2,
                modifier = Modifier.size(18.dp),
            )
            Text(
                text = featureTitle,
                style = MaterialTheme.typography.titleSmall,
                color = c.ink,
            )
        }
        Text(
            text = "Requires Aura Server $requiredServerVersion or newer.",
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink2,
        )
        if (canOneTapUpdate) {
            AuraActionButton(
                label = "Update Server Now",
                variant = AuraButtonVariant.Primary,
                fullWidth = true,
                onClick = onUpdateServerNow,
            )
        } else {
            val guidance = when (capabilities?.updateMode) {
                "desktop_sidecar" -> "Update Aura Desktop on your computer to unlock this feature."
                "container" -> "Update your Aura container image on the server host to unlock this feature."
                else -> "Run `aura update` on your server host to unlock this feature."
            }
            Text(
                text = guidance,
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
            )
        }
    }
}

@Immutable
data class UpgradeServerScreenCallbacks(
    val onCheckForUpdate: () -> Unit,
    val onUpdateServerNow: () -> Unit,
    val onCopyCommand: (String) -> Unit,
    val onRetryConnection: () -> Unit,
)

@Composable
fun UpgradeServerBlockingScreen(
    capabilities: SystemCapabilitiesResponse,
    serverUpdate: ServerUpdateUiState,
    hasConfigAdmin: Boolean,
    callbacks: UpgradeServerScreenCallbacks,
) {
    val c = LocalAuraColors.current
    val guidanceKind = resolveServerUpgradeGuidanceKind(capabilities, hasConfigAdmin)

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .navigationBarsPadding()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 24.dp, vertical = 28.dp),
        verticalArrangement = Arrangement.spacedBy(18.dp),
    ) {
        Spacer(modifier = Modifier.height(12.dp))
        Box(
            modifier = Modifier
                .size(52.dp)
                .clip(RoundedCornerShape(AuraRadius.Lg))
                .background(c.surface2),
            contentAlignment = Alignment.Center,
        ) {
            Icon(
                imageVector = AuraIcons.Download,
                contentDescription = null,
                tint = c.ink,
                modifier = Modifier.size(26.dp),
            )
        }

        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Text(
                text = "Upgrade Aura Server",
                style = MaterialTheme.typography.headlineSmall.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
            )
            Text(
                text = "This version of Aura Mobile requires a newer Aura Server. Your connection and paired credentials are safe.",
                style = MaterialTheme.typography.bodyMedium,
                color = c.ink2,
            )
        }

        UpgradeServerGuidanceCard(
            guidanceKind = guidanceKind,
            capabilities = capabilities,
            serverUpdate = serverUpdate,
            callbacks = callbacks,
        )

        AuraActionButton(
            label = "Retry Connection",
            variant = AuraButtonVariant.Secondary,
            fullWidth = true,
            onClick = callbacks.onRetryConnection,
        )
    }
}

@Composable
private fun UpgradeServerGuidanceCard(
    guidanceKind: ServerUpgradeGuidanceKind,
    capabilities: SystemCapabilitiesResponse,
    serverUpdate: ServerUpdateUiState,
    callbacks: UpgradeServerScreenCallbacks,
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
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        when (guidanceKind) {
            ServerUpgradeGuidanceKind.ONE_TAP_OWNER_UPDATE -> {
                Text(
                    text = "Update directly from Aura Mobile",
                    style = MaterialTheme.typography.titleSmall,
                    color = c.ink,
                )
                Text(
                    text = "Aura will verify the release signature, back up your database and binary, restart the server, and roll back automatically if anything fails.",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink2,
                )
                if (serverUpdate.jobStatus != null && serverUpdate.jobStatus.state != "idle") {
                    Text(
                        text = humanServerUpdatePhaseLabel(serverUpdate.jobStatus.state),
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                        color = c.ink,
                    )
                }
                if (!serverUpdate.errorMessage.isNullOrBlank()) {
                    Text(
                        text = serverUpdate.errorMessage,
                        style = MaterialTheme.typography.bodySmall,
                        color = c.danger,
                    )
                }
                val hasCheckedUpdate = serverUpdate.checkResult?.updateAvailable == true &&
                    serverUpdate.checkResult.signatureVerified
                if (hasCheckedUpdate) {
                    AuraActionButton(
                        label = if (serverUpdate.submitting || serverUpdate.isJobActive) {
                            "Updating Server…"
                        } else {
                            "Update Server Now"
                        },
                        variant = AuraButtonVariant.Primary,
                        fullWidth = true,
                        enabled = !serverUpdate.submitting && !serverUpdate.isJobActive,
                        onClick = callbacks.onUpdateServerNow,
                    )
                } else {
                    AuraActionButton(
                        label = if (serverUpdate.checking) "Checking…" else "Check for Server Update",
                        variant = AuraButtonVariant.Primary,
                        fullWidth = true,
                        enabled = !serverUpdate.checking && !serverUpdate.isJobActive,
                        onClick = callbacks.onCheckForUpdate,
                    )
                }
            }

            ServerUpgradeGuidanceKind.ASK_SERVER_OWNER -> {
                Text(
                    text = "Owner permission required",
                    style = MaterialTheme.typography.titleSmall,
                    color = c.ink,
                )
                Text(
                    text = "Ask the server owner to update Aura Server, then tap Retry Connection.",
                    style = MaterialTheme.typography.bodyMedium,
                    color = c.ink2,
                )
            }

            ServerUpgradeGuidanceKind.DESKTOP_UPDATER -> {
                Text(
                    text = "Managed by Aura Desktop",
                    style = MaterialTheme.typography.titleSmall,
                    color = c.ink,
                )
                Text(
                    text = "Your Aura Server is bundled with Aura Desktop. Open Aura Desktop on your computer and install the latest update under Settings.",
                    style = MaterialTheme.typography.bodyMedium,
                    color = c.ink2,
                )
            }

            ServerUpgradeGuidanceKind.CONTAINER_COMMAND,
            ServerUpgradeGuidanceKind.CLI_COMMAND,
            -> {
                val cmd = manualServerUpdateCommand(capabilities.updateMode)
                Text(
                    text = if (guidanceKind == ServerUpgradeGuidanceKind.CONTAINER_COMMAND) {
                        "Update your container host"
                    } else {
                        "Update from the server terminal"
                    },
                    style = MaterialTheme.typography.titleSmall,
                    color = c.ink,
                )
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
                    label = "Copy Update Command",
                    variant = AuraButtonVariant.Primary,
                    fullWidth = true,
                    onClick = { callbacks.onCopyCommand(cmd) },
                )
            }
        }
    }
}

@Composable
fun UpdateAuraAppBlockingScreen(
    upgradeState: ClientUpgradeRequiredState,
    onOpenDownloadUrl: (String) -> Unit,
    onCopyDownloadUrl: (String) -> Unit,
    onRetryConnection: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .navigationBarsPadding()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 24.dp, vertical = 28.dp),
        verticalArrangement = Arrangement.spacedBy(18.dp),
    ) {
        Spacer(modifier = Modifier.height(12.dp))
        Box(
            modifier = Modifier
                .size(52.dp)
                .clip(RoundedCornerShape(AuraRadius.Lg))
                .background(c.surface2),
            contentAlignment = Alignment.Center,
        ) {
            Icon(
                imageVector = AuraIcons.Download,
                contentDescription = null,
                tint = c.ink,
                modifier = Modifier.size(26.dp),
            )
        }

        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Text(
                text = "Update Aura App",
                style = MaterialTheme.typography.headlineSmall.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
            )
            Text(
                text = upgradeState.message.ifBlank {
                    "A newer version of Aura Mobile is required to connect to your Aura Server."
                },
                style = MaterialTheme.typography.bodyMedium,
                color = c.ink2,
            )
        }

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(AuraRadius.Lg))
                .background(c.surface)
                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            if (upgradeState.currentVersion.isNotBlank()) {
                Text(
                    text = "Installed app version: v${upgradeState.currentVersion.removePrefix("v")}",
                    style = MaterialTheme.typography.bodySmall.copy(fontFamily = mono),
                    color = c.ink2,
                )
            }
            if (upgradeState.minVersion.isNotBlank()) {
                Text(
                    text = "Minimum required version: v${upgradeState.minVersion.removePrefix("v")}",
                    style = MaterialTheme.typography.bodySmall.copy(fontFamily = mono),
                    color = c.ink,
                )
            }
            Text(
                text = "Your paired credentials and chat history stay safely on this device while you update.",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
            )
        }

        if (upgradeState.downloadUrl.isNotBlank()) {
            AuraActionButton(
                label = "Update Aura App",
                variant = AuraButtonVariant.Primary,
                fullWidth = true,
                onClick = { onOpenDownloadUrl(upgradeState.downloadUrl) },
            )
            AuraActionButton(
                label = "Copy Update Link",
                variant = AuraButtonVariant.Secondary,
                fullWidth = true,
                onClick = { onCopyDownloadUrl(upgradeState.downloadUrl) },
            )
        }

        AuraActionButton(
            label = "Retry Connection",
            variant = AuraButtonVariant.Secondary,
            fullWidth = true,
            onClick = onRetryConnection,
        )
    }
}
