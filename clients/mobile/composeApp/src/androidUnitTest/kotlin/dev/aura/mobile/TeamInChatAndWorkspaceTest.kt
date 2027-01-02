package dev.aura.mobile

import dev.aura.mobile.protocol.TeamGroup
import dev.aura.mobile.protocol.TeamTask
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.TeamUiState
import dev.aura.mobile.ui.screens.WorkspaceModuleId
import dev.aura.mobile.ui.screens.buildWorkspaceHubItems
import dev.aura.mobile.ui.screens.buildWorkspaceHubState
import dev.aura.mobile.ui.state.formatElapsedCompact
import dev.aura.mobile.ui.state.runningTeamTaskCount
import dev.aura.mobile.ui.screens.workspaceAttentionCount
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class TeamInChatAndWorkspaceTest {
    @Test
    fun onlyTasksAWorkerDoesNowAreCounted() {
        val groups = listOf(
            TeamGroup(id = "sg-1", tasks = listOf(TeamTask(state = "running"), TeamTask(state = "waiting"), TeamTask(state = "done"))),
            TeamGroup(id = "sg-2", tasks = listOf(TeamTask(state = "running"))),
        )
        assertEquals(2, runningTeamTaskCount(groups))
        assertEquals(0, runningTeamTaskCount(emptyList()))
    }

    @Test
    fun theWorkspaceTileSaysHowManyGroupsNeedTheOwner() {
        val hubState = buildWorkspaceHubState(
            AuraUiState(
                team = TeamUiState(
                    groups = listOf(
                        TeamGroup(
                            id = "sg_hub_1",
                            title = "Review",
                            state = "working",
                            needsYou = true,
                        ),
                    ),
                ),
            ),
        )
        assertEquals(1, hubState.teamCount)
        assertTrue(hubState.teamAlert)
        assertEquals("1 need you", hubState.teamStatusLabel)
        assertEquals(1, workspaceAttentionCount(hubState))

        val items = buildWorkspaceHubItems(hubState)
        val teamItem = items.first { it.id == WorkspaceModuleId.TEAM }
        assertTrue(teamItem.isAlert)
        assertEquals("1 need you", teamItem.subtitle)
        assertEquals(1, teamItem.badgeCount)

        val idleHub = buildWorkspaceHubState(AuraUiState())
        val idleItem = buildWorkspaceHubItems(idleHub).first { it.id == WorkspaceModuleId.TEAM }
        assertEquals("Big jobs & personas", idleItem.subtitle)
        assertFalse(idleItem.isAlert)
    }

    @Test
    fun elapsedTimeIsShort() {
        assertEquals("42s", formatElapsedCompact(42L))
        assertEquals("3m 12s", formatElapsedCompact(192L))
        assertEquals("1h 04m", formatElapsedCompact(3840L))
    }
}
