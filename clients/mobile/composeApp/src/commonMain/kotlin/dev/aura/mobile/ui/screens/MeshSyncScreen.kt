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
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.mesh.MeshTransportMode
import dev.aura.mobile.protocol.MeshPeerItem
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.MeshSyncState
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

data class MeshPeerActionPolicy(
    val canApprove: Boolean,
    val canFailover: Boolean,
    val canRevoke: Boolean,
    val isRevoked: Boolean,
)

fun meshPeerAllowedActions(peer: MeshPeerItem, isLeader: Boolean): MeshPeerActionPolicy {
    val normalizedStatus = peer.status.lowercase()
    val isRevoked = normalizedStatus == "revoked"
    val isPending = normalizedStatus == "pending"
    val isActive = normalizedStatus == "active" || normalizedStatus == "approved"
    return MeshPeerActionPolicy(
        canApprove = isPending,
        canFailover = isActive && peer.role == "standby" && !isLeader,
        canRevoke = !isRevoked && peer.role != "mobile_edge",
        isRevoked = isRevoked,
    )
}

@Composable
fun MeshSyncScreen(
    state: MeshSyncState,
    onBack: () -> Unit,
    onRefresh: () -> Unit,
    onSyncNow: () -> Unit,
    onApprovePeer: (nodeId: String) -> Unit,
    onRevokePeer: (nodeId: String) -> Unit,
    onFailoverLeader: (targetNodeId: String) -> Unit,
    onPairMeshNode: () -> Unit = {},
    onOpenPolicySettings: (() -> Unit)? = null,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val s = state.status

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(c.bg)
            .navigationBarsPadding(),
    ) {
        AuraTopBar(
            title = "Mesh & Sync",
            subtitle = "Role: ${s.localRole.ifBlank { "mobile_edge" }} · Epoch ${s.keyEpoch}",
            onNavigateBack = onBack,
            actions = {
                onOpenPolicySettings?.let { openPolicy ->
                    AuraIconAction(
                        icon = AuraIcons.Sliders,
                        contentDescription = "Mesh & Sync Settings",
                        onClick = openPolicy,
                    )
                }
                AuraIconAction(
                    icon = AuraIcons.Retry,
                    contentDescription = "Refresh",
                    onClick = onRefresh,
                )
            },
        )

        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(AuraSpacing.Lg),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            if (!state.error.isNullOrBlank()) {
                item(key = "mesh_error") {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Lg))
                            .background(c.dangerBg)
                            .border(1.dp, c.danger.copy(alpha = 0.5f), RoundedCornerShape(AuraRadius.Lg))
                            .padding(AuraSpacing.Md),
                    ) {
                        Text(
                            text = state.error,
                            style = MaterialTheme.typography.bodySmall,
                            color = c.danger,
                        )
                    }
                }
            }

            if (state.withholdingAlert) {
                item(key = "withholding_warn") {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Lg))
                            .background(c.warnBg)
                            .border(1.dp, c.warn.copy(alpha = 0.5f), RoundedCornerShape(AuraRadius.Lg))
                            .padding(AuraSpacing.Md),
                    ) {
                        Text(
                            text = "Relay withholding suspected: persistent causal sequence gap detected. Verify peer connectivity or rotate relay.",
                            style = MaterialTheme.typography.bodySmall,
                            color = c.warn,
                        )
                    }
                }
            }

            item(key = "mesh_status_card") {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Lg))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                        .padding(AuraSpacing.Lg),
                    verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
                ) {
                    Text("E2EE Mesh Topology", style = MaterialTheme.typography.titleSmall, color = c.ink)
                    Text(
                        text = "Leader: ${s.leaderNodeId.ifBlank { "none" }} · Fencing #${s.fencingEpoch}",
                        style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                        color = c.ink2,
                    )
                    Text(
                        text = "Key epoch: ${s.keyEpoch} · Suite: ${s.cryptoSuite.ifBlank { "x25519-hkdf-sha256-aes256gcm" }}",
                        style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                        color = c.ink3,
                    )
                    Text(
                        text = "Transport: ${
                            when (state.transportMode) {
                                MeshTransportMode.DIRECT_WS -> "Direct WebSocket"
                                MeshTransportMode.BLIND_RELAY_STANDBY -> "Synced via Blind Relay · Standby"
                                MeshTransportMode.OFFLINE -> "Offline"
                            }
                        } · Lag: ${s.syncLagEntries}",
                        style = MaterialTheme.typography.bodySmall,
                        color = if (state.transportMode == MeshTransportMode.BLIND_RELAY_STANDBY) c.warn else c.ink2,
                    )
                    Text(
                        text = "Blind relay: ${
                            when {
                                !s.enabled -> "Disabled"
                                s.relayReachable -> "Reachable"
                                s.relayConfigured -> "Configured"
                                else -> "Not configured"
                            }
                        }",
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink3,
                    )
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                    ) {
                        AuraActionButton(
                            label = if (state.syncing) "Syncing…" else "Sync Now",
                            onClick = onSyncNow,
                            variant = AuraButtonVariant.Secondary,
                            fullWidth = true,
                            enabled = !state.syncing,
                            leadingIcon = AuraIcons.Retry,
                            modifier = Modifier.weight(1f),
                        )
                        AuraActionButton(
                            label = "Pair Mesh Node",
                            onClick = onPairMeshNode,
                            variant = AuraButtonVariant.Primary,
                            fullWidth = true,
                            leadingIcon = AuraIcons.Plus,
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
            }

            item(key = "peers_hdr") {
                Text("Mesh Peers (${s.peers.size})", style = MaterialTheme.typography.titleSmall, color = c.ink)
            }
            if (s.peers.isEmpty()) {
                item(key = "peers_empty") {
                    Text("No mesh peers enrolled yet.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
                }
            } else {
                items(s.peers, key = { it.nodeId }) { peer ->
                    MeshPeerCard(
                        peer = peer,
                        isLeader = peer.nodeId == s.leaderNodeId,
                        onApprove = { onApprovePeer(peer.nodeId) },
                        onRevoke = { onRevokePeer(peer.nodeId) },
                        onFailover = { onFailoverLeader(peer.nodeId) },
                    )
                }
            }
        }
    }
}

@Composable
private fun MeshPeerCard(
    peer: MeshPeerItem,
    isLeader: Boolean,
    onApprove: () -> Unit,
    onRevoke: () -> Unit,
    onFailover: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val actions = meshPeerAllowedActions(peer, isLeader)
    val badgeText = when {
        actions.isRevoked -> "Revoked"
        isLeader -> "Leader"
        actions.canApprove -> "Pending"
        else -> peer.status.replaceFirstChar { it.uppercase() }
    }
    val badgeBg = when {
        actions.isRevoked -> c.dangerBg
        isLeader -> c.ok.copy(alpha = 0.14f)
        actions.canApprove -> c.warnBg
        else -> c.surface2
    }
    val badgeColor = when {
        actions.isRevoked -> c.danger
        isLeader -> c.ok
        actions.canApprove -> c.warn
        else -> c.ink2
    }
    val borderColor = when {
        actions.isRevoked -> c.danger.copy(alpha = 0.35f)
        isLeader -> c.ok.copy(alpha = 0.5f)
        else -> c.hairline
    }
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, borderColor, RoundedCornerShape(AuraRadius.Lg))
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = peer.displayName,
                    style = MaterialTheme.typography.titleSmall,
                    color = c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    text = "${peer.role} · ${peer.sigAlg}/${peer.kemAlg} · ${peer.lastSyncAt.ifBlank { "never" }}",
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
        if (actions.isRevoked) {
            Text(
                text = "Revoked · excluded from current key epoch",
                style = MaterialTheme.typography.bodySmall,
                color = c.danger,
            )
        } else {
            Row(horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
                if (actions.canApprove) {
                    AuraActionButton(
                        label = "Approve Peer",
                        onClick = onApprove,
                        variant = AuraButtonVariant.Primary,
                        compact = true,
                    )
                }
                if (actions.canFailover) {
                    AuraActionButton(
                        label = "Failover",
                        onClick = onFailover,
                        variant = AuraButtonVariant.Secondary,
                        compact = true,
                    )
                }
                if (actions.canRevoke) {
                    AuraActionButton(
                        label = "Revoke & Rotate",
                        onClick = onRevoke,
                        variant = AuraButtonVariant.Destructive,
                        compact = true,
                    )
                }
            }
        }
    }
}
