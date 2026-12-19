package dev.aura.mobile

import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.protocol.A2UINode
import dev.aura.mobile.protocol.A2UISelectOption
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.CanvasInteractRequest
import dev.aura.mobile.protocol.CanvasPanel
import dev.aura.mobile.ui.components.buildA2UIFormPayload
import dev.aura.mobile.ui.components.parseA2UIBlueprint
import dev.aura.mobile.ui.components.sortAndFilterTableRows
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.respond
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpMethod
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.double
import kotlinx.serialization.json.jsonPrimitive
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertTrue

class A2UIRendererTest {

    @Test
    fun rendersInteractiveComponentsAndSubmitsInteract() = runTest {
        val panelJson = """
            {
              "id": "pnl_a2ui_1",
              "session_id": "app/main/s1",
              "schema_version": "a2ui.v1",
              "kind": "dashboard",
              "title": "Budget Controls",
              "status": "active",
              "version": 3,
              "blueprint": {
                "schema_version": "a2ui.v1",
                "root": {
                  "type": "container",
                  "children": [
                    {
                      "type": "table",
                      "headers": ["Region", "Cost"],
                      "rows": [["us", "40"], ["eu", "15"], ["ap", "25"]],
                      "sortable": true,
                      "filterable": true
                    },
                    {
                      "type": "form",
                      "action_id": "apply_budget",
                      "submit_label": "Apply",
                      "children": [
                        {"type": "input", "name": "limit", "label": "Limit", "input_kind": "slider", "min": 10, "max": 100},
                        {"type": "input", "name": "region", "label": "Region", "input_kind": "select", "options": [{"value": "us", "label": "US"}, {"value": "eu", "label": "EU"}]},
                        {"type": "input", "name": "auto", "label": "Auto", "input_kind": "toggle"},
                        {"type": "input", "name": "pw", "label": "Password", "input_kind": "password"}
                      ]
                    }
                  ]
                }
              }
            }
        """.trimIndent()

        val panel = AuraWireJson.decodeFromString(CanvasPanel.serializer(), panelJson)
        val bp = parseA2UIBlueprint(panel)
        assertNotNull(bp)
        assertEquals("a2ui.v1", bp.schemaVersion)

        val sorted = sortAndFilterTableRows(
            headers = listOf("Region", "Cost"),
            rows = listOf(listOf("us", "40"), listOf("eu", "15"), listOf("ap", "25")),
            filterQuery = "",
            sortColumnIndex = 1,
            sortAscending = true,
        )
        assertEquals("eu", sorted.first()[0])

        val filtered = sortAndFilterTableRows(
            headers = listOf("Region", "Cost"),
            rows = listOf(listOf("us", "40"), listOf("eu", "15")),
            filterQuery = "40",
            sortColumnIndex = null,
            sortAscending = true,
            filterColumns = listOf("Region"),
        )
        assertEquals(0, filtered.size)

        val inputs = listOf(
            A2UINode(type = "input", name = "limit", label = "Limit", inputKind = "slider", min = 10.0, max = 100.0, step = 5.0),
            A2UINode(type = "input", name = "region", label = "Region", inputKind = "select", options = listOf(A2UISelectOption("eu", "EU"))),
            A2UINode(type = "input", name = "auto", label = "Auto", inputKind = "toggle"),
            A2UINode(type = "input", name = "pw", label = "Password", inputKind = "password"),
        )
        val payload = buildA2UIFormPayload(
            inputs = inputs,
            values = mapOf("limit" to 64.3, "region" to "eu", "auto" to true, "pw" to "should-drop"),
        )
        assertEquals("65", payload["limit"]?.jsonPrimitive?.content)
        assertEquals("eu", payload["region"]?.jsonPrimitive?.content)
        assertEquals("true", payload["auto"]?.jsonPrimitive?.content)
        assertTrue("pw" !in payload)

        var capturedPath = ""
        var capturedIdemKey = ""
        var capturedMethod: HttpMethod? = null
        val engine = MockEngine { request ->
            capturedPath = request.url.encodedPath
            capturedMethod = request.method
            capturedIdemKey = request.headers["Idempotency-Key"].orEmpty()
            respond(
                content = """{"interaction_id":"int_99","panel_version":3,"action_id":"apply_budget","submitted_turn":true,"session_id":"app/main/s1","tainted":true,"taint_source":"canvas_interaction","unlock_required":false}""",
                status = HttpStatusCode.OK,
                headers = headersOf(HttpHeaders.ContentType, "application/json"),
            )
        }
        val api = AuraApiClient(engine)
        val resp = api.interactCanvasPanel(
            baseUrl = "https://aura.local",
            credential = "tok",
            panelId = panel.id,
            req = CanvasInteractRequest(
                panelVersion = panel.version,
                actionId = "apply_budget",
                payload = payload,
                sessionId = panel.sessionId,
                idempotencyKey = "idem-a2ui-1",
            ),
            idempotencyKey = "idem-a2ui-1",
        )
        assertEquals(HttpMethod.Post, capturedMethod)
        assertEquals("/v1/app/canvas/panels/pnl_a2ui_1/interact", capturedPath)
        assertEquals("idem-a2ui-1", capturedIdemKey)
        assertEquals("int_99", resp.interactionId)
        assertTrue(resp.submittedTurn)
        assertTrue(resp.tainted)
    }
}
