package dev.aura.mobile.ui.state

import androidx.compose.runtime.Immutable
import dev.aura.mobile.protocol.AvailableBackupView
import dev.aura.mobile.protocol.MIN_SERVER_API_LEVEL
import dev.aura.mobile.protocol.SystemCapabilitiesResponse
import dev.aura.mobile.protocol.SystemUpdateCheckResponse
import dev.aura.mobile.protocol.SystemUpdateStatusResponse

@Immutable
data class ClientUpgradeRequiredState(
    val minVersion: String = "",
    val currentVersion: String = "",
    val platform: String = "",
    val downloadUrl: String = "",
    val message: String = "",
)

@Immutable
data class ServerUpdateUiState(
    val capabilities: SystemCapabilitiesResponse? = null,
    val checkResult: SystemUpdateCheckResponse? = null,
    val jobStatus: SystemUpdateStatusResponse? = null,
    val channel: String = "stable",
    val loading: Boolean = false,
    val checking: Boolean = false,
    val submitting: Boolean = false,
    val ownerRestricted: Boolean = false,
    val errorMessage: String? = null,
) {
    val hostingMode: String
        get() = checkResult?.updateMode?.takeIf { it.isNotBlank() }
            ?: capabilities?.updateMode?.takeIf { it.isNotBlank() }
            ?: "unsupported"

    val updateSupported: Boolean
        get() = hostingMode == "systemd_binary" &&
            (checkResult?.updateSupported ?: capabilities?.updateSupported ?: false)

    val currentVersion: String
        get() = checkResult?.currentVersion?.takeIf { it.isNotBlank() }
            ?: capabilities?.serverVersion?.takeIf { it.isNotBlank() }
            ?: "Unknown"

    val isJobActive: Boolean
        get() = jobStatus?.state in ACTIVE_SERVER_UPDATE_PHASES

    val availableBackups: List<AvailableBackupView>
        get() {
            val fromCheck = checkResult?.availableBackups.orEmpty()
            if (fromCheck.isNotEmpty()) return fromCheck
            val ver = checkResult?.rollbackTargetVersion?.takeIf { it.isNotBlank() }
                ?: jobStatus?.rollbackTargetVersion?.takeIf { it.isNotBlank() }
                ?: return emptyList()
            val sha = checkResult?.rollbackTargetSha256?.takeIf { it.isNotBlank() }
                ?: jobStatus?.rollbackTargetSha256?.takeIf { it.isNotBlank() }
                ?: return emptyList()
            val available = (checkResult?.rollbackAvailable == true) || (jobStatus?.rollbackAvailable == true)
            return if (available) listOf(AvailableBackupView(version = ver, sha256 = sha)) else emptyList()
        }
}

val ACTIVE_SERVER_UPDATE_PHASES: Set<String> = setOf(
    "downloading",
    "verifying",
    "backing_up",
    "swapping",
    "restarting",
    "verifying_ready",
)

enum class ServerCompatTier {
    COMPATIBLE,
    SERVER_UPGRADE_REQUIRED,
    CLIENT_UPGRADE_REQUIRED,
}

enum class ServerUpgradeGuidanceKind {
    ONE_TAP_OWNER_UPDATE,
    ASK_SERVER_OWNER,
    DESKTOP_UPDATER,
    CONTAINER_COMMAND,
    CLI_COMMAND,
}

fun resolveServerCompatTier(
    clientUpgradeRequired: ClientUpgradeRequiredState?,
    capabilities: SystemCapabilitiesResponse?,
    minServerApiLevel: Int = MIN_SERVER_API_LEVEL,
): ServerCompatTier {
    if (clientUpgradeRequired != null) {
        return ServerCompatTier.CLIENT_UPGRADE_REQUIRED
    }
    if (capabilities != null && capabilities.apiLevel > 0 && capabilities.apiLevel < minServerApiLevel) {
        return ServerCompatTier.SERVER_UPGRADE_REQUIRED
    }
    return ServerCompatTier.COMPATIBLE
}

fun resolveServerUpgradeGuidanceKind(
    capabilities: SystemCapabilitiesResponse?,
    hasConfigAdmin: Boolean,
): ServerUpgradeGuidanceKind {
    if (!hasConfigAdmin) {
        return ServerUpgradeGuidanceKind.ASK_SERVER_OWNER
    }
    return when (capabilities?.updateMode) {
        "systemd_binary" -> {
            if (capabilities.updateSupported) {
                ServerUpgradeGuidanceKind.ONE_TAP_OWNER_UPDATE
            } else {
                ServerUpgradeGuidanceKind.CLI_COMMAND
            }
        }
        "desktop_sidecar" -> ServerUpgradeGuidanceKind.DESKTOP_UPDATER
        "container" -> ServerUpgradeGuidanceKind.CONTAINER_COMMAND
        else -> ServerUpgradeGuidanceKind.CLI_COMMAND
    }
}

fun manualServerUpdateCommand(hostingMode: String): String = when (hostingMode) {
    "container" -> "docker compose pull && docker compose up -d"
    else -> "aura update"
}

fun humanServerUpdatePhaseLabel(phase: String): String = when (phase) {
    "downloading" -> "Downloading verified release…"
    "verifying" -> "Verifying release signature…"
    "backing_up" -> "Creating safety backup…"
    "swapping" -> "Swapping server binary…"
    "restarting" -> "Restarting Aura Server…"
    "verifying_ready" -> "Verifying server health…"
    "succeeded" -> "Server updated successfully."
    "rolled_back" -> "Previous server version restored automatically."
    "failed" -> "Server update did not complete."
    else -> "Ready"
}
