package dev.aura.mobile

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.protocol.DiscoverModelsRequest
import dev.aura.mobile.protocol.OperationDataParser
import dev.aura.mobile.protocol.TestConnectionRequest
import dev.aura.mobile.protocol.WorkflowRunItem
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
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class CrossSurfaceAuditRemediationTest {

    private class FakeCredStore(var state: PairedDeviceState) : SecureCredentialStore {
        override suspend fun load(): PairedDeviceState = state
        override suspend fun save(state: PairedDeviceState) {
            this.state = state
        }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {}
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {}
        override suspend fun wipeAll() {}
    }

    private class StubKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey("ed25519", "AAAA")
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature = UnlockSignature("ed25519", "c2lnbmF0dXJl")
        override suspend fun deleteUnlockKey() {}
    }

    @Test
    fun canonicalProbeDigestMatchesGoAndWebVectors() {
        val v1 = AuraCrypto.canonicalConfigSha256(
            ConfigControlCoordinator.buildProbeUnlockDigestPayload(
                action = "test_connection",
                baseUrl = "http://127.0.0.1:11434/v1/",
                credentialRef = "vault://ollama_key",
                allowPrivateEndpoint = true,
            ),
        )
        assertEquals("397d8489bf8973c342602965c466701a13962ec03d22c49a840a6584b2485eba", v1)

        val v2 = AuraCrypto.canonicalConfigSha256(
            ConfigControlCoordinator.buildProbeUnlockDigestPayload(
                action = "discover_models",
                baseUrl = "https://custom.llm.local/v1///",
                credentialRef = "vault://router9_key",
                allowPrivateEndpoint = false,
            ),
        )
        assertEquals("40ebacb60b2516ca86c2fd20be5d25f1bc142de9d414abb8993f550059fc09a5", v2)

        val ollamaResolved = ConfigControlCoordinator.resolveCanonicalProbeTarget(
            action = "test_connection",
            kind = "model",
            provider = "ollama",
        )
        assertEquals("http://127.0.0.1:11434", ollamaResolved.baseUrl)
        val v3 = AuraCrypto.canonicalConfigSha256(
            ConfigControlCoordinator.buildProbeUnlockDigestPayload(
                action = "test_connection",
                baseUrl = ollamaResolved.baseUrl,
                credentialRef = ollamaResolved.credentialRef,
                allowPrivateEndpoint = true,
            ),
        )
        assertEquals("0fd2bf2eeaf8301f72c7ee838124e21aae6385f371d99e36d925a96a776b83b9", v3)

        val cfg = buildJsonObject {
            putJsonObject("models") {
                putJsonObject("providers") {
                    putJsonObject("router9") {
                        put("protocol", "openai_chat_compat")
                        put("base_url", "https://router9.example/v1/")
                        put("api_key_ref", "vault://router9_key")
                    }
                }
            }
        }
        val storedRefTarget = ConfigControlCoordinator.resolveCanonicalProbeTarget(
            action = "discover_models",
            provider = "router9",
            baseUrl = "https://custom.llm.local/v1/",
            config = cfg,
        )
        assertEquals("https://custom.llm.local/v1", storedRefTarget.baseUrl)
        assertEquals("vault://router9_key", storedRefTarget.credentialRef)
        val vStored = AuraCrypto.canonicalConfigSha256(
            ConfigControlCoordinator.buildProbeUnlockDigestPayload(
                action = "discover_models",
                baseUrl = storedRefTarget.baseUrl,
                credentialRef = storedRefTarget.credentialRef,
                allowPrivateEndpoint = false,
            ),
        )
        assertEquals("40ebacb60b2516ca86c2fd20be5d25f1bc142de9d414abb8993f550059fc09a5", vStored)
    }

    @Test
    fun coordinatorCanonicalizesTrailingSlashAndResolvesStoredRefOnProbeAndDiscovery() = runTest {
        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
        val challengeDigests = mutableListOf<String>()
        var discoveryAttempt = 0
        val nonce = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

        val engine = MockEngine { req ->
            val bodyText = (req.body as? TextContent)?.text.orEmpty()
            when (req.url.encodedPath) {
                "/v1/app/config" -> respond(
                    content = """{"active_revision":5,"config":{"models":{"providers":{"router9":{"protocol":"openai_chat_compat","base_url":"https://router9.example/v1/","api_key_ref":"vault://router9_key"}}}},"provenance":{}}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/config/challenge" -> {
                    val body = Json.parseToJsonElement(bodyText).jsonObject
                    val sha = body["payload_sha256"]!!.jsonPrimitive.content
                    challengeDigests += sha
                    respond(
                        content = """{"nonce":"$nonce","domain":"aura-config-apply-v1","device_id":"dev_1","action_kind":"config_apply","base_revision":5,"payload_sha256":"$sha","expires_at":"2027-01-01T00:00:00Z"}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                "/v1/app/config/test-connection" -> respond(
                    content = """{"ok":true,"status":200,"latency_ms":9,"message":"ok"}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/config/discover-models" -> {
                    discoveryAttempt++
                    if (discoveryAttempt == 1) {
                        respond(
                            content = """{"error":{"code":"config_unlock_required","message":"unlock required"}}""",
                            status = HttpStatusCode.Forbidden,
                            headers = jsonHeaders,
                        )
                    } else {
                        respond(
                            content = """{"ok":true,"status":200,"discovery_supported":true,"models":[{"id":"m1"}]}""",
                            status = HttpStatusCode.OK,
                            headers = jsonHeaders,
                        )
                    }
                }
                else -> error("Unexpected path: ${req.url.encodedPath}")
            }
        }

        val paired = PairedDeviceState(
            baseUrl = "http://127.0.0.1:8285",
            serverFingerprint = "sha256:${"a".repeat(64)}",
            deviceId = "dev_1",
            credential = "aura_dev_cred",
            deviceName = "Owner Phone",
            publicKeyAlg = "ed25519",
            capabilities = listOf("chat", "config_admin"),
        )
        val coordinator = ConfigControlCoordinator(AuraApiClient(engine), StubKeyStore(), FakeCredStore(paired))

        val tcRes = coordinator.testConnection(
            TestConnectionRequest(
                kind = "model",
                provider = "ollama",
                baseUrl = null,
                allowPrivateEndpoint = true,
            ),
        )
        assertTrue(tcRes.ok)

        val dmRes = coordinator.discoverModels(
            DiscoverModelsRequest(
                provider = "router9",
                baseUrl = "https://custom.llm.local/v1/",
            ),
        )
        assertTrue(dmRes.ok)
        assertEquals(2, discoveryAttempt)
        assertEquals(
            listOf(
                "0fd2bf2eeaf8301f72c7ee838124e21aae6385f371d99e36d925a96a776b83b9",
                "40ebacb60b2516ca86c2fd20be5d25f1bc142de9d414abb8993f550059fc09a5",
            ),
            challengeDigests,
        )
    }

    @Test
    fun workflowSuspendedStatusAndDeterministicApprovalStepParsing() {
        val runsJson = Json.parseToJsonElement(
            """
            {
              "rows": [
                {
                  "id": "run-approval",
                  "definition": "deploy@v1",
                  "status": "suspended",
                  "awaiting_step_id": "gate",
                  "awaiting_step_kind": "approval",
                  "waiting_approval": true
                },
                {
                  "id": "run-wait",
                  "definition": "webhook@v1",
                  "status": "suspended",
                  "awaiting_step_id": "hold",
                  "awaiting_step_kind": "wait",
                  "waiting_approval": false
                },
                {
                  "id": "run-legacy-suspended",
                  "definition": "legacy@v1",
                  "status": "suspended"
                }
              ]
            }
            """.trimIndent(),
        )
        val runs = OperationDataParser.parseWorkflowRuns(runsJson)
        assertEquals(3, runs.size)

        val approvalRun = runs[0]
        assertTrue(approvalRun.isActive)
        assertTrue(approvalRun.isWaitingApproval)
        assertEquals("gate", approvalRun.currentStep)

        val waitRun = runs[1]
        assertTrue(waitRun.isActive)
        assertFalse(waitRun.isWaitingApproval)
        assertEquals("hold", waitRun.currentStep)

        val legacySuspended = runs[2]
        assertTrue(legacySuspended.isActive)
        assertTrue(legacySuspended.isWaitingApproval)

        assertFalse(WorkflowRunItem(id = "r-done", status = "succeeded").isActive)
        assertFalse(WorkflowRunItem(id = "r-fail", status = "failed").isActive)

        val inspectWithTopLevel = Json.parseToJsonElement(
            """
            {
              "run_id": "run-approval",
              "status": "suspended",
              "awaiting_step_id": "gate",
              "awaiting_step_kind": "approval",
              "steps": [
                {"id": "prepare", "kind": "tool", "status": "succeeded"},
                {"id": "gate", "kind": "approval", "status": "running"}
              ]
            }
            """.trimIndent(),
        )
        assertEquals("gate", OperationDataParser.parseWaitingWorkflowStep(inspectWithTopLevel))

        val inspectStepsOnly = Json.parseToJsonElement(
            """
            {
              "run_id": "run-approval",
              "status": "suspended",
              "steps": [
                {"id": "prepare", "kind": "tool", "status": "succeeded"},
                {"id": "gate", "kind": "approval", "status": "running"}
              ]
            }
            """.trimIndent(),
        )
        assertEquals("gate", OperationDataParser.parseWaitingWorkflowStep(inspectStepsOnly))

        val inspectAllDone = Json.parseToJsonElement(
            """
            {
              "run_id": "run-done",
              "status": "succeeded",
              "steps": [
                {"id": "prepare", "kind": "tool", "status": "succeeded"},
                {"id": "gate", "kind": "approval", "status": "succeeded"}
              ]
            }
            """.trimIndent(),
        )
        assertNull(OperationDataParser.parseWaitingWorkflowStep(inspectAllDone))
    }

    @Test
    fun profileFactsFlagConflictsWithAndSortConflictsFirst() {
        val factsJson = Json.parseToJsonElement(
            """
            {
              "rows": [
                {"id": "f-clean", "key": "alpha", "value": "one", "status": "candidate", "conflicts_with": ""},
                {"id": "f-conflict", "key": "zeta", "value": "two", "status": "candidate", "conflicts_with": "f-existing"}
              ]
            }
            """.trimIndent(),
        )
        val facts = OperationDataParser.parseProfileFacts(factsJson)
        assertEquals(2, facts.size)
        assertEquals("f-conflict", facts[0].id)
        assertTrue(facts[0].conflict)
        assertEquals("f-clean", facts[1].id)
        assertFalse(facts[1].conflict)
    }
}
