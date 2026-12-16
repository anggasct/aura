package dev.aura.mobile.crypto

import org.bouncycastle.crypto.params.Ed25519PublicKeyParameters
import org.bouncycastle.crypto.signers.Ed25519Signer
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Base64

actual object PlatformCrypto {
    private val secureRandom = SecureRandom()

    actual fun sha256(data: ByteArray): ByteArray =
        MessageDigest.getInstance("SHA-256").digest(data)

    actual fun verifyEd25519(
        publicKey32: ByteArray,
        message: ByteArray,
        signature64: ByteArray,
    ): Boolean {
        if (publicKey32.size != 32 || signature64.size != 64) return false
        return runCatching {
            val params = Ed25519PublicKeyParameters(publicKey32, 0)
            val verifier = Ed25519Signer()
            verifier.init(false, params)
            verifier.update(message, 0, message.size)
            verifier.verifySignature(signature64)
        }.getOrDefault(false)
    }

    actual fun randomBytes(count: Int): ByteArray {
        val out = ByteArray(count)
        secureRandom.nextBytes(out)
        return out
    }

    actual fun base64Encode(data: ByteArray): String =
        Base64.getEncoder().encodeToString(data)

    actual fun base64Decode(text: String): ByteArray =
        Base64.getDecoder().decode(text)
}
