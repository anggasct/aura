package dev.aura.mobile.ui.state

import androidx.compose.runtime.Immutable
import dev.aura.mobile.protocol.DiscoverPluginItem
import dev.aura.mobile.protocol.InstalledMCPServerItem
import dev.aura.mobile.protocol.InstalledPluginItem
import dev.aura.mobile.protocol.InstalledSkillItem
import dev.aura.mobile.protocol.PersonaSummary
import dev.aura.mobile.protocol.PluginOAuthStartResponse
import dev.aura.mobile.protocol.PluginsCatalogResponse
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put

enum class PluginsHubFilter(val label: String) {
    ALL("All"),
    CONNECTORS("Connectors"),
    MCP("MCP"),
    SKILLS("Skills"),
}

@Immutable
data class DiscoverShelfGroup(
    val category: String,
    val label: String,
    val items: List<DiscoverPluginItem>,
)

@Immutable
data class PluginsHubUiState(
    val catalog: PluginsCatalogResponse? = null,
    val loading: Boolean = false,
    val error: String? = null,
    val notice: String? = null,
    val busyId: String? = null,
    val searchQuery: String = "",
    val filter: PluginsHubFilter = PluginsHubFilter.ALL,
    val activeOAuthPluginId: String? = null,
    val oauthStart: PluginOAuthStartResponse? = null,
)

fun filterInstalledPlugins(
    catalog: PluginsCatalogResponse?,
    filter: PluginsHubFilter,
    query: String,
): List<InstalledPluginItem> {
    if (catalog == null || (filter != PluginsHubFilter.ALL && filter != PluginsHubFilter.CONNECTORS)) {
        return emptyList()
    }
    val q = query.trim().lowercase()
    return catalog.installed.plugins.filter { item ->
        q.isEmpty() ||
            item.name.lowercase().contains(q) ||
            item.id.lowercase().contains(q) ||
            item.description.lowercase().contains(q)
    }
}

fun filterInstalledMcpServers(
    catalog: PluginsCatalogResponse?,
    filter: PluginsHubFilter,
    query: String,
): List<InstalledMCPServerItem> {
    if (catalog == null || (filter != PluginsHubFilter.ALL && filter != PluginsHubFilter.MCP)) {
        return emptyList()
    }
    val q = query.trim().lowercase()
    return catalog.installed.mcpServers.filter { srv ->
        q.isEmpty() ||
            srv.name.lowercase().contains(q) ||
            srv.targetSummary.lowercase().contains(q)
    }
}

fun filterInstalledSkills(
    catalog: PluginsCatalogResponse?,
    filter: PluginsHubFilter,
    query: String,
): List<InstalledSkillItem> {
    if (catalog == null || (filter != PluginsHubFilter.ALL && filter != PluginsHubFilter.SKILLS)) {
        return emptyList()
    }
    val q = query.trim().lowercase()
    return catalog.installed.skills.filter { skill ->
        q.isEmpty() ||
            skill.name.lowercase().contains(q) ||
            skill.description.lowercase().contains(q)
    }
}

fun groupDiscoverShelves(
    catalog: PluginsCatalogResponse?,
    filter: PluginsHubFilter,
    query: String,
): List<DiscoverShelfGroup> {
    if (catalog == null) return emptyList()
    val q = query.trim().lowercase()
    val filtered = catalog.discover.filter { item ->
        val kindOk = when (filter) {
            PluginsHubFilter.ALL -> true
            PluginsHubFilter.CONNECTORS -> item.kind == "connector"
            PluginsHubFilter.MCP -> item.kind == "mcp_preset"
            PluginsHubFilter.SKILLS -> item.kind == "skill"
        }
        if (!kindOk) return@filter false
        if (q.isEmpty()) return@filter true
        item.name.lowercase().contains(q) ||
            item.description.lowercase().contains(q) ||
            item.categoryLabel.lowercase().contains(q) ||
            item.toolsPreview.any { it.lowercase().contains(q) }
    }
    val grouped = linkedMapOf<String, MutableList<DiscoverPluginItem>>()
    val labels = mutableMapOf<String, String>()
    for (item in filtered) {
        grouped.getOrPut(item.category) { mutableListOf() }.add(item)
        labels.putIfAbsent(item.category, item.categoryLabel.ifBlank { item.category })
    }
    return grouped.entries.map { (cat, items) ->
        DiscoverShelfGroup(category = cat, label = labels[cat] ?: cat, items = items)
    }
}

fun buildMobilePersonaPluginPatch(
    configRoot: JsonObject?,
    personaId: String,
    pluginId: String,
    enable: Boolean,
): JsonObject {
    val existingDefs = configRoot
        ?.get("agents")
        ?.let { it as? JsonObject }
        ?.get("definitions")
        ?.let { it as? JsonArray }
        ?.mapNotNull { it as? JsonObject }
        ?.toMutableList()
        ?: mutableListOf()

    val idx = existingDefs.indexOfFirst {
        it["id"]?.jsonPrimitive?.content == personaId
    }
    val currentObj = if (idx >= 0) existingDefs[idx] else buildJsonObject { put("id", personaId) }
    val currentPlugins = currentObj["plugins"]
        ?.let { it as? JsonArray }
        ?.mapNotNull { (it as? JsonPrimitive)?.content }
        ?.filter { it.isNotBlank() }
        ?: emptyList()
    val nextPlugins = if (enable) {
        (currentPlugins + pluginId).distinct().sorted()
    } else {
        currentPlugins.filterNot { it == pluginId }
    }
    val updatedObj = buildJsonObject {
        for ((k, v) in currentObj) {
            if (k != "plugins") put(k, v)
        }
        put("plugins", buildJsonArray { nextPlugins.forEach { add(JsonPrimitive(it)) } })
    }
    if (idx >= 0) {
        existingDefs[idx] = updatedObj
    } else {
        existingDefs.add(updatedObj)
    }
    return buildJsonObject {
        put(
            "agents",
            buildJsonObject {
                put("definitions", buildJsonArray { existingDefs.forEach { add(it) } })
            },
        )
    }
}

fun buildMobilePersonaMcpPatch(
    configRoot: JsonObject?,
    personaId: String,
    mcpEntry: String,
    enable: Boolean,
    personas: List<PersonaSummary>,
): JsonObject {
    val existingDefs = configRoot
        ?.get("agents")
        ?.let { it as? JsonObject }
        ?.get("definitions")
        ?.let { it as? JsonArray }
        ?.mapNotNull { it as? JsonObject }
        ?.toMutableList()
        ?: mutableListOf()

    val idx = existingDefs.indexOfFirst {
        it["id"]?.jsonPrimitive?.content == personaId
    }
    val summary = personas.firstOrNull { it.id == personaId }
    val currentObj = if (idx >= 0) existingDefs[idx] else buildJsonObject { put("id", personaId) }
    val baseTools = currentObj["tools"]
        ?.let { it as? JsonArray }
        ?.mapNotNull { (it as? JsonPrimitive)?.content }
        ?.filter { it.isNotBlank() }
        ?: summary?.tools?.filter { it.isNotBlank() }
        ?: emptyList()
    val nextTools = if (enable) {
        (baseTools + mcpEntry).distinct()
    } else {
        baseTools.filterNot { it == mcpEntry }
    }
    val updatedObj = buildJsonObject {
        for ((k, v) in currentObj) {
            if (k != "tools") put(k, v)
        }
        put("tools", buildJsonArray { nextTools.forEach { add(JsonPrimitive(it)) } })
    }
    if (idx >= 0) {
        existingDefs[idx] = updatedObj
    } else {
        existingDefs.add(updatedObj)
    }
    return buildJsonObject {
        put(
            "agents",
            buildJsonObject {
                put("definitions", buildJsonArray { existingDefs.forEach { add(it) } })
            },
        )
    }
}

fun buildMobileAddMcpPatch(
    configRoot: JsonObject?,
    name: String,
    transport: String,
    command: String,
    args: List<String>,
    url: String,
    staticCredentialVaultName: String?,
    environmentSecrets: Map<String, String> = emptyMap(),
    compatibilityAck: Boolean = false,
    enableForAura: Boolean,
    personas: List<PersonaSummary>,
): JsonObject {
    val cleanName = name.trim().lowercase()
    val existingServers = configRoot
        ?.get("mcp")
        ?.let { it as? JsonObject }
        ?.get("servers")
        ?.let { it as? JsonArray }
        ?.mapNotNull { it as? JsonObject }
        ?.toMutableList()
        ?: mutableListOf()

    val serverObj = buildJsonObject {
        put("name", cleanName)
        put("transport", transport)
        if (transport == "stdio") {
            put("command", command.trim())
            val cleanedArgs = args.map { it.trim() }.filter { it.isNotEmpty() }
            if (cleanedArgs.isNotEmpty()) {
                put("args", buildJsonArray { cleanedArgs.forEach { add(JsonPrimitive(it)) } })
            }
            if (environmentSecrets.isNotEmpty()) {
                put(
                    "environment",
                    buildJsonObject {
                        for ((k, v) in environmentSecrets) {
                            put(k, v)
                        }
                    },
                )
            }
        } else {
            put("url", url.trim())
            if (transport == "legacy_sse" && compatibilityAck) {
                put("compatibility_ack", true)
            }
            if (!staticCredentialVaultName.isNullOrBlank()) {
                put(
                    "auth",
                    buildJsonObject {
                        put(
                            "static",
                            buildJsonObject {
                                put("header", "Authorization")
                                put("credential_ref", "vault://$staticCredentialVaultName")
                            },
                        )
                    },
                )
            }
        }
    }

    val existingIdx = existingServers.indexOfFirst {
        it["name"]?.jsonPrimitive?.content?.lowercase() == cleanName
    }
    if (existingIdx >= 0) {
        existingServers[existingIdx] = serverObj
    } else {
        existingServers.add(serverObj)
    }

    return buildJsonObject {
        put(
            "mcp",
            buildJsonObject {
                put("servers", buildJsonArray { existingServers.forEach { add(it) } })
            },
        )
        if (enableForAura) {
            val binding = buildMobilePersonaMcpPatch(configRoot, "main", "mcp_$cleanName", true, personas)
            binding["agents"]?.let { put("agents", it) }
        }
    }
}
