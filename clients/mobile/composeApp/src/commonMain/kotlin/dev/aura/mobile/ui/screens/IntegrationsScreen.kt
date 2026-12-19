package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.FederationPeerItem
import dev.aura.mobile.protocol.FederationTaskItem
import dev.aura.mobile.protocol.McpServerItem
import dev.aura.mobile.protocol.PluginItem
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraConfirmSheet
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraTabItem
import dev.aura.mobile.ui.components.AuraTabStrip
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.IntegrationsHubState
import dev.aura.mobile.ui.state.IntegrationsTab
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraTouchTarget
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Composable
fun IntegrationsScreen(
    state: IntegrationsHubState,
    onBack: () -> Unit,
    onSelectTab: (IntegrationsTab) -> Unit,
    onRefresh: () -> Unit,
    onReviewPlugin: (String) -> Unit,
    onApprovePlugin: (String, String) -> Unit,
    onDisablePlugin: (String) -> Unit,
    onRemovePlugin: (String) -> Unit,
    onApproveMcpTrust: (String) -> Unit,
    onRevokeMcpTrust: (String) -> Unit,
    onAddFederationPeer: (name: String, cardUrl: String) -> Unit = { _, _ -> },
    onApproveFederationPeer: (name: String, scopes: List<String>) -> Unit = { _, _ -> },
    onRevokeFederationPeer: (name: String) -> Unit = {},
    onCancelFederationTask: (taskId: String) -> Unit = {},
    onCopyText: (String) -> Unit = {},
) {
    val c = LocalAuraColors.current
    val visibleTabs = if (state.federationAvailable) {
        IntegrationsTab.entries
    } else {
        listOf(IntegrationsTab.PLUGINS, IntegrationsTab.MCP)
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        AuraTopBar(
            title = "Integrations & Trust",
            onNavigateBack = onBack,
            showBottomDivider = false,
            actions = {
                AuraIconAction(
                    icon = AuraIcons.Retry,
                    contentDescription = "Refresh",
                    onClick = onRefresh,
                    tint = c.ink2,
                )
            },
        )

        AuraTabStrip(
            tabs = visibleTabs.map { AuraTabItem(id = it, label = it.label) },
            selected = state.activeTab,
            onSelect = onSelectTab,
        )

        HorizontalDivider(color = c.hairline)

        if (!state.error.isNullOrBlank()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 10.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .border(1.dp, c.danger.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Md))
                    .padding(12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(16.dp))
                Text(text = state.error, style = MaterialTheme.typography.bodySmall, color = c.ink)
            }
        }

        if (state.loading) {
            HubLoadingSkeleton()
        } else {
            when (state.activeTab) {
                IntegrationsTab.PLUGINS -> PluginsTabContent(
                    plugins = state.plugins,
                    busyId = state.busyItemId,
                    onReview = onReviewPlugin,
                    onApprove = onApprovePlugin,
                    onDisable = onDisablePlugin,
                    onRemove = onRemovePlugin,
                )
                IntegrationsTab.MCP -> McpTabContent(
                    servers = state.mcpServers,
                    busyId = state.busyItemId,
                    onApproveTrust = onApproveMcpTrust,
                    onRevokeTrust = onRevokeMcpTrust,
                )
                IntegrationsTab.FEDERATION -> FederationTabContent(
                    peers = state.federationPeers,
                    tasks = state.federationTasks,
                    busyId = state.busyItemId,
                    onAddPeer = onAddFederationPeer,
                    onApprovePeer = onApproveFederationPeer,
                    onRevokePeer = onRevokeFederationPeer,
                    onCancelTask = onCancelFederationTask,
                    onCopyText = onCopyText,
                )
            }
        }
    }
}

@Composable
private fun PluginsTabContent(
    plugins: List<PluginItem>,
    busyId: String?,
    onReview: (String) -> Unit,
    onApprove: (String, String) -> Unit,
    onDisable: (String) -> Unit,
    onRemove: (String) -> Unit,
) {
    if (plugins.isEmpty()) {
        HubEmptyState(
            title = "No plugins installed",
            subtitle = "Installed Aura plugins and their trust status will appear here.",
        )
        return
    }
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        items(items = plugins, key = { it.id }) { plugin ->
            val c = LocalAuraColors.current
            val mono = LocalAuraMonoFont.current
            val busy = busyId == "plugin:${plugin.id}"
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(
                        1.dp,
                        if (plugin.pendingApproval) c.warn.copy(alpha = 0.5f) else c.hairline,
                        RoundedCornerShape(AuraRadius.Lg),
                    )
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        Text(text = plugin.name, style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                        if (plugin.version.isNotBlank()) {
                            Text(text = "v${plugin.version}", style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono), color = c.ink3)
                        }
                    }
                    StatusChip(
                        text = plugin.status,
                        fg = if (plugin.pendingApproval) c.warn else if (plugin.enabled) c.ok else c.ink3,
                        bg = if (plugin.pendingApproval) c.warnBg else c.surface2,
                    )
                }
                if (plugin.summary.isNotBlank()) {
                    Text(text = plugin.summary, style = MaterialTheme.typography.bodySmall, color = c.ink2)
                }
                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    AuraActionButton(label = "Review", compact = true, fullWidth = true, enabled = !busy, onClick = { onReview(plugin.id) }, modifier = Modifier.weight(1f))
                    if (plugin.pendingApproval) {
                        AuraActionButton(label = "Approve", variant = AuraButtonVariant.Primary, compact = true, fullWidth = true, enabled = !busy, onClick = { onApprove(plugin.id, plugin.digestPrefix) }, modifier = Modifier.weight(1f))
                    } else if (plugin.enabled) {
                        AuraActionButton(label = "Disable", compact = true, fullWidth = true, enabled = !busy, onClick = { onDisable(plugin.id) }, modifier = Modifier.weight(1f))
                    }
                    AuraActionButton(label = "Remove", variant = AuraButtonVariant.Destructive, compact = true, fullWidth = true, enabled = !busy, onClick = { onRemove(plugin.id) }, modifier = Modifier.weight(1f))
                }
            }
        }
    }
}

@Composable
private fun McpTabContent(
    servers: List<McpServerItem>,
    busyId: String?,
    onApproveTrust: (String) -> Unit,
    onRevokeTrust: (String) -> Unit,
) {
    if (servers.isEmpty()) {
        HubEmptyState(
            title = "No MCP servers configured",
            subtitle = "Configured Model Context Protocol servers and pinned tool trust will appear here.",
        )
        return
    }
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        items(items = servers, key = { it.name }) { srv ->
            val c = LocalAuraColors.current
            val mono = LocalAuraMonoFont.current
            val busy = busyId == "mcp:${srv.name}"
            val trusted = srv.trustState.equals("trusted", ignoreCase = true) || srv.trustState.equals("approved", ignoreCase = true)
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(
                        1.dp,
                        if (!trusted) c.warn.copy(alpha = 0.5f) else c.hairline,
                        RoundedCornerShape(AuraRadius.Lg),
                    )
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        Text(text = srv.name, style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                        val meta = buildList {
                            if (srv.transport.isNotBlank()) add(srv.transport)
                            if (srv.digestPrefix.isNotBlank()) add(srv.digestPrefix)
                            if (srv.pinnedToolCount > 0) add("${srv.pinnedToolCount} pinned tools")
                        }.joinToString(" · ")
                        if (meta.isNotBlank()) {
                            Text(text = meta, style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono), color = c.ink3)
                        }
                    }
                    StatusChip(
                        text = srv.trustState,
                        fg = if (trusted) c.ok else c.warn,
                        bg = if (trusted) c.surface2 else c.warnBg,
                    )
                }
                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    if (!trusted) {
                        AuraActionButton(
                            label = "Approve Trust",
                            variant = AuraButtonVariant.Primary,
                            compact = true,
                            fullWidth = true,
                            enabled = !busy,
                            onClick = { onApproveTrust(srv.name) },
                            modifier = Modifier.weight(1f),
                        )
                    } else {
                        AuraActionButton(
                            label = "Revoke Trust",
                            variant = AuraButtonVariant.Destructive,
                            compact = true,
                            fullWidth = true,
                            enabled = !busy,
                            onClick = { onRevokeTrust(srv.name) },
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun FederationTabContent(
    peers: List<FederationPeerItem>,
    tasks: List<FederationTaskItem>,
    busyId: String?,
    onAddPeer: (String, String) -> Unit,
    onApprovePeer: (String, List<String>) -> Unit,
    onRevokePeer: (String) -> Unit,
    onCancelTask: (String) -> Unit,
    onCopyText: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var showAddDialog by remember { mutableStateOf(false) }
    var peerName by remember { mutableStateOf("") }
    var peerUrl by remember { mutableStateOf("") }
    var revokingPeer by remember { mutableStateOf<FederationPeerItem?>(null) }

    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        item {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text("A2A Peers", style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                AuraActionButton(
                    label = "Add Peer",
                    variant = AuraButtonVariant.Primary,
                    compact = true,
                    enabled = busyId == null,
                    onClick = { showAddDialog = true },
                )
            }
        }

        if (peers.isEmpty()) {
            item {
                HubEmptyState(
                    title = "No A2A peers configured",
                    subtitle = "Add an external Agent Card URL to inspect its TOFU SHA-256 digest before granting trust.",
                )
            }
        } else {
            items(peers, key = { it.id }) { peer ->
                val busy = busyId == "fed:${peer.name}"
                val approved = peer.status.equals("approved", ignoreCase = true)
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Lg))
                        .background(c.surface)
                        .border(
                            1.dp,
                            if (!approved) c.warn.copy(alpha = 0.5f) else c.hairline,
                            RoundedCornerShape(AuraRadius.Lg),
                        )
                        .padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Column(modifier = Modifier.weight(1f)) {
                            Text(peer.name, style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                            Text(peer.cardUrl, fontFamily = mono, fontSize = 11.sp, color = c.ink3)
                        }
                        StatusChip(
                            text = peer.status,
                            fg = if (approved) c.ok else if (peer.status == "revoked") c.danger else c.warn,
                            bg = if (approved) c.surface2 else c.warnBg,
                        )
                    }
                    if (peer.cardDigest.isNotBlank()) {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .heightIn(min = AuraTouchTarget)
                                .clickable(role = Role.Button) { onCopyText(peer.cardDigest) },
                            contentAlignment = Alignment.Center,
                        ) {
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(AuraRadius.Sm))
                                    .background(c.surface2)
                                    .padding(horizontal = 10.dp, vertical = 8.dp),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text(
                                    text = "TOFU SHA-256: ${peer.cardDigest}",
                                    fontFamily = mono,
                                    fontSize = 11.sp,
                                    color = c.ink2,
                                    modifier = Modifier.weight(1f),
                                )
                                Icon(AuraIcons.Copy, contentDescription = "Copy digest", tint = c.ink3, modifier = Modifier.size(14.dp))
                            }
                        }
                    }
                    Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        if (!approved) {
                            AuraActionButton(
                                label = "Approve (Biometric)",
                                variant = AuraButtonVariant.Primary,
                                compact = true,
                                fullWidth = true,
                                enabled = !busy,
                                onClick = { onApprovePeer(peer.name, listOf("tasks:read", "tasks:send")) },
                                modifier = Modifier.weight(1f),
                            )
                        }
                        if (peer.status != "revoked") {
                            AuraActionButton(
                                label = "Revoke",
                                variant = AuraButtonVariant.Destructive,
                                compact = true,
                                fullWidth = true,
                                enabled = !busy,
                                onClick = { revokingPeer = peer },
                                modifier = Modifier.weight(1f),
                            )
                        }
                    }
                }
            }
        }

        if (tasks.isNotEmpty()) {
            item {
                Text(
                    text = "Active A2A Tasks",
                    style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink,
                    modifier = Modifier.padding(top = 6.dp),
                )
            }
            items(tasks, key = { it.id }) { task ->
                val busy = busyId == "fedtask:${task.id}"
                val active = task.state.lowercase() !in setOf("completed", "canceled", "failed")
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Lg))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                        .padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(task.id, fontFamily = mono, fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = c.ink)
                        StatusChip(text = task.state, fg = if (active) c.warn else c.ink3, bg = c.surface2)
                    }
                    Text(
                        text = "${task.direction} · persona:${task.personaId}",
                        fontFamily = mono,
                        fontSize = 11.sp,
                        color = c.ink3,
                    )
                    if (active) {
                        AuraActionButton(
                            label = "Cancel Task",
                            variant = AuraButtonVariant.Destructive,
                            compact = true,
                            fullWidth = true,
                            enabled = !busy,
                            onClick = { onCancelTask(task.id) },
                        )
                    }
                }
            }
        }
    }

    AuraConfirmSheet(
        visible = showAddDialog,
        title = "Add A2A Peer",
        onDismiss = { showAddDialog = false },
        confirmLabel = "Add",
        confirmEnabled = peerName.isNotBlank() && peerUrl.isNotBlank(),
        onConfirm = {
            if (peerName.isNotBlank() && peerUrl.isNotBlank()) {
                onAddPeer(peerName.trim(), peerUrl.trim())
                peerName = ""
                peerUrl = ""
                showAddDialog = false
            }
        },
    ) {
        AuraTextField(
            value = peerName,
            onValueChange = { peerName = it.take(64) },
            label = "ALIAS",
            placeholder = "research-agent",
            singleLine = true,
        )
        AuraTextField(
            value = peerUrl,
            onValueChange = { peerUrl = it.take(256) },
            label = "AGENT CARD URL",
            placeholder = "https://agent.example.com/.well-known/agent.json",
            monospace = true,
            singleLine = true,
        )
    }

    revokingPeer?.let { peer ->
        AuraConfirmSheet(
            visible = true,
            title = "Revoke Peer ${peer.name}?",
            message = "Aura will immediately block outbound and inbound A2A tasks for this peer.",
            onDismiss = { revokingPeer = null },
            confirmLabel = "Revoke",
            confirmVariant = AuraButtonVariant.Destructive,
            onConfirm = {
                onRevokePeer(peer.name)
                revokingPeer = null
            },
        )
    }
}
