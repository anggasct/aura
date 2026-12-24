package dev.aura.mobile.ui.screens

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import dev.aura.mobile.protocol.CatalogToolEntry
import dev.aura.mobile.protocol.PersonaCapabilitiesCatalog
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.state.PERSONA_TOOL_PRESETS
import dev.aura.mobile.ui.theme.LocalAuraColors

@Immutable
internal data class PersonaCapabilitiesSelection(
    val audience: String,
    val toolsInherited: Boolean,
    val selectedTools: List<String>,
    val selectedPlugins: List<String>,
    val selectedKnowledge: List<String>,
)

@Immutable
internal data class PersonaCapabilitiesCallbacks(
    val onChangeTools: (tools: List<String>, inherited: Boolean) -> Unit,
    val onChangePlugins: (List<String>) -> Unit,
    val onChangeKnowledge: (List<String>) -> Unit,
)

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun PersonaCapabilitiesPicker(
    catalog: PersonaCapabilitiesCatalog?,
    selection: PersonaCapabilitiesSelection,
    callbacks: PersonaCapabilitiesCallbacks,
) {
    val c = LocalAuraColors.current
    var search by remember { mutableStateOf("") }
    val audience = selection.audience.lowercase().ifBlank { "owner" }
    val isOwner = audience == "owner"
    val isPublic = audience == "public"

    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(
            text = when {
                isOwner -> "CAPABILITIES & TOOLS (BIOMETRIC)"
                isPublic -> "PUBLIC ALLOWED TOOLS (BIOMETRIC)"
                else -> "TRUSTED ALLOWED TOOLS (BIOMETRIC)"
            },
            style = MaterialTheme.typography.labelSmall,
            color = c.ink3,
        )
        Text(
            text = when {
                isOwner -> "Choose a preset or toggle built-in tools, plugins, MCP servers, and knowledge bases."
                isPublic -> "Public personas only allow explicitly selected read-only tools. Plugins and MCP stay blocked."
                else -> "Trusted personas only allow explicitly selected tools. Owner operations stay blocked."
            },
            style = MaterialTheme.typography.bodySmall,
            color = c.ink2,
        )

        if (isOwner) {
            PersonaPresetRow(
                catalog = catalog,
                selection = selection,
                onChangeTools = callbacks.onChangeTools,
            )
        }

        if (catalog == null) {
            Text(
                text = "Loading available tools from your Aura server…",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
            )
            return
        }

        WizardTextField(
            label = "SEARCH CAPABILITIES",
            value = search,
            onValueChange = { search = it },
            placeholder = "Filter tools, plugins, MCP, or knowledge…",
        )

        val query = search.trim().lowercase()
        val groupedTools = remember(catalog.tools, query) {
            catalog.tools
                .filter { tool ->
                    query.isEmpty() ||
                        tool.label.lowercase().contains(query) ||
                        tool.description.lowercase().contains(query) ||
                        tool.categoryLabel.lowercase().contains(query) ||
                        tool.name.lowercase().contains(query)
                }
                .groupBy { it.categoryLabel.ifBlank { it.category } }
        }

        groupedTools.forEach { (categoryLabel, items) ->
            PersonaToolCategoryChips(
                categoryLabel = categoryLabel,
                items = items,
                allTools = catalog.tools,
                selection = selection,
                onChangeTools = callbacks.onChangeTools,
            )
        }

        PersonaPluginAndMcpSection(
            catalog = catalog,
            query = query,
            selection = selection,
            callbacks = callbacks,
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun PersonaPresetRow(
    catalog: PersonaCapabilitiesCatalog?,
    selection: PersonaCapabilitiesSelection,
    onChangeTools: (List<String>, Boolean) -> Unit,
) {
    val mcpEntries = selection.selectedTools.filter { it.startsWith("mcp_") }
    val nonMcp = selection.selectedTools.filterNot { it.startsWith("mcp_") }.sorted()
    val known = catalog?.tools?.map { it.name }?.toSet().orEmpty()
    val activePresetId = when {
        selection.toolsInherited && mcpEntries.isEmpty() -> "all"
        else -> PERSONA_TOOL_PRESETS.firstOrNull { preset ->
            if (preset.id == "all") return@firstOrNull false
            val expected = (if (known.isEmpty()) preset.tools else preset.tools.filter { it in known }).sorted()
            expected.isNotEmpty() && expected == nonMcp
        }?.id ?: "custom"
    }

    FlowRow(
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        PERSONA_TOOL_PRESETS.forEach { preset ->
            AuraPillChip(
                label = preset.label,
                selected = activePresetId == preset.id,
                onClick = {
                    if (preset.id == "all") {
                        onChangeTools(mcpEntries, mcpEntries.isEmpty())
                    } else {
                        val resolved = if (known.isEmpty()) preset.tools else preset.tools.filter { it in known }
                        onChangeTools(resolved + mcpEntries, false)
                    }
                },
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun PersonaToolCategoryChips(
    categoryLabel: String,
    items: List<CatalogToolEntry>,
    allTools: List<CatalogToolEntry>,
    selection: PersonaCapabilitiesSelection,
    onChangeTools: (List<String>, Boolean) -> Unit,
) {
    val c = LocalAuraColors.current
    val audience = selection.audience.lowercase().ifBlank { "owner" }
    val isOwner = audience == "owner"
    val isPublic = audience == "public"

    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text(
            text = categoryLabel.uppercase(),
            style = MaterialTheme.typography.labelSmall,
            color = c.ink3,
        )
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            items.forEach { tool ->
                val disallowed = (audience == "trusted" && !tool.allowTrusted) || (isPublic && !tool.allowPublic)
                val checked = !disallowed && (
                    (isOwner && selection.toolsInherited && (!tool.optIn || tool.ownerOnly)) ||
                        tool.name in selection.selectedTools
                    )
                val suffix = when {
                    disallowed -> " · Locked"
                    !tool.available -> " · Off"
                    else -> ""
                }
                AuraPillChip(
                    label = "${tool.label.ifBlank { tool.name }}$suffix",
                    selected = checked,
                    enabled = !disallowed,
                    onClick = {
                        val mcpEntries = selection.selectedTools.filter { it.startsWith("mcp_") }
                        val base = if (isOwner && selection.toolsInherited) {
                            allTools.filter { !it.optIn || it.ownerOnly }.map { it.name } + mcpEntries
                        } else {
                            selection.selectedTools
                        }
                        val next = if (tool.name in base) base - tool.name else base + tool.name
                        onChangeTools(next, false)
                    },
                )
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun PersonaPluginAndMcpSection(
    catalog: PersonaCapabilitiesCatalog,
    query: String,
    selection: PersonaCapabilitiesSelection,
    callbacks: PersonaCapabilitiesCallbacks,
) {
    val c = LocalAuraColors.current
    val audience = selection.audience.lowercase().ifBlank { "owner" }
    val isPublic = audience == "public"
    val isOwner = audience == "owner"

    val plugins = catalog.plugins.filter {
        query.isEmpty() || it.name.lowercase().contains(query) || it.id.lowercase().contains(query)
    }
    val mcpServers = catalog.mcpServers.filter {
        query.isEmpty() || it.name.lowercase().contains(query)
    }
    val collections = catalog.knowledgeCollections.filter {
        query.isEmpty() || it.name.lowercase().contains(query) || it.id.lowercase().contains(query)
    }

    if (!isPublic && plugins.isNotEmpty()) {
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("INSTALLED PLUGINS", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                plugins.forEach { plug ->
                    val selected = plug.id in selection.selectedPlugins
                    AuraPillChip(
                        label = plug.name.ifBlank { plug.id },
                        selected = selected,
                        onClick = {
                            val next = if (selected) selection.selectedPlugins - plug.id else selection.selectedPlugins + plug.id
                            callbacks.onChangePlugins(next)
                        },
                    )
                }
            }
        }
    }

    if (!isPublic && mcpServers.isNotEmpty()) {
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("MCP SERVERS", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                mcpServers.forEach { srv ->
                    val selected = srv.entry in selection.selectedTools
                    AuraPillChip(
                        label = srv.name,
                        selected = selected,
                        onClick = {
                            val base = if (isOwner && selection.toolsInherited) {
                                catalog.tools.filter { !it.optIn || it.ownerOnly }.map { it.name }
                            } else {
                                selection.selectedTools
                            }
                            val next = if (selected) base - srv.entry else base + srv.entry
                            callbacks.onChangeTools(next, false)
                        },
                    )
                }
            }
        }
    }

    if (collections.isNotEmpty()) {
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("KNOWLEDGE COLLECTIONS", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                collections.forEach { col ->
                    val selected = col.id in selection.selectedKnowledge
                    AuraPillChip(
                        label = col.name.ifBlank { col.id },
                        selected = selected,
                        onClick = {
                            val next = if (selected) selection.selectedKnowledge - col.id else selection.selectedKnowledge + col.id
                            callbacks.onChangeKnowledge(next)
                        },
                    )
                }
            }
        }
    }
}
