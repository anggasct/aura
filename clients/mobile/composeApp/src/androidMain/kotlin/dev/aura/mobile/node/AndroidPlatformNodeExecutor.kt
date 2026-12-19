package dev.aura.mobile.node

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.provider.Settings
import androidx.core.content.ContextCompat
import androidx.lifecycle.LifecycleOwner
import dev.aura.mobile.BuildConfig
import dev.aura.mobile.protocol.NodeCommandFrame
import dev.aura.mobile.protocol.NodeCommandResultFrame
import dev.aura.mobile.protocol.NodeManifestCapability
import dev.aura.mobile.protocol.NodeManifestPayload
import dev.aura.mobile.storage.AuraLocalStore

class AndroidPlatformNodeExecutor(
    private val context: Context,
    localStore: AuraLocalStore,
    private val appVersion: String = BuildConfig.VERSION_NAME,
    private val supportsRestrictedTelephony: Boolean = BuildConfig.SUPPORTS_RESTRICTED_TELEPHONY,
    lifecycleOwnerProvider: () -> LifecycleOwner? = { null },
    isForegroundProvider: () -> Boolean = { true },
    mediaProjectionConsentRequester: (suspend () -> Pair<Int, Intent>?)? = null,
    private val permissionChecker: (String) -> Boolean = { perm ->
        ContextCompat.checkSelfPermission(context, perm) == PackageManager.PERMISSION_GRANTED
    },
    private val notificationListenerEnabledChecker: () -> Boolean = {
        val enabled = Settings.Secure.getString(context.contentResolver, "enabled_notification_listeners").orEmpty()
        enabled.contains(context.packageName)
    },
) : PlatformNodeExecutor {

    private val cameraExecutor = CameraXNodeExecutor(
        context = context,
        lifecycleOwnerProvider = lifecycleOwnerProvider,
        permissionChecker = permissionChecker,
    )
    private val screenExecutor = MediaProjectionNodeExecutor(
        context = context,
        consentRequester = mediaProjectionConsentRequester,
    )
    private val locationExecutor = LocationNodeExecutor(
        context = context,
        localStore = localStore,
        permissionChecker = permissionChecker,
    )
    private val clipboardExecutor = ClipboardNodeExecutor(
        context = context,
        isForegroundProvider = isForegroundProvider,
    )
    private val calendarExecutor = CalendarNodeExecutor(
        context = context,
        permissionChecker = permissionChecker,
    )
    private val contactsDeviceExecutor = ContactsAndDeviceCommandsExecutor(
        context = context,
        supportsCallLog = supportsRestrictedTelephony,
        permissionChecker = permissionChecker,
    )
    private val smsExecutor = SmsNodeExecutor(
        context = context,
        supportsSms = supportsRestrictedTelephony,
        permissionChecker = permissionChecker,
    )

    override fun inspectPermissions(): Map<String, String> = mapOf(
        "camera.capture" to permState(Manifest.permission.CAMERA),
        "screen.snapshot" to "unknown",
        "location.current" to if (locationExecutor.hasLocationPermission()) "granted" else "denied",
        "location.places" to if (locationExecutor.hasLocationPermission()) "granted" else "denied",
        "notifications.relay" to if (notificationListenerEnabledChecker()) "granted" else "denied",
        "contacts.search" to permState(Manifest.permission.READ_CONTACTS),
        "calendar.read" to permState(Manifest.permission.READ_CALENDAR),
        "calendar.write" to permState(Manifest.permission.WRITE_CALENDAR),
        "messages.search" to if (supportsRestrictedTelephony) permState(Manifest.permission.READ_SMS) else "restricted",
        "messages.send" to if (supportsRestrictedTelephony) permState(Manifest.permission.SEND_SMS) else "restricted",
        "calls.search" to if (supportsRestrictedTelephony) permState(Manifest.permission.READ_CALL_LOG) else "restricted",
        "health.summary" to "restricted",
        "commands.device" to "granted",
    )

    override fun buildManifest(appForeground: Boolean): NodeManifestPayload {
        val perms = inspectPermissions()
        val caps = NoopPlatformNodeExecutor.DEFAULT_MOBILE_CAPABILITIES.map { (id, hazard) ->
            val supported = when (id) {
                "messages.search", "messages.send", "calls.search" -> supportsRestrictedTelephony
                "health.summary" -> false
                else -> true
            }
            NodeManifestCapability(
                id = id,
                osSupported = supported,
                osPermission = if (supported) perms[id] ?: "unknown" else "restricted",
                hazardClass = hazard,
            )
        }
        return NodeManifestPayload(
            protocolVersion = "node.v1",
            nodeClass = "mobile",
            osPlatform = "android",
            osVersion = "Android ${Build.VERSION.RELEASE} (API ${Build.VERSION.SDK_INT})",
            appVersion = appVersion,
            appForeground = appForeground,
            capabilities = caps,
        )
    }

    override suspend fun execute(cmd: NodeCommandFrame, api: NodeApiPort): NodeCommandResultFrame {
        return when (cmd.capabilityId) {
            "camera.capture" -> cameraExecutor.execute(cmd, api)
            "screen.snapshot" -> screenExecutor.execute(cmd, api)
            "location.current", "location.places" -> locationExecutor.execute(cmd)
            "calendar.read", "calendar.write" -> calendarExecutor.execute(cmd)
            "contacts.search", "calls.search" -> contactsDeviceExecutor.execute(cmd)
            "messages.search", "messages.send" -> smsExecutor.execute(cmd)
            "commands.device" -> when (cmd.action) {
                "clipboard_read", "clipboard_write" -> clipboardExecutor.execute(cmd)
                else -> contactsDeviceExecutor.execute(cmd)
            }
            else -> NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "node_capability_unsupported",
                errorMessage = "unsupported capability: ${cmd.capabilityId}",
            )
        }
    }

    private fun permState(permission: String): String =
        if (permissionChecker(permission)) "granted" else "denied"
}
