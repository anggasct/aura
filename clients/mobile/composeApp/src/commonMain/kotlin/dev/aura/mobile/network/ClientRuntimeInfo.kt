package dev.aura.mobile.network

internal expect fun platformClientName(): String
internal expect fun platformClientVersion(): String
internal expect fun platformDefaultTimeZoneId(): String
internal expect fun platformResolveTimeZoneId(timeZoneId: String?): String?
internal expect fun platformTimezoneOffsetMillis(timeZoneId: String?, epochMillis: Long): Long
internal expect fun platformFormatLocalTime(timeZoneId: String): String
internal expect fun platformAvailableTimeZoneIds(): List<String>
internal expect fun platformOfficialServicesHost(): String
internal expect fun platformEpochNowMs(): Long

object ClientRuntimeInfo {
    val platform: String
        get() = platformClientName()

    val versionName: String
        get() = platformClientVersion()

    val defaultTimeZoneId: String
        get() = platformDefaultTimeZoneId()

    val availableTimeZoneIds: List<String>
        get() = platformAvailableTimeZoneIds()

    val officialServicesHost: String
        get() = platformOfficialServicesHost()

    val epochNowMs: Long
        get() = platformEpochNowMs()

    fun formatLocalTime(timeZoneId: String): String = platformFormatLocalTime(timeZoneId)

    fun resolveTimeZoneId(timeZoneId: String?): String? = platformResolveTimeZoneId(timeZoneId)

    fun timezoneOffsetMillis(timeZoneId: String?, epochMillis: Long): Long =
        platformTimezoneOffsetMillis(timeZoneId, epochMillis)
}
