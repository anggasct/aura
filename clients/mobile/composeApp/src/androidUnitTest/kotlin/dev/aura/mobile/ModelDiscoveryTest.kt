package dev.aura.mobile

import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.DiscoverModelsRequest
import dev.aura.mobile.protocol.DiscoverModelsResponse
import dev.aura.mobile.protocol.DiscoveredModel
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnlockSignature
import dev.aura.mobile.ui.state.ModelDiscoveryHelpers
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ModelDiscoveryTest {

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

    private class NoopKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey("ed25519", "AAAA")
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature = UnlockSignature("ed25519", "AAAA")
        override suspend fun deleteUnlockKey() {}
    }

    @Test
    fun dtoWireSerializationMatchesGoBackendContract() {
        val req = DiscoverModelsRequest(
            provider = "router9",
            protocol = "openai_chat_compat",
            baseUrl = "https://router9.example/v1",
            credentialRef = "vault://router9_key",
            transientCredential = "sk-temp",
        )
        val encoded = AuraWireJson.encodeToString(DiscoverModelsRequest.serializer(), req)
        val obj = Json.parseToJsonElement(encoded).jsonObject
        assertEquals("router9", obj["provider"]?.jsonPrimitive?.content)
        assertEquals("openai_chat_compat", obj["protocol"]?.jsonPrimitive?.content)
        assertEquals("https://router9.example/v1", obj["base_url"]?.jsonPrimitive?.content)
        assertEquals("vault://router9_key", obj["credential_ref"]?.jsonPrimitive?.content)
        assertEquals("sk-temp", obj["transient_credential"]?.jsonPrimitive?.content)

        val rawResp = """
            {
              "ok": true,
              "models": [
                {"id": "claude-sonnet-4-5", "display_name": "Claude Sonnet 4.5", "context_tokens": 200000, "owned_by": "anthropic"},
                {"id": "llama3.3:latest"}
              ],
              "latency_ms": 84,
              "status": 200
            }
        """.trimIndent()
        val decoded = AuraWireJson.decodeFromString(DiscoverModelsResponse.serializer(), rawResp)
        assertTrue(decoded.ok)
        assertEquals(84L, decoded.latencyMs)
        assertEquals(200, decoded.status)
        assertNull(decoded.error)
        assertEquals(2, decoded.models.size)
        assertEquals("claude-sonnet-4-5", decoded.models[0].id)
        assertEquals("Claude Sonnet 4.5", decoded.models[0].displayName)
        assertEquals(200000, decoded.models[0].contextTokens)
        assertEquals("anthropic", decoded.models[0].ownedBy)
        assertEquals("llama3.3:latest", decoded.models[1].id)
        assertEquals(0, decoded.models[1].contextTokens)
    }

    @Test
    fun coordinatorDiscoverModelsPostsEndpointAndDecodesModels() = runTest {
        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
        var capturedPath = ""
        var capturedAuth = ""
        var capturedBody = ""

        val engine = MockEngine { req ->
            capturedPath = req.url.encodedPath
            capturedAuth = req.headers[HttpHeaders.Authorization].orEmpty()
            capturedBody = (req.body as? TextContent)?.text.orEmpty()
            respond(
                content = """{"ok":true,"models":[{"id":"gemini-2.5-pro","display_name":"Gemini 2.5 Pro","context_tokens":1048576,"owned_by":"google"}],"latency_ms":51,"status":200}""",
                status = HttpStatusCode.OK,
                headers = jsonHeaders,
            )
        }

        val paired = PairedDeviceState(
            baseUrl = "http://127.0.0.1:8285",
            serverFingerprint = "sha256:${"a".repeat(64)}",
            deviceId = "dev_owner_1",
            credential = "aura_cred_token",
            deviceName = "Owner Phone",
            publicKeyAlg = "ed25519",
            capabilities = listOf("chat", "config_admin"),
        )
        val coordinator = ConfigControlCoordinator(AuraApiClient(engine), NoopKeyStore(), FakeCredStore(paired))

        val res = coordinator.discoverModels(
            DiscoverModelsRequest(
                provider = "gemini",
                credentialRef = "vault://gemini_api_key",
            ),
        )
        assertEquals("/v1/app/config/discover-models", capturedPath)
        assertEquals("Bearer aura_cred_token", capturedAuth)
        assertTrue(capturedBody.contains("\"provider\":\"gemini\""))
        assertTrue(capturedBody.contains("\"credential_ref\":\"vault://gemini_api_key\""))
        assertTrue(res.ok)
        assertEquals(1, res.models.size)
        assertEquals("gemini-2.5-pro", res.models[0].id)
        assertEquals(1048576, res.models[0].contextTokens)
    }

    @Test
    fun formHelpersBuildRequestsFilterAndApplySelection() {
        val presetReq = ModelDiscoveryHelpers.buildRequest(
            standaloneMode = false,
            providerId = "router9",
            protocol = "openai_chat_compat",
            baseUrlOverride = "",
            apiKeyRef = "vault://router9_key",
        )
        assertEquals("router9", presetReq.provider)
        assertNull(presetReq.protocol)
        assertNull(presetReq.baseUrl)
        assertEquals("vault://router9_key", presetReq.credentialRef)

        val localReq = ModelDiscoveryHelpers.buildRequest(
            standaloneMode = true,
            providerId = "anthropic",
            protocol = "openai_chat_compat",
            baseUrlOverride = "",
            apiKeyRef = "",
        )
        assertNull(localReq.provider)
        assertEquals("openai_chat_compat", localReq.protocol)
        assertEquals("http://127.0.0.1:11434/v1", localReq.baseUrl)
        assertNull(localReq.credentialRef)

        val catalog = listOf(
            DiscoveredModel(id = "anthropic/claude-sonnet-4-5", displayName = "Claude Sonnet 4.5", contextTokens = 200000, ownedBy = "anthropic"),
            DiscoveredModel(id = "openai/gpt-5", displayName = "GPT-5", contextTokens = 256000, ownedBy = "openai"),
            DiscoveredModel(id = "llama3.3:latest", ownedBy = "ollama"),
        )
        val filtered = ModelDiscoveryHelpers.filterModels(catalog, "sonnet")
        assertEquals(1, filtered.size)
        assertEquals("anthropic/claude-sonnet-4-5", filtered[0].id)
        assertEquals(3, ModelDiscoveryHelpers.filterModels(catalog, "   ").size)

        val (pickedId, pickedCtx) = ModelDiscoveryHelpers.applySelection("128000", catalog[1])
        assertEquals("openai/gpt-5", pickedId)
        assertEquals("256000", pickedCtx)

        val (ollamaId, preservedCtx) = ModelDiscoveryHelpers.applySelection("128000", catalog[2])
        assertEquals("llama3.3:latest", ollamaId)
        assertEquals("128000", preservedCtx)

        assertEquals("200k ctx", ModelDiscoveryHelpers.formatContextTokensBadge(200000))
        assertEquals("1M ctx", ModelDiscoveryHelpers.formatContextTokensBadge(1000000))
        assertNull(ModelDiscoveryHelpers.formatContextTokensBadge(0))
        assertFalse(DiscoverModelsResponse(ok = false, error = "Unauthorized").ok)
    }
}
