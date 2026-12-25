package dev.aura.mobile.network

internal expect fun platformClientName(): String
internal expect fun platformClientVersion(): String
internal expect fun platformDefaultTimeZoneId(): String
internal expect fun platformFormatLocalTime(timeZoneId: String): String
internal expect fun platformAvailableTimeZoneIds(): List<String>

object ClientRuntimeInfo {
    val platform: String
        get() = platformClientName()

    val versionName: String
        get() = platformClientVersion()

    val defaultTimeZoneId: String
        get() = platformDefaultTimeZoneId()

    val availableTimeZoneIds: List<String>
        get() = platformAvailableTimeZoneIds()

    fun formatLocalTime(timeZoneId: String): String = platformFormatLocalTime(timeZoneId)
}
