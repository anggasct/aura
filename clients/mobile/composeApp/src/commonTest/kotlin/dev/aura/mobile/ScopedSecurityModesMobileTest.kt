package dev.aura.mobile

import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.CreateProjectRequest
import dev.aura.mobile.protocol.GovernanceParsers
import dev.aura.mobile.protocol.PatchSessionResponse
import dev.aura.mobile.protocol.ProjectSummary
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.SessionUpdatedPayload
import dev.aura.mobile.protocol.UpdateProjectRequest
import dev.aura.mobile.ui.state.evaluateSandboxExpiry
import dev.aura.mobile.ui.state.formatRemainingCountdown
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class ScopedSecurityModesMobileTest {

    @Test
    fun parseSecurityStatusIncludesSandboxExpiresAt() {
        val raw = buildJsonObject {
            put("approval_mode", "strict")
            put("approval_source", "override")
            put("configured_approval_mode", "auto_safe")
            put("sandbox_mode", "none")
            put("sandbox_source", "override")
            put("configured_sandbox_mode", "enforce")
            put("sandbox_expires_at", "2026-12-21T10:15:00Z")
        }
        val parsed = GovernanceParsers.parseSecurityStatus(raw)
        assertEquals("strict", parsed.approvalMode)
        assertEquals("none", parsed.sandboxMode)
        assertEquals("2026-12-21T10:15:00Z", parsed.sandboxExpiresAt)
    }

    @Test
    fun sessionAndProjectSecurityModelsRoundTrip() {
        val sessionJson = """
            {
              "id": "main/app/sec-1",
              "approval_mode": "bypass",
              "approval_source": "session",
              "approval_mode_override": "bypass",
              "sandbox_mode": "none",
              "sandbox_source": "session",
              "sandbox_mode_override": "none",
              "sandbox_expires_at": "2026-12-21T10:30:00Z"
            }
        """.trimIndent()
        val sess = AuraWireJson.decodeFromString(SessionSummary.serializer(), sessionJson)
        assertEquals("bypass", sess.approvalMode)
        assertEquals("session", sess.approvalSource)
        assertEquals("bypass", sess.approvalModeOverride)
        assertEquals("none", sess.sandboxMode)
        assertEquals("session", sess.sandboxSource)
        assertEquals("none", sess.sandboxModeOverride)
        assertEquals("2026-12-21T10:30:00Z", sess.sandboxExpiresAt)

        val patchResp = AuraWireJson.decodeFromString(
            PatchSessionResponse.serializer(),
            """{"session_id":"main/app/sec-1","approval_mode":"strict","approval_source":"project","sandbox_mode":"enforce","sandbox_source":"session"}""",
        )
        assertEquals("strict", patchResp.approvalMode)
        assertEquals("project", patchResp.approvalSource)
        assertEquals("enforce", patchResp.sandboxMode)

        val wsPayload = AuraWireJson.decodeFromString(
            SessionUpdatedPayload.serializer(),
            """{"session_id":"main/app/sec-1","project_id":"proj_1","approval_mode":"auto_safe","sandbox_mode":"none","sandbox_expires_at":"2026-12-21T11:00:00Z"}""",
        )
        assertEquals("proj_1", wsPayload.projectId)
        assertEquals("auto_safe", wsPayload.approvalMode)
        assertEquals("none", wsPayload.sandboxMode)
        assertEquals("2026-12-21T11:00:00Z", wsPayload.sandboxExpiresAt)

        val projectJson = """{"id":"proj_1","slug":"ops","name":"Ops","default_approval_mode":"strict","default_sandbox_mode":"none"}"""
        val proj = AuraWireJson.decodeFromString(ProjectSummary.serializer(), projectJson)
        assertEquals("strict", proj.defaultApprovalMode)
        assertEquals("none", proj.defaultSandboxMode)

        val createEncoded = AuraWireJson.encodeToString(
            CreateProjectRequest.serializer(),
            CreateProjectRequest(name = "Ops", defaultApprovalMode = "strict", defaultSandboxMode = "none"),
        )
        assertEquals(true, createEncoded.contains("\"default_approval_mode\":\"strict\""))
        assertEquals(true, createEncoded.contains("\"default_sandbox_mode\":\"none\""))

        val updateEncoded = AuraWireJson.encodeToString(
            UpdateProjectRequest.serializer(),
            UpdateProjectRequest(defaultApprovalMode = "bypass", defaultSandboxMode = "enforce"),
        )
        assertEquals(true, updateEncoded.contains("\"default_approval_mode\":\"bypass\""))
        assertEquals(true, updateEncoded.contains("\"default_sandbox_mode\":\"enforce\""))
    }

    @Test
    fun sandboxExpiryCountdownFormatsRemainingTimeAndMarksExpired() {
        val expiresAt = "2026-12-21T11:00:00Z"
        val baseMs = 1_797_850_800_000L

        val fifteenMin = evaluateSandboxExpiry(expiresAt, baseMs - 15L * 60_000L)
        assertTrue(fifteenMin.hasExpiry)
        assertFalse(fifteenMin.isExpired)
        assertEquals("15m", fifteenMin.compactLabel)

        val underOneMin = evaluateSandboxExpiry(expiresAt, baseMs - 40_000L)
        assertTrue(underOneMin.hasExpiry)
        assertFalse(underOneMin.isExpired)
        assertEquals("<1m", underOneMin.compactLabel)

        val expired = evaluateSandboxExpiry(expiresAt, baseMs + 1_000L)
        assertTrue(expired.hasExpiry)
        assertTrue(expired.isExpired)
        assertEquals("", expired.compactLabel)

        val noExpiry = evaluateSandboxExpiry(null, baseMs)
        assertFalse(noExpiry.hasExpiry)
        assertFalse(noExpiry.isExpired)

        assertEquals("1h", formatRemainingCountdown(60L * 60_000L))
        assertEquals("1h 30m", formatRemainingCountdown(90L * 60_000L))
    }
}
