package dev.aura.mobile

import dev.aura.mobile.protocol.PersonaCapabilitiesCatalog
import dev.aura.mobile.protocol.PersonaSummary
import dev.aura.mobile.ui.state.ConfigDocumentParsers
import dev.aura.mobile.ui.state.ConfigPatchBuilders
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class PersonaCapabilitiesPickerTest {
    private val json = Json { ignoreUnknownKeys = true }

    @Test
    fun decodesCapabilitiesCatalogAndMergesEnrichedPersonaSummary() {
        val raw = """
            {
              "tools": [
                {
                  "name": "web_search",
                  "label": "Web Search",
                  "description": "Search the web",
                  "category": "web",
                  "category_label": "Web & Research",
                  "risk": "read",
                  "opt_in": false,
                  "owner_only": false,
                  "required_capabilities": ["provider-search"],
                  "missing_capabilities": [],
                  "available": true,
                  "allow_trusted": true,
                  "allow_public": true
                }
              ],
              "plugins": [
                {
                  "id": "gmail",
                  "name": "Gmail",
                  "description": "Gmail access",
                  "state": "active",
                  "enabled": true,
                  "tools": ["plugin_gmail_search"]
                }
              ],
              "mcp_servers": [
                {
                  "name": "context7",
                  "entry": "mcp_context7",
                  "transport": "streamable_http",
                  "trusted": true,
                  "tools": ["mcp_context7_query"]
                }
              ],
              "knowledge_collections": [
                {
                  "id": "notes",
                  "name": "notes",
                  "trusted": true
                }
              ]
            }
        """.trimIndent()

        val catalog = json.decodeFromString(PersonaCapabilitiesCatalog.serializer(), raw)
        assertEquals(1, catalog.tools.size)
        assertEquals("Web Search", catalog.tools[0].label)
        assertEquals(1, catalog.plugins.size)
        assertEquals("gmail", catalog.plugins[0].id)
        assertEquals("mcp_context7", catalog.mcpServers[0].entry)
        assertEquals("notes", catalog.knowledgeCollections[0].id)

        val merged = ConfigDocumentParsers.mergePersonas(
            runtimePersonas = listOf(
                PersonaSummary(
                    id = "main",
                    name = "Aura",
                    isDefault = true,
                    isBuiltin = true,
                    toolsInherited = true,
                    tools = listOf("web_search", "aura_operation_search"),
                    plugins = listOf("gmail"),
                    knowledge = listOf("notes"),
                ),
            ),
            config = null,
        )
        assertEquals(1, merged.size)
        assertTrue(merged[0].toolsInherited)
        assertEquals(listOf("gmail"), merged[0].plugins)
        assertEquals(listOf("notes"), merged[0].knowledge)
    }

    @Test
    fun stripsOperationToolsAndEmitsTrustedPublicCeilingsCleanly() {
        val patch = ConfigPatchBuilders.buildPersonaInlineSoulAndBudgetPatch(
            personaId = "support",
            personaName = "Support",
            inlineSoul = "Help trusted callers.",
            budgetTokens = 16000,
            audience = "trusted",
            tools = listOf("web_search", "mcp_context7", "aura_operation_search"),
            plugins = listOf("gmail"),
            knowledge = listOf("notes"),
            principalTools = listOf("web_search", "mcp_context7", "plugin_gmail", "aura_operation_search"),
        )
        val defs = ((patch["agents"] as JsonObject)["definitions"] as JsonArray)
        val def = defs[0] as JsonObject
        val toolsList = (def["tools"] as JsonArray).map { it.jsonPrimitive.content }
        val principalList = (def["principal_tools"] as JsonArray).map { it.jsonPrimitive.content }
        val pluginsList = (def["plugins"] as JsonArray).map { it.jsonPrimitive.content }

        assertFalse("aura_operation_search" in toolsList)
        assertFalse("aura_operation_search" in principalList)
        assertTrue("mcp_context7" in toolsList)
        assertTrue("mcp_context7" in principalList)
        assertTrue("plugin_gmail" in principalList)
        assertEquals(listOf("gmail"), pluginsList)
    }
}
