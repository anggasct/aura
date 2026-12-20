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
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.navigationBarsPadding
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
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraBrandMark
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraModalBottomSheet
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraSegmentOption
import dev.aura.mobile.ui.components.AuraSegmentedControl
import dev.aura.mobile.ui.components.IndeterminateProgressBar
import dev.aura.mobile.ui.components.currentEpochMillis
import dev.aura.mobile.ui.components.rememberReducedMotionEnabled
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.SessionDrawerSortMode
import dev.aura.mobile.ui.state.SessionDrawerViewMode
import dev.aura.mobile.ui.state.availableDrawerChannels
import dev.aura.mobile.ui.state.buildDrawerSessionSections
import dev.aura.mobile.ui.state.displayName
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTouchTarget
import dev.aura.mobile.ui.theme.LocalAuraColors
import kotlinx.coroutines.flow.distinctUntilChanged

fun buildWorkspaceHubState(state: AuraUiState): WorkspaceHubState {
    val onlineTargets = state.nodeTargets.count { it.online }
    val haltedTargets = state.nodeTargets.count { it.panicHalted }
    val onlineSpatial = state.ambientFleet.nodes.count { it.online }
    return WorkspaceHubState(
        showLiveAgents = true,
        liveAgentsCount = state.activity.activeRunCount + state.activity.waitingCount,
        showLiveCanvas = state.canvasPanels.isNotEmpty(),
        canvasPanelCount = state.canvasPanels.size,
        showOperationsHub = true,
        pendingHandoffsCount = state.operationsBadgeCount,
        showActiveNodes = true,
        onlineNodesCount = onlineTargets + onlineSpatial,
        totalNodesCount = state.nodeTargets.size + state.ambientFleet.nodes.size,
        haltedNodesCount = haltedTargets,
        showSmartHome = state.smartHomeAvailable,
        showHealthEvolution = state.healthEvolutionAvailable,
        openApprovalsCount = state.openApprovalsCount,
    )
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
fun DrawerContent(
    state: AuraUiState,
    onNewSession: () -> Unit,
    onOpenInbox: () -> Unit,
    onOpenWorkspaceHub: () -> Unit,
    onSelectSession: (SessionSummary) -> Unit,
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
    var viewMode by remember { mutableStateOf(SessionDrawerViewMode.ALL) }
    var sortMode by remember { mutableStateOf(SessionDrawerSortMode.RECENT) }
    var showFilterSheet by remember { mutableStateOf(false) }

    val availableChannels = remember(state.sessions) {
        availableDrawerChannels(state.sessions)
    }
    val effectiveChannelFilter = remember(availableChannels, channelFilter) {
        if (availableChannels.any { it.first == channelFilter }) channelFilter else "all"
    }

    val filtered = remember(state.sessions, query, effectiveChannelFilter) {
        val q = query.trim().lowercase()
        state.sessions.filter { session ->
            val origin = session.origin.ifBlank { "app" }.lowercase()
            val matchesChannel = effectiveChannelFilter == "all" || origin == effectiveChannelFilter
            val matchesQuery = q.isEmpty() ||
                session.title.lowercase().contains(q) ||
                session.id.lowercase().contains(q) ||
                session.agentId.lowercase().contains(q) ||
                origin.contains(q)
            matchesChannel && matchesQuery
        }
    }

    val pendingActionSessionIds = remember(state.approvals, state.clarifications) {
        buildSet {
            state.approvals.forEach { a ->
                if ((a.state == "opening" || a.state == "pending") && a.sessionId.isNotBlank()) {
                    add(a.sessionId)
                }
            }
            state.clarifications.forEach { cl ->
                if ((cl.state == "opening" || cl.state == "pending") && cl.sessionId.isNotBlank()) {
                    add(cl.sessionId)
                }
            }
        }
    }

    val nowMillis = remember(state.sessions) { currentEpochMillis() }
    val sessionSections = remember(
        filtered,
        viewMode,
        sortMode,
        nowMillis,
        state.activeSessionId,
        state.runningTurnSessionIds,
        pendingActionSessionIds,
    ) {
        buildDrawerSessionSections(
            sessions = filtered,
            viewMode = viewMode,
            sortMode = sortMode,
            nowEpochMillis = nowMillis,
            activeSessionId = state.activeSessionId,
            runningTurnSessionIds = state.runningTurnSessionIds,
            pendingActionSessionIds = pendingActionSessionIds,
        )
    }

    val latestHasMoreSessions by rememberUpdatedState(state.hasMoreSessions)
    val latestLoadingMoreSessions by rememberUpdatedState(state.loadingMoreSessions)
    val latestOnLoadMoreSessions by rememberUpdatedState(onLoadMoreSessions)
    val latestCanAutoPaginate by rememberUpdatedState(
        query.isBlank() &&
            effectiveChannelFilter == "all" &&
            viewMode == SessionDrawerViewMode.ALL &&
            sortMode == SessionDrawerSortMode.RECENT,
    )

    LaunchedEffect(drawerListState) {
        snapshotFlow {
            val info = drawerListState.layoutInfo
            val total = info.totalItemsCount
            val lastVisible = info.visibleItemsInfo.lastOrNull()?.index ?: 0
            total > 0 && lastVisible >= (total - 5).coerceAtLeast(0)
        }
            .distinctUntilChanged()
            .collect { nearBottom ->
                if (nearBottom && latestCanAutoPaginate && latestHasMoreSessions && !latestLoadingMoreSessions) {
                    latestOnLoadMoreSessions()
                }
            }
    }

    val workspaceState = remember(
        state.activity.activeRunCount,
        state.activity.waitingCount,
        state.operationsBadgeCount,
        state.canvasPanels.size,
        state.commandCatalog,
        state.nodeTargets,
        state.ambientFleet.nodes,
        state.healthEvolutionAvailable,
        state.smartHomeAvailable,
        state.openApprovalsCount,
    ) {
        buildWorkspaceHubState(state)
    }
    val workspaceAttention = remember(workspaceState) { workspaceAttentionCount(workspaceState) }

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
                .height(52.dp)
                .padding(start = 16.dp, end = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                AuraBrandMark(size = 28.dp)
                Text(
                    text = "Aura",
                    style = MaterialTheme.typography.headlineSmall,
                    color = c.ink,
                )
            }
            AuraIconAction(
                icon = AuraIcons.ComposeNew,
                contentDescription = "New session",
                tint = c.ink2,
                onClick = {
                    haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                    onNewSession()
                },
            )
        }

        Box(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = AuraTouchTarget)
                .padding(horizontal = 16.dp),
            contentAlignment = Alignment.Center,
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(40.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.bg)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                    .padding(start = 12.dp, end = if (query.isNotEmpty()) 44.dp else 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(AuraIcons.Search, contentDescription = null, tint = c.ink3, modifier = Modifier.size(15.dp))
                Box(modifier = Modifier.weight(1f)) {
                    if (query.isEmpty()) {
                        Text("Search chats", style = MaterialTheme.typography.bodyMedium, color = c.ink3)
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
            }
            if (query.isNotEmpty()) {
                Box(
                    modifier = Modifier
                        .align(Alignment.CenterEnd)
                        .size(AuraTouchTarget)
                        .clickable(role = Role.Button) { query = "" },
                    contentAlignment = Alignment.Center,
                ) {
                    Box(
                        modifier = Modifier
                            .size(18.dp)
                            .clip(CircleShape)
                            .background(c.surface2),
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
        }

        Spacer(modifier = Modifier.height(4.dp))

        DrawerPrimaryNavRow(
            icon = AuraIcons.Shield,
            label = "Inbox & Approvals",
            badgeCount = state.openApprovalsCount,
            badgeIsWarn = state.openApprovalsCount > 0,
            showCalmDot = state.openApprovalsCount == 0 && (state.activity.activeRunCount > 0 || state.canvasPanels.isNotEmpty()),
            onClick = onOpenInbox,
        )

        DrawerPrimaryNavRow(
            icon = AuraIcons.Layers,
            label = "Workspace",
            badgeCount = workspaceAttention,
            badgeIsWarn = state.operationsBadgeCount > 0 || state.activity.waitingCount > 0,
            showChevron = true,
            onClick = onOpenWorkspaceHub,
        )

        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp))

        DrawerChatsHeaderBar(
            viewMode = viewMode,
            sortMode = sortMode,
            selectedChannel = effectiveChannelFilter,
            channelLabel = availableChannels.firstOrNull { it.first == effectiveChannelFilter }?.second ?: "All",
            onOpenFilterSheet = { showFilterSheet = true },
            onResetViewMode = { viewMode = SessionDrawerViewMode.ALL },
            onResetSortMode = { sortMode = SessionDrawerSortMode.RECENT },
            onResetChannel = { channelFilter = "all" },
        )

        LazyColumn(
            state = drawerListState,
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(horizontal = 10.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            if (sessionSections.isEmpty()) {
                item(key = "empty-history") {
                    if (viewMode == SessionDrawerViewMode.ACTIVE && query.isBlank() && effectiveChannelFilter == "all") {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(horizontal = 10.dp, vertical = 14.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Text(
                                text = "No active conversations",
                                style = MaterialTheme.typography.bodyMedium,
                                color = c.ink3,
                            )
                            AuraPillChip(
                                label = "Show all chats",
                                onClick = { viewMode = SessionDrawerViewMode.ALL },
                            )
                        }
                    } else {
                        Text(
                            text = if (query.isNotBlank() || effectiveChannelFilter != "all") "No matching sessions." else "No conversations yet.",
                            style = MaterialTheme.typography.bodyMedium,
                            color = c.ink3,
                            modifier = Modifier.padding(horizontal = 10.dp, vertical = 14.dp),
                        )
                    }
                }
            } else {
                sessionSections.forEach { section ->
                    item(key = "hdr:${section.key}") {
                        Text(
                            text = section.label,
                            style = MaterialTheme.typography.labelSmall,
                            color = if (section.isLiveActive) c.ok else c.ink3,
                            modifier = Modifier.padding(start = 10.dp, top = 8.dp, bottom = 3.dp),
                        )
                    }
                    items(items = section.sessions, key = { "${section.key}:${it.id}" }) { session ->
                        val isCurrent = session.id == state.activeSessionId
                        val isRunning = session.id in state.runningTurnSessionIds
                        val hasPending = session.id in pendingActionSessionIds
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .height(52.dp)
                                .clip(RoundedCornerShape(AuraRadius.Sm))
                                .background(if (isCurrent) c.surface2 else Color.Transparent)
                                .combinedClickable(
                                    onClick = { onSelectSession(session) },
                                    onLongClick = {
                                        haptics.performHapticFeedback(HapticFeedbackType.LongPress)
                                        onOpenSessionActions(session)
                                    },
                                )
                                .padding(start = 10.dp, end = if (isCurrent) 2.dp else 10.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            if (isRunning || hasPending) {
                                Box(
                                    modifier = Modifier
                                        .size(6.dp)
                                        .clip(CircleShape)
                                        .background(if (hasPending) c.warn else c.ok),
                                )
                            }
                            Column(
                                modifier = Modifier.weight(1f),
                                verticalArrangement = Arrangement.spacedBy(2.dp),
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
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                }
                            }
                            if (isCurrent) {
                                AuraIconAction(
                                    icon = AuraIcons.MoreHorizontal,
                                    contentDescription = "Session options",
                                    tint = c.ink3,
                                    iconSize = AuraIconSize.Sm,
                                    onClick = { onOpenSessionActions(session) },
                                )
                            }
                        }
                    }
                }
                if (state.loadingMoreSessions || state.hasMoreSessions) {
                    item(key = "load-more-sessions") {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .heightIn(min = AuraTouchTarget)
                                .clickable(
                                    enabled = !state.loadingMoreSessions,
                                    role = Role.Button,
                                    onClick = onLoadMoreSessions,
                                )
                                .padding(horizontal = 6.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .heightIn(min = 34.dp)
                                    .clip(CircleShape)
                                    .background(c.bg)
                                    .border(1.dp, c.hairline, CircleShape)
                                    .padding(horizontal = 14.dp, vertical = 7.dp),
                                horizontalAlignment = Alignment.CenterHorizontally,
                                verticalArrangement = Arrangement.spacedBy(5.dp, Alignment.CenterVertically),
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
                                                .clip(CircleShape)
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
                .padding(horizontal = 16.dp, vertical = 10.dp),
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

    AuraModalBottomSheet(
        visible = showFilterSheet,
        onDismiss = { showFilterSheet = false },
    ) {
        DrawerSortFilterSheetContent(
            viewMode = viewMode,
            sortMode = sortMode,
            channels = availableChannels,
            selectedChannel = effectiveChannelFilter,
            onSelectViewMode = { viewMode = it },
            onSelectSortMode = { sortMode = it },
            onSelectChannel = { channelFilter = it },
            onResetAll = {
                viewMode = SessionDrawerViewMode.ALL
                sortMode = SessionDrawerSortMode.RECENT
                channelFilter = "all"
            },
            onDone = { showFilterSheet = false },
        )
    }
}

@Composable
private fun DrawerPrimaryNavRow(
    icon: ImageVector,
    label: String,
    badgeCount: Int = 0,
    badgeIsWarn: Boolean = false,
    showCalmDot: Boolean = false,
    showChevron: Boolean = false,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .height(44.dp)
            .padding(horizontal = 10.dp)
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Icon(
            imageVector = icon,
            contentDescription = null,
            tint = if (badgeIsWarn && badgeCount > 0) c.warn else c.ink2,
            modifier = Modifier.size(AuraIconSize.Md),
        )
        Text(
            text = label,
            style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
            color = c.ink,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
        if (badgeCount > 0) {
            Box(
                modifier = Modifier
                    .clip(CircleShape)
                    .background(if (badgeIsWarn) c.warnBg else c.surface2)
                    .padding(horizontal = 7.dp, vertical = 2.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = if (badgeCount > 99) "99+" else badgeCount.toString(),
                    style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = if (badgeIsWarn) c.warn else c.ink2,
                )
            }
        } else if (showCalmDot) {
            Box(
                modifier = Modifier
                    .size(7.dp)
                    .clip(CircleShape)
                    .background(c.ok),
            )
        }
        if (showChevron) {
            Icon(
                imageVector = AuraIcons.ChevronRight,
                contentDescription = null,
                tint = c.ink3,
                modifier = Modifier.size(AuraIconSize.Sm),
            )
        }
    }
}

@Composable
private fun DrawerChatsHeaderBar(
    viewMode: SessionDrawerViewMode,
    sortMode: SessionDrawerSortMode,
    selectedChannel: String,
    channelLabel: String,
    onOpenFilterSheet: () -> Unit,
    onResetViewMode: () -> Unit,
    onResetSortMode: () -> Unit,
    onResetChannel: () -> Unit,
) {
    val c = LocalAuraColors.current
    val hasCustomFilter = viewMode != SessionDrawerViewMode.ALL ||
        sortMode != SessionDrawerSortMode.RECENT ||
        selectedChannel != "all"

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 16.dp, end = 12.dp),
        verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(
                text = "CHATS",
                style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink3,
            )
            AuraPillChip(
                label = "Sort & Filter",
                selected = hasCustomFilter,
                compact = true,
                leadingIcon = AuraIcons.Sliders,
                onClick = onOpenFilterSheet,
            )
        }
        if (hasCustomFilter) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (viewMode != SessionDrawerViewMode.ALL) {
                    AuraPillChip(
                        label = viewMode.label,
                        selected = true,
                        compact = true,
                        trailingIcon = AuraIcons.Close,
                        onClick = onResetViewMode,
                    )
                }
                if (sortMode != SessionDrawerSortMode.RECENT) {
                    AuraPillChip(
                        label = sortMode.label,
                        selected = true,
                        compact = true,
                        trailingIcon = AuraIcons.Close,
                        onClick = onResetSortMode,
                    )
                }
                if (selectedChannel != "all") {
                    AuraPillChip(
                        label = channelLabel,
                        selected = true,
                        compact = true,
                        trailingIcon = AuraIcons.Close,
                        onClick = onResetChannel,
                    )
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun DrawerSortFilterSheetContent(
    viewMode: SessionDrawerViewMode,
    sortMode: SessionDrawerSortMode,
    channels: List<Pair<String, String>>,
    selectedChannel: String,
    onSelectViewMode: (SessionDrawerViewMode) -> Unit,
    onSelectSortMode: (SessionDrawerSortMode) -> Unit,
    onSelectChannel: (String) -> Unit,
    onResetAll: () -> Unit,
    onDone: () -> Unit,
) {
    val c = LocalAuraColors.current
    val hasCustom = viewMode != SessionDrawerViewMode.ALL ||
        sortMode != SessionDrawerSortMode.RECENT ||
        selectedChannel != "all"

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = AuraSpacing.Xl)
            .padding(bottom = AuraSpacing.Xl)
            .navigationBarsPadding(),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Lg),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(
                text = "Sort & Filter",
                style = MaterialTheme.typography.titleMedium,
                color = c.ink,
            )
            if (hasCustom) {
                AuraPillChip(
                    label = "Reset",
                    compact = true,
                    onClick = onResetAll,
                )
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("VIEW", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            AuraSegmentedControl(
                options = SessionDrawerViewMode.entries.map { AuraSegmentOption(it, it.label) },
                selected = viewMode,
                onSelect = onSelectViewMode,
            )
        }

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("SORT", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            AuraSegmentedControl(
                options = SessionDrawerSortMode.entries.map { AuraSegmentOption(it, it.label) },
                selected = sortMode,
                onSelect = onSelectSortMode,
            )
        }

        if (channels.size > 1) {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text("CHANNEL", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    channels.forEach { (key, label) ->
                        AuraPillChip(
                            label = label,
                            selected = selectedChannel == key,
                            onClick = { onSelectChannel(key) },
                        )
                    }
                }
            }
        }

        AuraActionButton(
            label = "Done",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            onClick = onDone,
        )
    }
}

private fun sessionDisplayTitle(session: SessionSummary): String {
    if (session.title.isNotBlank()) return session.title
    val tail = session.id.substringAfterLast('/')
    return "${session.agentId} · ${tail.take(16)}"
}
