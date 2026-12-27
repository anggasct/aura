package dev.aura.mobile.crypto

import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.EncryptedPushPayload
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

data class WebPushKeyMaterial(
    val publicKeyB64Url: String,
    val privateKeyB64Url: String,
    val authSecretB64Url: String,
)

object WebPushCrypto {
    const val AUTH_SECRET_BYTES = 16
    const val P256_PUBLIC_KEY_BYTES = 65
    const val P256_PRIVATE_KEY_BYTES = 32
    const val SALT_BYTES = 16
    const val HEADER_BASE_BYTES = 21
    const val HEADER_TOTAL_BYTES = HEADER_BASE_BYTES + P256_PUBLIC_KEY_BYTES
    const val AEAD_TAG_BYTES = 16
    const val MIN_RECORD_SIZE = 18L
    const val DEFAULT_RECORD_SIZE = 4096L
    const val MAX_CIPHERTEXT_BYTES = 2048
    const val MAX_CIPHERTEXT_B64_LEN = 2732
    const val PAYLOAD_VERSION = 1

    private val WEB_PUSH_INFO_PREFIX = "WebPush: info\u0000".encodeToByteArray()
    private val AES128GCM_CEK_INFO = "Content-Encoding: aes128gcm\u0000".encodeToByteArray()
    private val AES128GCM_NONCE_INFO = "Content-Encoding: nonce\u0000".encodeToByteArray()

    fun generateKeyMaterial(): WebPushKeyMaterial {
        val (pub65, priv32) = PlatformCrypto.p256GenerateKeyPair()
        val auth16 = PlatformCrypto.randomBytes(AUTH_SECRET_BYTES)
        return WebPushKeyMaterial(
            publicKeyB64Url = PlatformCrypto.base64UrlEncode(pub65),
            privateKeyB64Url = PlatformCrypto.base64UrlEncode(priv32),
            authSecretB64Url = PlatformCrypto.base64UrlEncode(auth16),
        )
    }

    fun isValidKeyMaterial(publicKeyB64Url: String?, privateKeyB64Url: String?, authSecretB64Url: String?): Boolean {
        if (publicKeyB64Url.isNullOrBlank() || privateKeyB64Url.isNullOrBlank() || authSecretB64Url.isNullOrBlank()) {
            return false
        }
        return runCatching {
            val priv = PlatformCrypto.base64UrlDecode(privateKeyB64Url)
            val pub = PlatformCrypto.base64UrlDecode(publicKeyB64Url)
            val auth = PlatformCrypto.base64UrlDecode(authSecretB64Url)
            priv.size == P256_PRIVATE_KEY_BYTES &&
                pub.size == P256_PUBLIC_KEY_BYTES &&
                pub[0] == 0x04.toByte() &&
                auth.size == AUTH_SECRET_BYTES &&
                PlatformCrypto.p256PublicKeyFromPrivate(priv).contentEquals(pub)
        }.getOrDefault(false)
    }

    fun decodeGatewayBody(encoded: String): ByteArray? {
        if (encoded.isEmpty() || encoded.length > MAX_CIPHERTEXT_B64_LEN) return null
        for (ch in encoded) {
            val ok = (ch in 'A'..'Z') || (ch in 'a'..'z') || (ch in '0'..'9') || ch == '-' || ch == '_'
            if (!ok) return null
        }
        if (encoded.length % 4 == 1) return null
        val decoded = runCatching { PlatformCrypto.base64UrlDecode(encoded) }.getOrNull() ?: return null
        if (decoded.isEmpty() || decoded.size > MAX_CIPHERTEXT_BYTES) return null
        if (PlatformCrypto.base64UrlEncode(decoded) != encoded) return null
        return decoded
    }

    fun decrypt(
        uaPrivateKey32: ByteArray,
        authSecret16: ByteArray,
        ciphertext: ByteArray,
    ): ByteArray? {
        if (uaPrivateKey32.size != P256_PRIVATE_KEY_BYTES || authSecret16.size != AUTH_SECRET_BYTES) {
            return null
        }
        if (ciphertext.size < HEADER_TOTAL_BYTES + 1 + AEAD_TAG_BYTES) {
            return null
        }
        val salt = ciphertext.copyOfRange(0, SALT_BYTES)
        val recordSize = readUInt32BE(ciphertext, SALT_BYTES)
        if (recordSize < MIN_RECORD_SIZE || recordSize > Int.MAX_VALUE.toLong()) {
            return null
        }
        val idLen = ciphertext[SALT_BYTES + 4].toInt() and 0xFF
        if (idLen != P256_PUBLIC_KEY_BYTES) {
            return null
        }
        val asPubBytes = ciphertext.copyOfRange(HEADER_BASE_BYTES, HEADER_TOTAL_BYTES)
        if (asPubBytes[0] != 0x04.toByte()) {
            return null
        }
        val uaPubBytes = runCatching { PlatformCrypto.p256PublicKeyFromPrivate(uaPrivateKey32) }.getOrNull()
            ?: return null
        val ecdhSecret = runCatching { PlatformCrypto.p256KeyAgreement(uaPrivateKey32, asPubBytes) }.getOrNull()
            ?: return null

        val (cek, baseNonce) = deriveContentKeys(
            ecdhSecret = ecdhSecret,
            authSecret = authSecret16,
            uaPubBytes = uaPubBytes,
            asPubBytes = asPubBytes,
            salt = salt,
        )

        val body = ciphertext.copyOfRange(HEADER_TOTAL_BYTES, ciphertext.size)
        if (body.isEmpty()) return null

        val rs = recordSize.toInt()
        val chunks = mutableListOf<ByteArray>()
        var totalLen = 0
        var offset = 0
        var seq = 0uL
        var sawFinal = false

        while (offset < body.size) {
            if (sawFinal) return null
            val end = offset + minOf(rs, body.size - offset)
            val isLastChunk = end == body.size
            val chunk = body.copyOfRange(offset, end)
            if (chunk.size < 1 + AEAD_TAG_BYTES) return null

            val nonce = xorRecordNonce(baseNonce, seq)
            val decrypted = PlatformCrypto.aes128GcmOpen(cek, nonce, chunk) ?: return null

            var delimIdx = decrypted.size - 1
            while (delimIdx >= 0 && decrypted[delimIdx] == 0x00.toByte()) {
                delimIdx--
            }
            if (delimIdx < 0) return null

            val delim = decrypted[delimIdx].toInt() and 0xFF
            if (isLastChunk) {
                if (delim != 0x02) return null
                sawFinal = true
            } else {
                if (delim != 0x01 || chunk.size != rs) return null
            }

            if (delimIdx > 0) {
                val slice = decrypted.copyOfRange(0, delimIdx)
                chunks.add(slice)
                totalLen += slice.size
            }
            offset = end
            seq++
        }
        if (!sawFinal) return null

        val out = ByteArray(totalLen)
        var pos = 0
        for (slice in chunks) {
            slice.copyInto(out, pos)
            pos += slice.size
        }
        return out
    }

    fun decryptPayload(
        uaPrivateKeyB64Url: String,
        authSecretB64Url: String,
        ciphertext: ByteArray,
    ): EncryptedPushPayload? {
        val priv = runCatching { PlatformCrypto.base64UrlDecode(uaPrivateKeyB64Url) }.getOrNull() ?: return null
        val auth = runCatching { PlatformCrypto.base64UrlDecode(authSecretB64Url) }.getOrNull() ?: return null
        val plain = decrypt(priv, auth, ciphertext) ?: return null
        return parseDecryptedPayload(plain)
    }

    fun decryptGatewayPayload(
        uaPrivateKeyB64Url: String,
        authSecretB64Url: String,
        encodedBody: String,
    ): EncryptedPushPayload? {
        val ciphertext = decodeGatewayBody(encodedBody) ?: return null
        return decryptPayload(uaPrivateKeyB64Url, authSecretB64Url, ciphertext)
    }

    fun parseDecryptedPayload(plaintext: ByteArray): EncryptedPushPayload? {
        val text = runCatching { plaintext.decodeToString(throwOnInvalidSequence = true) }.getOrNull()
            ?: return null
        val parsed = runCatching {
            AuraWireJson.decodeFromString(EncryptedPushPayload.serializer(), text)
        }.getOrNull() ?: return null
        if (parsed.v != PAYLOAD_VERSION) return null
        if (parsed.deliveryId.isBlank() || parsed.event.isBlank()) return null
        return parsed
    }

    internal fun encryptDeterministicForTest(
        uaPublicKey65: ByteArray,
        authSecret16: ByteArray,
        plaintext: ByteArray,
        asPrivateKey32: ByteArray,
        salt16: ByteArray,
        recordSize: Long = DEFAULT_RECORD_SIZE,
    ): ByteArray {
        require(uaPublicKey65.size == P256_PUBLIC_KEY_BYTES && uaPublicKey65[0] == 0x04.toByte())
        require(authSecret16.size == AUTH_SECRET_BYTES)
        require(asPrivateKey32.size == P256_PRIVATE_KEY_BYTES)
        require(salt16.size == SALT_BYTES)
        require(recordSize in MIN_RECORD_SIZE..Int.MAX_VALUE.toLong())

        val asPubBytes = PlatformCrypto.p256PublicKeyFromPrivate(asPrivateKey32)
        val ecdhSecret = PlatformCrypto.p256KeyAgreement(asPrivateKey32, uaPublicKey65)
        val (cek, baseNonce) = deriveContentKeys(
            ecdhSecret = ecdhSecret,
            authSecret = authSecret16,
            uaPubBytes = uaPublicKey65,
            asPubBytes = asPubBytes,
            salt = salt16,
        )

        val out = mutableListOf<ByteArray>()
        val header = ByteArray(HEADER_TOTAL_BYTES)
        salt16.copyInto(header, 0)
        header[16] = ((recordSize ushr 24) and 0xFFL).toByte()
        header[17] = ((recordSize ushr 16) and 0xFFL).toByte()
        header[18] = ((recordSize ushr 8) and 0xFFL).toByte()
        header[19] = (recordSize and 0xFFL).toByte()
        header[20] = P256_PUBLIC_KEY_BYTES.toByte()
        asPubBytes.copyInto(header, HEADER_BASE_BYTES)
        out.add(header)

        val maxChunk = recordSize.toInt() - 1 - AEAD_TAG_BYTES
        if (plaintext.isEmpty()) {
            val nonce = xorRecordNonce(baseNonce, 0uL)
            out.add(PlatformCrypto.aes128GcmSeal(cek, nonce, byteArrayOf(0x02)))
        } else {
            var offset = 0
            var seq = 0uL
            while (offset < plaintext.size) {
                val end = offset + minOf(maxChunk, plaintext.size - offset)
                val isLast = end == plaintext.size
                val recPlain = ByteArray((end - offset) + 1)
                plaintext.copyInto(recPlain, 0, offset, end)
                recPlain[recPlain.size - 1] = if (isLast) 0x02 else 0x01
                val nonce = xorRecordNonce(baseNonce, seq)
                out.add(PlatformCrypto.aes128GcmSeal(cek, nonce, recPlain))
                offset = end
                seq++
            }
        }

        val total = out.sumOf { it.size }
        val result = ByteArray(total)
        var pos = 0
        for (part in out) {
            part.copyInto(result, pos)
            pos += part.size
        }
        return result
    }

    private fun deriveContentKeys(
        ecdhSecret: ByteArray,
        authSecret: ByteArray,
        uaPubBytes: ByteArray,
        asPubBytes: ByteArray,
        salt: ByteArray,
    ): Pair<ByteArray, ByteArray> {
        val keyInfo = ByteArray(WEB_PUSH_INFO_PREFIX.size + uaPubBytes.size + asPubBytes.size)
        WEB_PUSH_INFO_PREFIX.copyInto(keyInfo, 0)
        uaPubBytes.copyInto(keyInfo, WEB_PUSH_INFO_PREFIX.size)
        asPubBytes.copyInto(keyInfo, WEB_PUSH_INFO_PREFIX.size + uaPubBytes.size)

        val ikm = PlatformCrypto.hkdfSha256(
            ikm = ecdhSecret,
            salt = authSecret,
            info = keyInfo,
            length = 32,
        )
        val cek = PlatformCrypto.hkdfSha256(
            ikm = ikm,
            salt = salt,
            info = AES128GCM_CEK_INFO,
            length = 16,
        )
        val nonce = PlatformCrypto.hkdfSha256(
            ikm = ikm,
            salt = salt,
            info = AES128GCM_NONCE_INFO,
            length = 12,
        )
        return cek to nonce
    }

    private fun xorRecordNonce(baseNonce: ByteArray, seq: ULong): ByteArray {
        val out = baseNonce.copyOf()
        for (i in 0 until 8) {
            val shift = (7 - i) * 8
            val seqByte = ((seq shr shift) and 0xFFuL).toInt()
            out[4 + i] = ((out[4 + i].toInt() and 0xFF) xor seqByte).toByte()
        }
        return out
    }

    private fun readUInt32BE(buf: ByteArray, offset: Int): Long =
        ((buf[offset].toLong() and 0xFFL) shl 24) or
            ((buf[offset + 1].toLong() and 0xFFL) shl 16) or
            ((buf[offset + 2].toLong() and 0xFFL) shl 8) or
            (buf[offset + 3].toLong() and 0xFFL)
}

class PushDeliveryDeduper(
    private val capacity: Int = DEFAULT_CAPACITY,
    private val loadPersisted: () -> List<String> = { emptyList() },
    private val savePersisted: (List<String>) -> Unit = {},
) {
    companion object {
        const val DEFAULT_CAPACITY = 200
    }

    private val mutex = Mutex()
    private val ring = ArrayDeque<String>()
    private val index = HashSet<String>()
    private var loaded = false

    private fun ensureLoadedLocked() {
        if (loaded) return
        loaded = true
        val existing = runCatching { loadPersisted() }.getOrDefault(emptyList())
        for (id in existing) {
            val clean = id.trim()
            if (clean.isEmpty() || clean in index) continue
            ring.addLast(clean)
            index.add(clean)
            while (ring.size > capacity) {
                val evicted = ring.removeFirst()
                index.remove(evicted)
            }
        }
    }

    suspend fun markIfNew(deliveryId: String): Boolean = mutex.withLock {
        val clean = deliveryId.trim()
        if (clean.isEmpty()) return false
        ensureLoadedLocked()
        if (clean in index) return false
        ring.addLast(clean)
        index.add(clean)
        while (ring.size > capacity) {
            val evicted = ring.removeFirst()
            index.remove(evicted)
        }
        runCatching { savePersisted(ring.toList()) }
        true
    }

    suspend fun contains(deliveryId: String): Boolean = mutex.withLock {
        val clean = deliveryId.trim()
        if (clean.isEmpty()) return false
        ensureLoadedLocked()
        clean in index
    }

    suspend fun remove(deliveryId: String) = mutex.withLock {
        val clean = deliveryId.trim()
        if (clean.isEmpty()) return@withLock
        ensureLoadedLocked()
        if (index.remove(clean)) {
            ring.remove(clean)
            runCatching { savePersisted(ring.toList()) }
        }
    }

    suspend fun clear() = mutex.withLock {
        loaded = true
        ring.clear()
        index.clear()
        runCatching { savePersisted(emptyList()) }
    }

    suspend fun size(): Int = mutex.withLock {
        ensureLoadedLocked()
        ring.size
    }
}
