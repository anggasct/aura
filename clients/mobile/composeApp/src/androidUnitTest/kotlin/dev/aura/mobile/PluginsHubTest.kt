package dev.aura.mobile

import dev.aura.mobile.protocol.DiscoverPluginItem
import dev.aura.mobile.protocol.InstalledMCPServerItem
import dev.aura.mobile.protocol.InstalledPluginItem
import dev.aura.mobile.protocol.InstalledPluginsBundle
import dev.aura.mobile.protocol.PersonaSummary
import dev.aura.mobile.protocol.PluginsCatalogResponse
import dev.aura.mobile.ui.screens.WorkspaceHubState
import dev.aura.mobile.ui.screens.WorkspaceModuleId
import dev.aura.mobile.ui.screens.buildWorkspaceHubItems
import dev.aura.mobile.ui.state.PluginsHubFilter
import dev.aura.mobile.ui.state.buildMobileAddMcpPatch
import dev.aura.mobile.ui.state.buildMobilePersonaPluginPatch
import dev.aura.mobile.ui.state.filterInstalledMcpServers
import dev.aura.mobile.ui.state.filterInstalledPlugins
import dev.aura.mobile.ui.state.groupDiscoverShelves
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class PluginsHubTest {

    private val sampleCatalog = PluginsCatalogResponse(
        installed = InstalledPluginsBundle(
            plugins = listOf(
                InstalledPluginItem(id = "gmail", name = "Gmail", description = "Email connector"),
                InstalledPluginItem(id = "github", name = "GitHub", description = "PR and CI connector"),
            ),
            mcpServers = listOf(
                InstalledMCPServerItem(name = "context7", entry = "mcp_context7", transport = "stdio", trusted = true),
            ),
        ),
        discover = listOf(
            DiscoverPluginItem(
                id = "gmail",
                kind = "connector",
                category = "google_workspace",
                categoryLabel = "Google Workspace",
                name = "Gmail",
                description = "Search and send Gmail messages",
            ),
            DiscoverPluginItem(
                id = "context7",
                kind = "mcp_preset",
                category = "curated_mcp",
                categoryLabel = "Curated MCP Presets",
                name = "Context7",
                description = "Library docs",
            ),
        ),
        googleOAuthConfigured = true,
    )

    @Test
    fun filtersAndGroupsInstalledAndDiscoverItems() {
        assertEquals(2, filterInstalledPlugins(sampleCatalog, PluginsHubFilter.ALL, "").size)
        assertEquals(1, filterInstalledPlugins(sampleCatalog, PluginsHubFilter.CONNECTORS, "git").size)
        assertEquals(0, filterInstalledPlugins(sampleCatalog, PluginsHubFilter.MCP, "").size)
        assertEquals(1, filterInstalledMcpServers(sampleCatalog, PluginsHubFilter.MCP, "context").size)

        val shelves = groupDiscoverShelves(sampleCatalog, PluginsHubFilter.ALL, "")
        assertEquals(2, shelves.size)
        assertEquals("google_workspace", shelves[0].category)
        assertEquals("curated_mcp", shelves[1].category)
    }

    @Test
    fun buildsValidPersonaPluginAndMcpConfigPatches() {
        val pluginPatch = buildMobilePersonaPluginPatch(
            configRoot = null,
            personaId = "main",
            pluginId = "gmail",
            enable = true,
        )
        val defs = pluginPatch["agents"]!!.jsonObject["definitions"]!!.jsonArray
        assertEquals("main", defs[0].jsonObject["id"]!!.jsonPrimitive.content)
        assertEquals("gmail", defs[0].jsonObject["plugins"]!!.jsonArray[0].jsonPrimitive.content)

        val mcpPatch = buildMobileAddMcpPatch(
            configRoot = null,
            name = "supabase",
            transport = "stdio",
            command = "/usr/local/bin/npx",
            args = listOf("-y", "@supabase/mcp-server-supabase@latest"),
            url = "",
            staticCredentialVaultName = null,
            environmentSecrets = mapOf("SUPABASE_ACCESS_TOKEN" to "vault://aura_mcp_supabase_token"),
            enableForAura = true,
            personas = listOf(PersonaSummary(id = "main", name = "Aura", tools = listOf("read_file"))),
        )
        val servers = mcpPatch["mcp"]!!.jsonObject["servers"]!!.jsonArray
        assertEquals("supabase", servers[0].jsonObject["name"]!!.jsonPrimitive.content)
        assertEquals("stdio", servers[0].jsonObject["transport"]!!.jsonPrimitive.content)
        assertEquals(
            "vault://aura_mcp_supabase_token",
            servers[0].jsonObject["environment"]!!.jsonObject["SUPABASE_ACCESS_TOKEN"]!!.jsonPrimitive.content,
        )
        val agentTools = mcpPatch["agents"]!!.jsonObject["definitions"]!!.jsonArray[0]
            .jsonObject["tools"]!!.jsonArray
            .map { it.jsonPrimitive.content }
        assertTrue("mcp_supabase" in agentTools)

        val ssePatch = buildMobileAddMcpPatch(
            configRoot = null,
            name = "legacy",
            transport = "legacy_sse",
            command = "",
            args = emptyList(),
            url = "https://sse.example.com/events",
            staticCredentialVaultName = null,
            compatibilityAck = true,
            enableForAura = false,
            personas = emptyList(),
        )
        val sseServer = ssePatch["mcp"]!!.jsonObject["servers"]!!.jsonArray[0].jsonObject
        assertEquals("true", sseServer["compatibility_ack"]!!.jsonPrimitive.content)
    }

    @Test
    fun workspaceHubIncludesPluginsHubTile() {
        val items = buildWorkspaceHubItems(WorkspaceHubState(showPluginsHub = true, installedPluginsCount = 3))
        val pluginsTile = items.firstOrNull { it.id == WorkspaceModuleId.PLUGINS_HUB }
        assertTrue(pluginsTile != null)
        assertEquals("Plugins", pluginsTile.title)
        assertEquals(3, pluginsTile.badgeCount)
    }
}
