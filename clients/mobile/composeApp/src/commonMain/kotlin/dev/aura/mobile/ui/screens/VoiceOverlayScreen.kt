package dev.aura.mobile.ui.screens

import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.theme.LocalAuraColors

@Composable
fun VoiceOverlayScreen(
    state: AuraUiState,
    onToggleMute: () -> Unit,
    onStopBargeIn: () -> Unit,
    onCloseToKeyboard: () -> Unit,
    onOpenInbox: () -> Unit,
) {
    val c = LocalAuraColors.current
    val baseHeights = listOf(18f, 34f, 24f, 58f, 42f, 76f, 52f, 92f, 64f, 84f, 48f, 72f, 36f, 54f, 28f, 42f, 20f)
    val transition = rememberInfiniteTransition()

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .navigationBarsPadding()
            .padding(horizontal = 20.dp),
        verticalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            modifier = Modifier.fillMaxWidth().height(52.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(
                text = "Aura · ${state.activePersona}",
                style = MaterialTheme.typography.bodyMedium,
                color = c.ink2,
            )
            Text(
                text = "PCM16 · WS",
                fontFamily = FontFamily.Monospace,
                fontSize = 11.sp,
                color = c.ink3,
            )
            IconButton(onClick = onCloseToKeyboard) {
                Icon(AuraIcons.ChevronDown, contentDescription = "Return to text", tint = c.ink2, modifier = Modifier.size(20.dp))
            }
        }

        Column(
            modifier = Modifier.fillMaxWidth().weight(1f),
            verticalArrangement = Arrangement.Center,
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Row(
                modifier = Modifier.height(112.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(5.dp),
            ) {
                baseHeights.forEachIndexed { idx, maxH ->
                    val scale by transition.animateFloat(
                        initialValue = 0.25f,
                        targetValue = 1f,
                        animationSpec = infiniteRepeatable(
                            animation = tween(durationMillis = 700 + (idx % 5) * 140),
                            repeatMode = RepeatMode.Reverse,
                        ),
                    )
                    val h = if (state.voiceMuted) 6.dp else (maxH * scale).dp
                    Box(
                        modifier = Modifier
                            .width(3.dp)
                            .height(h)
                            .clip(RoundedCornerShape(99.dp))
                            .background(c.ink.copy(alpha = if (state.voiceMuted) 0.25f else 0.85f)),
                    )
                }
            }

            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(top = 36.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                if (state.voiceTranscriptUser.isNotBlank()) {
                    Text(
                        text = state.voiceTranscriptUser,
                        style = MaterialTheme.typography.bodyMedium,
                        color = c.ink3,
                    )
                }
                Text(
                    text = when {
                        state.voiceMuted -> "Microphone muted."
                        state.voiceTranscriptAura.isNotBlank() -> state.voiceTranscriptAura
                        state.streamingBuffer.isNotBlank() -> state.streamingBuffer
                        else -> "Listening…"
                    },
                    style = MaterialTheme.typography.headlineSmall,
                    color = c.ink,
                )

                if (state.openApprovalsCount > 0) {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(top = 12.dp)
                            .clickable(onClick = onOpenInbox),
                    ) {
                        HorizontalDivider(color = c.hairline)
                        Row(
                            modifier = Modifier.fillMaxWidth().padding(vertical = 11.dp),
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Text(
                                text = "${state.openApprovalsCount} approval waiting",
                                style = MaterialTheme.typography.bodyMedium,
                                color = c.warn,
                            )
                            Text("Review →", style = MaterialTheme.typography.bodyMedium, color = c.ink)
                        }
                        HorizontalDivider(color = c.hairline)
                    }
                }
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(bottom = 28.dp),
            horizontalArrangement = Arrangement.SpaceEvenly,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(
                modifier = Modifier
                    .size(54.dp)
                    .clip(CircleShape)
                    .background(c.surface)
                    .border(1.dp, c.hairlineStrong, CircleShape)
                    .clickable(onClick = onToggleMute),
                contentAlignment = Alignment.Center,
            ) {
                Icon(
                    imageVector = if (state.voiceMuted) AuraIcons.MicOff else AuraIcons.Mic,
                    contentDescription = "Mute",
                    tint = c.ink,
                    modifier = Modifier.size(20.dp),
                )
            }

            Box(
                modifier = Modifier
                    .size(64.dp)
                    .clip(CircleShape)
                    .background(c.primaryBg)
                    .clickable(onClick = onStopBargeIn),
                contentAlignment = Alignment.Center,
            ) {
                Box(
                    modifier = Modifier
                        .size(16.dp)
                        .clip(RoundedCornerShape(3.dp))
                        .background(c.primaryFg),
                )
            }

            Box(
                modifier = Modifier
                    .size(54.dp)
                    .clip(CircleShape)
                    .background(c.surface)
                    .border(1.dp, c.hairlineStrong, CircleShape)
                    .clickable(onClick = onCloseToKeyboard),
                contentAlignment = Alignment.Center,
            ) {
                Icon(AuraIcons.Keyboard, contentDescription = "Keyboard", tint = c.ink, modifier = Modifier.size(20.dp))
            }
        }
    }
}
