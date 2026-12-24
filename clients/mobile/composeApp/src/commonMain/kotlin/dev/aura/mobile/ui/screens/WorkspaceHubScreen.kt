package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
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
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors

const val HUB_SCREEN_TITLE: String = "Hub"
const val OPERATIONS_MODULE_LABEL: String = "Operations"

enum class WorkspaceModuleId {
    LIVE_AGENTS,
    PLUGINS_HUB,
    LIVE_CANVAS,
    OPERATIONS_HUB,
    ACTIVE_NODES,
    ASTRAL_REMOTE,
    SMART_HOME,
    HEALTH_EVOLUTION,
}

@Immutable
data class WorkspaceHubState(
    val showLiveAgents: Boolean = true,
    val liveAgentsCount: Int = 0,
    val liveAgentsAlert: Boolean = false,
    val liveAgentsStatusLabel: String? = null,
    val showPluginsHub: Boolean = true,
    val installedPluginsCount: Int = 0,
    val showLiveCanvas: Boolean = false,
    val canvasPanelCount: Int = 0,
    val showOperationsHub: Boolean = true,
    val pendingHandoffsCount: Int = 0,
    val showActiveNodes: Boolean = true,
    val onlineNodesCount: Int = 0,
    val totalNodesCount: Int = 0,
    val haltedNodesCount: Int = 0,
    val showAstralRemote: Boolean = false,
    val astralActiveSessionsCount: Int = 0,
    val astralReadyNodesCount: Int = 0,
    val showSmartHome: Boolean = false,
    val showHealthEvolution: Boolean = false,
    val openApprovalsCount: Int = 0,
)

@Immutable
data class WorkspaceHubItem(
    val id: WorkspaceModuleId,
    val title: String,
    val subtitle: String,
    val badgeCount: Int = 0,
    val isAlert: Boolean = false,
)

fun workspaceAttentionCount(state: WorkspaceHubState): Int {
    var total = 0
    if (state.showLiveAgents) total += state.liveAgentsCount.coerceAtLeast(0)
    if (state.showLiveCanvas) total += state.canvasPanelCount.coerceAtLeast(0)
    if (state.showOperationsHub) total += state.pendingHandoffsCount.coerceAtLeast(0)
    if (state.showActiveNodes) total += state.haltedNodesCount.coerceAtLeast(0)
    return total
}

fun buildWorkspaceHubItems(state: WorkspaceHubState): List<WorkspaceHubItem> = buildList {
    if (state.showLiveAgents) {
        val subtitle = state.liveAgentsStatusLabel?.takeIf { it.isNotBlank() }
            ?: if (state.liveAgentsCount > 0) {
                "${state.liveAgentsCount} active"
            } else {
                "Command runs & specialists"
            }
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.LIVE_AGENTS,
                title = "Live Agents",
                subtitle = subtitle,
                badgeCount = state.liveAgentsCount,
                isAlert = state.liveAgentsAlert,
            ),
        )
    }
    if (state.showPluginsHub) {
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.PLUGINS_HUB,
                title = "Plugins",
                subtitle = if (state.installedPluginsCount > 0) {
                    "${state.installedPluginsCount} installed"
                } else {
                    "Connectors, MCP & Skills"
                },
                badgeCount = state.installedPluginsCount,
            ),
        )
    }
    if (state.showLiveCanvas) {
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.LIVE_CANVAS,
                title = "Canvas",
                subtitle = if (state.canvasPanelCount > 0) {
                    "${state.canvasPanelCount} panel${if (state.canvasPanelCount == 1) "" else "s"}"
                } else {
                    "Interactive views"
                },
                badgeCount = state.canvasPanelCount,
            ),
        )
    }
    if (state.showOperationsHub) {
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.OPERATIONS_HUB,
                title = OPERATIONS_MODULE_LABEL,
                subtitle = if (state.pendingHandoffsCount > 0) {
                    "${state.pendingHandoffsCount} pending"
                } else {
                    "Handoffs & workflows"
                },
                badgeCount = state.pendingHandoffsCount,
                isAlert = state.pendingHandoffsCount > 0,
            ),
        )
    }
    if (state.showActiveNodes) {
        val subtitle = when {
            state.haltedNodesCount > 0 -> "${state.haltedNodesCount} halted · ${state.onlineNodesCount} online"
            state.totalNodesCount > 0 -> "${state.onlineNodesCount}/${state.totalNodesCount} online"
            else -> "Remote targets & nodes"
        }
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.ACTIVE_NODES,
                title = "Active Nodes",
                subtitle = subtitle,
                badgeCount = if (state.haltedNodesCount > 0) state.haltedNodesCount else state.onlineNodesCount,
                isAlert = state.haltedNodesCount > 0,
            ),
        )
    }
    if (state.showAstralRemote) {
        val subtitle = when {
            state.astralActiveSessionsCount > 0 -> "${state.astralActiveSessionsCount} live"
            state.astralReadyNodesCount > 0 -> "${state.astralReadyNodesCount} ready"
            else -> "Remote desktop co-pilot"
        }
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.ASTRAL_REMOTE,
                title = ASTRAL_REMOTE_TITLE,
                subtitle = subtitle,
                badgeCount = state.astralActiveSessionsCount,
                isAlert = false,
            ),
        )
    }
    if (state.showSmartHome) {
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.SMART_HOME,
                title = "Smart Home",
                subtitle = "Rooms, climate & scenes",
            ),
        )
    }
    if (state.showHealthEvolution) {
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.HEALTH_EVOLUTION,
                title = "Health & Evolution",
                subtitle = "Autonomy & limitations",
            ),
        )
    }
}

private fun WorkspaceModuleId.icon(): ImageVector = when (this) {
    WorkspaceModuleId.LIVE_AGENTS -> AuraIcons.Activity
    WorkspaceModuleId.PLUGINS_HUB -> AuraIcons.Sparkles
    WorkspaceModuleId.LIVE_CANVAS -> AuraIcons.Layers
    WorkspaceModuleId.OPERATIONS_HUB -> AuraIcons.Terminal
    WorkspaceModuleId.ACTIVE_NODES -> AuraIcons.Flash
    WorkspaceModuleId.ASTRAL_REMOTE -> AuraIcons.ScreenShare
    WorkspaceModuleId.SMART_HOME -> AuraIcons.Sparkles
    WorkspaceModuleId.HEALTH_EVOLUTION -> AuraIcons.Gauge
}

@Composable
fun WorkspaceHubScreen(
    state: WorkspaceHubState,
    onBack: () -> Unit,
    onOpenApprovals: () -> Unit,
    onSelectModule: (WorkspaceModuleId) -> Unit,
    onOpenLinkWebSession: () -> Unit = {},
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val items = buildWorkspaceHubItems(state)
    val rows = items.chunked(2)

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(c.bg)
            .navigationBarsPadding(),
    ) {
        AuraTopBar(
            title = HUB_SCREEN_TITLE,
            subtitle = "${items.size} active modules",
            onNavigateBack = onBack,
            actions = {
                AuraIconAction(
                    icon = AuraIcons.QrCode,
                    contentDescription = "Link Web Session",
                    onClick = onOpenLinkWebSession,
                )
            },
        )

        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(AuraSpacing.Lg),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            if (state.openApprovalsCount > 0) {
                item(key = "approvals_banner") {
                    WorkspaceApprovalsBanner(
                        pendingCount = state.openApprovalsCount,
                        onClick = onOpenApprovals,
                    )
                }
            }

            if (rows.isEmpty()) {
                item(key = "empty") {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(vertical = AuraSpacing.Xxl),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            text = "No hub modules enabled for this server.",
                            style = MaterialTheme.typography.bodyMedium,
                            color = c.ink3,
                        )
                    }
                }
            } else {
                items(rows.size, key = { index -> rows[index].first().id.name }) { rowIndex ->
                    val pair = rows[rowIndex]
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
                    ) {
                        WorkspaceModuleCard(
                            item = pair[0],
                            onClick = { onSelectModule(pair[0].id) },
                            modifier = Modifier.weight(1f),
                        )
                        if (pair.size > 1) {
                            WorkspaceModuleCard(
                                item = pair[1],
                                onClick = { onSelectModule(pair[1].id) },
                                modifier = Modifier.weight(1f),
                            )
                        } else {
                            Spacer(Modifier.weight(1f))
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun WorkspaceApprovalsBanner(
    pendingCount: Int,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.warnBg)
            .border(1.dp, c.warn.copy(alpha = 0.35f), shape)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Md),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Box(
            modifier = Modifier
                .size(34.dp)
                .clip(RoundedCornerShape(AuraRadius.Sm))
                .background(c.warn.copy(alpha = 0.16f)),
            contentAlignment = Alignment.Center,
        ) {
            Icon(
                imageVector = AuraIcons.Shield,
                contentDescription = null,
                tint = c.warn,
                modifier = Modifier.size(AuraIconSize.Md),
            )
        }
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = "Approvals & Inbox",
                style = MaterialTheme.typography.titleSmall,
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = "$pendingCount pending review",
                style = MaterialTheme.typography.bodySmall,
                color = c.warn,
                maxLines = 1,
            )
        }
        Icon(
            imageVector = AuraIcons.ChevronRight,
            contentDescription = null,
            tint = c.ink3,
            modifier = Modifier.size(AuraIconSize.Sm),
        )
    }
}

@Composable
private fun WorkspaceModuleCard(
    item: WorkspaceHubItem,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    val badgeBg: Color = if (item.isAlert) c.warnBg else c.surface2
    val badgeFg: Color = if (item.isAlert) c.warn else c.ok

    Column(
        modifier = modifier
            .heightIn(min = 112.dp)
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Box(
                modifier = Modifier
                    .size(34.dp)
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.surface2),
                contentAlignment = Alignment.Center,
            ) {
                Icon(
                    imageVector = item.id.icon(),
                    contentDescription = null,
                    tint = c.ink,
                    modifier = Modifier.size(AuraIconSize.Md),
                )
            }
            if (item.badgeCount > 0) {
                Box(
                    modifier = Modifier
                        .clip(CircleShape)
                        .background(badgeBg)
                        .padding(horizontal = 8.dp, vertical = 2.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = if (item.badgeCount > 99) "99+" else item.badgeCount.toString(),
                        style = MaterialTheme.typography.labelSmall,
                        fontWeight = FontWeight.SemiBold,
                        color = badgeFg,
                    )
                }
            }
        }
        Spacer(Modifier.height(AuraSpacing.Md))
        Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(
                text = item.title,
                style = MaterialTheme.typography.titleSmall,
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = item.subtitle,
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}
