package dev.aura.mobile.security

import dev.aura.mobile.protocol.TalkPreferences
import kotlinx.serialization.Serializable

data class DevicePublicKey(
    val algorithm: String,
    val publicKeyB64: String,
)

data class UnlockSignature(
    val sigFormat: String,
    val signatureB64: String,
)

class BiometricCancelledException(message: String) : Exception(message)

class SecureStorageUnavailableException(message: String, cause: Throwable? = null) : Exception(message, cause)

interface HardwareKeyStore {
    suspend fun ensureUnlockKeyPair(): DevicePublicKey
    suspend fun signApprovalUnlock(
        canonicalMessage: ByteArray,
        promptTitle: String,
        promptSubtitle: String,
    ): UnlockSignature
    suspend fun deleteUnlockKey()
}

@Serializable
enum class AuraPalette {
    MONOCHROME,
    STONE,
    PINE,
}

@Serializable
enum class AuraThemeMode {
    SYSTEM,
    DARK,
    LIGHT,
}

@Serializable
data class PairedDeviceState(
    val baseUrl: String,
    val serverFingerprint: String,
    val deviceId: String,
    val credential: String,
    val deviceName: String,
    val publicKeyAlg: String,
    val hubEpoch: String = "",
    val lastWsSeq: Long = 0,
    val appLockEnabled: Boolean = false,
    val pushProvider: String? = null,
    val pushTarget: String? = null,
    val pushP256PubKeyB64Url: String? = null,
    val pushP256PrivKeyB64Url: String? = null,
    val pushAuthSecretB64Url: String? = null,
    val pushConsentGiven: Boolean = false,
    val pushRegisteredAtMs: Long = 0L,
    val unifiedPushDistributor: String? = null,
    val unifiedPushDistributorName: String? = null,
    val palette: AuraPalette = AuraPalette.MONOCHROME,
    val themeMode: AuraThemeMode = AuraThemeMode.SYSTEM,
    val talkPreferences: TalkPreferences = TalkPreferences(),
    val serverPublicKeyB64: String? = null,
    val capabilities: List<String> = emptyList(),
    val defaultDeliveryMode: String = "queue",
    val relayUrl: String? = null,
    val relayRouteId: String? = null,
    val relayStaticPubKeyB64: String? = null,
    val serverName: String? = null,
)

interface SecureCredentialStore {
    suspend fun load(): PairedDeviceState?
    suspend fun save(state: PairedDeviceState)
    suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long)
    suspend fun updatePreferences(
        appLockEnabled: Boolean? = null,
        palette: AuraPalette? = null,
        themeMode: AuraThemeMode? = null,
    )
    suspend fun updateTalkPreferences(preferences: TalkPreferences) {
        val current = load() ?: return
        save(current.copy(talkPreferences = preferences))
    }
    suspend fun updateDefaultDeliveryMode(mode: String) {
        val current = load() ?: return
        val normalized = when (mode.trim().lowercase()) {
            "steer", "queue", "interrupt" -> mode.trim().lowercase()
            else -> "queue"
        }
        save(current.copy(defaultDeliveryMode = normalized))
    }
    suspend fun wipeAll()
}
