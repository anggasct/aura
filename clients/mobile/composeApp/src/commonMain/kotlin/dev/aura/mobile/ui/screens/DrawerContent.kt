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
import dev.aura.mobile.protocol.ProjectSummary
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.relay.RelayProtocol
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
import dev.aura.mobile.ui.state.DrawerSessionSection
import dev.aura.mobile.ui.state.PROJECT_FILTER_ALL
import dev.aura.mobile.ui.state.PROJECT_FILTER_GENERAL
import dev.aura.mobile.ui.state.SessionDrawerGroupingMode
import dev.aura.mobile.ui.state.SessionDrawerSortMode
import dev.aura.mobile.ui.state.SessionDrawerViewMode
import dev.aura.mobile.ui.state.availableDrawerChannels
import dev.aura.mobile.ui.state.buildDrawerSessionSections
import dev.aura.mobile.ui.state.computeSessionTeamCounts
import dev.aura.mobile.ui.state.defaultDrawerGroupingMode
import dev.aura.mobile.ui.state.displayName
import dev.aura.mobile.ui.state.isAstralSessionLive
import dev.aura.mobile.ui.state.visibleChatPersonas
import dev.aura.mobile.ui.state.projectAccentColor
import dev.aura.mobile.ui.state.projectIconVector
import dev.aura.mobile.ui.state.sortProjectsForDisplay
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTouchTarget
import dev.aura.mobile.ui.theme.LocalAuraColors
import kotlinx.coroutines.flow.distinctUntilChanged

const val DRAWER_HUB_LABEL: String = "Hub"

fun buildWorkspaceHubState(state: AuraUiState): WorkspaceHubState {
    val nonWebTargets = state.nodeTargets.filterNot { it.isWebPlatform }
    val onlineTargets = nonWebTargets.count { it.online }
    val haltedTargets = nonWebTargets.count { it.panicHalted }
    val onlineSpatial = state.ambientFleet.nodes.count { it.online }
    val astralLive = state.astralRemote.sessions.count { isAstralSessionLive(it.state) }
    val astralReady = state.astralRemote.nodes.count { it.online && it.astralEnabled }
    val installedPluginsTotal = state.pluginsHub.catalog?.let {
        it.installed.plugins.size + it.installed.mcpServers.size + it.installed.skills.size
    } ?: 0
    return WorkspaceHubState(
        showTeam = true,
        teamCount = state.team.badgeCount,
        teamAlert = state.team.needsYouCount > 0,
        teamStatusLabel = state.team.drawerStatusLabel,
        showPluginsHub = true,
        installedPluginsCount = installedPluginsTotal,
        showLiveCanvas = true,
        canvasPanelCount = state.canvasPanels.size,
        showOperationsHub = true,
        pendingHandoffsCount = state.operationsBadgeCount,
        showActiveNodes = true,
        onlineNodesCount = onlineTargets + onlineSpatial,
        totalNodesCount = nonWebTargets.size + state.ambientFleet.nodes.size,
        haltedNodesCount = haltedTargets,
        showAstralRemote = true,
        astralActiveSessionsCount = astralLive,
        astralReadyNodesCount = astralReady,
        showSmartHome = state.smartHomeAvailable,
        showHealthEvolution = state.healthEvolutionAvailable,
        openApprovalsCount = state.inboxNeedsBadgeCount,
    )
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
fun DrawerContent(
    state: AuraUiState,
    onNewSession: () -> Unit,
    onNewSessionInProject: (String?) -> Unit = { onNewSession() },
    onOpenAddProject: () -> Unit = {},
    onSelectGroupingMode: (SessionDrawerGroupingMode) -> Unit = {},
    onOpenInbox: () -> Unit,
    onOpenTeam: () -> Unit = {},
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
    var personaFilter by remember { mutableStateOf("all") }
    var viewMode by remember { mutableStateOf(SessionDrawerViewMode.ALL) }
    var sortMode by remember { mutableStateOf(SessionDrawerSortMode.RECENT) }
    var projectFilter by remember { mutableStateOf(PROJECT_FILTER_ALL) }
    var collapsedSections by remember { mutableStateOf<Set<String>>(emptySet()) }
    var showFilterSheet by remember { mutableStateOf(false) }

    val activeProjects = remember(state.projects) {
        sortProjectsForDisplay(state.projects.filter { !it.archived })
    }
    val groupingMode = state.drawerGroupingModeOverride ?: defaultDrawerGroupingMode(state.projects)
    val effectiveProjectFilter = remember(activeProjects, projectFilter) {
        if (projectFilter == PROJECT_FILTER_ALL || projectFilter == PROJECT_FILTER_GENERAL || activeProjects.any { it.id == projectFilter }) {
            projectFilter
        } else {
            PROJECT_FILTER_ALL
        }
    }

    val availableChannels = remember(state.sessions) {
        availableDrawerChannels(state.sessions)
    }
    val effectiveChannelFilter = remember(availableChannels, channelFilter) {
        if (availableChannels.any { it.first == channelFilter }) channelFilter else "all"
    }
    val personaOptions = remember(state.personas, state.activePersona, state.sessions) {
        val visible = visibleChatPersonas(state.personas, state.activePersona, state.sessions)
        if (visible.size > 1) {
            listOf("all" to "All") + visible.map { it.id to it.displayName() }
        } else {
            emptyList()
        }
    }
    val effectivePersonaFilter = remember(personaOptions, personaFilter) {
        if (personaOptions.any { it.first == personaFilter }) personaFilter else "all"
    }

    val filtered = remember(state.sessions, query, effectiveChannelFilter, effectivePersonaFilter) {
        val q = query.trim().lowercase()
        state.sessions.filter { session ->
            val origin = session.origin.ifBlank { "app" }.lowercase()
            val matchesChannel = effectiveChannelFilter == "all" || origin == effectiveChannelFilter
            val matchesPersona = effectivePersonaFilter == "all" || session.agentId.equals(effectivePersonaFilter, ignoreCase = true)
            val matchesQuery = q.isEmpty() ||
                session.title.lowercase().contains(q) ||
                session.id.lowercase().contains(q) ||
                session.agentId.lowercase().contains(q) ||
                session.projectName.orEmpty().lowercase().contains(q) ||
                origin.contains(q)
            matchesChannel && matchesPersona && matchesQuery
        }
    }

    val pendingActionSessionIds = remember(state.approvals, state.clarifications, state.sessions, state.inbox.needsItems) {
        buildSet {
            state.sessions.forEach { s ->
                if (s.needsYou > 0) add(s.id)
            }
            state.inbox.needsItems.forEach { item ->
                if (item.sessionId.isNotBlank()) add(item.sessionId)
            }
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
        groupingMode,
        activeProjects,
        effectiveProjectFilter,
        query,
    ) {
        buildDrawerSessionSections(
            sessions = filtered,
            viewMode = viewMode,
            sortMode = sortMode,
            nowEpochMillis = nowMillis,
            activeSessionId = state.activeSessionId,
            runningTurnSessionIds = state.runningTurnSessionIds,
            pendingActionSessionIds = pendingActionSessionIds,
            groupingMode = groupingMode,
            projects = activeProjects,
            selectedProjectFilter = effectiveProjectFilter,
            includeEmptyProjects = query.isBlank() && effectiveChannelFilter == "all",
        )
    }

    val latestHasMoreSessions by rememberUpdatedState(state.hasMoreSessions)
    val latestLoadingMoreSessions by rememberUpdatedState(state.loadingMoreSessions)
    val latestOnLoadMoreSessions by rememberUpdatedState(onLoadMoreSessions)
    val latestCanAutoPaginate by rememberUpdatedState(
        query.isBlank() &&
            effectiveChannelFilter == "all" &&
            effectiveProjectFilter == PROJECT_FILTER_ALL &&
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
        state.team.badgeCount,
        state.team.needsYouCount,
        state.team.drawerStatusLabel,
        state.operationsBadgeCount,
        state.canvasPanels.size,
        state.commandCatalog,
        state.nodeTargets,
        state.ambientFleet.nodes,
        state.healthEvolutionAvailable,
        state.smartHomeAvailable,
        state.inboxNeedsBadgeCount,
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
            label = "Inbox",
            badgeCount = state.inboxNeedsBadgeCount,
            badgeIsWarn = state.inboxNeedsBadgeCount > 0,
            showCalmDot = state.inboxNeedsBadgeCount == 0 && state.inboxHasUnseenUpdates,
            onClick = onOpenInbox,
        )

        DrawerPrimaryNavRow(
            icon = AuraIcons.Users,
            label = "Team",
            badgeCount = state.team.badgeCount,
            badgeIsWarn = state.team.needsYouCount > 0,
            onClick = onOpenTeam,
        )

        DrawerPrimaryNavRow(
            icon = AuraIcons.Layers,
            label = DRAWER_HUB_LABEL,
            badgeCount = workspaceAttention,
            badgeIsWarn = state.operationsBadgeCount > 0 || state.team.needsYouCount > 0,
            showChevron = true,
            onClick = onOpenWorkspaceHub,
        )

        HorizontalDivider(color = c.hairline, modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp))

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 16.dp, end = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            AuraSegmentedControl(
                options = SessionDrawerGroupingMode.entries.map { AuraSegmentOption(it, it.label) },
                selected = groupingMode,
                compact = true,
                onSelect = onSelectGroupingMode,
                modifier = Modifier.weight(1f),
            )
            AuraIconAction(
                icon = AuraIcons.Sliders,
                contentDescription = "Sort and filter chats",
                tint = if (viewMode != SessionDrawerViewMode.ALL || sortMode != SessionDrawerSortMode.RECENT || effectiveChannelFilter != "all" || effectivePersonaFilter != "all") c.ink else c.ink3,
                iconSize = AuraIconSize.Sm,
                showDot = viewMode != SessionDrawerViewMode.ALL || sortMode != SessionDrawerSortMode.RECENT || effectiveChannelFilter != "all" || effectivePersonaFilter != "all",
                onClick = { showFilterSheet = true },
            )
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState())
                .padding(horizontal = 14.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            AuraPillChip(
                label = "All",
                selected = effectiveProjectFilter == PROJECT_FILTER_ALL,
                compact = true,
                onClick = { projectFilter = PROJECT_FILTER_ALL },
            )
            AuraPillChip(
                label = "General",
                selected = effectiveProjectFilter == PROJECT_FILTER_GENERAL,
                compact = true,
                onClick = { projectFilter = PROJECT_FILTER_GENERAL },
            )
            activeProjects.forEach { proj ->
                AuraPillChip(
                    label = proj.name.ifBlank { proj.slug.ifBlank { "Project" } },
                    selected = effectiveProjectFilter == proj.id,
                    compact = true,
                    leadingIcon = projectIconVector(proj.icon),
                    accentColor = projectAccentColor(proj.color, c.isDark),
                    onClick = { projectFilter = proj.id },
                )
            }
            AuraPillChip(
                label = "New",
                compact = true,
                leadingIcon = AuraIcons.Plus,
                contentDescription = "New project",
                onClick = onOpenAddProject,
            )
        }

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
                    val isCollapsed = section.isCollapsible && section.key in collapsedSections
                    item(key = "hdr:${section.key}") {
                        if (section.isCollapsible) {
                            DrawerProjectSectionHeader(
                                section = section,
                                collapsed = isCollapsed,
                                onToggleCollapse = {
                                    collapsedSections = if (section.key in collapsedSections) {
                                        collapsedSections - section.key
                                    } else {
                                        collapsedSections + section.key
                                    }
                                },
                                onNewChatInSection = {
                                    haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                                    onNewSessionInProject(section.projectId)
                                },
                            )
                        } else {
                            Text(
                                text = section.label,
                                style = MaterialTheme.typography.labelSmall,
                                color = if (section.isLiveActive) c.ok else c.ink3,
                                modifier = Modifier.padding(start = 10.dp, top = 8.dp, bottom = 3.dp),
                            )
                        }
                    }
                    if (!isCollapsed) {
                        items(items = section.sessions, key = { "${section.key}:${it.id}" }) { session ->
                            val isCurrent = session.id == state.activeSessionId
                            val isRunning = session.id in state.runningTurnSessionIds
                            val teamCounts = computeSessionTeamCounts(state.team.groups, session.id, session.team)
                            val hasPending = session.id in pendingActionSessionIds || teamCounts.needsYou > 0
                            val isTeamWorking = teamCounts.working > 0
                            val projectTag = if (groupingMode == SessionDrawerGroupingMode.ALL && !session.projectId.isNullOrBlank()) {
                                session.projectName?.takeIf { it.isNotBlank() }
                                    ?: session.projectSlug?.takeIf { it.isNotBlank() }
                                    ?: state.projects.firstOrNull { it.id == session.projectId }?.let { p ->
                                        p.name.ifBlank { p.slug.ifBlank { "Project" } }
                                    }
                                    ?: "Project"
                            } else {
                                null
                            }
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
                                if (isRunning || hasPending || isTeamWorking) {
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
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        if (hasPending) {
                                            val totalNeeds = maxOf(session.needsYou, teamCounts.needsYou)
                                            Text(
                                                text = if (totalNeeds > 1) "Needs you ($totalNeeds)" else "Needs you",
                                                style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                                                color = c.warn,
                                                maxLines = 1,
                                            )
                                        } else if (isTeamWorking) {
                                            Text(
                                                text = if (teamCounts.working > 1) "Working (${teamCounts.working})" else "Working",
                                                style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
                                                color = c.ok,
                                                maxLines = 1,
                                            )
                                        }
                                        if (!projectTag.isNullOrBlank()) {
                                            Text(
                                                text = projectTag,
                                                style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
                                                color = c.ink2,
                                                maxLines = 1,
                                                overflow = TextOverflow.Ellipsis,
                                            )
                                        }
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
            val rawUrl = state.paired?.baseUrl
            when {
                rawUrl == null -> "Not connected"
                RelayProtocol.isRelaySyntheticUrl(rawUrl) -> "Aura Encrypted Relay"
                else -> rawUrl
                    .removePrefix("https://")
                    .removePrefix("http://")
                    .substringBefore('/')
                    .ifBlank { "Local server" }
            }
        }
        val statusText = when (state.connectionState) {
            RealtimeConnectionState.CONNECTED -> "Connected · $hostLabel"
            RealtimeConnectionState.CONNECTING -> "Reconnecting · $hostLabel"
            RealtimeConnectionState.DISCONNECTED -> "Offline · $hostLabel"
            RealtimeConnectionState.REVOKED -> "Signed out"
            RealtimeConnectionState.UPGRADE_REQUIRED -> "Update required"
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
            personas = personaOptions,
            selectedPersona = effectivePersonaFilter,
            onSelectViewMode = { viewMode = it },
            onSelectSortMode = { sortMode = it },
            onSelectChannel = { channelFilter = it },
            onSelectPersona = { personaFilter = it },
            onResetAll = {
                viewMode = SessionDrawerViewMode.ALL
                sortMode = SessionDrawerSortMode.RECENT
                channelFilter = "all"
                personaFilter = "all"
            },
            onDone = { showFilterSheet = false },
        )
    }
}

@Composable
private fun DrawerProjectSectionHeader(
    section: DrawerSessionSection,
    collapsed: Boolean,
    onToggleCollapse: () -> Unit,
    onNewChatInSection: () -> Unit,
) {
    val c = LocalAuraColors.current
    val project = section.project
    val accent = project?.let { projectAccentColor(it.color, c.isDark) } ?: c.ink2
    val hostBadge = project?.hostBadgeLabel

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = AuraTouchTarget)
            .padding(top = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Row(
            modifier = Modifier
                .weight(1f)
                .heightIn(min = AuraTouchTarget)
                .clip(RoundedCornerShape(AuraRadius.Sm))
                .clickable(role = Role.Button, onClick = onToggleCollapse)
                .padding(horizontal = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Icon(
                imageVector = if (collapsed) AuraIcons.ChevronRight else AuraIcons.ChevronDown,
                contentDescription = if (collapsed) "Expand ${section.label}" else "Collapse ${section.label}",
                tint = c.ink3,
                modifier = Modifier.size(13.dp),
            )
            Icon(
                imageVector = if (section.isGeneral) AuraIcons.Sparkles else projectIconVector(project?.icon.orEmpty()),
                contentDescription = null,
                tint = if (section.isGeneral) c.ink3 else accent,
                modifier = Modifier.size(14.dp),
            )
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(1.dp),
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                ) {
                    Text(
                        text = section.label,
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    if (project?.pinned == true) {
                        Icon(
                            imageVector = AuraIcons.Pin,
                            contentDescription = "Pinned",
                            tint = c.ink3,
                            modifier = Modifier.size(11.dp),
                        )
                    }
                    Box(
                        modifier = Modifier
                            .clip(CircleShape)
                            .background(c.surface2)
                            .padding(horizontal = 6.dp, vertical = 1.dp),
                    ) {
                        Text(
                            text = section.sessions.size.toString(),
                            style = MaterialTheme.typography.labelSmall,
                            color = c.ink3,
                        )
                    }
                }
                if (!hostBadge.isNullOrBlank()) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        if (project?.isNodeHosted == true) {
                            Box(
                                modifier = Modifier
                                    .size(6.dp)
                                    .clip(CircleShape)
                                    .background(if (project.online && !project.manifestDrift) c.ok else c.warn),
                            )
                        }
                        Text(
                            text = hostBadge,
                            style = MaterialTheme.typography.labelSmall,
                            color = c.ink3,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
            }
        }
        AuraIconAction(
            icon = AuraIcons.Plus,
            contentDescription = "New chat in ${section.label}",
            tint = c.ink2,
            iconSize = AuraIconSize.Sm,
            onClick = onNewChatInSection,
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

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun DrawerSortFilterSheetContent(
    viewMode: SessionDrawerViewMode,
    sortMode: SessionDrawerSortMode,
    channels: List<Pair<String, String>>,
    selectedChannel: String,
    personas: List<Pair<String, String>> = emptyList(),
    selectedPersona: String = "all",
    onSelectViewMode: (SessionDrawerViewMode) -> Unit,
    onSelectSortMode: (SessionDrawerSortMode) -> Unit,
    onSelectChannel: (String) -> Unit,
    onSelectPersona: (String) -> Unit = {},
    onResetAll: () -> Unit,
    onDone: () -> Unit,
) {
    val c = LocalAuraColors.current
    val hasCustom = viewMode != SessionDrawerViewMode.ALL ||
        sortMode != SessionDrawerSortMode.RECENT ||
        selectedChannel != "all" ||
        selectedPersona != "all"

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

        if (personas.size > 1) {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text("PERSONA", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    personas.forEach { (key, label) ->
                        AuraPillChip(
                            label = label,
                            selected = selectedPersona == key,
                            onClick = { onSelectPersona(key) },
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
