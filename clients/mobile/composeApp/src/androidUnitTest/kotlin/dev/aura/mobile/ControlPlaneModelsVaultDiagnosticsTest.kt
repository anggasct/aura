package dev.aura.mobile

import dev.aura.mobile.android.AndroidCrashReporter
import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.ClientDiagnosticsScrubber
import dev.aura.mobile.protocol.ClientErrorBreadcrumb
import dev.aura.mobile.protocol.ClientErrorReport
import dev.aura.mobile.protocol.DiscoveredModel
import dev.aura.mobile.protocol.DiscoveredModelCapabilities
import dev.aura.mobile.protocol.DiscoveredModelPricing
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.PendingCrashStore
import dev.aura.mobile.protocol.SecretMigrateItemRequest
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TestConnectionRequest
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnlockSignature
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.ConfigPatchBuilders
import dev.aura.mobile.ui.state.HealthEvolutionTab
import dev.aura.mobile.ui.state.ModelRole
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.int
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.long
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.nio.file.Files

@OptIn(ExperimentalCoroutinesApi::class)
class ControlPlaneModelsVaultDiagnosticsTest {

    private class FakeCredStore(var state: PairedDeviceState?) : SecureCredentialStore {
        override suspend fun load(): PairedDeviceState? = state
        override suspend fun save(state: PairedDeviceState) { this.state = state }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {}
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {}
        override suspend fun wipeAll() { state = null }
    }

    private class FakeKeyStore : HardwareKeyStore {
        var signCount = 0
        var lastPromptTitle = ""
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey("ed25519", "AAAA")
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature {
            signCount++
            lastPromptTitle = promptTitle
            return UnlockSignature("ed25519", "c2lnX29r")
        }
        override suspend fun deleteUnlockKey() {}
    }

    private class FakeLocalStore : AuraLocalStore {
        override suspend fun upsertSessions(sessions: List<SessionSummary>) {}
        override suspend fun listSessions(): List<SessionSummary> = emptyList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) {}
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = emptyList()
        override suspend fun latestEventSequence(sessionId: String): Long = 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) {}
        override suspend fun upsertApproval(approval: ApprovalCardView) {}
        override suspend fun listApprovals(): List<ApprovalCardView> = emptyList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) {}
        override suspend fun upsertClarification(clarification: ClarificationView) {}
        override suspend fun listClarifications(): List<ClarificationView> = emptyList()
        override suspend fun enqueueOutbox(message: OutboxMessage) {}
        override suspend fun listPendingOutbox(): List<OutboxMessage> = emptyList()
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> = emptyList()
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {}
        override suspend fun deleteOutbox(idempotencyKey: String) {}
        override suspend fun wipeAll() {}
    }

    private val testPaired = PairedDeviceState(
        baseUrl = "http://127.0.0.1:8285",
        serverFingerprint = "sha256:" + "a".repeat(64),
        deviceId = "dev_owner_1",
        credential = "aura_dev_dev_owner_1_cred",
        deviceName = "Owner Pixel",
        publicKeyAlg = "ed25519",
        capabilities = listOf("chat", "config_admin"),
    )

    @Test
    fun slugifyAndOneTapModelRolesWirePrimaryFallbackFastDeterministically() {
        assertEquals("openrouter_anthropic_claude_sonnet_4_5", ConfigPatchBuilders.slugifyModelKey("OpenRouter", "anthropic/claude-sonnet-4.5"))
        assertEquals(
            "openrouter_gpt_5_2",
            ConfigPatchBuilders.slugifyModelKey("openrouter", "gpt-5", setOf("openrouter_gpt_5")),
        )
        assertEquals(
            "openrouter_gpt_5_3",
            ConfigPatchBuilders.slugifyModelKey("openrouter", "gpt-5", setOf("openrouter_gpt_5", "openrouter_gpt_5_2")),
        )

        val baseConfig = AuraWireJson.parseToJsonElement(
            """
            {
              "models": {
                "providers": {
                  "openrouter": {
                    "protocol": "openai_chat_compat",
                    "base_url": "https://openrouter.ai/api/v1",
                    "api_key_ref": "vault://openrouter_api_key"
                  }
                },
                "definitions": {},
                "routing": {}
              },
              "model_routes": {
                "default": {"candidates": []},
                "primary": {"candidates": []}
              }
            }
            """.trimIndent(),
        ).jsonObject

        val sonnet = DiscoveredModel(
            id = "anthropic/claude-sonnet-4.5",
            displayName = "Claude Sonnet 4.5",
            contextTokens = 200_000,
            recommendedProtocol = "openai_chat_compat",
            capabilities = DiscoveredModelCapabilities(
                streaming = true,
                tools = true,
                structuredOutput = true,
                vision = true,
                reasoning = true,
                tokenizer = "claude",
                egressZone = "cloud",
            ),
            pricing = DiscoveredModelPricing(microsPerMillionInputTokens = 3_000_000, microsPerMillionOutputTokens = 15_000_000),
            priceKnown = true,
        )
        val primaryPatch = ConfigPatchBuilders.buildToggleModelRolePatch("openrouter", sonnet, ModelRole.PRIMARY, baseConfig)
        val defs = primaryPatch["models"]!!.jsonObject["definitions"]!!.jsonObject
        val sonnetKey = "openrouter_anthropic_claude_sonnet_4_5"
        assertTrue(defs.containsKey(sonnetKey))
        val sonnetDef = defs[sonnetKey]!!.jsonObject
        assertEquals("openrouter", sonnetDef["provider"]!!.jsonPrimitive.content)
        assertFalse("Provider api_key_ref inheritance should avoid duplicating api_key_ref", sonnetDef.containsKey("api_key_ref"))
        assertEquals(200_000, sonnetDef["capabilities"]!!.jsonObject["context_tokens"]!!.jsonPrimitive.int)
        assertTrue(sonnetDef["capabilities"]!!.jsonObject["vision"]!!.jsonPrimitive.boolean)
        assertEquals(3_000_000L, sonnetDef["capabilities"]!!.jsonObject["micros_per_million_input_tokens"]!!.jsonPrimitive.long)

        val defaultCands = primaryPatch["model_routes"]!!.jsonObject["default"]!!.jsonObject["candidates"]!!.jsonArray
            .map { it.jsonPrimitive.content }
        val primaryCands = primaryPatch["model_routes"]!!.jsonObject["primary"]!!.jsonObject["candidates"]!!.jsonArray
            .map { it.jsonPrimitive.content }
        assertEquals(listOf(sonnetKey), defaultCands)
        assertEquals(listOf(sonnetKey), primaryCands)

        val afterPrimary = ConfigPatchBuilders.mergePatches(baseConfig, primaryPatch)
        val haiku = DiscoveredModel(
            id = "anthropic/claude-haiku-4.5",
            contextTokens = 200_000,
            capabilities = DiscoveredModelCapabilities(tools = true, tokenizer = "claude", egressZone = "cloud"),
        )
        val fastPatch = ConfigPatchBuilders.buildToggleModelRolePatch("openrouter", haiku, ModelRole.FAST, afterPrimary)
        val haikuKey = "openrouter_anthropic_claude_haiku_4_5"
        assertEquals(
            listOf(haikuKey),
            fastPatch["model_routes"]!!.jsonObject["auxiliary"]!!.jsonObject["candidates"]!!.jsonArray.map { it.jsonPrimitive.content },
        )
        assertTrue(fastPatch["models"]!!.jsonObject["adaptive"]!!.jsonObject["enabled"]!!.jsonPrimitive.boolean)
        assertEquals(haikuKey, fastPatch["models"]!!.jsonObject["adaptive"]!!.jsonObject["fast_route"]!!.jsonPrimitive.content)
        assertEquals("auxiliary", fastPatch["models"]!!.jsonObject["routing"]!!.jsonObject["summarize"]!!.jsonPrimitive.content)

        val afterFast = ConfigPatchBuilders.mergePatches(afterPrimary, fastPatch)
        val fallbackPatch = ConfigPatchBuilders.buildToggleModelRolePatch("openrouter", haiku, ModelRole.FALLBACK, afterFast)
        assertEquals(
            listOf(sonnetKey, haikuKey),
            fallbackPatch["model_routes"]!!.jsonObject["default"]!!.jsonObject["candidates"]!!.jsonArray.map { it.jsonPrimitive.content },
        )

        val afterFallback = ConfigPatchBuilders.mergePatches(afterFast, fallbackPatch)
        val removeFastPatch = ConfigPatchBuilders.buildToggleModelRolePatch("openrouter", haiku, ModelRole.FAST, afterFallback)
        val removeFallbackPatch = ConfigPatchBuilders.buildToggleModelRolePatch(
            "openrouter",
            haiku,
            ModelRole.FALLBACK,
            ConfigPatchBuilders.mergePatches(afterFallback, removeFastPatch),
        )
        assertEquals(JsonNull, removeFallbackPatch["models"]!!.jsonObject["definitions"]!!.jsonObject[haikuKey])

        val blocked = runCatching {
            ConfigPatchBuilders.buildUpsertProviderPatch(
                providerId = "custom",
                protocol = "openai_chat_compat",
                baseUrl = "https://api.example.com/v1",
                apiKeyRef = "file:///etc/aura/secret.key",
            )
        }
        assertTrue("Provider upsert must block file:// secret ref", blocked.isFailure)
    }

    @Test
    fun legacySecretsScanAndBiometricMigrationMatchesGoDigestContract() = runTest {
        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
        var capturedChallengeAction = ""
        var capturedChallengeDigest = ""
        var capturedMigrateBody = ""

        val engine = MockEngine { req ->
            val body = (req.body as? TextContent)?.text.orEmpty()
            when (req.url.encodedPath) {
                "/v1/app/secrets/legacy" -> respond(
                    content = """
                        {
                          "count": 1,
                          "items": [
                            {
                              "source_id": "leg_1234567890abcdef",
                              "display_path": ".../secrets/router9-api-key",
                              "basename": "router9-api-key",
                              "config_paths": ["models.providers.router9.api_key_ref"],
                              "suggested_vault_name": "router9_api_key",
                              "already_in_vault": false,
                              "status": "ready",
                              "file_fingerprint": "sha256:abcd1234",
                              "content_sha256": "${"c".repeat(64)}",
                              "source_layer": "yaml",
                              "locked": false,
                              "test_kind": "model",
                              "test_provider": "router9"
                            }
                          ]
                        }
                    """.trimIndent(),
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/config/challenge" -> {
                    val obj = Json.parseToJsonElement(body).jsonObject
                    capturedChallengeAction = obj["action_kind"]!!.jsonPrimitive.content
                    capturedChallengeDigest = obj["payload_sha256"]!!.jsonPrimitive.content
                    respond(
                        content = """{"nonce":"${"f".repeat(64)}","domain":"aura-config-apply-v1","device_id":"dev_owner_1","action_kind":"secret_write","base_revision":4,"payload_sha256":"$capturedChallengeDigest","expires_at":"2026-12-20T21:00:00Z"}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                "/v1/app/secrets/migrate" -> {
                    capturedMigrateBody = body
                    respond(
                        content = """
                            {
                              "revision": 5,
                              "active_revision": 5,
                              "global_revision": 5,
                              "node_local_revision": 0,
                              "reloaded_subsystems": ["models"],
                              "migrated": [
                                {
                                  "source_id": "leg_1234567890abcdef",
                                  "target_vault_name": "router9_api_key",
                                  "fingerprint": "sha256:abcd1234",
                                  "mesh_scope": "global",
                                  "config_paths": ["models.providers.router9.api_key_ref"],
                                  "connectivity": {"tested": true, "ok": true, "status": 200, "latency_ms": 62, "message": "ok"},
                                  "shred_guidance": {
                                    "display_path": ".../secrets/router9-api-key",
                                    "linux_cmd": "shred -u /path",
                                    "macos_cmd": "rm -P /path",
                                    "cli_cmd": "aura secrets shred-legacy --apply",
                                    "yaml_cleanup_required": true
                                  }
                                }
                              ]
                            }
                        """.trimIndent(),
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                else -> error("Unexpected path: ${req.url.encodedPath}")
            }
        }

        val keyStore = FakeKeyStore()
        val coordinator = ConfigControlCoordinator(AuraApiClient(engine), keyStore, FakeCredStore(testPaired))

        val legacy = coordinator.listLegacySecrets()
        assertEquals(1, legacy.count)
        val item = legacy.items.first()
        assertEquals("leg_1234567890abcdef", item.sourceId)
        assertEquals("ready", item.status)

        val migrateItem = SecretMigrateItemRequest(
            sourceId = item.sourceId,
            targetVaultName = item.suggestedVaultName,
            meshScope = "global",
            expectedContentSha256 = item.contentSha256,
        )
        val expectedDigest = AuraCrypto.canonicalConfigSha256(
            ConfigControlCoordinator.buildSecretMigrateDigestPayload(4L, listOf(migrateItem)),
        )
        val migrated = coordinator.migrateLegacySecrets(baseRevision = 4L, items = listOf(migrateItem), verifyConnectivity = true)

        assertEquals("secret_write", capturedChallengeAction)
        assertEquals(expectedDigest, capturedChallengeDigest)
        assertEquals(1, keyStore.signCount)
        assertEquals(5L, migrated.revision)
        assertEquals("router9_api_key", migrated.migrated.first().targetVaultName)
        assertTrue(migrated.migrated.first().connectivity!!.ok)
        assertEquals("aura secrets shred-legacy --apply", migrated.migrated.first().shredGuidance.cliCmd)
        assertTrue(capturedMigrateBody.contains("\"expected_content_sha256\":\"${"c".repeat(64)}\""))
    }

    @Test
    fun unifiedTestConnectionAutoDiscoversEnrichedModelsInSingleRoundTrip() = runTest {
        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
        val engine = MockEngine { req ->
            when (req.url.encodedPath) {
                "/v1/app/config/test-connection" -> respond(
                    content = """
                        {
                          "ok": true,
                          "status": 200,
                          "latency_ms": 48,
                          "message": "Connected",
                          "discovery_supported": true,
                          "discovered_models": [
                            {
                              "id": "gpt-5",
                              "display_name": "GPT-5",
                              "context_tokens": 256000,
                              "max_output_tokens": 32768,
                              "recommended_protocol": "openai_responses",
                              "capabilities": {
                                "streaming": true,
                                "tools": true,
                                "structured_output": true,
                                "vision": true,
                                "reasoning": true,
                                "tokenizer": "o200k_base",
                                "egress_zone": "cloud"
                              }
                            }
                          ]
                        }
                    """.trimIndent(),
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                else -> error("Unexpected path: ${req.url.encodedPath}")
            }
        }
        val coordinator = ConfigControlCoordinator(AuraApiClient(engine), FakeKeyStore(), FakeCredStore(testPaired))
        val res = coordinator.testConnection(
            TestConnectionRequest(
                kind = "models",
                provider = "openai",
                baseUrl = "https://api.openai.com/v1",
                credentialRef = "vault://openai_api_key",
            ),
        )
        assertTrue(res.ok)
        assertTrue(res.discoverySupported)
        assertEquals(1, res.discoveredModels.size)
        assertEquals("gpt-5", res.discoveredModels.first().id)
        assertTrue(res.discoveredModels.first().capabilities!!.reasoning)
    }

    @Test
    fun crashScrubbingPendingJsonStartupFlushApi5xxAndDiagnosticsTriageWorkEndToEnd() = runTest {
        val dirty = "Authorization: Bearer secret_tok_999 sk-ant-1234567890abcdef " +
            "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abc123def456 " +
            "https://aura.local/api?token=topsecret123 user@example.com /home/akkaz/secret.txt C:\\Users\\angga\\key.pem <untrusted>inject</untrusted>"
        val scrubbed = ClientDiagnosticsScrubber.scrubText(dirty)
        assertFalse(scrubbed.contains("secret_tok_999"))
        assertFalse(scrubbed.contains("sk-ant-1234567890abcdef"))
        assertFalse(scrubbed.contains("eyJhbGciOiJIUzI1NiJ9"))
        assertFalse(scrubbed.contains("topsecret123"))
        assertFalse(scrubbed.contains("user@example.com"))
        assertFalse(scrubbed.contains("/home/akkaz/"))
        assertFalse(scrubbed.contains("C:\\Users\\angga\\"))
        assertFalse(scrubbed.contains("<untrusted>"))

        val tmpDir = Files.createTempDirectory("aura-crash-test").toFile()
        try {
            AndroidCrashReporter.writePendingCrashToDir(
                dir = tmpDir,
                threadName = "main",
                throwable = IllegalStateException("Boom with sk-live-secret9999999999 and alice@corp.io"),
                appVersion = "1.2.3",
                osVersion = "Android SDK 35",
            )
            val persisted = AndroidCrashReporter.readPendingCrashFromDir(tmpDir)
            assertNotNull(persisted)
            assertEquals("android", persisted!!.clientPlatform)
            assertEquals("uncaught_exception", persisted.kind)
            assertEquals("fatal", persisted.severity)
            assertFalse(persisted.message.contains("sk-live-secret9999999999"))
            assertFalse(persisted.message.contains("alice@corp.io"))

            val dispatcher = UnconfinedTestDispatcher(testScheduler)
            val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
            val reportedPayloads = mutableListOf<String>()
            var resolvedStatusSent = ""
            var promotedCalled = false
            var deletedCalled = false

            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        val body = (req.body as? TextContent)?.text.orEmpty()
                        when {
                            req.url.encodedPath == "/v1/app/diagnostics/client-errors" && req.method.value == "POST" -> {
                                reportedPayloads.add(body)
                                respond(
                                    content = """{"accepted":1,"deduplicated":0,"group_ids":["grp_1"]}""",
                                    status = HttpStatusCode.Accepted,
                                    headers = jsonHeaders,
                                )
                            }
                            req.url.encodedPath == "/v1/app/diagnostics/client-errors" && req.method.value == "GET" -> respond(
                                content = """
                                    {
                                      "summary": {"open_groups": 1, "fatal_groups_24h": 1, "events_24h": 3, "by_platform": {"android": 1}, "sentry_forwarding_enabled": false},
                                      "health_findings": [{"component": "client_errors", "status": "degraded", "code": "client_fatal_errors", "detail": "1 fatal crash in 15m"}],
                                      "groups": [
                                        {
                                          "id": "grp_1",
                                          "fingerprint": "${"1".repeat(64)}",
                                          "client_platform": "android",
                                          "kind": "uncaught_exception",
                                          "severity": "fatal",
                                          "status": "open",
                                          "title": "IllegalStateException: Boom",
                                          "component": "ChatScreen",
                                          "route_or_screen": "chat",
                                          "sample_message": "Boom",
                                          "sample_stack": "at dev.aura.mobile.ChatScreen.kt:42",
                                          "occurrence_count": 3,
                                          "affected_devices": 1
                                        }
                                      ]
                                    }
                                """.trimIndent(),
                                status = HttpStatusCode.OK,
                                headers = jsonHeaders,
                            )
                            req.url.encodedPath == "/v1/app/diagnostics/client-errors/grp_1" && req.method.value == "GET" -> respond(
                                content = """
                                    {
                                      "group": {"id": "grp_1", "client_platform": "android", "kind": "uncaught_exception", "severity": "fatal", "status": "open", "title": "IllegalStateException: Boom", "sample_stack": "at ChatScreen.kt:42"},
                                      "events": [{"id": "evt_1", "group_id": "grp_1", "stack_trace": "at ChatScreen.kt:42", "breadcrumbs": [{"timestamp": "2026-12-20T20:59:00Z", "category": "nav", "message": "opened chat"}]}]
                                    }
                                """.trimIndent(),
                                status = HttpStatusCode.OK,
                                headers = jsonHeaders,
                            )
                            req.url.encodedPath == "/v1/app/diagnostics/client-errors/grp_1" && req.method.value == "PATCH" -> {
                                resolvedStatusSent = Json.parseToJsonElement(body).jsonObject["status"]!!.jsonPrimitive.content
                                respond(
                                    content = """{"group":{"id":"grp_1","status":"$resolvedStatusSent","client_platform":"android","kind":"uncaught_exception","severity":"fatal","title":"IllegalStateException: Boom"}}""",
                                    status = HttpStatusCode.OK,
                                    headers = jsonHeaders,
                                )
                            }
                            req.url.encodedPath == "/v1/app/diagnostics/client-errors/grp_1/promote-limitation" -> {
                                promotedCalled = true
                                respond(
                                    content = """{"group":{"id":"grp_1","limitation_entry_id":"lim_42"},"limitation_entry_id":"lim_42"}""",
                                    status = HttpStatusCode.OK,
                                    headers = jsonHeaders,
                                )
                            }
                            req.url.encodedPath == "/v1/app/diagnostics/client-errors/grp_1" && req.method.value == "DELETE" -> {
                                deletedCalled = true
                                respond(
                                    content = """{"deleted":true,"id":"grp_1"}""",
                                    status = HttpStatusCode.OK,
                                    headers = jsonHeaders,
                                )
                            }
                            else -> respond(
                                content = """{"sessions":[],"approvals":[],"clarifications":[],"personas":[],"groups":[]}""",
                                status = HttpStatusCode.OK,
                                headers = jsonHeaders,
                            )
                        }
                    }
                },
            )

            var crashStoreCleared = false
            val crashStore = object : PendingCrashStore {
                override fun readPendingCrash(): ClientErrorReport? =
                    if (crashStoreCleared) null else AndroidCrashReporter.readPendingCrashFromDir(tmpDir)
                override fun clearPendingCrash() {
                    crashStoreCleared = true
                    AndroidCrashReporter.clearPendingCrashInDir(tmpDir)
                }
            }

            lateinit var controller: AuraAppController
            val api = AuraApiClient(
                engine = engine,
                onUnexpectedError = { status, code, path, msg ->
                    controller.reportClientApiError(status, code, path, msg)
                },
            )
            val credStore = FakeCredStore(testPaired)
            val keyStore = FakeKeyStore()
            val localStore = FakeLocalStore()
            val realtime = AuraRealtimeClient(api.httpClient, ioDispatcher = dispatcher)
            var fakeClockMs = 10_000L
            controller = AuraAppController(
                scope = backgroundScope,
                api = api,
                realtime = realtime,
                localStore = localStore,
                credentialStore = credStore,
                pairingCoordinator = PairingCoordinator(api, keyStore, credStore),
                outboxCoordinator = OutboxCoordinator(api, localStore, credStore, nowMs = { fakeClockMs }),
                approvalCoordinator = ApprovalCoordinator(api, keyStore, credStore, localStore),
                revocationCoordinator = RevocationCoordinator(realtime, localStore, credStore, keyStore),
                configControlCoordinator = ConfigControlCoordinator(api, keyStore, credStore),
                pendingCrashStore = crashStore,
                nowMs = { fakeClockMs },
            )
            controller.start()
            runCurrent()

            assertTrue("Pending crash must be flushed and cleared on startup", crashStoreCleared)
            assertNull(AndroidCrashReporter.readPendingCrashFromDir(tmpDir))
            assertTrue(reportedPayloads.any { it.contains("uncaught_exception") })

            controller.reportClientApiError(502, "upstream_error", "/v1/app/sessions", "Gateway timeout for sk-secret1234567890")
            runCurrent()
            assertTrue(reportedPayloads.any { it.contains("api_error") && !it.contains("sk-secret1234567890") })

            controller.openHealthEvolution(HealthEvolutionTab.CLIENT_ERRORS)
            runCurrent()
            assertEquals(1, controller.state.value.healthEvolution.clientErrorGroups.size)
            assertEquals(1, controller.state.value.healthEvolution.diagnosticsHealthFindings.size)
            assertEquals("client_errors", controller.state.value.healthEvolution.diagnosticsHealthFindings.first().displayComponent)
            assertEquals("1 fatal crash in 15m", controller.state.value.healthEvolution.diagnosticsHealthFindings.first().displayDetail)

            controller.inspectClientError("grp_1")
            runCurrent()
            val inspectedDetail = controller.state.value.healthEvolution.selectedClientErrorDetail
            assertEquals("grp_1", inspectedDetail?.group?.id)
            assertEquals(1, inspectedDetail?.events?.first()?.resolvedBreadcrumbs?.size)
            assertEquals("2026-12-20T20:59:00Z", inspectedDetail?.events?.first()?.resolvedBreadcrumbs?.first()?.displayTimestamp)
            assertEquals("opened chat", inspectedDetail?.events?.first()?.resolvedBreadcrumbs?.first()?.message)

            controller.updateClientErrorStatus("grp_1", "resolved")
            runCurrent()
            assertEquals("resolved", resolvedStatusSent)

            controller.promoteClientErrorToLimitation("grp_1", "triage note")
            runCurrent()
            assertTrue(promotedCalled)

            controller.deleteClientError("grp_1")
            runCurrent()
            assertTrue(deletedCalled)

            controller.handleHubFrame(
                HubFrame(
                    stream = "system",
                    type = "diagnostics.client_error",
                    payload = AuraWireJson.parseToJsonElement(
                        """{"action":"recorded","group_id":"grp_2","client_platform":"web","kind":"render_crash","severity":"error","status":"open","title":"Crash","occurrence_count":1,"open_groups_count":4}""",
                    ).jsonObject,
                ),
            )
            assertEquals(4, controller.state.value.healthEvolution.clientErrorSummary.openGroups)
        } finally {
            tmpDir.deleteRecursively()
        }
    }
}
