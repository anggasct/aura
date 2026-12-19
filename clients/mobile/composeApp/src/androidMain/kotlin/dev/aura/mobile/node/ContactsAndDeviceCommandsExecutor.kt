package dev.aura.mobile.node

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.media.RingtoneManager
import android.net.Uri
import android.provider.AlarmClock
import android.provider.CallLog
import android.provider.ContactsContract
import androidx.core.content.ContextCompat
import dev.aura.mobile.protocol.NodeCommandFrame
import dev.aura.mobile.protocol.NodeCommandResultFrame
import dev.aura.mobile.protocol.sanitizeUntrustedDisplay
import kotlinx.coroutines.delay
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.put

class ContactsAndDeviceCommandsExecutor(
    private val context: Context,
    private val supportsCallLog: Boolean = true,
    private val permissionChecker: (String) -> Boolean = { perm ->
        ContextCompat.checkSelfPermission(context, perm) == PackageManager.PERMISSION_GRANTED
    },
    private val activityStarter: ((Intent) -> Unit)? = null,
) {
    companion object {
        const val MAX_RESULTS = 25
        const val MAX_RING_SECONDS = 15

        fun isAllowedOpenUrl(rawUrl: String): Boolean {
            val trimmed = rawUrl.trim()
            if (trimmed.isEmpty() || trimmed.any { it.isISOControl() }) return false
            val lower = trimmed.lowercase()
            return lower.startsWith("https://") || lower.startsWith("http://")
        }
    }

    suspend fun execute(cmd: NodeCommandFrame): NodeCommandResultFrame {
        val params = cmd.params as? JsonObject ?: JsonObject(emptyMap())
        return when (cmd.capabilityId) {
            "contacts.search" -> searchContacts(cmd, params)
            "calls.search" -> searchCalls(cmd, params)
            "commands.device" -> executeDeviceCommand(cmd, params)
            else -> NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "node_capability_unsupported",
                errorMessage = "unsupported capability: ${cmd.capabilityId}",
            )
        }
    }

    private fun searchContacts(cmd: NodeCommandFrame, params: JsonObject): NodeCommandResultFrame {
        if (!permissionChecker(Manifest.permission.READ_CONTACTS)) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "denied",
                errorCode = "permission_revoked",
                errorMessage = "READ_CONTACTS permission not granted",
            )
        }
        val query = (params["query"] as? JsonPrimitive)?.contentOrNull.orEmpty().trim()
        val limit = ((params["limit"] as? JsonPrimitive)?.intOrNull ?: MAX_RESULTS).coerceIn(1, MAX_RESULTS)
        val selection = if (query.isNotEmpty()) "${ContactsContract.CommonDataKinds.Phone.DISPLAY_NAME} LIKE ?" else null
        val selectionArgs = if (query.isNotEmpty()) arrayOf("%$query%") else null
        val projection = arrayOf(
            ContactsContract.CommonDataKinds.Phone.CONTACT_ID,
            ContactsContract.CommonDataKinds.Phone.DISPLAY_NAME,
            ContactsContract.CommonDataKinds.Phone.NUMBER,
        )
        val rows = mutableListOf<JsonObject>()
        context.contentResolver.query(
            ContactsContract.CommonDataKinds.Phone.CONTENT_URI,
            projection,
            selection,
            selectionArgs,
            "${ContactsContract.CommonDataKinds.Phone.DISPLAY_NAME} ASC",
        )?.use { cursor ->
            while (cursor.moveToNext() && rows.size < limit) {
                rows += buildJsonObject {
                    put("contact_id", cursor.getString(0).orEmpty())
                    put("name", sanitizeUntrustedDisplay(cursor.getString(1).orEmpty(), 120))
                    put("phone", sanitizeUntrustedDisplay(cursor.getString(2).orEmpty(), 40))
                }
            }
        }
        return NodeCommandResultFrame(
            commandId = cmd.commandId,
            intentId = cmd.intentId,
            status = "succeeded",
            data = buildJsonObject { put("contacts", buildJsonArray { rows.forEach { add(it) } }) },
        )
    }

    private fun searchCalls(cmd: NodeCommandFrame, params: JsonObject): NodeCommandResultFrame {
        if (!supportsCallLog) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "node_capability_unsupported",
                errorMessage = "calls.search is unavailable in this distribution flavor",
            )
        }
        if (!permissionChecker(Manifest.permission.READ_CALL_LOG)) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "denied",
                errorCode = "permission_revoked",
                errorMessage = "READ_CALL_LOG permission not granted",
            )
        }
        val limit = ((params["limit"] as? JsonPrimitive)?.intOrNull ?: MAX_RESULTS).coerceIn(1, MAX_RESULTS)
        val projection = arrayOf(
            CallLog.Calls.NUMBER,
            CallLog.Calls.CACHED_NAME,
            CallLog.Calls.TYPE,
            CallLog.Calls.DATE,
            CallLog.Calls.DURATION,
        )
        val rows = mutableListOf<JsonObject>()
        context.contentResolver.query(
            CallLog.Calls.CONTENT_URI,
            projection,
            null,
            null,
            "${CallLog.Calls.DATE} DESC",
        )?.use { cursor ->
            while (cursor.moveToNext() && rows.size < limit) {
                rows += buildJsonObject {
                    put("number", sanitizeUntrustedDisplay(cursor.getString(0).orEmpty(), 40))
                    put("name", sanitizeUntrustedDisplay(cursor.getString(1).orEmpty(), 120))
                    put("type", cursor.getInt(2))
                    put("date_ms", cursor.getLong(3))
                    put("duration_sec", cursor.getLong(4))
                }
            }
        }
        return NodeCommandResultFrame(
            commandId = cmd.commandId,
            intentId = cmd.intentId,
            status = "succeeded",
            data = buildJsonObject { put("calls", buildJsonArray { rows.forEach { add(it) } }) },
        )
    }

    private suspend fun executeDeviceCommand(cmd: NodeCommandFrame, rawParams: JsonObject): NodeCommandResultFrame {
        val params = (rawParams["params"] as? JsonObject) ?: rawParams
        return when (cmd.action) {
            "open_url" -> {
                val url = (params["url"] as? JsonPrimitive)?.contentOrNull.orEmpty().trim()
                if (!isAllowedOpenUrl(url)) {
                    return NodeCommandResultFrame(
                        commandId = cmd.commandId,
                        intentId = cmd.intentId,
                        status = "denied",
                        errorCode = "invalid_argument",
                        errorMessage = "open_url permits only http:// or https:// URLs",
                    )
                }
                val intent = Intent(Intent.ACTION_VIEW, Uri.parse(url)).apply {
                    addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                }
                launchIntent(intent)
                NodeCommandResultFrame(
                    commandId = cmd.commandId,
                    intentId = cmd.intentId,
                    status = "succeeded",
                    data = buildJsonObject { put("opened_url", url) },
                )
            }
            "open_app" -> {
                val pkg = (params["package_name"] as? JsonPrimitive)?.contentOrNull.orEmpty().trim()
                if (pkg.isBlank()) {
                    return NodeCommandResultFrame(
                        commandId = cmd.commandId,
                        intentId = cmd.intentId,
                        status = "failed",
                        errorCode = "invalid_argument",
                        errorMessage = "package_name is required",
                    )
                }
                val launch = context.packageManager.getLaunchIntentForPackage(pkg)
                    ?: return NodeCommandResultFrame(
                        commandId = cmd.commandId,
                        intentId = cmd.intentId,
                        status = "failed",
                        errorCode = "not_found",
                        errorMessage = "app package not found: $pkg",
                    )
                launch.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                launchIntent(launch)
                NodeCommandResultFrame(
                    commandId = cmd.commandId,
                    intentId = cmd.intentId,
                    status = "succeeded",
                    data = buildJsonObject { put("package_name", pkg) },
                )
            }
            "alarm_set" -> {
                val hour = (params["hour"] as? JsonPrimitive)?.intOrNull ?: 7
                val minute = (params["minute"] as? JsonPrimitive)?.intOrNull ?: 0
                val label = (params["label"] as? JsonPrimitive)?.contentOrNull.orEmpty()
                val intent = Intent(AlarmClock.ACTION_SET_ALARM).apply {
                    putExtra(AlarmClock.EXTRA_HOUR, hour.coerceIn(0, 23))
                    putExtra(AlarmClock.EXTRA_MINUTES, minute.coerceIn(0, 59))
                    if (label.isNotBlank()) putExtra(AlarmClock.EXTRA_MESSAGE, label)
                    putExtra(AlarmClock.EXTRA_SKIP_UI, true)
                    addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                }
                launchIntent(intent)
                NodeCommandResultFrame(
                    commandId = cmd.commandId,
                    intentId = cmd.intentId,
                    status = "succeeded",
                    data = buildJsonObject { put("hour", hour); put("minute", minute) },
                )
            }
            "timer_set" -> {
                val seconds = ((params["seconds"] as? JsonPrimitive)?.intOrNull ?: 60).coerceIn(1, 86_400)
                val label = (params["label"] as? JsonPrimitive)?.contentOrNull.orEmpty()
                val intent = Intent(AlarmClock.ACTION_SET_TIMER).apply {
                    putExtra(AlarmClock.EXTRA_LENGTH, seconds)
                    if (label.isNotBlank()) putExtra(AlarmClock.EXTRA_MESSAGE, label)
                    putExtra(AlarmClock.EXTRA_SKIP_UI, true)
                    addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                }
                launchIntent(intent)
                NodeCommandResultFrame(
                    commandId = cmd.commandId,
                    intentId = cmd.intentId,
                    status = "succeeded",
                    data = buildJsonObject { put("seconds", seconds) },
                )
            }
            "find_device_ring" -> {
                val durationSec = ((params["duration_sec"] as? JsonPrimitive)?.intOrNull ?: 5).coerceIn(1, MAX_RING_SECONDS)
                val uri = RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE)
                    ?: RingtoneManager.getDefaultUri(RingtoneManager.TYPE_ALARM)
                val ringtone = RingtoneManager.getRingtone(context, uri)
                try {
                    ringtone?.play()
                    delay(durationSec * 1_000L)
                } finally {
                    runCatching { ringtone?.stop() }
                }
                NodeCommandResultFrame(
                    commandId = cmd.commandId,
                    intentId = cmd.intentId,
                    status = "succeeded",
                    data = buildJsonObject { put("rang_seconds", durationSec) },
                )
            }
            else -> NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "invalid_argument",
                errorMessage = "unsupported device command: ${cmd.action}",
            )
        }
    }

    private fun launchIntent(intent: Intent) {
        if (activityStarter != null) {
            activityStarter.invoke(intent)
        } else {
            context.startActivity(intent)
        }
    }
}
