package dev.aura.mobile.security

enum class BiometricPromptApiMode {
    API_30_PLUS_AUTHENTICATORS,
    LEGACY_DEVICE_CREDENTIAL_ALLOWED,
}

object AppLockPolicy {
    const val DEFAULT_BACKGROUND_GRACE_MS: Long = 30_000L

    fun selectPromptMode(sdkInt: Int): BiometricPromptApiMode =
        if (sdkInt >= 30) {
            BiometricPromptApiMode.API_30_PLUS_AUTHENTICATORS
        } else {
            BiometricPromptApiMode.LEGACY_DEVICE_CREDENTIAL_ALLOWED
        }

    fun shouldRelockOnForeground(
        appLockEnabled: Boolean,
        lastBackgroundedAtMs: Long?,
        nowMs: Long,
        graceMs: Long = DEFAULT_BACKGROUND_GRACE_MS,
    ): Boolean {
        if (!appLockEnabled || lastBackgroundedAtMs == null) return false
        return (nowMs - lastBackgroundedAtMs) >= graceMs
    }

    fun shouldAutoPromptBiometric(
        appLocked: Boolean,
        promptedForCurrentLock: Boolean,
    ): Boolean = appLocked && !promptedForCurrentLock
}

class AppLockAutoPromptGate {
    private var promptedForCurrentLock: Boolean = false

    fun onLockStateChanged(appLocked: Boolean): Boolean {
        if (!appLocked) {
            promptedForCurrentLock = false
            return false
        }
        if (!AppLockPolicy.shouldAutoPromptBiometric(appLocked = true, promptedForCurrentLock = promptedForCurrentLock)) {
            return false
        }
        promptedForCurrentLock = true
        return true
    }
}

object UnifiedPushValidator {
    fun isAuthorizedBroadcast(
        registeredDistributor: String?,
        registeredToken: String?,
        senderPackage: String?,
        intentToken: String?,
    ): Boolean {
        val expectedDistributor = registeredDistributor?.trim().orEmpty()
        val expectedToken = registeredToken?.trim().orEmpty()
        if (expectedDistributor.isEmpty() || expectedToken.isEmpty()) return false
        val actualToken = intentToken?.trim().orEmpty()
        if (actualToken.isEmpty() || !constantTimeEquals(expectedToken, actualToken)) return false
        if (senderPackage != null && senderPackage.trim() != expectedDistributor) return false
        return true
    }

    private fun constantTimeEquals(a: String, b: String): Boolean {
        val aBytes = a.encodeToByteArray()
        val bBytes = b.encodeToByteArray()
        if (aBytes.size != bBytes.size) return false
        var diff = 0
        for (i in aBytes.indices) {
            diff = diff or (aBytes[i].toInt() xor bBytes[i].toInt())
        }
        return diff == 0
    }
}
