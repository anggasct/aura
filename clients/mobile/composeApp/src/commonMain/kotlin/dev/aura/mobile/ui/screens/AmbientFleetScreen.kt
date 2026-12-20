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
import dev.aura.mobile.protocol.AmbientActuationSpec
import dev.aura.mobile.protocol.AmbientNodeItem
import dev.aura.mobile.protocol.AmbientPreconditionSpec
import dev.aura.mobile.protocol.AmbientRuleItem
import dev.aura.mobile.protocol.AmbientRuleUpsertSpec
import dev.aura.mobile.protocol.NodeCapabilityRecord
import dev.aura.mobile.protocol.SovereignParsers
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

data class AmbientNodeActionPolicy(
    val canApprove: Boolean,
    val canActuate: Boolean,
    val canRevoke: Boolean,
    val isRevoked: Boolean,
)

fun ambientNodeAllowedActions(node: AmbientNodeItem): AmbientNodeActionPolicy {
    val normalizedStatus = node.status.lowercase().ifBlank {
        if (node.ownerApproved) "active" else "pending"
    }
    val isRevoked = normalizedStatus == "revoked"
    val isPending = normalizedStatus == "pending"
    val isActive = normalizedStatus == "active" || normalizedStatus == "approved"
    return AmbientNodeActionPolicy(
        canApprove = isPending,
        canActuate = isActive,
        canRevoke = !isRevoked,
        isRevoked = isRevoked,
    )
}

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
    var actuatingNode by remember { mutableStateOf<AmbientNodeItem?>(null) }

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
                    showTopBar = false,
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
                                onOpenActuate = { actuatingNode = node },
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

    actuatingNode?.let { node ->
        val firstActuator = node.actuators.firstOrNull()
        var actuatorId by remember(node.nodeId) { mutableStateOf(firstActuator?.actuatorId.orEmpty()) }
        var actionName by remember(node.nodeId) {
            mutableStateOf(firstActuator?.supportedActions?.firstOrNull() ?: "ping")
        }
        var fallbackHazardClass by remember(node.nodeId) {
            mutableStateOf(firstActuator?.hazardClass ?: node.hazardClasses.firstOrNull() ?: "informational")
        }
        val selectedActuator = node.actuators.firstOrNull { it.actuatorId == actuatorId.trim() }
        val effectiveHazard = selectedActuator?.hazardClass ?: fallbackHazardClass
        val isCritical = effectiveHazard == "security_critical" || effectiveHazard == "physical_irreversible"
        val independentActiveNodes = fleetState.nodes.filter {
            it.nodeId != node.nodeId && ambientNodeAllowedActions(it).canActuate
        }
        var precondName by remember(node.nodeId) { mutableStateOf("owner_presence") }
        var precondSource by remember(node.nodeId) {
            mutableStateOf(independentActiveNodes.firstOrNull()?.nodeId ?: "host")
        }
        var precondExpected by remember(node.nodeId) { mutableStateOf("verified") }
        var precondActual by remember(node.nodeId) { mutableStateOf("verified") }
        val selfSourceInvalid = isCritical && precondSource.trim() == node.nodeId
        val precondReady = !isCritical || (
            precondName.isNotBlank() &&
                precondSource.isNotBlank() &&
                !selfSourceInvalid &&
                (precondExpected.isBlank() || precondActual.trim() == precondExpected.trim())
            )
        AuraConfirmSheet(
            visible = true,
            title = if (isCritical) "Critical Actuate · ${node.displayName}" else "Actuate · ${node.displayName}",
            message = when {
                selfSourceInvalid -> "Pre-condition source node must differ from target node ${node.nodeId}."
                isCritical -> "Requires fresh biometric unlock and a verified independent safety pre-condition."
                else -> "Dispatch a signed lease command to an advertised actuator on ${node.displayName}."
            },
            confirmLabel = if (isCritical) "Preview & Unlock" else "Actuate",
            confirmEnabled = actuatorId.isNotBlank() && actionName.isNotBlank() && precondReady,
            onDismiss = { actuatingNode = null },
            onConfirm = {
                val preconditions = if (isCritical) {
                    listOf(
                        AmbientPreconditionSpec(
                            name = precondName.trim(),
                            sourceNodeId = precondSource.trim(),
                            expectedState = precondExpected.trim(),
                            actualState = precondActual.trim(),
                            verified = true,
                        ),
                    )
                } else {
                    emptyList()
                }
                val encoded = SovereignParsers.encodeAmbientActuationSpec(
                    AmbientActuationSpec(
                        actuatorId = actuatorId.trim(),
                        action = actionName.trim(),
                        preconditions = preconditions,
                    ),
                )
                actuatingNode = null
                onActuateNode(node.nodeId, effectiveHazard, encoded)
            },
        ) {
            if (node.actuators.size in 2..3) {
                AuraSegmentedControl(
                    options = node.actuators.map { act ->
                        AuraSegmentOption(act.actuatorId, act.actuatorId)
                    },
                    selected = actuatorId,
                    onSelect = { chosen ->
                        actuatorId = chosen
                        val picked = node.actuators.firstOrNull { it.actuatorId == chosen }
                        if (picked != null && picked.supportedActions.isNotEmpty()) {
                            actionName = picked.supportedActions.first()
                        }
                    },
                    compact = true,
                )
            }
            AuraTextField(
                value = actuatorId,
                onValueChange = { actuatorId = it },
                label = "Actuator ID",
                placeholder = "living_light",
                monospace = true,
            )
            if (selectedActuator != null) {
                Text(
                    text = "Hazard: ${selectedActuator.hazardClass} · OS permission: ${if (selectedActuator.osPermissionGranted) "Granted" else "Denied"}",
                    style = MaterialTheme.typography.labelSmall,
                    color = if (isCritical) c.warn else c.ink3,
                )
            } else {
                AuraSegmentedControl(
                    options = listOf(
                        AuraSegmentOption("informational", "Info"),
                        AuraSegmentOption("reversible_env", "Reversible"),
                        AuraSegmentOption("security_critical", "Critical"),
                    ),
                    selected = fallbackHazardClass,
                    onSelect = { fallbackHazardClass = it },
                    compact = true,
                )
            }
            val suggestedActions = selectedActuator?.supportedActions.orEmpty()
            if (suggestedActions.size in 2..3) {
                AuraSegmentedControl(
                    options = suggestedActions.map { AuraSegmentOption(it, it) },
                    selected = actionName,
                    onSelect = { actionName = it },
                    compact = true,
                )
            }
            AuraTextField(
                value = actionName,
                onValueChange = { actionName = it },
                label = "Action",
                placeholder = "toggle",
                monospace = true,
            )
            if (isCritical) {
                AuraTextField(
                    value = precondName,
                    onValueChange = { precondName = it },
                    label = "Pre-condition name",
                    placeholder = "owner_presence",
                    monospace = true,
                )
                AuraTextField(
                    value = precondSource,
                    onValueChange = { precondSource = it },
                    label = "Independent source node ID (or host)",
                    placeholder = "host",
                    monospace = true,
                )
                AuraTextField(
                    value = precondExpected,
                    onValueChange = { precondExpected = it },
                    label = "Expected state",
                    placeholder = "verified",
                    monospace = true,
                )
                AuraTextField(
                    value = precondActual,
                    onValueChange = { precondActual = it },
                    label = "Actual state",
                    placeholder = "verified",
                    monospace = true,
                )
            }
        }
    }

    if (showRuleSheet) {
        val defaultTargetNode = fleetState.nodes.firstOrNull { node ->
            ambientNodeAllowedActions(node).canActuate &&
                node.actuators.any { it.hazardClass != "security_critical" && it.hazardClass != "physical_irreversible" }
        } ?: fleetState.nodes.firstOrNull()
        val defaultSafeActuator = defaultTargetNode?.actuators?.firstOrNull {
            it.hazardClass != "security_critical" && it.hazardClass != "physical_irreversible"
        } ?: defaultTargetNode?.actuators?.firstOrNull()

        var name by remember { mutableStateOf("") }
        var eventKind by remember { mutableStateOf("presence.arrive") }
        var sourceNodeFilter by remember { mutableStateOf("") }
        var actionKind by remember { mutableStateOf("direct_notify") }
        var targetNodeId by remember { mutableStateOf(defaultTargetNode?.nodeId.orEmpty()) }
        var actuatorId by remember { mutableStateOf(defaultSafeActuator?.actuatorId.orEmpty()) }
        var actuateAction by remember {
            mutableStateOf(defaultSafeActuator?.supportedActions?.firstOrNull() ?: "toggle")
        }
        var notifyMessage by remember { mutableStateOf("") }
        var notifyPriority by remember { mutableStateOf("info") }
        var escalatePrompt by remember { mutableStateOf("") }
        var cooldownText by remember { mutableStateOf("60") }

        val targetNode = fleetState.nodes.firstOrNull { it.nodeId == targetNodeId.trim() }
        val matchedActuator = targetNode?.actuators?.firstOrNull { it.actuatorId == actuatorId.trim() }
        val effectiveHazard = matchedActuator?.hazardClass ?: "informational"
        val hazardBlocked = actionKind == "direct_actuate" &&
            (effectiveHazard == "security_critical" || effectiveHazard == "physical_irreversible")
        val actuateFieldsReady = actionKind != "direct_actuate" ||
            (targetNodeId.isNotBlank() && actuatorId.isNotBlank() && actuateAction.isNotBlank() && !hazardBlocked)

        AuraConfirmSheet(
            visible = true,
            title = "Create Ambient Rule",
            message = if (hazardBlocked) {
                "direct_actuate is forbidden for security_critical or physical_irreversible actuators."
            } else {
                "Deterministic rule executed locally without LLM overhead."
            },
            confirmLabel = "Preview & Save",
            confirmEnabled = name.isNotBlank() && eventKind.isNotBlank() && actuateFieldsReady,
            onDismiss = { showRuleSheet = false },
            onConfirm = {
                val cooldown = cooldownText.trim().toIntOrNull()?.coerceIn(0, 86_400) ?: 60
                val spec = AmbientRuleUpsertSpec(
                    nodeFilterIds = listOf(sourceNodeFilter.trim()).filter { it.isNotBlank() },
                    targetNodeId = if (actionKind == "direct_actuate") targetNodeId.trim() else "",
                    actuatorId = if (actionKind == "direct_actuate") actuatorId.trim() else "",
                    action = if (actionKind == "direct_actuate") actuateAction.trim() else "",
                    message = if (actionKind == "direct_notify") notifyMessage.trim() else "",
                    priority = if (actionKind == "direct_notify") notifyPriority else "",
                    prompt = if (actionKind == "escalate_turn") escalatePrompt.trim() else "",
                    cooldownSeconds = cooldown,
                )
                val encodedSpec = SovereignParsers.encodeAmbientRuleUpsertSpec(spec)
                showRuleSheet = false
                onUpsertRule(name.trim(), eventKind.trim(), actionKind, encodedSpec, effectiveHazard)
            },
        ) {
            AuraTextField(value = name, onValueChange = { name = it }, label = "Rule name", placeholder = "Evening arrival cue")
            AuraTextField(value = eventKind, onValueChange = { eventKind = it }, label = "Event kind", monospace = true)
            AuraTextField(
                value = sourceNodeFilter,
                onValueChange = { sourceNodeFilter = it },
                label = "Node filter ID (optional)",
                placeholder = "Leave blank to match any node",
                monospace = true,
            )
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
            when (actionKind) {
                "direct_actuate" -> {
                    AuraTextField(
                        value = targetNodeId,
                        onValueChange = { targetNodeId = it },
                        label = "Target node ID",
                        monospace = true,
                    )
                    AuraTextField(
                        value = actuatorId,
                        onValueChange = { actuatorId = it },
                        label = "Actuator ID",
                        placeholder = "living_light",
                        monospace = true,
                    )
                    AuraTextField(
                        value = actuateAction,
                        onValueChange = { actuateAction = it },
                        label = "Action",
                        placeholder = "toggle",
                        monospace = true,
                    )
                }

                "direct_notify" -> {
                    AuraTextField(
                        value = notifyMessage,
                        onValueChange = { notifyMessage = it },
                        label = "Notification message (optional)",
                        placeholder = "Arrival detected",
                    )
                    AuraSegmentedControl(
                        options = listOf(
                            AuraSegmentOption("info", "Info"),
                            AuraSegmentOption("warning", "Warning"),
                            AuraSegmentOption("urgent", "Urgent"),
                        ),
                        selected = notifyPriority,
                        onSelect = { notifyPriority = it },
                        compact = true,
                    )
                }

                "escalate_turn" -> {
                    AuraTextField(
                        value = escalatePrompt,
                        onValueChange = { escalatePrompt = it },
                        label = "Escalation prompt (optional)",
                        placeholder = "Summarize the sensor event",
                    )
                }
            }
            AuraTextField(
                value = cooldownText,
                onValueChange = { cooldownText = it },
                label = "Cooldown (seconds)",
                monospace = true,
            )
        }
    }
}

@Composable
private fun AmbientNodeCard(
    node: AmbientNodeItem,
    onApprove: () -> Unit,
    onRevoke: () -> Unit,
    onOpenActuate: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val actions = ambientNodeAllowedActions(node)
    val hasCritical = node.actuators.any {
        it.hazardClass == "security_critical" || it.hazardClass == "physical_irreversible"
    } || node.hazardClasses.any { it == "security_critical" || it == "physical_irreversible" }
    val badgeText = when {
        actions.isRevoked -> "Revoked"
        node.online -> "Online"
        else -> "Offline"
    }
    val badgeBg = when {
        actions.isRevoked -> c.dangerBg
        node.online -> c.ok.copy(alpha = 0.14f)
        else -> c.surface2
    }
    val badgeColor = when {
        actions.isRevoked -> c.danger
        node.online -> c.ok
        else -> c.ink3
    }
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(
                1.dp,
                if (actions.isRevoked) c.danger.copy(alpha = 0.35f) else c.hairline,
                RoundedCornerShape(AuraRadius.Lg),
            )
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
                    .background(badgeBg)
                    .padding(horizontal = 8.dp, vertical = 2.dp),
            ) {
                Text(
                    text = badgeText,
                    style = MaterialTheme.typography.labelSmall,
                    color = badgeColor,
                )
            }
        }
        Text(
            text = if (actions.isRevoked) {
                "Status: Revoked · Terminal (blocked across event intake and actuation)"
            } else {
                val statusLabel = if (actions.canActuate) "Active" else "Pending"
                val actuatorSummary = if (node.actuators.isNotEmpty()) " · ${node.actuators.size} actuator(s)" else ""
                "Owner status: $statusLabel · OS permission: ${if (node.osPermissionGranted) "Granted" else "Required"}$actuatorSummary"
            },
            style = MaterialTheme.typography.bodySmall,
            color = if (actions.isRevoked) c.danger else c.ink2,
        )
        if (!actions.isRevoked) {
            Row(horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
                if (actions.canApprove) {
                    AuraActionButton(
                        label = "Approve Node",
                        onClick = onApprove,
                        variant = AuraButtonVariant.Primary,
                        compact = true,
                    )
                }
                if (actions.canActuate) {
                    AuraActionButton(
                        label = if (hasCritical) "Critical Actuate" else "Actuate",
                        onClick = onOpenActuate,
                        variant = AuraButtonVariant.Secondary,
                        compact = true,
                    )
                }
                if (actions.canRevoke) {
                    AuraActionButton(
                        label = "Revoke",
                        onClick = onRevoke,
                        variant = AuraButtonVariant.Destructive,
                        compact = true,
                    )
                }
            }
        }
    }
}

@Composable
private fun AmbientRuleCard(rule: AmbientRuleItem) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val targetSuffix = if (rule.targetNodeId.isNotBlank() && rule.actuatorId.isNotBlank()) {
        " · ${rule.targetNodeId}/${rule.actuatorId}:${rule.action.ifBlank { "actuate" }}"
    } else {
        ""
    }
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
            text = "${rule.triggerEvent} → ${rule.actionKind}$targetSuffix (${rule.cooldownSeconds}s cooldown)",
            style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
            color = c.ink3,
        )
    }
}
