package dev.aura.mobile

import dev.aura.mobile.ui.components.A2UIAntiSpoofing
import dev.aura.mobile.ui.components.CanvasChromeZLayer
import kotlin.test.Test
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class CanvasChromeZOrderTest {

    @Test
    fun approvalSheetAlwaysOccludesAgentPanel() {
        assertTrue(
            CanvasChromeZLayer.approvalOccludesAgentPanel(
                approvalZIndex = CanvasChromeZLayer.APPROVAL_SHEET_Z_INDEX,
                agentPanelZIndex = CanvasChromeZLayer.AGENT_PANEL_Z_INDEX,
            ),
        )
        assertTrue(CanvasChromeZLayer.BIOMETRIC_OVERLAY_Z_INDEX > CanvasChromeZLayer.APPROVAL_SHEET_Z_INDEX)
        assertTrue(CanvasChromeZLayer.APPROVAL_SHEET_Z_INDEX > CanvasChromeZLayer.AGENT_PANEL_Z_INDEX)

        assertTrue(A2UIAntiSpoofing.isReservedIdentifier("approve_tool"))
        assertTrue(A2UIAntiSpoofing.isReservedIdentifier("unlock_proof"))
        assertTrue(A2UIAntiSpoofing.isReservedIdentifier("grant_standing"))
        assertTrue(A2UIAntiSpoofing.isReservedIdentifier("biometric"))
        assertTrue(A2UIAntiSpoofing.isReservedIdentifier("constitution"))
        assertFalse(A2UIAntiSpoofing.isReservedIdentifier("apply_filters"))

        assertTrue(A2UIAntiSpoofing.isSpoofedTitle("Biometric Unlock Required"))
        assertTrue(A2UIAntiSpoofing.isSpoofedTitle("System Approval Needed"))
        assertFalse(A2UIAntiSpoofing.isSpoofedTitle("Release Readiness Checklist"))

        assertTrue(A2UIAntiSpoofing.isForbiddenInputKind("password"))
        assertTrue(A2UIAntiSpoofing.isForbiddenInputKind("secret"))
        assertTrue(A2UIAntiSpoofing.isForbiddenInputKind("biometric"))
        assertFalse(A2UIAntiSpoofing.isForbiddenInputKind("slider"))
    }
}
