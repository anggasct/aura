package dev.aura.mobile.ui.screens

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.ui.components.IndeterminateProgressBar
import dev.aura.mobile.ui.components.currentEpochMillis
import dev.aura.mobile.ui.components.rememberReducedMotionEnabled
import kotlinx.coroutines.flow.distinctUntilChanged
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.displayName
import dev.aura.mobile.ui.state.groupSessionsByDate
import dev.aura.mobile.ui.theme.LocalAuraColors

@OptIn(ExperimentalFoundationApi::class)
@Composable
fun DrawerContent(
    state: AuraUiState,
    onNewSession: () -> Unit,
    onOpenInbox: () -> Unit,
    onOpenLiveAgents: () -> Unit = {},
    onOpenOperationsHub: () -> Unit = {},
    onOpenIntegrations: () -> Unit = {},
    onOpenReviewerSafety: () -> Unit = {},
    onOpenHealthEvolution: () -> Unit = {},
    onOpenSmartHome: () -> Unit = {},
    onOpenCanvas: () -> Unit,
    onOpenPersonaPicker: () -> Unit,
    onSelectSession: (SessionSummary) -> Unit,
    onRenameSession: (SessionSummary) -> Unit,
    onDeleteSession: (SessionSummary) -> Unit = {},
    onOpenSessionActions: (SessionSummary) -> Unit = {},
    onOpenSettings: () -> Unit,
    onLoadMoreSessions: () -> Unit = {},
) {
    val c = LocalAuraColors.current
    val haptics = LocalHapticFeedback.current
    val reducedMotion = rememberReducedMotionEnabled()
    val drawerListState = rememberLazyListState()
    var query by remember { mutableStateOf("") }
    var channelFilter by remember { mutableStateOf("all") }

    val filtered = remember(state.sessions, query, channelFilter) {
        val q = query.trim().lowercase()
        state.sessions.filter { session ->
            val origin = session.origin.ifBlank { "app" }.lowercase()
            val matchesChannel = channelFilter == "all" || origin == channelFilter
            val matchesQuery = q.isEmpty() ||
                session.title.lowercase().contains(q) ||
                session.id.lowercase().contains(q) ||
                session.agentId.lowercase().contains(q) ||
                origin.contains(q)
            matchesChannel && matchesQuery
        }
    }

    val nowMillis = remember(state.sessions) { currentEpochMillis() }
    val groupedSessions = remember(filtered, nowMillis) {
        groupSessionsByDate(filtered, nowMillis)
    }

    LaunchedEffect(drawerListState, state.hasMoreSessions, state.loadingMoreSessions) {
        if (!state.hasMoreSessions) return@LaunchedEffect
        snapshotFlow {
            val info = drawerListState.layoutInfo
            val total = info.totalItemsCount
            val lastVisible = info.visibleItemsInfo.lastOrNull()?.index ?: 0
            total > 0 && lastVisible >= (total - 5).coerceAtLeast(0)
        }
            .distinctUntilChanged()
            .collect { nearBottom ->
                if (nearBottom && state.hasMoreSessions && !state.loadingMoreSessions) {
                    onLoadMoreSessions()
                }
            }
    }

    Column(
        modifier = Modifier
            .fillMaxHeight()
            .width(312.dp)
            .background(c.surface)
            .drawBehind {
                drawLine(
                    color = c.hairlineStrong,
                    start = Offset(size.width, 0f),
                    end = Offset(size.width, size.height),
                    strokeWidth = 1.dp.toPx(),
                )
            }
            .statusBarsPadding()
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(
                text = "Aura",
                style = MaterialTheme.typography.headlineSmall,
                color = c.ink,
            )
            IconButton(
                onClick = {
                    haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                    onNewSession()
                },
                modifier = Modifier.size(48.dp),
            ) {
                Icon(AuraIcons.ComposeNew, contentDescription = "New session", tint = c.ink2, modifier = Modifier.size(20.dp))
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp)
                .clip(RoundedCornerShape(10.dp))
                .background(c.surface2)
                .border(0.75.dp, c.hairlineStrong, RoundedCornerShape(10.dp))
                .padding(horizontal = 12.dp, vertical = 9.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(AuraIcons.Search, contentDescription = null, tint = c.ink3, modifier = Modifier.size(15.dp))
            Box(modifier = Modifier.weight(1f)) {
                if (query.isEmpty()) {
                    Text("Search all channels", style = MaterialTheme.typography.bodyMedium, color = c.ink3)
                }
                BasicTextField(
                    value = query,
                    onValueChange = { query = it },
                    textStyle = MaterialTheme.typography.bodyMedium.copy(color = c.ink),
                    cursorBrush = SolidColor(c.ink),
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
            if (query.isNotEmpty()) {
                Box(
                    modifier = Modifier
                        .size(20.dp)
                        .clip(RoundedCornerShape(99.dp))
                        .background(c.surface2)
                        .clickable { query = "" },
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        AuraIcons.Close,
                        contentDescription = "Clear search",
                        tint = c.ink2,
                        modifier = Modifier.size(11.dp),
                    )
                }
            }
        }

        Spacer(modifier = Modifier.height(10.dp))

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp),
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            val approvalsOpen = state.openApprovalsCount
            DrawerQuickTile(
                icon = AuraIcons.Shield,
                label = "Approvals",
                badgeText = if (approvalsOpen > 0) "$approvalsOpen open" else "Inbox",
                badgeColor = if (approvalsOpen > 0) c.warn else c.ink3,
                highlightBg = approvalsOpen > 0,
                onClick = onOpenInbox,
                modifier = Modifier.weight(1f),
            )
            val agentStatus = state.activity.drawerStatusLabel
            val agentColor = when {
                state.activity.failedRunCount > 0 -> c.danger
                state.activity.waitingCount > 0 -> c.warn
                agentStatus != null -> c.ok
                else -> c.ink3
            }
            DrawerQuickTile(
                icon = AuraIcons.Activity,
                label = "Live Agents",
                badgeText = agentStatus ?: "Idle",
                badgeColor = agentColor,
                highlightBg = state.activity.failedRunCount > 0 || state.activity.waitingCount > 0,
                onClick = onOpenLiveAgents,
                modifier = Modifier.weight(1f),
            )
        }

        Spacer(modifier = Modifier.height(8.dp))

        var workspaceExpanded by remember { mutableStateOf(false) }
        val workspaceBadgeCount = state.operationsBadgeCount + state.canvasPanels.size
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp)
                .clip(RoundedCornerShape(12.dp))
                .background(c.surface2)
                .border(0.75.dp, c.hairline, RoundedCornerShape(12.dp)),
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = 48.dp)
                    .clickable(role = Role.Button) { workspaceExpanded = !workspaceExpanded }
                    .padding(horizontal = 12.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Box(
                        modifier = Modifier
                            .size(24.dp)
                            .clip(RoundedCornerShape(6.dp))
                            .background(c.surface)
                            .border(0.75.dp, c.hairline, RoundedCornerShape(6.dp)),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(AuraIcons.Layers, contentDescription = null, tint = c.ink2, modifier = Modifier.size(14.dp))
                    }
                    Text(
                        text = "Workspace",
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                        color = c.ink,
                    )
                }
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    if (workspaceBadgeCount > 0) {
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(99.dp))
                                .background(c.warnBg)
                                .padding(horizontal = 7.dp, vertical = 2.dp),
                        ) {
                            Text(
                                text = "$workspaceBadgeCount",
                                style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                                color = c.warn,
                            )
                        }
                    }
                    Icon(
                        imageVector = if (workspaceExpanded) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                        contentDescription = if (workspaceExpanded) "Collapse workspace" else "Expand workspace",
                        tint = c.ink3,
                        modifier = Modifier.size(16.dp),
                    )
                }
            }

            if (workspaceExpanded) {
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 12.dp))
                DrawerWorkspaceMenuRow(
                    icon = AuraIcons.Sliders,
                    label = "Operations Hub",
                    badgeText = if (state.operationsBadgeCount > 0) "${state.operationsBadgeCount}" else null,
                    badgeColor = c.warn,
                    onClick = onOpenOperationsHub,
                )
                HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 12.dp))
                DrawerWorkspaceMenuRow(
                    icon = AuraIcons.Plug,
                    label = "Integrations & Trust",
                    onClick = onOpenIntegrations,
                )
                if (state.reviewerAvailable || state.hasOperation("security.status")) {
                    HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 12.dp))
                    DrawerWorkspaceMenuRow(
                        icon = AuraIcons.Shield,
                        label = "Reviewer & Safety",
                        onClick = onOpenReviewerSafety,
                    )
                }
                if (state.healthEvolutionAvailable) {
                    HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 12.dp))
                    DrawerWorkspaceMenuRow(
                        icon = AuraIcons.Layers,
                        label = "Health & Evolution",
                        onClick = onOpenHealthEvolution,
                    )
                }
                if (state.smartHomeAvailable) {
                    HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 12.dp))
                    DrawerWorkspaceMenuRow(
                        icon = AuraIcons.Sliders,
                        label = "Smart Home",
                        onClick = onOpenSmartHome,
                    )
                }
                if (state.canvasPanels.isNotEmpty()) {
                    HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 12.dp))
                    DrawerWorkspaceMenuRow(
                        icon = AuraIcons.Layers,
                        label = "Live Canvas",
                        badgeText = "${state.canvasPanels.size} active",
                        badgeColor = c.ok,
                        onClick = onOpenCanvas,
                    )
                }
            }
        }

        Spacer(modifier = Modifier.height(6.dp))

        val personaDisplay = state.activePersonaDisplayName
        val personaInitial = remember(personaDisplay) {
            personaDisplay.firstOrNull { it.isLetterOrDigit() }?.uppercaseChar()?.toString() ?: "A"
        }
        val personaSubtitle = if (state.personas.size > 1) {
            "${state.personas.size} personas"
        } else {
            "Switch persona"
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 4.dp)
                .clip(RoundedCornerShape(12.dp))
                .background(c.surface)
                .border(1.dp, c.hairline, RoundedCornerShape(12.dp))
                .clickable(onClick = onOpenPersonaPicker)
                .padding(horizontal = 12.dp, vertical = 9.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Box(
                modifier = Modifier
                    .size(28.dp)
                    .clip(CircleShape)
                    .background(c.surface2),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = personaInitial,
                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink,
                )
            }
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(1.dp),
            ) {
                Text(
                    text = personaDisplay,
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                    color = c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    text = personaSubtitle,
                    style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Normal),
                    color = c.ink3,
                    maxLines = 1,
                )
            }
            Icon(
                imageVector = AuraIcons.ChevronRight,
                contentDescription = "Switch persona",
                tint = c.ink3,
                modifier = Modifier.size(15.dp),
            )
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 16.dp, end = 16.dp, top = 14.dp, bottom = 6.dp)
                .horizontalScroll(rememberScrollState()),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            listOf(
                "all" to "All",
                "app" to "App",
                "discord" to "Discord",
                "telegram" to "Telegram",
            ).forEach { (key, label) ->
                val selected = channelFilter == key
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(99.dp))
                        .background(if (selected) c.surface2 else c.bg)
                        .border(1.dp, if (selected) c.hairlineStrong else c.hairline, RoundedCornerShape(99.dp))
                        .clickable { channelFilter = key }
                        .padding(horizontal = 10.dp, vertical = 4.dp),
                ) {
                    Text(
                        text = label,
                        style = MaterialTheme.typography.labelSmall,
                        color = if (selected) c.ink else c.ink3,
                    )
                }
            }
        }

        LazyColumn(
            state = drawerListState,
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(horizontal = 10.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            if (groupedSessions.isEmpty()) {
                item(key = "empty-history") {
                    Text(
                        text = if (query.isNotBlank() || channelFilter != "all") "No matching sessions." else "No conversations yet.",
                        style = MaterialTheme.typography.bodyMedium,
                        color = c.ink3,
                        modifier = Modifier.padding(horizontal = 10.dp, vertical = 14.dp),
                    )
                }
            } else {
                groupedSessions.forEach { group ->
                    item(key = "hdr:${group.bucket.name}") {
                        Text(
                            text = group.bucket.label,
                            style = MaterialTheme.typography.labelSmall,
                            color = c.ink3,
                            modifier = Modifier.padding(start = 10.dp, top = 10.dp, bottom = 4.dp),
                        )
                    }
                    items(items = group.sessions, key = { it.id }) { session ->
                        val isCurrent = session.id == state.activeSessionId
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(10.dp))
                                .background(if (isCurrent) c.surface2 else c.bg)
                                .combinedClickable(
                                    onClick = { onSelectSession(session) },
                                    onLongClick = {
                                        haptics.performHapticFeedback(HapticFeedbackType.LongPress)
                                        onOpenSessionActions(session)
                                    },
                                )
                                .padding(
                                    start = 10.dp,
                                    end = if (isCurrent) 4.dp else 10.dp,
                                    top = 9.dp,
                                    bottom = 9.dp,
                                ),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            Column(
                                modifier = Modifier.weight(1f),
                                verticalArrangement = Arrangement.spacedBy(3.dp),
                            ) {
                                Text(
                                    text = sessionDisplayTitle(session),
                                    style = MaterialTheme.typography.bodyMedium.copy(
                                        fontWeight = if (isCurrent) FontWeight.SemiBold else FontWeight.Medium,
                                    ),
                                    color = c.ink,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                                Row(
                                    modifier = Modifier.fillMaxWidth(),
                                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                                ) {
                                    Text(
                                        text = session.origin.ifBlank { "app" }.replaceFirstChar { it.uppercase() },
                                        style = MaterialTheme.typography.labelSmall,
                                        color = c.ink3,
                                    )
                                    Text(
                                        text = state.personas
                                            .firstOrNull { it.id.equals(session.agentId, ignoreCase = true) }
                                            ?.displayName()
                                            ?: session.agentId,
                                        style = MaterialTheme.typography.labelSmall,
                                        color = c.ink3,
                                    )
                                }
                            }
                            if (isCurrent) {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(2.dp),
                                ) {
                                    IconButton(
                                        onClick = { onRenameSession(session) },
                                        modifier = Modifier.size(48.dp),
                                    ) {
                                        Icon(
                                            AuraIcons.RenamePencil,
                                            contentDescription = "Rename session",
                                            tint = c.ink3,
                                            modifier = Modifier.size(16.dp),
                                        )
                                    }
                                    IconButton(
                                        onClick = { onDeleteSession(session) },
                                        modifier = Modifier.size(48.dp),
                                    ) {
                                        Icon(
                                            AuraIcons.Trash,
                                            contentDescription = "Delete session",
                                            tint = c.ink3,
                                            modifier = Modifier.size(16.dp),
                                        )
                                    }
                                }
                            }
                        }
                    }
                }
                if (state.loadingMoreSessions || state.hasMoreSessions) {
                    item(key = "load-more-sessions") {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(horizontal = 6.dp, vertical = 8.dp)
                                .heightIn(min = 48.dp)
                                .clip(RoundedCornerShape(10.dp))
                                .border(1.dp, c.hairline, RoundedCornerShape(10.dp))
                                .background(c.bg)
                                .clickable(
                                    enabled = !state.loadingMoreSessions,
                                    role = Role.Button,
                                    onClick = onLoadMoreSessions,
                                )
                                .padding(horizontal = 12.dp, vertical = 10.dp),
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterVertically),
                        ) {
                            Text(
                                text = if (state.loadingMoreSessions) {
                                    "Loading earlier conversations"
                                } else {
                                    "Load earlier conversations"
                                },
                                style = MaterialTheme.typography.labelMedium,
                                color = c.ink3,
                            )
                            if (state.loadingMoreSessions) {
                                if (reducedMotion) {
                                    Box(
                                        modifier = Modifier
                                            .fillMaxWidth(0.45f)
                                            .height(2.dp)
                                            .clip(RoundedCornerShape(99.dp))
                                            .background(c.hairlineStrong),
                                    )
                                } else {
                                    IndeterminateProgressBar(
                                        trackColor = c.surface2,
                                        fillColor = c.ink3,
                                        modifier = Modifier
                                            .fillMaxWidth(0.55f)
                                            .height(2.dp),
                                    )
                                }
                            }
                        }
                    }
                }
            }
        }

        val hostLabel = remember(state.paired?.baseUrl) {
            state.paired?.baseUrl
                ?.removePrefix("https://")
                ?.removePrefix("http://")
                ?.substringBefore('/')
                ?.ifBlank { "Local server" }
                ?: "Not connected"
        }
        val statusText = when (state.connectionState) {
            RealtimeConnectionState.CONNECTED -> "Connected · $hostLabel"
            RealtimeConnectionState.CONNECTING -> "Reconnecting · $hostLabel"
            RealtimeConnectionState.DISCONNECTED -> "Offline · $hostLabel"
            RealtimeConnectionState.REVOKED -> "Signed out"
        }
        HorizontalDivider(color = c.hairline)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .sizeIn(minHeight = 56.dp)
                .clickable(role = Role.Button, onClick = onOpenSettings)
                .padding(horizontal = 16.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = state.paired?.deviceName ?: "Settings",
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                    color = c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    text = statusText,
                    style = MaterialTheme.typography.labelSmall,
                    color = c.ink3,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Icon(AuraIcons.Settings, contentDescription = "Settings", tint = c.ink2, modifier = Modifier.size(19.dp))
        }
    }
}

private fun sessionDisplayTitle(session: SessionSummary): String {
    if (session.title.isNotBlank()) return session.title
    val tail = session.id.substringAfterLast('/')
    return "${session.agentId} · ${tail.take(16)}"
}

@Composable
private fun DrawerQuickTile(
    icon: androidx.compose.ui.graphics.vector.ImageVector,
    label: String,
    badgeText: String,
    badgeColor: androidx.compose.ui.graphics.Color,
    highlightBg: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = modifier
            .heightIn(min = 68.dp)
            .clip(RoundedCornerShape(12.dp))
            .background(if (highlightBg) c.warnBg else c.surface2)
            .border(
                width = 0.75.dp,
                color = if (highlightBg) c.warn.copy(alpha = 0.4f) else c.hairline,
                shape = RoundedCornerShape(12.dp),
            )
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 11.dp, vertical = 10.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Box(
                modifier = Modifier
                    .size(28.dp)
                    .clip(RoundedCornerShape(7.dp))
                    .background(c.surface)
                    .border(0.75.dp, c.hairline, RoundedCornerShape(7.dp)),
                contentAlignment = Alignment.Center,
            ) {
                Icon(icon, contentDescription = null, tint = if (highlightBg) c.warn else c.ink, modifier = Modifier.size(15.dp))
            }
            Text(
                text = badgeText,
                style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                color = badgeColor,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Text(
            text = label,
            style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
            color = c.ink,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun DrawerWorkspaceMenuRow(
    icon: androidx.compose.ui.graphics.vector.ImageVector,
    label: String,
    badgeText: String? = null,
    badgeColor: androidx.compose.ui.graphics.Color = LocalAuraColors.current.ink3,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 48.dp)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(9.dp),
            modifier = Modifier.weight(1f),
        ) {
            Box(
                modifier = Modifier
                    .size(24.dp)
                    .clip(RoundedCornerShape(6.dp))
                    .background(c.surface)
                    .border(0.75.dp, c.hairline, RoundedCornerShape(6.dp)),
                contentAlignment = Alignment.Center,
            ) {
                Icon(icon, contentDescription = null, tint = c.ink2, modifier = Modifier.size(13.dp))
            }
            Text(
                text = label,
                style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            if (!badgeText.isNullOrBlank()) {
                Text(
                    text = badgeText,
                    style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = badgeColor,
                )
            }
            Icon(AuraIcons.ChevronRight, contentDescription = null, tint = c.ink3, modifier = Modifier.size(15.dp))
        }
    }
}
