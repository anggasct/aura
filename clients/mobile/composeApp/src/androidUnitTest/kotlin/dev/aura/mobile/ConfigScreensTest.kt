package dev.aura.mobile

import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.network.AuraApiClient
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
import kotlinx.serialization.json.int
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.long
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class ConfigScreensTest {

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

    private class FakeKeyStore : HardwareKeyStore {
        var signCount = 0
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey("ed25519", "AAAA")
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature {
            signCount++
            return UnlockSignature("ed25519", "c2lnX29r")
        }
        override suspend fun deleteUnlockKey() {}
    }

    @Test
    fun editsModelsPersonasSoulBudgetSecretsAndQuietHours() = runTest {
        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
        val appliedPatches = mutableListOf<String>()
        var currentRev = 1L

        val engine = MockEngine { req ->
            val path = req.url.encodedPath
            val bodyText = (req.body as? TextContent)?.text.orEmpty()
            when {
                path == "/v1/app/config/validate" -> respond(
                    content = """{"valid":true,"tier_required":1,"biometric_required":false,"restart_required":false,"canonical_patch_sha256":"${"1".repeat(64)}","diff":[]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                path == "/v1/app/config/apply" -> {
                    appliedPatches.add(bodyText)
                    currentRev++
                    respond(
                        content = """{"revision":$currentRev,"active_revision":$currentRev,"global_revision":$currentRev,"node_local_revision":0,"tier_applied":1,"restart_required":false,"pending_restart":false,"pending_restart_fields":[],"biometric_verified":false,"reloaded_subsystems":["models","agents","broadcast","usage"]}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                path == "/v1/app/config/challenge" -> respond(
                    content = """{"nonce":"${"f".repeat(64)}","domain":"aura-config-apply-v1","device_id":"dev_1","action_kind":"secret_write","base_revision":$currentRev,"payload_sha256":"${"2".repeat(64)}","expires_at":"2026-12-19T12:01:00Z"}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                path == "/v1/app/secrets" && req.method.value == "POST" -> respond(
                    content = """{"name":"openai_api_key","configured":true,"fingerprint":"sha256:abcd1234","key_version":2,"mesh_scope":"global","updated_at":"2026-12-19T12:00:00Z","updated_by":"device:dev_1"}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                path == "/v1/app/secrets" && req.method.value == "GET" -> respond(
                    content = """{"secrets":[{"name":"openai_api_key","configured":true,"fingerprint":"sha256:abcd1234","key_version":2,"mesh_scope":"global","updated_at":"2026-12-19T12:00:00Z","updated_by":"device:dev_1"}]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                else -> error("Unexpected request: ${req.method.value} $path")
            }
        }

        val paired = PairedDeviceState(
            baseUrl = "http://127.0.0.1:8285",
            serverFingerprint = "sha256:${"a".repeat(64)}",
            deviceId = "dev_1",
            credential = "aura_dev_dev_1_cred",
            deviceName = "Owner Phone",
            publicKeyAlg = "ed25519",
            capabilities = listOf("chat", "config_admin"),
        )
        val keyStore = FakeKeyStore()
        val coordinator = ConfigControlCoordinator(AuraApiClient(engine), keyStore, FakeCredStore(paired))

        val modelsPatch = ConfigPatchBuilders.buildProviderAndModelPatch(
            providerId = "openai",
            modelId = "gpt-5",
            baseUrl = "https://api.openai.com/v1",
            secretRef = "vault://openai_api_key",
            dailySpendCapUsd = 15.0,
            monthlySpendCapUsd = 200.0,
            fallbackOrder = listOf("gpt-5", "claude-sonnet-4-5"),
        )
        assertEquals(
            15_000_000L,
            modelsPatch["usage"]!!.jsonObject["daily_budget_micros"]!!.jsonPrimitive.long,
        )
        val defs = modelsPatch["models"]!!.jsonObject["definitions"]!!.jsonObject
        assertEquals(setOf("primary"), defs.keys)
        assertEquals(
            "vault://openai_api_key",
            defs["primary"]!!.jsonObject["api_key_ref"]!!.jsonPrimitive.content,
        )
        val routes = modelsPatch["model_routes"]!!.jsonObject
        assertEquals(setOf("default", "primary", "auxiliary"), routes.keys)
        val res1 = coordinator.applyPatch(baseRevision = 1L, patch = modelsPatch, reason = "models & budget")
        assertEquals(2L, res1.revision)

        val personaPatch = ConfigPatchBuilders.buildPersonaInlineSoulAndBudgetPatch(
            personaId = "main",
            personaName = "Aura Chief",
            inlineSoul = "Always verify facts and keep responses concise.",
            budgetTokens = 64000,
            modelRoute = "default",
        )
        val defObj = personaPatch["agents"]!!.jsonObject["definitions"]!!.jsonArray.first().jsonObject
        assertEquals("", defObj["soul_file"]!!.jsonPrimitive.content)
        assertEquals("Always verify facts and keep responses concise.", defObj["soul"]!!.jsonPrimitive.content)
        assertEquals(64000, defObj["limits"]!!.jsonObject["budget_tokens"]!!.jsonPrimitive.int)
        val res2 = coordinator.applyPatch(baseRevision = 2L, patch = personaPatch, reason = "persona soul & budget")
        assertEquals(3L, res2.revision)

        val secretMeta = coordinator.putSecret("openai_api_key", "sk-live-secret", baseRevision = 3L)
        assertEquals("sha256:abcd1234", secretMeta.fingerprint)
        assertEquals(1, keyStore.signCount)
        val listedSecrets = coordinator.listSecrets()
        assertEquals(1, listedSecrets.size)

        val broadcastPatch = ConfigPatchBuilders.buildBroadcastQuietHoursPatch(
            timezone = "Asia/Jakarta",
            quietHoursEnabled = true,
            quietHoursStart = "22:30",
            quietHoursEnd = "06:30",
            maxDigestItems = 25,
            maxDeliveryAge = "12h",
        )
        val res3 = coordinator.applyPatch(baseRevision = 3L, patch = broadcastPatch, reason = "quiet hours")
        assertEquals(4L, res3.revision)
        assertTrue(appliedPatches.last().contains("\"timezone\":\"Asia/Jakarta\""))
        assertTrue(appliedPatches.last().contains("\"max_digest_items\":25"))
        assertTrue(appliedPatches.last().contains("\"start\":\"22:30\""))
    }
}
