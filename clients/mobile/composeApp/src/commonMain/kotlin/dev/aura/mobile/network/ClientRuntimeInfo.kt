package dev.aura.mobile.network

internal expect fun platformClientName(): String
internal expect fun platformClientVersion(): String

object ClientRuntimeInfo {
    val platform: String
        get() = platformClientName()

    val versionName: String
        get() = platformClientVersion()
}
