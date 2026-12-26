package dev.aura.mobile.security

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Log
import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.android.AndroidPushNotifications
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.TalkPreferences
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import java.io.File
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

internal class EncryptedPassphraseFileStore(
    private val file: File,
    private val encrypt: (ByteArray) -> ByteArray,
    private val decrypt: (ByteArray) -> ByteArray,
    private val randomBytes: (Int) -> ByteArray = { count -> PlatformCrypto.randomBytes(count) },
    private val writeAtomic: (File, ByteArray) -> Unit,
) {
    fun loadOrCreate(): ByteArray {
        if (file.exists()) {
            val decrypted = try {
                decrypt(file.readBytes())
            } catch (e: Exception) {
                throw SecureStorageUnavailableException("Encrypted database key could not be decrypted", e)
            }
            if (decrypted.size != 64) {
                throw SecureStorageUnavailableException("Encrypted database key has unexpected length")
            }
            return decrypted
        }
        val secretHex = HexCodec.encodeLower(randomBytes(32)).encodeToByteArray()
        writeAtomic(file, encrypt(secretHex))
        return secretHex
    }
}

class AndroidSecureCredentialStore(
    context: Context,
) : SecureCredentialStore {
    companion object {
        private const val LOG_TAG = "AuraSecureStore"
        private const val ANDROID_KEYSTORE = "AndroidKeyStore"
        private const val MASTER_KEY_ALIAS = "dev.aura.mobile.storage_aes_gcm"
        private const val CRED_FILE = "aura_device_state.enc"
        private const val DB_KEY_FILE = "aura_db_key.enc"
        private const val PUSH_DEDUPE_FILE = "aura_push_dedupe.enc"
        private const val GCM_IV_BYTES = 12
        private const val GCM_TAG_BITS = 128
    }

    private val appContext = context.applicationContext
    private val mutex = Mutex()
    private val passphraseFileStore = EncryptedPassphraseFileStore(
        file = File(appContext.filesDir, DB_KEY_FILE),
        encrypt = ::encryptBytes,
        decrypt = ::decryptBytes,
        writeAtomic = ::writeAtomic,
    )

    override suspend fun load(): PairedDeviceState? = mutex.withLock {
        withContext(Dispatchers.IO) {
            val file = File(appContext.filesDir, CRED_FILE)
            if (!file.exists()) return@withContext null
            runCatching {
                val plain = decryptBytes(file.readBytes())
                AuraWireJson.decodeFromString<PairedDeviceState>(plain.decodeToString())
            }.getOrNull()
        }
    }

    override suspend fun save(state: PairedDeviceState) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val raw = AuraWireJson.encodeToString(PairedDeviceState.serializer(), state).encodeToByteArray()
            writeAtomic(File(appContext.filesDir, CRED_FILE), encryptBytes(raw))
        }
    }

    override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val current = loadUnlocked() ?: return@withContext
            val updated = current.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
            val raw = AuraWireJson.encodeToString(PairedDeviceState.serializer(), updated).encodeToByteArray()
            writeAtomic(File(appContext.filesDir, CRED_FILE), encryptBytes(raw))
        }
    }

    override suspend fun updatePreferences(
        appLockEnabled: Boolean?,
        palette: AuraPalette?,
        themeMode: AuraThemeMode?,
    ) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val current = loadUnlocked() ?: return@withContext
            val updated = current.copy(
                appLockEnabled = appLockEnabled ?: current.appLockEnabled,
                palette = palette ?: current.palette,
                themeMode = themeMode ?: current.themeMode,
            )
            val raw = AuraWireJson.encodeToString(PairedDeviceState.serializer(), updated).encodeToByteArray()
            writeAtomic(File(appContext.filesDir, CRED_FILE), encryptBytes(raw))
        }
    }

    override suspend fun updateTalkPreferences(preferences: TalkPreferences) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val current = loadUnlocked() ?: return@withContext
            val updated = current.copy(talkPreferences = preferences)
            val raw = AuraWireJson.encodeToString(PairedDeviceState.serializer(), updated).encodeToByteArray()
            writeAtomic(File(appContext.filesDir, CRED_FILE), encryptBytes(raw))
        }
    }

    fun loadPushDedupeIds(): List<String> {
        val file = File(appContext.filesDir, PUSH_DEDUPE_FILE)
        if (!file.exists()) return emptyList()
        return runCatching {
            val plain = decryptBytes(file.readBytes()).decodeToString()
            plain.lineSequence().map { it.trim() }.filter { it.isNotEmpty() }.toList()
        }.getOrDefault(emptyList())
    }

    fun savePushDedupeIds(ids: List<String>) {
        runCatching {
            val raw = ids.joinToString("\n").encodeToByteArray()
            writeAtomic(File(appContext.filesDir, PUSH_DEDUPE_FILE), encryptBytes(raw))
        }
    }

    override suspend fun wipeAll() = mutex.withLock {
        withContext(Dispatchers.IO) {
            File(appContext.filesDir, CRED_FILE).delete()
            File(appContext.filesDir, DB_KEY_FILE).delete()
            File(appContext.filesDir, PUSH_DEDUPE_FILE).delete()
            AndroidPushNotifications.resetDeduper()
            Unit
        }
    }

    suspend fun loadOrCreateDatabasePassphrase(): ByteArray = mutex.withLock {
        withContext(Dispatchers.IO) {
            try {
                passphraseFileStore.loadOrCreate()
            } catch (e: SecureStorageUnavailableException) {
                Log.e(LOG_TAG, "Refusing to overwrite existing database key after KeyStore decryption error", e)
                throw e
            }
        }
    }

    private fun loadUnlocked(): PairedDeviceState? {
        val file = File(appContext.filesDir, CRED_FILE)
        if (!file.exists()) return null
        return runCatching {
            val plain = decryptBytes(file.readBytes())
            AuraWireJson.decodeFromString<PairedDeviceState>(plain.decodeToString())
        }.getOrNull()
    }

    private fun getOrCreateMasterKey(): SecretKey {
        val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
        val existing = ks.getKey(MASTER_KEY_ALIAS, null) as? SecretKey
        if (existing != null) return existing
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, ANDROID_KEYSTORE)
        val spec = KeyGenParameterSpec.Builder(
            MASTER_KEY_ALIAS,
            KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT,
        )
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setKeySize(256)
            .build()
        gen.init(spec)
        return gen.generateKey()
    }

    private fun encryptBytes(plain: ByteArray): ByteArray {
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, getOrCreateMasterKey())
        val iv = cipher.iv
        val ciphertext = cipher.doFinal(plain)
        return ByteArray(iv.size + ciphertext.size).also { out ->
            iv.copyInto(out, 0)
            ciphertext.copyInto(out, iv.size)
        }
    }

    private fun decryptBytes(blob: ByteArray): ByteArray {
        require(blob.size > GCM_IV_BYTES) { "encrypted payload truncated" }
        val iv = blob.copyOfRange(0, GCM_IV_BYTES)
        val ciphertext = blob.copyOfRange(GCM_IV_BYTES, blob.size)
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.DECRYPT_MODE, getOrCreateMasterKey(), GCMParameterSpec(GCM_TAG_BITS, iv))
        return cipher.doFinal(ciphertext)
    }

    private fun writeAtomic(target: File, data: ByteArray) {
        val tmp = File(target.parentFile, "${target.name}.tmp")
        tmp.writeBytes(data)
        tmp.setReadable(false, false)
        tmp.setReadable(true, true)
        tmp.setWritable(false, false)
        tmp.setWritable(true, true)
        if (!tmp.renameTo(target)) {
            target.writeBytes(data)
            tmp.delete()
        }
    }
}
