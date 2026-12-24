package dev.aura.mobile.ui.state

import androidx.compose.runtime.Immutable
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.DesktopCompileSkillResponse
import dev.aura.mobile.protocol.DesktopNodeView
import dev.aura.mobile.protocol.DesktopPreviewFramePayload
import dev.aura.mobile.protocol.DesktopSessionView
import dev.aura.mobile.protocol.DesktopTargetRect
import io.ktor.util.decodeBase64Bytes
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonPrimitive

enum class AstralNodeDisplayStatus(val label: String) {
    READY("Ready"),
    ACTIVE("Astral Active"),
    PAUSED("Paused"),
    SCREEN_LOCKED("Screen Locked"),
    ASTRAL_OFF("Astral Off"),
    OFFLINE("Offline"),
}

@Immutable
data class AstralRemotePreviewState(
    val sessionId: String = "",
    val frameWidth: Int = 1280,
    val frameHeight: Int = 800,
    val seq: Long = 0,
    val stepLabel: String = "",
    val targetRect: DesktopTargetRect? = null,
    val previewArtifactId: String = "",
    val imageBytes: ByteArray? = null,
) {
    override fun equals(other: Any?): Boolean {
        if (this === other) return true
        if (other !is AstralRemotePreviewState) return false
        return sessionId == other.sessionId &&
            frameWidth == other.frameWidth &&
            frameHeight == other.frameHeight &&
            seq == other.seq &&
            stepLabel == other.stepLabel &&
            targetRect == other.targetRect &&
            previewArtifactId == other.previewArtifactId &&
            ((imageBytes == null && other.imageBytes == null) ||
                (imageBytes != null && other.imageBytes != null && imageBytes.contentEquals(other.imageBytes)))
    }

    override fun hashCode(): Int {
        var result = sessionId.hashCode()
        result = 31 * result + frameWidth
        result = 31 * result + frameHeight
        result = 31 * result + seq.hashCode()
        result = 31 * result + stepLabel.hashCode()
        result = 31 * result + (targetRect?.hashCode() ?: 0)
        result = 31 * result + previewArtifactId.hashCode()
        result = 31 * result + (imageBytes?.contentHashCode() ?: 0)
        return result
    }
}

@Immutable
data class AstralCompiledSkillNotice(
    val sessionId: String,
    val skillId: String,
    val stepCount: Int,
    val parameterizedInputs: List<String> = emptyList(),
    val requiresCommitSteps: Boolean = false,
    val alreadyCompiled: Boolean = false,
)

@Immutable
data class AstralSkillReviewState(
    val skillId: String,
    val displayName: String,
    val description: String = "",
    val digest: String = "",
    val requestedCapabilities: List<String> = emptyList(),
    val findingsCount: Int = 0,
    val findingsSummary: String = "",
    val taintSource: String = "",
)

@Immutable
data class AstralSkillNameValidation(
    val normalizedSlug: String,
    val isValid: Boolean,
    val hint: String? = null,
)

@Immutable
data class AstralRemoteUiState(
    val loading: Boolean = false,
    val busy: Boolean = false,
    val error: String? = null,
    val nodes: List<DesktopNodeView> = emptyList(),
    val sessions: List<DesktopSessionView> = emptyList(),
    val selectedDeviceId: String = "",
    val pendingDesktopApprovals: List<ApprovalCardView> = emptyList(),
    val latestPreview: AstralRemotePreviewState? = null,
    val approvalPreviewImages: Map<String, ByteArray> = emptyMap(),
    val lastCompiledSkill: AstralCompiledSkillNotice? = null,
    val activeSkillReview: AstralSkillReviewState? = null,
    val compileSessionId: String? = null,
    val compileDraftName: String = "",
    val compileDraftDescription: String = "",
    val modeNotice: String? = null,
    val panicBanner: String? = null,
)

@Immutable
data class AstralRemoteCallbacks(
    val onBack: () -> Unit = {},
    val onRefresh: () -> Unit = {},
    val onRetry: () -> Unit = {},
    val onAddComputer: () -> Unit = {},
    val onSelectNode: (String) -> Unit = {},
    val onSwitchMode: (String, String) -> Unit = { _, _ -> },
    val onTogglePause: (String, Boolean) -> Unit = { _, _ -> },
    val onAbortSession: (String) -> Unit = {},
    val onPanicAll: () -> Unit = {},
    val onApproveCommit: (ApprovalCardView) -> Unit = {},
    val onDenyCommit: (ApprovalCardView) -> Unit = {},
    val onOpenCompileSkill: (String) -> Unit = {},
    val onDismissCompileSkill: () -> Unit = {},
    val onUpdateCompileName: (String) -> Unit = {},
    val onUpdateCompileDescription: (String) -> Unit = {},
    val onSubmitCompileSkill: () -> Unit = {},
    val onReviewCompiledSkill: (String) -> Unit = {},
    val onActivateReviewedSkill: () -> Unit = {},
    val onDismissSkillReview: () -> Unit = {},
    val onDismissModeNotice: () -> Unit = {},
)

private val rawDeviceIdPattern = Regex("^[a-z0-9]{12}$")
private val validSkillSlugPattern = Regex("^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$")

fun displayNameForAstralNode(node: DesktopNodeView): String {
    val trimmed = node.displayName.trim()
    val rawId = node.deviceId.trim()
    val looksRawId = trimmed.isEmpty() ||
        rawDeviceIdPattern.matches(trimmed) ||
        (rawId.isNotEmpty() && trimmed.equals(rawId, ignoreCase = true))
    if (!looksRawId) {
        return trimmed
    }
    val osLabel = formatAstralOsLabel(node.os)
    return if (osLabel.isNotBlank()) "$osLabel Computer" else "Paired Computer"
}

fun formatAstralOsLabel(rawOs: String): String = when (rawOs.trim().lowercase()) {
    "darwin", "macos" -> "macOS"
    "windows", "win32" -> "Windows"
    "linux" -> "Linux"
    else -> rawOs.trim().replaceFirstChar { it.uppercase() }
}

fun formatAstralAppLabel(rawAppId: String): String {
    val trimmed = rawAppId.trim()
    if (trimmed.isEmpty()) return ""
    val leaf = trimmed.substringAfterLast('.').substringAfterLast('/')
    if (leaf.isBlank()) return ""
    return leaf.replace('-', ' ').replace('_', ' ')
        .split(' ')
        .filter { it.isNotBlank() }
        .joinToString(" ") { part -> part.replaceFirstChar { it.uppercase() } }
}

fun formatAstralSkillTitle(skillId: String): String {
    val slug = skillId.trim()
        .substringAfterLast('/')
        .substringBefore('@')
        .trim()
    if (slug.isEmpty()) return "Saved Desktop Skill"
    return slug.split('-', '_')
        .filter { it.isNotBlank() }
        .joinToString(" ") { word -> word.replaceFirstChar { it.uppercase() } }
}

fun validateAstralSkillName(raw: String): AstralSkillNameValidation {
    val trimmed = raw.trim()
    if (trimmed.isEmpty()) {
        return AstralSkillNameValidation("", isValid = false, hint = "Enter a short name for this skill")
    }
    val normalized = trimmed
        .lowercase()
        .replace(Regex("[^a-z0-9-]+"), "-")
        .replace(Regex("-{2,}"), "-")
        .trim('-')
    if (normalized.length < 2) {
        return AstralSkillNameValidation(normalized, isValid = false, hint = "Use at least 2 letters or numbers")
    }
    if (normalized.length > 64 || !validSkillSlugPattern.matches(normalized) || "--" in normalized) {
        return AstralSkillNameValidation(normalized, isValid = false, hint = "Use letters, numbers, and single hyphens (max 64 characters)")
    }
    val hint = if (normalized != trimmed) "Will be saved as \"$normalized\"" else null
    return AstralSkillNameValidation(normalized, isValid = true, hint = hint)
}

fun friendlyAstralError(rawMessage: String?): String {
    val msg = rawMessage?.trim().orEmpty()
    val lower = msg.lowercase()
    return when {
        msg.isEmpty() -> "Could not connect to your Aura server. Check your connection and try again."
        "timeout" in lower || "connect" in lower || "network" in lower || "unreachable" in lower ->
            "Could not reach your Aura server. Check your network connection and try again."
        "unauthorized" in lower || "forbidden" in lower || "capability" in lower ->
            "This device does not have permission for remote desktop control yet."
        "not_completed" in lower ->
            "Finish or stop this session before saving it as a reusable skill."
        "already_compiled" in lower ->
            "This session was already saved as a reusable skill."
        "busy" in lower ->
            "That computer already has an active Aura Astral session."
        "locked" in lower ->
            "Unlock your computer screen before starting interactive control."
        else -> "Something went wrong while updating Aura Astral. Please try again."
    }
}

fun resolveAstralNodeStatus(
    node: DesktopNodeView,
    sessions: List<DesktopSessionView> = emptyList(),
): AstralNodeDisplayStatus {
    val activeSession = sessions.firstOrNull {
        it.deviceId == node.deviceId && isAstralSessionLive(it.state)
    }
    if (activeSession != null) {
        return if (activeSession.state.startsWith("paused")) {
            AstralNodeDisplayStatus.PAUSED
        } else {
            AstralNodeDisplayStatus.ACTIVE
        }
    }
    if (node.activeSessionId.isNotBlank()) {
        return AstralNodeDisplayStatus.ACTIVE
    }
    if (!node.online) {
        return AstralNodeDisplayStatus.OFFLINE
    }
    if (!node.astralEnabled) {
        return AstralNodeDisplayStatus.ASTRAL_OFF
    }
    if (!node.screenUnlocked) {
        return AstralNodeDisplayStatus.SCREEN_LOCKED
    }
    return AstralNodeDisplayStatus.READY
}

fun isAstralSessionLive(state: String): Boolean =
    state == "starting" ||
        state == "active" ||
        state == "paused_owner" ||
        state == "paused_doom_loop" ||
        state == "paused_unexpected_dialog"

fun isDesktopApprovalCard(card: ApprovalCardView): Boolean {
    if (card.state != "pending" && card.state != "opening") {
        return false
    }
    return card.toolName.startsWith("desktop.") || card.toolName.startsWith("aura_desktop_")
}

fun filterPendingDesktopApprovals(approvals: List<ApprovalCardView>): List<ApprovalCardView> =
    approvals.filter(::isDesktopApprovalCard)

@Serializable
private data class ApprovalTargetMetadataEnvelope(
    @SerialName("preview_artifact_id") val previewArtifactId: String = "",
    @SerialName("target_rect") val targetRect: DesktopTargetRect? = null,
)

private fun parseTargetMetadataLine(cardText: String): ApprovalTargetMetadataEnvelope? {
    for (line in cardText.lineSequence()) {
        val trimmed = line.trim()
        if (!trimmed.startsWith("target_metadata:")) continue
        val raw = trimmed.removePrefix("target_metadata:").trim()
        if (raw.isEmpty()) continue
        val decoded = runCatching {
            AuraWireJson.decodeFromString(ApprovalTargetMetadataEnvelope.serializer(), raw)
        }.getOrNull()
        if (decoded != null) return decoded
    }
    return null
}

fun extractDesktopApprovalTargetRect(card: ApprovalCardView): DesktopTargetRect? {
    val direct = card.targetRect
    if (direct != null && direct.isValid) {
        return direct
    }
    val parsed = parseTargetMetadataLine(card.cardText)?.targetRect
    return parsed?.takeIf { it.isValid }
}

fun extractDesktopApprovalPreviewArtifactId(card: ApprovalCardView): String {
    val direct = card.previewArtifactId?.trim().orEmpty()
    if (direct.isNotEmpty()) return direct
    return parseTargetMetadataLine(card.cardText)?.previewArtifactId?.trim().orEmpty()
}

fun parseDesktopPreviewFrame(payload: JsonElement?): AstralRemotePreviewState? {
    if (payload == null) return null
    val frame = runCatching {
        AuraWireJson.decodeFromJsonElement(DesktopPreviewFramePayload.serializer(), payload)
    }.getOrNull() ?: return null
    val bytes = frame.dataB64.trim().takeIf { it.isNotEmpty() }?.let { raw ->
        runCatching { raw.decodeBase64Bytes() }.getOrNull()
    }
    val rect = frame.crosshair?.let { pt ->
        val boxW = (frame.width / 16).coerceIn(36, 96)
        val boxH = (frame.height / 16).coerceIn(28, 72)
        DesktopTargetRect(
            x = (pt.resolvedX - boxW / 2).coerceAtLeast(0),
            y = (pt.resolvedY - boxH / 2).coerceAtLeast(0),
            width = boxW,
            height = boxH,
        )
    }
    return AstralRemotePreviewState(
        sessionId = frame.sessionId,
        frameWidth = frame.width.coerceAtLeast(1),
        frameHeight = frame.height.coerceAtLeast(1),
        seq = frame.seq,
        stepLabel = frame.stepLabel,
        targetRect = rect,
        imageBytes = bytes,
    )
}

fun parseSkillsReviewPayload(fallbackSkillId: String, data: JsonElement?): AstralSkillReviewState {
    val obj = data as? JsonObject
    val id = (obj?.get("id") as? JsonPrimitive)?.contentOrNull?.takeIf { it.isNotBlank() } ?: fallbackSkillId
    val name = (obj?.get("name") as? JsonPrimitive)?.contentOrNull?.takeIf { it.isNotBlank() }
    val description = (obj?.get("description") as? JsonPrimitive)?.contentOrNull.orEmpty()
    val digest = (obj?.get("digest") as? JsonPrimitive)?.contentOrNull.orEmpty()
    val taintSource = (obj?.get("authored_taint_source") as? JsonPrimitive)?.contentOrNull.orEmpty()
    val requested = (obj?.get("requested") as? JsonArray)
        ?.mapNotNull { (it as? JsonPrimitive)?.contentOrNull?.takeIf { s -> s.isNotBlank() } }
        ?: emptyList()
    val findingsArr = obj?.get("findings") as? JsonArray
    val findingsCount = findingsArr?.size ?: 0
    val findingsSummary = when {
        findingsCount == 0 -> "Security scan passed with no issues found."
        findingsCount == 1 -> "1 security review note detected — inspect carefully before activating."
        else -> "$findingsCount security review notes detected — inspect carefully before activating."
    }
    return AstralSkillReviewState(
        skillId = id,
        displayName = formatAstralSkillTitle(name ?: id),
        description = description,
        digest = digest,
        requestedCapabilities = requested,
        findingsCount = findingsCount,
        findingsSummary = findingsSummary,
        taintSource = taintSource,
    )
}

fun suggestAstralSkillSlug(focusedAppId: String): String {
    val cleaned = focusedAppId
        .substringAfterLast('.')
        .lowercase()
        .replace(Regex("[^a-z0-9]+"), "-")
        .trim('-')
        .replace(Regex("-{2,}"), "-")
    return if (cleaned.length >= 2) "$cleaned-workflow" else "desktop-workflow"
}

fun DesktopCompileSkillResponse.toNotice(sessionId: String): AstralCompiledSkillNotice =
    AstralCompiledSkillNotice(
        sessionId = sessionId,
        skillId = skillId,
        stepCount = stepCount,
        parameterizedInputs = parameterizedInputs,
        requiresCommitSteps = requiresCommitSteps,
        alreadyCompiled = alreadyCompiled,
    )
