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
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.TalkCaptionEntry
import dev.aura.mobile.protocol.TalkMode
import dev.aura.mobile.protocol.TalkPhase
import dev.aura.mobile.protocol.TalkPreferences
import dev.aura.mobile.protocol.TalkTtsMode
import dev.aura.mobile.ui.components.AuraBottomSheet
import dev.aura.mobile.ui.components.PlatformBackHandler
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.theme.LocalAuraColors
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlin.math.PI
import kotlin.math.sin

private val ZeroRmsFlow: StateFlow<Float> = MutableStateFlow(0f)

@Composable
fun VoiceOverlayScreen(
    state: AuraUiState,
    micRmsFlow: StateFlow<Float> = ZeroRmsFlow,
    playbackRmsFlow: StateFlow<Float> = ZeroRmsFlow,
    onToggleMute: () -> Unit,
    onToggleStandby: () -> Unit,
    onInterruptSpeech: () -> Unit,
    onCancelTurn: () -> Unit,
    onEndTalk: () -> Unit,
    onInspectApproval: () -> Unit,
    onInspectCanvas: () -> Unit,
    onSelectTalkMode: (TalkMode) -> Unit,
    onUpdateTalkPreferences: ((TalkPreferences) -> TalkPreferences) -> Unit,
    onRequestMicPermission: () -> Unit = {},
    onOpenAppSettings: () -> Unit = {},
) {
    val c = LocalAuraColors.current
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
                .padding(horizontal = 20.dp),
            verticalArrangement = Arrangement.SpaceBetween,
        ) {
            // --- Top Bar ---
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(52.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text(
                        text = personaLabel,
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                        color = c.ink2,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )

                    Row(
                        modifier = Modifier
                            .clip(RoundedCornerShape(99.dp))
                            .background(c.surface)
                            .border(1.dp, c.hairline, RoundedCornerShape(99.dp))
                            .clickable { showTalkSettings = true }
                            .padding(horizontal = 12.dp, vertical = 6.dp),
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
                        )
                        Icon(
                            imageVector = AuraIcons.Sliders,
                            contentDescription = "Talk settings",
                            tint = c.ink3,
                            modifier = Modifier.size(13.dp),
                        )
                    }

                    IconButton(onClick = onEndTalk) {
                        Icon(
                            imageVector = AuraIcons.ChevronDown,
                            contentDescription = "Close Talk Mode",
                            tint = c.ink2,
                            modifier = Modifier.size(20.dp),
                        )
                    }
                }

                // --- Live Work-Continues & Continuity Badges ---
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    AnimatedVisibility(
                        visible = talk.workRunning,
                        enter = fadeIn(tween(180)),
                        exit = fadeOut(tween(160)),
                    ) {
                        val toolText = talk.activeTool.ifBlank { "task" }
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(12.dp))
                                .background(c.surface)
                                .border(1.dp, c.hairlineStrong, RoundedCornerShape(12.dp))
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
                                text = "Running $toolText · work continues",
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
                                    label = "${state.openApprovalsCount} approval",
                                    accent = c.warn,
                                    bg = c.warnBg,
                                    onClick = onInspectApproval,
                                    modifier = Modifier.weight(1f),
                                )
                            }
                            if (state.activeCanvasCount > 0) {
                                ContinuityBadge(
                                    icon = AuraIcons.Layers,
                                    label = "${state.activeCanvasCount} canvas",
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
                        else -> null
                    }
                    if (!noticeText.isNullOrBlank()) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(10.dp))
                                .background(if (!talk.micPermissionGranted || !talk.lastError.isNullOrBlank()) c.warnBg else c.surface)
                                .border(1.dp, c.hairline, RoundedCornerShape(10.dp))
                                .clickable(enabled = !talk.micPermissionGranted, onClick = onRequestMicPermission)
                                .padding(horizontal = 11.dp, vertical = 7.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Text(
                                text = noticeText,
                                style = MaterialTheme.typography.labelMedium,
                                color = if (!talk.micPermissionGranted || !talk.lastError.isNullOrBlank()) c.warn else c.ink2,
                                maxLines = 2,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f),
                            )
                            if (!talk.micPermissionGranted) {
                                Row(
                                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    modifier = Modifier.padding(start = 10.dp),
                                ) {
                                    Text(
                                        text = "Grant",
                                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                        color = c.ink,
                                        modifier = Modifier.clickable(onClick = onRequestMicPermission),
                                    )
                                    Text(
                                        text = "Open Settings",
                                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                        color = c.ink2,
                                        modifier = Modifier.clickable(onClick = onOpenAppSettings),
                                    )
                                }
                            }
                        }
                    }
                }
            }

            // --- Center: Minimalist Reactive Waveform + Auto-Scrolling Caption Stream ---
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
                    IsolatedReactiveTalkWaveform(
                        phase = talk.phase,
                        isSpeaking = talk.isSpeaking,
                        isMuted = talk.muted,
                        isStandby = talk.standby,
                        isDeviceTtsSpeaking = talk.deviceTtsSpeaking,
                        micRmsFlow = micRmsFlow,
                        playbackRmsFlow = playbackRmsFlow,
                    )
                    Text(
                        text = phaseLabel,
                        style = MaterialTheme.typography.labelMedium,
                        color = c.ink3,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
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

            // --- Bottom Ergonomic Dock ---
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(bottom = 22.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                // When speaking AND background work is running, offer explicit Cancel Turn separately
                // so primary Interrupt keeps background work running.
                if (talk.isSpeaking && talk.workRunning) {
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(99.dp))
                            .background(c.surface)
                            .border(1.dp, c.hairlineStrong, RoundedCornerShape(99.dp))
                            .clickable(onClick = onCancelTurn)
                            .padding(horizontal = 14.dp, vertical = 6.dp),
                    ) {
                        Text(
                            text = "Cancel background work",
                            style = MaterialTheme.typography.labelMedium,
                            color = c.danger,
                        )
                    }
                }

                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceEvenly,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    // 1. Mute / Unmute
                    DockIconButton(
                        icon = if (talk.muted) AuraIcons.MicOff else AuraIcons.Mic,
                        label = if (talk.muted) "Muted" else "Mute",
                        highlighted = talk.muted,
                        onClick = onToggleMute,
                    )

                    // 2. Standby ("Hey Aura")
                    DockIconButton(
                        icon = AuraIcons.Moon,
                        label = "Standby",
                        highlighted = talk.standby,
                        onClick = onToggleStandby,
                    )

                    // 3. Contextual Primary Action: Interrupt Speech / Cancel Turn / Active Mic
                    val isThinkingOrWorking = talk.phase == TalkPhase.THINKING || talk.phase == TalkPhase.WORKING || talk.workRunning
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
                                        .clickable(onClick = onInterruptSpeech),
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
                                        .clickable(onClick = onCancelTurn),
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
                                Box(
                                    modifier = Modifier
                                        .size(64.dp)
                                        .clip(CircleShape)
                                        .background(if (talk.muted || talk.standby) c.surface else c.primaryBg)
                                        .border(
                                            width = 1.dp,
                                            color = if (talk.muted || talk.standby) c.hairlineStrong else c.primaryBg,
                                            shape = CircleShape,
                                        )
                                        .clickable {
                                            when {
                                                talk.muted -> onToggleMute()
                                                talk.standby -> onToggleStandby()
                                            }
                                        },
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Icon(
                                        imageVector = AuraIcons.Waveform,
                                        contentDescription = if (talk.standby) "Wake now" else "Listening",
                                        tint = if (talk.muted || talk.standby) c.ink2 else c.primaryFg,
                                        modifier = Modifier.size(24.dp),
                                    )
                                }
                                Text(
                                    text = when {
                                        talk.standby -> "Wake"
                                        talk.muted -> "Resume"
                                        else -> "Live"
                                    },
                                    style = MaterialTheme.typography.labelSmall,
                                    color = c.ink2,
                                )
                            }
                        }
                    }

                    // 4. End Talk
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

        // --- Compact Talk Settings Sheet ---
        AuraBottomSheet(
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
    Row(
        modifier = modifier
            .clip(RoundedCornerShape(11.dp))
            .background(bg)
            .border(1.dp, c.hairline, RoundedCornerShape(11.dp))
            .clickable(onClick = onClick)
            .padding(horizontal = 11.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(7.dp),
        ) {
            Icon(
                imageVector = icon,
                contentDescription = null,
                tint = accent,
                modifier = Modifier.size(14.dp),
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

@Composable
private fun ReactiveTalkWaveform(
    phase: TalkPhase,
    rms: Float,
    isMuted: Boolean,
    isStandby: Boolean,
    isDeviceTtsSpeaking: Boolean,
) {
    val c = LocalAuraColors.current
    val envelope = remember {
        listOf(
            0.22f, 0.34f, 0.46f, 0.58f, 0.70f, 0.80f, 0.88f, 0.94f, 0.98f, 1.0f,
            1.0f,
            1.0f, 0.98f, 0.94f, 0.88f, 0.80f, 0.70f, 0.58f, 0.46f, 0.34f, 0.22f,
        )
    }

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

    Row(
        modifier = Modifier.height(94.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        envelope.forEachIndexed { idx, weight ->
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
                        // Gentle spoken cadence when device neural TTS is speaking without raw PCM frames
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
            Box(
                modifier = Modifier
                    .width(3.dp)
                    .height(heightDp.dp)
                    .clip(RoundedCornerShape(99.dp))
                    .background(barColor),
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

    val hasAnyContent = captions.isNotEmpty() || partialUserText.isNotBlank() || partialAssistantText.isNotBlank()
    val scrollAnchor = captions.size + (if (partialUserText.isNotBlank()) 1 else 0) + (if (partialAssistantText.isNotBlank()) 1 else 0)

    LaunchedEffect(scrollAnchor, partialUserText.length, partialAssistantText.length) {
        if (scrollAnchor > 0) {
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
            text = text,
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
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    val bg = when {
        highlighted -> c.primaryBg
        dangerTint -> c.dangerBg
        else -> c.surface
    }
    val tint = when {
        highlighted -> c.primaryFg
        dangerTint -> c.danger
        else -> c.ink
    }
    val borderColor = when {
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
                .clickable(onClick = onClick),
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

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 20.dp, end = 20.dp, top = 4.dp, bottom = 22.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text("Talk Settings", style = MaterialTheme.typography.titleMedium, color = c.ink)
                Text(
                    text = "Active: ${talk.effectiveStt.label} STT · ${talk.effectiveTts.label} TTS",
                    style = MaterialTheme.typography.labelMedium,
                    color = c.ink3,
                )
            }
            Text(
                text = "Done",
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
                modifier = Modifier
                    .clickable(onClick = onClose)
                    .padding(horizontal = 6.dp, vertical = 4.dp),
            )
        }

        HorizontalDivider(color = c.hairline)

        // Recognition Mode
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Conversation Mode", style = MaterialTheme.typography.labelMedium, color = c.ink2)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                TalkMode.entries.forEach { mode ->
                    SettingChoiceChip(
                        label = mode.label,
                        selected = prefs.mode == mode,
                        onClick = { onSelectTalkMode(mode) },
                    )
                }
            }
        }

        // TTS Mode
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Voice Output (TTS)", style = MaterialTheme.typography.labelMedium, color = c.ink2)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                TalkTtsMode.entries.forEach { ttsMode ->
                    SettingChoiceChip(
                        label = ttsMode.label,
                        selected = prefs.ttsMode == ttsMode,
                        onClick = { onUpdateTalkPreferences { it.copy(ttsMode = ttsMode) } },
                    )
                }
            }
        }

        // Language
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Language", style = MaterialTheme.typography.labelMedium, color = c.ink2)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                listOf("auto" to "Auto", "en" to "English", "id" to "Indonesian").forEach { (code, label) ->
                    SettingChoiceChip(
                        label = label,
                        selected = prefs.language.equals(code, ignoreCase = true),
                        onClick = { onUpdateTalkPreferences { it.copy(language = code) } },
                    )
                }
            }
        }

        HorizontalDivider(color = c.hairline)

        // Barge-In Toggle
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Column(modifier = Modifier.weight(1f).padding(end = 12.dp)) {
                Text("Barge-In", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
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

        // Wake Word Toggle + Phrase
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Column(modifier = Modifier.weight(1f).padding(end = 12.dp)) {
                Text("Standby Wake Word", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
                Text(
                    text = "Foreground-only while in Standby mode",
                    style = MaterialTheme.typography.labelMedium,
                    color = c.ink3,
                )
            }
            Switch(
                checked = prefs.wakeWordEnabled,
                onCheckedChange = { enabled -> onUpdateTalkPreferences { it.copy(wakeWordEnabled = enabled) } },
            )
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(10.dp))
                .background(c.surface)
                .border(1.dp, c.hairline, RoundedCornerShape(10.dp))
                .padding(horizontal = 12.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Box(modifier = Modifier.weight(1f)) {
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
            Text(
                text = "Save",
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                color = if (changed) c.ink else c.ink3,
                modifier = Modifier
                    .clickable(enabled = changed) {
                        onUpdateTalkPreferences { it.copy(wakePhrase = cleaned) }
                    }
                    .padding(horizontal = 4.dp),
            )
        }
    }
}

@Composable
private fun SettingChoiceChip(
    label: String,
    selected: Boolean,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    Box(
        modifier = Modifier
            .clip(RoundedCornerShape(10.dp))
            .background(if (selected) c.primaryBg else c.surface)
            .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(10.dp))
            .clickable(onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 7.dp),
    ) {
        Text(
            text = label,
            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.Medium),
            color = if (selected) c.primaryFg else c.ink2,
        )
    }
}
