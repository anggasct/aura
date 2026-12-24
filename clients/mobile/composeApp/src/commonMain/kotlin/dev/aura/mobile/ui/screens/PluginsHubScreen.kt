package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Checkbox
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.protocol.DiscoverPluginItem
import dev.aura.mobile.protocol.InstalledMCPServerItem
import dev.aura.mobile.protocol.InstalledPluginItem
import dev.aura.mobile.protocol.InstalledSkillItem
import dev.aura.mobile.protocol.PersonaSummary
import dev.aura.mobile.protocol.PluginSecretRequirement
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.DiscoverShelfGroup
import dev.aura.mobile.ui.state.PluginsHubFilter
import dev.aura.mobile.ui.state.PluginsHubUiState
import dev.aura.mobile.ui.state.filterInstalledMcpServers
import dev.aura.mobile.ui.state.filterInstalledPlugins
import dev.aura.mobile.ui.state.filterInstalledSkills
import dev.aura.mobile.ui.state.groupDiscoverShelves
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors

@Immutable
data class PluginsHubCallbacks(
    val onBack: () -> Unit,
    val onRefresh: () -> Unit,
    val onSearchChange: (String) -> Unit,
    val onFilterChange: (PluginsHubFilter) -> Unit,
    val onInstallPluginRef: (String) -> Unit,
    val onInstallSkillRef: (String) -> Unit,
    val onApprovePlugin: (pluginId: String, digest: String, enableForAura: Boolean) -> Unit,
    val onDisablePlugin: (String) -> Unit,
    val onRemovePlugin: (String) -> Unit,
    val onApproveMcpTrust: (String) -> Unit,
    val onRevokeMcpTrust: (String) -> Unit,
    val onTogglePluginPersona: (pluginId: String, personaId: String, enable: Boolean) -> Unit,
    val onToggleMcpPersona: (mcpEntry: String, personaId: String, enable: Boolean) -> Unit,
    val onSavePluginSecrets: (pluginId: String?, isOAuth: Boolean, secrets: Map<String, String>, onSuccess: () -> Unit) -> Unit,
    val onStartOAuth: (pluginId: String, preferPaste: Boolean) -> Unit,
    val onCompleteOAuthPaste: (pluginId: String, state: String, callbackUrl: String, onSuccess: () -> Unit) -> Unit,
    val onAddMcpServer: (
        name: String,
        transport: String,
        command: String,
        args: List<String>,
        url: String,
        secretEnvKey: String?,
        secretVaultName: String?,
        secretValue: String?,
        compatibilityAck: Boolean,
        enableForAura: Boolean,
        onSuccess: () -> Unit,
    ) -> Unit,
    val onDismissNotice: () -> Unit,
)

private sealed interface PluginsHubSheet {
    data class PluginDetail(val pluginId: String) : PluginsHubSheet
    data class McpDetail(val serverName: String) : PluginsHubSheet
    data class ConnectPlugin(val pluginId: String) : PluginsHubSheet
    data object GoogleOAuthSetup : PluginsHubSheet
    data class AddMcp(val preset: DiscoverPluginItem?) : PluginsHubSheet
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PluginsHubScreen(
    state: PluginsHubUiState,
    personas: List<PersonaSummary>,
    callbacks: PluginsHubCallbacks,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    var activeSheet by remember { mutableStateOf<PluginsHubSheet?>(null) }

    val catalog = state.catalog
    val installedPlugins = remember(catalog, state.filter, state.searchQuery) {
        filterInstalledPlugins(catalog, state.filter, state.searchQuery)
    }
    val installedMcp = remember(catalog, state.filter, state.searchQuery) {
        filterInstalledMcpServers(catalog, state.filter, state.searchQuery)
    }
    val installedSkills = remember(catalog, state.filter, state.searchQuery) {
        filterInstalledSkills(catalog, state.filter, state.searchQuery)
    }
    val discoverShelves = remember(catalog, state.filter, state.searchQuery) {
        groupDiscoverShelves(catalog, state.filter, state.searchQuery)
    }
    val installedCount = installedPlugins.size + installedMcp.size + installedSkills.size

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(c.bg)
            .navigationBarsPadding(),
    ) {
        AuraTopBar(
            title = "Plugins",
            subtitle = "$installedCount installed",
            onNavigateBack = callbacks.onBack,
            actions = {
                AuraIconAction(
                    icon = AuraIcons.Plus,
                    contentDescription = "Add MCP Server",
                    onClick = { activeSheet = PluginsHubSheet.AddMcp(preset = null) },
                )
                AuraIconAction(
                    icon = AuraIcons.Retry,
                    contentDescription = "Refresh Plugins",
                    onClick = callbacks.onRefresh,
                )
            },
        )

        PluginsHubControlsBar(
            query = state.searchQuery,
            filter = state.filter,
            onQueryChange = callbacks.onSearchChange,
            onFilterChange = callbacks.onFilterChange,
        )

        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(AuraSpacing.Lg),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            if (!state.notice.isNullOrBlank()) {
                item(key = "notice") {
                    PluginsBannerCard(
                        text = state.notice,
                        isError = false,
                        actionLabel = "Dismiss",
                        onAction = callbacks.onDismissNotice,
                    )
                }
            }
            if (!state.error.isNullOrBlank()) {
                item(key = "error") {
                    PluginsBannerCard(
                        text = state.error,
                        isError = true,
                        actionLabel = "Retry",
                        onAction = callbacks.onRefresh,
                    )
                }
            }
            if (catalog != null && catalog.registryStatus.enabled && !catalog.registryStatus.reachable) {
                item(key = "registry_offline") {
                    PluginsBannerCard(
                        text = catalog.registryStatus.errorHint.ifBlank {
                            "Curated registry is unreachable; showing built-in catalog entries."
                        },
                        isError = false,
                    )
                }
            }

            if (state.loading && catalog == null) {
                item(key = "loading") {
                    Text(
                        text = "Loading Plugins Hub…",
                        style = MaterialTheme.typography.bodyMedium,
                        color = c.ink3,
                    )
                }
            } else if (catalog != null) {
                item(key = "your_plugins_header") {
                    Text(
                        text = "Your Plugins ($installedCount)",
                        style = MaterialTheme.typography.titleSmall,
                        color = c.ink,
                    )
                }
                if (installedCount == 0) {
                    item(key = "your_plugins_empty") {
                        Text(
                            text = "No plugins or MCP servers installed yet. Pick one from Discover below or tap + to add an MCP server.",
                            style = MaterialTheme.typography.bodySmall,
                            color = c.ink3,
                        )
                    }
                } else {
                    items(installedPlugins.size, key = { "plug:${installedPlugins[it].id}" }) { idx ->
                        val item = installedPlugins[idx]
                        InstalledPluginRowCard(
                            item = item,
                            onConnect = { activeSheet = PluginsHubSheet.ConnectPlugin(item.id) },
                            onDetails = { activeSheet = PluginsHubSheet.PluginDetail(item.id) },
                        )
                    }
                    items(installedMcp.size, key = { "mcp:${installedMcp[it].name}" }) { idx ->
                        val item = installedMcp[idx]
                        InstalledMcpRowCard(
                            item = item,
                            onDetails = { activeSheet = PluginsHubSheet.McpDetail(item.name) },
                        )
                    }
                    items(installedSkills.size, key = { "skill:${installedSkills[it].id}" }) { idx ->
                        InstalledSkillRowCard(item = installedSkills[idx])
                    }
                }

                items(discoverShelves.size, key = { "shelf:${discoverShelves[it].category}" }) { idx ->
                    val shelf = discoverShelves[idx]
                    DiscoverShelfBlock(
                        shelf = shelf,
                        googleConfigured = catalog.googleOAuthConfigured,
                        busyId = state.busyId,
                        onOpenGoogleSetup = { activeSheet = PluginsHubSheet.GoogleOAuthSetup },
                        onAddDiscover = { item ->
                            when (item.kind) {
                                "mcp_preset" -> activeSheet = PluginsHubSheet.AddMcp(preset = item)
                                "skill" -> callbacks.onInstallSkillRef(item.registryRef.ifBlank { item.id })
                                else -> callbacks.onInstallPluginRef(item.registryRef.ifBlank { item.id })
                            }
                        },
                    )
                }
            }
        }
    }

    val sheet = activeSheet
    if (sheet != null) {
        val sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true)
        ModalBottomSheet(
            onDismissRequest = { activeSheet = null },
            sheetState = sheetState,
            containerColor = c.surface,
        ) {
            PluginsHubSheetHost(
                sheet = sheet,
                state = state,
                personas = personas,
                callbacks = callbacks,
                onSwitchSheet = { activeSheet = it },
                onClose = { activeSheet = null },
            )
        }
    }
}

@Composable
private fun PluginsHubControlsBar(
    query: String,
    filter: PluginsHubFilter,
    onQueryChange: (String) -> Unit,
    onFilterChange: (PluginsHubFilter) -> Unit,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Sm),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        OutlinedTextField(
            value = query,
            onValueChange = onQueryChange,
            placeholder = { Text("Search connectors, MCP, or skills…") },
            singleLine = true,
            modifier = Modifier.fillMaxWidth(),
        )
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState()),
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            PluginsHubFilter.entries.forEach { tab ->
                val selected = tab == filter
                Box(
                    modifier = Modifier
                        .heightIn(min = 48.dp)
                        .clickable(role = Role.Tab) { onFilterChange(tab) },
                    contentAlignment = Alignment.Center,
                ) {
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(99.dp))
                            .background(if (selected) c.ink else c.surface2)
                            .padding(horizontal = 14.dp, vertical = 7.dp),
                    ) {
                        Text(
                            text = tab.label,
                            style = MaterialTheme.typography.labelMedium,
                            color = if (selected) c.bg else c.ink2,
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun PluginsBannerCard(
    text: String,
    isError: Boolean,
    actionLabel: String? = null,
    onAction: (() -> Unit)? = null,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Md)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(if (isError) c.dangerBg else c.surface2)
            .border(1.dp, if (isError) c.danger.copy(alpha = 0.4f) else c.hairline, shape)
            .padding(AuraSpacing.Md),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Text(
            text = text,
            style = MaterialTheme.typography.bodySmall,
            color = if (isError) c.danger else c.ink2,
            modifier = Modifier.weight(1f),
        )
        if (actionLabel != null && onAction != null) {
            AuraActionButton(
                label = actionLabel,
                variant = AuraButtonVariant.Subtle,
                dense = true,
                onClick = onAction,
            )
        }
    }
}

@Composable
private fun InstalledPluginRowCard(
    item: InstalledPluginItem,
    onConnect: () -> Unit,
    onDetails: () -> Unit,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    val statusText = when {
        item.pendingApproval -> "Needs Approval"
        !item.enabled -> "Disabled"
        item.authStatus == "connected" -> "Connected"
        item.authStatus == "needs_login" -> "Needs Sign-In"
        item.authStatus == "needs_credentials" -> "Needs Setup"
        item.authStatus == "error" -> "Auth Error"
        else -> "Active"
    }
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape)
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = item.name.ifBlank { item.id },
                style = MaterialTheme.typography.titleSmall,
                color = c.ink,
                modifier = Modifier.weight(1f),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = statusText,
                style = MaterialTheme.typography.labelSmall,
                color = if (statusText == "Connected" || statusText == "Active") c.ok else c.warn,
            )
        }
        if (item.description.isNotBlank()) {
            Text(
                text = item.description,
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            if (item.pendingApproval) {
                AuraActionButton(
                    label = "Review & Approve",
                    variant = AuraButtonVariant.Primary,
                    dense = true,
                    onClick = onDetails,
                )
            } else if (item.enabled && item.authKind != "none" && item.authStatus != "connected") {
                AuraActionButton(
                    label = "Connect",
                    variant = AuraButtonVariant.Primary,
                    dense = true,
                    onClick = onConnect,
                )
            }
            AuraActionButton(
                label = "Details",
                variant = AuraButtonVariant.Subtle,
                dense = true,
                onClick = onDetails,
            )
        }
    }
}

@Composable
private fun InstalledMcpRowCard(
    item: InstalledMCPServerItem,
    onDetails: () -> Unit,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape)
            .clickable(role = Role.Button, onClick = onDetails)
            .padding(AuraSpacing.Md),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = item.name,
                style = MaterialTheme.typography.titleSmall,
                color = c.ink,
            )
            Text(
                text = "MCP · ${item.transport} · ${item.pinnedToolCount} pinned tools",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
            )
        }
        Text(
            text = if (item.trusted) "Trusted" else item.trustState,
            style = MaterialTheme.typography.labelSmall,
            color = if (item.trusted) c.ok else c.warn,
        )
    }
}

@Composable
private fun InstalledSkillRowCard(item: InstalledSkillItem) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape)
            .padding(AuraSpacing.Md),
    ) {
        Text(text = item.name, style = MaterialTheme.typography.titleSmall, color = c.ink)
        if (item.description.isNotBlank()) {
            Text(
                text = item.description,
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

@Composable
private fun DiscoverShelfBlock(
    shelf: DiscoverShelfGroup,
    googleConfigured: Boolean,
    busyId: String?,
    onOpenGoogleSetup: () -> Unit,
    onAddDiscover: (DiscoverPluginItem) -> Unit,
) {
    val c = LocalAuraColors.current
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = shelf.label,
                style = MaterialTheme.typography.titleSmall,
                color = c.ink,
                modifier = Modifier.weight(1f),
            )
            if (shelf.category == "google_workspace") {
                AuraActionButton(
                    label = if (googleConfigured) "Google OAuth Ready" else "Set Up Google (1x)",
                    variant = AuraButtonVariant.Subtle,
                    dense = true,
                    onClick = onOpenGoogleSetup,
                )
            }
        }
        shelf.items.forEach { item ->
            DiscoverPluginRowCard(
                item = item,
                busy = busyId == "discover:${item.id}",
                onAdd = { onAddDiscover(item) },
            )
        }
    }
}

@Composable
private fun DiscoverPluginRowCard(
    item: DiscoverPluginItem,
    busy: Boolean,
    onAdd: () -> Unit,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape)
            .padding(AuraSpacing.Md),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = item.name,
                style = MaterialTheme.typography.titleSmall,
                color = c.ink,
            )
            Text(
                text = item.description,
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
        if (item.installed) {
            Text(
                text = "Added",
                style = MaterialTheme.typography.labelMedium,
                color = c.ok,
            )
        } else {
            AuraActionButton(
                label = if (busy) "Adding…" else "+ Add",
                variant = AuraButtonVariant.Primary,
                dense = true,
                enabled = !busy,
                onClick = onAdd,
            )
        }
    }
}

@Composable
private fun PluginsHubSheetHost(
    sheet: PluginsHubSheet,
    state: PluginsHubUiState,
    personas: List<PersonaSummary>,
    callbacks: PluginsHubCallbacks,
    onSwitchSheet: (PluginsHubSheet) -> Unit,
    onClose: () -> Unit,
) {
    when (sheet) {
        is PluginsHubSheet.PluginDetail -> {
            val plugin = state.catalog?.installed?.plugins?.firstOrNull { it.id == sheet.pluginId }
            if (plugin != null) {
                PluginDetailSheetBody(
                    plugin = plugin,
                    personas = personas,
                    callbacks = callbacks,
                    onOpenConnect = { onSwitchSheet(PluginsHubSheet.ConnectPlugin(plugin.id)) },
                    onClose = onClose,
                )
            }
        }
        is PluginsHubSheet.McpDetail -> {
            val srv = state.catalog?.installed?.mcpServers?.firstOrNull { it.name == sheet.serverName }
            if (srv != null) {
                McpDetailSheetBody(
                    server = srv,
                    personas = personas,
                    callbacks = callbacks,
                    onClose = onClose,
                )
            }
        }
        is PluginsHubSheet.ConnectPlugin -> {
            val plugin = state.catalog?.installed?.plugins?.firstOrNull { it.id == sheet.pluginId }
            if (plugin != null) {
                PluginConnectSheetBody(
                    plugin = plugin,
                    state = state,
                    googleOnly = false,
                    callbacks = callbacks,
                    onClose = onClose,
                )
            }
        }
        PluginsHubSheet.GoogleOAuthSetup -> {
            PluginConnectSheetBody(
                plugin = null,
                state = state,
                googleOnly = true,
                callbacks = callbacks,
                onClose = onClose,
            )
        }
        is PluginsHubSheet.AddMcp -> {
            AddMcpSheetBody(
                preset = sheet.preset,
                stateError = state.error,
                busy = state.busyId != null,
                callbacks = callbacks,
                onClose = onClose,
            )
        }
    }
}

@Composable
private fun PluginDetailSheetBody(
    plugin: InstalledPluginItem,
    personas: List<PersonaSummary>,
    callbacks: PluginsHubCallbacks,
    onOpenConnect: () -> Unit,
    onClose: () -> Unit,
) {
    val c = LocalAuraColors.current
    var enableForAura by remember(plugin.id) { mutableStateOf(true) }
    val ownerPersonas = remember(personas) {
        val owners = personas.filter { (it.audience.ifBlank { "owner" }) == "owner" }
        owners.ifEmpty { listOf(PersonaSummary(id = "main", name = "Aura")) }
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Text(text = plugin.name, style = MaterialTheme.typography.titleMedium, color = c.ink)
        if (plugin.description.isNotBlank()) {
            Text(text = plugin.description, style = MaterialTheme.typography.bodySmall, color = c.ink2)
        }

        if (plugin.pendingApproval) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = 48.dp)
                    .clickable { enableForAura = !enableForAura },
            ) {
                Checkbox(checked = enableForAura, onCheckedChange = { enableForAura = it })
                Text("Enable for Aura (default assistant)", style = MaterialTheme.typography.bodyMedium, color = c.ink)
            }
            AuraActionButton(
                label = "Approve & Activate",
                variant = AuraButtonVariant.Primary,
                onClick = {
                    callbacks.onApprovePlugin(plugin.id, plugin.digest, enableForAura)
                    onClose()
                },
            )
        } else if (plugin.enabled && plugin.authKind != "none") {
            AuraActionButton(
                label = if (plugin.authStatus == "connected") "Reconnect Account" else "Connect Account",
                variant = AuraButtonVariant.Primary,
                onClick = onOpenConnect,
            )
        }

        Text("Tools (${plugin.tools.size})", style = MaterialTheme.typography.labelLarge, color = c.ink)
        plugin.tools.forEach { tool ->
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = tool.label.ifBlank { tool.name },
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink,
                    modifier = Modifier.weight(1f),
                )
                Text(
                    text = if (tool.tier == "effect") "Approval" else "Read",
                    style = MaterialTheme.typography.labelSmall,
                    color = if (tool.tier == "effect") c.warn else c.ink3,
                )
            }
        }

        if (plugin.egress.isNotEmpty()) {
            Text(
                text = "Network Egress: ${plugin.egress.joinToString(", ")}",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
            )
        }

        Text("Enabled for Personas", style = MaterialTheme.typography.labelLarge, color = c.ink)
        ownerPersonas.forEach { persona ->
            val enabled = persona.id in plugin.enabledPersonas
            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = 48.dp)
                    .clickable { callbacks.onTogglePluginPersona(plugin.id, persona.id, !enabled) },
            ) {
                Checkbox(
                    checked = enabled,
                    onCheckedChange = { callbacks.onTogglePluginPersona(plugin.id, persona.id, it) },
                )
                Text(persona.name.ifBlank { persona.id }, style = MaterialTheme.typography.bodyMedium, color = c.ink)
            }
        }

        Row(horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
            if (plugin.enabled) {
                AuraActionButton(
                    label = "Disable",
                    variant = AuraButtonVariant.Subtle,
                    dense = true,
                    onClick = { callbacks.onDisablePlugin(plugin.id) },
                )
            }
                AuraActionButton(
                    label = "Remove",
                    variant = AuraButtonVariant.Destructive,
                    dense = true,
                    onClick = {
                        callbacks.onRemovePlugin(plugin.id)
                        onClose()
                    },
                )
        }
        Spacer(Modifier.height(AuraSpacing.Lg))
    }
}

@Composable
private fun McpDetailSheetBody(
    server: InstalledMCPServerItem,
    personas: List<PersonaSummary>,
    callbacks: PluginsHubCallbacks,
    onClose: () -> Unit,
) {
    val c = LocalAuraColors.current
    val ownerPersonas = remember(personas) {
        val owners = personas.filter { (it.audience.ifBlank { "owner" }) == "owner" }
        owners.ifEmpty { listOf(PersonaSummary(id = "main", name = "Aura")) }
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Text(text = server.name, style = MaterialTheme.typography.titleMedium, color = c.ink)
        Text(text = "${server.transport} · ${server.targetSummary}", style = MaterialTheme.typography.bodySmall, color = c.ink3)

        if (!server.trusted) {
            AuraActionButton(
                label = "Approve Trust",
                variant = AuraButtonVariant.Primary,
                onClick = {
                    callbacks.onApproveMcpTrust(server.name)
                    onClose()
                },
            )
        } else {
            AuraActionButton(
                label = "Revoke Trust",
                variant = AuraButtonVariant.Destructive,
                dense = true,
                onClick = { callbacks.onRevokeMcpTrust(server.name) },
            )
        }

        Text("Enabled for Personas", style = MaterialTheme.typography.labelLarge, color = c.ink)
        ownerPersonas.forEach { persona ->
            val enabled = persona.id in server.enabledPersonas
            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = 48.dp)
                    .clickable { callbacks.onToggleMcpPersona(server.entry, persona.id, !enabled) },
            ) {
                Checkbox(
                    checked = enabled,
                    onCheckedChange = { callbacks.onToggleMcpPersona(server.entry, persona.id, it) },
                )
                Text(persona.name.ifBlank { persona.id }, style = MaterialTheme.typography.bodyMedium, color = c.ink)
            }
        }
        Spacer(Modifier.height(AuraSpacing.Lg))
    }
}

@Composable
private fun PluginConnectSheetBody(
    plugin: InstalledPluginItem?,
    state: PluginsHubUiState,
    googleOnly: Boolean,
    callbacks: PluginsHubCallbacks,
    onClose: () -> Unit,
) {
    val c = LocalAuraColors.current
    val uriHandler = LocalUriHandler.current
    val isOAuth = !googleOnly && plugin?.authKind == "oauth2"
    val secrets = remember(plugin?.id, googleOnly, state.oauthStart) {
        if (googleOnly) {
            listOf(
                PluginSecretRequirement(
                    name = "client_id",
                    label = "Google OAuth Client ID",
                    vaultName = "aura_google_client_id",
                    secret = false,
                ),
                PluginSecretRequirement(
                    name = "client_secret",
                    label = "Google OAuth Client Secret",
                    vaultName = "aura_google_client_secret",
                    secret = true,
                ),
            )
        } else if (state.oauthStart?.status == "credentials_missing" && state.oauthStart.requiredSecrets.isNotEmpty()) {
            state.oauthStart.requiredSecrets
        } else {
            plugin?.requiredSecrets.orEmpty()
        }
    }
    val values = remember(plugin?.id, googleOnly) { mutableStateMapOf<String, String>() }
    var pasteUrl by remember(plugin?.id) { mutableStateOf("") }
    val oauthReady = !googleOnly &&
        state.activeOAuthPluginId == plugin?.id &&
        state.oauthStart?.status == "ready" &&
        state.oauthStart.authorizeUrl.isNotBlank()
    val needsSecrets = googleOnly || !isOAuth || (!oauthReady && secrets.any { !it.configured })

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Text(
            text = if (googleOnly) "Set Up Google Workspace OAuth (Once)" else "Connect ${plugin?.name.orEmpty()}",
            style = MaterialTheme.typography.titleMedium,
            color = c.ink,
        )
        if (!state.error.isNullOrBlank()) {
            Text(text = state.error, style = MaterialTheme.typography.bodySmall, color = c.danger)
        }

        if (needsSecrets) {
            secrets.forEach { req ->
                OutlinedTextField(
                    value = values[req.vaultName].orEmpty(),
                    onValueChange = { values[req.vaultName] = it },
                    label = { Text(req.label.ifBlank { req.name }) },
                    singleLine = true,
                    visualTransformation = if (req.secret) PasswordVisualTransformation() else VisualTransformation.None,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
            AuraActionButton(
                label = if (googleOnly) "Save Google Credentials" else "Save & Connect",
                variant = AuraButtonVariant.Primary,
                enabled = state.busyId == null,
                onClick = {
                    val toSave = values.mapValues { it.value.trim() }.filterValues { it.isNotEmpty() }
                    callbacks.onSavePluginSecrets(plugin?.id, isOAuth, toSave) {
                        values.clear()
                        if (!isOAuth || googleOnly) onClose()
                    }
                },
            )
        } else if (oauthReady) {
            val targetPlugin = plugin ?: return
            val oauth = state.oauthStart ?: return
            if (oauth.redirectUri.isNotBlank()) {
                Text(
                    text = "Redirect URI: ${oauth.redirectUri}",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink3,
                )
            }
            AuraActionButton(
                label = "Open Sign-In in Browser",
                variant = AuraButtonVariant.Primary,
                onClick = { uriHandler.openUri(oauth.authorizeUrl) },
            )
            OutlinedTextField(
                value = pasteUrl,
                onValueChange = { pasteUrl = it },
                label = { Text("Paste Redirect Callback URL") },
                singleLine = true,
                modifier = Modifier.fillMaxWidth(),
            )
            AuraActionButton(
                label = "Complete Connection",
                variant = AuraButtonVariant.Subtle,
                enabled = state.busyId == null,
                onClick = {
                    callbacks.onCompleteOAuthPaste(targetPlugin.id, oauth.state, pasteUrl.trim()) {
                        pasteUrl = ""
                        onClose()
                    }
                },
            )
        } else {
            val targetPlugin = plugin ?: return
            AuraActionButton(
                label = "Start Browser Sign-In",
                variant = AuraButtonVariant.Primary,
                enabled = state.busyId == null,
                onClick = { callbacks.onStartOAuth(targetPlugin.id, false) },
            )
        }
        Spacer(Modifier.height(AuraSpacing.Lg))
    }
}

@Composable
private fun AddMcpSheetBody(
    preset: DiscoverPluginItem?,
    stateError: String?,
    busy: Boolean,
    callbacks: PluginsHubCallbacks,
    onClose: () -> Unit,
) {
    val c = LocalAuraColors.current
    val tpl = preset?.mcpPreset
    var name by remember(preset?.id) { mutableStateOf(tpl?.name.orEmpty()) }
    var transport by remember(preset?.id) { mutableStateOf(tpl?.transport?.ifBlank { "streamable_http" } ?: "streamable_http") }
    var command by remember(preset?.id) { mutableStateOf(tpl?.command.orEmpty()) }
    var argsText by remember(preset?.id) { mutableStateOf(tpl?.args?.joinToString(" ").orEmpty()) }
    var url by remember(preset?.id) { mutableStateOf(tpl?.url.orEmpty()) }
    val primarySecret = tpl?.envPlaceholders?.firstOrNull()
    var secretVal by remember(preset?.id) { mutableStateOf("") }
    var compatibilityAck by remember(preset?.id) { mutableStateOf(false) }
    var enableForAura by remember(preset?.id) { mutableStateOf(true) }
    var validationError by remember(preset?.id) { mutableStateOf<String?>(null) }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Text(
            text = if (preset != null) "Add ${preset.name} MCP Server" else "Add Custom MCP Server",
            style = MaterialTheme.typography.titleMedium,
            color = c.ink,
        )
        val shownError = validationError ?: stateError
        if (!shownError.isNullOrBlank()) {
            Text(text = shownError, style = MaterialTheme.typography.bodySmall, color = c.danger)
        }
        OutlinedTextField(
            value = name,
            onValueChange = {
                name = it
                validationError = null
            },
            label = { Text("Server Name") },
            singleLine = true,
            modifier = Modifier.fillMaxWidth(),
        )
        Row(horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
            listOf("streamable_http" to "HTTP", "stdio" to "Stdio", "legacy_sse" to "SSE").forEach { (id, label) ->
                AuraActionButton(
                    label = label,
                    variant = if (transport == id) AuraButtonVariant.Primary else AuraButtonVariant.Subtle,
                    dense = true,
                    onClick = {
                        transport = id
                        validationError = null
                    },
                )
            }
        }
        if (transport == "stdio") {
            OutlinedTextField(
                value = command,
                onValueChange = {
                    command = it
                    validationError = null
                },
                label = { Text("Executable Path (Absolute)") },
                placeholder = { Text("/usr/local/bin/npx") },
                singleLine = true,
                modifier = Modifier.fillMaxWidth(),
            )
            OutlinedTextField(
                value = argsText,
                onValueChange = { argsText = it },
                label = { Text("Arguments") },
                singleLine = true,
                modifier = Modifier.fillMaxWidth(),
            )
        } else {
            OutlinedTextField(
                value = url,
                onValueChange = {
                    url = it
                    validationError = null
                },
                label = { Text("Endpoint URL") },
                singleLine = true,
                modifier = Modifier.fillMaxWidth(),
            )
            if (transport == "legacy_sse") {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 48.dp)
                        .clickable { compatibilityAck = !compatibilityAck },
                ) {
                    Checkbox(checked = compatibilityAck, onCheckedChange = { compatibilityAck = it })
                    Text("Acknowledge deprecated Legacy SSE transport", style = MaterialTheme.typography.bodySmall, color = c.ink)
                }
            }
        }
        if (primarySecret != null) {
            OutlinedTextField(
                value = secretVal,
                onValueChange = { secretVal = it },
                label = { Text(primarySecret.label) },
                singleLine = true,
                visualTransformation = PasswordVisualTransformation(),
                modifier = Modifier.fillMaxWidth(),
            )
        }
        Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 48.dp)
                .clickable { enableForAura = !enableForAura },
        ) {
            Checkbox(checked = enableForAura, onCheckedChange = { enableForAura = it })
            Text("Enable for Aura (default assistant)", style = MaterialTheme.typography.bodyMedium, color = c.ink)
        }
        AuraActionButton(
            label = if (busy) "Adding…" else "Add MCP Server",
            variant = AuraButtonVariant.Primary,
            enabled = !busy,
            onClick = {
                val cleanName = name.trim().lowercase()
                val trimmedCmd = command.trim()
                val trimmedUrl = url.trim()
                val nameRegex = Regex("^[a-z][a-z0-9_-]{0,62}$")
                validationError = when {
                    !nameRegex.matches(cleanName) -> "Server name must start with a lowercase letter (a-z, 0-9, -, _)."
                    transport == "stdio" && !trimmedCmd.startsWith("/") -> "Command must be an absolute path (e.g. /usr/local/bin/npx)."
                    transport != "stdio" && trimmedUrl.isEmpty() -> "Endpoint URL is required."
                    transport == "legacy_sse" && !compatibilityAck -> "Acknowledge Legacy SSE compatibility before adding."
                    else -> null
                }
                if (validationError != null) return@AuraActionButton
                val args = argsText.trim().split(Regex("\\s+")).filter { it.isNotEmpty() }
                callbacks.onAddMcpServer(
                    cleanName,
                    transport,
                    trimmedCmd,
                    args,
                    trimmedUrl,
                    primarySecret?.key,
                    primarySecret?.vaultName,
                    secretVal.trim().ifEmpty { null },
                    compatibilityAck,
                    enableForAura,
                ) {
                    secretVal = ""
                    onClose()
                }
            },
        )
        Spacer(Modifier.height(AuraSpacing.Lg))
    }
}
