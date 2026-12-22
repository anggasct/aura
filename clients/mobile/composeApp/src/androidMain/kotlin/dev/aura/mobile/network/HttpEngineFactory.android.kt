package dev.aura.mobile.network

import io.ktor.client.engine.HttpClientEngine
import io.ktor.client.engine.okhttp.OkHttp
import java.util.concurrent.TimeUnit

actual fun createPlatformHttpEngine(): HttpClientEngine = OkHttp.create {
    config {
        pingInterval(AuraApiClient.WS_PING_INTERVAL_SECONDS, TimeUnit.SECONDS)
        connectTimeout(AuraApiClient.HTTP_CONNECT_TIMEOUT_MS, TimeUnit.MILLISECONDS)
        readTimeout(AuraApiClient.HTTP_SOCKET_TIMEOUT_MS, TimeUnit.MILLISECONDS)
        writeTimeout(AuraApiClient.HTTP_SOCKET_TIMEOUT_MS, TimeUnit.MILLISECONDS)
    }
}
