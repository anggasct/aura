package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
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
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.node.DeviceCapabilitiesUiState
import dev.aura.mobile.protocol.AmbientNodeItem
import dev.aura.mobile.protocol.AmbientRuleItem
import dev.aura.mobile.protocol.NodeCapabilityRecord
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraConfirmSheet
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraSegmentOption
import dev.aura.mobile.ui.components.AuraSegmentedControl
import dev.aura.mobile.ui.components.AuraTabItem
import dev.aura.mobile.ui.components.AuraTabStrip
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AmbientFleetState
import dev.aura.mobile.ui.state.AmbientFleetTab
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Composable
fun AmbientFleetScreen(
    fleetState: AmbientFleetState,
    deviceState: DeviceCapabilitiesUiState,
    onBack: () -> Unit,
    onRefresh: () -> Unit,
    onSelectTab: (AmbientFleetTab) -> Unit,
    onToggleCapability: (NodeCapabilityRecord, Boolean) -> Unit,
    onSelectPolicy: (NodeCapabilityRecord, String) -> Unit,
    onOpenActivityLog: () -> Unit,
    onGrantPermission: (NodeCapabilityRecord) -> Unit,
    onApproveNode: (nodeId: String, capabilitiesSha256: String) -> Unit,
    onRevokeNode: (nodeId: String) -> Unit,
    onActuateNode: (nodeId: String, hazardClass: String, action: String) -> Unit,
    onUpsertRule: (name: String, triggerEvent: String, actionKind: String, targetNodeId: String, hazardClass: String) -> Unit,
    showTopBar: Boolean = true,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    var showRuleSheet by remember { mutableStateOf(false) }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(c.bg)
            .then(if (showTopBar) Modifier.navigationBarsPadding() else Modifier),
    ) {
        if (showTopBar) {
            AuraTopBar(
                title = "Devices & Ambient Fleet",
                subtitle = "${fleetState.nodes.size} fleet nodes",
                onNavigateBack = onBack,
                actions = {
                    AuraIconAction(
                        icon = AuraIcons.Retry,
                        contentDescription = "Refresh",
                        onClick = onRefresh,
                    )
                },
            )
        }

        AuraTabStrip(
            tabs = AmbientFleetTab.entries.map { tab ->
                val count = when (tab) {
                    AmbientFleetTab.NODE_FLEET -> fleetState.nodes.size
                    AmbientFleetTab.AMBIENT_RULES -> fleetState.rules.size
                    else -> 0
                }
                AuraTabItem(id = tab, label = tab.label, badgeCount = count)
            },
            selected = fleetState.activeTab,
            onSelect = onSelectTab,
        )

        if (!fleetState.error.isNullOrBlank()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Xs)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .padding(AuraSpacing.Md),
            ) {
                Text(text = fleetState.error, style = MaterialTheme.typography.bodySmall, color = c.danger)
            }
        }

        when (fleetState.activeTab) {
            AmbientFleetTab.THIS_DEVICE -> {
                DeviceCapabilitiesScreen(
                    state = deviceState,
                    onToggleCapability = onToggleCapability,
                    onSelectPolicy = onSelectPolicy,
                    onOpenActivityLog = onOpenActivityLog,
                    onBack = onBack,
                    onGrantPermission = onGrantPermission,
                    modifier = Modifier.weight(1f),
                )
            }

            AmbientFleetTab.NODE_FLEET -> {
                LazyColumn(
                    modifier = Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(AuraSpacing.Lg),
                    verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
                ) {
                    if (fleetState.nodes.isEmpty()) {
                        item(key = "empty_nodes") {
                            Text("No ambient spatial nodes registered.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
                        }
                    } else {
                        items(fleetState.nodes, key = { it.nodeId }) { node ->
                            AmbientNodeCard(
                                node = node,
                                onApprove = { onApproveNode(node.nodeId, node.capabilitiesSha256) },
                                onRevoke = { onRevokeNode(node.nodeId) },
                                onActuate = { hazard, action -> onActuateNode(node.nodeId, hazard, action) },
                            )
                        }
                    }
                }
            }

            AmbientFleetTab.AMBIENT_RULES -> {
                LazyColumn(
                    modifier = Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(AuraSpacing.Lg),
                    verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
                ) {
                    item(key = "rules_hdr") {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text("Zero-LLM Ambient Rules", style = MaterialTheme.typography.titleSmall, color = c.ink)
                            AuraActionButton(
                                label = "New Rule",
                                onClick = { showRuleSheet = true },
                                variant = AuraButtonVariant.Secondary,
                                compact = true,
                                leadingIcon = AuraIcons.Plus,
                            )
                        }
                    }
                    if (fleetState.rules.isEmpty()) {
                        item(key = "empty_rules") {
                            Text("No ambient rules configured.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
                        }
                    } else {
                        items(fleetState.rules, key = { it.id.ifBlank { it.name } }) { rule ->
                            AmbientRuleCard(rule = rule)
                        }
                    }
                }
            }
        }
    }

    if (showRuleSheet) {
        var name by remember { mutableStateOf("") }
        var triggerEvent by remember { mutableStateOf("presence.arrive") }
        var targetNodeId by remember { mutableStateOf(fleetState.nodes.firstOrNull()?.nodeId.orEmpty()) }
        var actionKind by remember { mutableStateOf("direct_notify") }
        var hazardClass by remember { mutableStateOf("informational") }
        val hazardBlocked = actionKind == "direct_actuate" &&
            (hazardClass == "security_critical" || hazardClass == "physical_irreversible")
        AuraConfirmSheet(
            visible = true,
            title = "Create Ambient Rule",
            message = if (hazardBlocked) {
                "direct_actuate is forbidden for security_critical or physical_irreversible hazards."
            } else {
                "Deterministic rule executed locally without LLM overhead."
            },
            confirmLabel = "Preview & Save",
            confirmEnabled = name.isNotBlank() && !hazardBlocked,
            onDismiss = { showRuleSheet = false },
            onConfirm = {
                showRuleSheet = false
                onUpsertRule(name.trim(), triggerEvent.trim(), actionKind, targetNodeId.trim(), hazardClass)
            },
        ) {
            AuraTextField(value = name, onValueChange = { name = it }, label = "Rule name", placeholder = "Evening arrival cue")
            AuraTextField(value = triggerEvent, onValueChange = { triggerEvent = it }, label = "Trigger event", monospace = true)
            AuraTextField(value = targetNodeId, onValueChange = { targetNodeId = it }, label = "Target node ID", monospace = true)
            AuraSegmentedControl(
                options = listOf(
                    AuraSegmentOption("direct_notify", "Notify"),
                    AuraSegmentOption("direct_actuate", "Actuate"),
                    AuraSegmentOption("escalate_turn", "Escalate"),
                ),
                selected = actionKind,
                onSelect = { actionKind = it },
                compact = true,
            )
            AuraSegmentedControl(
                options = listOf(
                    AuraSegmentOption("informational", "Info"),
                    AuraSegmentOption("reversible_env", "Reversible"),
                    AuraSegmentOption("security_critical", "Critical"),
                ),
                selected = hazardClass,
                onSelect = { hazardClass = it },
                compact = true,
            )
        }
    }
}

@Composable
private fun AmbientNodeCard(
    node: AmbientNodeItem,
    onApprove: () -> Unit,
    onRevoke: () -> Unit,
    onActuate: (hazardClass: String, action: String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val hasCritical = node.hazardClasses.any { it == "security_critical" || it == "physical_irreversible" }
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text(node.displayName, style = MaterialTheme.typography.titleSmall, color = c.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                Text(
                    text = "${node.nodeClass} · ${node.pubkeyAlg.ifBlank { "ed25519" }} · cap:${node.capabilitiesSha256.take(10)}",
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                    color = c.ink3,
                )
            }
            Box(
                modifier = Modifier
                    .clip(CircleShape)
                    .background(if (node.online) c.ok.copy(alpha = 0.14f) else c.surface2)
                    .padding(horizontal = 8.dp, vertical = 2.dp),
            ) {
                Text(
                    text = if (node.online) "Online" else "Offline",
                    style = MaterialTheme.typography.labelSmall,
                    color = if (node.online) c.ok else c.ink3,
                )
            }
        }
        Text(
            text = "Owner approved: ${if (node.ownerApproved) "Yes" else "Pending"} · OS permission: ${if (node.osPermissionGranted) "Granted" else "Required"}",
            style = MaterialTheme.typography.bodySmall,
            color = c.ink2,
        )
        Row(horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
            if (!node.ownerApproved) {
                AuraActionButton(
                    label = "Approve Node",
                    onClick = onApprove,
                    variant = AuraButtonVariant.Primary,
                    compact = true,
                )
            } else {
                AuraActionButton(
                    label = if (hasCritical) "Critical Actuate" else "Actuate",
                    onClick = { onActuate(if (hasCritical) "security_critical" else "informational", "ping") },
                    variant = AuraButtonVariant.Secondary,
                    compact = true,
                )
            }
            AuraActionButton(
                label = "Revoke",
                onClick = onRevoke,
                variant = AuraButtonVariant.Destructive,
                compact = true,
            )
        }
    }
}

@Composable
private fun AmbientRuleCard(rule: AmbientRuleItem) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
            Text(rule.name, style = MaterialTheme.typography.titleSmall, color = c.ink)
            Text(
                text = if (rule.enabled) "Enabled" else "Paused",
                style = MaterialTheme.typography.labelSmall,
                color = if (rule.enabled) c.ok else c.ink3,
            )
        }
        Text(
            text = "${rule.triggerEvent} → ${rule.actionKind} (${rule.hazardClass}, ${rule.cooldownSeconds}s cooldown)",
            style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
            color = c.ink3,
        )
    }
}
