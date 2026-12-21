package dev.aura.mobile.mesh

import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

const val MESH_ENVELOPE_VERSION_V1 = "mesh-envelope.v1"
const val MESH_PAD_BUCKET_BYTES = 4096
const val MESH_MAX_FRAME_BYTES = 1024 * 1024
const val MESH_KEM_ALG_X25519 = "x25519"
const val MESH_CRYPTO_SUITE_X25519_AES256GCM = "x25519-hkdf-sha256-aes256gcm"

@Serializable
data class MeshWrappedEpochKey(
    @SerialName("kem_alg") val kemAlg: String = MESH_KEM_ALG_X25519,
    @SerialName("kem_ephemeral_pub_b64") val kemEphemeralPubB64: String,
    @SerialName("kdf_salt_b64") val kdfSaltB64: String,
    @SerialName("wrap_nonce_b64") val wrapNonceB64: String,
    @SerialName("ciphertext_b64") val ciphertextB64: String,
)

@Serializable
data class MeshEnvelope(
    val version: String = MESH_ENVELOPE_VERSION_V1,
    @SerialName("relay_group_id") val relayGroupId: String,
    @SerialName("sender_node_id") val senderNodeId: String,
    @SerialName("key_epoch") val keyEpoch: Long,
    @SerialName("sender_seq") val senderSeq: Long,
    @SerialName("nonce_b64") val nonceB64: String,
    @SerialName("ciphertext_b64") val ciphertextB64: String,
)

class MeshCryptoException(val code: String, message: String) : IllegalArgumentException(message)

interface MeshCryptoSuite {
    val kemAlgorithm: String
    val cryptoSuiteName: String
    fun wrapEpochKey(recipientPub: ByteArray, epochKey: ByteArray, aad: ByteArray): MeshWrappedEpochKey
    fun unwrapEpochKey(recipientPriv: ByteArray, wrapped: MeshWrappedEpochKey, aad: ByteArray): ByteArray
}

object X25519MeshCryptoSuite : MeshCryptoSuite {
    private val EPOCH_WRAP_INFO = "aura-mesh-epoch-wrap-v1".encodeToByteArray()

    override val kemAlgorithm: String = MESH_KEM_ALG_X25519
    override val cryptoSuiteName: String = MESH_CRYPTO_SUITE_X25519_AES256GCM

    override fun wrapEpochKey(
        recipientPub: ByteArray,
        epochKey: ByteArray,
        aad: ByteArray,
    ): MeshWrappedEpochKey {
        if (recipientPub.size != 32 || epochKey.size != 32) {
            throw MeshCryptoException("mesh_crypto_failed", "invalid X25519 public key or epoch key size")
        }
        val (ephPub, ephPriv) = PlatformCrypto.x25519GenerateKeyPair()
        val shared = PlatformCrypto.x25519KeyAgreement(ephPriv, recipientPub)
        val salt = PlatformCrypto.randomBytes(32)
        val kek = PlatformCrypto.hkdfSha256(shared, salt, EPOCH_WRAP_INFO, 32)
        val nonce = PlatformCrypto.randomBytes(12)
        val fullAad = aad + ephPub
        val sealed = PlatformCrypto.aes256GcmSeal(kek, nonce, epochKey, fullAad)
        return MeshWrappedEpochKey(
            kemAlg = MESH_KEM_ALG_X25519,
            kemEphemeralPubB64 = PlatformCrypto.base64Encode(ephPub),
            kdfSaltB64 = PlatformCrypto.base64Encode(salt),
            wrapNonceB64 = PlatformCrypto.base64Encode(nonce),
            ciphertextB64 = PlatformCrypto.base64Encode(sealed),
        )
    }

    override fun unwrapEpochKey(
        recipientPriv: ByteArray,
        wrapped: MeshWrappedEpochKey,
        aad: ByteArray,
    ): ByteArray {
        if (wrapped.kemAlg != MESH_KEM_ALG_X25519) {
            throw MeshCryptoException("mesh_unsupported_suite", "unsupported KEM algorithm: ${wrapped.kemAlg}")
        }
        if (recipientPriv.size != 32) {
            throw MeshCryptoException("mesh_crypto_failed", "invalid X25519 private key size")
        }
        val ephPub = runCatching { PlatformCrypto.base64Decode(wrapped.kemEphemeralPubB64) }.getOrNull()
            ?: throw MeshCryptoException("mesh_verification_failed", "invalid ephemeral public key encoding")
        val salt = runCatching { PlatformCrypto.base64Decode(wrapped.kdfSaltB64) }.getOrNull()
            ?: throw MeshCryptoException("mesh_verification_failed", "invalid KDF salt encoding")
        val nonce = runCatching { PlatformCrypto.base64Decode(wrapped.wrapNonceB64) }.getOrNull()
            ?: throw MeshCryptoException("mesh_verification_failed", "invalid wrap nonce encoding")
        val ciphertext = runCatching { PlatformCrypto.base64Decode(wrapped.ciphertextB64) }.getOrNull()
            ?: throw MeshCryptoException("mesh_verification_failed", "invalid ciphertext encoding")
        if (ephPub.size != 32 || nonce.size != 12) {
            throw MeshCryptoException("mesh_verification_failed", "invalid wrapped key lengths")
        }
        val shared = runCatching { PlatformCrypto.x25519KeyAgreement(recipientPriv, ephPub) }.getOrNull()
            ?: throw MeshCryptoException("mesh_verification_failed", "X25519 key agreement failed")
        val kek = PlatformCrypto.hkdfSha256(shared, salt, EPOCH_WRAP_INFO, 32)
        val fullAad = aad + ephPub
        val plain = PlatformCrypto.aes256GcmOpen(kek, nonce, ciphertext, fullAad)
            ?: throw MeshCryptoException("mesh_verification_failed", "failed to unwrap epoch key")
        if (plain.size != 32) {
            throw MeshCryptoException("mesh_verification_failed", "unwrapped epoch key has invalid length")
        }
        return plain
    }
}

object AuraMeshCrypto {
    private val RELAY_GROUP_INFO = "aura-mesh-relay-group-v1".encodeToByteArray()
    private val RELAY_AUTH_INFO = "aura-mesh-relay-auth-v1".encodeToByteArray()
    private val EPOCH_WRAP_INFO = "aura-mesh-epoch-wrap-v1"
    private val BLOB_KEY_INFO = "aura-mesh-blob-v1".encodeToByteArray()

    private val suites: Map<String, MeshCryptoSuite> = mapOf(
        MESH_KEM_ALG_X25519 to X25519MeshCryptoSuite,
    )

    fun deriveRelayGroupId(groupRootSecret: ByteArray, ownerId: String): String {
        if (groupRootSecret.size < 16 || ownerId.isBlank()) {
            throw MeshCryptoException("invalid_argument", "group root secret (>=16 bytes) and owner_id required")
        }
        val derived = PlatformCrypto.hkdfSha256(groupRootSecret, ownerId.encodeToByteArray(), RELAY_GROUP_INFO, 32)
        return HexCodec.encodeLower(derived)
    }

    fun deriveRelayAuthKey(groupRootSecret: ByteArray, ownerId: String): ByteArray {
        if (groupRootSecret.size < 16 || ownerId.isBlank()) {
            throw MeshCryptoException("invalid_argument", "group root secret (>=16 bytes) and owner_id required")
        }
        return PlatformCrypto.hkdfSha256(groupRootSecret, ownerId.encodeToByteArray(), RELAY_AUTH_INFO, 32)
    }

    fun relayPullPath(
        relayGroupId: String,
        sinceRelaySeq: Long,
        limit: Int = 0,
    ): String {
        val base = "/v1/groups/$relayGroupId/frames?since=$sinceRelaySeq"
        return if (limit > 0) "$base&limit=$limit" else base
    }

    fun formatUtcRfc3339Nano(epochMs: Long): String {
        var totalSeconds = epochMs / 1000L
        var millis = (epochMs % 1000L).toInt()
        if (millis < 0) {
            millis += 1000
            totalSeconds -= 1L
        }
        var days = totalSeconds / 86_400L
        var remSeconds = totalSeconds % 86_400L
        if (remSeconds < 0L) {
            remSeconds += 86_400L
            days -= 1L
        }
        val hour = (remSeconds / 3_600L).toInt()
        val minute = ((remSeconds % 3_600L) / 60L).toInt()
        val second = (remSeconds % 60L).toInt()
        val z = days + 719_468L
        val era = (if (z >= 0L) z else z - 146_096L) / 146_097L
        val doe = z - era * 146_097L
        val yoe = (doe - doe / 1_460L + doe / 36_524L - doe / 146_096L) / 365L
        var year = (yoe + era * 400L).toInt()
        val doy = (doe - (365L * yoe + yoe / 4L - yoe / 100L)).toInt()
        val mp = (5 * doy + 2) / 153
        val day = doy - (153 * mp + 2) / 5 + 1
        val month = mp + if (mp < 10) 3 else -9
        if (month <= 2) year += 1
        val frac = if (millis == 0) {
            ""
        } else {
            "." + millis.toString().padStart(3, '0').trimEnd('0')
        }
        return "${year.toString().padStart(4, '0')}-${month.toString().padStart(2, '0')}-${day.toString().padStart(2, '0')}T" +
            "${hour.toString().padStart(2, '0')}:${minute.toString().padStart(2, '0')}:${second.toString().padStart(2, '0')}${frac}Z"
    }

    fun computeRelayRequestHmac(
        relayAuthKey: ByteArray,
        relayGroupId: String,
        method: String,
        path: String,
        timestamp: String,
        bodySha256: String,
    ): String {
        val input = lengthPrefixedBytes(relayGroupId, method.uppercase(), path, timestamp, bodySha256)
        return HexCodec.encodeLower(PlatformCrypto.hmacSha256(relayAuthKey, input))
    }

    fun verifyRelayRequestHmac(
        relayAuthKey: ByteArray,
        relayGroupId: String,
        method: String,
        path: String,
        timestamp: String,
        bodySha256: String,
        providedMac: String,
    ): Boolean {
        val expected = computeRelayRequestHmac(relayAuthKey, relayGroupId, method, path, timestamp, bodySha256)
        return constantTimeEquals(expected.encodeToByteArray(), providedMac.encodeToByteArray())
    }

    fun canonicalEpochWrapAad(
        ownerId: String,
        relayGroupId: String,
        recipientNodeId: String,
        epoch: Long,
    ): ByteArray = lengthPrefixedBytes(EPOCH_WRAP_INFO, ownerId, relayGroupId, recipientNodeId, epoch.toString())

    fun unwrapEpochKey(
        recipientPriv: ByteArray,
        wrapped: MeshWrappedEpochKey,
        aad: ByteArray,
    ): ByteArray {
        val suite = suites[wrapped.kemAlg]
            ?: throw MeshCryptoException("mesh_unsupported_suite", "unsupported KEM suite: ${wrapped.kemAlg}")
        return suite.unwrapEpochKey(recipientPriv, wrapped, aad)
    }

    fun padPayload(payload: ByteArray, bucketBytes: Int = MESH_PAD_BUCKET_BYTES): ByteArray {
        if (bucketBytes < 256) {
            throw MeshCryptoException("invalid_argument", "pad bucket bytes must be >= 256")
        }
        val rawLen = 4 + payload.size
        val paddedLen = ((rawLen + bucketBytes - 1) / bucketBytes) * bucketBytes
        if (paddedLen > MESH_MAX_FRAME_BYTES) {
            throw MeshCryptoException("mesh_frame_too_large", "padded frame exceeds max_frame_bytes")
        }
        val out = ByteArray(paddedLen)
        val n = payload.size
        out[0] = ((n ushr 24) and 0xFF).toByte()
        out[1] = ((n ushr 16) and 0xFF).toByte()
        out[2] = ((n ushr 8) and 0xFF).toByte()
        out[3] = (n and 0xFF).toByte()
        payload.copyInto(out, 4)
        return out
    }

    fun unpadPayload(framed: ByteArray): ByteArray {
        if (framed.size < 4) {
            throw MeshCryptoException("mesh_verification_failed", "padded payload too short")
        }
        val payloadLen = ((framed[0].toInt() and 0xFF) shl 24) or
            ((framed[1].toInt() and 0xFF) shl 16) or
            ((framed[2].toInt() and 0xFF) shl 8) or
            (framed[3].toInt() and 0xFF)
        if (payloadLen < 0 || 4 + payloadLen > framed.size) {
            throw MeshCryptoException("mesh_verification_failed", "invalid length prefix in padded payload")
        }
        var padOr = 0
        for (i in (4 + payloadLen) until framed.size) {
            padOr = padOr or (framed[i].toInt() and 0xFF)
        }
        if (padOr != 0) {
            throw MeshCryptoException("mesh_verification_failed", "non-zero padding byte detected")
        }
        return framed.copyOfRange(4, 4 + payloadLen)
    }

    fun buildEnvelopeAad(
        version: String,
        relayGroupId: String,
        senderNodeId: String,
        keyEpoch: Long,
        senderSeq: Long,
    ): ByteArray = lengthPrefixedBytes(version, relayGroupId, senderNodeId, keyEpoch.toString(), senderSeq.toString())

    fun sealEnvelope(
        epochKey: ByteArray,
        relayGroupId: String,
        senderNodeId: String,
        keyEpoch: Long,
        senderSeq: Long,
        plaintext: ByteArray,
        padBucketBytes: Int = MESH_PAD_BUCKET_BYTES,
    ): MeshEnvelope {
        if (epochKey.size != 32) {
            throw MeshCryptoException("mesh_crypto_failed", "invalid epoch key length")
        }
        if (relayGroupId.isBlank() || senderNodeId.isBlank() || keyEpoch < 1L || senderSeq < 1L) {
            throw MeshCryptoException("invalid_argument", "invalid envelope metadata")
        }
        val padded = padPayload(plaintext, padBucketBytes)
        val nonce = PlatformCrypto.randomBytes(12)
        val aad = buildEnvelopeAad(MESH_ENVELOPE_VERSION_V1, relayGroupId, senderNodeId, keyEpoch, senderSeq)
        val ct = PlatformCrypto.aes256GcmSeal(epochKey, nonce, padded, aad)
        if (ct.size > MESH_MAX_FRAME_BYTES) {
            throw MeshCryptoException("mesh_frame_too_large", "sealed ciphertext exceeds max_frame_bytes")
        }
        return MeshEnvelope(
            version = MESH_ENVELOPE_VERSION_V1,
            relayGroupId = relayGroupId,
            senderNodeId = senderNodeId,
            keyEpoch = keyEpoch,
            senderSeq = senderSeq,
            nonceB64 = PlatformCrypto.base64Encode(nonce),
            ciphertextB64 = PlatformCrypto.base64Encode(ct),
        )
    }

    fun openEnvelope(
        epochKey: ByteArray,
        expectedRelayGroupId: String,
        envelope: MeshEnvelope,
    ): ByteArray {
        if (envelope.version != MESH_ENVELOPE_VERSION_V1) {
            throw MeshCryptoException("mesh_verification_failed", "unsupported envelope version: ${envelope.version}")
        }
        if (expectedRelayGroupId.isNotEmpty() && envelope.relayGroupId != expectedRelayGroupId) {
            throw MeshCryptoException("mesh_verification_failed", "envelope relay_group_id mismatch")
        }
        if (epochKey.size != 32) {
            throw MeshCryptoException("mesh_crypto_failed", "invalid epoch key length")
        }
        val nonce = runCatching { PlatformCrypto.base64Decode(envelope.nonceB64) }.getOrNull()
            ?: throw MeshCryptoException("mesh_verification_failed", "invalid envelope nonce encoding")
        val ct = runCatching { PlatformCrypto.base64Decode(envelope.ciphertextB64) }.getOrNull()
            ?: throw MeshCryptoException("mesh_verification_failed", "invalid envelope ciphertext encoding")
        if (nonce.size != 12) {
            throw MeshCryptoException("mesh_verification_failed", "invalid envelope nonce length")
        }
        if (ct.size > MESH_MAX_FRAME_BYTES) {
            throw MeshCryptoException("mesh_frame_too_large", "envelope exceeds max_frame_bytes")
        }
        val aad = buildEnvelopeAad(
            envelope.version,
            envelope.relayGroupId,
            envelope.senderNodeId,
            envelope.keyEpoch,
            envelope.senderSeq,
        )
        val padded = PlatformCrypto.aes256GcmOpen(epochKey, nonce, ct, aad)
            ?: throw MeshCryptoException("mesh_verification_failed", "envelope AEAD authentication failed")
        return unpadPayload(padded)
    }

    fun deriveBlobKey(epochKey: ByteArray, blobSha256: String): ByteArray {
        if (epochKey.size != 32 || blobSha256.isBlank()) {
            throw MeshCryptoException("invalid_argument", "epoch key and blob_sha256 required")
        }
        return PlatformCrypto.hkdfSha256(epochKey, blobSha256.encodeToByteArray(), BLOB_KEY_INFO, 32)
    }

    fun lengthPrefixedBytes(vararg parts: String): ByteArray {
        val sb = StringBuilder()
        for (p in parts) {
            val utf8Len = p.encodeToByteArray().size
            sb.append(utf8Len).append(':').append(p).append('|')
        }
        return sb.toString().encodeToByteArray()
    }

    private fun constantTimeEquals(a: ByteArray, b: ByteArray): Boolean {
        if (a.size != b.size) return false
        var diff = 0
        for (i in a.indices) {
            diff = diff or (a[i].toInt() xor b[i].toInt())
        }
        return diff == 0
    }
}
