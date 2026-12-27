package dev.aura.mobile.crypto

import dev.aura.mobile.protocol.IdentityProof
import dev.aura.mobile.relay.RelayProtocol
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

expect object PlatformCrypto {
    fun sha256(data: ByteArray): ByteArray
    fun verifyEd25519(publicKey32: ByteArray, message: ByteArray, signature64: ByteArray): Boolean
    fun verifyEcdsaP256Der(spkiPublicKey: ByteArray, message: ByteArray, derSignature: ByteArray): Boolean
    fun hmacSha256(key: ByteArray, data: ByteArray): ByteArray
    fun hkdfSha256(ikm: ByteArray, salt: ByteArray, info: ByteArray, length: Int): ByteArray
    fun x25519GenerateKeyPair(): Pair<ByteArray, ByteArray>
    fun x25519KeyAgreement(privateKey32: ByteArray, publicKey32: ByteArray): ByteArray
    fun p256GenerateKeyPair(): Pair<ByteArray, ByteArray>
    fun p256PublicKeyFromPrivate(privateKey32: ByteArray): ByteArray
    fun p256KeyAgreement(privateKey32: ByteArray, peerPublicKey65: ByteArray): ByteArray
    fun aes128GcmSeal(key16: ByteArray, nonce12: ByteArray, plaintext: ByteArray, aad: ByteArray = ByteArray(0)): ByteArray
    fun aes128GcmOpen(key16: ByteArray, nonce12: ByteArray, ciphertextWithTag: ByteArray, aad: ByteArray = ByteArray(0)): ByteArray?
    fun aes256GcmSeal(key32: ByteArray, nonce12: ByteArray, plaintext: ByteArray, aad: ByteArray): ByteArray
    fun aes256GcmOpen(key32: ByteArray, nonce12: ByteArray, ciphertextWithTag: ByteArray, aad: ByteArray): ByteArray?
    fun randomBytes(count: Int): ByteArray
    fun base64Encode(data: ByteArray): String
    fun base64Decode(text: String): ByteArray
    fun base64UrlEncode(data: ByteArray): String
    fun base64UrlDecode(text: String): ByteArray
}

object HexCodec {
    private const val CHARS = "0123456789abcdef"

    fun encodeLower(bytes: ByteArray): String {
        val out = CharArray(bytes.size * 2)
        for (i in bytes.indices) {
            val v = bytes[i].toInt() and 0xFF
            out[i * 2] = CHARS[v ushr 4]
            out[i * 2 + 1] = CHARS[v and 0x0F]
        }
        return out.concatToString()
    }

    fun decodeLower(hex: String): ByteArray {
        require(hex.length % 2 == 0) { "hex string must have even length" }
        val out = ByteArray(hex.length / 2)
        for (i in out.indices) {
            val hi = lowerHexNibble(hex[i * 2])
            val lo = lowerHexNibble(hex[i * 2 + 1])
            require(hi >= 0 && lo >= 0) { "invalid lowercase hex character" }
            out[i] = ((hi shl 4) or lo).toByte()
        }
        return out
    }

    private fun lowerHexNibble(c: Char): Int = when (c) {
        in '0'..'9' -> c - '0'
        in 'a'..'f' -> c - 'a' + 10
        else -> -1
    }
}

class IdentityVerificationException(message: String) : SecurityException(message)

object AuraCrypto {
    private const val IDENTITY_CHALLENGE_PREFIX = "aura-app-identity-v1"
    private const val APPROVAL_UNLOCK_PREFIX = "aura-approval-unlock-v1"
    private const val OPERATION_UNLOCK_PREFIX = "aura-operation-unlock-v1"
    private const val REVIEWER_RESUME_PREFIX = "aura-reviewer-resume-v1"
    const val WEB_QR_APPROVE_DOMAIN = "aura-web-qr-approve-v2"
    const val CONFIG_APPLY_DOMAIN = "aura-config-apply-v1"
    const val SYSTEM_UPDATE_DOMAIN = "aura-system-update-v1"
    const val PAIR_MATCH_DOMAIN = "aura-pair-match-v1"
    const val PAIR_MATCH_MIN_API_LEVEL = 2
    private val ED25519_SPKI_PREFIX = byteArrayOf(
        0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00,
    )
    private val P256_SPKI_PREFIX = byteArrayOf(
        0x30, 0x59, 0x30, 0x13, 0x06, 0x07, 0x2a, 0x86.toByte(), 0x48, 0xce.toByte(), 0x3d, 0x02, 0x01,
        0x06, 0x08, 0x2a, 0x86.toByte(), 0x48, 0xce.toByte(), 0x3d, 0x03, 0x01, 0x07, 0x03, 0x42, 0x00,
    )
    private val VALID_UNLOCK_ACTIONS = setOf("approve", "allow_standing", "allow_scoped")
    private val VALID_SYSTEM_UPDATE_ACTIONS = setOf("apply", "rollback")

    fun generateChallengeNonceHex(numBytes: Int = 16): String {
        require(numBytes in 8..32) { "nonce size must be 8..32 bytes" }
        return HexCodec.encodeLower(PlatformCrypto.randomBytes(numBytes))
    }

    fun computeFingerprint(publicKey32: ByteArray): String {
        require(publicKey32.size == 32) { "Ed25519 public key must be 32 bytes" }
        return "sha256:${HexCodec.encodeLower(PlatformCrypto.sha256(publicKey32))}"
    }

    fun buildIdentityChallengeMessage(nonceHex: String, rawBaseUrl: String): ByteArray {
        require(nonceHex.length in 16..64 && nonceHex.length % 2 == 0) {
            "nonce must be 16..64 even lowercase hex chars"
        }
        val nonceBytes = HexCodec.decodeLower(nonceHex)
        val canonicalUrl = CanonicalBaseUrl.normalize(rawBaseUrl)
        val prefixBytes = IDENTITY_CHALLENGE_PREFIX.encodeToByteArray()
        val urlBytes = canonicalUrl.encodeToByteArray()
        val out = ByteArray(prefixBytes.size + 1 + nonceBytes.size + 1 + urlBytes.size)
        var pos = 0
        prefixBytes.copyInto(out, pos)
        pos += prefixBytes.size
        out[pos++] = 0x00
        nonceBytes.copyInto(out, pos)
        pos += nonceBytes.size
        out[pos++] = 0x00
        urlBytes.copyInto(out, pos)
        return out
    }

    fun verifyIdentityProof(
        proof: IdentityProof,
        expectedNonceHex: String,
        expectedFingerprint: String,
        expectedBaseUrl: String,
        expectedRelayRouteId: String? = null,
        expectedRelayStaticPubKeyB64Url: String? = null,
    ) {
        if (proof.protocolVersion != 1) {
            throw IdentityVerificationException("unsupported protocol version: ${proof.protocolVersion}")
        }
        if (proof.nonce != expectedNonceHex) {
            throw IdentityVerificationException("identity challenge nonce mismatch")
        }
        val pubBytes = try {
            PlatformCrypto.base64Decode(proof.publicKeyEd25519)
        } catch (e: Exception) {
            throw IdentityVerificationException("invalid server Ed25519 public key encoding")
        }
        if (pubBytes.size != 32) {
            throw IdentityVerificationException("invalid server Ed25519 public key size")
        }
        val derivedFingerprint = computeFingerprint(pubBytes)
        val normalizedExpected = expectedFingerprint.trim().lowercase()
        if (derivedFingerprint != normalizedExpected || proof.fingerprint.trim().lowercase() != normalizedExpected) {
            throw IdentityVerificationException("server Ed25519 fingerprint pin mismatch")
        }
        val canonicalExpectedUrl = CanonicalBaseUrl.normalize(expectedBaseUrl)
        val canonicalProofUrl = CanonicalBaseUrl.normalize(proof.publicBaseUrl)
        if (canonicalProofUrl != canonicalExpectedUrl) {
            throw IdentityVerificationException("server canonical URL mismatch")
        }
        val sigBytes = try {
            PlatformCrypto.base64Decode(proof.signature)
        } catch (e: Exception) {
            throw IdentityVerificationException("invalid server signature encoding")
        }
        if (sigBytes.size != 64) {
            throw IdentityVerificationException("invalid Ed25519 signature size")
        }
        val message = buildIdentityChallengeMessage(expectedNonceHex, canonicalExpectedUrl)
        if (!PlatformCrypto.verifyEd25519(pubBytes, message, sigBytes)) {
            throw IdentityVerificationException("server Ed25519 identity signature invalid")
        }

        if (expectedRelayRouteId != null || expectedRelayStaticPubKeyB64Url != null) {
            val expectedRoute = expectedRelayRouteId?.trim()?.lowercase()
                ?: throw IdentityVerificationException("missing expected relay route_id")
            val expectedRpkB64Url = expectedRelayStaticPubKeyB64Url?.trim()
                ?: throw IdentityVerificationException("missing expected relay static X25519 key")
            val proofRoute = proof.relayRouteId?.trim()?.lowercase()
                ?: throw IdentityVerificationException("server identity proof missing relay_route_id")
            val proofRpkB64 = proof.relayStaticX25519B64?.trim()
                ?: throw IdentityVerificationException("server identity proof missing relay_static_x25519_b64")
            val proofBindSigB64 = proof.relayBindingSignatureB64?.trim()
                ?: throw IdentityVerificationException("server identity proof missing relay_binding_signature_b64")

            if (proofRoute != expectedRoute) {
                throw IdentityVerificationException("server relay route_id mismatch")
            }
            val expectedRpkBytes = try {
                PlatformCrypto.base64UrlDecode(expectedRpkB64Url)
            } catch (_: Exception) {
                throw IdentityVerificationException("invalid expected relay static X25519 key encoding")
            }
            val proofRpkBytes = try {
                PlatformCrypto.base64Decode(proofRpkB64)
            } catch (_: Exception) {
                throw IdentityVerificationException("invalid server relay static X25519 key encoding")
            }
            if (expectedRpkBytes.size != 32 || proofRpkBytes.size != 32 || !expectedRpkBytes.contentEquals(proofRpkBytes)) {
                throw IdentityVerificationException("server relay static X25519 key mismatch")
            }
            val bindSigBytes = try {
                PlatformCrypto.base64Decode(proofBindSigB64)
            } catch (_: Exception) {
                throw IdentityVerificationException("invalid server relay binding signature encoding")
            }
            if (bindSigBytes.size != 64 || !RelayProtocol.verifyRelayX25519Binding(pubBytes, expectedRoute, proofRpkBytes, bindSigBytes)) {
                throw IdentityVerificationException("server relay X25519 binding signature invalid")
            }
        }
    }

    fun buildApprovalUnlockMessage(
        tokenId: String,
        deviceId: String,
        argumentsDigest: String,
        previewDigest: String,
        nonce: String,
        action: String,
    ): ByteArray {
        require(tokenId.isNotEmpty() && '\u0000' !in tokenId) { "invalid token_id" }
        require(deviceId.isNotEmpty() && '\u0000' !in deviceId) { "invalid device_id" }
        require(argumentsDigest.length == 64 && '\u0000' !in argumentsDigest) { "invalid arguments_digest" }
        require((previewDigest.isEmpty() || previewDigest.length == 64) && '\u0000' !in previewDigest) {
            "invalid preview_digest"
        }
        require(nonce.length >= 32 && '\u0000' !in nonce) { "invalid challenge nonce" }
        require(action in VALID_UNLOCK_ACTIONS) { "unsupported unlock action: $action" }

        val parts = listOf(
            APPROVAL_UNLOCK_PREFIX.encodeToByteArray(),
            tokenId.encodeToByteArray(),
            deviceId.encodeToByteArray(),
            argumentsDigest.encodeToByteArray(),
            previewDigest.encodeToByteArray(),
            nonce.encodeToByteArray(),
            action.encodeToByteArray(),
        )
        return joinNullDelimited(parts)
    }

    fun buildOperationUnlockMessage(
        operationId: String,
        deviceId: String,
        requestDigest: String,
        previewDigest: String,
        nonce: String,
    ): ByteArray {
        require(operationId.isNotEmpty() && '\u0000' !in operationId) { "invalid operation_id" }
        require(deviceId.isNotEmpty() && '\u0000' !in deviceId) { "invalid device_id" }
        require(requestDigest.length == 64 && '\u0000' !in requestDigest) { "invalid request_digest" }
        require((previewDigest.isEmpty() || previewDigest.length == 64) && '\u0000' !in previewDigest) {
            "invalid preview_digest"
        }
        require(nonce.length >= 32 && '\u0000' !in nonce) { "invalid challenge nonce" }

        return joinNullDelimited(
            listOf(
                OPERATION_UNLOCK_PREFIX.encodeToByteArray(),
                operationId.encodeToByteArray(),
                deviceId.encodeToByteArray(),
                requestDigest.encodeToByteArray(),
                previewDigest.encodeToByteArray(),
                nonce.encodeToByteArray(),
            ),
        )
    }

    fun buildReviewerResumeMessage(
        deviceId: String,
        nonce: String,
    ): ByteArray {
        require(deviceId.isNotEmpty() && '\u0000' !in deviceId) { "invalid device_id" }
        require(nonce.isNotEmpty() && '\u0000' !in nonce) { "invalid challenge nonce" }

        return joinNullDelimited(
            listOf(
                REVIEWER_RESUME_PREFIX.encodeToByteArray(),
                deviceId.encodeToByteArray(),
                nonce.encodeToByteArray(),
            ),
        )
    }

    fun buildWebQrApproveMessage(
        loginId: String,
        deviceId: String,
        choice: String,
        stay: Boolean,
    ): ByteArray {
        val cleanLoginId = loginId.trim()
        val cleanDeviceId = deviceId.trim()
        val cleanChoice = choice.trim()
        require(cleanLoginId.isNotEmpty() && '\u0000' !in cleanLoginId) { "invalid login_id" }
        require(cleanDeviceId.isNotEmpty() && '\u0000' !in cleanDeviceId) { "invalid device_id" }
        val numericChoice = cleanChoice.toIntOrNull()
        require(cleanChoice.length == 2 && numericChoice != null && numericChoice in 10..99) {
            "invalid choice"
        }
        val stayFlag = if (stay) "1" else "0"

        return joinNullDelimited(
            listOf(
                WEB_QR_APPROVE_DOMAIN.encodeToByteArray(),
                cleanLoginId.encodeToByteArray(),
                cleanDeviceId.encodeToByteArray(),
                cleanChoice.encodeToByteArray(),
                stayFlag.encodeToByteArray(),
            ),
        )
    }

    fun canonicalConfigJson(element: JsonElement): String = when (element) {
        is JsonNull -> "null"
        is JsonPrimitive -> formatCanonicalPrimitive(element)
        is JsonArray -> element.joinToString(prefix = "[", postfix = "]", separator = ",") {
            canonicalConfigJson(it)
        }
        is JsonObject -> element.entries
            .sortedBy { it.key }
            .joinToString(prefix = "{", postfix = "}", separator = ",") { (k, v) ->
                "${JsonPrimitive(k)}:${canonicalConfigJson(v)}"
            }
    }

    private fun formatCanonicalPrimitive(p: JsonPrimitive): String {
        if (p.isString) return p.toString()
        val raw = p.content
        if (raw == "true" || raw == "false") return raw
        val longVal = raw.toLongOrNull()
        if (longVal != null) return longVal.toString()
        val dbl = raw.toDoubleOrNull() ?: return raw
        require(!dbl.isNaN() && !dbl.isInfinite()) { "canonical json does not support non-finite numbers" }
        if (dbl == 0.0) return "0"
        val asLong = dbl.toLong()
        if (dbl == asLong.toDouble() && dbl >= Long.MIN_VALUE.toDouble() && dbl <= Long.MAX_VALUE.toDouble()) {
            return asLong.toString()
        }
        return raw.removeSuffix(".0")
    }

    fun canonicalConfigSha256(element: JsonElement): String {
        val canonicalBytes = canonicalConfigJson(element).encodeToByteArray()
        return HexCodec.encodeLower(PlatformCrypto.sha256(canonicalBytes))
    }

    fun buildConfigApplyMessage(
        deviceId: String,
        nonce: String,
        baseRevision: Long,
        payloadSha256: String,
    ): ByteArray {
        val normalizedDigest = payloadSha256.trim().lowercase()
        require(deviceId.isNotBlank() && '\u0000' !in deviceId) { "invalid device_id" }
        require(nonce.length >= 32 && '\u0000' !in nonce) { "invalid challenge nonce" }
        require(baseRevision >= 0L) { "base_revision must be non-negative" }
        require(normalizedDigest.length == 64 && '\u0000' !in normalizedDigest) { "invalid payload_sha256" }

        return joinNullDelimited(
            listOf(
                CONFIG_APPLY_DOMAIN.encodeToByteArray(),
                deviceId.encodeToByteArray(),
                nonce.encodeToByteArray(),
                baseRevision.toString().encodeToByteArray(),
                normalizedDigest.encodeToByteArray(),
            ),
        )
    }

    fun buildSystemUpdateMessage(
        deviceId: String,
        nonce: String,
        action: String,
        targetVersion: String,
        targetSha256: String,
    ): ByteArray {
        val normalizedDigest = targetSha256.trim().lowercase()
        require(deviceId.isNotBlank() && '\u0000' !in deviceId) { "invalid device_id" }
        require(nonce.length >= 32 && '\u0000' !in nonce) { "invalid challenge nonce" }
        require(action in VALID_SYSTEM_UPDATE_ACTIONS) { "unsupported system update action: $action" }
        require(targetVersion.isNotBlank() && '\u0000' !in targetVersion) { "invalid target_version" }
        require(
            normalizedDigest.length == 64 &&
                normalizedDigest.all { it in '0'..'9' || it in 'a'..'f' },
        ) { "invalid target_sha256" }

        return joinNullDelimited(
            listOf(
                SYSTEM_UPDATE_DOMAIN.encodeToByteArray(),
                deviceId.encodeToByteArray(),
                nonce.encodeToByteArray(),
                action.encodeToByteArray(),
                targetVersion.encodeToByteArray(),
                normalizedDigest.encodeToByteArray(),
            ),
        )
    }

    fun verifyActionReceipt(
        receipt: ActionReceiptPayload,
        trustedPublicKeysByKeyId: Map<String, Pair<String, ByteArray>> = emptyMap(),
    ): ReceiptVerificationOutcome = ActionReceiptVerifier.verify(receipt, trustedPublicKeysByKeyId)

    fun normalizePairRawPublicKey(keyAlg: String, keyBytes: ByteArray): ByteArray {
        val alg = keyAlg.trim().lowercase()
        return when (alg) {
            "ed25519" -> when {
                keyBytes.size == 32 -> keyBytes.copyOf()
                keyBytes.size == 44 && hasBytePrefix(keyBytes, ED25519_SPKI_PREFIX) ->
                    keyBytes.copyOfRange(ED25519_SPKI_PREFIX.size, keyBytes.size)
                else -> throw IllegalArgumentException("invalid ed25519 public key encoding")
            }
            "ecdsa_p256" -> when {
                keyBytes.size == 65 && keyBytes[0] == 0x04.toByte() -> keyBytes.copyOf()
                keyBytes.size == 91 &&
                    hasBytePrefix(keyBytes, P256_SPKI_PREFIX) &&
                    keyBytes[P256_SPKI_PREFIX.size] == 0x04.toByte() ->
                    keyBytes.copyOfRange(P256_SPKI_PREFIX.size, keyBytes.size)
                else -> throw IllegalArgumentException("invalid ecdsa_p256 public key encoding")
            }
            else -> throw IllegalArgumentException("unsupported key_alg for pair match number: $keyAlg")
        }
    }

    fun computePairMatchNumber(
        requestId: String,
        keyAlg: String,
        publicKeyB64: String,
        serverFingerprint: String,
    ): String {
        val cleanReqId = requestId.trim()
        val cleanAlg = keyAlg.trim().lowercase()
        val cleanFp = serverFingerprint.trim().lowercase()
        require(cleanReqId.isNotEmpty() && '\u0000' !in cleanReqId) { "invalid request_id" }
        require(cleanFp.isNotEmpty() && '\u0000' !in cleanFp) { "invalid server_fingerprint" }
        val decoded = PlatformCrypto.base64Decode(publicKeyB64.trim())
        val rawKey = normalizePairRawPublicKey(cleanAlg, decoded)
        val input = joinNullDelimited(
            listOf(
                PAIR_MATCH_DOMAIN.encodeToByteArray(),
                cleanReqId.encodeToByteArray(),
                cleanAlg.encodeToByteArray(),
                rawKey,
                cleanFp.encodeToByteArray(),
            ),
        )
        val digest = PlatformCrypto.sha256(input)
        var value = 0uL
        for (i in 0 until 8) {
            value = (value shl 8) or (digest[i].toUByte().toULong())
        }
        return ((value % 90uL) + 10uL).toString()
    }

    private fun hasBytePrefix(data: ByteArray, prefix: ByteArray): Boolean {
        if (data.size < prefix.size) return false
        for (i in prefix.indices) {
            if (data[i] != prefix[i]) return false
        }
        return true
    }

    private fun joinNullDelimited(parts: List<ByteArray>): ByteArray {
        val totalLen = parts.sumOf { it.size } + (parts.size - 1)
        val out = ByteArray(totalLen)
        var pos = 0
        for (i in parts.indices) {
            if (i > 0) out[pos++] = 0x00
            parts[i].copyInto(out, pos)
            pos += parts[i].size
        }
        return out
    }
}
