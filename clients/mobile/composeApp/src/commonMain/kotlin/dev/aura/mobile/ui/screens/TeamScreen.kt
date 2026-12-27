package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.TeamGroup
import dev.aura.mobile.protocol.TeamTask
import dev.aura.mobile.ui.components.AuraButton
import dev.aura.mobile.ui.components.AuraButtonSize
import dev.aura.mobile.ui.components.AuraButtonSpec
import dev.aura.mobile.ui.components.AuraButtonStyle
import dev.aura.mobile.ui.components.AuraEmptyState
import dev.aura.mobile.ui.components.AuraEmptyStateAction
import dev.aura.mobile.ui.components.AuraLoadError
import dev.aura.mobile.ui.components.AuraLoadErrorVariant
import dev.aura.mobile.ui.components.AuraSkeleton
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.components.TeamActionErrorBanner
import dev.aura.mobile.ui.components.TeamWorkCard
import dev.aura.mobile.ui.components.TeamWorkCardCallbacks
import dev.aura.mobile.ui.components.ViewTabItem
import dev.aura.mobile.ui.components.ViewTabs
import dev.aura.mobile.ui.components.currentEpochMillis
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.calendarDateKeyInTimeZone
import dev.aura.mobile.ui.state.formatTeamClockTime
import dev.aura.mobile.ui.state.msUntilNextOwnerMidnight
import dev.aura.mobile.ui.state.partitionTeamGroups
import dev.aura.mobile.ui.state.resolveOwnerTimeZone
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors
import kotlinx.coroutines.delay

enum class TeamTabId {
    WORKING,
    PERSONAS,
}

@Immutable
data class TeamScreenCallbacks(
    val onBack: () -> Unit,
    val onReload: () -> Unit,
    val onStopEverything: () -> Unit,
    val onSelectTask: (groupId: String, position: Int) -> Unit,
    val onClearSelectedTask: () -> Unit,
    val onOpenChat: (sessionId: String) -> Unit,
    val onStartChat: () -> Unit,
    val onOpenPersonas: () -> Unit,
    val onToggleShowAllFinished: () -> Unit,
    val onResetShowAllFinished: () -> Unit,
    val onStopTask: (TeamGroup, TeamTask) -> Unit,
    val onRetryTask: (TeamGroup, TeamTask) -> Unit,
    val onMessageTask: (TeamGroup, String, String, Boolean) -> Unit,
    val onCopyDiagnostics: (String) -> Unit,
    val cardCallbacks: TeamWorkCardCallbacks,
)

@Composable
fun TeamScreen(
    state: AuraUiState,
    callbacks: TeamScreenCallbacks,
) {
    DisposableEffect(Unit) {
        onDispose { callbacks.onResetShowAllFinished() }
    }

    val team = state.team
    if (team.selectedTask != null) {
        TeamTaskDetailScreen(
            state = state,
            callbacks = callbacks,
        )
        return
    }

    val colors = LocalAuraColors.current
    val canDecideApprovals = state.hasApprovalsCapability && !state.inbox.noApprovalsPermission
    val effectiveTimezone = remember(team.ownerTimezone) { resolveOwnerTimeZone(team.ownerTimezone) }
    var todayDateKey by remember(effectiveTimezone) {
        mutableStateOf(calendarDateKeyInTimeZone(currentEpochMillis(), effectiveTimezone))
    }

    LaunchedEffect(effectiveTimezone, todayDateKey, team.foregroundTick) {
        val now = currentEpochMillis()
        val syncedKey = calendarDateKeyInTimeZone(now, effectiveTimezone)
        if (syncedKey != todayDateKey) {
            todayDateKey = syncedKey
            return@LaunchedEffect
        }
        while (true) {
            val delayMs = msUntilNextOwnerMidnight(currentEpochMillis(), effectiveTimezone)
            delay(delayMs)
            val nextKey = calendarDateKeyInTimeZone(currentEpochMillis(), effectiveTimezone)
            if (nextKey != todayDateKey) {
                todayDateKey = nextKey
                break
            }
        }
    }

    val disconnected = state.connectionState == RealtimeConnectionState.DISCONNECTED || team.showingCachedOffline
    val nowMs = remember(todayDateKey, team.groups, team.lastUpdatedAt, team.foregroundTick) { currentEpochMillis() }
    val partition = remember(
        team.groups,
        effectiveTimezone,
        nowMs,
        team.showAllFinished,
        team.recentCapped,
    ) {
        partitionTeamGroups(
            groups = team.groups,
            ownerTimezone = effectiveTimezone,
            nowMs = nowMs,
            showAllFinished = team.showAllFinished,
            recentCapped = team.recentCapped,
        )
    }

    val lastUpdatedLabel = remember(team.lastUpdatedAt, team.groups, effectiveTimezone) {
        val raw = team.lastUpdatedAt?.takeIf { it.isNotBlank() } ?: team.groups.firstOrNull()?.updatedAt
        formatTeamClockTime(raw, effectiveTimezone).takeIf { it.isNotBlank() }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(colors.bg)
            .navigationBarsPadding(),
    ) {
        AuraTopBar(
            title = "Team",
            onNavigateBack = callbacks.onBack,
            actions = {
                if (partition.activeGroups.isNotEmpty()) {
                    AuraButton(
                        spec = AuraButtonSpec(
                            label = "Stop everything",
                            style = AuraButtonStyle.Line,
                            size = AuraButtonSize.Row,
                            leadingIcon = AuraIcons.StopCircle,
                            busy = team.stoppingAll,
                        ),
                        onClick = callbacks.onStopEverything,
                    )
                }
            },
        )

        ViewTabs(
            tabs = listOf(
                ViewTabItem(
                    id = TeamTabId.WORKING,
                    label = "Working now",
                    count = partition.activeGroups.size.takeIf { it > 0 },
                ),
                ViewTabItem(
                    id = TeamTabId.PERSONAS,
                    label = "Personas",
                ),
            ),
            activeId = TeamTabId.WORKING,
            onSelect = { tab ->
                if (tab == TeamTabId.PERSONAS) {
                    callbacks.onOpenPersonas()
                }
            },
            contentDescription = "Team sections",
            modifier = Modifier.padding(horizontal = AuraSpacing.Lg),
        )

        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Lg),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            if (team.deepLinkError != null) {
                item(key = "deep-link-error") {
                    TeamActionErrorBanner(message = team.deepLinkError)
                }
            }

            if (team.stopAllError != null) {
                item(key = "stop-all-error") {
                    TeamActionErrorBanner(message = team.stopAllError.userMessage)
                }
            }

            if (team.loadError != null && partition.visibleGroupCount > 0 && !disconnected) {
                item(key = "reload-error") {
                    TeamReloadErrorBanner(
                        message = "Couldn't refresh the work list.",
                        onRetry = callbacks.onReload,
                    )
                }
            }

            if (disconnected) {
                item(key = "offline-banner") {
                    AuraLoadError(
                        variant = AuraLoadErrorVariant.Offline,
                        title = "Can't reach Aura",
                        description = "Work on your Aura server continues.",
                        lastUpdated = lastUpdatedLabel,
                        retryLabel = "Try again",
                        onRetry = callbacks.onReload,
                    )
                }
            }

            when {
                team.loading && partition.visibleGroupCount == 0 -> {
                    item(key = "loading-skeleton") {
                        AuraSkeleton(rows = 3, label = "Loading")
                    }
                }
                team.loadError != null && partition.visibleGroupCount == 0 -> {
                    item(key = "load-error") {
                        AuraLoadError(
                            variant = AuraLoadErrorVariant.Failed,
                            title = "Couldn't load the work",
                            description = "The work itself is not affected. This is only the list.",
                            retryLabel = "Try again",
                            onRetry = callbacks.onReload,
                        )
                    }
                }
                partition.visibleGroupCount == 0 -> {
                    item(key = "empty-state") {
                        AuraEmptyState(
                            title = "Nobody is working right now",
                            description = "Give Aura a big job in any chat. It splits the work, and you can follow it here.",
                            icon = AuraIcons.Users,
                            action = AuraEmptyStateAction(
                                label = "Start a chat",
                                onClick = callbacks.onStartChat,
                            ),
                        )
                    }
                }
                else -> {
                    if (partition.needsYouGroups.isNotEmpty()) {
                        item(key = "hdr-needs-you") {
                            TeamSectionHeading(title = "Needs you")
                        }
                        items(partition.needsYouGroups, key = { "needs:${it.id}" }) { group ->
                            TeamWorkCard(
                                group = group,
                                callbacks = callbacks.cardCallbacks,
                                approvals = state.approvals,
                                canDecideApprovals = canDecideApprovals,
                                questionAnswerSeqByToken = team.questionAnswerSeqByToken,
                                busyActionKey = team.busyActionKey,
                                actionError = team.actionErrorsByGroup[group.id],
                                inlinePrivateOutput = team.inlinePrivateOutputs[group.id],
                                showSessionName = true,
                                highlighted = team.highlightedGroupId == group.id,
                            )
                        }
                    }

                    if (partition.workingGroups.isNotEmpty()) {
                        item(key = "hdr-working") {
                            TeamSectionHeading(title = "Working")
                        }
                        items(partition.workingGroups, key = { "working:${it.id}" }) { group ->
                            TeamWorkCard(
                                group = group,
                                callbacks = callbacks.cardCallbacks,
                                approvals = state.approvals,
                                canDecideApprovals = canDecideApprovals,
                                questionAnswerSeqByToken = team.questionAnswerSeqByToken,
                                busyActionKey = team.busyActionKey,
                                actionError = team.actionErrorsByGroup[group.id],
                                inlinePrivateOutput = team.inlinePrivateOutputs[group.id],
                                showSessionName = true,
                                highlighted = team.highlightedGroupId == group.id,
                            )
                        }
                    }

                    if (partition.finishedTodayGroups.isNotEmpty()) {
                        item(key = "hdr-finished-today") {
                            TeamSectionHeading(title = "Finished today")
                        }
                        items(partition.visibleFinishedGroups, key = { "finished:${it.id}" }) { group ->
                            TeamWorkCard(
                                group = group,
                                callbacks = callbacks.cardCallbacks,
                                approvals = state.approvals,
                                canDecideApprovals = canDecideApprovals,
                                questionAnswerSeqByToken = team.questionAnswerSeqByToken,
                                busyActionKey = team.busyActionKey,
                                actionError = team.actionErrorsByGroup[group.id],
                                inlinePrivateOutput = team.inlinePrivateOutputs[group.id],
                                showSessionName = true,
                                highlighted = team.highlightedGroupId == group.id,
                            )
                        }
                        val toggleLabel = partition.finishedToggleLabel
                        if (partition.hasMoreFinished && toggleLabel != null) {
                            item(key = "finished-toggle") {
                                AuraButton(
                                    spec = AuraButtonSpec(
                                        label = toggleLabel,
                                        style = AuraButtonStyle.Line,
                                        size = AuraButtonSize.Card,
                                        fullWidth = true,
                                    ),
                                    onClick = callbacks.onToggleShowAllFinished,
                                )
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
internal fun TeamSectionHeading(title: String) {
    val colors = LocalAuraColors.current
    Text(
        text = title,
        style = MaterialTheme.typography.titleSmall,
        color = colors.ink2,
        modifier = Modifier
            .padding(top = AuraSpacing.Xs)
            .semantics { heading() },
    )
}

@Composable
internal fun TeamReloadErrorBanner(
    message: String,
    onRetry: () -> Unit,
) {
    val colors = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Md)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(colors.dangerBg)
            .border(1.dp, colors.danger.copy(alpha = 0.35f), shape)
            .padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(
            text = message,
            style = MaterialTheme.typography.bodySmall,
            color = colors.danger,
            modifier = Modifier.weight(1f),
        )
        AuraButton(
            spec = AuraButtonSpec(
                label = "Try again",
                style = AuraButtonStyle.Line,
                size = AuraButtonSize.Row,
            ),
            onClick = onRetry,
        )
    }
}
