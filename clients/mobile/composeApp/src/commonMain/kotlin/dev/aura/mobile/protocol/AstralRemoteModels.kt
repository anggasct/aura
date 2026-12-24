package dev.aura.mobile.protocol

import androidx.compose.runtime.Immutable
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Immutable
@Serializable
data class DesktopTargetRect(
    val x: Int = 0,
    val y: Int = 0,
    val width: Int = 0,
    val height: Int = 0,
) {
    val isValid: Boolean
        get() = width > 0 && height > 0
}

@Immutable
@Serializable
data class DesktopPreviewPoint(
    @SerialName("X") val xUpper: Int? = null,
    @SerialName("Y") val yUpper: Int? = null,
    val x: Int? = null,
    val y: Int? = null,
) {
    val resolvedX: Int
        get() = x ?: xUpper ?: 0

    val resolvedY: Int
        get() = y ?: yUpper ?: 0
}

@Serializable
data class DesktopPreviewFramePayload(
    @SerialName("session_id") val sessionId: String = "",
    val seq: Long = 0,
    @SerialName("media_type") val mediaType: String = "image/jpeg",
    @SerialName("data_b64") val dataB64: String = "",
    val width: Int = 1280,
    val height: Int = 800,
    val crosshair: DesktopPreviewPoint? = null,
    @SerialName("step_label") val stepLabel: String = "",
    @SerialName("captured_at") val capturedAt: String = "",
)

@Serializable
data class DesktopSessionStatePayload(
    @SerialName("session_id") val sessionId: String = "",
    val state: String = "",
    val reason: String = "",
)

@Immutable
@Serializable
data class DesktopNodeView(
    @SerialName("device_id") val deviceId: String,
    @SerialName("display_name") val displayName: String = "",
    val os: String = "",
    val online: Boolean = false,
    @SerialName("astral_enabled") val astralEnabled: Boolean = false,
    @SerialName("screen_unlocked") val screenUnlocked: Boolean = false,
    @SerialName("active_session_id") val activeSessionId: String = "",
    @SerialName("active_mode") val activeMode: String = "",
    @SerialName("allowed_apps_count") val allowedAppsCount: Int = 0,
    @SerialName("has_local_grounder") val hasLocalGrounder: Boolean = false,
)

@Serializable
data class DesktopNodesResponse(
    val nodes: List<DesktopNodeView> = emptyList(),
)

@Immutable
@Serializable
data class DesktopSessionView(
    val id: String,
    @SerialName("target_kind") val targetKind: String = "virtual",
    val mode: String = "guide",
    val state: String = "active",
    @SerialName("device_id") val deviceId: String = "",
    @SerialName("focused_app_id") val focusedAppId: String = "",
    @SerialName("step_count") val stepCount: Int = 0,
    @SerialName("max_steps") val maxSteps: Int = 50,
    @SerialName("compiled_skill_id") val compiledSkillId: String = "",
    @SerialName("started_at") val startedAt: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
)

@Serializable
data class DesktopSessionsResponse(
    val sessions: List<DesktopSessionView> = emptyList(),
)

@Serializable
data class DesktopSessionModeRequest(
    val mode: String,
)

@Immutable
@Serializable
data class DesktopSessionModeResponse(
    @SerialName("session_id") val sessionId: String = "",
    val mode: String = "",
    val state: String = "",
    @SerialName("approval_token_id") val approvalTokenId: String = "",
    @SerialName("requested_mode") val requestedMode: String = "",
)

@Serializable
data class DesktopCompileSkillRequest(
    @SerialName("skill_name") val skillName: String,
    val description: String = "",
    @SerialName("force_new") val forceNew: Boolean = false,
)

@Immutable
@Serializable
data class DesktopCompileSkillResponse(
    @SerialName("skill_id") val skillId: String,
    @SerialName("quarantine_status") val quarantineStatus: String = "quarantined",
    @SerialName("step_count") val stepCount: Int = 0,
    @SerialName("parameterized_inputs") val parameterizedInputs: List<String> = emptyList(),
    @SerialName("requires_commit_steps") val requiresCommitSteps: Boolean = false,
    @SerialName("already_compiled") val alreadyCompiled: Boolean = false,
)

@Immutable
@Serializable
data class DesktopPanicAllResponse(
    @SerialName("aborted_session_ids") val abortedSessionIds: List<String> = emptyList(),
    @SerialName("aborted_count") val abortedCount: Int = 0,
)
