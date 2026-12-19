package dev.aura.mobile.ui.screens

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.avatar.AvatarCanvasView
import dev.aura.mobile.avatar.AvatarDisplayScope
import dev.aura.mobile.avatar.AvatarPresetId
import dev.aura.mobile.avatar.AvatarProfile
import dev.aura.mobile.avatar.AvatarRuntimeSignals
import dev.aura.mobile.avatar.AvatarStateMachine
import dev.aura.mobile.avatar.AvatarSurface
import dev.aura.mobile.avatar.AvatarVisemeWeights
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.TalkBackend
import dev.aura.mobile.protocol.TalkCaptionEntry
import dev.aura.mobile.protocol.TalkMode
import dev.aura.mobile.protocol.TalkPhase
import dev.aura.mobile.protocol.TalkPreferences
import dev.aura.mobile.protocol.TalkTtsMode
import dev.aura.mobile.protocol.TalkVisionSource
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraModalBottomSheet
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.PlatformBackHandler
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.formatApprovalCountLabel
import dev.aura.mobile.ui.state.formatToolDisplayName
import dev.aura.mobile.ui.state.stripMarkdownForCaptions
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlin.math.PI
import kotlin.math.sin

private val ZeroRmsFlow: StateFlow<Float> = MutableStateFlow(0f)

private val WaveformEnvelope: FloatArray = floatArrayOf(
    0.22f, 0.34f, 0.46f, 0.58f, 0.70f, 0.80f, 0.88f, 0.94f, 0.98f, 1.0f,
    1.0f,
    1.0f, 0.98f, 0.94f, 0.88f, 0.80f, 0.70f, 0.58f, 0.46f, 0.34f, 0.22f,
)

@Composable
fun VoiceOverlayScreen(
    state: AuraUiState,
    micRmsFlow: StateFlow<Float> = ZeroRmsFlow,
    playbackRmsFlow: StateFlow<Float> = ZeroRmsFlow,
    onToggleMute: () -> Unit,
    onToggleStandby: () -> Unit,
    onPrimaryTalkAction: () -> Unit,
    onCancelTurn: () -> Unit,
    onEndTalk: () -> Unit,
    onInspectApproval: () -> Unit,
    onInspectCanvas: () -> Unit,
    onSelectTalkMode: (TalkMode) -> Unit,
    onUpdateTalkPreferences: ((TalkPreferences) -> TalkPreferences) -> Unit,
    onRequestMicPermission: () -> Unit = {},
    onOpenAppSettings: () -> Unit = {},
    onToggleCamera: () -> Unit = {},
    onFlipCamera: () -> Unit = {},
    onToggleScreenShare: () -> Unit = {},
    onStopVision: () -> Unit = {},
    onCancelTalkWorker: (String) -> Unit = {},
    avatarProfile: AvatarProfile = AvatarProfile(),
    cameraPreviewSlot: @Composable (useFrontCamera: Boolean, onFrame: (ByteArray, Int, Int, Byte) -> Unit) -> Unit = { _, _ -> },
    onVideoFrameCaptured: (ByteArray, Int, Int, Byte) -> Unit = { _, _, _, _ -> },
) {
    val c = LocalAuraColors.current
    val haptics = LocalHapticFeedback.current
    val talk = state.talk
    val prefs = state.talkPreferences
    var showTalkSettings by remember { mutableStateOf(false) }

    PlatformBackHandler(enabled = showTalkSettings) {
        showTalkSettings = false
    }

    val (phaseLabel, phaseDotColor) = when {
        state.connectionState != RealtimeConnectionState.CONNECTED -> "Connecting…" to c.warn
        !talk.micPermissionGranted -> "Microphone access needed" to c.warn
        talk.muted -> "Muted" to c.ink3
        talk.standby -> "Standby · Say \"${prefs.normalizedWakePhrase()}\"" to c.ink2
        talk.isSpeaking -> "Speaking" to c.ok
        talk.phase == TalkPhase.WORKING -> "Working" to c.warn
        talk.phase == TalkPhase.THINKING -> "Thinking…" to c.ink2
        else -> "Listening" to c.ok
    }

    val personaLabel = if (state.activePersona.equals("main", ignoreCase = true)) {
        "Aura"
    } else {
        "Aura · ${state.activePersonaDisplayName}"
    }

    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg),
    ) {
        Column(
            modifier = Modifier
                .fillMaxSize()
                .statusBarsPadding()
                .navigationBarsPadding()
                .padding(horizontal = 16.dp),
            verticalArrangement = Arrangement.SpaceBetween,
        ) {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 52.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Text(
                        text = personaLabel,
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                        color = c.ink2,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f),
                    )

                    Row(
                        modifier = Modifier
                            .heightIn(min = 48.dp)
                            .clip(CircleShape)
                            .clickable(role = Role.Button) { showTalkSettings = true }
                            .padding(vertical = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Row(
                            modifier = Modifier
                                .clip(CircleShape)
                                .background(c.surface)
                                .border(1.dp, c.hairline, CircleShape)
                                .padding(horizontal = 12.dp, vertical = 7.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(7.dp),
                        ) {
                            Box(
                                modifier = Modifier
                                    .size(6.dp)
                                    .clip(CircleShape)
                                    .background(phaseDotColor),
                            )
                            Text(
                                text = talk.modePillLabel,
                                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.Medium),
                                color = c.ink,
                                maxLines = 1,
                            )
                            Icon(
                                imageVector = AuraIcons.Sliders,
                                contentDescription = "Talk settings",
                                tint = c.ink3,
                                modifier = Modifier.size(13.dp),
                            )
                        }
                    }

                    IconButton(onClick = onEndTalk, modifier = Modifier.size(48.dp)) {
                        Icon(
                            imageVector = AuraIcons.ChevronDown,
                            contentDescription = "Close Talk Mode",
                            tint = c.ink2,
                            modifier = Modifier.size(20.dp),
                        )
                    }
                }

                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    val isCameraLive = talk.visionSource == TalkVisionSource.CAMERA_BACK || talk.visionSource == TalkVisionSource.CAMERA_FRONT
                    val isScreenLive = talk.visionSource == TalkVisionSource.SCREEN
                    if (isCameraLive || isScreenLive || talk.visionTainted) {
                        val visionLabel = when {
                            isCameraLive -> "Camera live · External visual input"
                            isScreenLive -> "Screen live · External visual input"
                            else -> "Session tainted by live vision"
                        }
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Md))
                                .background(if (isCameraLive || isScreenLive) c.warnBg else c.surface)
                                .border(
                                    1.dp,
                                    if (isCameraLive || isScreenLive) c.warn else c.hairlineStrong,
                                    RoundedCornerShape(AuraRadius.Md),
                                )
                                .padding(horizontal = 12.dp, vertical = 8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Box(
                                modifier = Modifier
                                    .size(7.dp)
                                    .clip(CircleShape)
                                    .background(if (isCameraLive || isScreenLive) c.danger else c.warn),
                            )
                            Text(
                                text = visionLabel,
                                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.Medium),
                                color = if (isCameraLive || isScreenLive) c.warn else c.ink2,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f),
                            )
                            if (isCameraLive) {
                                Box(
                                    modifier = Modifier
                                        .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                        .clip(RoundedCornerShape(AuraRadius.Sm))
                                        .clickable(role = Role.Button, onClick = onFlipCamera)
                                        .padding(horizontal = 8.dp),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Icon(AuraIcons.CameraFlip, contentDescription = "Flip camera", tint = c.ink, modifier = Modifier.size(16.dp))
                                }
                            }
                            if (isCameraLive || isScreenLive) {
                                AuraActionButton(
                                    label = "Stop",
                                    variant = AuraButtonVariant.Destructive,
                                    dense = true,
                                    onClick = onStopVision,
                                )
                            }
                        }
                    }

                    if (talk.activeWorkers.isNotEmpty()) {
                        talk.activeWorkers.forEach { worker ->
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(AuraRadius.Md))
                                    .background(c.surface)
                                    .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                                    .padding(start = 12.dp, end = 6.dp, top = 6.dp, bottom = 6.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                Box(
                                    modifier = Modifier
                                        .size(7.dp)
                                        .clip(CircleShape)
                                        .background(c.warn),
                                )
                                Column(modifier = Modifier.weight(1f)) {
                                    Text(
                                        text = formatToolDisplayName(worker.toolName),
                                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                        color = c.ink,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                    if (worker.summary.isNotBlank()) {
                                        Text(
                                            text = worker.summary,
                                            style = MaterialTheme.typography.labelSmall,
                                            color = c.ink3,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                        )
                                    }
                                }
                                Box(
                                    modifier = Modifier
                                        .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                        .clip(RoundedCornerShape(AuraRadius.Sm))
                                        .clickable(role = Role.Button) { onCancelTalkWorker(worker.callId) }
                                        .padding(horizontal = 10.dp),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Text("Cancel", style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold), color = c.danger)
                                }
                            }
                        }
                    }

                    AnimatedVisibility(
                        visible = talk.workRunning && talk.activeWorkers.isEmpty(),
                        enter = fadeIn(tween(180)),
                        exit = fadeOut(tween(160)),
                    ) {
                        val toolText = if (talk.activeTool.isBlank()) {
                            "Working on task"
                        } else {
                            formatToolDisplayName(talk.activeTool)
                        }
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Md))
                                .background(c.surface)
                                .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                                .padding(horizontal = 12.dp, vertical = 8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Box(
                                modifier = Modifier
                                    .size(7.dp)
                                    .clip(CircleShape)
                                    .background(c.warn),
                            )
                            Text(
                                text = "$toolText · work continues",
                                style = MaterialTheme.typography.labelMedium,
                                color = c.ink,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }

                    if (state.openApprovalsCount > 0 || state.activeCanvasCount > 0) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            if (state.openApprovalsCount > 0) {
                                ContinuityBadge(
                                    icon = AuraIcons.Shield,
                                    label = formatApprovalCountLabel(state.openApprovalsCount),
                                    accent = c.warn,
                                    bg = c.warnBg,
                                    onClick = onInspectApproval,
                                    modifier = Modifier.weight(1f),
                                )
                            }
                            if (state.activeCanvasCount > 0) {
                                val canvasLabel = if (state.activeCanvasCount == 1) {
                                    "1 canvas"
                                } else {
                                    "${state.activeCanvasCount} canvases"
                                }
                                ContinuityBadge(
                                    icon = AuraIcons.Layers,
                                    label = canvasLabel,
                                    accent = c.ink,
                                    bg = c.surface,
                                    onClick = onInspectCanvas,
                                    modifier = Modifier.weight(1f),
                                )
                            }
                        }
                    }

                    val noticeText = when {
                        !talk.micPermissionGranted -> "Microphone permission is required for Talk Mode."
                        !talk.lastError.isNullOrBlank() -> talk.lastError
                        !talk.fallbackNotice.isNullOrBlank() -> talk.fallbackNotice
                        !talk.deviceSpeechAvailable -> "On-device speech recognition is unavailable on this device."
                        else -> null
                    }
                    if (!noticeText.isNullOrBlank()) {
                        val isWarning = !talk.micPermissionGranted || !talk.lastError.isNullOrBlank() || !talk.deviceSpeechAvailable
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Md))
                                .background(if (isWarning) c.warnBg else c.surface)
                                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                                .padding(horizontal = 12.dp, vertical = 8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Text(
                                text = noticeText,
                                style = MaterialTheme.typography.labelMedium,
                                color = if (isWarning) c.warn else c.ink2,
                                maxLines = 2,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f),
                            )
                            if (!talk.micPermissionGranted) {
                                Row(
                                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    modifier = Modifier.padding(start = 6.dp),
                                ) {
                                    Box(
                                        modifier = Modifier
                                            .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                            .clip(RoundedCornerShape(AuraRadius.Sm))
                                            .clickable(role = Role.Button, onClick = onRequestMicPermission)
                                            .padding(horizontal = 8.dp),
                                        contentAlignment = Alignment.Center,
                                    ) {
                                        Text(
                                            text = "Grant",
                                            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                            color = c.ink,
                                        )
                                    }
                                    Box(
                                        modifier = Modifier
                                            .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                            .clip(RoundedCornerShape(AuraRadius.Sm))
                                            .clickable(role = Role.Button, onClick = onOpenAppSettings)
                                            .padding(horizontal = 8.dp),
                                        contentAlignment = Alignment.Center,
                                    ) {
                                        Text(
                                            text = "Settings",
                                            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                            color = c.ink2,
                                        )
                                    }
                                }
                            }
                        }
                    }
                }
            }

            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .weight(1f)
                    .padding(vertical = 12.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(16.dp),
            ) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(top = 10.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    val avatarStateMachine = remember { AvatarStateMachine() }
                    val avatarPresence = avatarStateMachine.reduce(
                        AvatarRuntimeSignals(
                            talkPhase = talk.phase,
                            isPlaybackActive = talk.isSpeaking || talk.deviceTtsSpeaking,
                            activeWorkerCount = talk.activeWorkers.size + if (talk.workRunning && talk.activeWorkers.isEmpty()) 1 else 0,
                            pendingApprovalCount = state.openApprovalsCount,
                            hasActiveError = !talk.lastError.isNullOrBlank(),
                        ),
                    )
                    if (avatarProfile.presetId != AvatarPresetId.NONE && avatarProfile.displayScope != AvatarDisplayScope.OFF) {
                        val activeRms by (if (talk.isSpeaking) playbackRmsFlow else micRmsFlow).collectAsState()
                        AvatarCanvasView(
                            profile = avatarProfile,
                            presenceState = avatarPresence.state,
                            visemeWeights = AvatarVisemeWeights(
                                rms = activeRms,
                                openJaw = (activeRms * 0.85f).coerceIn(0f, 1f),
                            ),
                            surface = AvatarSurface.TALK,
                            size = 160.dp,
                        )
                    } else {
                        IsolatedReactiveTalkWaveform(
                            phase = talk.phase,
                            isSpeaking = talk.isSpeaking,
                            isMuted = talk.muted,
                            isStandby = talk.standby,
                            isDeviceTtsSpeaking = talk.deviceTtsSpeaking,
                            micRmsFlow = micRmsFlow,
                            playbackRmsFlow = playbackRmsFlow,
                        )
                    }
                    Text(
                        text = phaseLabel,
                        style = MaterialTheme.typography.labelMedium,
                        color = c.ink3,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }

                val cameraLive = talk.visionSource == TalkVisionSource.CAMERA_BACK || talk.visionSource == TalkVisionSource.CAMERA_FRONT
                if (cameraLive && talk.cameraPermissionGranted) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(176.dp)
                            .clip(RoundedCornerShape(AuraRadius.Lg))
                            .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Lg)),
                    ) {
                        cameraPreviewSlot(
                            talk.visionSource == TalkVisionSource.CAMERA_FRONT,
                            onVideoFrameCaptured,
                        )
                    }
                }

                TalkCaptionStream(
                    captions = talk.captions,
                    partialUserText = talk.partialUserText,
                    partialAssistantText = talk.partialAssistantText.ifBlank { state.streamingBuffer },
                    personaName = state.activePersonaDisplayName,
                    phase = talk.phase,
                    isMuted = talk.muted,
                    isStandby = talk.standby,
                    wakePhrase = prefs.normalizedWakePhrase(),
                    modifier = Modifier
                        .fillMaxWidth()
                        .weight(1f),
                )
            }

            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(bottom = 20.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                if (talk.isSpeaking && talk.workRunning) {
                    Box(
                        modifier = Modifier
                            .heightIn(min = 48.dp)
                            .clip(CircleShape)
                            .clickable(role = Role.Button) {
                                haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                                onCancelTurn()
                            }
                            .padding(vertical = 6.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Box(
                            modifier = Modifier
                                .clip(CircleShape)
                                .background(c.surface)
                                .border(1.dp, c.hairlineStrong, CircleShape)
                                .padding(horizontal = 14.dp, vertical = 7.dp),
                        ) {
                            Text(
                                text = "Cancel background work",
                                style = MaterialTheme.typography.labelMedium,
                                color = c.danger,
                            )
                        }
                    }
                }

                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceEvenly,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    DockIconButton(
                        icon = if (talk.muted) AuraIcons.MicOff else AuraIcons.Mic,
                        label = if (talk.muted) "Muted" else "Mute",
                        highlighted = talk.muted,
                        onClick = onToggleMute,
                    )

                    val cameraActive = talk.visionSource == TalkVisionSource.CAMERA_BACK || talk.visionSource == TalkVisionSource.CAMERA_FRONT
                    DockIconButton(
                        icon = AuraIcons.Camera,
                        label = if (cameraActive) "Cam On" else "Camera",
                        highlighted = cameraActive,
                        enabled = talk.visionCapabilityGranted,
                        onClick = onToggleCamera,
                    )

                    val screenActive = talk.visionSource == TalkVisionSource.SCREEN
                    DockIconButton(
                        icon = AuraIcons.ScreenShare,
                        label = if (screenActive) "Sharing" else "Screen",
                        highlighted = screenActive,
                        enabled = talk.visionCapabilityGranted,
                        onClick = onToggleScreenShare,
                    )

                    DockIconButton(
                        icon = AuraIcons.Moon,
                        label = "Standby",
                        highlighted = talk.standby,
                        onClick = onToggleStandby,
                    )

                    val isThinkingOrWorking =
                        talk.phase == TalkPhase.THINKING || talk.phase == TalkPhase.WORKING || talk.workRunning
                    Column(
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        when {
                            talk.isSpeaking -> {
                                Box(
                                    modifier = Modifier
                                        .size(64.dp)
                                        .clip(CircleShape)
                                        .background(c.primaryBg)
                                        .clickable(role = Role.Button) {
                                            haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                                            onPrimaryTalkAction()
                                        },
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Icon(
                                        imageVector = AuraIcons.Pause,
                                        contentDescription = "Interrupt speech",
                                        tint = c.primaryFg,
                                        modifier = Modifier.size(22.dp),
                                    )
                                }
                                Text(
                                    text = "Interrupt",
                                    style = MaterialTheme.typography.labelSmall,
                                    color = c.ink2,
                                )
                            }

                            isThinkingOrWorking -> {
                                Box(
                                    modifier = Modifier
                                        .size(64.dp)
                                        .clip(CircleShape)
                                        .background(c.surface2)
                                        .border(1.dp, c.hairlineStrong, CircleShape)
                                        .clickable(role = Role.Button) {
                                            haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                                            onPrimaryTalkAction()
                                        },
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Box(
                                        modifier = Modifier
                                            .size(16.dp)
                                            .clip(RoundedCornerShape(3.dp))
                                            .background(c.danger),
                                    )
                                }
                                Text(
                                    text = "Cancel",
                                    style = MaterialTheme.typography.labelSmall,
                                    color = c.ink2,
                                )
                            }

                            else -> {
                                val pausedOrStandby = talk.muted || talk.standby
                                val primaryLabel = when {
                                    talk.standby -> "Wake"
                                    talk.muted -> "Resume"
                                    else -> "Pause"
                                }
                                val primaryDescription = when {
                                    talk.standby -> "Wake now"
                                    talk.muted -> "Resume microphone"
                                    else -> "Pause microphone"
                                }
                                Box(
                                    modifier = Modifier
                                        .size(64.dp)
                                        .clip(CircleShape)
                                        .background(if (pausedOrStandby) c.surface else c.primaryBg)
                                        .border(
                                            width = 1.dp,
                                            color = if (pausedOrStandby) c.hairlineStrong else c.primaryBg,
                                            shape = CircleShape,
                                        )
                                        .clickable(role = Role.Button) {
                                            haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                                            onPrimaryTalkAction()
                                        },
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Icon(
                                        imageVector = if (talk.muted) AuraIcons.Mic else AuraIcons.Waveform,
                                        contentDescription = primaryDescription,
                                        tint = if (pausedOrStandby) c.ink2 else c.primaryFg,
                                        modifier = Modifier.size(24.dp),
                                    )
                                }
                                Text(
                                    text = primaryLabel,
                                    style = MaterialTheme.typography.labelSmall,
                                    color = c.ink2,
                                )
                            }
                        }
                    }

                    DockIconButton(
                        icon = AuraIcons.Close,
                        label = "End",
                        highlighted = false,
                        dangerTint = true,
                        onClick = onEndTalk,
                    )
                }
            }
        }

        AuraModalBottomSheet(
            visible = showTalkSettings,
            onDismiss = { showTalkSettings = false },
        ) {
            TalkSettingsSheetContent(
                state = state,
                onSelectTalkMode = onSelectTalkMode,
                onUpdateTalkPreferences = onUpdateTalkPreferences,
                onClose = { showTalkSettings = false },
            )
        }
    }
}

@Composable
private fun IsolatedReactiveTalkWaveform(
    phase: TalkPhase,
    isSpeaking: Boolean,
    isMuted: Boolean,
    isStandby: Boolean,
    isDeviceTtsSpeaking: Boolean,
    micRmsFlow: StateFlow<Float>,
    playbackRmsFlow: StateFlow<Float>,
) {
    val micRms by micRmsFlow.collectAsState()
    val playbackRms by playbackRmsFlow.collectAsState()
    val effectiveRms = if (isSpeaking) playbackRms else micRms
    ReactiveTalkWaveform(
        phase = phase,
        rms = effectiveRms,
        isMuted = isMuted,
        isStandby = isStandby,
        isDeviceTtsSpeaking = isDeviceTtsSpeaking,
    )
}

@Composable
private fun ContinuityBadge(
    icon: androidx.compose.ui.graphics.vector.ImageVector,
    label: String,
    accent: androidx.compose.ui.graphics.Color,
    bg: androidx.compose.ui.graphics.Color,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    Box(
        modifier = modifier
            .heightIn(min = 48.dp)
            .clickable(role = Role.Button, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(34.dp)
                .clip(RoundedCornerShape(AuraRadius.Md))
                .background(bg)
                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                .padding(horizontal = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(7.dp),
                modifier = Modifier.weight(1f),
            ) {
                Icon(
                    imageVector = icon,
                    contentDescription = null,
                    tint = accent,
                    modifier = Modifier.size(15.dp),
                )
                Text(
                    text = label,
                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.Medium),
                    color = accent,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Icon(
                imageVector = AuraIcons.ChevronRight,
                contentDescription = null,
                tint = c.ink3,
                modifier = Modifier.size(13.dp),
            )
        }
    }
}

@Composable
private fun ReactiveTalkWaveform(
    phase: TalkPhase,
    rms: Float,
    isMuted: Boolean,
    isStandby: Boolean,
    isDeviceTtsSpeaking: Boolean,
) {
    val c = LocalAuraColors.current

    val smoothedRms by animateFloatAsState(
        targetValue = rms.coerceIn(0f, 1f),
        animationSpec = tween(durationMillis = 85),
        label = "talk-rms-smooth",
    )

    val transition = rememberInfiniteTransition(label = "talk-wave-phase")
    val waveClock by transition.animateFloat(
        initialValue = 0f,
        targetValue = (2.0 * PI).toFloat(),
        animationSpec = infiniteRepeatable(
            animation = tween(durationMillis = 2200, easing = LinearEasing),
            repeatMode = RepeatMode.Restart,
        ),
        label = "talk-wave-clock",
    )

    val barColor = when {
        isMuted -> c.ink.copy(alpha = 0.20f)
        isStandby -> c.ink.copy(alpha = 0.30f)
        phase == TalkPhase.SPEAKING || isDeviceTtsSpeaking -> c.ink.copy(alpha = 0.92f)
        phase == TalkPhase.THINKING || phase == TalkPhase.WORKING -> c.ink.copy(alpha = 0.58f)
        else -> c.ink.copy(alpha = 0.84f)
    }

    Canvas(
        modifier = Modifier
            .fillMaxWidth()
            .height(94.dp),
    ) {
        val barCount = WaveformEnvelope.size
        val barWidthPx = 3.dp.toPx()
        val gapPx = 5.dp.toPx()
        val totalWidthPx = barCount * barWidthPx + (barCount - 1) * gapPx
        val startX = (size.width - totalWidthPx) / 2f
        val centerY = size.height / 2f
        val radius = CornerRadius(barWidthPx / 2f, barWidthPx / 2f)

        for (idx in 0 until barCount) {
            val weight = WaveformEnvelope[idx]
            val phaseShift = idx * 0.42f
            val wave = ((sin((waveClock + phaseShift).toDouble()) + 1.0) * 0.5).toFloat()
            val heightDp = when {
                isMuted -> 5f
                isStandby -> 6f + (4f * weight * wave)
                phase == TalkPhase.THINKING || phase == TalkPhase.WORKING -> {
                    10f + (26f * weight * (0.35f + 0.65f * wave))
                }
                phase == TalkPhase.SPEAKING || isDeviceTtsSpeaking -> {
                    val driven = if (smoothedRms > 0.03f) {
                        smoothedRms
                    } else {
                        0.28f + 0.44f * wave
                    }
                    val harmonic = 0.72f + 0.28f * ((sin((waveClock * 1.9 + phaseShift * 1.4).toDouble()) + 1.0) * 0.5).toFloat()
                    (8f + 82f * weight * driven * harmonic).coerceIn(6f, 92f)
                }
                else -> {
                    val floor = 0.10f + 0.06f * wave
                    val level = maxOf(floor, smoothedRms)
                    val harmonic = 0.78f + 0.22f * wave
                    (7f + 82f * weight * level * harmonic).coerceIn(6f, 92f)
                }
            }
            val barHeightPx = heightDp.dp.toPx().coerceAtMost(size.height)
            val x = startX + idx * (barWidthPx + gapPx)
            drawRoundRect(
                color = barColor,
                topLeft = Offset(x, centerY - barHeightPx / 2f),
                size = Size(barWidthPx, barHeightPx),
                cornerRadius = radius,
            )
        }
    }
}

@Composable
private fun TalkCaptionStream(
    captions: List<TalkCaptionEntry>,
    partialUserText: String,
    partialAssistantText: String,
    personaName: String,
    phase: TalkPhase,
    isMuted: Boolean,
    isStandby: Boolean,
    wakePhrase: String,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val listState = rememberLazyListState()

    val isNearBottom by remember {
        derivedStateOf {
            val info = listState.layoutInfo
            val total = info.totalItemsCount
            if (total == 0 || !listState.canScrollForward) {
                true
            } else {
                val lastVisibleIndex = info.visibleItemsInfo.lastOrNull()?.index ?: 0
                lastVisibleIndex >= (total - 2).coerceAtLeast(0)
            }
        }
    }

    val hasAnyContent = captions.isNotEmpty() || partialUserText.isNotBlank() || partialAssistantText.isNotBlank()
    val scrollAnchor = captions.size + (if (partialUserText.isNotBlank()) 1 else 0) + (if (partialAssistantText.isNotBlank()) 1 else 0)

    LaunchedEffect(scrollAnchor, partialUserText.length, partialAssistantText.length) {
        if (scrollAnchor > 0 && isNearBottom) {
            listState.animateScrollToItem((scrollAnchor - 1).coerceAtLeast(0))
        }
    }

    if (!hasAnyContent) {
        Box(
            modifier = modifier,
            contentAlignment = Alignment.Center,
        ) {
            Text(
                text = when {
                    isMuted -> "Microphone muted."
                    isStandby -> "Standing by. Say \"$wakePhrase\" whenever you're ready."
                    phase == TalkPhase.THINKING -> "Thinking…"
                    phase == TalkPhase.WORKING -> "Working on your request…"
                    else -> "Speak naturally — Aura is listening."
                },
                style = MaterialTheme.typography.bodyLarge,
                color = c.ink3,
            )
        }
        return
    }

    LazyColumn(
        state = listState,
        modifier = modifier,
        contentPadding = PaddingValues(vertical = 6.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        items(items = captions, key = { it.id }) { entry ->
            CaptionItem(
                role = entry.role,
                personaName = personaName,
                text = entry.text,
                isPartial = !entry.final,
            )
        }

        if (partialUserText.isNotBlank()) {
            item(key = "partial-user") {
                CaptionItem(
                    role = "user",
                    personaName = personaName,
                    text = partialUserText,
                    isPartial = true,
                )
            }
        }

        if (partialAssistantText.isNotBlank()) {
            item(key = "partial-assistant") {
                CaptionItem(
                    role = "assistant",
                    personaName = personaName,
                    text = partialAssistantText,
                    isPartial = true,
                )
            }
        }
    }
}

@Composable
private fun CaptionItem(
    role: String,
    personaName: String,
    text: String,
    isPartial: Boolean,
) {
    val c = LocalAuraColors.current
    val isUser = role == "user"
    val displayText = remember(text, isUser) {
        if (isUser) text else stripMarkdownForCaptions(text)
    }
    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(3.dp),
    ) {
        Text(
            text = if (isUser) "You" else personaName,
            style = MaterialTheme.typography.labelSmall,
            color = c.ink3,
        )
        Text(
            text = displayText,
            style = if (isUser) {
                MaterialTheme.typography.bodyMedium.copy(
                    fontStyle = if (isPartial) FontStyle.Italic else FontStyle.Normal,
                )
            } else {
                MaterialTheme.typography.bodyLarge
            },
            color = if (isUser) c.ink2 else c.ink,
        )
    }
}

@Composable
private fun DockIconButton(
    icon: androidx.compose.ui.graphics.vector.ImageVector,
    label: String,
    highlighted: Boolean,
    dangerTint: Boolean = false,
    enabled: Boolean = true,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    val bg = when {
        !enabled -> c.surface
        highlighted -> c.primaryBg
        dangerTint -> c.dangerBg
        else -> c.surface
    }
    val tint = when {
        !enabled -> c.ink3
        highlighted -> c.primaryFg
        dangerTint -> c.danger
        else -> c.ink
    }
    val borderColor = when {
        !enabled -> c.hairline
        highlighted -> c.primaryBg
        dangerTint -> c.danger.copy(alpha = 0.25f)
        else -> c.hairlineStrong
    }

    Column(
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Box(
            modifier = Modifier
                .size(52.dp)
                .clip(CircleShape)
                .background(bg)
                .border(1.dp, borderColor, CircleShape)
                .clickable(enabled = enabled, role = Role.Button, onClick = onClick),
            contentAlignment = Alignment.Center,
        ) {
            Icon(
                imageVector = icon,
                contentDescription = label,
                tint = tint,
                modifier = Modifier.size(19.dp),
            )
        }
        Text(
            text = label,
            style = MaterialTheme.typography.labelSmall,
            color = c.ink3,
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun TalkSettingsSheetContent(
    state: AuraUiState,
    onSelectTalkMode: (TalkMode) -> Unit,
    onUpdateTalkPreferences: ((TalkPreferences) -> TalkPreferences) -> Unit,
    onClose: () -> Unit,
) {
    val c = LocalAuraColors.current
    val prefs = state.talkPreferences
    val talk = state.talk
    var wakePhraseDraft by remember(prefs.wakePhrase) { mutableStateOf(prefs.wakePhrase) }

    val activeSttLabel = if (talk.effectiveStt == TalkBackend.DEVICE) "Device voice" else "Server voice"
    val activeTtsLabel = if (talk.effectiveTts == TalkBackend.DEVICE) "Device voice" else "Server voice"

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(start = 20.dp, end = 20.dp, top = 4.dp, bottom = 24.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                Text("Talk Settings", style = MaterialTheme.typography.titleMedium, color = c.ink)
                Text(
                    text = "Listening: $activeSttLabel · Speaking: $activeTtsLabel",
                    style = MaterialTheme.typography.labelMedium,
                    color = c.ink3,
                )
            }
            Box(
                modifier = Modifier
                    .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .clickable(role = Role.Button, onClick = onClose)
                    .padding(horizontal = 10.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = "Done",
                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink,
                )
            }
        }

        HorizontalDivider(color = c.hairline)

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("Conversation Mode", style = MaterialTheme.typography.labelMedium, color = c.ink2)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                TalkMode.entries.forEach { mode ->
                    AuraPillChip(
                        label = mode.label,
                        selected = prefs.mode == mode,
                        onClick = { onSelectTalkMode(mode) },
                    )
                }
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("Voice Output", style = MaterialTheme.typography.labelMedium, color = c.ink2)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                TalkTtsMode.entries.forEach { ttsMode ->
                    val label = when (ttsMode) {
                        TalkTtsMode.AUTO -> "Auto"
                        TalkTtsMode.DEVICE -> "Device voice"
                        TalkTtsMode.SERVER -> "Server voice"
                    }
                    AuraPillChip(
                        label = label,
                        selected = prefs.ttsMode == ttsMode,
                        onClick = { onUpdateTalkPreferences { it.copy(ttsMode = ttsMode) } },
                    )
                }
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("Language", style = MaterialTheme.typography.labelMedium, color = c.ink2)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                listOf("auto" to "Auto", "en" to "English", "id" to "Indonesian").forEach { (code, label) ->
                    AuraPillChip(
                        label = label,
                        selected = prefs.language.equals(code, ignoreCase = true),
                        onClick = { onUpdateTalkPreferences { it.copy(language = code) } },
                    )
                }
            }
        }

        HorizontalDivider(color = c.hairline)

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 48.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Column(modifier = Modifier.weight(1f).padding(end = 12.dp)) {
                Text(
                    text = "Interrupt while speaking",
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                    color = c.ink,
                )
                Text(
                    text = "Speak over Aura to pause speech while background work continues",
                    style = MaterialTheme.typography.labelMedium,
                    color = c.ink3,
                )
            }
            Switch(
                checked = prefs.bargeInEnabled,
                onCheckedChange = { enabled -> onUpdateTalkPreferences { it.copy(bargeInEnabled = enabled) } },
            )
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 48.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Column(modifier = Modifier.weight(1f).padding(end = 12.dp)) {
                Text(
                    text = "Standby Wake Word",
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                    color = c.ink,
                )
                Text(
                    text = if (prefs.wakeWordEnabled) {
                        "Listens for your wake phrase while Talk Mode is in Standby"
                    } else {
                        "Enable to listen for a wake phrase in Standby mode"
                    },
                    style = MaterialTheme.typography.labelMedium,
                    color = c.ink3,
                )
            }
            Switch(
                checked = prefs.wakeWordEnabled,
                onCheckedChange = { enabled -> onUpdateTalkPreferences { it.copy(wakeWordEnabled = enabled) } },
            )
        }

        if (prefs.wakeWordEnabled) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = 48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                    .padding(start = 12.dp, end = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Box(modifier = Modifier.weight(1f).padding(vertical = 10.dp)) {
                    if (wakePhraseDraft.isEmpty()) {
                        Text("Hey Aura", style = MaterialTheme.typography.bodyMedium, color = c.ink3)
                    }
                    BasicTextField(
                        value = wakePhraseDraft,
                        onValueChange = { wakePhraseDraft = it },
                        textStyle = MaterialTheme.typography.bodyMedium.copy(color = c.ink),
                        cursorBrush = SolidColor(c.ink),
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
                val cleaned = wakePhraseDraft.trim()
                val changed = cleaned.isNotEmpty() && cleaned != prefs.wakePhrase
                Box(
                    modifier = Modifier
                        .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .clickable(enabled = changed, role = Role.Button) {
                            onUpdateTalkPreferences { it.copy(wakePhrase = cleaned) }
                        }
                        .padding(horizontal = 10.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = "Save",
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = if (changed) c.ink else c.ink3,
                    )
                }
            }
        }
    }
}
