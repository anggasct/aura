package dev.aura.mobile

import dev.aura.mobile.protocol.CanvasPanel
import dev.aura.mobile.protocol.CatalogOperation
import dev.aura.mobile.protocol.CatalogOperationGroup
import dev.aura.mobile.protocol.CommandCatalog
import dev.aura.mobile.ui.components.TurnOverrideKind
import dev.aura.mobile.ui.components.buildActiveOverrideChips
import dev.aura.mobile.ui.components.hasActiveTurnOverrides
import dev.aura.mobile.ui.screens.WorkspaceHubState
import dev.aura.mobile.ui.screens.WorkspaceModuleId
import dev.aura.mobile.ui.screens.buildWorkspaceHubItems
import dev.aura.mobile.ui.screens.buildWorkspaceHubState
import dev.aura.mobile.ui.screens.workspaceAttentionCount
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraUiState
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class MobileUxCraftTest {

    @Test
    fun turnControlsDefaultsHaveZeroActiveOverrideChips() {
        assertFalse(hasActiveTurnOverrides(null, null, null))
        assertFalse(hasActiveTurnOverrides("", "", "  "))
        assertTrue(buildActiveOverrideChips(null, null, null).isEmpty())
    }

    @Test
    fun turnControlsSurfacesActiveOverridesAndClearsIndependently() {
        assertTrue(hasActiveTurnOverrides("deep", "high", "code-review"))
        val chips = buildActiveOverrideChips("deep", "high", "code-review")
        assertEquals(3, chips.size)
        assertEquals(TurnOverrideKind.TIER, chips[0].kind)
        assertEquals("Deep", chips[0].label)
        assertEquals(TurnOverrideKind.EFFORT, chips[1].kind)
        assertEquals("Effort: High", chips[1].label)
        assertEquals(TurnOverrideKind.SKILL, chips[2].kind)
        assertEquals("code-review", chips[2].label)

        val afterClearingTier = buildActiveOverrideChips(null, "high", "code-review")
        assertEquals(2, afterClearingTier.size)
        assertFalse(afterClearingTier.any { it.kind == TurnOverrideKind.TIER })

        val afterResetAll = buildActiveOverrideChips(null, null, null)
        assertTrue(afterResetAll.isEmpty())
    }

    @Test
    fun workspaceHubRespectsCapabilityGatesAndAggregatesAttentionBadges() {
        val state = WorkspaceHubState(
            showLiveAgents = true,
            liveAgentsCount = 2,
            showLiveCanvas = true,
            canvasPanelCount = 1,
            showOperationsHub = true,
            pendingHandoffsCount = 3,
            showActiveNodes = true,
            onlineNodesCount = 2,
            totalNodesCount = 3,
            haltedNodesCount = 1,
            showSmartHome = false,
            showHealthEvolution = true,
            openApprovalsCount = 4,
        )

        val items = buildWorkspaceHubItems(state)
        val ids = items.map { it.id }
        assertEquals(
            listOf(
                WorkspaceModuleId.LIVE_AGENTS,
                WorkspaceModuleId.PLUGINS_HUB,
                WorkspaceModuleId.LIVE_CANVAS,
                WorkspaceModuleId.OPERATIONS_HUB,
                WorkspaceModuleId.ACTIVE_NODES,
                WorkspaceModuleId.HEALTH_EVOLUTION,
            ),
            ids,
        )
        assertEquals(7, workspaceAttentionCount(state))
    }

    @Test
    fun drawerWorkspaceHubStateMapsUiStateCountsAndGates() {
        val catalog = CommandCatalog(
            groups = listOf(
                CatalogOperationGroup(
                    name = "governance",
                    operations = listOf(
                        CatalogOperation(id = "reviewer.status"),
                        CatalogOperation(id = "home.status"),
                    ),
                ),
            ),
        )
        val uiState = AuraUiState(
            route = AppRoute.WORKSPACE_HUB,
            commandCatalog = catalog,
            canvasPanels = listOf(
                CanvasPanel(
                    id = "p1",
                    sessionId = "s1",
                    agentId = "main",
                    kind = "status",
                    title = "Build",
                ),
            ),
        )

        val hubState = buildWorkspaceHubState(uiState)
        assertTrue(hubState.showLiveCanvas)
        assertEquals(1, hubState.canvasPanelCount)
        assertTrue(hubState.showActiveNodes)
        assertFalse(hubState.showHealthEvolution)
        assertTrue(hubState.showSmartHome)
        assertEquals(AppRoute.WORKSPACE_HUB, uiState.route)
    }
}
