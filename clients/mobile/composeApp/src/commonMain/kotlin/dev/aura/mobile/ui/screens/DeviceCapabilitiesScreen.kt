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
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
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
import dev.aura.mobile.node.DeviceCapabilitiesUiState
import dev.aura.mobile.node.VisibleUseState
import dev.aura.mobile.protocol.NodeCapabilityRecord
import dev.aura.mobile.protocol.NodeUsageLogEntry
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

private val HANDS_CAPABILITIES = setOf(
    "commands.device",
    "calendar.write",
    "messages.send",
    "commands.desktop_action",
)

@Composable
fun VisibleUseBanner(
    visibleUse: VisibleUseState,
    modifier: Modifier = Modifier,
) {
    if (!visibleUse.active) return
    val c = LocalAuraColors.current
    Row(
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = 16.dp, vertical = 6.dp)
            .clip(RoundedCornerShape(999.dp))
            .background(c.ok.copy(alpha = 0.14f))
            .border(1.dp, c.ok.copy(alpha = 0.45f), RoundedCornerShape(999.dp))
            .padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(
            modifier = Modifier
                .size(9.dp)
                .clip(CircleShape)
                .background(c.ok),
        )
        Text(
            text = visibleUse.label,
            style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
            color = c.ink,
            modifier = Modifier.weight(1f),
        )
        Icon(AuraIcons.Shield, contentDescription = null, tint = c.ok, modifier = Modifier.size(16.dp))
    }
}

@Composable
fun DeviceCapabilitiesScreen(
    state: DeviceCapabilitiesUiState,
    onToggleCapability: (NodeCapabilityRecord, Boolean) -> Unit,
    onSelectPolicy: (NodeCapabilityRecord, String) -> Unit,
    onOpenActivityLog: () -> Unit,
    onBack: () -> Unit = {},
    onGrantPermission: (NodeCapabilityRecord) -> Unit = {},
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val senses = remember(state.capabilities) { state.capabilities.filterNot { it.capabilityId in HANDS_CAPABILITIES } }
    val hands = remember(state.capabilities) { state.capabilities.filter { it.capabilityId in HANDS_CAPABILITIES } }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        VisibleUseBanner(state.visibleUse)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 8.dp, vertical = 6.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                IconButton(onClick = onBack, modifier = Modifier.size(48.dp)) {
                    Icon(AuraIcons.ChevronLeft, contentDescription = "Back", tint = c.ink, modifier = Modifier.size(22.dp))
                }
                Text("Device Capabilities", style = MaterialTheme.typography.titleMedium, color = c.ink)
            }
            HubActionButton(
                label = "Activity Log",
                onClick = onOpenActivityLog,
            )
        }
        HorizontalDivider(color = c.hairline)

        if (!state.errorMessage.isNullOrBlank()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 8.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.warnBg)
                    .border(1.dp, c.warn.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Md))
                    .padding(12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.warn, modifier = Modifier.size(16.dp))
                Text(state.errorMessage, style = MaterialTheme.typography.bodySmall, color = c.ink)
            }
        }

        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (senses.isNotEmpty()) {
                item(key = "hdr_senses") {
                    Text(
                        text = "SENSES",
                        style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink3,
                    )
                }
                items(senses, key = { it.capabilityId }) { cap ->
                    CapabilityCard(
                        cap = cap,
                        onToggle = { enabled -> onToggleCapability(cap, enabled) },
                        onSelectPolicy = { pol -> onSelectPolicy(cap, pol) },
                        onGrantPermission = { onGrantPermission(cap) },
                    )
                }
            }
            if (hands.isNotEmpty()) {
                item(key = "hdr_hands") {
                    Text(
                        text = "HANDS",
                        style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink3,
                        modifier = Modifier.padding(top = 6.dp),
                    )
                }
                items(hands, key = { it.capabilityId }) { cap ->
                    CapabilityCard(
                        cap = cap,
                        onToggle = { enabled -> onToggleCapability(cap, enabled) },
                        onSelectPolicy = { pol -> onSelectPolicy(cap, pol) },
                        onGrantPermission = { onGrantPermission(cap) },
                    )
                }
            }
        }
    }
}

@Composable
private fun CapabilityCard(
    cap: NodeCapabilityRecord,
    onToggle: (Boolean) -> Unit,
    onSelectPolicy: (String) -> Unit,
    onGrantPermission: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val policyLocked = cap.capabilityId == "messages.send"
    val permGranted = cap.osPermission.equals("granted", ignoreCase = true)
    val permLabel = when (cap.osPermission.lowercase()) {
        "granted" -> "Granted"
        "denied", "revoked" -> "Denied"
        "restricted" -> "Unavailable"
        else -> "Needs Setup"
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(
                1.dp,
                if (cap.manifestDrift) c.warn.copy(alpha = 0.6f) else c.hairline,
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
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text(
                    text = formatCapabilityTitle(cap.capabilityId),
                    style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink,
                )
                Text(
                    text = cap.capabilityId,
                    fontFamily = mono,
                    fontSize = 11.sp,
                    color = c.ink3,
                )
            }
            StatusChip(
                text = permLabel,
                fg = if (permGranted) c.ok else if (cap.osSupported) c.warn else c.ink3,
                bg = if (permGranted) c.surface2 else if (cap.osSupported) c.warnBg else c.surface2,
            )
            Box(modifier = Modifier.size(8.dp))
            Switch(
                checked = cap.ownerEnabled,
                enabled = cap.osSupported,
                onCheckedChange = onToggle,
            )
        }

        if (cap.osSupported && !permGranted) {
            HubActionButton(
                label = "Grant Permission",
                primary = true,
                onClick = onGrantPermission,
                modifier = Modifier.fillMaxWidth(),
            )
        }

        val policies = if (policyLocked) listOf("ask_each_time") else listOf("ask_each_time", "while_in_use", "allowed")
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            for (pol in policies) {
                val selected = cap.policy == pol
                val label = when (pol) {
                    "ask_each_time" -> "Ask each time"
                    "while_in_use" -> "While in use"
                    else -> "Allowed"
                }
                Row(
                    modifier = Modifier
                        .weight(1f)
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(if (selected) c.primaryBg else c.surface2)
                        .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .clickable(enabled = !policyLocked || pol == "ask_each_time", role = Role.RadioButton) {
                            onSelectPolicy(pol)
                        }
                        .padding(horizontal = 8.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.Center,
                ) {
                    if (policyLocked) {
                        Icon(
                            AuraIcons.Shield,
                            contentDescription = "Locked policy",
                            tint = if (selected) c.primaryFg else c.ink2,
                            modifier = Modifier.size(14.dp),
                        )
                        Box(modifier = Modifier.size(4.dp))
                    }
                    Text(
                        text = label,
                        style = MaterialTheme.typography.labelSmall.copy(
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                        ),
                        color = if (selected) c.primaryFg else c.ink2,
                        maxLines = 1,
                    )
                }
            }
        }
    }
}

@Composable
fun DeviceActivityLogScreen(
    entries: List<NodeUsageLogEntry>,
    onBack: () -> Unit = {},
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var statusFilter by remember { mutableStateOf("all") }
    val filtered = remember(entries, statusFilter) {
        if (statusFilter == "all") entries else entries.filter { it.status.equals(statusFilter, ignoreCase = true) }
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 8.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            IconButton(onClick = onBack, modifier = Modifier.size(48.dp)) {
                Icon(AuraIcons.ChevronLeft, contentDescription = "Back", tint = c.ink, modifier = Modifier.size(22.dp))
            }
            Text("Device Activity Log", style = MaterialTheme.typography.titleMedium, color = c.ink)
        }
        HorizontalDivider(color = c.hairline)

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState())
                .padding(horizontal = 16.dp, vertical = 8.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            for (st in listOf("all", "succeeded", "denied", "failed")) {
                FilterChipButton(
                    label = st.replaceFirstChar { it.uppercase() },
                    selected = statusFilter == st,
                    onClick = { statusFilter = st },
                )
            }
        }

        if (filtered.isEmpty()) {
            HubEmptyState(
                title = "No device activity yet",
                subtitle = "Hardware capability executions and denials on this device appear here.",
            )
        } else {
            LazyColumn(
                modifier = Modifier.fillMaxSize(),
                contentPadding = PaddingValues(16.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                items(filtered, key = { it.id }) { entry ->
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
                            Text(
                                text = "${formatCapabilityTitle(entry.capabilityId)} · ${entry.action}",
                                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                                color = c.ink,
                                modifier = Modifier.weight(1f),
                            )
                            StatusChip(
                                text = entry.status,
                                fg = when (entry.status) {
                                    "succeeded" -> c.ok
                                    "denied", "failed" -> c.danger
                                    else -> c.warn
                                },
                                bg = c.surface2,
                            )
                        }
                        Text(
                            text = entry.requestedAt,
                            fontFamily = mono,
                            fontSize = 11.sp,
                            color = c.ink3,
                        )
                        if (entry.summaryRedacted.isNotBlank()) {
                            Text(
                                text = entry.summaryRedacted,
                                style = MaterialTheme.typography.bodySmall,
                                color = c.ink2,
                            )
                        }
                    }
                }
            }
        }
    }
}

private fun formatCapabilityTitle(id: String): String = when (id) {
    "camera.capture" -> "Camera"
    "screen.snapshot" -> "Screen Snapshot"
    "location.current" -> "Location"
    "location.places" -> "Location Places"
    "notifications.relay" -> "Notifications Relay"
    "contacts.search" -> "Contacts"
    "calendar.read" -> "Calendar Read"
    "calendar.write" -> "Calendar Write"
    "messages.search" -> "Messages Read"
    "messages.send" -> "Send Messages"
    "calls.search" -> "Call Log"
    "health.summary" -> "Health Summary"
    "commands.device" -> "Device Commands"
    else -> id
}
