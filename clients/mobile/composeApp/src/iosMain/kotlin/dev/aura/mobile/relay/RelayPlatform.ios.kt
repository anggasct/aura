package dev.aura.mobile.relay

import platform.Foundation.NSLock

actual fun isRelayCryptoSupported(): Boolean = false

actual class PlatformLock actual constructor() {
    private val lock = NSLock()

    actual fun <T> withLock(block: () -> T): T {
        lock.lock()
        return try {
            block()
        } finally {
            lock.unlock()
        }
    }
}
