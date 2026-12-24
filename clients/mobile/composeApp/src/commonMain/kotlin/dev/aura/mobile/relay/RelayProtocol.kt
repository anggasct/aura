package dev.aura.mobile.relay

import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

object RelayProtocol {
    const val SUBPROTOCOL = "aura-relay.v1"
    const val SYNTHETIC_HOST_SUFFIX = ".relay.aura.internal"

    const val DAEMON_FRAME_HEADER_SIZE = 20
    const val DEFAULT_MAX_FRAME_BYTES = 262_144
    const val DEFAULT_MAX_NOISE_PAYLOAD_BYTES = DEFAULT_MAX_FRAME_BYTES - DAEMON_FRAME_HEADER_SIZE

    const val ROUTE_ID_LEN = 32
    const val CHALLENGE_NONCE_BYTES = 32
    const val CHALLENGE_NONCE_HEX_LEN = 64
    const val MIN_POW_NONCE_HEX_LEN = 2
    const val MAX_POW_NONCE_HEX_LEN = 128
    const val MAX_POW_BITS = 32

    const val CLOSE_CODE_BAD_REQUEST: Short = 4400
    const val CLOSE_CODE_AUTH_FAILED: Short = 4401
    const val CLOSE_CODE_DAEMON_OFFLINE: Short = 4404
    const val CLOSE_CODE_QUEUE_OVERFLOW: Short = 4408
    const val CLOSE_CODE_SESSION_SHUTDOWN: Short = 4410
    const val CLOSE_CODE_RATE_LIMITED: Short = 4429

    const val MSG_TYPE_CONNECT = "connect"
    const val MSG_TYPE_POW_CHALLENGE = "pow_challenge"
    const val MSG_TYPE_POW_SOLVE = "pow_solve"
    const val MSG_TYPE_READY = "ready"

    private const val ROUTE_SALT = "aura-relay-route-salt-v1"
    private const val ROUTE_INFO = "aura-relay-route-v1"
    private const val POW_DOMAIN = "aura-relay-pow-v1\u0000"
    private const val X25519_BIND_DOMAIN = "aura-relay-x25519-bind-v1\u0000"
    const val NOISE_PROLOGUE_PREFIX = "aura-relay-noise-nk-v1\u0000"

    private const val BASE32_ALPHABET = "abcdefghijklmnopqrstuvwxyz234567"

    fun deriveRouteId(ed25519Pub32: ByteArray): String {
        require(ed25519Pub32.size == 32) { "ed25519 public key must be 32 bytes" }
        val raw = PlatformCrypto.hkdfSha256(
            ikm = ed25519Pub32,
            salt = ROUTE_SALT.encodeToByteArray(),
            info = ROUTE_INFO.encodeToByteArray(),
            length = 20,
        )
        return base32LowerNoPadEncode(raw)
    }

    fun isValidRouteId(routeId: String): Boolean {
        if (routeId.length != ROUTE_ID_LEN) return false
        for (c in routeId) {
            if (c !in 'a'..'z' && c !in '2'..'7') return false
        }
        return true
    }

    fun isRelaySyntheticHost(host: String): Boolean {
        val lower = host.trim().lowercase()
        if (!lower.endsWith(SYNTHETIC_HOST_SUFFIX)) return false
        val prefix = lower.removeSuffix(SYNTHETIC_HOST_SUFFIX)
        return isValidRouteId(prefix)
    }

    fun extractRouteIdFromSyntheticHost(host: String): String? {
        val lower = host.trim().lowercase()
        if (!lower.endsWith(SYNTHETIC_HOST_SUFFIX)) return null
        val prefix = lower.removeSuffix(SYNTHETIC_HOST_SUFFIX)
        return if (isValidRouteId(prefix)) prefix else null
    }

    fun isRelaySyntheticUrl(rawUrl: String): Boolean {
        val host = extractHost(rawUrl) ?: return false
        return host.endsWith(SYNTHETIC_HOST_SUFFIX)
    }

    fun extractRouteIdFromSyntheticUrl(rawUrl: String): String? {
        val host = extractHost(rawUrl) ?: return null
        return extractRouteIdFromSyntheticHost(host)
    }

    fun relaySyntheticOrigin(routeId: String): String {
        require(isValidRouteId(routeId)) { "invalid route_id" }
        return "https://$routeId$SYNTHETIC_HOST_SUFFIX"
    }

    fun normalizeRelayWssUrl(raw: String, allowLoopbackWs: Boolean = true): String {
        val trimmed = raw.trim()
        require(trimmed.isNotEmpty()) { "relay URL must not be empty" }
        require('\u0000' !in trimmed) { "relay URL must not contain NUL" }
        val schemeEnd = trimmed.indexOf("://")
        require(schemeEnd > 0) { "relay URL must include wss:// scheme" }
        val scheme = trimmed.substring(0, schemeEnd).lowercase()
        require(scheme == "wss" || (allowLoopbackWs && scheme == "ws")) {
            "relay URL must use wss://"
        }
        val rest = trimmed.substring(schemeEnd + 3)
        require('?' !in rest && '#' !in rest) { "relay URL must not include query or fragment" }
        val pathStart = rest.indexOf('/')
        val authority = if (pathStart >= 0) rest.substring(0, pathStart) else rest
        val rawPath = if (pathStart >= 0) rest.substring(pathStart) else ""
        require('@' !in authority && authority.isNotEmpty()) { "invalid relay URL authority" }

        val (host, port) = splitAuthority(authority)
        val lowerHost = host.lowercase()
        require(lowerHost.isNotEmpty()) { "relay URL host must not be empty" }
        if (scheme == "ws") {
            require(isLoopbackHost(lowerHost)) { "cleartext ws:// relay URL is only permitted for loopback hosts" }
        }
        val normalizedPort = when {
            port == null -> ""
            scheme == "wss" && port == "443" -> ""
            scheme == "ws" && port == "80" -> ""
            else -> ":$port"
        }
        val cleanPath = rawPath.trimEnd('/')
        return "$scheme://$lowerHost$normalizedPort$cleanPath"
    }

    fun buildClientWebSocketUrl(relayBaseUrl: String): String {
        val normalized = normalizeRelayWssUrl(relayBaseUrl, allowLoopbackWs = true)
        return if (normalized.endsWith("/v1/relay/client")) {
            normalized
        } else {
            "$normalized/v1/relay/client"
        }
    }

    fun buildX25519BindingMessage(routeId: String, rpkRaw32: ByteArray): ByteArray {
        require(isValidRouteId(routeId)) { "invalid route_id" }
        require(rpkRaw32.size == 32) { "x25519 public key must be 32 bytes" }
        val domainBytes = X25519_BIND_DOMAIN.encodeToByteArray()
        val routeBytes = routeId.encodeToByteArray()
        val out = ByteArray(domainBytes.size + routeBytes.size + 1 + rpkRaw32.size)
        var pos = 0
        domainBytes.copyInto(out, pos)
        pos += domainBytes.size
        routeBytes.copyInto(out, pos)
        pos += routeBytes.size
        out[pos++] = 0x00
        rpkRaw32.copyInto(out, pos)
        return out
    }

    fun verifyRelayX25519Binding(
        ed25519Pub32: ByteArray,
        routeId: String,
        rpkRaw32: ByteArray,
        sig64: ByteArray,
    ): Boolean {
        if (ed25519Pub32.size != 32 || rpkRaw32.size != 32 || sig64.size != 64) return false
        if (!isValidRouteId(routeId)) return false
        if (isAllZeroBytes(rpkRaw32)) return false
        val derived = deriveRouteId(ed25519Pub32)
        if (derived != routeId) return false
        val message = buildX25519BindingMessage(routeId, rpkRaw32)
        return PlatformCrypto.verifyEd25519(ed25519Pub32, message, sig64)
    }

    fun decodePowNonce(powNonceHex: String): ByteArray {
        require(
            powNonceHex.length in MIN_POW_NONCE_HEX_LEN..MAX_POW_NONCE_HEX_LEN &&
                powNonceHex.length % 2 == 0,
        ) {
            "pow_nonce must be 2 to 128 even-length lowercase hex characters"
        }
        val raw = HexCodec.decodeLower(powNonceHex)
        require(raw.isNotEmpty() && raw.size <= 64) { "invalid pow_nonce byte length" }
        return raw
    }

    fun computePowHash(nonceRaw32: ByteArray, powNonceBytes: ByteArray): ByteArray {
        require(nonceRaw32.size == CHALLENGE_NONCE_BYTES) { "challenge nonce must be 32 bytes" }
        val domainBytes = POW_DOMAIN.encodeToByteArray()
        val input = ByteArray(domainBytes.size + nonceRaw32.size + 1 + powNonceBytes.size)
        var pos = 0
        domainBytes.copyInto(input, pos)
        pos += domainBytes.size
        nonceRaw32.copyInto(input, pos)
        pos += nonceRaw32.size
        input[pos++] = 0x00
        powNonceBytes.copyInto(input, pos)
        return PlatformCrypto.sha256(input)
    }

    fun leadingZeroBits(data: ByteArray): Int {
        var total = 0
        for (b in data) {
            val v = b.toInt() and 0xFF
            if (v == 0) {
                total += 8
            } else {
                var mask = 0x80
                while ((v and mask) == 0 && mask > 0) {
                    total++
                    mask = mask ushr 1
                }
                break
            }
        }
        return total
    }

    fun verifyPow(nonceRaw32: ByteArray, powNonceHex: String, powBits: Int): Boolean {
        if (powBits == 0) return true
        if (powBits < 0 || powBits > MAX_POW_BITS || nonceRaw32.size != CHALLENGE_NONCE_BYTES) return false
        val powBytes = try {
            decodePowNonce(powNonceHex)
        } catch (_: IllegalArgumentException) {
            return false
        }
        val digest = computePowHash(nonceRaw32, powBytes)
        return leadingZeroBits(digest) >= powBits
    }

    suspend fun solvePow(nonceRaw32: ByteArray, powBits: Int): String {
        if (powBits == 0) return ""
        require(powBits in 1..MAX_POW_BITS) { "pow_bits out of range: $powBits" }
        require(nonceRaw32.size == CHALLENGE_NONCE_BYTES) { "challenge nonce must be 32 bytes" }
        val domainBytes = POW_DOMAIN.encodeToByteArray()
        val input = ByteArray(domainBytes.size + CHALLENGE_NONCE_BYTES + 1 + 8)
        domainBytes.copyInto(input, 0)
        nonceRaw32.copyInto(input, domainBytes.size)
        val counterOffset = domainBytes.size + CHALLENGE_NONCE_BYTES + 1
        input[counterOffset - 1] = 0x00

        var counter = 0L
        while (true) {
            if ((counter and 0x0FFFL) == 0L) {
                currentCoroutineContext().ensureActive()
            }
            writeLongBE(input, counterOffset, counter)
            val digest = PlatformCrypto.sha256(input)
            if (leadingZeroBits(digest) >= powBits) {
                val nonceBytes = input.copyOfRange(counterOffset, counterOffset + 8)
                return HexCodec.encodeLower(nonceBytes)
            }
            counter++
        }
    }

    fun base32LowerNoPadEncode(data: ByteArray): String {
        if (data.isEmpty()) return ""
        val out = StringBuilder((data.size * 8 + 4) / 5)
        var buffer = 0
        var bitsLeft = 0
        for (b in data) {
            buffer = (buffer shl 8) or (b.toInt() and 0xFF)
            bitsLeft += 8
            while (bitsLeft >= 5) {
                val index = (buffer ushr (bitsLeft - 5)) and 0x1F
                bitsLeft -= 5
                out.append(BASE32_ALPHABET[index])
            }
        }
        if (bitsLeft > 0) {
            val index = (buffer shl (5 - bitsLeft)) and 0x1F
            out.append(BASE32_ALPHABET[index])
        }
        return out.toString()
    }

    internal fun isAllZeroBytes(data: ByteArray): Boolean {
        var acc = 0
        for (b in data) {
            acc = acc or (b.toInt() and 0xFF)
        }
        return acc == 0
    }

    private fun extractHost(rawUrl: String): String? {
        val trimmed = rawUrl.trim()
        val schemeEnd = trimmed.indexOf("://")
        if (schemeEnd <= 0) return null
        val rest = trimmed.substring(schemeEnd + 3)
        val pathStart = rest.indexOf('/')
        val authority = if (pathStart >= 0) rest.substring(0, pathStart) else rest
        if (authority.isEmpty() || '@' in authority) return null
        return try {
            splitAuthority(authority).first.lowercase()
        } catch (_: IllegalArgumentException) {
            null
        }
    }

    private fun splitAuthority(authority: String): Pair<String, String?> {
        if (authority.startsWith('[')) {
            val close = authority.indexOf(']')
            require(close > 1) { "invalid IPv6 host" }
            val host = authority.substring(0, close + 1)
            val tail = authority.substring(close + 1)
            if (tail.isEmpty()) return host to null
            require(tail.startsWith(':')) { "invalid port delimiter" }
            val port = tail.substring(1)
            require(port.isNotEmpty() && port.all { it.isDigit() }) { "invalid port" }
            return host to port
        }
        val colon = authority.lastIndexOf(':')
        if (colon < 0) return authority to null
        val host = authority.substring(0, colon)
        val port = authority.substring(colon + 1)
        require(port.isNotEmpty() && port.all { it.isDigit() }) { "invalid port" }
        return host to port
    }

    private fun isLoopbackHost(host: String): Boolean {
        val unbracketed = host.removePrefix("[").removeSuffix("]")
        return unbracketed == "localhost" ||
            unbracketed == "127.0.0.1" ||
            unbracketed == "::1" ||
            unbracketed.startsWith("127.")
    }

    private fun writeLongBE(dst: ByteArray, offset: Int, value: Long) {
        dst[offset] = (value ushr 56).toByte()
        dst[offset + 1] = (value ushr 48).toByte()
        dst[offset + 2] = (value ushr 40).toByte()
        dst[offset + 3] = (value ushr 32).toByte()
        dst[offset + 4] = (value ushr 24).toByte()
        dst[offset + 5] = (value ushr 16).toByte()
        dst[offset + 6] = (value ushr 8).toByte()
        dst[offset + 7] = value.toByte()
    }
}

@Serializable
data class RelayControlEnvelope(
    val type: String,
)

@Serializable
data class RelayClientConnectMessage(
    val type: String,
    @SerialName("route_id") val routeId: String,
)

@Serializable
data class RelayPoWChallengeMessage(
    val type: String,
    val nonce: String,
    @SerialName("pow_bits") val powBits: Int,
)

@Serializable
data class RelayPoWSolveMessage(
    val type: String,
    @SerialName("pow_nonce") val powNonce: String,
)

@Serializable
data class RelayClientReadyMessage(
    val type: String,
    @SerialName("session_id") val sessionId: String,
    @SerialName("max_frame_bytes") val maxFrameBytes: Int = RelayProtocol.DEFAULT_MAX_FRAME_BYTES,
)
