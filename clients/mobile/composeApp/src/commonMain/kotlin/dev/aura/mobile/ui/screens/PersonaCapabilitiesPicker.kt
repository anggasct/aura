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
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.PERSONA_TOOL_PRESETS
import dev.aura.mobile.ui.theme.LocalAuraColors

@Immutable
internal data class PersonaCapabilitiesSelection(
    val audience: String,
    val isMainBuiltin: Boolean = false,
    val isBuiltinSpecialist: Boolean = false,
    val toolsInherited: Boolean,
    val selectedTools: List<String>,
    val selectedPlugins: List<String>,
    val selectedKnowledge: List<String>,
)

@Immutable
internal data class PersonaCapabilitiesCatalogUi(
    val catalog: PersonaCapabilitiesCatalog? = null,
    val loading: Boolean = false,
    val error: String? = null,
)

@Immutable
internal data class PersonaCapabilitiesCallbacks(
    val onChangeTools: (tools: List<String>, inherited: Boolean) -> Unit,
    val onChangePlugins: (List<String>) -> Unit,
    val onChangeKnowledge: (List<String>) -> Unit,
    val onRetryCatalog: () -> Unit = {},
)

private fun defaultEligibleTools(catalog: PersonaCapabilitiesCatalog?, isMainBuiltin: Boolean): List<String> =
    catalog?.tools
        ?.filter { !it.optIn || (isMainBuiltin && it.ownerOnly) }
        ?.map { it.name }
        .orEmpty()

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun PersonaCapabilitiesPicker(
    catalogUi: PersonaCapabilitiesCatalogUi,
    selection: PersonaCapabilitiesSelection,
    callbacks: PersonaCapabilitiesCallbacks,
) {
    val c = LocalAuraColors.current
    var search by remember { mutableStateOf("") }
    val audience = selection.audience.lowercase().ifBlank { "owner" }
    val isOwner = audience == "owner"
    val isPublic = audience == "public"
    val usesAllTools = isOwner && selection.toolsInherited && !selection.isBuiltinSpecialist
    val catalog = catalogUi.catalog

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
                usesAllTools = usesAllTools,
                onChangeTools = callbacks.onChangeTools,
            )
            if (selection.isBuiltinSpecialist && selection.toolsInherited) {
                Text(
                    text = "Using this built-in specialist's curated default tools. Toggle any tool below to customize.",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink3,
                )
            }
        }

        if (!catalogUi.error.isNullOrBlank()) {
            Text(
                text = catalogUi.error,
                style = MaterialTheme.typography.bodySmall,
                color = c.danger,
            )
            AuraActionButton(
                label = "Retry Loading Tools",
                leadingIcon = AuraIcons.Retry,
                variant = AuraButtonVariant.Secondary,
                fullWidth = true,
                onClick = callbacks.onRetryCatalog,
            )
        }

        if (catalog == null) {
            if (catalogUi.error.isNullOrBlank()) {
                Text(
                    text = if (catalogUi.loading) {
                        "Loading available tools from your Aura server…"
                    } else {
                        "Capabilities catalog unavailable. Tap Retry to reload."
                    },
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink3,
                )
                if (!catalogUi.loading) {
                    AuraActionButton(
                        label = "Retry Loading Tools",
                        leadingIcon = AuraIcons.Retry,
                        variant = AuraButtonVariant.Secondary,
                        fullWidth = true,
                        onClick = callbacks.onRetryCatalog,
                    )
                }
            }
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
                catalog = catalog,
                selection = selection,
                usesAllTools = usesAllTools,
                onChangeTools = callbacks.onChangeTools,
            )
        }

        PersonaPluginAndMcpSection(
            catalog = catalog,
            query = query,
            selection = selection,
            usesAllTools = usesAllTools,
            callbacks = callbacks,
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun PersonaPresetRow(
    catalog: PersonaCapabilitiesCatalog?,
    selection: PersonaCapabilitiesSelection,
    usesAllTools: Boolean,
    onChangeTools: (List<String>, Boolean) -> Unit,
) {
    val mcpEntries = selection.selectedTools.filter { it.startsWith("mcp_") }
    val nonMcp = selection.selectedTools.filterNot { it.startsWith("mcp_") || it.startsWith("plugin_") }.sorted()
    val known = catalog?.tools?.map { it.name }?.toSet().orEmpty()
    val activePresetId = when {
        usesAllTools && mcpEntries.isEmpty() -> "all"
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
                        if (selection.isBuiltinSpecialist) {
                            onChangeTools(defaultEligibleTools(catalog, false) + mcpEntries, false)
                        } else {
                            onChangeTools(mcpEntries, mcpEntries.isEmpty())
                        }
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
    catalog: PersonaCapabilitiesCatalog,
    selection: PersonaCapabilitiesSelection,
    usesAllTools: Boolean,
    onChangeTools: (List<String>, Boolean) -> Unit,
) {
    val c = LocalAuraColors.current
    val audience = selection.audience.lowercase().ifBlank { "owner" }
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
                    (usesAllTools && (!tool.optIn || (selection.isMainBuiltin && tool.ownerOnly))) ||
                        tool.name in selection.selectedTools
                    )
                val suffix = when {
                    disallowed -> " · Locked"
                    !tool.available -> " · Off in Security"
                    tool.risk != "read" -> " · Approval"
                    else -> ""
                }
                AuraPillChip(
                    label = "${tool.label.ifBlank { tool.name }}$suffix",
                    selected = checked,
                    enabled = !disallowed,
                    onClick = {
                        val mcpEntries = selection.selectedTools.filter { it.startsWith("mcp_") }
                        val base = if (usesAllTools) {
                            defaultEligibleTools(catalog, selection.isMainBuiltin) + mcpEntries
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
    usesAllTools: Boolean,
    callbacks: PersonaCapabilitiesCallbacks,
) {
    val c = LocalAuraColors.current
    val audience = selection.audience.lowercase().ifBlank { "owner" }
    val isPublic = audience == "public"

    val plugins = catalog.plugins.filter {
        query.isEmpty() || it.name.lowercase().contains(query) || it.id.lowercase().contains(query)
    }
    val mcpServers = catalog.mcpServers.filter {
        query.isEmpty() || it.name.lowercase().contains(query)
    }
    val collections = catalog.knowledgeCollections.filter {
        query.isEmpty() || it.name.lowercase().contains(query) || it.id.lowercase().contains(query)
    }

    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text("INSTALLED PLUGINS", style = MaterialTheme.typography.labelSmall, color = c.ink3)
        when {
            isPublic -> Text("Plugins cannot be attached to public personas.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
            plugins.isEmpty() -> Text("No plugins installed yet.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
            else -> FlowRow(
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

    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text("MCP SERVERS", style = MaterialTheme.typography.labelSmall, color = c.ink3)
        when {
            isPublic -> Text("MCP servers cannot be attached to public personas.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
            mcpServers.isEmpty() -> Text("No external MCP servers configured yet.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
            else -> FlowRow(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                mcpServers.forEach { srv ->
                    val selected = srv.entry in selection.selectedTools
                    AuraPillChip(
                        label = srv.name,
                        selected = selected,
                        onClick = {
                            val base = if (usesAllTools) {
                                defaultEligibleTools(catalog, selection.isMainBuiltin)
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

    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text("KNOWLEDGE COLLECTIONS", style = MaterialTheme.typography.labelSmall, color = c.ink3)
        if (collections.isEmpty()) {
            Text("No knowledge collections added yet.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
        } else {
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
