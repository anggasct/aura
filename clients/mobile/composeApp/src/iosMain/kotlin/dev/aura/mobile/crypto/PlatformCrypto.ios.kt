package dev.aura.mobile.crypto

import kotlinx.cinterop.ExperimentalForeignApi
import kotlinx.cinterop.addressOf
import kotlinx.cinterop.usePinned
import platform.CommonCrypto.CC_SHA256
import platform.CommonCrypto.CC_SHA256_DIGEST_LENGTH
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
        val nsData = NSData.create(base64EncodedString = text, options = 0u)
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
}
