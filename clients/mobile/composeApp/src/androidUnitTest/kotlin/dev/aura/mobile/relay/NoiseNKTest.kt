package dev.aura.mobile.relay

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.IdentityVerificationException
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.IdentityProof
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import org.bouncycastle.crypto.params.Ed25519PrivateKeyParameters
import org.bouncycastle.crypto.signers.Ed25519Signer
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.io.File

class NoiseNKTest {

    @Serializable
    private data class GoldenNoiseVectors(
        @SerialName("protocol_name") val protocolName: String,
        @SerialName("route_id") val routeId: String,
        @SerialName("ed25519_seed_hex") val ed25519SeedHex: String,
        @SerialName("ed25519_pubkey_hex") val ed25519PubkeyHex: String,
        @SerialName("responder_static_priv_hex") val responderStaticPrivHex: String,
        @SerialName("responder_static_pub_hex") val responderStaticPubHex: String,
        @SerialName("x25519_binding_sig_b64") val x25519BindingSigB64: String,
        @SerialName("initiator_ephemeral_priv_hex") val initiatorEphemeralPrivHex: String,
        @SerialName("initiator_ephemeral_pub_hex") val initiatorEphemeralPubHex: String,
        @SerialName("responder_ephemeral_priv_hex") val responderEphemeralPrivHex: String,
        @SerialName("responder_ephemeral_pub_hex") val responderEphemeralPubHex: String,
        @SerialName("prologue_hex") val prologueHex: String,
        @SerialName("msg1_hex") val msg1Hex: String,
        @SerialName("msg2_hex") val msg2Hex: String,
        @SerialName("handshake_hash_hex") val handshakeHashHex: String,
        @SerialName("c2d_key_hex") val c2dKeyHex: String,
        @SerialName("d2c_key_hex") val d2cKeyHex: String,
        @SerialName("transport_c2d_n0_plaintext_hex") val transportC2dN0PlaintextHex: String,
        @SerialName("transport_c2d_n0_ciphertext_hex") val transportC2dN0CiphertextHex: String,
        @SerialName("transport_d2c_n0_plaintext_hex") val transportD2cN0PlaintextHex: String,
        @SerialName("transport_d2c_n0_ciphertext_hex") val transportD2cN0CiphertextHex: String,
        @SerialName("rekey_threshold") val rekeyThreshold: Long,
        @SerialName("transport_c2d_pre_rekey_n_minus_1_plaintext_hex") val transportC2dPreRekeyPlaintextHex: String,
        @SerialName("transport_c2d_pre_rekey_n_minus_1_ciphertext_hex") val transportC2dPreRekeyCiphertextHex: String,
        @SerialName("c2d_post_rekey_key_hex") val c2dPostRekeyKeyHex: String,
        @SerialName("transport_c2d_post_rekey_n0_plaintext_hex") val transportC2dPostRekeyN0PlaintextHex: String,
        @SerialName("transport_c2d_post_rekey_n0_ciphertext_hex") val transportC2dPostRekeyN0CiphertextHex: String,
    )

    private fun loadGoldenVectors(): GoldenNoiseVectors {
        var dir: File? = File(System.getProperty("user.dir") ?: ".").canonicalFile
        repeat(8) {
            val candidate = dir?.let { File(it, "testdata/golden/relay-noise-nk-vectors.json") }
            if (candidate != null && candidate.isFile) {
                return AuraWireJson.decodeFromString(GoldenNoiseVectors.serializer(), candidate.readText())
            }
            dir = dir?.parentFile
        }
        error("Unable to locate testdata/golden/relay-noise-nk-vectors.json from ${System.getProperty("user.dir")}")
    }

    @Test
    fun goldenVectorsMatchGoImplementationByteForByte() {
        val v = loadGoldenVectors()
        assertEquals(NoiseNKConstants.PROTOCOL_NAME, v.protocolName)
        assertEquals(NoiseNKConstants.REKEY_THRESHOLD, v.rekeyThreshold)

        val edPub = HexCodec.decodeLower(v.ed25519PubkeyHex)
        val derivedRouteId = RelayProtocol.deriveRouteId(edPub)
        assertEquals(v.routeId, derivedRouteId)

        val rsPriv = HexCodec.decodeLower(v.responderStaticPrivHex)
        val rsPub = HexCodec.decodeLower(v.responderStaticPubHex)
        val bindSig = PlatformCrypto.base64Decode(v.x25519BindingSigB64)
        assertTrue(RelayProtocol.verifyRelayX25519Binding(edPub, v.routeId, rsPub, bindSig))

        val iePriv = HexCodec.decodeLower(v.initiatorEphemeralPrivHex)
        val iePub = HexCodec.decodeLower(v.initiatorEphemeralPubHex)
        val rePriv = HexCodec.decodeLower(v.responderEphemeralPrivHex)
        val rePub = HexCodec.decodeLower(v.responderEphemeralPubHex)

        val initiator = NoiseNKInitiator(
            routeId = v.routeId,
            responderStaticPub = rsPub,
            ephemeralKeyPair = iePub to iePriv,
        )
        val responder = NoiseNKResponder(
            routeId = v.routeId,
            staticPub = rsPub,
            staticPriv = rsPriv,
            ephemeralKeyPair = rePub to rePriv,
        )

        val msg1 = initiator.writeMsg1()
        assertEquals(v.msg1Hex, HexCodec.encodeLower(msg1))

        responder.readMsg1(msg1)
        val (msg2, respSession) = responder.writeMsg2()
        assertEquals(v.msg2Hex, HexCodec.encodeLower(msg2))

        val initSession = initiator.readMsg2(msg2)
        assertEquals(v.handshakeHashHex, HexCodec.encodeLower(initSession.handshakeHash()))
        assertEquals(v.handshakeHashHex, HexCodec.encodeLower(respSession.handshakeHash()))

        val initC2dKey = initSession.send.keyCopy()
        val initD2cKey = initSession.recv.keyCopy()
        val respD2cKey = respSession.send.keyCopy()
        val respC2dKey = respSession.recv.keyCopy()
        assertNotNull(initC2dKey)
        assertNotNull(initD2cKey)
        assertEquals(v.c2dKeyHex, HexCodec.encodeLower(requireNotNull(initC2dKey)))
        assertEquals(v.d2cKeyHex, HexCodec.encodeLower(requireNotNull(initD2cKey)))
        assertEquals(v.d2cKeyHex, HexCodec.encodeLower(requireNotNull(respD2cKey)))
        assertEquals(v.c2dKeyHex, HexCodec.encodeLower(requireNotNull(respC2dKey)))

        val c2dPlain0 = HexCodec.decodeLower(v.transportC2dN0PlaintextHex)
        val c2dCipher0 = initSession.send.encrypt(c2dPlain0)
        assertEquals(v.transportC2dN0CiphertextHex, HexCodec.encodeLower(c2dCipher0))
        assertArrayEquals(c2dPlain0, respSession.recv.decrypt(c2dCipher0))

        val d2cPlain0 = HexCodec.decodeLower(v.transportD2cN0PlaintextHex)
        val d2cCipher0 = respSession.send.encrypt(d2cPlain0)
        assertEquals(v.transportD2cN0CiphertextHex, HexCodec.encodeLower(d2cCipher0))
        assertArrayEquals(d2cPlain0, initSession.recv.decrypt(d2cCipher0))

        initSession.send.advanceNonceForTest(v.rekeyThreshold - 1L)
        respSession.recv.advanceNonceForTest(v.rekeyThreshold - 1L)

        val preRekeyPlain = HexCodec.decodeLower(v.transportC2dPreRekeyPlaintextHex)
        val preRekeyCipher = initSession.send.encrypt(preRekeyPlain)
        assertEquals(v.transportC2dPreRekeyCiphertextHex, HexCodec.encodeLower(preRekeyCipher))
        assertArrayEquals(preRekeyPlain, respSession.recv.decrypt(preRekeyCipher))

        assertEquals(0L, initSession.send.nonce())
        assertEquals(1L, initSession.send.rekeyCount())
        assertEquals(0L, respSession.recv.nonce())
        assertEquals(1L, respSession.recv.rekeyCount())
        assertEquals(v.c2dPostRekeyKeyHex, HexCodec.encodeLower(requireNotNull(initSession.send.keyCopy())))
        assertEquals(v.c2dPostRekeyKeyHex, HexCodec.encodeLower(requireNotNull(respSession.recv.keyCopy())))

        val postRekeyPlain = HexCodec.decodeLower(v.transportC2dPostRekeyN0PlaintextHex)
        val postRekeyCipher = initSession.send.encrypt(postRekeyPlain)
        assertEquals(v.transportC2dPostRekeyN0CiphertextHex, HexCodec.encodeLower(postRekeyCipher))
        assertArrayEquals(postRekeyPlain, respSession.recv.decrypt(postRekeyCipher))

        initSession.zero()
        respSession.zero()
        assertTrue(initSession.send.isZeroed())
        assertTrue(initSession.recv.isZeroed())
        assertNull(initSession.send.keyCopy())
        try {
            initSession.send.encrypt(byteArrayOf(1, 2, 3))
            fail("expected zeroed cipher state to reject encrypt")
        } catch (_: RelayProtocolException) {
        }
    }

    @Test
    fun rejectsTamperedFramesWrongRpkAndBadBindingSignatures() {
        val v = loadGoldenVectors()
        val edPub = HexCodec.decodeLower(v.ed25519PubkeyHex)
        val rsPriv = HexCodec.decodeLower(v.responderStaticPrivHex)
        val rsPub = HexCodec.decodeLower(v.responderStaticPubHex)
        val bindSig = PlatformCrypto.base64Decode(v.x25519BindingSigB64)

        val badSig = bindSig.copyOf().also { it[0] = (it[0].toInt() xor 0xFF).toByte() }
        assertFalse(RelayProtocol.verifyRelayX25519Binding(edPub, v.routeId, rsPub, badSig))
        assertFalse(RelayProtocol.verifyRelayX25519Binding(edPub, "a".repeat(32), rsPub, bindSig))
        val wrongRpk = rsPub.copyOf().also { it[0] = (it[0].toInt() xor 0x01).toByte() }
        assertFalse(RelayProtocol.verifyRelayX25519Binding(edPub, v.routeId, wrongRpk, bindSig))

        val wrongKeyInitiator = NoiseNKInitiator(v.routeId, wrongRpk)
        val responder = NoiseNKResponder(v.routeId, rsPub, rsPriv, null)
        val msg1WrongRpk = wrongKeyInitiator.writeMsg1()
        try {
            responder.readMsg1(msg1WrongRpk)
            fail("expected responder to reject msg1 encrypted to wrong rpk")
        } catch (_: RelayProtocolException) {
        }

        val goodInit = NoiseNKInitiator(v.routeId, rsPub)
        val goodResp = NoiseNKResponder(v.routeId, rsPub, rsPriv, null)
        val msg1 = goodInit.writeMsg1()
        goodResp.readMsg1(msg1)
        val (msg2, respSess) = goodResp.writeMsg2()
        val initSess = goodInit.readMsg2(msg2)

        val ct = initSess.send.encrypt("hello".encodeToByteArray())
        val tampered = ct.copyOf().also { it[it.lastIndex] = (it[it.lastIndex].toInt() xor 0x01).toByte() }
        try {
            respSess.recv.decrypt(tampered)
            fail("expected tampered transport ciphertext to fail closed")
        } catch (_: RelayProtocolException) {
        }

        try {
            NoiseNKInitiator(v.routeId, ByteArray(32))
            fail("expected all-zero responder static public key to fail closed")
        } catch (_: IllegalArgumentException) {
        }
    }

    @Test
    fun identityProofVerifiesRelayBindingAndRejectsMismatch() {
        val v = loadGoldenVectors()
        val edSeed = HexCodec.decodeLower(v.ed25519SeedHex)
        val edPriv = Ed25519PrivateKeyParameters(edSeed, 0)
        val edPub = HexCodec.decodeLower(v.ed25519PubkeyHex)
        val fp = AuraCrypto.computeFingerprint(edPub)
        val rsPub = HexCodec.decodeLower(v.responderStaticPubHex)
        val rpkB64Url = PlatformCrypto.base64UrlEncode(rsPub)
        val origin = RelayProtocol.relaySyntheticOrigin(v.routeId)
        val nonce = "0123456789abcdef0123456789abcdef"

        val idMsg = AuraCrypto.buildIdentityChallengeMessage(nonce, origin)
        val signer = Ed25519Signer()
        signer.init(true, edPriv)
        signer.update(idMsg, 0, idMsg.size)
        val idSig = signer.generateSignature()

        val proof = IdentityProof(
            protocolVersion = 1,
            fingerprint = fp,
            publicKeyEd25519 = PlatformCrypto.base64Encode(edPub),
            publicBaseUrl = origin,
            nonce = nonce,
            signature = PlatformCrypto.base64Encode(idSig),
            relayRouteId = v.routeId,
            relayStaticX25519B64 = PlatformCrypto.base64Encode(rsPub),
            relayBindingSignatureB64 = v.x25519BindingSigB64,
        )

        AuraCrypto.verifyIdentityProof(
            proof = proof,
            expectedNonceHex = nonce,
            expectedFingerprint = fp,
            expectedBaseUrl = origin,
            expectedRelayRouteId = v.routeId,
            expectedRelayStaticPubKeyB64Url = rpkB64Url,
        )

        try {
            AuraCrypto.verifyIdentityProof(
                proof = proof.copy(relayBindingSignatureB64 = null),
                expectedNonceHex = nonce,
                expectedFingerprint = fp,
                expectedBaseUrl = origin,
                expectedRelayRouteId = v.routeId,
                expectedRelayStaticPubKeyB64Url = rpkB64Url,
            )
            fail("expected missing relay binding signature to fail closed")
        } catch (_: IdentityVerificationException) {
        }

        val tamperedRpk = rsPub.copyOf().also { it[0] = (it[0].toInt() xor 0x55).toByte() }
        try {
            AuraCrypto.verifyIdentityProof(
                proof = proof.copy(relayStaticX25519B64 = PlatformCrypto.base64Encode(tamperedRpk)),
                expectedNonceHex = nonce,
                expectedFingerprint = fp,
                expectedBaseUrl = origin,
                expectedRelayRouteId = v.routeId,
                expectedRelayStaticPubKeyB64Url = PlatformCrypto.base64UrlEncode(tamperedRpk),
            )
            fail("expected forged rpk with original binding signature to fail closed")
        } catch (_: IdentityVerificationException) {
        }
    }

    @Test
    fun adaptiveSha256PowSolvesAndVerifies() = runTest {
        val nonce = ByteArray(32) { it.toByte() }
        val solved = RelayProtocol.solvePow(nonce, 10)
        assertTrue(solved.length in 2..128 && solved.length % 2 == 0)
        assertTrue(RelayProtocol.verifyPow(nonce, solved, 10))
        assertFalse(RelayProtocol.verifyPow(nonce, "ZZ", 10))
        assertFalse(RelayProtocol.verifyPow(nonce, "0000000000000000", 24))
    }
}
