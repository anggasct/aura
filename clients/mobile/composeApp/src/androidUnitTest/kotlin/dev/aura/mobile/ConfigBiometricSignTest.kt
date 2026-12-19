package dev.aura.mobile

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.protocol.TestConnectionRequest
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnlockSignature
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonObject
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class ConfigBiometricSignTest {

    private class FakeCredStore(var state: PairedDeviceState) : SecureCredentialStore {
        override suspend fun load(): PairedDeviceState = state
        override suspend fun save(state: PairedDeviceState) { this.state = state }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {}
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {}
        override suspend fun wipeAll() {}
    }

    private class CapturingKeyStore : HardwareKeyStore {
        var lastSignedMessage: ByteArray? = null
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey("ed25519", "AAAA")
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature {
            lastSignedMessage = canonicalMessage.copyOf()
            return UnlockSignature("ed25519", "YmFzZTY0X3NpZ25hdHVyZQ==")
        }
        override suspend fun deleteUnlockKey() {}
    }

    @Test
    fun signsCanonicalApplyV1Challenge() = runTest {
        val patchA = buildJsonObject {
            put("z_note", "a < b & c > d")
            put("cap", 10.0)
            putJsonObject("models") {
                put("provider", "anthropic")
                put("base_url", "https://api.anthropic.com")
            }
        }
        val patchB = buildJsonObject {
            putJsonObject("models") {
                put("base_url", "https://api.anthropic.com")
                put("provider", "anthropic")
            }
            put("cap", 10)
            put("z_note", "a < b & c > d")
        }
        val canonicalA = AuraCrypto.canonicalConfigJson(patchA)
        val canonicalB = AuraCrypto.canonicalConfigJson(patchB)
        assertEquals(
            """{"cap":10,"models":{"base_url":"https://api.anthropic.com","provider":"anthropic"},"z_note":"a < b & c > d"}""",
            canonicalA,
        )
        assertEquals(canonicalA, canonicalB)
        val digest = AuraCrypto.canonicalConfigSha256(patchA)
        assertEquals(64, digest.length)

        val nonce = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
        val deviceId = "dev_owner_42"
        val baseRev = 7L
        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
        var capturedChallengeDigest = ""
        var capturedProbeBody = ""

        val engine = MockEngine { req ->
            val bodyText = (req.body as? TextContent)?.text.orEmpty()
            when (req.url.encodedPath) {
                "/v1/app/config/challenge" -> {
                    val body = Json.parseToJsonElement(bodyText).jsonObject
                    capturedChallengeDigest = body["payload_sha256"]!!.jsonPrimitive.content
                    respond(
                        content = """{"nonce":"$nonce","domain":"aura-config-apply-v1","device_id":"$deviceId","action_kind":"config_apply","base_revision":$baseRev,"payload_sha256":"$capturedChallengeDigest","expires_at":"2026-12-19T12:01:00Z"}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                "/v1/app/config/test-connection" -> {
                    capturedProbeBody = bodyText
                    respond(
                        content = """{"ok":true,"status":200,"latency_ms":12,"message":"ok"}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                else -> error("Unexpected path: ${req.url.encodedPath}")
            }
        }

        val paired = PairedDeviceState(
            baseUrl = "http://127.0.0.1:8285",
            serverFingerprint = "sha256:${"a".repeat(64)}",
            deviceId = deviceId,
            credential = "aura_dev_cred",
            deviceName = "Owner Phone",
            publicKeyAlg = "ed25519",
            capabilities = listOf("chat", "config_admin"),
        )
        val keyStore = CapturingKeyStore()
        val coordinator = ConfigControlCoordinator(AuraApiClient(engine), keyStore, FakeCredStore(paired))

        val proof = coordinator.signConfigAction(
            actionKind = "config_apply",
            baseRevision = baseRev,
            payloadForDigest = patchA,
            promptTitle = "Confirm Config Change",
            promptSubtitle = "Verify hardware proof",
        )

        assertEquals(digest, capturedChallengeDigest)
        assertEquals(nonce, proof.nonce)
        assertEquals("ed25519", proof.sigFormat)
        assertEquals("YmFzZTY0X3NpZ25hdHVyZQ==", proof.signature)

        val expectedPayload = "aura-config-apply-v1\u0000$deviceId\u0000$nonce\u0000$baseRev\u0000$digest".encodeToByteArray()
        assertArrayEquals(expectedPayload, keyStore.lastSignedMessage)

        val probeRes = coordinator.testConnection(
            request = TestConnectionRequest(
                kind = "models",
                provider = "ollama",
                baseUrl = "http://127.0.0.1:11434/v1",
                allowPrivateEndpoint = true,
            ),
            baseRevision = baseRev,
        )
        assertTrue(probeRes.ok)
        assertTrue(capturedProbeBody.contains("\"allow_private_endpoint\":true"))
        assertTrue(capturedProbeBody.contains("\"signature\":\"YmFzZTY0X3NpZ25hdHVyZQ==\""))
    }
}
