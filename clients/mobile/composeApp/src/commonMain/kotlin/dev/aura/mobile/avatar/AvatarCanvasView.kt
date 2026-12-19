package dev.aura.mobile.avatar

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.components.currentEpochMillis
import dev.aura.mobile.ui.components.rememberReducedMotionEnabled
import dev.aura.mobile.ui.theme.LocalAuraColors
import kotlin.math.PI
import kotlin.math.cos
import kotlin.math.sin

@Composable
fun AvatarCanvasView(
    profile: AvatarProfile,
    presenceState: AvatarCognitiveState,
    visemeWeights: AvatarVisemeWeights = AvatarVisemeWeights(),
    surface: AvatarSurface = AvatarSurface.TALK,
    size: Dp = 180.dp,
    governor: AvatarQualityGovernor = remember { AvatarQualityGovernor() },
    modifier: Modifier = Modifier,
) {
    val reducedMotion = rememberReducedMotionEnabled()
    val powerStatus = rememberPlatformPowerStatus()
    val shaderSupported = remember { isPlatformAvatarShaderSupported() }
    val auraColors = LocalAuraColors.current

    var tier by remember(
        profile.presetId,
        profile.displayScope,
        profile.renderQuality,
        surface,
        reducedMotion,
        powerStatus,
        shaderSupported,
    ) {
        mutableStateOf(
            governor.resolveTier(
                AvatarQualityInputs(
                    presetId = profile.presetId,
                    displayScope = profile.displayScope,
                    renderQuality = profile.renderQuality,
                    surface = surface,
                    reducedMotionEnabled = reducedMotion,
                    powerSaverEnabled = powerStatus.powerSaverEnabled,
                    thermalState = powerStatus.thermalState,
                    shaderSupported = shaderSupported,
                ),
                nowMs = currentEpochMillis(),
            ),
        )
    }

    if (tier == AvatarRenderTier.OFF) {
        return
    }

    var timeSeconds by remember { mutableFloatStateOf(0f) }

    LaunchedEffect(tier, profile.presetId) {
        if (tier == AvatarRenderTier.MINIMAL_STATIC || tier == AvatarRenderTier.OFF) {
            timeSeconds = 0f
            return@LaunchedEffect
        }
        var lastFrameNanos = 0L
        var accumSec = 0f
        val targetStepSec = if (tier == AvatarRenderTier.VECTOR_30FPS) 1f / 30f else 0f
        while (true) {
            withFrameNanos { frameNanos ->
                if (lastFrameNanos > 0L) {
                    val dtMs = ((frameNanos - lastFrameNanos) / 1_000_000.0).toFloat()
                    governor.recordFrameTime(dtMs, currentEpochMillis())
                    val nextTier = governor.resolveTier(
                        AvatarQualityInputs(
                            presetId = profile.presetId,
                            displayScope = profile.displayScope,
                            renderQuality = profile.renderQuality,
                            surface = surface,
                            reducedMotionEnabled = reducedMotion,
                            powerSaverEnabled = powerStatus.powerSaverEnabled,
                            thermalState = powerStatus.thermalState,
                            shaderSupported = shaderSupported,
                        ),
                        nowMs = currentEpochMillis(),
                    )
                    if (nextTier != tier) {
                        tier = nextTier
                    }
                    val dtSec = (dtMs / 1000f).coerceIn(0f, 0.1f)
                    accumSec += dtSec
                    if (accumSec >= targetStepSec) {
                        timeSeconds += accumSec * profile.rigManifest.motionScale.coerceIn(0f, 2f)
                        accumSec = 0f
                    }
                }
                lastFrameNanos = frameNanos
            }
        }
    }

    val coreColor = remember(profile.rigManifest.palette.core, profile.accentToken, presenceState, auraColors) {
        when (presenceState) {
            AvatarCognitiveState.ERROR -> auraColors.danger
            AvatarCognitiveState.AWAITING_APPROVAL -> auraColors.warn
            else -> parseHexColorOr(profile.rigManifest.palette.core, Color(profile.accentToken.coreHex))
        }
    }
    val shellColor = remember(profile.rigManifest.palette.shell, profile.accentToken) {
        parseHexColorOr(profile.rigManifest.palette.shell, Color(profile.accentToken.shellHex))
    }
    val rimColor = remember(profile.rigManifest.palette.rim, profile.accentToken, presenceState, auraColors) {
        when (presenceState) {
            AvatarCognitiveState.ERROR -> auraColors.danger
            AvatarCognitiveState.AWAITING_APPROVAL -> auraColors.warn
            else -> parseHexColorOr(profile.rigManifest.palette.rim, Color(profile.accentToken.rimHex))
        }
    }

    val effectiveRms = if (tier == AvatarRenderTier.MINIMAL_STATIC) {
        0f
    } else {
        (visemeWeights.rms * profile.rigManifest.visemeGain.coerceIn(0f, 2f)).coerceIn(0f, 1f)
    }
    val effectiveJaw = if (tier == AvatarRenderTier.MINIMAL_STATIC) {
        0f
    } else {
        (visemeWeights.openJaw * profile.rigManifest.visemeGain.coerceIn(0f, 2f)).coerceIn(0f, 1f)
    }

    Box(
        modifier = modifier.size(size),
        contentAlignment = Alignment.Center,
    ) {
        Canvas(modifier = Modifier.size(size)) {
            if (tier == AvatarRenderTier.MINIMAL_STATIC) {
                drawMinimalStaticEmblem(coreColor, shellColor, rimColor, presenceState)
                return@Canvas
            }
            when (profile.presetId) {
                AvatarPresetId.OBSIDIAN_ORB, AvatarPresetId.CUSTOM_STYLIZED -> {
                    val shaderBrush = if (tier == AvatarRenderTier.FULL_SHADER_60FPS) {
                        createPlatformAvatarShaderBrush(
                            widthPx = this.size.width,
                            heightPx = this.size.height,
                            timeSeconds = timeSeconds,
                            rms = effectiveRms,
                            openJaw = effectiveJaw,
                            stateId = presenceState.priority,
                            coreColor = coreColor,
                            shellColor = shellColor,
                            rimColor = rimColor,
                        )
                    } else {
                        null
                    }
                    drawObsidianOrb(
                        shaderBrush = shaderBrush,
                        time = timeSeconds,
                        rms = effectiveRms,
                        openJaw = effectiveJaw,
                        core = coreColor,
                        shell = shellColor,
                        rim = rimColor,
                        state = presenceState,
                    )
                }
                AvatarPresetId.CYAN_PRISM -> drawCyanPrism(
                    time = timeSeconds,
                    rms = effectiveRms,
                    core = coreColor,
                    shell = shellColor,
                    rim = rimColor,
                    state = presenceState,
                )
                AvatarPresetId.TACTICAL_HALO -> drawTacticalHalo(
                    time = timeSeconds,
                    rms = effectiveRms,
                    core = coreColor,
                    rim = rimColor,
                    state = presenceState,
                )
                AvatarPresetId.GEOMETRIC_GLYPH -> drawGeometricGlyph(
                    time = timeSeconds,
                    viseme = visemeWeights,
                    rms = effectiveRms,
                    core = coreColor,
                    shell = shellColor,
                    rim = rimColor,
                    state = presenceState,
                )
                AvatarPresetId.MINIMAL_WAVEFORM -> drawMinimalWaveform(
                    time = timeSeconds,
                    rms = effectiveRms,
                    core = coreColor,
                    rim = rimColor,
                )
                AvatarPresetId.NONE -> Unit
            }
        }
    }
}

private fun DrawScope.drawMinimalStaticEmblem(
    core: Color,
    shell: Color,
    rim: Color,
    state: AvatarCognitiveState,
) {
    val radius = minOf(size.width, size.height) * 0.42f
    drawCircle(color = shell, radius = radius, center = center)
    drawCircle(
        color = core.copy(alpha = if (state == AvatarCognitiveState.IDLE) 0.35f else 0.75f),
        radius = radius * 0.45f,
        center = center,
    )
    drawCircle(
        color = rim.copy(alpha = 0.8f),
        radius = radius,
        center = center,
        style = Stroke(width = (radius * 0.06f).coerceAtLeast(1.5f)),
    )
}

private fun DrawScope.drawObsidianOrb(
    shaderBrush: Brush?,
    time: Float,
    rms: Float,
    openJaw: Float,
    core: Color,
    shell: Color,
    rim: Color,
    state: AvatarCognitiveState,
) {
    val radius = minOf(size.width, size.height) * 0.42f
    val breathe = sin(time * 1.8f) * 0.03f
    val activeRadius = radius * (1f + breathe + rms * 0.08f)

    if (shaderBrush != null) {
        drawCircle(brush = shaderBrush, radius = activeRadius, center = center)
    } else {
        drawCircle(
            brush = Brush.radialGradient(
                colors = listOf(core.copy(alpha = 0.88f), shell, shell.copy(alpha = 0.96f)),
                center = center,
                radius = activeRadius,
            ),
            radius = activeRadius,
            center = center,
        )
    }

    drawCircle(
        color = rim.copy(alpha = 0.55f + rms * 0.35f),
        radius = activeRadius,
        center = center,
        style = Stroke(width = (radius * 0.04f).coerceAtLeast(1.5f)),
    )

    if (state == AvatarCognitiveState.SPEAKING || state == AvatarCognitiveState.LISTENING) {
        val apertureWidth = activeRadius * (0.48f + rms * 0.35f)
        val apertureHeight = activeRadius * (0.06f + openJaw * 0.24f)
        drawOval(
            color = core.copy(alpha = 0.85f),
            topLeft = Offset(center.x - apertureWidth / 2f, center.y - apertureHeight / 2f),
            size = Size(apertureWidth, apertureHeight),
            style = Stroke(width = (radius * 0.035f).coerceAtLeast(1.5f)),
        )
    }

    if (state == AvatarCognitiveState.WORKING_IN_BACKGROUND || state == AvatarCognitiveState.THINKING) {
        val sweepStart = (time * 90f) % 360f
        val haloRadius = radius * 1.12f
        drawArc(
            color = core.copy(alpha = 0.72f),
            startAngle = sweepStart,
            sweepAngle = 95f,
            useCenter = false,
            topLeft = Offset(center.x - haloRadius, center.y - haloRadius),
            size = Size(haloRadius * 2f, haloRadius * 2f),
            style = Stroke(width = (radius * 0.04f).coerceAtLeast(1.5f), cap = StrokeCap.Round),
        )
    }
}

private fun DrawScope.drawCyanPrism(
    time: Float,
    rms: Float,
    core: Color,
    shell: Color,
    rim: Color,
    state: AvatarCognitiveState,
) {
    val radius = minOf(size.width, size.height) * (0.40f + rms * 0.06f)
    val rot = time * (if (state == AvatarCognitiveState.THINKING) 0.9f else 0.35f)
    val path = Path()
    for (i in 0 until 6) {
        val angle = rot + i * (PI / 3.0).toFloat()
        val x = center.x + radius * cos(angle)
        val y = center.y + radius * sin(angle)
        if (i == 0) path.moveTo(x, y) else path.lineTo(x, y)
    }
    path.close()
    drawPath(
        path = path,
        brush = Brush.radialGradient(
            colors = listOf(core.copy(alpha = 0.78f), shell),
            center = center,
            radius = radius,
        ),
    )
    drawPath(
        path = path,
        color = rim.copy(alpha = 0.85f),
        style = Stroke(width = (radius * 0.045f).coerceAtLeast(1.5f)),
    )
}

private fun DrawScope.drawTacticalHalo(
    time: Float,
    rms: Float,
    core: Color,
    rim: Color,
    state: AvatarCognitiveState,
) {
    val base = minOf(size.width, size.height) * 0.42f
    val rings = 3
    for (i in 0 until rings) {
        val frac = 0.45f + i * 0.25f + rms * 0.08f
        val r = base * frac
        drawCircle(
            color = if (i == 0) core.copy(alpha = 0.85f) else rim.copy(alpha = 0.55f - i * 0.14f),
            radius = r,
            center = center,
            style = Stroke(width = (base * 0.035f).coerceAtLeast(1.5f)),
        )
    }
    val sweep = if (state == AvatarCognitiveState.IDLE) 45f else 120f
    drawArc(
        color = core,
        startAngle = (time * 80f) % 360f,
        sweepAngle = sweep,
        useCenter = false,
        topLeft = Offset(center.x - base, center.y - base),
        size = Size(base * 2f, base * 2f),
        style = Stroke(width = (base * 0.05f).coerceAtLeast(2f), cap = StrokeCap.Round),
    )
}

private fun DrawScope.drawGeometricGlyph(
    time: Float,
    viseme: AvatarVisemeWeights,
    rms: Float,
    core: Color,
    shell: Color,
    rim: Color,
    state: AvatarCognitiveState,
) {
    val radius = minOf(size.width, size.height) * 0.42f
    drawCircle(color = shell, radius = radius, center = center)
    drawCircle(
        color = rim.copy(alpha = 0.75f),
        radius = radius,
        center = center,
        style = Stroke(width = (radius * 0.045f).coerceAtLeast(1.5f)),
    )

    val eyeY = center.y - radius * 0.16f
    val eyeOffsetX = radius * 0.28f
    val blink = if ((time % 4.2f) > 4.05f) 0.18f else 1f
    val eyeH = radius * 0.16f * blink
    val eyeW = radius * 0.18f
    drawOval(
        color = core,
        topLeft = Offset(center.x - eyeOffsetX - eyeW / 2f, eyeY - eyeH / 2f),
        size = Size(eyeW, eyeH.coerceAtLeast(2f)),
    )
    drawOval(
        color = core,
        topLeft = Offset(center.x + eyeOffsetX - eyeW / 2f, eyeY - eyeH / 2f),
        size = Size(eyeW, eyeH.coerceAtLeast(2f)),
    )

    val mouthY = center.y + radius * 0.24f
    val mouthW = radius * (0.34f + viseme.vowelSpread * 0.22f - viseme.roundedLip * 0.12f).coerceIn(0.18f, 0.58f)
    val mouthOpen = radius * (0.04f + viseme.openJaw * 0.26f + rms * 0.08f)
    val mouthPath = Path().apply {
        moveTo(center.x - mouthW, mouthY)
        cubicTo(
            center.x - mouthW * 0.5f,
            mouthY + mouthOpen,
            center.x + mouthW * 0.5f,
            mouthY + mouthOpen,
            center.x + mouthW,
            mouthY,
        )
        if (state == AvatarCognitiveState.SPEAKING && mouthOpen > radius * 0.08f) {
            cubicTo(
                center.x + mouthW * 0.5f,
                mouthY - mouthOpen * 0.35f,
                center.x - mouthW * 0.5f,
                mouthY - mouthOpen * 0.35f,
                center.x - mouthW,
                mouthY,
            )
            close()
        }
    }
    drawPath(
        path = mouthPath,
        color = core,
        style = Stroke(width = (radius * 0.055f).coerceAtLeast(2f), cap = StrokeCap.Round),
    )
}

private fun DrawScope.drawMinimalWaveform(
    time: Float,
    rms: Float,
    core: Color,
    rim: Color,
) {
    val w = size.width * 0.84f
    val startX = center.x - w / 2f
    val amp = size.height * (0.06f + rms * 0.28f)
    val path = Path()
    val steps = 32
    for (i in 0..steps) {
        val t = i.toFloat() / steps.toFloat()
        val x = startX + t * w
        val env = sin(t * PI).toFloat()
        val y = center.y + sin(t * 10f + time * 5.5f) * amp * env
        if (i == 0) path.moveTo(x, y) else path.lineTo(x, y)
    }
    drawPath(
        path = path,
        brush = Brush.horizontalGradient(listOf(rim.copy(alpha = 0.5f), core, rim.copy(alpha = 0.5f))),
        style = Stroke(width = 3.dp.toPx(), cap = StrokeCap.Round),
    )
}

private fun parseHexColorOr(hex: String, fallback: Color): Color {
    val clean = hex.trim().removePrefix("#")
    if (clean.length != 6) return fallback
    val rgb = clean.toLongOrNull(16) ?: return fallback
    return Color(0xFF000000L or rgb)
}
