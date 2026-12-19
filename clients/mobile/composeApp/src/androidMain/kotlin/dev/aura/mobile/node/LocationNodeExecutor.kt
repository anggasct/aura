package dev.aura.mobile.node

import android.Manifest
import android.annotation.SuppressLint
import android.content.Context
import android.content.pm.PackageManager
import android.location.Location
import android.location.LocationManager
import androidx.core.content.ContextCompat
import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.protocol.NodeCommandFrame
import dev.aura.mobile.protocol.NodeCommandResultFrame
import dev.aura.mobile.protocol.NodeEventFrame
import dev.aura.mobile.protocol.NodeGeofence
import dev.aura.mobile.storage.AuraLocalStore
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.put
import java.time.Instant

class LocationNodeExecutor(
    private val context: Context,
    private val localStore: AuraLocalStore,
    private val permissionChecker: (String) -> Boolean = { perm ->
        ContextCompat.checkSelfPermission(context, perm) == PackageManager.PERMISSION_GRANTED
    },
    private val locationReader: (() -> LocationFix?)? = null,
    private val nowMs: () -> Long = { System.currentTimeMillis() },
) {
    data class LocationFix(
        val latitude: Double,
        val longitude: Double,
        val accuracyMeters: Float,
        val timestampMs: Long,
    )

    companion object {
        fun computeGeofenceDedupeKey(placeId: String, transition: String, epochMs: Long): String {
            val bucket = epochMs / 60_000L
            val raw = "$placeId|$transition|$bucket"
            return HexCodec.encodeLower(PlatformCrypto.sha256(raw.encodeToByteArray()))
        }
    }

    fun hasLocationPermission(): Boolean =
        permissionChecker(Manifest.permission.ACCESS_FINE_LOCATION) ||
            permissionChecker(Manifest.permission.ACCESS_COARSE_LOCATION)

    suspend fun execute(cmd: NodeCommandFrame): NodeCommandResultFrame {
        if (!hasLocationPermission()) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "denied",
                errorCode = "permission_revoked",
                errorMessage = "location permission not granted",
            )
        }
        return when (cmd.capabilityId) {
            "location.current" -> executeCurrentLocation(cmd)
            "location.places" -> executePlaces(cmd)
            else -> NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "node_capability_unsupported",
                errorMessage = "unsupported location capability: ${cmd.capabilityId}",
            )
        }
    }

    @SuppressLint("MissingPermission")
    private fun executeCurrentLocation(cmd: NodeCommandFrame): NodeCommandResultFrame {
        val fix = locationReader?.invoke() ?: readBestLastKnownLocation()
            ?: return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "location_unavailable",
                errorMessage = "no recent location fix available",
            )
        return NodeCommandResultFrame(
            commandId = cmd.commandId,
            intentId = cmd.intentId,
            status = "succeeded",
            data = buildJsonObject {
                put("latitude", fix.latitude)
                put("longitude", fix.longitude)
                put("accuracy_m", fix.accuracyMeters.toDouble())
                put("timestamp", Instant.ofEpochMilli(fix.timestampMs).toString())
            },
        )
    }

    private suspend fun executePlaces(cmd: NodeCommandFrame): NodeCommandResultFrame {
        val params = cmd.params as? JsonObject ?: JsonObject(emptyMap())
        when (cmd.action) {
            "register", "upsert" -> {
                val placeId = (params["place_id"] as? JsonPrimitive)?.contentOrNull.orEmpty().trim()
                val name = (params["name"] as? JsonPrimitive)?.contentOrNull.orEmpty().trim()
                val lat = (params["latitude"] as? JsonPrimitive)?.doubleOrNull
                val lng = (params["longitude"] as? JsonPrimitive)?.doubleOrNull
                val radius = (params["radius_meters"] as? JsonPrimitive)?.doubleOrNull ?: 150.0
                if (placeId.isBlank() || name.isBlank() || lat == null || lng == null) {
                    return NodeCommandResultFrame(
                        commandId = cmd.commandId,
                        intentId = cmd.intentId,
                        status = "failed",
                        errorCode = "invalid_argument",
                        errorMessage = "place_id, name, latitude, and longitude are required",
                    )
                }
                localStore.upsertNodeGeofence(
                    NodeGeofence(
                        placeId = placeId,
                        name = name,
                        latitude = lat,
                        longitude = lng,
                        radiusMeters = radius.coerceIn(25.0, 10_000.0),
                        updatedAtMs = nowMs(),
                    ),
                )
            }
            "delete", "remove" -> {
                val placeId = (params["place_id"] as? JsonPrimitive)?.contentOrNull.orEmpty().trim()
                if (placeId.isNotBlank()) {
                    localStore.deleteNodeGeofence(placeId)
                }
            }
        }
        val places = localStore.listNodeGeofences()
        return NodeCommandResultFrame(
            commandId = cmd.commandId,
            intentId = cmd.intentId,
            status = "succeeded",
            data = buildJsonObject {
                put("places", buildJsonArray {
                    for (p in places) {
                        add(buildJsonObject {
                            put("place_id", p.placeId)
                            put("name", p.name)
                            put("latitude", p.latitude)
                            put("longitude", p.longitude)
                            put("radius_meters", p.radiusMeters)
                        })
                    }
                })
            },
        )
    }

    suspend fun enqueueGeofenceTransition(placeId: String, placeName: String, transition: String, occurredAtIso: String) {
        val kind = if (transition == "arrive") "location.arrive" else "location.leave"
        val dedupe = computeGeofenceDedupeKey(placeId, transition, nowMs())
        localStore.enqueueNodeEvent(
            NodeEventFrame(
                eventKind = kind,
                dedupeKey = dedupe,
                occurredAt = occurredAtIso,
                payload = buildJsonObject {
                    put("place_id", placeId)
                    put("name", placeName)
                    put("transition", transition)
                },
            ),
        )
    }

    @SuppressLint("MissingPermission")
    private fun readBestLastKnownLocation(): LocationFix? {
        val lm = context.getSystemService(Context.LOCATION_SERVICE) as? LocationManager ?: return null
        val providers = listOf(LocationManager.GPS_PROVIDER, LocationManager.NETWORK_PROVIDER, LocationManager.PASSIVE_PROVIDER)
        var best: Location? = null
        for (p in providers) {
            val loc = runCatching { lm.getLastKnownLocation(p) }.getOrNull() ?: continue
            if (best == null || loc.time > best.time) {
                best = loc
            }
        }
        val chosen = best ?: return null
        return LocationFix(
            latitude = chosen.latitude,
            longitude = chosen.longitude,
            accuracyMeters = chosen.accuracy,
            timestampMs = chosen.time,
        )
    }
}
