package dev.aura.mobile.node

import android.Manifest
import android.content.ContentUris
import android.content.ContentValues
import android.content.Context
import android.content.pm.PackageManager
import android.provider.CalendarContract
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
import kotlinx.serialization.json.longOrNull
import kotlinx.serialization.json.put
import java.util.TimeZone

class CalendarNodeExecutor(
    private val context: Context,
    private val permissionChecker: (String) -> Boolean = { perm ->
        ContextCompat.checkSelfPermission(context, perm) == PackageManager.PERMISSION_GRANTED
    },
) {
    companion object {
        const val MAX_EVENTS_LIMIT = 25
    }

    fun execute(cmd: NodeCommandFrame): NodeCommandResultFrame {
        val params = cmd.params as? JsonObject ?: JsonObject(emptyMap())
        return when {
            cmd.capabilityId == "calendar.read" -> readEvents(cmd, params)
            cmd.capabilityId == "calendar.write" && cmd.action == "delete" -> deleteEvent(cmd, params)
            cmd.capabilityId == "calendar.write" -> writeEvent(cmd, params)
            cmd.action == "calendar_event" -> deleteEvent(cmd, params)
            else -> NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "node_capability_unsupported",
                errorMessage = "unsupported calendar command: ${cmd.capabilityId}/${cmd.action}",
            )
        }
    }

    private fun readEvents(cmd: NodeCommandFrame, params: JsonObject): NodeCommandResultFrame {
        if (!permissionChecker(Manifest.permission.READ_CALENDAR)) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "denied",
                errorCode = "permission_revoked",
                errorMessage = "READ_CALENDAR permission not granted",
            )
        }
        val now = System.currentTimeMillis()
        val startMs = (params["start_ms"] as? JsonPrimitive)?.longOrNull ?: now
        val endMs = (params["end_ms"] as? JsonPrimitive)?.longOrNull ?: (now + 7L * 86_400_000L)
        val limit = ((params["limit"] as? JsonPrimitive)?.intOrNull ?: MAX_EVENTS_LIMIT).coerceIn(1, MAX_EVENTS_LIMIT)

        val uriBuilder = CalendarContract.Instances.CONTENT_URI.buildUpon()
        ContentUris.appendId(uriBuilder, startMs)
        ContentUris.appendId(uriBuilder, endMs)
        val projection = arrayOf(
            CalendarContract.Instances.EVENT_ID,
            CalendarContract.Instances.CALENDAR_ID,
            CalendarContract.Instances.TITLE,
            CalendarContract.Instances.BEGIN,
            CalendarContract.Instances.END,
            CalendarContract.Instances.EVENT_LOCATION,
        )
        val items = mutableListOf<JsonObject>()
        context.contentResolver.query(
            uriBuilder.build(),
            projection,
            null,
            null,
            "${CalendarContract.Instances.BEGIN} ASC",
        )?.use { cursor ->
            while (cursor.moveToNext() && items.size < limit) {
                items += buildJsonObject {
                    put("event_id", cursor.getLong(0).toString())
                    put("calendar_id", cursor.getLong(1).toString())
                    put("title", sanitizeUntrustedDisplay(cursor.getString(2).orEmpty(), 200))
                    put("start_at", cursor.getLong(3))
                    put("end_at", cursor.getLong(4))
                    put("location", sanitizeUntrustedDisplay(cursor.getString(5).orEmpty(), 200))
                }
            }
        }
        return NodeCommandResultFrame(
            commandId = cmd.commandId,
            intentId = cmd.intentId,
            status = "succeeded",
            data = buildJsonObject {
                put("events", buildJsonArray { items.forEach { add(it) } })
            },
        )
    }

    private fun writeEvent(cmd: NodeCommandFrame, params: JsonObject): NodeCommandResultFrame {
        if (!permissionChecker(Manifest.permission.WRITE_CALENDAR)) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "denied",
                errorCode = "permission_revoked",
                errorMessage = "WRITE_CALENDAR permission not granted",
            )
        }
        val title = (params["title"] as? JsonPrimitive)?.contentOrNull.orEmpty().trim()
        val startMs = (params["start_ms"] as? JsonPrimitive)?.longOrNull
        val endMs = (params["end_ms"] as? JsonPrimitive)?.longOrNull
        val calendarId = (params["calendar_id"] as? JsonPrimitive)?.longOrNull ?: 1L
        val location = (params["location"] as? JsonPrimitive)?.contentOrNull.orEmpty()
        if (title.isBlank() || startMs == null || endMs == null || endMs < startMs) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "invalid_argument",
                errorMessage = "title, start_ms, and end_ms are required",
            )
        }
        val values = ContentValues().apply {
            put(CalendarContract.Events.CALENDAR_ID, calendarId)
            put(CalendarContract.Events.TITLE, title)
            put(CalendarContract.Events.DTSTART, startMs)
            put(CalendarContract.Events.DTEND, endMs)
            put(CalendarContract.Events.EVENT_TIMEZONE, TimeZone.getDefault().id)
            if (location.isNotBlank()) put(CalendarContract.Events.EVENT_LOCATION, location)
        }
        val inserted = context.contentResolver.insert(CalendarContract.Events.CONTENT_URI, values)
            ?: return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "calendar_write_failed",
                errorMessage = "failed to insert calendar event",
            )
        val eventId = inserted.lastPathSegment.orEmpty()
        return NodeCommandResultFrame(
            commandId = cmd.commandId,
            intentId = cmd.intentId,
            status = "succeeded",
            data = buildJsonObject {
                put("event_id", eventId)
                put("calendar_id", calendarId.toString())
                put("title", title)
                put("start_at", startMs)
                put("end_at", endMs)
                put("location", location)
            },
        )
    }

    private fun deleteEvent(cmd: NodeCommandFrame, params: JsonObject): NodeCommandResultFrame {
        if (!permissionChecker(Manifest.permission.WRITE_CALENDAR)) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "denied",
                errorCode = "permission_revoked",
                errorMessage = "WRITE_CALENDAR permission not granted",
            )
        }
        val eventId = (params["event_id"] as? JsonPrimitive)?.contentOrNull?.toLongOrNull()
            ?: return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "invalid_argument",
                errorMessage = "valid numeric event_id is required",
            )
        val deleteUri = ContentUris.withAppendedId(CalendarContract.Events.CONTENT_URI, eventId)
        val rows = context.contentResolver.delete(deleteUri, null, null)
        return NodeCommandResultFrame(
            commandId = cmd.commandId,
            intentId = cmd.intentId,
            status = "succeeded",
            data = buildJsonObject {
                put("event_id", eventId.toString())
                put("deleted", rows > 0)
            },
        )
    }
}
