package dev.aura.mobile.network

import platform.Foundation.NSBundle

internal actual fun platformClientName(): String = "ios"

internal actual fun platformClientVersion(): String =
    (NSBundle.mainBundle.objectForInfoDictionaryKey("CFBundleShortVersionString") as? String)
        ?.takeIf { it.isNotBlank() }
        ?: "0.1.0"
