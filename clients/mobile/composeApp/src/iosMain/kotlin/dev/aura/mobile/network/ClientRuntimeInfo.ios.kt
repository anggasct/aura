package dev.aura.mobile.network

import platform.Foundation.NSBundle
import platform.Foundation.NSDate
import platform.Foundation.NSDateFormatter
import platform.Foundation.NSLocale
import platform.Foundation.NSTimeZone
import platform.Foundation.dateWithTimeIntervalSince1970
import platform.Foundation.knownTimeZoneNames
import platform.Foundation.localTimeZone
import platform.Foundation.secondsFromGMTForDate
import platform.Foundation.timeZoneWithName

internal actual fun platformClientName(): String = "ios"

internal actual fun platformClientVersion(): String =
    (NSBundle.mainBundle.objectForInfoDictionaryKey("CFBundleShortVersionString") as? String)
        ?.takeIf { it.isNotBlank() }
        ?: "0.2.0"

internal actual fun platformDefaultTimeZoneId(): String =
    NSTimeZone.localTimeZone.name.trim().ifBlank { "UTC" }

internal actual fun platformResolveTimeZoneId(timeZoneId: String?): String? {
    val clean = timeZoneId?.trim()?.takeIf { it.isNotEmpty() } ?: return null
    return NSTimeZone.timeZoneWithName(clean)?.name
}

internal actual fun platformTimezoneOffsetMillis(timeZoneId: String?, epochMillis: Long): Long {
    val clean = timeZoneId?.trim()?.takeIf { it.isNotEmpty() }
    val tz = clean?.let { NSTimeZone.timeZoneWithName(it) } ?: NSTimeZone.localTimeZone
    val date = NSDate.dateWithTimeIntervalSince1970(epochMillis.toDouble() / 1000.0)
    return tz.secondsFromGMTForDate(date) * 1_000L
}

internal actual fun platformFormatLocalTime(timeZoneId: String): String {
    val formatter = NSDateFormatter()
    formatter.locale = NSLocale("en_US_POSIX")
    formatter.dateFormat = "HH:mm"
    formatter.timeZone = NSTimeZone.timeZoneWithName(timeZoneId.trim().ifBlank { "UTC" })
        ?: NSTimeZone.localTimeZone
    return formatter.stringFromDate(NSDate())
}

internal actual fun platformAvailableTimeZoneIds(): List<String> =
    NSTimeZone.knownTimeZoneNames
        .filterIsInstance<String>()
        .filter { id -> id == "UTC" || ('/' in id && !id.startsWith("Etc/")) }
        .sorted()

internal actual fun platformOfficialServicesHost(): String =
    (NSBundle.mainBundle.objectForInfoDictionaryKey("AURA_SERVICES_HOST") as? String)
        ?.trim()
        ?.lowercase()
        ?: "aura-relay.kirana.dev"

internal actual fun platformEpochNowMs(): Long =
    (NSDate().timeIntervalSince1970 * 1000.0).toLong()
