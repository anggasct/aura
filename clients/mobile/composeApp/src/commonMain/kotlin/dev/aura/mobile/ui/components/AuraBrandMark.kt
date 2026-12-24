package dev.aura.mobile.ui.components

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

@Composable
fun AuraBrandMark(
    size: Dp = 32.dp,
    modifier: Modifier = Modifier,
) {
    Canvas(modifier = modifier.size(size)) {
        val u = this.size.minDimension / 64f
        fun p(x: Float, y: Float) = Offset(x * u, y * u)

        val tilePath = Path().apply {
            addRoundRect(
                RoundRect(
                    left = 4f * u,
                    top = 4f * u,
                    right = 60f * u,
                    bottom = 60f * u,
                    cornerRadius = CornerRadius(15f * u, 15f * u),
                ),
            )
        }

        clipPath(tilePath) {
            drawRect(
                brush = Brush.linearGradient(
                    colorStops = arrayOf(
                        0.0f to Color(0xFF18181B),
                        0.52f to Color(0xFF0A0A0B),
                        1.0f to Color(0xFF050506),
                    ),
                    start = p(4f, 4f),
                    end = p(60f, 60f),
                ),
            )
            drawRect(
                brush = Brush.radialGradient(
                    colors = listOf(Color(0x7A3F3F46), Color(0x003F3F46)),
                    center = p(17f, 12f),
                    radius = 40f * u,
                ),
            )
            drawRect(
                brush = Brush.radialGradient(
                    colorStops = arrayOf(
                        0.0f to Color(0x47FFFFFF),
                        0.55f to Color(0x17FFFFFF),
                        1.0f to Color(0x00FFFFFF),
                    ),
                    center = p(39f, 24f),
                    radius = 24f * u,
                ),
            )
            drawRect(
                brush = Brush.radialGradient(
                    colorStops = arrayOf(
                        0.0f to Color(0x4DA1A1AA),
                        0.6f to Color(0x14A1A1AA),
                        1.0f to Color(0x00A1A1AA),
                    ),
                    center = p(44f, 39f),
                    radius = 22f * u,
                ),
            )
        }

        drawRoundRect(
            brush = Brush.linearGradient(
                colorStops = arrayOf(
                    0.0f to Color(0x30FFFFFF),
                    0.5f to Color(0x0FFFFFFF),
                    1.0f to Color(0x29D4D4D8),
                ),
                start = p(4f, 4f),
                end = p(60f, 60f),
            ),
            topLeft = p(4.5f, 4.5f),
            size = Size(55f * u, 55f * u),
            cornerRadius = CornerRadius(14.5f * u, 14.5f * u),
            style = Stroke(width = 1f * u),
        )

        val deltaClip = Path().apply {
            moveTo(30.18f * u, 15.16f * u)
            cubicTo(30.98f * u, 13.78f * u, 33.02f * u, 13.78f * u, 33.82f * u, 15.16f * u)
            lineTo(49.55f * u, 42.16f * u)
            cubicTo(50.35f * u, 43.54f * u, 49.35f * u, 45.28f * u, 47.74f * u, 45.28f * u)
            lineTo(16.26f * u, 45.28f * u)
            cubicTo(14.65f * u, 45.28f * u, 13.65f * u, 43.54f * u, 14.45f * u, 42.16f * u)
            close()
        }

        fun poly(vararg pts: Pair<Float, Float>): Path = Path().apply {
            moveTo(pts[0].first * u, pts[0].second * u)
            for (i in 1 until pts.size) {
                lineTo(pts[i].first * u, pts[i].second * u)
            }
            close()
        }

        clipPath(deltaClip) {
            drawPath(
                path = poly(32f to 12.5f, 12.6f to 45.8f, 18.8f to 42.2f, 32f to 19.6f),
                brush = Brush.linearGradient(
                    colorStops = arrayOf(
                        0.0f to Color(0xFF71717A),
                        0.48f to Color(0xFF3F3F46),
                        1.0f to Color(0xFF27272A),
                    ),
                    start = p(32f, 13f),
                    end = p(14f, 44f),
                ),
            )
            drawPath(
                path = poly(32f to 19.6f, 18.8f to 42.2f, 23.6f to 39.4f, 32f to 25.0f),
                brush = Brush.linearGradient(
                    colors = listOf(Color(0xFF52525B), Color(0xFF18181B)),
                    start = p(32f, 18f),
                    end = p(21f, 41f),
                ),
            )
            drawPath(
                path = poly(18.8f to 42.2f, 23.6f to 39.4f, 29.7f to 39.4f, 30.8f to 42.2f),
                brush = Brush.linearGradient(
                    colors = listOf(Color(0xFF3F3F46), Color(0xFF52525B)),
                    start = p(15f, 39f),
                    end = p(31f, 39f),
                ),
            )
            drawPath(
                path = poly(12.6f to 45.8f, 18.8f to 42.2f, 30.8f to 42.2f, 32.0f to 45.8f),
                brush = Brush.linearGradient(
                    colors = listOf(Color(0xFF1F1F23), Color(0xFF2E2E33)),
                    start = p(14f, 44f),
                    end = p(32f, 44f),
                ),
            )

            drawPath(
                path = poly(32f to 12.5f, 51.4f to 45.8f, 45.2f to 42.2f, 32f to 19.6f),
                brush = Brush.linearGradient(
                    colorStops = arrayOf(
                        0.0f to Color(0xFFFFFFFF),
                        0.32f to Color(0xFFF4F4F5),
                        0.68f to Color(0xFFD4D4D8),
                        1.0f to Color(0xFFA1A1AA),
                    ),
                    start = p(32f, 13f),
                    end = p(50f, 44f),
                ),
            )
            drawPath(
                path = poly(32f to 19.6f, 45.2f to 42.2f, 40.4f to 39.4f, 32f to 25.0f),
                brush = Brush.linearGradient(
                    colorStops = arrayOf(
                        0.0f to Color(0xFFE4E4E7),
                        0.52f to Color(0xFFA1A1AA),
                        1.0f to Color(0xFF71717A),
                    ),
                    start = p(32f, 18f),
                    end = p(43f, 41f),
                ),
            )
            drawPath(
                path = poly(45.2f to 42.2f, 40.4f to 39.4f, 32.6f to 39.4f, 33.7f to 42.2f),
                brush = Brush.linearGradient(
                    colorStops = arrayOf(
                        0.0f to Color(0xFFE4E4E7),
                        0.55f to Color(0xFFD4D4D8),
                        1.0f to Color(0xFFF4F4F5),
                    ),
                    start = p(32f, 39f),
                    end = p(49f, 39f),
                ),
            )
            drawPath(
                path = poly(51.4f to 45.8f, 45.2f to 42.2f, 33.7f to 42.2f, 34.9f to 45.8f),
                brush = Brush.linearGradient(
                    colorStops = arrayOf(
                        0.0f to Color(0xFFA1A1AA),
                        0.52f to Color(0xFF71717A),
                        1.0f to Color(0xFF8C8C96),
                    ),
                    start = p(33f, 44f),
                    end = p(50f, 44f),
                ),
            )

            drawPath(
                path = Path().apply {
                    moveTo(32f * u, 19.6f * u)
                    lineTo(18.8f * u, 42.2f * u)
                    lineTo(30.7f * u, 42.2f * u)
                },
                color = Color(0x2EFFFFFF),
                style = Stroke(width = 0.45f * u, join = StrokeJoin.Round),
            )
            drawPath(
                path = Path().apply {
                    moveTo(32f * u, 25.0f * u)
                    lineTo(23.6f * u, 39.4f * u)
                    lineTo(29.6f * u, 39.4f * u)
                },
                color = Color(0x26FFFFFF),
                style = Stroke(width = 0.4f * u, join = StrokeJoin.Round),
            )
            drawPath(
                path = Path().apply {
                    moveTo(32f * u, 19.6f * u)
                    lineTo(45.2f * u, 42.2f * u)
                    lineTo(33.8f * u, 42.2f * u)
                },
                color = Color(0x6BFFFFFF),
                style = Stroke(width = 0.45f * u, join = StrokeJoin.Round),
            )
            drawPath(
                path = Path().apply {
                    moveTo(32f * u, 25.0f * u)
                    lineTo(40.4f * u, 39.4f * u)
                    lineTo(32.7f * u, 39.4f * u)
                },
                color = Color(0x4DFFFFFF),
                style = Stroke(width = 0.4f * u, join = StrokeJoin.Round),
            )
            drawLine(
                color = Color(0x57FFFFFF),
                start = p(32f, 13.5f),
                end = p(32f, 25.0f),
                strokeWidth = 0.4f * u,
                cap = StrokeCap.Round,
            )
        }
    }
}
