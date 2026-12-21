package dev.aura.mobile

import dev.aura.mobile.android.AndroidCrashReporter
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.DiscoveredModel
import dev.aura.mobile.protocol.DiscoveredModelCapabilities
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.ProjectFolderSummary
import dev.aura.mobile.protocol.ProjectSummary
import dev.aura.mobile.protocol.SessionSummary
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
import dev.aura.mobile.ui.components.SchemaFormEngine
import dev.aura.mobile.ui.state.AssistantSegment
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.ChatTimelineItem
import dev.aura.mobile.ui.state.CompletedToolCall
import dev.aura.mobile.ui.state.ConfigPatchBuilders
import dev.aura.mobile.ui.state.ModelRole
import dev.aura.mobile.ui.state.buildChatTimeline
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpMethod
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import java.io.File
import java.nio.file.Files
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

@OptIn(ExperimentalCoroutinesApi::class)
class MobileStreamingAndAuditFixesTest {

    @Test
    fun multiIterationWsStreamingIngestsCommittedEventsResetsBufferAndPrunesCompletedTools() =
        runTest(UnconfinedTestDispatcher()) {
            val dispatcher = UnconfinedTestDispatcher(testScheduler)
            val serverEvents = mutableListOf(
                """{"ID":"u1","SessionID":"s_live","Sequence":1,"TurnID":"t1","Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"Check everything"}]}}}""",
            )
            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                        when (req.url.encodedPath) {
                            "/v1/app/sessions" -> respond(
                                """{"sessions":[{"id":"s_live","agent_id":"main","origin":"app","updated_at":"2026-12-21T01:00:00Z"}]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                            "/v1/app/sessions/s_live/events" -> respond(
                                """{"session_id":"s_live","events":[${serverEvents.joinToString(",")}]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                            "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                            else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                        }
                    }
                },
            )
            val local = InMemLocalStore()
            val controller = buildController(backgroundScope, engine, local, dispatcher)
            controller.start()
            runCurrent()
            controller.openSession(SessionSummary(id = "s_live", agentId = "main", origin = "app"))
            runCurrent()
            assertEquals(1L, local.latestEventSequence("s_live"))

            controller.handleHubFrame(
                frame("""{"stream":"chat","type":"turn.accepted","session_id":"s_live","turn_id":"t1","ws_seq":10}"""),
            )
            controller.handleHubFrame(
                frame("""{"stream":"chat","type":"model.delta","session_id":"s_live","turn_id":"t1","ws_seq":11,"payload":{"text":"Checking memory..."}}"""),
            )
            assertEquals("Checking memory...", controller.state.value.streamingBuffer)

            controller.handleHubFrame(
                frame("""{"stream":"chat","type":"turn.message","session_id":"s_live","session_seq":2,"turn_id":"t1","ws_seq":12,"payload":{"partial":true,"content":{"role":"model","parts":[{"text":"Checking memory..."}]}}}"""),
            )
            assertEquals("Checking memory...", controller.state.value.streamingBuffer)
            assertEquals(1, controller.state.value.events.size)

            controller.handleHubFrame(
                frame("""{"stream":"chat","type":"tool.started","session_id":"s_live","turn_id":"t1","ws_seq":13,"payload":{"tool_name":"memory_search"}}"""),
            )
            assertEquals(1, controller.state.value.activeToolSteps.size)

            controller.handleHubFrame(
                frame("""{"stream":"chat","type":"turn.message","session_id":"s_live","session_seq":2,"turn_id":"t1","ws_seq":14,"payload":{"content":{"role":"model","parts":[{"text":"Checking memory..."},{"functionCall":{"name":"memory_search"}}]}}}"""),
            )
            assertEquals("", controller.state.value.streamingBuffer)
            assertEquals(2, controller.state.value.events.size)
            assertEquals(1L, local.latestEventSequence("s_live"))
            assertEquals(1, controller.state.value.activeToolSteps.size)
            assertTrue(controller.state.value.activeToolSteps.single().running)

            val midTimeline = buildChatTimeline(
                controller.state.value.events,
                activeTurnRunning = controller.state.value.turnRunning,
            )
            val midAssistant = assertIs<ChatTimelineItem.AssistantTurn>(midTimeline[1])
            assertTrue(midAssistant.isInProgress)
            assertEquals(1, midAssistant.segments.size)
            assertTrue(assertIs<AssistantSegment.Text>(midAssistant.segments[0]).isPrelude)

            controller.handleHubFrame(
                frame("""{"stream":"chat","type":"turn.message","session_id":"s_live","session_seq":3,"turn_id":"t1","ws_seq":15,"payload":{"content":{"role":"user","parts":[{"functionResponse":{"name":"memory_search","response":{"ok":true}}}]}}}"""),
            )
            assertTrue(controller.state.value.activeToolSteps.isEmpty())
            assertEquals(3, controller.state.value.events.size)

            val afterToolTimeline = buildChatTimeline(
                controller.state.value.events,
                activeTurnRunning = controller.state.value.turnRunning,
            )
            val afterToolTurn = assertIs<ChatTimelineItem.AssistantTurn>(afterToolTimeline[1])
            assertTrue(afterToolTurn.isInProgress)
            assertEquals(2, afterToolTurn.segments.size)
            assertTrue(assertIs<AssistantSegment.Text>(afterToolTurn.segments[0]).isPrelude)
            val summary = assertIs<AssistantSegment.ToolsSummary>(afterToolTurn.segments[1])
            assertEquals(1, summary.totalCalls)
            assertEquals(listOf(CompletedToolCall("Searching memory", 1)), summary.tools)

            controller.handleHubFrame(
                frame("""{"stream":"chat","type":"model.delta","session_id":"s_live","turn_id":"t1","ws_seq":16,"payload":{"text":"All clear!"}}"""),
            )
            assertEquals("All clear!", controller.state.value.streamingBuffer)
        }

    @Test
    fun midTurnRefreshPreservesLiveEventsClearsStaleBufferAndPrunesMatchedTools() =
        runTest(UnconfinedTestDispatcher()) {
            val dispatcher = UnconfinedTestDispatcher(testScheduler)
            var fetchStep = 0
            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                        when (req.url.encodedPath) {
                            "/v1/app/sessions" -> respond(
                                """{"sessions":[{"id":"s_sync","agent_id":"main","origin":"app","updated_at":"2026-12-21T01:00:00Z"}]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                            "/v1/app/sessions/s_sync/events" -> {
                                fetchStep++
                                val body = if (fetchStep == 1) {
                                    """{"session_id":"s_sync","events":[{"ID":"u1","SessionID":"s_sync","Sequence":1,"TurnID":"t1","Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"Run audit"}]}}}]}"""
                                } else {
                                    """{"session_id":"s_sync","events":[{"ID":"a1","SessionID":"s_sync","Sequence":2,"TurnID":"t1","Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"Checking..."},{"functionCall":{"name":"memory_search"}},{"functionCall":{"name":"calendar_list"}}]}}},{"ID":"r1","SessionID":"s_sync","Sequence":3,"TurnID":"t1","Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"functionResponse":{"name":"memory_search","response":{"ok":true}}}]}}}]}"""
                                }
                                respond(body, HttpStatusCode.OK, jsonHeaders)
                            }
                            "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                            else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                        }
                    }
                },
            )
            val local = InMemLocalStore()
            val controller = buildController(backgroundScope, engine, local, dispatcher)
            controller.start()
            runCurrent()
            controller.openSession(SessionSummary(id = "s_sync", agentId = "main", origin = "app"))
            runCurrent()

            controller.handleHubFrame(
                frame("""{"stream":"chat","type":"turn.accepted","session_id":"s_sync","turn_id":"t1","ws_seq":20}"""),
            )
            controller.handleHubFrame(
                frame("""{"stream":"chat","type":"model.delta","session_id":"s_sync","turn_id":"t1","ws_seq":21,"payload":{"text":"Stale prelude"}}"""),
            )
            controller.handleHubFrame(
                frame("""{"stream":"chat","type":"tool.started","session_id":"s_sync","turn_id":"t1","ws_seq":22,"payload":{"tool_name":"memory_search"}}"""),
            )
            controller.handleHubFrame(
                frame("""{"stream":"chat","type":"tool.started","session_id":"s_sync","turn_id":"t1","ws_seq":23,"payload":{"tool_name":"calendar_list"}}"""),
            )
            controller.handleHubFrame(
                frame("""{"stream":"chat","type":"turn.message","session_id":"s_sync","session_seq":4,"turn_id":"t1","ws_seq":24,"payload":{"content":{"role":"user","parts":[{"functionResponse":{"name":"future_tool","response":{"ok":true}}}]}}}"""),
            )

            controller.refreshSessionEvents("s_sync")
            runCurrent()

            assertEquals("", controller.state.value.streamingBuffer)
            assertEquals(listOf(1L, 2L, 3L, 4L), controller.state.value.events.map { it.sequence })
            assertEquals(listOf("calendar_list"), controller.state.value.activeToolSteps.map { it.toolName })
        }

    @Test
    fun togglingLastFastModelOffEmitsJsonNullAuxiliaryAndCleansUpRoutingUnlessDefinitionExists() {
        val baseWithoutAuxDef = AuraWireJson.parseToJsonElement(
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
                "definitions": {
                  "primary": {"provider": "openrouter", "model": "claude-sonnet-4.5"},
                  "openrouter_haiku": {"provider": "openrouter", "model": "claude-haiku-4.5"}
                },
                "routing": {
                  "agent": "primary",
                  "summarize": "auxiliary",
                  "title": "auxiliary",
                  "compression": "auxiliary"
                },
                "adaptive": {
                  "enabled": true,
                  "fast_route": "openrouter_haiku",
                  "deep_route": "primary"
                }
              },
              "model_routes": {
                "default": {"candidates": ["primary"]},
                "auxiliary": {"candidates": ["openrouter_haiku"]}
              }
            }
            """.trimIndent(),
        ).jsonObject

        val haiku = DiscoveredModel(
            id = "claude-haiku-4.5",
            contextTokens = 200_000,
            capabilities = DiscoveredModelCapabilities(tools = true),
        )
        val patch = ConfigPatchBuilders.buildToggleModelRolePatch("openrouter", haiku, ModelRole.FAST, baseWithoutAuxDef)
        assertEquals(JsonNull, patch["model_routes"]?.jsonObject?.get("auxiliary"))
        val routing = patch["models"]?.jsonObject?.get("routing")?.jsonObject
        assertNotNull(routing)
        assertEquals("primary", routing["agent"]?.jsonPrimitive?.content)
        assertEquals(JsonNull, routing["summarize"])
        assertEquals(JsonNull, routing["title"])
        assertEquals(JsonNull, routing["compression"])

        val baseWithAuxDef = AuraWireJson.parseToJsonElement(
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
                "definitions": {
                  "primary": {"provider": "openrouter", "model": "claude-sonnet-4.5"},
                  "auxiliary": {"provider": "openrouter", "model": "gpt-4o-mini"},
                  "openrouter_haiku": {"provider": "openrouter", "model": "claude-haiku-4.5"}
                },
                "routing": {
                  "agent": "primary",
                  "summarize": "auxiliary"
                },
                "adaptive": {
                  "enabled": true,
                  "fast_route": "openrouter_haiku"
                }
              },
              "model_routes": {
                "default": {"candidates": ["primary"]},
                "auxiliary": {"candidates": ["openrouter_haiku"]}
              }
            }
            """.trimIndent(),
        ).jsonObject

        val patchKeepingRouting = ConfigPatchBuilders.buildToggleModelRolePatch("openrouter", haiku, ModelRole.FAST, baseWithAuxDef)
        assertEquals(JsonNull, patchKeepingRouting["model_routes"]?.jsonObject?.get("auxiliary"))
        assertEquals(
            "auxiliary",
            patchKeepingRouting["models"]?.jsonObject?.get("routing")?.jsonObject?.get("summarize")?.jsonPrimitive?.content,
        )
    }

    @Test
    fun personaInlineSoulPatchPreservesSoulFileAndInstructionsWhenInlineSoulIsBlank() {
        val existingConfig = AuraWireJson.parseToJsonElement(
            """
            {
              "agents": {
                "definitions": [
                  {
                    "id": "researcher",
                    "name": "Scout",
                    "soul_file": "/etc/aura/scout.md",
                    "instructions": "Verify all citations.",
                    "model_route": "default",
                    "limits": {"budget_tokens": 48000}
                  }
                ]
              }
            }
            """.trimIndent(),
        ).jsonObject

        val blankSoulPatch = ConfigPatchBuilders.buildPersonaInlineSoulAndBudgetPatch(
            personaId = "researcher",
            personaName = "Scout",
            inlineSoul = "   ",
            budgetTokens = 64000,
            existingConfig = existingConfig,
        )
        val preserved = blankSoulPatch["agents"]?.jsonObject?.get("definitions")?.jsonArray?.first()?.jsonObject
        assertNotNull(preserved)
        assertEquals("/etc/aura/scout.md", preserved["soul_file"]?.jsonPrimitive?.content)
        assertEquals("Verify all citations.", preserved["instructions"]?.jsonPrimitive?.content)

        val inlineSoulPatch = ConfigPatchBuilders.buildPersonaInlineSoulAndBudgetPatch(
            personaId = "researcher",
            personaName = "Scout",
            inlineSoul = "New inline persona soul",
            budgetTokens = 64000,
            existingConfig = existingConfig,
        )
        val cleared = inlineSoulPatch["agents"]?.jsonObject?.get("definitions")?.jsonArray?.first()?.jsonObject
        assertNotNull(cleared)
        assertEquals("New inline persona soul", cleared["soul"]?.jsonPrimitive?.content)
        assertEquals("", cleared["soul_file"]?.jsonPrimitive?.content)
        assertEquals("", cleared["instructions"]?.jsonPrimitive?.content)
    }

    @Test
    fun androidCrashReporterBoundsHugeCrashToValidJsonAndDeletesCorruptFiles() {
        val dir = Files.createTempDirectory("aura-crash-test-").toFile()
        try {
            val hugeMessage = "🔥" + "x".repeat(25_000)
            val hugeStackFrames = Array(500) { idx ->
                StackTraceElement("dev.aura.mobile.HugeClass$idx", "deepMethod$idx", "HugeClass$idx.kt", idx + 1)
            }
            val ex = RuntimeException(hugeMessage).apply { stackTrace = hugeStackFrames }

            AndroidCrashReporter.writePendingCrashToDir(dir, "main", ex, appVersion = "1.0.0", osVersion = "Android 15")
            val crashFile = File(dir, AndroidCrashReporter.PENDING_CRASH_JSON_FILE)
            assertTrue(crashFile.isFile)
            assertTrue(crashFile.readBytes().size <= 16 * 1024)

            val decoded = AndroidCrashReporter.readPendingCrashFromDir(dir)
            assertNotNull(decoded)
            assertEquals("android", decoded.clientPlatform)
            assertEquals("uncaught_exception", decoded.kind)

            crashFile.writeText("""{"client_platform":"android","message":"truncated""")
            assertNull(AndroidCrashReporter.readPendingCrashFromDir(dir))
            assertFalse(crashFile.exists())
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test
    fun schemaFormEngineSupportsRfc6901EscapingOverlayPendingEditsAndPruning() {
        val keyWithSlashAndTilde = "anthropic/claude~4.5"
        val ptr = SchemaFormEngine.appendPointerSegment("/models/definitions", keyWithSlashAndTilde)
        assertEquals("/models/definitions/anthropic~1claude~04.5", ptr)

        val root = buildJsonObject {
            put(
                "models",
                buildJsonObject {
                    put(
                        "definitions",
                        buildJsonObject {
                            put(
                                keyWithSlashAndTilde,
                                buildJsonObject {
                                    put("model", "claude-4.5")
                                },
                            )
                        },
                    )
                },
            )
        }
        val resolved = SchemaFormEngine.resolveJsonPointer(root, "$ptr/model")
        assertEquals(JsonPrimitive("claude-4.5"), resolved)

        val leafPatch = ConfigPatchBuilders.buildPointerLeafPatch("$ptr/model", JsonPrimitive("claude-4.6"))
        assertEquals(
            "claude-4.6",
            leafPatch["models"]?.jsonObject?.get("definitions")?.jsonObject?.get(keyWithSlashAndTilde)?.jsonObject?.get("model")?.jsonPrimitive?.content,
        )

        val pending = linkedMapOf<String, JsonElement>(
            SchemaFormEngine.appendPointerSegment("/models/definitions", "openai/gpt~5") to buildJsonObject {
                put("provider", "openai")
                put("model", "gpt-5")
            },
            "${SchemaFormEngine.appendPointerSegment("/models/definitions", "openai/gpt~5")}/model" to JsonPrimitive("gpt-5-mini"),
            ptr to JsonNull,
        )
        val baseMap = root["models"]?.jsonObject?.get("definitions")?.jsonObject ?: JsonObject(emptyMap())
        val overlaid = SchemaFormEngine.overlayMapPendingEdits(baseMap, "/models/definitions", pending)
        assertFalse(overlaid.containsKey(keyWithSlashAndTilde))
        assertEquals(
            "gpt-5-mini",
            overlaid["openai/gpt~5"]?.jsonObject?.get("model")?.jsonPrimitive?.content,
        )
        assertEquals(
            JsonPrimitive("openai"),
            SchemaFormEngine.resolveEffectiveValue(
                root,
                pending,
                "${SchemaFormEngine.appendPointerSegment("/models/definitions", "openai/gpt~5")}/provider",
            ),
        )

        val editsToPrune = linkedMapOf<String, JsonElement>(
            "$ptr/model" to JsonPrimitive("claude-4.5"),
            "/logging/level" to JsonPrimitive("debug"),
        )
        SchemaFormEngine.pruneAppliedEdits(editsToPrune, root)
        assertFalse(editsToPrune.containsKey("$ptr/model"))
        assertEquals(JsonPrimitive("debug"), editsToPrune["/logging/level"])
    }

    @Test
    fun sessionUpdatedSyncsProjectIdAndSelectActiveProjectAppliesSecurityFields() =
        runTest(UnconfinedTestDispatcher()) {
            val dispatcher = UnconfinedTestDispatcher(testScheduler)
            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                        when {
                            req.url.encodedPath == "/v1/app/sessions" -> respond(
                                """{"sessions":[{"id":"s_sec","agent_id":"main","origin":"app","approval_mode":"auto_safe","approval_source":"config","sandbox_mode":"enforce","sandbox_source":"config"}]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                            req.method == HttpMethod.Patch && req.url.encodedPath == "/v1/app/sessions/s_sec" -> respond(
                                """{"session_id":"s_sec","project_id":"proj_ops","approval_mode":"strict","approval_source":"project","sandbox_mode":"none","sandbox_source":"project","sandbox_expires_at":"2026-12-21T12:00:00Z","updated":true}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                            req.url.encodedPath == "/v1/app/projects" -> respond(
                                """{"projects":[{"id":"proj_ops","slug":"ops","name":"Ops","host_kind":"station","folders":[{"id":"f1","label":"Repo","host_path":"/srv/ops"}]}]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                            req.url.encodedPath == "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                            req.url.encodedPath == "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                            else -> respond("""{"events":[]}""", HttpStatusCode.OK, jsonHeaders)
                        }
                    }
                },
            )
            val local = InMemLocalStore()
            val controller = buildController(backgroundScope, engine, local, dispatcher)
            controller.start()
            runCurrent()
            controller.refreshProjects()
            runCurrent()
            controller.openSession(
                SessionSummary(
                    id = "s_sec",
                    agentId = "main",
                    origin = "app",
                    approvalMode = "auto_safe",
                    approvalSource = "config",
                    sandboxMode = "enforce",
                    sandboxSource = "config",
                ),
            )
            runCurrent()

            controller.selectActiveProject("proj_ops")
            runCurrent()
            val afterPatch = controller.state.value.sessions.first { it.id == "s_sec" }
            assertEquals("proj_ops", afterPatch.projectId)
            assertEquals("strict", afterPatch.approvalMode)
            assertEquals("project", afterPatch.approvalSource)
            assertEquals("none", afterPatch.sandboxMode)
            assertEquals("project", afterPatch.sandboxSource)
            assertEquals("2026-12-21T12:00:00Z", afterPatch.sandboxExpiresAt)

            controller.handleHubFrame(
                frame("""{"stream":"chat","type":"session.updated","session_id":"s_sec","ws_seq":30,"payload":{"session_id":"s_sec","project_id":""}}"""),
            )
            assertNull(controller.state.value.activeProjectId)
            val afterClear = controller.state.value.sessions.first { it.id == "s_sec" }
            assertNull(afterClear.projectId)
            assertNull(afterClear.projectName)

            controller.handleHubFrame(
                frame("""{"stream":"chat","type":"session.updated","session_id":"s_sec","ws_seq":31,"payload":{"session_id":"s_sec","project_id":"proj_ops","approval_mode":"bypass","approval_source":"session"}}"""),
            )
            assertEquals("proj_ops", controller.state.value.activeProjectId)
            val afterReassign = controller.state.value.sessions.first { it.id == "s_sec" }
            assertEquals("proj_ops", afterReassign.projectId)
            assertEquals("Ops", afterReassign.projectName)
            assertEquals("ops", afterReassign.projectSlug)
            assertEquals(1, afterReassign.projectFolderCount)
            assertEquals("bypass", afterReassign.approvalMode)
        }

    private fun frame(raw: String): HubFrame = AuraWireJson.decodeFromString(raw)

    private fun buildController(
        scope: kotlinx.coroutines.CoroutineScope,
        engine: MockEngine,
        local: AuraLocalStore,
        dispatcher: kotlinx.coroutines.CoroutineDispatcher,
    ): AuraAppController {
        val creds = InMemCredStore().apply {
            state = PairedDeviceState(
                baseUrl = "https://aura.example.com",
                serverFingerprint = "sha256:" + "a".repeat(64),
                deviceId = "dev1",
                credential = "aura_dev_1",
                deviceName = "Pixel",
                publicKeyAlg = "ecdsa_p256",
            )
        }
        val keys = StubKeyStore()
        val api = AuraApiClient(engine)
        val realtime = AuraRealtimeClient(api.httpClient, ioDispatcher = dispatcher)
        return AuraAppController(
            scope = scope,
            api = api,
            realtime = realtime,
            localStore = local,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, keys, creds),
            outboxCoordinator = OutboxCoordinator(api, local, creds) { 1_000L },
            approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
            revocationCoordinator = RevocationCoordinator(realtime, local, creds, keys),
        )
    }

    private class StubKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair() = DevicePublicKey("ecdsa_p256", "BA==")
        override suspend fun signApprovalUnlock(canonicalMessage: ByteArray, promptTitle: String, promptSubtitle: String) =
            UnlockSignature("asn1_der", "MEQCIA==")
        override suspend fun deleteUnlockKey() = Unit
    }

    private class InMemCredStore : SecureCredentialStore {
        var state: PairedDeviceState? = null
        override suspend fun load() = state
        override suspend fun save(state: PairedDeviceState) { this.state = state }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
            state = state?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
        }
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {
            val cur = state ?: return
            state = cur.copy(
                appLockEnabled = appLockEnabled ?: cur.appLockEnabled,
                palette = palette ?: cur.palette,
                themeMode = themeMode ?: cur.themeMode,
                quietHoursEnabled = quietHoursEnabled ?: cur.quietHoursEnabled,
            )
        }
        override suspend fun wipeAll() { state = null }
    }

    private class InMemLocalStore : AuraLocalStore {
        private val sessions = LinkedHashMap<String, SessionSummary>()
        private val events = LinkedHashMap<String, LinkedHashMap<Long, TurnEvent>>()
        private val approvals = LinkedHashMap<String, ApprovalCardView>()
        private val clarifications = LinkedHashMap<String, ClarificationView>()
        private val outbox = LinkedHashMap<String, OutboxMessage>()

        override suspend fun upsertSessions(sessions: List<SessionSummary>) { sessions.forEach { this.sessions[it.id] = it } }
        override suspend fun listSessions() = sessions.values.toList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) {
            val map = this.events.getOrPut(sessionId) { LinkedHashMap() }
            events.forEach { map[it.sequence] = it }
        }
        override suspend fun listEvents(sessionId: String) =
            events[sessionId]?.values?.sortedBy { it.sequence }.orEmpty()
        override suspend fun latestEventSequence(sessionId: String) =
            events[sessionId]?.keys?.maxOrNull() ?: 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) { approvals.forEach { this.approvals[it.tokenId] = it } }
        override suspend fun upsertApproval(approval: ApprovalCardView) { approvals[approval.tokenId] = approval }
        override suspend fun listApprovals() = approvals.values.toList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) { clarifications.forEach { this.clarifications[it.tokenId] = it } }
        override suspend fun upsertClarification(clarification: ClarificationView) { clarifications[clarification.tokenId] = clarification }
        override suspend fun listClarifications() = clarifications.values.toList()
        override suspend fun enqueueOutbox(message: OutboxMessage) { outbox[message.idempotencyKey] = message }
        override suspend fun listPendingOutbox() = outbox.values.filter { it.state == OutboxState.QUEUED || it.state == OutboxState.SENDING }
        override suspend fun listOutboxForSession(sessionId: String) = outbox.values.filter { it.sessionId == sessionId && it.state != OutboxState.SENT }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {
            outbox[idempotencyKey] = outbox[idempotencyKey]?.copy(state = state, attempts = attempts, lastError = lastError) ?: return
        }
        override suspend fun deleteOutbox(idempotencyKey: String) { outbox.remove(idempotencyKey) }
        override suspend fun wipeAll() { sessions.clear(); events.clear(); approvals.clear(); clarifications.clear(); outbox.clear() }
    }
}
