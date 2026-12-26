package dev.aura.mobile.crypto

import org.bouncycastle.asn1.sec.SECNamedCurves
import org.bouncycastle.crypto.agreement.ECDHBasicAgreement
import org.bouncycastle.crypto.agreement.X25519Agreement
import org.bouncycastle.crypto.digests.SHA256Digest
import org.bouncycastle.crypto.generators.HKDFBytesGenerator
import org.bouncycastle.crypto.params.ECDomainParameters
import org.bouncycastle.crypto.params.ECPrivateKeyParameters
import org.bouncycastle.crypto.params.ECPublicKeyParameters
import org.bouncycastle.crypto.params.Ed25519PublicKeyParameters
import org.bouncycastle.crypto.params.HKDFParameters
import org.bouncycastle.crypto.params.X25519PrivateKeyParameters
import org.bouncycastle.crypto.params.X25519PublicKeyParameters
import org.bouncycastle.crypto.signers.Ed25519Signer
import org.bouncycastle.util.BigIntegers
import java.math.BigInteger
import java.security.KeyFactory
import java.security.MessageDigest
import java.security.SecureRandom
import java.security.Signature
import java.security.spec.X509EncodedKeySpec
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.Mac
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

actual object PlatformCrypto {
    private val secureRandom = SecureRandom()
    private val p256Domain: ECDomainParameters by lazy {
        val curve = SECNamedCurves.getByName("secp256r1")
        ECDomainParameters(curve.curve, curve.g, curve.n, curve.h)
    }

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

    actual fun verifyEcdsaP256Der(
        spkiPublicKey: ByteArray,
        message: ByteArray,
        derSignature: ByteArray,
    ): Boolean {
        if (spkiPublicKey.isEmpty() || derSignature.isEmpty()) return false
        return runCatching {
            val keyFactory = KeyFactory.getInstance("EC")
            val pubKey = keyFactory.generatePublic(X509EncodedKeySpec(spkiPublicKey))
            val sig = Signature.getInstance("SHA256withECDSA")
            sig.initVerify(pubKey)
            sig.update(message)
            sig.verify(derSignature)
        }.getOrDefault(false)
    }

    actual fun hmacSha256(key: ByteArray, data: ByteArray): ByteArray {
        val mac = Mac.getInstance("HmacSHA256")
        mac.init(SecretKeySpec(key, "HmacSHA256"))
        return mac.doFinal(data)
    }

    actual fun hkdfSha256(
        ikm: ByteArray,
        salt: ByteArray,
        info: ByteArray,
        length: Int,
    ): ByteArray {
        require(length in 1..8160) { "invalid HKDF output length" }
        val hkdf = HKDFBytesGenerator(SHA256Digest())
        hkdf.init(HKDFParameters(ikm, salt, info))
        val out = ByteArray(length)
        hkdf.generateBytes(out, 0, length)
        return out
    }

    actual fun x25519GenerateKeyPair(): Pair<ByteArray, ByteArray> {
        val priv = X25519PrivateKeyParameters(secureRandom)
        val pub = priv.generatePublicKey()
        return pub.encoded to priv.encoded
    }

    actual fun x25519KeyAgreement(privateKey32: ByteArray, publicKey32: ByteArray): ByteArray {
        require(privateKey32.size == 32 && publicKey32.size == 32) { "X25519 keys must be 32 bytes" }
        val priv = X25519PrivateKeyParameters(privateKey32, 0)
        val pub = X25519PublicKeyParameters(publicKey32, 0)
        val agreement = X25519Agreement()
        agreement.init(priv)
        val shared = ByteArray(agreement.agreementSize)
        agreement.calculateAgreement(pub, shared, 0)
        var allZero = 0
        for (b in shared) {
            allZero = allZero or (b.toInt() and 0xFF)
        }
        require(allZero != 0) { "X25519 low-order shared secret rejected" }
        return shared
    }

    actual fun p256GenerateKeyPair(): Pair<ByteArray, ByteArray> {
        var scalar: BigInteger
        do {
            scalar = BigInteger(1, randomBytes(32))
        } while (scalar < BigInteger.ONE || scalar >= p256Domain.n)
        val privBytes = BigIntegers.asUnsignedByteArray(32, scalar)
        val pubBytes = p256Domain.g.multiply(scalar).normalize().getEncoded(false)
        return pubBytes to privBytes
    }

    actual fun p256PublicKeyFromPrivate(privateKey32: ByteArray): ByteArray {
        require(privateKey32.size == 32) { "P-256 private key must be 32 bytes" }
        val scalar = BigInteger(1, privateKey32)
        require(scalar >= BigInteger.ONE && scalar < p256Domain.n) { "P-256 private scalar out of range" }
        return p256Domain.g.multiply(scalar).normalize().getEncoded(false)
    }

    actual fun p256KeyAgreement(privateKey32: ByteArray, peerPublicKey65: ByteArray): ByteArray {
        require(privateKey32.size == 32) { "P-256 private key must be 32 bytes" }
        require(peerPublicKey65.size == 65 && peerPublicKey65[0] == 0x04.toByte()) {
            "P-256 public key must be 65 uncompressed bytes"
        }
        val scalar = BigInteger(1, privateKey32)
        require(scalar >= BigInteger.ONE && scalar < p256Domain.n) { "P-256 private scalar out of range" }
        val point = p256Domain.curve.decodePoint(peerPublicKey65).normalize()
        require(!point.isInfinity && point.isValid) { "invalid P-256 public key point" }
        val agreement = ECDHBasicAgreement()
        agreement.init(ECPrivateKeyParameters(scalar, p256Domain))
        val secret = agreement.calculateAgreement(ECPublicKeyParameters(point, p256Domain))
        return BigIntegers.asUnsignedByteArray(32, secret)
    }

    actual fun aes128GcmSeal(
        key16: ByteArray,
        nonce12: ByteArray,
        plaintext: ByteArray,
        aad: ByteArray,
    ): ByteArray {
        require(key16.size == 16 && nonce12.size == 12) { "AES-128-GCM requires 16-byte key and 12-byte nonce" }
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, SecretKeySpec(key16, "AES"), GCMParameterSpec(128, nonce12))
        if (aad.isNotEmpty()) {
            cipher.updateAAD(aad)
        }
        return cipher.doFinal(plaintext)
    }

    actual fun aes128GcmOpen(
        key16: ByteArray,
        nonce12: ByteArray,
        ciphertextWithTag: ByteArray,
        aad: ByteArray,
    ): ByteArray? {
        if (key16.size != 16 || nonce12.size != 12 || ciphertextWithTag.size < 16) return null
        return runCatching {
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.DECRYPT_MODE, SecretKeySpec(key16, "AES"), GCMParameterSpec(128, nonce12))
            if (aad.isNotEmpty()) {
                cipher.updateAAD(aad)
            }
            cipher.doFinal(ciphertextWithTag)
        }.getOrNull()
    }

    actual fun aes256GcmSeal(
        key32: ByteArray,
        nonce12: ByteArray,
        plaintext: ByteArray,
        aad: ByteArray,
    ): ByteArray {
        require(key32.size == 32 && nonce12.size == 12) { "AES-256-GCM requires 32-byte key and 12-byte nonce" }
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, SecretKeySpec(key32, "AES"), GCMParameterSpec(128, nonce12))
        if (aad.isNotEmpty()) {
            cipher.updateAAD(aad)
        }
        return cipher.doFinal(plaintext)
    }

    actual fun aes256GcmOpen(
        key32: ByteArray,
        nonce12: ByteArray,
        ciphertextWithTag: ByteArray,
        aad: ByteArray,
    ): ByteArray? {
        if (key32.size != 32 || nonce12.size != 12 || ciphertextWithTag.size < 16) return null
        return runCatching {
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.DECRYPT_MODE, SecretKeySpec(key32, "AES"), GCMParameterSpec(128, nonce12))
            if (aad.isNotEmpty()) {
                cipher.updateAAD(aad)
            }
            cipher.doFinal(ciphertextWithTag)
        }.getOrNull()
    }

    actual fun randomBytes(count: Int): ByteArray {
        val out = ByteArray(count)
        secureRandom.nextBytes(out)
        return out
    }

    actual fun base64Encode(data: ByteArray): String =
        Base64.getEncoder().encodeToString(data)

    actual fun base64Decode(text: String): ByteArray =
        Base64.getDecoder().decode(text.trim())

    actual fun base64UrlEncode(data: ByteArray): String =
        Base64.getUrlEncoder().withoutPadding().encodeToString(data)

    actual fun base64UrlDecode(text: String): ByteArray {
        val trimmed = text.trim()
        return runCatching { Base64.getUrlDecoder().decode(trimmed) }
            .getOrElse { Base64.getDecoder().decode(trimmed) }
    }
}
