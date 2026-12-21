package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.node.DeviceCapabilitiesUiState
import dev.aura.mobile.protocol.NodeCapabilityRecord
import dev.aura.mobile.protocol.NodeTargetItem
import dev.aura.mobile.protocol.filterComputeNodeTargets
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraTabItem
import dev.aura.mobile.ui.components.AuraTabStrip
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ActiveNodesTab
import dev.aura.mobile.ui.state.AmbientFleetState
import dev.aura.mobile.ui.state.AmbientFleetTab
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

const val REMOTE_NODE_FOLDERS_LABEL: String = "Folders"

@Immutable
data class ActiveNodesCallbacks(
    val onBack: () -> Unit,
    val onRefresh: () -> Unit,
    val onSelectTab: (ActiveNodesTab) -> Unit,
    val onOpenAddNode: () -> Unit,
    val onChatOnNode: (deviceId: String, workspaceAlias: String?) -> Unit,
    val onPanicHalt: (deviceId: String) -> Unit,
    val onResumeNode: (deviceId: String) -> Unit,
    val onSelectAmbientTab: (AmbientFleetTab) -> Unit,
    val onToggleCapability: (NodeCapabilityRecord, Boolean) -> Unit,
    val onSelectPolicy: (NodeCapabilityRecord, String) -> Unit,
    val onOpenActivityLog: () -> Unit,
    val onGrantPermission: (NodeCapabilityRecord) -> Unit,
    val onApproveAmbientNode: (nodeId: String, capabilitiesSha256: String) -> Unit,
    val onRevokeAmbientNode: (nodeId: String) -> Unit,
    val onActuateAmbientNode: (nodeId: String, hazardClass: String, action: String) -> Unit,
    val onUpsertAmbientRule: (name: String, triggerEvent: String, actionKind: String, targetNodeId: String, hazardClass: String) -> Unit,
)

@Composable
fun ActiveNodesScreen(
    activeTab: ActiveNodesTab,
    nodeTargets: List<NodeTargetItem>,
    loading: Boolean,
    error: String?,
    busyNodeId: String?,
    activeTasksCount: Int,
    ambientFleetAvailable: Boolean,
    ambientFleetState: AmbientFleetState,
    deviceState: DeviceCapabilitiesUiState,
    callbacks: ActiveNodesCallbacks,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val computeNodes = remember(nodeTargets) { filterComputeNodeTargets(nodeTargets) }
    val onlineCount = computeNodes.count { it.online }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(c.bg)
            .navigationBarsPadding(),
    ) {
        AuraTopBar(
            title = "Active Nodes",
            subtitle = "$onlineCount/${computeNodes.size} online" + if (activeTasksCount > 0) " · $activeTasksCount active" else "",
            onNavigateBack = callbacks.onBack,
            actions = {
                AuraIconAction(
                    icon = AuraIcons.Plus,
                    contentDescription = "Add Node",
                    onClick = callbacks.onOpenAddNode,
                )
                AuraIconAction(
                    icon = AuraIcons.Retry,
                    contentDescription = "Refresh",
                    onClick = callbacks.onRefresh,
                )
            },
        )

        if (ambientFleetAvailable) {
            AuraTabStrip(
                tabs = listOf(
                    AuraTabItem(
                        id = ActiveNodesTab.REMOTE_TARGETS,
                        label = ActiveNodesTab.REMOTE_TARGETS.label,
                        badgeCount = computeNodes.size,
                    ),
                    AuraTabItem(
                        id = ActiveNodesTab.SPATIAL_BUS,
                        label = ActiveNodesTab.SPATIAL_BUS.label,
                        badgeCount = ambientFleetState.nodes.size,
                    ),
                ),
                selected = activeTab,
                onSelect = callbacks.onSelectTab,
            )
        }

        if (ambientFleetAvailable && activeTab == ActiveNodesTab.SPATIAL_BUS) {
            AmbientFleetScreen(
                fleetState = ambientFleetState,
                deviceState = deviceState,
                onBack = callbacks.onBack,
                onRefresh = callbacks.onRefresh,
                onSelectTab = callbacks.onSelectAmbientTab,
                onToggleCapability = callbacks.onToggleCapability,
                onSelectPolicy = callbacks.onSelectPolicy,
                onOpenActivityLog = callbacks.onOpenActivityLog,
                onGrantPermission = callbacks.onGrantPermission,
                onApproveNode = callbacks.onApproveAmbientNode,
                onRevokeNode = callbacks.onRevokeAmbientNode,
                onActuateNode = callbacks.onActuateAmbientNode,
                onUpsertRule = callbacks.onUpsertAmbientRule,
                showTopBar = false,
                modifier = Modifier.weight(1f),
            )
        } else {
            LazyColumn(
                modifier = Modifier.fillMaxSize(),
                contentPadding = PaddingValues(AuraSpacing.Lg),
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
            ) {
                if (!error.isNullOrBlank()) {
                    item(key = "error") {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Md))
                                .background(c.dangerBg)
                                .border(1.dp, c.danger.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Md))
                                .padding(AuraSpacing.Md),
                        ) {
                            Text(error, style = MaterialTheme.typography.bodySmall, color = c.danger)
                        }
                    }
                }

                if (loading && computeNodes.isEmpty()) {
                    item(key = "loading") { HubLoadingSkeleton() }
                } else if (computeNodes.isEmpty()) {
                    item(key = "empty") {
                        Column(
                            modifier = Modifier.fillMaxWidth(),
                            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
                        ) {
                            HubEmptyState(
                                title = "No compute nodes paired yet",
                                subtitle = "Pair an Executor laptop or Standalone Mesh workstation to run remote folder tasks. Browser sessions live under Active Sessions & Apps.",
                            )
                            AuraActionButton(
                                label = "Add / Pair Node",
                                variant = AuraButtonVariant.Primary,
                                fullWidth = true,
                                leadingIcon = AuraIcons.Plus,
                                onClick = callbacks.onOpenAddNode,
                            )
                        }
                    }
                } else {
                    items(computeNodes, key = { it.deviceId }) { node ->
                        ActiveNodeOperationalCard(
                            node = node,
                            busy = busyNodeId == node.deviceId,
                            onChatOnNode = { alias -> callbacks.onChatOnNode(node.deviceId, alias) },
                            onPanicHalt = { callbacks.onPanicHalt(node.deviceId) },
                            onResume = { callbacks.onResumeNode(node.deviceId) },
                        )
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ActiveNodeOperationalCard(
    node: NodeTargetItem,
    busy: Boolean,
    onChatOnNode: (workspaceAlias: String?) -> Unit,
    onPanicHalt: () -> Unit,
    onResume: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val dotColor = when {
        node.panicHalted -> c.danger
        node.manifestDrift -> c.warn
        node.online -> c.ok
        else -> c.ink3
    }
    val statusText = when {
        node.panicHalted -> "Halted"
        node.manifestDrift -> "Drift"
        node.online -> "Online"
        else -> "Offline"
    }
    val canChat = node.isReadyForExecution
    val approvedWorkspaces = node.approvedWorkspaces

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(
                1.dp,
                when {
                    node.panicHalted -> c.danger.copy(alpha = 0.55f)
                    node.online -> c.hairlineStrong
                    else -> c.hairline
                },
                RoundedCornerShape(AuraRadius.Lg),
            )
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                modifier = Modifier.weight(1f),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Box(
                    modifier = Modifier
                        .size(8.dp)
                        .clip(CircleShape)
                        .background(dotColor),
                )
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        text = node.displayName,
                        style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    Text(
                        text = "${node.roleLabel} · ${node.osPlatform.ifBlank { "node" }} · ${node.deviceId}",
                        fontFamily = mono,
                        fontSize = 11.sp,
                        color = c.ink3,
                    )
                }
            }
            StatusChip(text = statusText, fg = dotColor, bg = c.surface2)
        }

        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            val postureLabel = if (node.sandboxPosture.equals("linux_landlock", ignoreCase = true)) {
                "Linux Landlock"
            } else {
                "Host OS Containment"
            }
            StatusChip(
                text = postureLabel,
                fg = if (node.sandboxPosture.equals("linux_landlock", ignoreCase = true)) c.ok else c.warn,
                bg = c.surface2,
            )
            if (node.meshNodeId.isNotBlank()) {
                StatusChip(text = "Mesh · ${node.meshStatus.ifBlank { "standby" }}", fg = c.ink2, bg = c.surface2)
            }
            if (approvedWorkspaces.isNotEmpty()) {
                StatusChip(
                    text = "${approvedWorkspaces.size} ${if (approvedWorkspaces.size == 1) "Folder" else REMOTE_NODE_FOLDERS_LABEL}",
                    fg = c.ink2,
                    bg = c.surface2,
                )
            }
            approvedWorkspaces.forEach { ws ->
                StatusChip(
                    text = ws.alias + if (ws.readOnly) " (RO)" else "",
                    fg = c.ink,
                    bg = c.bg,
                )
            }
        }

        if (node.lastHeartbeatAt.isNotBlank()) {
            Text(
                text = "Heartbeat: ${node.lastHeartbeatAt}",
                fontFamily = mono,
                fontSize = 10.5.sp,
                color = c.ink3,
            )
        }

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            AuraActionButton(
                label = "Chat on Node",
                variant = AuraButtonVariant.Primary,
                compact = true,
                fullWidth = true,
                enabled = canChat && !busy,
                leadingIcon = AuraIcons.Terminal,
                onClick = { onChatOnNode(approvedWorkspaces.firstOrNull()?.alias) },
                modifier = Modifier.weight(1f),
            )
            if (node.panicHalted) {
                AuraActionButton(
                    label = "Resume",
                    variant = AuraButtonVariant.Secondary,
                    compact = true,
                    fullWidth = true,
                    enabled = !busy,
                    leadingIcon = AuraIcons.Lock,
                    onClick = onResume,
                    modifier = Modifier.weight(1f),
                )
            } else {
                AuraActionButton(
                    label = "Panic Halt",
                    variant = AuraButtonVariant.Destructive,
                    compact = true,
                    fullWidth = true,
                    enabled = !busy,
                    leadingIcon = AuraIcons.AlertTriangle,
                    onClick = onPanicHalt,
                    modifier = Modifier.weight(1f),
                )
            }
        }
    }
}
