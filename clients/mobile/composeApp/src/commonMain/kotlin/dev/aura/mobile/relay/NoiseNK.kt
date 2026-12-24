package dev.aura.mobile.relay

import dev.aura.mobile.crypto.PlatformCrypto

object NoiseNKConstants {
    const val PROTOCOL_NAME = "Noise_NK_25519_AESGCM_SHA256"
    const val MSG1_VERSION: Byte = 0x01
    const val MSG1_LEN = 32 + 1 + 16
    const val MSG2_LEN = 32 + 16
    const val REKEY_THRESHOLD: Long = 1L shl 20
    const val MAX_REKEYS: Long = 1L shl 20
    const val KEY_SIZE = 32
    const val NONCE_SIZE = 12
    const val TAG_SIZE = 16

    internal val REKEY_NONCE_BYTES = byteArrayOf(
        0, 0, 0, 0,
        0xFF.toByte(), 0xFF.toByte(), 0xFF.toByte(), 0xFF.toByte(),
        0xFF.toByte(), 0xFF.toByte(), 0xFF.toByte(), 0xFF.toByte(),
    )
    internal val REKEY_ZERO_PLAIN = ByteArray(KEY_SIZE)
    internal val EMPTY_BYTES = ByteArray(0)
}

class NoiseCipherState internal constructor(initialKey: ByteArray? = null) {
    private val lock = PlatformLock()
    private val key = ByteArray(NoiseNKConstants.KEY_SIZE)
    private var hasKey: Boolean = false
    private var nonceCounter: Long = 0L
    private var rekeyCounter: Long = 0L
    private var closed: Boolean = false

    init {
        if (initialKey != null) {
            initKey(initialKey)
        }
    }

    internal fun initKey(newKey: ByteArray) = lock.withLock {
        require(newKey.size == NoiseNKConstants.KEY_SIZE) { "cipher state key must be 32 bytes" }
        newKey.copyInto(key)
        hasKey = true
        nonceCounter = 0L
        closed = false
    }

    internal fun encryptWithAd(ad: ByteArray, plaintext: ByteArray): ByteArray = lock.withLock {
        if (!hasKey) {
            return@withLock plaintext.copyOf()
        }
        val nonce = buildNonce(nonceCounter)
        val out = PlatformCrypto.aes256GcmSeal(key, nonce, plaintext, ad)
        nonceCounter++
        out
    }

    internal fun decryptWithAd(ad: ByteArray, ciphertext: ByteArray): ByteArray = lock.withLock {
        if (!hasKey) {
            return@withLock ciphertext.copyOf()
        }
        val nonce = buildNonce(nonceCounter)
        val out = PlatformCrypto.aes256GcmOpen(key, nonce, ciphertext, ad)
            ?: throw RelayProtocolException("noise aead decryption failed")
        nonceCounter++
        out
    }

    fun encrypt(plaintext: ByteArray): ByteArray = lock.withLock {
        if (closed || !hasKey) {
            throw RelayProtocolException("cipher state is closed")
        }
        if (nonceCounter == NoiseNKConstants.REKEY_THRESHOLD) {
            rekeyLocked()
        }
        if (nonceCounter > NoiseNKConstants.REKEY_THRESHOLD || nonceCounter < 0L) {
            zeroLocked()
            throw RelayProtocolException("noise cipher nonce exhausted")
        }
        val nonce = buildNonce(nonceCounter)
        val ct = PlatformCrypto.aes256GcmSeal(key, nonce, plaintext, NoiseNKConstants.EMPTY_BYTES)
        nonceCounter++
        if (nonceCounter == NoiseNKConstants.REKEY_THRESHOLD) {
            rekeyLocked()
        }
        ct
    }

    fun decrypt(ciphertext: ByteArray): ByteArray = lock.withLock {
        if (closed || !hasKey) {
            throw RelayProtocolException("cipher state is closed")
        }
        if (nonceCounter == NoiseNKConstants.REKEY_THRESHOLD) {
            rekeyLocked()
        }
        if (nonceCounter > NoiseNKConstants.REKEY_THRESHOLD || nonceCounter < 0L) {
            zeroLocked()
            throw RelayProtocolException("noise cipher nonce exhausted")
        }
        val nonce = buildNonce(nonceCounter)
        val pt = PlatformCrypto.aes256GcmOpen(key, nonce, ciphertext, NoiseNKConstants.EMPTY_BYTES)
            ?: throw RelayProtocolException("noise transport decryption failed")
        nonceCounter++
        if (nonceCounter == NoiseNKConstants.REKEY_THRESHOLD) {
            rekeyLocked()
        }
        pt
    }

    fun nonce(): Long = lock.withLock { nonceCounter }

    fun rekeyCount(): Long = lock.withLock { rekeyCounter }

    fun keyCopy(): ByteArray? = lock.withLock { if (closed || !hasKey) null else key.copyOf() }

    fun isZeroed(): Boolean = lock.withLock { closed && !hasKey && RelayProtocol.isAllZeroBytes(key) }

    fun zero() = lock.withLock { zeroLocked() }

    internal fun advanceNonceForTest(n: Long) = lock.withLock {
        if (closed || !hasKey) {
            throw RelayProtocolException("cipher state is closed")
        }
        nonceCounter = n
    }

    private fun zeroLocked() {
        key.fill(0)
        hasKey = false
        nonceCounter = 0L
        closed = true
    }

    private fun rekeyLocked() {
        if (closed || !hasKey) {
            throw RelayProtocolException("cipher state is closed")
        }
        if (rekeyCounter >= NoiseNKConstants.MAX_REKEYS) {
            zeroLocked()
            throw RelayProtocolException("noise rekey limit exceeded")
        }
        val out = PlatformCrypto.aes256GcmSeal(
            key32 = key,
            nonce12 = NoiseNKConstants.REKEY_NONCE_BYTES,
            plaintext = NoiseNKConstants.REKEY_ZERO_PLAIN,
            aad = NoiseNKConstants.EMPTY_BYTES,
        )
        try {
            key.fill(0)
            out.copyInto(key, destinationOffset = 0, startIndex = 0, endIndex = NoiseNKConstants.KEY_SIZE)
            nonceCounter = 0L
            rekeyCounter++
        } finally {
            out.fill(0)
        }
    }

    private fun buildNonce(n: Long): ByteArray {
        val out = ByteArray(NoiseNKConstants.NONCE_SIZE)
        out[4] = (n ushr 56).toByte()
        out[5] = (n ushr 48).toByte()
        out[6] = (n ushr 40).toByte()
        out[7] = (n ushr 32).toByte()
        out[8] = (n ushr 24).toByte()
        out[9] = (n ushr 16).toByte()
        out[10] = (n ushr 8).toByte()
        out[11] = n.toByte()
        return out
    }
}

class NoiseTransportSession(
    val send: NoiseCipherState,
    val recv: NoiseCipherState,
    handshakeHash: ByteArray,
) {
    private val hashBytes = handshakeHash.copyOf()

    fun handshakeHash(): ByteArray = hashBytes.copyOf()

    fun zero() {
        send.zero()
        recv.zero()
        hashBytes.fill(0)
    }
}

internal class NoiseSymmetricState private constructor(
    routeId: String,
    responderStaticPub: ByteArray,
) {
    private val cs = NoiseCipherState()
    private val ck = ByteArray(32)
    private val h = ByteArray(32)

    init {
        val protoBytes = NoiseNKConstants.PROTOCOL_NAME.encodeToByteArray()
        protoBytes.copyInto(h, destinationOffset = 0)
        h.copyInto(ck)

        val prologuePrefix = RelayProtocol.NOISE_PROLOGUE_PREFIX.encodeToByteArray()
        val routeBytes = routeId.encodeToByteArray()
        val prologue = ByteArray(prologuePrefix.size + routeBytes.size)
        prologuePrefix.copyInto(prologue, 0)
        routeBytes.copyInto(prologue, prologuePrefix.size)

        mixHash(prologue)
        mixHash(responderStaticPub)
    }

    fun mixHash(data: ByteArray) {
        val combined = ByteArray(h.size + data.size)
        h.copyInto(combined, 0)
        data.copyInto(combined, h.size)
        val digest = PlatformCrypto.sha256(combined)
        digest.copyInto(h)
    }

    fun mixKey(ikm: ByteArray) {
        val (nextCk, tempK) = noiseHkdf2(ck, ikm)
        try {
            nextCk.copyInto(ck)
            cs.initKey(tempK)
        } finally {
            nextCk.fill(0)
            tempK.fill(0)
        }
    }

    fun encryptAndHash(plaintext: ByteArray): ByteArray {
        val ct = cs.encryptWithAd(h, plaintext)
        mixHash(ct)
        return ct
    }

    fun decryptAndHash(ciphertext: ByteArray): ByteArray {
        val pt = cs.decryptWithAd(h, ciphertext)
        mixHash(ciphertext)
        return pt
    }

    fun split(initiator: Boolean): NoiseTransportSession {
        val (k1, k2) = noiseHkdf2(ck, NoiseNKConstants.EMPTY_BYTES)
        val finalHash = h.copyOf()
        try {
            val c1 = NoiseCipherState(k1)
            val c2 = NoiseCipherState(k2)
            return if (initiator) {
                NoiseTransportSession(send = c1, recv = c2, handshakeHash = finalHash)
            } else {
                NoiseTransportSession(send = c2, recv = c1, handshakeHash = finalHash)
            }
        } finally {
            k1.fill(0)
            k2.fill(0)
            zero()
        }
    }

    fun zero() {
        cs.zero()
        ck.fill(0)
        h.fill(0)
    }

    companion object {
        fun create(routeId: String, responderStaticPub: ByteArray): NoiseSymmetricState {
            require(RelayProtocol.isValidRouteId(routeId)) { "invalid route_id" }
            require(responderStaticPub.size == 32) { "responder static x25519 public key must be 32 bytes" }
            require(!RelayProtocol.isAllZeroBytes(responderStaticPub)) { "responder static x25519 public key must not be all-zero" }
            return NoiseSymmetricState(routeId, responderStaticPub)
        }
    }
}

internal fun noiseHkdf2(ck: ByteArray, ikm: ByteArray): Pair<ByteArray, ByteArray> {
    val tempKey = PlatformCrypto.hmacSha256(ck, ikm)
    try {
        val out1 = PlatformCrypto.hmacSha256(tempKey, byteArrayOf(0x01))
        val in2 = ByteArray(out1.size + 1)
        out1.copyInto(in2, 0)
        in2[out1.size] = 0x02
        val out2 = PlatformCrypto.hmacSha256(tempKey, in2)
        in2.fill(0)
        return out1 to out2
    } finally {
        tempKey.fill(0)
    }
}

internal fun x25519DhChecked(privateKey32: ByteArray, peerPublicKey32: ByteArray): ByteArray {
    if (!isRelayCryptoSupported()) {
        throw RelayUnavailableOnPlatformException()
    }
    if (privateKey32.size != 32 || peerPublicKey32.size != 32) {
        throw RelayProtocolException("x25519 keys must be 32 bytes")
    }
    val shared = try {
        PlatformCrypto.x25519KeyAgreement(privateKey32, peerPublicKey32)
    } catch (e: RelayUnavailableOnPlatformException) {
        throw e
    } catch (e: Exception) {
        throw RelayProtocolException("x25519 key agreement failed", e)
    }
    if (shared.size != 32 || RelayProtocol.isAllZeroBytes(shared)) {
        shared.fill(0)
        throw RelayProtocolException("x25519 shared secret is all-zero")
    }
    return shared
}

class NoiseNKInitiator internal constructor(
    routeId: String,
    responderStaticPub: ByteArray,
    ephemeralKeyPair: Pair<ByteArray, ByteArray>?,
) {
    private val ss: NoiseSymmetricState
    private val rsPub: ByteArray
    private var localEphemPub: ByteArray?
    private var localEphemPriv: ByteArray?
    private var msg1Written: Boolean = false
    private var finished: Boolean = false

    constructor(routeId: String, responderStaticPub: ByteArray) : this(
        routeId = routeId,
        responderStaticPub = responderStaticPub,
        ephemeralKeyPair = null,
    )

    init {
        if (!isRelayCryptoSupported()) {
            throw RelayUnavailableOnPlatformException()
        }
        ss = NoiseSymmetricState.create(routeId, responderStaticPub)
        rsPub = responderStaticPub.copyOf()
        localEphemPub = ephemeralKeyPair?.first?.copyOf()
        localEphemPriv = ephemeralKeyPair?.second?.copyOf()
    }

    fun writeMsg1(): ByteArray {
        if (msg1Written || finished) {
            throw RelayProtocolException("msg1 already written")
        }
        try {
            if (localEphemPriv == null || localEphemPub == null) {
                val (pub, priv) = PlatformCrypto.x25519GenerateKeyPair()
                localEphemPub = pub
                localEphemPriv = priv
            }
            val ePub = localEphemPub ?: throw RelayProtocolException("missing ephemeral public key")
            val ePriv = localEphemPriv ?: throw RelayProtocolException("missing ephemeral private key")
            ss.mixHash(ePub)
            val shared = x25519DhChecked(ePriv, rsPub)
            try {
                ss.mixKey(shared)
            } finally {
                shared.fill(0)
            }
            val ct = ss.encryptAndHash(byteArrayOf(NoiseNKConstants.MSG1_VERSION))
            val out = ByteArray(ePub.size + ct.size)
            ePub.copyInto(out, 0)
            ct.copyInto(out, ePub.size)
            msg1Written = true
            return out
        } catch (e: Exception) {
            wipeSecrets()
            throw e
        }
    }

    fun readMsg2(msg2: ByteArray): NoiseTransportSession {
        if (!msg1Written || finished) {
            throw RelayProtocolException("invalid initiator handshake state for msg2")
        }
        try {
            if (msg2.size != NoiseNKConstants.MSG2_LEN) {
                throw RelayProtocolException("msg2 has invalid length: ${msg2.size}")
            }
            val ePriv = localEphemPriv ?: throw RelayProtocolException("missing initiator ephemeral private key")
            val rePub = msg2.copyOfRange(0, 32)
            ss.mixHash(rePub)
            val shared = x25519DhChecked(ePriv, rePub)
            try {
                ss.mixKey(shared)
            } finally {
                shared.fill(0)
            }
            val pt = ss.decryptAndHash(msg2.copyOfRange(32, msg2.size))
            if (pt.isNotEmpty()) {
                throw RelayProtocolException("msg2 payload must be empty")
            }
            return ss.split(initiator = true)
        } finally {
            wipeSecrets()
        }
    }

    private fun wipeSecrets() {
        finished = true
        localEphemPriv?.fill(0)
        localEphemPriv = null
        localEphemPub = null
        ss.zero()
    }
}

class NoiseNKResponder internal constructor(
    routeId: String,
    staticPub: ByteArray,
    staticPriv: ByteArray,
    ephemeralKeyPair: Pair<ByteArray, ByteArray>?,
) {
    private val ss: NoiseSymmetricState
    private val staticPrivCopy: ByteArray
    private var localEphemPub: ByteArray?
    private var localEphemPriv: ByteArray?
    private var remoteEphemPub: ByteArray? = null
    private var msg1Read: Boolean = false
    private var finished: Boolean = false

    init {
        if (!isRelayCryptoSupported()) {
            throw RelayUnavailableOnPlatformException()
        }
        require(staticPriv.size == 32 && staticPub.size == 32) { "responder static x25519 keys must be 32 bytes" }
        ss = NoiseSymmetricState.create(routeId, staticPub)
        staticPrivCopy = staticPriv.copyOf()
        localEphemPub = ephemeralKeyPair?.first?.copyOf()
        localEphemPriv = ephemeralKeyPair?.second?.copyOf()
    }

    fun readMsg1(msg1: ByteArray) {
        if (msg1Read || finished) {
            throw RelayProtocolException("msg1 already processed")
        }
        if (msg1.size != NoiseNKConstants.MSG1_LEN) {
            wipeSecrets()
            throw RelayProtocolException("msg1 has invalid length: ${msg1.size}")
        }
        try {
            val rePub = msg1.copyOfRange(0, 32)
            ss.mixHash(rePub)
            val shared = x25519DhChecked(staticPrivCopy, rePub)
            try {
                ss.mixKey(shared)
            } finally {
                shared.fill(0)
            }
            val pt = ss.decryptAndHash(msg1.copyOfRange(32, msg1.size))
            if (pt.size != 1 || pt[0] != NoiseNKConstants.MSG1_VERSION) {
                throw RelayProtocolException("msg1 payload must be single version byte 0x01")
            }
            remoteEphemPub = rePub
            msg1Read = true
        } catch (e: Exception) {
            wipeSecrets()
            throw e
        }
    }

    fun writeMsg2(): Pair<ByteArray, NoiseTransportSession> {
        if (!msg1Read || finished) {
            throw RelayProtocolException("invalid responder handshake state for msg2")
        }
        try {
            if (localEphemPriv == null || localEphemPub == null) {
                val (pub, priv) = PlatformCrypto.x25519GenerateKeyPair()
                localEphemPub = pub
                localEphemPriv = priv
            }
            val ePub = localEphemPub ?: throw RelayProtocolException("missing responder ephemeral public key")
            val ePriv = localEphemPriv ?: throw RelayProtocolException("missing responder ephemeral private key")
            val rePub = remoteEphemPub ?: throw RelayProtocolException("missing remote ephemeral public key")
            ss.mixHash(ePub)
            val shared = x25519DhChecked(ePriv, rePub)
            try {
                ss.mixKey(shared)
            } finally {
                shared.fill(0)
            }
            val ct = ss.encryptAndHash(NoiseNKConstants.EMPTY_BYTES)
            val out = ByteArray(ePub.size + ct.size)
            ePub.copyInto(out, 0)
            ct.copyInto(out, ePub.size)
            val session = ss.split(initiator = false)
            return out to session
        } finally {
            wipeSecrets()
        }
    }

    private fun wipeSecrets() {
        finished = true
        staticPrivCopy.fill(0)
        localEphemPriv?.fill(0)
        localEphemPriv = null
        localEphemPub = null
        remoteEphemPub?.fill(0)
        remoteEphemPub = null
        ss.zero()
    }
}
