package dev.aura.mobile

import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.domain.LlmProviderPreset
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.protocol.TestConnectionRequest
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnlockSignature
import dev.aura.mobile.ui.state.ConfigPatchBuilders
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class SetupWizardFlowTest {

    private class FakeCredStore(var state: PairedDeviceState? = null) : SecureCredentialStore {
        override suspend fun load(): PairedDeviceState? = state
        override suspend fun save(state: PairedDeviceState) { this.state = state }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
            state = state?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
        }
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {}
        override suspend fun wipeAll() { state = null }
    }

    private class FakeKeyStore : HardwareKeyStore {
        val signedMessages = mutableListOf<ByteArray>()
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey(
            algorithm = "ed25519",
            publicKeyB64 = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
        )
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature {
            signedMessages.add(canonicalMessage)
            return UnlockSignature(sigFormat = "ed25519", signatureB64 = "c2lnX3ZhbGlkX2Jhc2U2NA==")
        }
        override suspend fun deleteUnlockKey() {}
    }

    @Test
    fun completesFourStepOnboarding() = runTest {
        val fp = "sha256:${"a".repeat(64)}"
        val setupToken = "b".repeat(64)
        val setupUri = "aura://setup?url=http%3A%2F%2F127.0.0.1%3A8285&fp=$fp&token=$setupToken"
        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())

        val seenEndpoints = mutableListOf<String>()
        var capturedClaimToken = ""
        var capturedClaimCaps = emptyList<String>()
        var capturedSecretBody = ""
        var capturedApplyBody = ""

        val engine = MockEngine { req ->
            val path = req.url.encodedPath
            val bodyText = (req.body as? TextContent)?.text.orEmpty()
            seenEndpoints.add("${req.method.value} $path")
            when (path) {
                "/v1/app/setup/status" -> respond(
                    content = """{"unclaimed":true,"server_fingerprint":"$fp","protocol_version":1,"listen_address":"127.0.0.1:8285"}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/setup/claim" -> {
                    val obj = Json.parseToJsonElement(bodyText).jsonObject
                    capturedClaimToken = obj["setup_token"]!!.jsonPrimitive.content
                    capturedClaimCaps = obj["requested_capabilities"]!!.jsonArray.map { it.jsonPrimitive.content }
                    respond(
                        content = """{"device_id":"dev_owner_1","owner_id":"owner","credential":"aura_dev_dev_owner_1_secret","capabilities":["approvals","chat","config_admin","notifications","voice","vision","canvas","nodes"],"server_fingerprint":"$fp","protocol_version":1}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                "/v1/app/config" -> respond(
                    content = """{"active_revision":0,"global_revision":0,"node_local_revision":0,"config_mode":"ui","safe_mode":false,"pending_restart":false,"pending_restart_fields":[],"etag":"\"rev0\"","config":{},"provenance":{}}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/config/challenge" -> respond(
                    content = """{"nonce":"${"c".repeat(64)}","domain":"aura-config-apply-v1","device_id":"dev_owner_1","action_kind":"secret_write","base_revision":0,"payload_sha256":"${"d".repeat(64)}","expires_at":"2026-12-19T12:01:00Z"}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/secrets" -> {
                    capturedSecretBody = bodyText
                    val obj = Json.parseToJsonElement(bodyText).jsonObject
                    val secretName = obj["name"]!!.jsonPrimitive.content
                    assertEquals("global", obj["mesh_scope"]!!.jsonPrimitive.content)
                    assertTrue(obj["unlock_proof"]!!.jsonObject["signature"]!!.jsonPrimitive.content.isNotBlank())
                    respond(
                        content = """{"name":"$secretName","configured":true,"fingerprint":"sha256:11223344","key_version":1,"mesh_scope":"global","updated_at":"2026-12-19T12:00:00Z","updated_by":"device:dev_owner_1"}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                "/v1/app/config/test-connection" -> respond(
                    content = """{"ok":true,"status":200,"latency_ms":42,"message":"ok"}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/config/validate" -> respond(
                    content = """{"valid":true,"tier_required":1,"biometric_required":true,"biometric_reasons":["models.definitions.claude-sonnet-4-5.base_url"],"restart_required":false,"canonical_patch_sha256":"${"e".repeat(64)}","diff":[{"path":"models.definitions.claude-sonnet-4-5.base_url","pointer":"/models/definitions/claude-sonnet-4-5/base_url","tier":1,"biometric":"sensitive","reload":"hot"}]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/config/apply" -> {
                    capturedApplyBody = bodyText
                    respond(
                        content = """{"revision":1,"active_revision":1,"global_revision":1,"node_local_revision":0,"tier_applied":1,"restart_required":false,"pending_restart":false,"pending_restart_fields":[],"biometric_verified":true,"reloaded_subsystems":["models","agents","security"]}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                else -> error("Unexpected path: $path")
            }
        }

        val credStore = FakeCredStore()
        val keyStore = FakeKeyStore()
        val coordinator = ConfigControlCoordinator(AuraApiClient(engine), keyStore, credStore)

        val paired = coordinator.claimSetupOwner(setupUri, "Owner Pixel", "android")
        assertEquals(setupToken, capturedClaimToken)
        assertTrue("config_admin" in capturedClaimCaps)
        assertTrue("voice" in capturedClaimCaps)
        assertEquals("dev_owner_1", paired.deviceId)
        assertTrue("config_admin" in paired.capabilities)

        val preset = LlmProviderPreset.ALL.first()
        val secretMeta = coordinator.putSecret(preset.secretName, "sk-ant-test-key", baseRevision = 0)
        assertEquals("anthropic_api_key", secretMeta.name)
        assertTrue(capturedSecretBody.contains("\"mesh_scope\":\"global\""))

        val probe = coordinator.testConnection(
            TestConnectionRequest(
                kind = "models",
                provider = preset.id,
                baseUrl = preset.defaultBaseUrl,
                credentialRef = "vault://${preset.secretName}",
            ),
        )
        assertTrue(probe.ok)

        val providerPatch = ConfigPatchBuilders.buildProviderAndModelPatch(
            providerId = preset.id,
            modelId = preset.defaultModel,
            baseUrl = preset.defaultBaseUrl,
            secretRef = "vault://${preset.secretName}",
        )
        val personaPatch = ConfigPatchBuilders.buildPersonaInlineSoulAndBudgetPatch(
            personaId = "main",
            personaName = "Aura",
            inlineSoul = "You are Aura, calm and concise.",
            budgetTokens = 48000,
        )
        val safetyPatch = ConfigPatchBuilders.buildSecurityAndReviewerPatch(approvalMode = "auto_safe")

        coordinator.putSecret("telegram_bot_token", "123456:ABC-DEF", baseRevision = 0)
        val channelPatch = ConfigPatchBuilders.buildChannelPatch(
            channelKind = "telegram",
            enabled = true,
            tokenSecretRef = "vault://telegram_bot_token",
        )
        val appPersistPatch = ConfigPatchBuilders.buildAppChannelPersistPatch(paired.baseUrl)
        val combined = ConfigPatchBuilders.mergePatches(providerPatch, personaPatch, safetyPatch, channelPatch, appPersistPatch)
        val applied = coordinator.applyPatch(baseRevision = 0, patch = combined, reason = "initial onboarding")

        assertEquals(1L, applied.revision)
        assertTrue(applied.biometricVerified)
        assertTrue(capturedApplyBody.contains("\"api_key_ref\":\"vault://anthropic_api_key\""))
        assertTrue(capturedApplyBody.contains("\"candidates\":[\"primary\"]"))
        assertTrue(capturedApplyBody.contains("\"soul\":\"You are Aura, calm and concise.\""))
        assertTrue(capturedApplyBody.contains("\"soul_file\":\"\""))
        assertTrue(capturedApplyBody.contains("\"budget_tokens\":48000"))
        assertTrue(capturedApplyBody.contains("\"bot_token_ref\":\"vault://telegram_bot_token\""))
        assertTrue(capturedApplyBody.contains("\"public_base_url\":\"http://127.0.0.1:8285\""))
        assertTrue(seenEndpoints.contains("POST /v1/app/setup/claim"))
        assertTrue(seenEndpoints.contains("POST /v1/app/config/apply"))
    }
}
