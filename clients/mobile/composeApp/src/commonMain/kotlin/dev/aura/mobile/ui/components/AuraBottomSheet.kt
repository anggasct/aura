package dev.aura.mobile.ui.components

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.theme.LocalAuraColors
import kotlin.math.roundToInt

@Composable
fun AuraBottomSheet(
    visible: Boolean,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
    content: @Composable ColumnScope.() -> Unit,
) {
    val c = LocalAuraColors.current
    val density = LocalDensity.current
    val dismissThresholdPx = with(density) { 90.dp.toPx() }
    val flingDeltaThresholdPx = with(density) { 18.dp.toPx() }

    var rawDragOffset by remember { mutableFloatStateOf(0f) }
    var lastDragDelta by remember { mutableFloatStateOf(0f) }
    var isDragging by remember { mutableStateOf(false) }

    LaunchedEffect(visible) {
        if (visible) {
            rawDragOffset = 0f
            lastDragDelta = 0f
            isDragging = false
        }
    }

    val animatedOffset by animateFloatAsState(
        targetValue = rawDragOffset,
        animationSpec = tween(durationMillis = if (isDragging) 0 else 200, easing = FastOutSlowInEasing),
        label = "sheet-drag-offset",
    )

    val sheetShape = RoundedCornerShape(topStart = 24.dp, topEnd = 24.dp)

    Box(modifier = modifier.fillMaxSize()) {
        AnimatedVisibility(
            visible = visible,
            enter = fadeIn(animationSpec = tween(200)),
            exit = fadeOut(animationSpec = tween(180)),
        ) {
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .background(Color.Black.copy(alpha = 0.56f))
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        onClick = onDismiss,
                    ),
            )
        }

        AnimatedVisibility(
            visible = visible,
            modifier = Modifier.align(Alignment.BottomCenter),
            enter = slideInVertically(
                animationSpec = tween(240, easing = FastOutSlowInEasing),
                initialOffsetY = { it },
            ),
            exit = slideOutVertically(
                animationSpec = tween(190, easing = FastOutSlowInEasing),
                targetOffsetY = { it },
            ),
        ) {
            val dragModifier = Modifier.pointerInput(onDismiss) {
                detectVerticalDragGestures(
                    onDragStart = {
                        isDragging = true
                        lastDragDelta = 0f
                    },
                    onVerticalDrag = { _, dragAmount ->
                        lastDragDelta = dragAmount
                        rawDragOffset = (rawDragOffset + dragAmount).coerceAtLeast(0f)
                    },
                    onDragEnd = {
                        isDragging = false
                        if (rawDragOffset >= dismissThresholdPx || lastDragDelta >= flingDeltaThresholdPx) {
                            onDismiss()
                        } else {
                            rawDragOffset = 0f
                        }
                    },
                    onDragCancel = {
                        isDragging = false
                        rawDragOffset = 0f
                    },
                )
            }

            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .offset { IntOffset(0, animatedOffset.roundToInt()) }
                    .clip(sheetShape)
                    .background(c.bg)
                    .border(1.dp, c.hairline, sheetShape)
                    .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars))
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        onClick = {},
                    )
                    .then(dragModifier),
            ) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(top = 10.dp, bottom = 8.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Box(
                        modifier = Modifier
                            .width(36.dp)
                            .height(4.dp)
                            .clip(RoundedCornerShape(99.dp))
                            .background(c.hairlineStrong),
                    )
                }

                content()
            }
        }
    }
}
