package dev.aura.mobile.crypto

import kotlinx.cinterop.ExperimentalForeignApi
import kotlinx.cinterop.addressOf
import kotlinx.cinterop.usePinned
import platform.CommonCrypto.CCHmac
import platform.CommonCrypto.CC_SHA256
import platform.CommonCrypto.CC_SHA256_DIGEST_LENGTH
import platform.CommonCrypto.kCCHmacAlgSHA256
import platform.Foundation.NSData
import platform.Foundation.base64EncodedStringWithOptions
import platform.Foundation.create
import platform.Security.SecRandomCopyBytes
import platform.Security.errSecSuccess
import platform.Security.kSecRandomDefault
import platform.posix.memcpy

@OptIn(ExperimentalForeignApi::class)
actual object PlatformCrypto {
    actual fun sha256(data: ByteArray): ByteArray {
        val digest = UByteArray(CC_SHA256_DIGEST_LENGTH)
        if (data.isEmpty()) {
            digest.usePinned { d -> CC_SHA256(null, 0u, d.addressOf(0)) }
        } else {
            data.usePinned { src ->
                digest.usePinned { d ->
                    CC_SHA256(src.addressOf(0), data.size.toUInt(), d.addressOf(0))
                }
            }
        }
        return digest.asByteArray()
    }

    actual fun verifyEd25519(
        publicKey32: ByteArray,
        message: ByteArray,
        signature64: ByteArray,
    ): Boolean = false

    actual fun verifyEcdsaP256Der(
        spkiPublicKey: ByteArray,
        message: ByteArray,
        derSignature: ByteArray,
    ): Boolean = false

    actual fun hmacSha256(key: ByteArray, data: ByteArray): ByteArray {
        val out = ByteArray(CC_SHA256_DIGEST_LENGTH)
        key.usePinned { k ->
            data.usePinned { d ->
                out.usePinned { o ->
                    CCHmac(
                        kCCHmacAlgSHA256,
                        if (key.isEmpty()) null else k.addressOf(0),
                        key.size.toULong(),
                        if (data.isEmpty()) null else d.addressOf(0),
                        data.size.toULong(),
                        o.addressOf(0),
                    )
                }
            }
        }
        return out
    }

    actual fun hkdfSha256(
        ikm: ByteArray,
        salt: ByteArray,
        info: ByteArray,
        length: Int,
    ): ByteArray {
        val effectiveSalt = if (salt.isEmpty()) ByteArray(32) else salt
        val prk = hmacSha256(effectiveSalt, ikm)
        val out = ByteArray(length)
        var t = ByteArray(0)
        var offset = 0
        var counter = 1
        while (offset < length) {
            val input = ByteArray(t.size + info.size + 1)
            t.copyInto(input, 0)
            info.copyInto(input, t.size)
            input[t.size + info.size] = counter.toByte()
            t = hmacSha256(prk, input)
            val take = minOf(t.size, length - offset)
            t.copyInto(out, offset, 0, take)
            offset += take
            counter++
        }
        return out
    }

    actual fun x25519GenerateKeyPair(): Pair<ByteArray, ByteArray> {
        throw UnsupportedOperationException("X25519 key generation unavailable on iOS target")
    }

    actual fun x25519KeyAgreement(privateKey32: ByteArray, publicKey32: ByteArray): ByteArray {
        throw UnsupportedOperationException("X25519 agreement unavailable on iOS target")
    }

    actual fun p256GenerateKeyPair(): Pair<ByteArray, ByteArray> {
        throw UnsupportedOperationException("P-256 key generation unavailable on iOS target")
    }

    actual fun p256PublicKeyFromPrivate(privateKey32: ByteArray): ByteArray {
        throw UnsupportedOperationException("P-256 public key derivation unavailable on iOS target")
    }

    actual fun p256KeyAgreement(privateKey32: ByteArray, peerPublicKey65: ByteArray): ByteArray {
        throw UnsupportedOperationException("P-256 agreement unavailable on iOS target")
    }

    actual fun aes128GcmSeal(
        key16: ByteArray,
        nonce12: ByteArray,
        plaintext: ByteArray,
        aad: ByteArray,
    ): ByteArray {
        throw UnsupportedOperationException("AES-128-GCM seal unavailable on iOS target")
    }

    actual fun aes128GcmOpen(
        key16: ByteArray,
        nonce12: ByteArray,
        ciphertextWithTag: ByteArray,
        aad: ByteArray,
    ): ByteArray? = null

    actual fun aes256GcmSeal(
        key32: ByteArray,
        nonce12: ByteArray,
        plaintext: ByteArray,
        aad: ByteArray,
    ): ByteArray {
        throw UnsupportedOperationException("AES-256-GCM seal unavailable on iOS target")
    }

    actual fun aes256GcmOpen(
        key32: ByteArray,
        nonce12: ByteArray,
        ciphertextWithTag: ByteArray,
        aad: ByteArray,
    ): ByteArray? = null

    actual fun randomBytes(count: Int): ByteArray {
        val out = ByteArray(count)
        if (count > 0) {
            out.usePinned { pinned ->
                val status = SecRandomCopyBytes(kSecRandomDefault, count.toULong(), pinned.addressOf(0))
                check(status == errSecSuccess) { "SecRandomCopyBytes failed: $status" }
            }
        }
        return out
    }

    actual fun base64Encode(data: ByteArray): String {
        val nsData = data.usePinned { pinned ->
            NSData.create(bytes = pinned.addressOf(0), length = data.size.toULong())
        }
        return nsData.base64EncodedStringWithOptions(0u)
    }

    actual fun base64Decode(text: String): ByteArray {
        val nsData = NSData.create(base64EncodedString = text.trim(), options = 0u)
            ?: throw IllegalArgumentException("invalid base64")
        val len = nsData.length.toInt()
        val out = ByteArray(len)
        if (len > 0) {
            out.usePinned { pinned ->
                memcpy(pinned.addressOf(0), nsData.bytes, nsData.length)
            }
        }
        return out
    }

    actual fun base64UrlEncode(data: ByteArray): String =
        base64Encode(data).replace('+', '-').replace('/', '_').trimEnd('=')

    actual fun base64UrlDecode(text: String): ByteArray {
        val normalized = text.trim().replace('-', '+').replace('_', '/')
        val pad = (4 - (normalized.length % 4)) % 4
        return base64Decode(normalized + "=".repeat(pad))
    }
}
