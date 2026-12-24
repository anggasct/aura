package dev.aura.mobile.ui.screens

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.DesktopNodeView
import dev.aura.mobile.protocol.DesktopSessionView
import dev.aura.mobile.protocol.DesktopTargetRect
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.components.IndeterminateProgressBar
import dev.aura.mobile.ui.components.PlatformImagePreview
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AstralCompiledSkillNotice
import dev.aura.mobile.ui.state.AstralNodeDisplayStatus
import dev.aura.mobile.ui.state.AstralRemoteCallbacks
import dev.aura.mobile.ui.state.AstralRemotePreviewState
import dev.aura.mobile.ui.state.AstralRemoteUiState
import dev.aura.mobile.ui.state.AstralSkillReviewState
import dev.aura.mobile.ui.state.displayNameForAstralNode
import dev.aura.mobile.ui.state.extractDesktopApprovalPreviewArtifactId
import dev.aura.mobile.ui.state.extractDesktopApprovalTargetRect
import dev.aura.mobile.ui.state.formatAstralAppLabel
import dev.aura.mobile.ui.state.formatAstralOsLabel
import dev.aura.mobile.ui.state.formatAstralSkillTitle
import dev.aura.mobile.ui.state.isAstralSessionLive
import dev.aura.mobile.ui.state.resolveAstralNodeStatus
import dev.aura.mobile.ui.state.validateAstralSkillName
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors

const val ASTRAL_REMOTE_TITLE: String = "Aura Astral"
const val ASTRAL_EMPTY_MESSAGE: String = "Connect Aura Desktop on your computer to control it from here"
const val ASTRAL_REVIEW_SKILL_CTA: String = "Review & Activate Skill"

@Composable
fun AstralRemoteScreen(
    state: AstralRemoteUiState,
    callbacks: AstralRemoteCallbacks,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val liveSessions = state.sessions.filter { isAstralSessionLive(it.state) }
    val completedSessions = state.sessions.filter { it.state == "completed" }
    val allNodesOff = state.nodes.isNotEmpty() && state.nodes.none { it.astralEnabled }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(c.bg)
            .navigationBarsPadding(),
    ) {
        AuraTopBar(
            title = ASTRAL_REMOTE_TITLE,
            subtitle = when {
                liveSessions.isNotEmpty() -> "${liveSessions.size} live session${if (liveSessions.size == 1) "" else "s"}"
                state.nodes.isNotEmpty() -> "${state.nodes.size} paired computer${if (state.nodes.size == 1) "" else "s"}"
                state.loading -> "Checking your computers..."
                else -> "Remote desktop co-pilot"
            },
            onNavigateBack = callbacks.onBack,
            actions = {
                AuraIconAction(
                    icon = AuraIcons.Retry,
                    contentDescription = "Refresh Aura Astral",
                    onClick = callbacks.onRefresh,
                )
            },
        )

        if (state.loading) {
            IndeterminateProgressBar(
                trackColor = c.surface2,
                fillColor = MaterialTheme.colorScheme.primary,
                modifier = Modifier.fillMaxWidth().height(3.dp),
            )
        }

        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(AuraSpacing.Lg),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            val panicBanner = state.panicBanner
            if (!panicBanner.isNullOrBlank()) {
                item(key = "panic_banner") {
                    AstralNoticeBanner(title = "Global Panic Stop Sent", body = panicBanner, isDanger = true)
                }
            }

            val modeNotice = state.modeNotice
            if (!modeNotice.isNullOrBlank()) {
                item(key = "mode_notice") {
                    AstralNoticeBanner(
                        title = "Confirmation Needed",
                        body = modeNotice,
                        isDanger = false,
                        actionLabel = "Dismiss",
                        onAction = callbacks.onDismissModeNotice,
                    )
                }
            }

            val err = state.error
            if (!err.isNullOrBlank()) {
                item(key = "error_banner") {
                    AstralNoticeBanner(
                        title = "Could not reach Aura Astral",
                        body = err,
                        isDanger = true,
                        actionLabel = "Retry",
                        onAction = callbacks.onRetry,
                    )
                }
            }

            val review = state.activeSkillReview
            if (review != null) {
                item(key = "active_skill_review") {
                    AstralSkillReviewCard(
                        review = review,
                        busy = state.busy,
                        onActivate = callbacks.onActivateReviewedSkill,
                        onDismiss = callbacks.onDismissSkillReview,
                    )
                }
            }

            val compiled = state.lastCompiledSkill
            if (compiled != null && state.activeSkillReview == null) {
                item(key = "compiled_skill_banner") {
                    AstralCompiledSkillBanner(
                        notice = compiled,
                        onReview = { callbacks.onReviewCompiledSkill(compiled.skillId) },
                    )
                }
            }

            if (liveSessions.isNotEmpty() || state.pendingDesktopApprovals.isNotEmpty()) {
                item(key = "panic_bar") {
                    AstralGlobalPanicBar(busy = state.busy, onPanicAll = callbacks.onPanicAll)
                }
            }

            if (state.pendingDesktopApprovals.isNotEmpty()) {
                items(state.pendingDesktopApprovals, key = { "approval_${it.tokenId}" }) { card ->
                    val artId = extractDesktopApprovalPreviewArtifactId(card)
                    val previewBytes = artId.takeIf { it.isNotBlank() }?.let { state.approvalPreviewImages[it] }
                        ?: state.latestPreview?.imageBytes
                    AstralCommitApprovalCard(
                        card = card,
                        previewBytes = previewBytes,
                        busy = state.busy,
                        onApprove = { callbacks.onApproveCommit(card) },
                        onDeny = { callbacks.onDenyCommit(card) },
                    )
                }
            }

            if (state.nodes.isEmpty()) {
                if (state.loading) {
                    item(key = "loading_nodes") {
                        AstralLoadingCard()
                    }
                } else if (state.error.isNullOrBlank()) {
                    item(key = "empty_nodes") {
                        AstralEmptyStateCard(onAddComputer = callbacks.onAddComputer)
                    }
                }
            } else {
                if (allNodesOff) {
                    item(key = "all_nodes_off") {
                        AstralAllOffGuidanceCard(onRefresh = callbacks.onRefresh)
                    }
                }
                item(key = "node_picker_header") {
                    Text(
                        text = "Your Computers",
                        style = MaterialTheme.typography.titleSmall,
                        color = c.ink,
                        fontWeight = FontWeight.SemiBold,
                    )
                }
                items(state.nodes, key = { "node_${it.deviceId}" }) { node ->
                    AstralNodeCard(
                        node = node,
                        status = resolveAstralNodeStatus(node, state.sessions),
                        selected = node.deviceId == state.selectedDeviceId,
                        onClick = { callbacks.onSelectNode(node.deviceId) },
                    )
                }
            }

            if (liveSessions.isNotEmpty()) {
                item(key = "live_sessions_header") {
                    Text(
                        text = "Active Sessions",
                        style = MaterialTheme.typography.titleSmall,
                        color = c.ink,
                        fontWeight = FontWeight.SemiBold,
                    )
                }
                items(liveSessions, key = { "live_${it.id}" }) { session ->
                    val nodeLabel = state.nodes
                        .firstOrNull { it.deviceId == session.deviceId }
                        ?.let(::displayNameForAstralNode)
                        ?: if (session.targetKind == "virtual") "Virtual Desktop" else "Paired Computer"
                    val preview = state.latestPreview?.takeIf { it.sessionId == session.id || it.sessionId.isEmpty() }
                    AstralActiveSessionCard(
                        session = session,
                        nodeLabel = nodeLabel,
                        preview = preview,
                        busy = state.busy,
                        onSwitchMode = { mode -> callbacks.onSwitchMode(session.id, mode) },
                        onTogglePause = { pause -> callbacks.onTogglePause(session.id, pause) },
                        onAbort = { callbacks.onAbortSession(session.id) },
                    )
                }
            }

            if (state.compileSessionId != null) {
                item(key = "compile_form") {
                    AstralCompileSkillForm(
                        name = state.compileDraftName,
                        description = state.compileDraftDescription,
                        busy = state.busy,
                        onNameChange = callbacks.onUpdateCompileName,
                        onDescriptionChange = callbacks.onUpdateCompileDescription,
                        onSubmit = callbacks.onSubmitCompileSkill,
                        onCancel = callbacks.onDismissCompileSkill,
                    )
                }
            }

            if (completedSessions.isNotEmpty()) {
                item(key = "completed_header") {
                    Text(
                        text = "Completed Sessions",
                        style = MaterialTheme.typography.titleSmall,
                        color = c.ink,
                        fontWeight = FontWeight.SemiBold,
                    )
                }
                items(completedSessions, key = { "done_${it.id}" }) { session ->
                    AstralCompletedSessionCard(
                        session = session,
                        busy = state.busy,
                        onCompile = { callbacks.onOpenCompileSkill(session.id) },
                        onReview = { callbacks.onReviewCompiledSkill(session.compiledSkillId) },
                    )
                }
            }
        }
    }
}

@Composable
private fun AstralLoadingCard() {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape)
            .padding(AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
    ) {
        Text(
            text = "Loading your connected computers...",
            style = MaterialTheme.typography.titleSmall,
            color = c.ink,
            fontWeight = FontWeight.SemiBold,
        )
        Text(
            text = "Checking desktop status and active sessions.",
            style = MaterialTheme.typography.bodySmall,
            color = c.ink2,
        )
    }
}

@Composable
private fun AstralNoticeBanner(
    title: String,
    body: String,
    isDanger: Boolean,
    actionLabel: String? = null,
    onAction: (() -> Unit)? = null,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    val bg = if (isDanger) c.dangerBg else c.warnBg
    val accent = if (isDanger) c.danger else c.warn
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(bg)
            .border(1.dp, accent.copy(alpha = 0.4f), shape)
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
    ) {
        Text(text = title, style = MaterialTheme.typography.titleSmall, color = accent, fontWeight = FontWeight.SemiBold)
        Text(text = body, style = MaterialTheme.typography.bodySmall, color = c.ink)
        if (!actionLabel.isNullOrBlank() && onAction != null) {
            OutlinedButton(onClick = onAction) {
                Text(actionLabel)
            }
        }
    }
}

@Composable
private fun AstralGlobalPanicBar(
    busy: Boolean,
    onPanicAll: () -> Unit,
) {
    val c = LocalAuraColors.current
    Button(
        onClick = onPanicAll,
        enabled = !busy,
        colors = ButtonDefaults.buttonColors(
            containerColor = c.danger,
            contentColor = c.primaryFg,
        ),
        modifier = Modifier.fillMaxWidth(),
    ) {
        Text("Panic Stop All Desktops", fontWeight = FontWeight.SemiBold)
    }
}

@Composable
private fun AstralEmptyStateCard(
    onAddComputer: () -> Unit,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape)
            .padding(AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Icon(
            imageVector = AuraIcons.ScreenShare,
            contentDescription = null,
            tint = c.ink2,
            modifier = Modifier.size(AuraIconSize.Lg),
        )
        Text(
            text = ASTRAL_EMPTY_MESSAGE,
            style = MaterialTheme.typography.titleSmall,
            color = c.ink,
            fontWeight = FontWeight.SemiBold,
        )
        Text(
            text = "Install Aura Desktop on your Mac, Windows, or Linux computer, sign in to this server, and choose which apps Aura may assist with.",
            style = MaterialTheme.typography.bodySmall,
            color = c.ink2,
        )
        Spacer(Modifier.height(4.dp))
        Button(onClick = onAddComputer) {
            Text("Add Computer")
        }
    }
}

@Composable
private fun AstralAllOffGuidanceCard(
    onRefresh: () -> Unit,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape)
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Text(
            text = "Aura Astral is turned off on your computers",
            style = MaterialTheme.typography.titleSmall,
            color = c.ink,
            fontWeight = FontWeight.SemiBold,
        )
        Text(
            text = "Open Aura Desktop on your computer, go to Settings → This Device → Aura Astral, choose allowed apps, and turn on Aura Astral.",
            style = MaterialTheme.typography.bodySmall,
            color = c.ink2,
        )
        OutlinedButton(onClick = onRefresh) {
            Text("Check Again")
        }
    }
}

@Composable
private fun AstralNodeCard(
    node: DesktopNodeView,
    status: AstralNodeDisplayStatus,
    selected: Boolean,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    val borderColor = if (selected) MaterialTheme.colorScheme.primary else c.hairline
    val badgeColor = when (status) {
        AstralNodeDisplayStatus.READY, AstralNodeDisplayStatus.ACTIVE -> c.ok
        AstralNodeDisplayStatus.PAUSED, AstralNodeDisplayStatus.SCREEN_LOCKED -> c.warn
        AstralNodeDisplayStatus.ASTRAL_OFF, AstralNodeDisplayStatus.OFFLINE -> c.ink3
    }
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, borderColor, shape)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(AuraSpacing.Md),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(
                text = displayNameForAstralNode(node),
                style = MaterialTheme.typography.titleSmall,
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            val details = buildList {
                val osLabel = formatAstralOsLabel(node.os)
                if (osLabel.isNotBlank()) add(osLabel)
                if (node.allowedAppsCount > 0) add("${node.allowedAppsCount} allowed apps")
                if (node.hasLocalGrounder) add("Local GPU Grounder")
            }.joinToString(" · ")
            Text(
                text = details.ifBlank { "Paired desktop" },
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Text(
            text = status.label,
            style = MaterialTheme.typography.labelMedium,
            color = badgeColor,
            fontWeight = FontWeight.SemiBold,
        )
    }
}

@Composable
private fun AstralActiveSessionCard(
    session: DesktopSessionView,
    nodeLabel: String,
    preview: AstralRemotePreviewState?,
    busy: Boolean,
    onSwitchMode: (String) -> Unit,
    onTogglePause: (Boolean) -> Unit,
    onAbort: () -> Unit,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    val isPaused = session.state.startsWith("paused")
    val isCopilot = session.mode == "copilot"
    val appLabel = formatAstralAppLabel(session.focusedAppId).ifBlank { "Live masked screen" }
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape)
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text(text = nodeLabel, style = MaterialTheme.typography.titleSmall, color = c.ink, fontWeight = FontWeight.SemiBold)
                Text(
                    text = "$appLabel · Step ${session.stepCount}/${session.maxSteps}",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Text(
                text = if (isPaused) "Paused" else if (isCopilot) "Co-Pilot" else "Guide",
                style = MaterialTheme.typography.labelMedium,
                color = if (isPaused) c.warn else c.ok,
                fontWeight = FontWeight.SemiBold,
            )
        }

        AstralCrosshairPreview(
            frameWidth = preview?.frameWidth ?: 1280,
            frameHeight = preview?.frameHeight ?: 800,
            targetRect = preview?.targetRect,
            imageBytes = preview?.imageBytes,
            caption = preview?.stepLabel?.ifBlank { "Live masked screen preview" } ?: "Waiting for live masked frame",
        )

        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
            OutlinedButton(
                onClick = { onSwitchMode(if (isCopilot) "guide" else "copilot") },
                enabled = !busy,
                modifier = Modifier.weight(1f),
            ) {
                Text(if (isCopilot) "Switch to Guide" else "Switch to Co-Pilot")
            }
            OutlinedButton(
                onClick = { onTogglePause(!isPaused) },
                enabled = !busy,
                modifier = Modifier.weight(1f),
            ) {
                Text(if (isPaused) "Resume Aura" else "Take Over")
            }
        }
        OutlinedButton(
            onClick = onAbort,
            enabled = !busy,
            modifier = Modifier.fillMaxWidth(),
        ) {
            Text("Stop This Session")
        }
    }
}

@Composable
fun AstralCrosshairPreview(
    frameWidth: Int,
    frameHeight: Int,
    targetRect: DesktopTargetRect?,
    caption: String,
    modifier: Modifier = Modifier,
    imageBytes: ByteArray? = null,
) {
    val c = LocalAuraColors.current
    val safeW = frameWidth.coerceAtLeast(1).toFloat()
    val safeH = frameHeight.coerceAtLeast(1).toFloat()
    val crosshairColor = c.danger
    Box(
        modifier = modifier
            .fillMaxWidth()
            .height(172.dp)
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.surface2)
            .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md)),
        contentAlignment = Alignment.Center,
    ) {
        if (imageBytes != null && imageBytes.isNotEmpty()) {
            PlatformImagePreview(
                bytes = imageBytes,
                contentDescription = caption,
                modifier = Modifier.fillMaxSize(),
                contentScale = ContentScale.FillBounds,
                maxWidthPx = frameWidth.coerceIn(320, 1280),
                maxHeightPx = frameHeight.coerceIn(200, 800),
            )
        }
        if (targetRect != null && targetRect.isValid) {
            Canvas(modifier = Modifier.fillMaxSize()) {
                val rx = (targetRect.x.toFloat() / safeW).coerceIn(0f, 1f) * size.width
                val ry = (targetRect.y.toFloat() / safeH).coerceIn(0f, 1f) * size.height
                val rw = (targetRect.width.toFloat() / safeW).coerceIn(0.02f, 1f) * size.width
                val rh = (targetRect.height.toFloat() / safeH).coerceIn(0.02f, 1f) * size.height
                val cx = (rx + rw / 2f).coerceIn(0f, size.width)
                val cy = (ry + rh / 2f).coerceIn(0f, size.height)
                drawRect(
                    color = crosshairColor,
                    topLeft = Offset(rx, ry),
                    size = Size(rw, rh),
                    style = Stroke(width = 3f),
                )
                drawLine(crosshairColor, Offset(cx - 18f, cy), Offset(cx + 18f, cy), strokeWidth = 3f)
                drawLine(crosshairColor, Offset(cx, cy - 18f), Offset(cx, cy + 18f), strokeWidth = 3f)
            }
        }
        if (imageBytes == null || imageBytes.isEmpty()) {
            Column(
                modifier = Modifier.padding(AuraSpacing.Sm),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Text(text = caption, style = MaterialTheme.typography.labelMedium, color = c.ink)
                if (targetRect != null && targetRect.isValid) {
                    Text(
                        text = "Target area highlighted",
                        style = MaterialTheme.typography.labelSmall,
                        color = c.danger,
                    )
                }
            }
        }
    }
}

@Composable
private fun AstralCommitApprovalCard(
    card: ApprovalCardView,
    previewBytes: ByteArray?,
    busy: Boolean,
    onApprove: () -> Unit,
    onDeny: () -> Unit,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    val rect = extractDesktopApprovalTargetRect(card)
    val displaySummary = card.cardText
        .lineSequence()
        .filterNot { it.trim().startsWith("target_metadata:") }
        .joinToString("\n")
        .ifBlank { "Confirm desktop action before Aura proceeds" }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.5.dp, c.warn, shape)
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Text(
            text = if (card.unlockRequired) "Biometric Approval Required" else "Owner Approval Required",
            style = MaterialTheme.typography.titleSmall,
            color = c.warn,
            fontWeight = FontWeight.Bold,
        )
        Text(text = displaySummary, style = MaterialTheme.typography.bodySmall, color = c.ink)
        if ((rect != null && rect.isValid) || (previewBytes != null && previewBytes.isNotEmpty())) {
            AstralCrosshairPreview(
                frameWidth = 1280,
                frameHeight = 800,
                targetRect = rect,
                imageBytes = previewBytes,
                caption = "Exact click target before approval",
            )
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
            OutlinedButton(onClick = onDeny, enabled = !busy, modifier = Modifier.weight(1f)) {
                Text("Deny")
            }
            Button(onClick = onApprove, enabled = !busy, modifier = Modifier.weight(1f)) {
                Text(if (card.unlockRequired) "Approve (Biometric)" else "Approve Once")
            }
        }
    }
}

@Composable
private fun AstralCompletedSessionCard(
    session: DesktopSessionView,
    busy: Boolean,
    onCompile: () -> Unit,
    onReview: () -> Unit,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    val title = formatAstralAppLabel(session.focusedAppId).ifBlank {
        if (session.compiledSkillId.isNotBlank()) formatAstralSkillTitle(session.compiledSkillId) else "Completed desktop run"
    }
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape)
            .padding(AuraSpacing.Md),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(
                text = title,
                style = MaterialTheme.typography.titleSmall,
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = "${session.stepCount} recorded step${if (session.stepCount == 1) "" else "s"}",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
            )
        }
        if (session.compiledSkillId.isNotBlank()) {
            OutlinedButton(onClick = onReview, enabled = !busy) {
                Text(ASTRAL_REVIEW_SKILL_CTA)
            }
        } else {
            OutlinedButton(onClick = onCompile, enabled = !busy) {
                Text("Save as Reusable Skill")
            }
        }
    }
}

@Composable
private fun AstralCompileSkillForm(
    name: String,
    description: String,
    busy: Boolean,
    onNameChange: (String) -> Unit,
    onDescriptionChange: (String) -> Unit,
    onSubmit: () -> Unit,
    onCancel: () -> Unit,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    val validation = validateAstralSkillName(name)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, MaterialTheme.colorScheme.primary, shape)
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Text(
            text = "Save as Reusable Skill",
            style = MaterialTheme.typography.titleSmall,
            color = c.ink,
            fontWeight = FontWeight.SemiBold,
        )
        Text(
            text = "Saves only sanitized UI steps (never typed text or passwords) into quarantine so you can review and activate it safely.",
            style = MaterialTheme.typography.bodySmall,
            color = c.ink2,
        )
        OutlinedTextField(
            value = name,
            onValueChange = onNameChange,
            label = { Text("Skill name") },
            supportingText = validation.hint?.let { hintText -> { Text(hintText) } },
            isError = name.isNotBlank() && !validation.isValid,
            singleLine = true,
            modifier = Modifier.fillMaxWidth(),
        )
        OutlinedTextField(
            value = description,
            onValueChange = onDescriptionChange,
            label = { Text("Short description (optional)") },
            singleLine = true,
            modifier = Modifier.fillMaxWidth(),
        )
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
            OutlinedButton(onClick = onCancel, enabled = !busy, modifier = Modifier.weight(1f)) {
                Text("Cancel")
            }
            Button(onClick = onSubmit, enabled = !busy && validation.isValid, modifier = Modifier.weight(1f)) {
                Text("Save for Review")
            }
        }
    }
}

@Composable
private fun AstralCompiledSkillBanner(
    notice: AstralCompiledSkillNotice,
    onReview: () -> Unit,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    val title = formatAstralSkillTitle(notice.skillId)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.ok.copy(alpha = 0.5f), shape)
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Text(
            text = if (notice.alreadyCompiled) "Reusable Skill Already Ready for Review" else "Reusable Skill Saved for Review",
            style = MaterialTheme.typography.titleSmall,
            color = c.ok,
            fontWeight = FontWeight.SemiBold,
        )
        Text(
            text = "$title · ${notice.stepCount} step${if (notice.stepCount == 1) "" else "s"}${if (notice.requiresCommitSteps) " · owner approval preserved on sensitive actions" else ""}",
            style = MaterialTheme.typography.bodySmall,
            color = c.ink,
        )
        Button(onClick = onReview) {
            Text(ASTRAL_REVIEW_SKILL_CTA)
        }
    }
}

@Composable
private fun AstralSkillReviewCard(
    review: AstralSkillReviewState,
    busy: Boolean,
    onActivate: () -> Unit,
    onDismiss: () -> Unit,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    val accent = if (review.findingsCount > 0) c.warn else c.ok
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, accent.copy(alpha = 0.6f), shape)
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Text(
            text = "Review Skill: ${review.displayName}",
            style = MaterialTheme.typography.titleSmall,
            color = c.ink,
            fontWeight = FontWeight.SemiBold,
        )
        if (review.description.isNotBlank()) {
            Text(text = review.description, style = MaterialTheme.typography.bodySmall, color = c.ink2)
        }
        Text(text = review.findingsSummary, style = MaterialTheme.typography.bodySmall, color = accent)
        if (review.requestedCapabilities.isNotEmpty()) {
            Text(
                text = "Permissions requested: ${review.requestedCapabilities.size} desktop control step${if (review.requestedCapabilities.size == 1) "" else "s"}",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
            )
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
            OutlinedButton(onClick = onDismiss, enabled = !busy, modifier = Modifier.weight(1f)) {
                Text("Later")
            }
            Button(
                onClick = onActivate,
                enabled = !busy && review.digest.isNotBlank(),
                modifier = Modifier.weight(1f),
            ) {
                Text("Activate Skill")
            }
        }
    }
}
