package dev.aura.mobile.network

import io.ktor.client.engine.HttpClientEngine
import io.ktor.client.engine.darwin.Darwin

actual fun createPlatformHttpEngine(): HttpClientEngine = Darwin.create {
    configureSession {
        timeoutIntervalForRequest = AuraApiClient.HTTP_REQUEST_TIMEOUT_MS / 1_000.0
    }
}
