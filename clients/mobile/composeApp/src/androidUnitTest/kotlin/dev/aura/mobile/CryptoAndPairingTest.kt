package dev.aura.mobile

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.CanonicalBaseUrl
import dev.aura.mobile.crypto.IdentityVerificationException
import dev.aura.mobile.crypto.PairingUri
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.protocol.BinaryAudioFrame
import dev.aura.mobile.protocol.IdentityProof
import dev.aura.mobile.protocol.NativeSessionId
import dev.aura.mobile.security.AndroidHardwareKeyStore
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.int
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.bouncycastle.crypto.generators.Ed25519KeyPairGenerator
import org.bouncycastle.crypto.params.Ed25519KeyGenerationParameters
import org.bouncycastle.crypto.params.Ed25519PrivateKeyParameters
import org.bouncycastle.crypto.params.Ed25519PublicKeyParameters
import org.bouncycastle.crypto.signers.Ed25519Signer
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.io.File
import java.security.KeyPairGenerator
import java.security.SecureRandom
import java.security.Signature
import java.security.spec.ECGenParameterSpec

class CryptoAndPairingTest {

    @Test
    fun pairingUriParsesAndNormalizesCanonicalFields() {
        val fp = "sha256:" + "a".repeat(64)
        val raw = "aura://pair?code=abcd2345-efgh6723ijkl4567&fp=$fp&url=https%3A%2F%2FAura.Example.COM%3A443%2Fapi%2F&v=1"
        val parsed = PairingUri.parse(raw)
        assertEquals(1, parsed.version)
        assertEquals("abcd2345-efgh6723ijkl4567", parsed.setupCode)
        assertEquals(fp, parsed.serverFingerprint)
        assertEquals("https://aura.example.com/api", parsed.serverUrl)
    }

    @Test
    fun canonicalBaseUrlMatchesServerRules() {
        assertEquals("https://aura.local", CanonicalBaseUrl.normalize("HTTPS://AURA.LOCAL:443/"))
        assertEquals("http://127.0.0.1:8285", CanonicalBaseUrl.normalize("http://127.0.0.1:8285/"))
        assertEquals("http://example.com", CanonicalBaseUrl.normalize("http://example.com:80"))
    }

    @Test
    fun ed25519IdentityChallengeVerifiesAndFailsClosedOnTampering() {
        val kpg = Ed25519KeyPairGenerator()
        kpg.init(Ed25519KeyGenerationParameters(SecureRandom()))
        val kp = kpg.generateKeyPair()
        val priv = kp.private as Ed25519PrivateKeyParameters
        val pub = kp.public as Ed25519PublicKeyParameters
        val pubBytes = pub.encoded
        val fp = AuraCrypto.computeFingerprint(pubBytes)
        val nonce = "0123456789abcdef0123456789abcdef"
        val baseUrl = "https://aura.example.com"
        val msg = AuraCrypto.buildIdentityChallengeMessage(nonce, baseUrl)

        val signer = Ed25519Signer()
        signer.init(true, priv)
        signer.update(msg, 0, msg.size)
        val sig = signer.generateSignature()

        val proof = IdentityProof(
            protocolVersion = 1,
            fingerprint = fp,
            publicKeyEd25519 = PlatformCrypto.base64Encode(pubBytes),
            publicBaseUrl = "https://AURA.EXAMPLE.COM:443/",
            nonce = nonce,
            signature = PlatformCrypto.base64Encode(sig),
        )

        AuraCrypto.verifyIdentityProof(proof, nonce, fp, baseUrl)

        try {
            AuraCrypto.verifyIdentityProof(proof, nonce, "sha256:" + "0".repeat(64), baseUrl)
            fail("expected fingerprint mismatch to fail closed")
        } catch (_: IdentityVerificationException) {
            // expected
        }

        try {
            AuraCrypto.verifyIdentityProof(proof.copy(nonce = "fedcba9876543210fedcba9876543210"), nonce, fp, baseUrl)
            fail("expected nonce mismatch to fail closed")
        } catch (_: IdentityVerificationException) {
            // expected
        }

        val badSig = sig.copyOf().also { it[0] = (it[0].toInt() xor 0xFF).toByte() }
        try {
            AuraCrypto.verifyIdentityProof(proof.copy(signature = PlatformCrypto.base64Encode(badSig)), nonce, fp, baseUrl)
            fail("expected invalid signature to fail closed")
        } catch (_: IdentityVerificationException) {
            // expected
        }
    }

    @Test
    fun approvalUnlockCanonicalBytesAndEcdsaP256SignVerify() {
        val argDigest = "b".repeat(64)
        val nonce = "c".repeat(64)
        val canonical = AuraCrypto.buildApprovalUnlockMessage(
            tokenId = "tok_123",
            deviceId = "dev_abc123456",
            argumentsDigest = argDigest,
            previewDigest = "",
            nonce = nonce,
            action = "approve",
        )
        val expected = (
            "aura-approval-unlock-v1\u0000tok_123\u0000dev_abc123456\u0000" +
                "$argDigest\u0000\u0000$nonce\u0000approve"
            ).encodeToByteArray()
        assertArrayEquals(expected, canonical)

        val kpg = KeyPairGenerator.getInstance("EC")
        kpg.initialize(ECGenParameterSpec("secp256r1"))
        val kp = kpg.generateKeyPair()
        val signer = Signature.getInstance("SHA256withECDSA")
        signer.initSign(kp.private)
        signer.update(canonical)
        val derSig = signer.sign()

        val verifier = Signature.getInstance("SHA256withECDSA")
        verifier.initVerify(kp.public)
        verifier.update(canonical)
        assertTrue(verifier.verify(derSig))
    }

    @Test
    fun binaryAudioFrameRoundTripAndHeaderLayout() {
        val pcm = byteArrayOf(1, 2, 3, 4, 5, 6)
        val frame = BinaryAudioFrame(
            tag = BinaryAudioFrame.TAG_IN,
            flags = BinaryAudioFrame.FLAG_END_OF_UTTERANCE,
            seq = 0x01020304u,
            codecId = BinaryAudioFrame.CODEC_PCM16_16K_MONO,
            payload = pcm,
        )
        val encoded = BinaryAudioFrame.encode(frame)
        assertEquals(14, encoded.size)
        assertEquals(0x10.toByte(), encoded[0])
        assertEquals(0x02.toByte(), encoded[1])
        assertEquals(0x01.toByte(), encoded[2])
        assertEquals(0x04.toByte(), encoded[5])
        assertEquals(0x00.toByte(), encoded[6])
        assertEquals(0x01.toByte(), encoded[7])

        val decoded = BinaryAudioFrame.decode(encoded)
        assertEquals(frame, decoded)
    }

    @Test
    fun nativeSessionIdGeneratorProducesValidFormat() {
        val id = NativeSessionId.generate("engineer")
        assertTrue(id.startsWith("engineer/app/"))
        assertTrue(NativeSessionId.isValid(id))
        assertFalse(NativeSessionId.isValid("main/discord:123"))
    }

    @Test
    fun pairMatchNumberMatchesSharedGoldenVectorsAndAndroidSpkiStripping() {
        var cur = File(System.getProperty("user.dir") ?: ".").canonicalFile
        var vectorFile: File? = null
        repeat(8) {
            val candidate = File(cur, "testdata/golden/pair-match-vectors.json")
            if (candidate.isFile) {
                vectorFile = candidate
                return@repeat
            }
            cur = cur.parentFile ?: return@repeat
        }
        val file = requireNotNull(vectorFile) { "Unable to locate testdata/golden/pair-match-vectors.json" }
        val root = Json.parseToJsonElement(file.readText()).jsonObject
        assertEquals(1, root["version"]?.jsonPrimitive?.int)
        assertEquals(AuraCrypto.PAIR_MATCH_DOMAIN, root["domain"]?.jsonPrimitive?.content)
        val vectors = root["vectors"]?.jsonArray ?: error("missing vectors array")
        assertTrue(vectors.size >= 6)

        var rawP256Bytes: ByteArray? = null
        var spkiP256Bytes: ByteArray? = null
        for (el in vectors) {
            val obj = el.jsonObject
            val name = obj["name"]?.jsonPrimitive?.content.orEmpty()
            val reqId = obj["request_id"]?.jsonPrimitive?.content.orEmpty()
            val keyAlg = obj["key_alg"]?.jsonPrimitive?.content.orEmpty()
            val pubB64 = obj["public_key_b64"]?.jsonPrimitive?.content.orEmpty()
            val fp = obj["server_fingerprint"]?.jsonPrimitive?.content.orEmpty()
            val expected = obj["expected_number"]?.jsonPrimitive?.content.orEmpty()

            val got = AuraCrypto.computePairMatchNumber(reqId, keyAlg, pubB64, fp)
            assertEquals("mismatch for vector $name", expected, got)

            if (name == "ecdsa_p256_raw") {
                rawP256Bytes = PlatformCrypto.base64Decode(pubB64)
            }
            if (name == "ecdsa_p256_spki_der") {
                spkiP256Bytes = PlatformCrypto.base64Decode(pubB64)
            }
        }

        val stripped = AndroidHardwareKeyStore.stripP256SpkiToRawUncompressed(requireNotNull(spkiP256Bytes))
        assertEquals(65, stripped.size)
        assertArrayEquals(requireNotNull(rawP256Bytes), stripped)
    }
}
