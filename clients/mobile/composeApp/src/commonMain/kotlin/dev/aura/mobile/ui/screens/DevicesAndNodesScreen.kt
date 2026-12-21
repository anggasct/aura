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
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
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
import dev.aura.mobile.protocol.PairedDeviceItem
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraConfirmSheet
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraTabItem
import dev.aura.mobile.ui.components.AuraTabStrip
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.DevicesAndNodesTab
import dev.aura.mobile.ui.state.PairedDevicesState
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

private val GRANTABLE_DEVICE_CAPABILITIES = listOf(
    "chat",
    "approvals",
    "notifications",
    "voice",
    "vision",
    "canvas",
    "nodes",
    "desktop-use",
    "config_admin",
)

data class UnifiedDeviceNodeEntry(
    val deviceId: String,
    val displayName: String,
    val platform: String,
    val deviceRole: String,
    val roleLabel: String,
    val online: Boolean,
    val panicHalted: Boolean,
    val remoteExecEnabled: Boolean,
    val sandboxPosture: String,
    val manifestDrift: Boolean,
    val meshNodeId: String,
    val meshStatus: String,
    val status: String,
    val capabilities: List<String>,
    val target: NodeTargetItem?,
    val paired: PairedDeviceItem?,
)

fun mergeUnifiedDeviceNodes(
    nodeTargets: List<NodeTargetItem>,
    pairedDevices: List<PairedDeviceItem>,
): List<UnifiedDeviceNodeEntry> {
    val targetById = nodeTargets.associateBy { it.deviceId }
    val pairedById = pairedDevices.associateBy { it.id }
    val orderedIds = LinkedHashSet<String>()
    nodeTargets.forEach { orderedIds.add(it.deviceId) }
    pairedDevices.forEach { orderedIds.add(it.id) }

    return orderedIds.map { id ->
        val t = targetById[id]
        val p = pairedById[id]
        val role = t?.normalizedRole ?: "companion"
        val roleLabel = t?.roleLabel ?: "Companion"
        val caps = (t?.approvedCapabilities.orEmpty() + p?.capabilities.orEmpty()).distinct()
        UnifiedDeviceNodeEntry(
            deviceId = id,
            displayName = t?.displayName ?: p?.name?.ifBlank { id } ?: id,
            platform = t?.osPlatform?.ifBlank { p?.platform.orEmpty() } ?: p?.platform.orEmpty(),
            deviceRole = role,
            roleLabel = roleLabel,
            online = t?.online ?: false,
            panicHalted = t?.panicHalted ?: false,
            remoteExecEnabled = t?.remoteExecEnabled ?: false,
            sandboxPosture = t?.sandboxPosture ?: "host_os_core",
            manifestDrift = t?.manifestDrift ?: false,
            meshNodeId = t?.meshNodeId.orEmpty(),
            meshStatus = t?.meshStatus.orEmpty(),
            status = p?.status ?: "active",
            capabilities = caps,
            target = t,
            paired = p,
        )
    }
}

@Immutable
data class DevicesAndNodesCallbacks(
    val onBack: () -> Unit,
    val onRefresh: () -> Unit,
    val onSelectTab: (DevicesAndNodesTab) -> Unit,
    val onOpenAddNode: () -> Unit,
    val onApproveWorkspace: (deviceId: String, alias: String) -> Unit,
    val onDisableWorkspace: (deviceId: String, alias: String) -> Unit,
    val onPanicHalt: (deviceId: String) -> Unit,
    val onResumeNode: (deviceId: String) -> Unit,
    val onRenameDevice: (deviceId: String, newName: String) -> Unit,
    val onRevokeDevice: (deviceId: String) -> Unit,
    val onGrantCapabilities: (deviceId: String, capabilitiesCsv: String) -> Unit,
    val onToggleCapability: (NodeCapabilityRecord, Boolean) -> Unit,
    val onSelectPolicy: (NodeCapabilityRecord, String) -> Unit,
    val onGrantPermission: (NodeCapabilityRecord) -> Unit,
)

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun DevicesAndNodesScreen(
    activeTab: DevicesAndNodesTab,
    nodeTargets: List<NodeTargetItem>,
    nodeTargetsLoading: Boolean,
    nodeTargetsError: String?,
    busyNodeId: String?,
    pairedDevicesState: PairedDevicesState,
    currentDeviceId: String?,
    deviceCapabilitiesState: DeviceCapabilitiesUiState,
    callbacks: DevicesAndNodesCallbacks,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val mergedEntries = remember(nodeTargets, pairedDevicesState.devices) {
        mergeUnifiedDeviceNodes(nodeTargets, pairedDevicesState.devices)
    }
    var renamingEntry by remember { mutableStateOf<UnifiedDeviceNodeEntry?>(null) }
    var renameDraft by remember { mutableStateOf("") }
    var revokingEntry by remember { mutableStateOf<UnifiedDeviceNodeEntry?>(null) }
    var grantingEntry by remember { mutableStateOf<UnifiedDeviceNodeEntry?>(null) }
    var selectedCaps by remember { mutableStateOf<Set<String>>(emptySet()) }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(c.bg)
            .navigationBarsPadding(),
    ) {
        AuraTopBar(
            title = "Devices & Nodes",
            subtitle = "${mergedEntries.size} device${if (mergedEntries.size == 1) "" else "s"}",
            onNavigateBack = callbacks.onBack,
            actions = {
                AuraIconAction(
                    icon = AuraIcons.Plus,
                    contentDescription = "Add or Pair Node",
                    onClick = callbacks.onOpenAddNode,
                )
                AuraIconAction(
                    icon = AuraIcons.Retry,
                    contentDescription = "Refresh",
                    onClick = callbacks.onRefresh,
                )
            },
        )

        AuraTabStrip(
            tabs = DevicesAndNodesTab.entries.map { tab ->
                val count = when (tab) {
                    DevicesAndNodesTab.ALL_NODES -> mergedEntries.size
                    DevicesAndNodesTab.THIS_DEVICE -> deviceCapabilitiesState.capabilities.count { it.ownerEnabled }
                    DevicesAndNodesTab.ACTIVITY_LOG -> deviceCapabilitiesState.auditEntries.size
                }
                AuraTabItem(id = tab, label = tab.label, badgeCount = count)
            },
            selected = activeTab,
            onSelect = callbacks.onSelectTab,
        )

        when (activeTab) {
            DevicesAndNodesTab.ALL_NODES -> {
                LazyColumn(
                    modifier = Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(AuraSpacing.Lg),
                    verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
                ) {
                    item(key = "add_node_cta") {
                        AuraActionButton(
                            label = "Add / Pair Node",
                            variant = AuraButtonVariant.Primary,
                            fullWidth = true,
                            leadingIcon = AuraIcons.Plus,
                            onClick = callbacks.onOpenAddNode,
                        )
                    }

                    val errText = nodeTargetsError ?: pairedDevicesState.error
                    if (!errText.isNullOrBlank()) {
                        item(key = "error_banner") {
                            Box(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(AuraRadius.Md))
                                    .background(c.dangerBg)
                                    .border(1.dp, c.danger.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Md))
                                    .padding(AuraSpacing.Md),
                            ) {
                                Text(errText, style = MaterialTheme.typography.bodySmall, color = c.danger)
                            }
                        }
                    }

                    if ((nodeTargetsLoading || pairedDevicesState.loading) && mergedEntries.isEmpty()) {
                        item(key = "loading") { HubLoadingSkeleton() }
                    } else if (mergedEntries.isEmpty()) {
                        item(key = "empty") {
                            HubEmptyState(
                                title = "No devices or nodes paired",
                                subtitle = "Tap Add / Pair Node to connect an Executor laptop, Standalone Mesh workstation, or Companion device.",
                            )
                        }
                    } else {
                        items(mergedEntries, key = { it.deviceId }) { entry ->
                            val isCurrent = currentDeviceId != null && entry.deviceId == currentDeviceId
                            val busy = busyNodeId == entry.deviceId || pairedDevicesState.busyDeviceId == entry.deviceId
                            UnifiedDeviceNodeCard(
                                entry = entry,
                                isCurrent = isCurrent,
                                busy = busy,
                                onApproveWorkspace = { alias -> callbacks.onApproveWorkspace(entry.deviceId, alias) },
                                onDisableWorkspace = { alias -> callbacks.onDisableWorkspace(entry.deviceId, alias) },
                                onPanicHalt = { callbacks.onPanicHalt(entry.deviceId) },
                                onResume = { callbacks.onResumeNode(entry.deviceId) },
                                onRename = {
                                    renamingEntry = entry
                                    renameDraft = entry.displayName
                                },
                                onGrant = {
                                    grantingEntry = entry
                                    selectedCaps = entry.paired?.capabilities?.toSet() ?: entry.capabilities.toSet()
                                },
                                onRevoke = { revokingEntry = entry },
                            )
                        }
                    }
                }
            }

            DevicesAndNodesTab.THIS_DEVICE -> {
                DeviceCapabilitiesScreen(
                    state = deviceCapabilitiesState,
                    onToggleCapability = callbacks.onToggleCapability,
                    onSelectPolicy = callbacks.onSelectPolicy,
                    onOpenActivityLog = { callbacks.onSelectTab(DevicesAndNodesTab.ACTIVITY_LOG) },
                    onBack = callbacks.onBack,
                    onGrantPermission = callbacks.onGrantPermission,
                    showTopBar = false,
                    modifier = Modifier.weight(1f),
                )
            }

            DevicesAndNodesTab.ACTIVITY_LOG -> {
                DeviceActivityLogScreen(
                    entries = deviceCapabilitiesState.auditEntries,
                    onBack = callbacks.onBack,
                    showTopBar = false,
                    modifier = Modifier.weight(1f),
                )
            }
        }
    }

    renamingEntry?.let { entry ->
        AuraConfirmSheet(
            visible = true,
            title = "Rename Device",
            onDismiss = { renamingEntry = null },
            confirmLabel = "Save",
            confirmEnabled = renameDraft.trim().isNotEmpty(),
            onConfirm = {
                val trimmed = renameDraft.trim()
                if (trimmed.isNotEmpty()) {
                    callbacks.onRenameDevice(entry.deviceId, trimmed)
                }
                renamingEntry = null
            },
        ) {
            AuraTextField(
                value = renameDraft,
                onValueChange = { renameDraft = it.take(80) },
                label = "DEVICE NAME",
                placeholder = "MacBook Pro",
                singleLine = true,
            )
        }
    }

    revokingEntry?.let { entry ->
        val isCurrent = currentDeviceId != null && entry.deviceId == currentDeviceId
        AuraConfirmSheet(
            visible = true,
            title = if (isCurrent) "Revoke This Device?" else "Revoke ${entry.displayName}?",
            message = if (isCurrent) {
                "Revoking this device immediately wipes local credentials and signs you out."
            } else {
                "This terminates active tunnels and sessions for ${entry.displayName} immediately."
            },
            onDismiss = { revokingEntry = null },
            confirmLabel = "Revoke",
            confirmVariant = AuraButtonVariant.Destructive,
            onConfirm = {
                callbacks.onRevokeDevice(entry.deviceId)
                revokingEntry = null
            },
        )
    }

    grantingEntry?.let { entry ->
        AuraConfirmSheet(
            visible = true,
            title = "Grant Capabilities",
            message = "Select capabilities to grant for ${entry.displayName}:",
            onDismiss = { grantingEntry = null },
            confirmLabel = "Request Grant",
            confirmEnabled = selectedCaps.isNotEmpty(),
            onConfirm = {
                val csv = selectedCaps.sorted().joinToString(",")
                if (csv.isNotEmpty()) {
                    callbacks.onGrantCapabilities(entry.deviceId, csv)
                }
                grantingEntry = null
            },
        ) {
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                for (cap in GRANTABLE_DEVICE_CAPABILITIES) {
                    val active = cap in selectedCaps
                    AuraPillChip(
                        label = cap,
                        selected = active,
                        onClick = {
                            selectedCaps = if (active) selectedCaps - cap else selectedCaps + cap
                        },
                    )
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun UnifiedDeviceNodeCard(
    entry: UnifiedDeviceNodeEntry,
    isCurrent: Boolean,
    busy: Boolean,
    onApproveWorkspace: (String) -> Unit,
    onDisableWorkspace: (String) -> Unit,
    onPanicHalt: () -> Unit,
    onResume: () -> Unit,
    onRename: () -> Unit,
    onGrant: () -> Unit,
    onRevoke: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val statusDotColor = when {
        entry.panicHalted -> c.danger
        entry.online -> c.ok
        else -> c.ink3
    }
    val statusLabel = when {
        entry.panicHalted -> "Halted"
        entry.online -> "Online"
        else -> "Offline"
    }
    val roleColor = when (entry.deviceRole) {
        "executor" -> c.ok
        "standalone" -> c.warn
        else -> c.ink2
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(
                width = 1.dp,
                color = when {
                    entry.panicHalted -> c.danger.copy(alpha = 0.55f)
                    entry.manifestDrift -> c.warn.copy(alpha = 0.55f)
                    isCurrent -> c.primaryBg.copy(alpha = 0.45f)
                    else -> c.hairline
                },
                shape = RoundedCornerShape(AuraRadius.Lg),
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
                        .background(statusDotColor),
                )
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        text = entry.displayName,
                        style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    Text(
                        text = "${entry.platform.ifBlank { "device" }} · ${entry.deviceId}",
                        fontFamily = mono,
                        fontSize = 11.sp,
                        color = c.ink3,
                    )
                }
            }
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                StatusChip(text = entry.roleLabel, fg = roleColor, bg = c.surface2)
                StatusChip(
                    text = if (isCurrent) "This Device" else statusLabel,
                    fg = if (isCurrent) c.primaryFg else statusDotColor,
                    bg = if (isCurrent) c.primaryBg else c.surface2,
                )
            }
        }

        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            if (entry.target?.isSelectableRemoteTarget == true) {
                val postureLabel = if (entry.sandboxPosture.equals("linux_landlock", ignoreCase = true)) {
                    "Linux Landlock"
                } else {
                    "Host OS Containment"
                }
                StatusChip(
                    text = postureLabel,
                    fg = if (entry.sandboxPosture.equals("linux_landlock", ignoreCase = true)) c.ok else c.warn,
                    bg = c.surface2,
                )
            }
            if (entry.meshNodeId.isNotBlank()) {
                StatusChip(
                    text = "Mesh · ${entry.meshStatus.ifBlank { "standby" }}",
                    fg = c.ink2,
                    bg = c.surface2,
                )
            }
            if (entry.manifestDrift) {
                StatusChip(text = "Manifest Drift", fg = c.warn, bg = c.warnBg)
            }
            entry.capabilities.forEach { cap ->
                StatusChip(text = cap, fg = c.ink2, bg = c.surface2)
            }
        }

        val workspaces = entry.target?.workspaces.orEmpty()
        if (workspaces.isNotEmpty()) {
            HorizontalDivider(color = c.hairline)
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text("SHARED FOLDERS", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                workspaces.forEach { ws ->
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .background(c.bg)
                            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
                            .padding(horizontal = 10.dp, vertical = 8.dp),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            Text(
                                text = ws.displayLabel + if (ws.readOnly) " (RO)" else "",
                                style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
                                color = c.ink,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                            Text(
                                text = "${ws.alias} · ${ws.rootPath}",
                                fontFamily = mono,
                                fontSize = 10.5.sp,
                                color = c.ink3,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                        if (ws.ownerEnabled) {
                            AuraActionButton(
                                label = "Disable",
                                variant = AuraButtonVariant.Secondary,
                                compact = true,
                                enabled = !busy,
                                onClick = { onDisableWorkspace(ws.alias) },
                            )
                        } else {
                            AuraActionButton(
                                label = "Approve",
                                variant = AuraButtonVariant.Primary,
                                compact = true,
                                enabled = !busy,
                                onClick = { onApproveWorkspace(ws.alias) },
                            )
                        }
                    }
                }
            }
        }

        if (entry.target?.isSelectableRemoteTarget == true) {
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                if (entry.panicHalted) {
                    AuraActionButton(
                        label = "Resume (Biometrics)",
                        variant = AuraButtonVariant.Primary,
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

        if (entry.paired != null && entry.status == "active") {
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                AuraActionButton(
                    label = "Rename",
                    compact = true,
                    fullWidth = true,
                    enabled = !busy,
                    onClick = onRename,
                    modifier = Modifier.weight(1f),
                )
                AuraActionButton(
                    label = "Grant",
                    compact = true,
                    fullWidth = true,
                    enabled = !busy,
                    onClick = onGrant,
                    modifier = Modifier.weight(1f),
                )
                AuraActionButton(
                    label = "Revoke",
                    variant = AuraButtonVariant.Destructive,
                    compact = true,
                    fullWidth = true,
                    enabled = !busy,
                    onClick = onRevoke,
                    modifier = Modifier.weight(1f),
                )
            }
        }
    }
}
