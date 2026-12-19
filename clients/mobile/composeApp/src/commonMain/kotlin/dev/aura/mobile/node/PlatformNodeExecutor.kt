package dev.aura.mobile.node

import dev.aura.mobile.protocol.NodeCommandFrame
import dev.aura.mobile.protocol.NodeCommandResultFrame
import dev.aura.mobile.protocol.NodeManifestCapability
import dev.aura.mobile.protocol.NodeManifestPayload

interface PlatformNodeExecutor {
    fun buildManifest(appForeground: Boolean): NodeManifestPayload
    fun inspectPermissions(): Map<String, String>
    suspend fun execute(cmd: NodeCommandFrame, api: NodeApiPort): NodeCommandResultFrame
    fun startBackgroundMonitors() = Unit
    fun stopBackgroundMonitors() = Unit
}

class NoopPlatformNodeExecutor(
    private val osPlatform: String = "ios",
) : PlatformNodeExecutor {
    override fun buildManifest(appForeground: Boolean): NodeManifestPayload = NodeManifestPayload(
        osPlatform = osPlatform,
        appForeground = appForeground,
        capabilities = DEFAULT_MOBILE_CAPABILITIES.map { (id, hazard) ->
            NodeManifestCapability(
                id = id,
                osSupported = false,
                osPermission = "restricted",
                hazardClass = hazard,
            )
        },
    )

    override fun inspectPermissions(): Map<String, String> =
        DEFAULT_MOBILE_CAPABILITIES.associate { (id, _) -> id to "restricted" }

    override suspend fun execute(cmd: NodeCommandFrame, api: NodeApiPort): NodeCommandResultFrame =
        NodeCommandResultFrame(
            commandId = cmd.commandId,
            intentId = cmd.intentId,
            status = "failed",
            errorCode = "node_capability_unsupported",
            errorMessage = "capability ${cmd.capabilityId} is not supported on $osPlatform",
        )

    companion object {
        val DEFAULT_MOBILE_CAPABILITIES: List<Pair<String, String>> = listOf(
            "camera.capture" to "security_critical",
            "screen.snapshot" to "security_critical",
            "location.current" to "informational",
            "location.places" to "informational",
            "notifications.relay" to "informational",
            "contacts.search" to "informational",
            "calendar.read" to "informational",
            "calendar.write" to "reversible_env",
            "messages.search" to "security_critical",
            "messages.send" to "security_critical",
            "calls.search" to "security_critical",
            "health.summary" to "informational",
            "commands.device" to "reversible_env",
        )
    }
}
