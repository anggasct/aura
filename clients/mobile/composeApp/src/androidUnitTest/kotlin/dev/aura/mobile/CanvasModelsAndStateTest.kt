package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.CanvasActionRequest
import dev.aura.mobile.protocol.CanvasChecklistItem
import dev.aura.mobile.protocol.CanvasComponent
import dev.aura.mobile.protocol.CanvasMetricItem
import dev.aura.mobile.protocol.CanvasPanel
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.HubFrame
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
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.dismissPanel
import dev.aura.mobile.ui.state.isSafeHttpUrl
import dev.aura.mobile.ui.state.optimisticallyToggleChecklist
import dev.aura.mobile.ui.state.panelHudIsIndeterminate
import dev.aura.mobile.ui.state.panelHudProgressFraction
import dev.aura.mobile.ui.state.panelHudSubtitle
import dev.aura.mobile.ui.state.panelsForSession
import dev.aura.mobile.ui.state.upsertPanel
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpMethod
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class CanvasModelsAndStateTest {

    @Test
    fun decodesAllNineComponentsAndUnknownFallbackWithoutCrashing() {
        val raw = """
            {
              "id": "pnl_deploy_1",
              "owner_id": "local-owner",
              "session_id": "main/app/abcdefghijklmnopqrstuvwxyz",
              "agent_id": "engineer",
              "kind": "plan",
              "title": "Release Checklist",
              "subtitle": "PR #552 rollout",
              "status": "running",
              "pinned": true,
              "version": 3,
              "components": [
                {
                  "type": "metric_row",
                  "items": [
                    { "label": "Tests", "value": "32/32", "delta": "100%", "tone": "ok" }
                  ]
                },
                {
                  "type": "progress",
                  "label": "Build pipeline",
                  "current": 3,
                  "total": 5,
                  "percent": 60,
                  "indeterminate": false,
                  "detail": "Running integration tests",
                  "tone": "neutral"
                },
                {
                  "type": "checklist",
                  "id": "steps",
                  "title": "Steps",
                  "interactive": true,
                  "items": [
                    { "id": "s1", "label": "Run static-check", "checked": true, "status": "done", "detail": "0 issues" },
                    { "id": "s2", "label": "Build APK", "checked": false, "status": "running" }
                  ]
                },
                {
                  "type": "key_value",
                  "rows": [
                    { "key": "Commit", "value": "10fe2005f", "mono": true, "tone": "neutral" }
                  ]
                },
                {
                  "type": "table",
                  "caption": "Service Health",
                  "headers": ["Service", "Status"],
                  "rows": [["aura", "ready"]]
                },
                {
                  "type": "callout",
                  "title": "Heads up",
                  "body": "Live binary restart takes ~3 seconds.",
                  "tone": "warn"
                },
                {
                  "type": "text",
                  "markdown": "All checks passed."
                },
                {
                  "type": "divider"
                },
                {
                  "type": "actions",
                  "buttons": [
                    { "id": "deploy", "label": "Deploy Now", "style": "primary", "action_type": "prompt", "prompt": "Proceed with deploying Aura now." },
                    { "id": "logs", "label": "View CI", "style": "secondary", "action_type": "open_url", "url": "https://github.com/anggasct/aura/actions" },
                    { "id": "close", "label": "Dismiss", "style": "secondary", "action_type": "dismiss" }
                  ]
                },
                {
                  "type": "future_sparkline_v2",
                  "points": [1, 2, 3, 5, 8],
                  "label": "Latency"
                }
              ],
              "created_at": "2026-12-17T19:00:00Z",
              "updated_at": "2026-12-17T19:05:00Z"
            }
        """.trimIndent()

        val panel = AuraWireJson.decodeFromString<CanvasPanel>(raw)
        assertEquals("pnl_deploy_1", panel.id)
        assertEquals("engineer", panel.agentId)
        assertTrue(panel.pinned)
        assertEquals(3L, panel.version)
        assertEquals(10, panel.components.size)

        val metric = panel.components[0] as CanvasComponent.MetricRow
        assertEquals(1, metric.items.size)
        assertEquals("Tests", metric.items[0].label)
        assertEquals("32/32", metric.items[0].value)
        assertEquals("ok", metric.items[0].tone)

        val progress = panel.components[1] as CanvasComponent.Progress
        assertEquals("Build pipeline", progress.label)
        assertEquals(3.0, progress.current!!, 0.001)
        assertEquals(5.0, progress.total!!, 0.001)
        assertEquals(60.0, progress.percent!!, 0.001)
        assertFalse(progress.indeterminate)

        val checklist = panel.components[2] as CanvasComponent.Checklist
        assertEquals("steps", checklist.id)
        assertEquals(2, checklist.items.size)
        assertTrue(checklist.items[0].checked)
        assertFalse(checklist.items[1].checked)
        assertEquals("running", checklist.items[1].status)

        val kv = panel.components[3] as CanvasComponent.KeyValue
        assertEquals("Commit", kv.rows[0].key)
        assertTrue(kv.rows[0].mono)

        val table = panel.components[4] as CanvasComponent.Table
        assertEquals("Service Health", table.caption)
        assertEquals(listOf("Service", "Status"), table.headers)
        assertEquals(listOf(listOf("aura", "ready")), table.rows)

        val callout = panel.components[5] as CanvasComponent.Callout
        assertEquals("Heads up", callout.title)
        assertEquals("warn", callout.tone)

        val text = panel.components[6] as CanvasComponent.Text
        assertEquals("All checks passed.", text.markdown)

        assertTrue(panel.components[7] is CanvasComponent.Divider)

        val actions = panel.components[8] as CanvasComponent.Actions
        assertEquals(3, actions.buttons.size)
        assertEquals("prompt", actions.buttons[0].actionType)
        assertEquals("open_url", actions.buttons[1].actionType)
        assertEquals("dismiss", actions.buttons[2].actionType)

        val unknown = panel.components[9] as CanvasComponent.Unknown
        assertEquals("future_sparkline_v2", unknown.rawType)
    }

    @Test
    fun upsertAndDismissRespectVersionOrderingPinnedSortAndSessionFiltering() {
        val p1 = CanvasPanel(
            id = "pnl_a",
            sessionId = "sess_1",
            title = "Older Unpinned",
            status = "active",
            pinned = false,
            version = 2,
            updatedAt = "2026-12-17T18:00:00Z",
        )
        val p2 = CanvasPanel(
            id = "pnl_b",
            sessionId = "",
            title = "Global Pinned",
            status = "running",
            pinned = true,
            version = 1,
            updatedAt = "2026-12-17T17:00:00Z",
        )
        val pOther = CanvasPanel(
            id = "pnl_c",
            sessionId = "sess_2",
            title = "Other Session",
            status = "active",
            pinned = true,
            version = 1,
            updatedAt = "2026-12-17T19:00:00Z",
        )

        var panels = emptyList<CanvasPanel>()
        panels = upsertPanel(panels, p1)
        panels = upsertPanel(panels, p2)
        panels = upsertPanel(panels, pOther)

        // Stale update for pnl_a (version 1 < 2) must be ignored.
        val stale = p1.copy(title = "Stale Title", version = 1)
        panels = upsertPanel(panels, stale)
        assertEquals("Older Unpinned", panels.first { it.id == "pnl_a" }.title)

        // Newer update for pnl_a (version 3 > 2) must apply.
        val newer = p1.copy(title = "Updated Title", version = 3, updatedAt = "2026-12-17T19:10:00Z")
        panels = upsertPanel(panels, newer)
        assertEquals("Updated Title", panels.first { it.id == "pnl_a" }.title)

        // panelsForSession returns session + global panels, pinned first.
        val forSess1 = panelsForSession(panels, "sess_1")
        assertEquals(listOf("pnl_b", "pnl_a"), forSess1.map { it.id })

        // Stale dismiss (version 2 < 3) must be ignored.
        panels = dismissPanel(panels, "pnl_a", version = 2)
        assertTrue(panels.any { it.id == "pnl_a" })

        // Valid dismiss removes panel.
        panels = dismissPanel(panels, "pnl_a", version = 4)
        assertFalse(panels.any { it.id == "pnl_a" })

        // Upserting a panel with status = "dismissed" removes it too.
        panels = upsertPanel(panels, p2.copy(status = "dismissed", version = 2))
        assertFalse(panels.any { it.id == "pnl_b" })
    }

    @Test
    fun optimisticChecklistToggleAndHudSummariesWorkAccurately() {
        val checklistPanel = CanvasPanel(
            id = "pnl_chk",
            title = "Deploy Steps",
            subtitle = "Fallback subtitle",
            components = listOf(
                CanvasComponent.Checklist(
                    id = "steps",
                    title = "Steps",
                    interactive = true,
                    items = listOf(
                        CanvasChecklistItem(id = "s1", label = "Lint", checked = true, status = "done"),
                        CanvasChecklistItem(id = "s2", label = "Test", checked = false, status = "todo"),
                        CanvasChecklistItem(id = "s3", label = "Ship", checked = false, status = "todo"),
                    ),
                ),
            ),
        )

        assertEquals("1/3 done", panelHudSubtitle(checklistPanel))
        assertEquals(1f / 3f, panelHudProgressFraction(checklistPanel)!!, 0.001f)
        assertFalse(panelHudIsIndeterminate(checklistPanel))

        val toggled = optimisticallyToggleChecklist(checklistPanel, "steps", "s2", true)
        val items = (toggled.components[0] as CanvasComponent.Checklist).items
        assertTrue(items[0].checked)
        assertTrue(items[1].checked)
        assertEquals("done", items[1].status)
        assertFalse(items[2].checked)
        assertEquals("2/3 done", panelHudSubtitle(toggled))
        assertEquals(2f / 3f, panelHudProgressFraction(toggled)!!, 0.001f)

        val unchecked = optimisticallyToggleChecklist(toggled, "steps", "s1", false)
        val uncheckedItems = (unchecked.components[0] as CanvasComponent.Checklist).items
        assertFalse(uncheckedItems[0].checked)
        assertEquals("todo", uncheckedItems[0].status)

        val progressPanel = CanvasPanel(
            id = "pnl_prog",
            title = "Build",
            components = listOf(
                CanvasComponent.Progress(
                    label = "Build pipeline",
                    current = 3.0,
                    total = 5.0,
                    percent = 60.0,
                ),
            ),
        )
        assertEquals("60% · 3/5", panelHudSubtitle(progressPanel))
        assertEquals(0.6f, panelHudProgressFraction(progressPanel)!!, 0.001f)

        val metricPanel = CanvasPanel(
            id = "pnl_metric",
            title = "Health",
            components = listOf(
                CanvasComponent.MetricRow(
                    items = listOf(CanvasMetricItem(label = "Tests", value = "32/32", tone = "ok")),
                ),
            ),
        )
        assertEquals("Tests 32/32", panelHudSubtitle(metricPanel))
        assertNull(panelHudProgressFraction(metricPanel))

        val fallbackPanel = CanvasPanel(id = "pnl_sub", title = "Note", subtitle = "All systems nominal")
        assertEquals("All systems nominal", panelHudSubtitle(fallbackPanel))

        assertTrue(isSafeHttpUrl("https://github.com/anggasct/aura"))
        assertTrue(isSafeHttpUrl("http://localhost:8080/status"))
        assertFalse(isSafeHttpUrl("javascript:alert(1)"))
        assertFalse(isSafeHttpUrl("file:///etc/passwd"))
        assertFalse(isSafeHttpUrl("https://"))
    }

    @Test
    fun canvasApiClientAndControllerHydrateSyncTogglePromptAndDismiss() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var lastActionBody = ""
        var failNextAction = false
        var dismissCalled = false

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    when {
                        path == "/v1/app/sessions" -> respond(
                            content = """{"sessions":[{"id":"main/app/abcdefghijklmnopqrstuvwxyz","agent_id":"main","origin":"app","updated_at":"2026-12-17T19:00:00Z"}]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        path == "/v1/app/sessions/main/app/abcdefghijklmnopqrstuvwxyz/events" -> respond(
                            content = """{"session_id":"main/app/abcdefghijklmnopqrstuvwxyz","events":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        path == "/v1/app/approvals" -> respond(
                            content = """{"approvals":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        path == "/v1/app/clarifications" -> respond(
                            content = """{"clarifications":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        path == "/v1/app/personas" -> respond(
                            content = """{"default_agent_id":"main","personas":[{"id":"main","name":"Aura","is_default":true}]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        path == "/v1/app/canvas/panels" && req.method == HttpMethod.Get -> respond(
                            content = """{"panels":[{"id":"pnl_1","session_id":"main/app/abcdefghijklmnopqrstuvwxyz","agent_id":"main","kind":"plan","title":"Rollout","status":"running","pinned":true,"version":1,"components":[{"type":"checklist","id":"c1","title":"Steps","interactive":true,"items":[{"id":"i1","label":"Run tests","checked":false}]}],"updated_at":"2026-12-17T19:00:00Z"}]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        path == "/v1/app/canvas/panels/pnl_1/action" && req.method == HttpMethod.Post -> {
                            lastActionBody = (req.body as TextContent).text
                            if (failNextAction) {
                                failNextAction = false
                                respond(
                                    content = """{"error":{"code":"internal","message":"boom"}}""",
                                    status = HttpStatusCode.InternalServerError,
                                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                                )
                            } else if (lastActionBody.contains("toggle_checklist")) {
                                respond(
                                    content = """{"panel":{"id":"pnl_1","session_id":"main/app/abcdefghijklmnopqrstuvwxyz","agent_id":"main","kind":"plan","title":"Rollout","status":"running","pinned":true,"version":2,"components":[{"type":"checklist","id":"c1","title":"Steps","interactive":true,"items":[{"id":"i1","label":"Run tests","checked":true,"status":"done"}]}],"updated_at":"2026-12-17T19:01:00Z"},"submitted_turn":false}""",
                                    status = HttpStatusCode.OK,
                                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                                )
                            } else {
                                respond(
                                    content = """{"submitted_turn":true,"session_id":"main/app/abcdefghijklmnopqrstuvwxyz"}""",
                                    status = HttpStatusCode.OK,
                                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                                )
                            }
                        }
                        path == "/v1/app/canvas/panels/pnl_1" && req.method == HttpMethod.Delete -> {
                            dismissCalled = true
                            respond(
                                content = """{"panel":{"id":"pnl_1","status":"dismissed","version":3}}""",
                                status = HttpStatusCode.OK,
                                headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                            )
                        }
                        else -> respond("{}", HttpStatusCode.OK)
                    }
                }
            },
        )

        val api = AuraApiClient(engine)
        val creds = TestCredStore().apply {
            save(
                PairedDeviceState(
                    baseUrl = "https://aura.example.com",
                    serverFingerprint = "sha256:" + "a".repeat(64),
                    deviceId = "dev1",
                    credential = "aura_dev_1",
                    deviceName = "Pixel",
                    publicKeyAlg = "ecdsa_p256",
                ),
            )
        }
        val local = TestLocalStore().apply {
            upsertSessions(
                listOf(
                    SessionSummary(
                        id = "main/app/abcdefghijklmnopqrstuvwxyz",
                        agentId = "main",
                        origin = "app",
                    ),
                ),
            )
        }
        val keys = TestKeyStore()
        val rt = AuraRealtimeClient(api.httpClient)

        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = rt,
            localStore = local,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, keys, creds),
            outboxCoordinator = OutboxCoordinator(api, local, creds) { 1000L },
            approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
            revocationCoordinator = RevocationCoordinator(rt, local, creds, keys),
        )

        // Hydrate canvas panels on start.
        controller.start()
        runCurrent()
        assertEquals(1, controller.state.value.canvasPanels.size)
        assertEquals("pnl_1", controller.state.value.canvasPanels[0].id)

        // Open panel sheet.
        controller.openCanvasPanel()
        assertEquals("pnl_1", controller.state.value.inspectingCanvasPanelId)

        // Toggle checklist item (success + server reconciliation to version 2).
        controller.toggleCanvasChecklist("pnl_1", "c1", "i1", true)
        runCurrent()
        val reconciled = controller.state.value.canvasPanels.first { it.id == "pnl_1" }
        assertEquals(2L, reconciled.version)
        assertTrue((reconciled.components[0] as CanvasComponent.Checklist).items[0].checked)

        // Toggle checklist item to false on failing request -> verifies "checked":false serialized AND rollback works!
        failNextAction = true
        controller.toggleCanvasChecklist("pnl_1", "c1", "i1", false)
        runCurrent()
        assertTrue(lastActionBody.contains("\"checked\":false"))
        val rolledBack = controller.state.value.canvasPanels.first { it.id == "pnl_1" }
        assertTrue((rolledBack.components[0] as CanvasComponent.Checklist).items[0].checked)

        // Trigger prompt button closes sheet and marks turn running on current session.
        controller.triggerCanvasPromptButton("pnl_1", "deploy")
        runCurrent()
        assertNull(controller.state.value.inspectingCanvasPanelId)
        assertTrue(controller.state.value.turnRunning)

        // Live WS frame canvas.panel.upserted adds a second panel.
        val wsUpsert = HubFrame(
            stream = "canvas",
            type = "canvas.panel.upserted",
            payload = Json.parseToJsonElement(
                """{"panel":{"id":"pnl_2","session_id":"","title":"Global Status","status":"active","version":1,"updated_at":"2026-12-17T19:02:00Z"}}""",
            ),
        )
        controller.handleHubFrame(wsUpsert)
        assertEquals(2, controller.state.value.canvasPanels.size)

        // Live WS frame canvas.panel.dismissed removes pnl_2 and clears sheet if inspecting it.
        controller.openCanvasPanel("pnl_2")
        assertEquals("pnl_2", controller.state.value.inspectingCanvasPanelId)
        val wsDismiss = HubFrame(
            stream = "canvas",
            type = "canvas.panel.dismissed",
            payload = Json.parseToJsonElement("""{"panel_id":"pnl_2","version":2}"""),
        )
        controller.handleHubFrame(wsDismiss)
        assertEquals(1, controller.state.value.canvasPanels.size)
        assertNull(controller.state.value.inspectingCanvasPanelId)

        // REST dismiss removes pnl_1.
        controller.openCanvasPanel("pnl_1")
        controller.dismissCanvasPanel("pnl_1")
        runCurrent()
        assertTrue(dismissCalled)
        assertTrue(controller.state.value.canvasPanels.isEmpty())
        assertNull(controller.state.value.inspectingCanvasPanelId)

        // Verify CanvasActionRequest encodes checked=false cleanly.
        val encodedFalse = AuraWireJson.encodeToString(
            CanvasActionRequest.serializer(),
            CanvasActionRequest(actionType = "toggle_checklist", checklistId = "c1", itemId = "i1", checked = false),
        )
        assertTrue(encodedFalse.contains("\"checked\":false"))
    }

    @Test
    fun canvasHydrationSilentlyIgnores403CapabilityDenied() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when (req.url.encodedPath) {
                        "/v1/app/sessions" -> respond(
                            content = """{"sessions":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        "/v1/app/approvals" -> respond(
                            content = """{"approvals":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        "/v1/app/clarifications" -> respond(
                            content = """{"clarifications":[]}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        "/v1/app/canvas/panels" -> respond(
                            content = """{"error":{"code":"capability_denied","message":"canvas not granted"}}""",
                            status = HttpStatusCode.Forbidden,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        else -> respond("{}", HttpStatusCode.OK)
                    }
                }
            },
        )

        val api = AuraApiClient(engine)
        val creds = TestCredStore().apply {
            save(
                PairedDeviceState(
                    baseUrl = "https://aura.example.com",
                    serverFingerprint = "sha256:" + "a".repeat(64),
                    deviceId = "dev1",
                    credential = "aura_dev_1",
                    deviceName = "Pixel",
                    publicKeyAlg = "ecdsa_p256",
                ),
            )
        }
        val local = TestLocalStore().apply {
            upsertSessions(
                listOf(
                    SessionSummary(
                        id = "main/app/abcdefghijklmnopqrstuvwxyz",
                        agentId = "main",
                        origin = "app",
                    ),
                ),
            )
        }
        val keys = TestKeyStore()
        val rt = AuraRealtimeClient(api.httpClient)

        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = rt,
            localStore = local,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, keys, creds),
            outboxCoordinator = OutboxCoordinator(api, local, creds) { 1000L },
            approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
            revocationCoordinator = RevocationCoordinator(rt, local, creds, keys),
        )

        controller.start()
        runCurrent()
        assertTrue(controller.state.value.canvasPanels.isEmpty())
        assertNull(controller.state.value.toastMessage)
        assertNotNull(controller.state.value.paired)
    }

    @Test
    fun pairingCoordinatorRequestsCanvasCapabilityByDefault() = runTest {
        var redeemBody = ""
        val engine = MockEngine { req ->
            when (req.url.encodedPath) {
                "/v1/app/pair/redeem" -> {
                    redeemBody = (req.body as TextContent).text
                    respond(
                        content = """{"request_id":"pair_canvas","poll_token":"tok","expires_at":"2026-12-17T20:00:00Z"}""",
                        status = HttpStatusCode.Accepted,
                        headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                    )
                }
                else -> respond("not found", HttpStatusCode.NotFound)
            }
        }
        val coordinator = PairingCoordinator(AuraApiClient(engine), TestKeyStore(), TestCredStore())
        val server = dev.aura.mobile.domain.VerifiedPairingServer(
            uri = dev.aura.mobile.crypto.PairingUri(
                setupCode = "abcd2345-efgh6723ijkl4567",
                serverFingerprint = "sha256:" + "a".repeat(64),
                serverUrl = "https://aura.example.com",
                version = 1,
            ),
            serverFingerprint = "sha256:" + "a".repeat(64),
            canonicalBaseUrl = "https://aura.example.com",
        )
        coordinator.redeem(server = server, deviceName = "Pixel 9", platform = "android")
        assertTrue(redeemBody.contains("\"canvas\""))
    }

    private class TestKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair() = DevicePublicKey(
            "ecdsa_p256",
            "BEBkftPV3zvjUuI0oiqndHieQffXL5C8Fh3ItAuxbeRNMwtjjMQCQSXdOnt4qvsKTvXp6C1f0xa8Xy8v/lWsBAA=",
        )
        override suspend fun signApprovalUnlock(canonicalMessage: ByteArray, promptTitle: String, promptSubtitle: String) =
            UnlockSignature("asn1_der", "MEQCIA==")
        override suspend fun deleteUnlockKey() = Unit
    }

    private class TestCredStore : SecureCredentialStore {
        private var state: PairedDeviceState? = null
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
        ) = Unit
        override suspend fun wipeAll() { state = null }
    }

    private class TestLocalStore : AuraLocalStore {
        private val sessions = LinkedHashMap<String, SessionSummary>()
        private val events = LinkedHashMap<String, MutableList<TurnEvent>>()
        private val approvals = LinkedHashMap<String, ApprovalCardView>()
        private val clarifications = LinkedHashMap<String, ClarificationView>()
        private val outbox = LinkedHashMap<String, OutboxMessage>()

        override suspend fun upsertSessions(sessions: List<SessionSummary>) { sessions.forEach { this.sessions[it.id] = it } }
        override suspend fun listSessions() = sessions.values.toList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) { this.events.getOrPut(sessionId) { mutableListOf() }.addAll(events) }
        override suspend fun listEvents(sessionId: String) = events[sessionId].orEmpty()
        override suspend fun latestEventSequence(sessionId: String) = events[sessionId]?.maxOfOrNull { it.sequence } ?: 0L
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
