package dev.aura.mobile.relay

expect fun isRelayCryptoSupported(): Boolean

expect class PlatformLock() {
    fun <T> withLock(block: () -> T): T
}

class RelayUnavailableOnPlatformException(
    message: String = "Encrypted Relay is not yet available on this platform. Use a direct HTTPS server URL to connect.",
) : IllegalStateException(message)

class RelayDaemonOfflineException(
    message: String = "Your Aura computer appears offline or asleep. Wake it up and try again.",
) : Exception(message)

class RelayProtocolException(
    message: String,
    cause: Throwable? = null,
) : Exception(message, cause)

enum class ActiveTransportMode {
    DIRECT_HTTPS,
    ENCRYPTED_RELAY_E2EE,
    OFFLINE,
}
