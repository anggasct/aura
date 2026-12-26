package dev.aura.mobile.network

import dev.aura.mobile.BuildConfig
import java.time.ZoneId
import java.time.ZonedDateTime
import java.time.format.DateTimeFormatter
import java.util.Locale
import java.util.TimeZone

internal actual fun platformClientName(): String = "android"

internal actual fun platformClientVersion(): String = BuildConfig.VERSION_NAME

internal actual fun platformDefaultTimeZoneId(): String =
    TimeZone.getDefault().id?.trim()?.ifBlank { null } ?: "UTC"

internal actual fun platformFormatLocalTime(timeZoneId: String): String = try {
    val zone = ZoneId.of(timeZoneId.trim().ifBlank { "UTC" })
    ZonedDateTime.now(zone).format(DateTimeFormatter.ofPattern("HH:mm", Locale.US))
} catch (_: Exception) {
    ZonedDateTime.now(ZoneId.of("UTC")).format(DateTimeFormatter.ofPattern("HH:mm", Locale.US))
}

internal actual fun platformAvailableTimeZoneIds(): List<String> = try {
    ZoneId.getAvailableZoneIds()
        .filter { id ->
            id == "UTC" || ('/' in id && !id.startsWith("Etc/") && !id.startsWith("SystemV/"))
        }
        .sorted()
} catch (_: Exception) {
    emptyList()
}

internal actual fun platformOfficialServicesHost(): String = BuildConfig.AURA_SERVICES_HOST.trim().lowercase()

internal actual fun platformEpochNowMs(): Long = System.currentTimeMillis()
