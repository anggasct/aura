package dev.aura.mobile.ui.screens

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.Card
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import dev.aura.mobile.node.DeviceCapabilitiesUiState
import dev.aura.mobile.node.VisibleUseState
import dev.aura.mobile.protocol.NodeCapabilityRecord
import dev.aura.mobile.protocol.NodeUsageLogEntry

@Composable
fun VisibleUseBanner(
    visibleUse: VisibleUseState,
    modifier: Modifier = Modifier,
) {
    if (!visibleUse.active) return
    Surface(
        color = MaterialTheme.colorScheme.tertiaryContainer,
        shape = MaterialTheme.shapes.medium,
        modifier = modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp),
    ) {
        Text(
            text = visibleUse.label,
            style = MaterialTheme.typography.labelLarge,
            color = MaterialTheme.colorScheme.onTertiaryContainer,
            modifier = Modifier.padding(horizontal = 12.dp, vertical = 8.dp),
        )
    }
}

@Composable
fun DeviceCapabilitiesScreen(
    state: DeviceCapabilitiesUiState,
    onToggleCapability: (NodeCapabilityRecord, Boolean) -> Unit,
    onSelectPolicy: (NodeCapabilityRecord, String) -> Unit,
    onOpenActivityLog: () -> Unit,
    modifier: Modifier = Modifier,
) {
    Column(modifier = modifier.fillMaxSize().padding(16.dp)) {
        VisibleUseBanner(state.visibleUse)
        Row(
            modifier = Modifier.fillMaxWidth().padding(bottom = 12.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(text = "Device Capabilities", style = MaterialTheme.typography.headlineSmall)
            TextButton(onClick = onOpenActivityLog) {
                Text("Device Activity Log")
            }
        }
        LazyColumn(verticalArrangement = Arrangement.spacedBy(10.dp)) {
            items(state.capabilities, key = { it.capabilityId }) { cap ->
                CapabilityCard(
                    cap = cap,
                    onToggle = { enabled -> onToggleCapability(cap, enabled) },
                    onSelectPolicy = { pol -> onSelectPolicy(cap, pol) },
                )
            }
        }
    }
}

@Composable
private fun CapabilityCard(
    cap: NodeCapabilityRecord,
    onToggle: (Boolean) -> Unit,
    onSelectPolicy: (String) -> Unit,
) {
    val policyLocked = cap.capabilityId == "messages.send"
    Card(modifier = Modifier.fillMaxWidth()) {
        Column(modifier = Modifier.padding(14.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text(text = cap.capabilityId, style = MaterialTheme.typography.titleMedium)
                    Text(
                        text = "OS Permission: ${cap.osPermission.replaceFirstChar { it.uppercase() }}",
                        style = MaterialTheme.typography.bodySmall,
                    )
                }
                Switch(
                    checked = cap.ownerEnabled,
                    enabled = cap.osSupported,
                    onCheckedChange = onToggle,
                )
            }
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                val policies = if (policyLocked) listOf("ask_each_time") else listOf("ask_each_time", "while_in_use", "allowed")
                for (pol in policies) {
                    TextButton(
                        enabled = !policyLocked || pol == "ask_each_time",
                        onClick = { onSelectPolicy(pol) },
                    ) {
                        val label = when (pol) {
                            "ask_each_time" -> "Ask each time"
                            "while_in_use" -> "While in use"
                            else -> "Allowed"
                        }
                        Text(if (cap.policy == pol) "[$label]" else label)
                    }
                }
            }
        }
    }
}

@Composable
fun DeviceActivityLogScreen(
    entries: List<NodeUsageLogEntry>,
    modifier: Modifier = Modifier,
) {
    Column(modifier = modifier.fillMaxSize().padding(16.dp)) {
        Text(
            text = "Device Activity Log",
            style = MaterialTheme.typography.headlineSmall,
            modifier = Modifier.padding(bottom = 12.dp),
        )
        LazyColumn(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            items(entries, key = { it.id }) { entry ->
                Card(modifier = Modifier.fillMaxWidth()) {
                    Column(modifier = Modifier.padding(12.dp)) {
                        Text(text = "${entry.capabilityId} · ${entry.action}", style = MaterialTheme.typography.titleSmall)
                        Text(text = "Status: ${entry.status} · ${entry.requestedAt}", style = MaterialTheme.typography.bodySmall)
                        if (entry.summaryRedacted.isNotBlank()) {
                            Text(text = entry.summaryRedacted, style = MaterialTheme.typography.bodySmall)
                        }
                    }
                }
            }
        }
    }
}
