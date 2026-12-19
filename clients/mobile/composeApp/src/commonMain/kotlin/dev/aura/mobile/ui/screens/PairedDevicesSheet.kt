package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.PairedDeviceItem
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.PairedDevicesState
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

private val ALL_DEVICE_CAPABILITIES = listOf("chat", "approvals", "notifications", "voice", "canvas", "nodes")

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun PairedDevicesSheet(
    state: PairedDevicesState,
    currentDeviceId: String?,
    onDismiss: () -> Unit,
    onRefresh: () -> Unit,
    onRename: (deviceId: String, newName: String) -> Unit,
    onRevoke: (deviceId: String) -> Unit,
    onGrantCapabilities: (deviceId: String, capabilitiesCsv: String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var renamingDevice by remember { mutableStateOf<PairedDeviceItem?>(null) }
    var renameDraft by remember { mutableStateOf("") }
    var revokingDevice by remember { mutableStateOf<PairedDeviceItem?>(null) }
    var grantingDevice by remember { mutableStateOf<PairedDeviceItem?>(null) }
    var selectedCaps by remember { mutableStateOf<Set<String>>(emptySet()) }

    Column(modifier = Modifier.fillMaxWidth()) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 20.dp, end = 8.dp, top = 4.dp, bottom = 6.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("Paired Devices", style = MaterialTheme.typography.titleMedium, color = c.ink)
            Row {
                IconButton(onClick = onRefresh, modifier = Modifier.size(48.dp)) {
                    Icon(AuraIcons.Retry, contentDescription = "Refresh", tint = c.ink2, modifier = Modifier.size(18.dp))
                }
                IconButton(onClick = onDismiss, modifier = Modifier.size(48.dp)) {
                    Icon(AuraIcons.Close, contentDescription = "Close", tint = c.ink2, modifier = Modifier.size(18.dp))
                }
            }
        }
        HorizontalDivider(color = c.hairline)

        if (!state.error.isNullOrBlank()) {
            Text(
                text = state.error,
                style = MaterialTheme.typography.bodySmall,
                color = c.danger,
                modifier = Modifier.padding(horizontal = 20.dp, vertical = 10.dp),
            )
        }

        if (state.loading) {
            HubLoadingSkeleton()
        } else if (state.devices.isEmpty()) {
            HubEmptyState(
                title = "No paired devices",
                subtitle = "Devices paired with this Aura host will appear here.",
            )
        } else {
            LazyColumn(
                contentPadding = PaddingValues(16.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                items(state.devices, key = { it.id }) { dev ->
                    val isCurrent = currentDeviceId != null && dev.id == currentDeviceId
                    val busy = state.busyDeviceId == dev.id
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Lg))
                            .background(c.surface)
                            .border(
                                1.dp,
                                if (isCurrent) c.primaryBg.copy(alpha = 0.4f) else c.hairline,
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
                                Text(
                                    text = dev.name.ifBlank { dev.id },
                                    style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                                    color = c.ink,
                                )
                                Text(
                                    text = "${dev.platform.ifBlank { "device" }} · ${dev.id}",
                                    fontFamily = mono,
                                    fontSize = 11.sp,
                                    color = c.ink3,
                                )
                            }
                            StatusChip(
                                text = if (isCurrent) "This Device" else dev.status,
                                fg = if (isCurrent) c.primaryFg else if (dev.status == "active") c.ok else c.danger,
                                bg = if (isCurrent) c.primaryBg else c.surface2,
                            )
                        }
                        if (dev.capabilities.isNotEmpty()) {
                            FlowRow(
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                                verticalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                for (cap in dev.capabilities) {
                                    StatusChip(text = cap, fg = c.ink2, bg = c.surface2)
                                }
                            }
                        }
                        if (dev.lastSeenAt.isNotBlank()) {
                            Text(
                                text = "Last active: ${dev.lastSeenAt}",
                                fontFamily = mono,
                                fontSize = 11.sp,
                                color = c.ink3,
                            )
                        }
                        if (dev.status == "active") {
                            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                HubActionButton(
                                    label = "Rename",
                                    enabled = !busy,
                                    onClick = {
                                        renamingDevice = dev
                                        renameDraft = dev.name
                                    },
                                    modifier = Modifier.weight(1f),
                                )
                                HubActionButton(
                                    label = "Grant",
                                    enabled = !busy,
                                    onClick = {
                                        grantingDevice = dev
                                        selectedCaps = dev.capabilities.toSet()
                                    },
                                    modifier = Modifier.weight(1f),
                                )
                                HubActionButton(
                                    label = "Revoke",
                                    destructive = true,
                                    enabled = !busy,
                                    onClick = { revokingDevice = dev },
                                    modifier = Modifier.weight(1f),
                                )
                            }
                        }
                    }
                }
            }
        }
    }

    renamingDevice?.let { dev ->
        AlertDialog(
            onDismissRequest = { renamingDevice = null },
            title = { Text("Rename Device") },
            text = {
                OutlinedTextField(
                    value = renameDraft,
                    onValueChange = { renameDraft = it.take(80) },
                    label = { Text("Device name") },
                    singleLine = true,
                )
            },
            confirmButton = {
                TextButton(
                    onClick = {
                        val trimmed = renameDraft.trim()
                        if (trimmed.isNotEmpty()) {
                            onRename(dev.id, trimmed)
                        }
                        renamingDevice = null
                    },
                ) { Text("Save") }
            },
            dismissButton = {
                TextButton(onClick = { renamingDevice = null }) { Text("Cancel") }
            },
        )
    }

    revokingDevice?.let { dev ->
        val isCurrent = currentDeviceId != null && dev.id == currentDeviceId
        AlertDialog(
            onDismissRequest = { revokingDevice = null },
            title = { Text(if (isCurrent) "Revoke This Device?" else "Revoke ${dev.name.ifBlank { dev.id }}?") },
            text = {
                Text(
                    if (isCurrent) {
                        "Revoking this device immediately wipes local credentials and signs you out."
                    } else {
                        "This terminates active sessions for ${dev.name.ifBlank { dev.id }} immediately."
                    },
                )
            },
            confirmButton = {
                TextButton(
                    onClick = {
                        onRevoke(dev.id)
                        revokingDevice = null
                    },
                ) { Text("Revoke", color = c.danger) }
            },
            dismissButton = {
                TextButton(onClick = { revokingDevice = null }) { Text("Cancel") }
            },
        )
    }

    grantingDevice?.let { dev ->
        AlertDialog(
            onDismissRequest = { grantingDevice = null },
            title = { Text("Grant Capabilities") },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text("Select capabilities to grant for ${dev.name.ifBlank { dev.id }}:")
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        for (cap in ALL_DEVICE_CAPABILITIES) {
                            val active = cap in selectedCaps
                            FilterChipButton(
                                label = cap,
                                selected = active,
                                onClick = {
                                    selectedCaps = if (active) selectedCaps - cap else selectedCaps + cap
                                },
                            )
                        }
                    }
                }
            },
            confirmButton = {
                TextButton(
                    onClick = {
                        val csv = selectedCaps.sorted().joinToString(",")
                        if (csv.isNotEmpty()) {
                            onGrantCapabilities(dev.id, csv)
                        }
                        grantingDevice = null
                    },
                ) { Text("Request Grant") }
            },
            dismissButton = {
                TextButton(onClick = { grantingDevice = null }) { Text("Cancel") }
            },
        )
    }
}
