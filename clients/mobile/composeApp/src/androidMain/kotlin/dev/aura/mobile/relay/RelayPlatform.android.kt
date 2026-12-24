package dev.aura.mobile.relay

import java.util.concurrent.locks.ReentrantLock

actual fun isRelayCryptoSupported(): Boolean = true

actual class PlatformLock actual constructor() {
    private val lock = ReentrantLock()

    actual fun <T> withLock(block: () -> T): T {
        lock.lock()
        return try {
            block()
        } finally {
            lock.unlock()
        }
    }
}
