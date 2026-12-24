package dev.aura.mobile.network

import dev.aura.mobile.BuildConfig

internal actual fun platformClientName(): String = "android"

internal actual fun platformClientVersion(): String = BuildConfig.VERSION_NAME
