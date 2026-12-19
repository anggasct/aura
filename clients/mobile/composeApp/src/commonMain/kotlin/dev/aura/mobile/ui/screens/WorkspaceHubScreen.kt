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
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors

enum class WorkspaceModuleId {
    LIVE_AGENTS,
    OPERATIONS_HUB,
    LIVE_CANVAS,
    INTEGRATIONS,
    REVIEWER_SAFETY,
    HEALTH_EVOLUTION,
    SMART_HOME,
    FIDUCIARY_CENTER,
    AMBIENT_FLEET,
    PRIVACY_EDGE,
    MESH_SYNC,
}

data class WorkspaceHubState(
    val showLiveAgents: Boolean = true,
    val liveAgentsCount: Int = 0,
    val showOperationsHub: Boolean = true,
    val pendingHandoffsCount: Int = 0,
    val showLiveCanvas: Boolean = false,
    val canvasPanelCount: Int = 0,
    val showIntegrations: Boolean = true,
    val showReviewerSafety: Boolean = true,
    val reviewerAlertCount: Int = 0,
    val showHealthEvolution: Boolean = true,
    val showSmartHome: Boolean = false,
    val showFiduciaryCenter: Boolean = false,
    val fiduciaryAlertCount: Int = 0,
    val showAmbientFleet: Boolean = false,
    val ambientNodeCount: Int = 0,
    val showPrivacyEdge: Boolean = false,
    val showMeshSync: Boolean = false,
    val meshAlertCount: Int = 0,
    val openApprovalsCount: Int = 0,
)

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
    if (state.showOperationsHub) total += state.pendingHandoffsCount.coerceAtLeast(0)
    if (state.showLiveCanvas) total += state.canvasPanelCount.coerceAtLeast(0)
    if (state.showReviewerSafety) total += state.reviewerAlertCount.coerceAtLeast(0)
    if (state.showFiduciaryCenter) total += state.fiduciaryAlertCount.coerceAtLeast(0)
    if (state.showMeshSync) total += state.meshAlertCount.coerceAtLeast(0)
    return total
}

fun buildWorkspaceHubItems(state: WorkspaceHubState): List<WorkspaceHubItem> = buildList {
    if (state.showLiveAgents) {
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.LIVE_AGENTS,
                title = "Live Agents",
                subtitle = if (state.liveAgentsCount > 0) {
                    "${state.liveAgentsCount} active"
                } else {
                    "Runs & live vision"
                },
                badgeCount = state.liveAgentsCount,
            ),
        )
    }
    if (state.showOperationsHub) {
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.OPERATIONS_HUB,
                title = "Operations Hub",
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
    if (state.showLiveCanvas) {
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.LIVE_CANVAS,
                title = "Live Canvas",
                subtitle = if (state.canvasPanelCount > 0) {
                    "${state.canvasPanelCount} panel${if (state.canvasPanelCount == 1) "" else "s"}"
                } else {
                    "Interactive views"
                },
                badgeCount = state.canvasPanelCount,
            ),
        )
    }
    if (state.showIntegrations) {
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.INTEGRATIONS,
                title = "Integrations",
                subtitle = "MCP, peers & channels",
            ),
        )
    }
    if (state.showReviewerSafety) {
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.REVIEWER_SAFETY,
                title = "Reviewer & Safety",
                subtitle = "Rules, guardrails & budget",
                badgeCount = state.reviewerAlertCount,
                isAlert = state.reviewerAlertCount > 0,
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
    if (state.showSmartHome) {
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.SMART_HOME,
                title = "Smart Home",
                subtitle = "Rooms, climate & scenes",
            ),
        )
    }
    if (state.showFiduciaryCenter) {
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.FIDUCIARY_CENTER,
                title = "Fiduciary & Delegation",
                subtitle = "Kill-switch, trust & receipts",
                badgeCount = state.fiduciaryAlertCount,
                isAlert = state.fiduciaryAlertCount > 0,
            ),
        )
    }
    if (state.showAmbientFleet) {
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.AMBIENT_FLEET,
                title = "Ambient Fleet",
                subtitle = if (state.ambientNodeCount > 0) "${state.ambientNodeCount} nodes" else "Devices & spatial bus",
                badgeCount = state.ambientNodeCount,
            ),
        )
    }
    if (state.showPrivacyEdge) {
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.PRIVACY_EDGE,
                title = "Privacy & Edge AI",
                subtitle = "PII scrub & on-device SLM",
            ),
        )
    }
    if (state.showMeshSync) {
        add(
            WorkspaceHubItem(
                id = WorkspaceModuleId.MESH_SYNC,
                title = "Mesh & Sync",
                subtitle = "E2EE peers & blind relay",
                badgeCount = state.meshAlertCount,
                isAlert = state.meshAlertCount > 0,
            ),
        )
    }
}

private fun WorkspaceModuleId.icon(): ImageVector = when (this) {
    WorkspaceModuleId.LIVE_AGENTS -> AuraIcons.Activity
    WorkspaceModuleId.OPERATIONS_HUB -> AuraIcons.Terminal
    WorkspaceModuleId.LIVE_CANVAS -> AuraIcons.Layers
    WorkspaceModuleId.INTEGRATIONS -> AuraIcons.Plug
    WorkspaceModuleId.REVIEWER_SAFETY -> AuraIcons.Shield
    WorkspaceModuleId.HEALTH_EVOLUTION -> AuraIcons.Gauge
    WorkspaceModuleId.SMART_HOME -> AuraIcons.Sparkles
    WorkspaceModuleId.FIDUCIARY_CENTER -> AuraIcons.Lock
    WorkspaceModuleId.AMBIENT_FLEET -> AuraIcons.Activity
    WorkspaceModuleId.PRIVACY_EDGE -> AuraIcons.Shield
    WorkspaceModuleId.MESH_SYNC -> AuraIcons.GitBranch
}

@Composable
fun WorkspaceHubScreen(
    state: WorkspaceHubState,
    onBack: () -> Unit,
    onOpenApprovals: () -> Unit,
    onSelectModule: (WorkspaceModuleId) -> Unit,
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
            title = "Workspace",
            subtitle = "${items.size} modules",
            onNavigateBack = onBack,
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
                            text = "No workspace modules enabled for this server.",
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
