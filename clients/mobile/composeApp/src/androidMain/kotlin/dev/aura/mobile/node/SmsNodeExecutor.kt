package dev.aura.mobile.node

import android.Manifest
import android.content.Context
import android.content.pm.PackageManager
import android.provider.Telephony
import android.telephony.SmsManager
import androidx.core.content.ContextCompat
import dev.aura.mobile.protocol.NodeCommandFrame
import dev.aura.mobile.protocol.NodeCommandResultFrame
import dev.aura.mobile.protocol.sanitizeUntrustedDisplay
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.put

class SmsNodeExecutor(
    private val context: Context,
    private val supportsSms: Boolean = true,
    private val permissionChecker: (String) -> Boolean = { perm ->
        ContextCompat.checkSelfPermission(context, perm) == PackageManager.PERMISSION_GRANTED
    },
    private val smsSender: ((recipient: String, body: String) -> Unit)? = null,
) {
    companion object {
        const val MAX_SMS_LIMIT = 25
    }

    fun execute(cmd: NodeCommandFrame): NodeCommandResultFrame {
        if (!supportsSms) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "node_capability_unsupported",
                errorMessage = "${cmd.capabilityId} is unavailable in this distribution flavor",
            )
        }
        val params = cmd.params as? JsonObject ?: JsonObject(emptyMap())
        return when (cmd.capabilityId) {
            "messages.search" -> searchSms(cmd, params)
            "messages.send" -> sendSms(cmd, params)
            else -> NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "node_capability_unsupported",
                errorMessage = "unsupported sms capability: ${cmd.capabilityId}",
            )
        }
    }

    private fun searchSms(cmd: NodeCommandFrame, params: JsonObject): NodeCommandResultFrame {
        if (!permissionChecker(Manifest.permission.READ_SMS)) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "denied",
                errorCode = "permission_revoked",
                errorMessage = "READ_SMS permission not granted",
            )
        }
        val query = (params["query"] as? JsonPrimitive)?.contentOrNull.orEmpty().trim()
        val limit = ((params["limit"] as? JsonPrimitive)?.intOrNull ?: MAX_SMS_LIMIT).coerceIn(1, MAX_SMS_LIMIT)
        val selection = if (query.isNotEmpty()) "${Telephony.Sms.BODY} LIKE ?" else null
        val args = if (query.isNotEmpty()) arrayOf("%$query%") else null
        val projection = arrayOf(
            Telephony.Sms._ID,
            Telephony.Sms.ADDRESS,
            Telephony.Sms.BODY,
            Telephony.Sms.DATE,
            Telephony.Sms.TYPE,
        )
        val rows = mutableListOf<JsonObject>()
        context.contentResolver.query(
            Telephony.Sms.CONTENT_URI,
            projection,
            selection,
            args,
            "${Telephony.Sms.DATE} DESC",
        )?.use { cursor ->
            while (cursor.moveToNext() && rows.size < limit) {
                rows += buildJsonObject {
                    put("id", cursor.getString(0).orEmpty())
                    put("address", sanitizeUntrustedDisplay(cursor.getString(1).orEmpty(), 64))
                    put("body", sanitizeUntrustedDisplay(cursor.getString(2).orEmpty(), 512))
                    put("date_ms", cursor.getLong(3))
                    put("type", cursor.getInt(4))
                }
            }
        }
        return NodeCommandResultFrame(
            commandId = cmd.commandId,
            intentId = cmd.intentId,
            status = "succeeded",
            data = buildJsonObject { put("messages", buildJsonArray { rows.forEach { add(it) } }) },
        )
    }

    private fun sendSms(cmd: NodeCommandFrame, params: JsonObject): NodeCommandResultFrame {
        if (!permissionChecker(Manifest.permission.SEND_SMS)) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "denied",
                errorCode = "permission_revoked",
                errorMessage = "SEND_SMS permission not granted",
            )
        }
        val recipient = (params["recipient"] as? JsonPrimitive)?.contentOrNull.orEmpty().trim()
        val body = (
            (params["text"] as? JsonPrimitive)?.contentOrNull
                ?: (params["body"] as? JsonPrimitive)?.contentOrNull
            ).orEmpty().trim()
        if (recipient.isBlank() || body.isBlank()) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "invalid_argument",
                errorMessage = "recipient and text are required",
            )
        }
        if (smsSender != null) {
            smsSender.invoke(recipient, body)
        } else {
            val smsManager = context.getSystemService(SmsManager::class.java)
                ?: throw IllegalStateException("SmsManager unavailable")
            val parts = smsManager.divideMessage(body)
            if (parts.size > 1) {
                smsManager.sendMultipartTextMessage(recipient, null, parts, null, null)
            } else {
                smsManager.sendTextMessage(recipient, null, body, null, null)
            }
        }
        return NodeCommandResultFrame(
            commandId = cmd.commandId,
            intentId = cmd.intentId,
            status = "succeeded",
            data = buildJsonObject {
                put("recipient", recipient)
                put("sent", true)
            },
        )
    }
}
