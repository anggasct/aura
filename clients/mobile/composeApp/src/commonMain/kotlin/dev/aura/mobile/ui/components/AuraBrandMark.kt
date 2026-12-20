package dev.aura.mobile.ui.components

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlin.math.PI
import kotlin.math.cos
import kotlin.math.sin

@Composable
fun AuraBrandMark(
    size: Dp = 32.dp,
    modifier: Modifier = Modifier,
) {
    Canvas(modifier = modifier.size(size)) {
        val u = this.size.minDimension / 64f
        val tileOrigin = Offset(4f * u, 4f * u)
        val tileSize = Size(56f * u, 56f * u)
        val tileRadius = CornerRadius(15f * u, 15f * u)

        drawRoundRect(
            brush = Brush.linearGradient(
                colors = listOf(Color(0xFF0B1020), Color(0xFF141D34)),
                start = Offset(4f * u, 4f * u),
                end = Offset(60f * u, 60f * u),
            ),
            topLeft = tileOrigin,
            size = tileSize,
            cornerRadius = tileRadius,
        )

        drawRoundRect(
            brush = Brush.radialGradient(
                colors = listOf(Color(0xD91A2744), Color(0x001A2744)),
                center = Offset(18f * u, 15f * u),
                radius = 36f * u,
            ),
            topLeft = tileOrigin,
            size = tileSize,
            cornerRadius = tileRadius,
        )

        drawRoundRect(
            brush = Brush.radialGradient(
                colors = listOf(Color(0x292DD4BF), Color(0x002DD4BF)),
                center = Offset(32f * u, 32f * u),
                radius = 24f * u,
            ),
            topLeft = tileOrigin,
            size = tileSize,
            cornerRadius = tileRadius,
        )

        drawRoundRect(
            color = Color(0x14FFFFFF),
            topLeft = Offset(4.5f * u, 4.5f * u),
            size = Size(55f * u, 55f * u),
            cornerRadius = CornerRadius(14.5f * u, 14.5f * u),
            style = Stroke(width = 1f * u),
        )

        val outerR = 18.5f * u
        drawArc(
            brush = Brush.linearGradient(
                colorStops = arrayOf(
                    0.0f to Color(0xFF2DD4BF),
                    0.52f to Color(0xFF38BDF8),
                    1.0f to Color(0xFF818CF8),
                ),
                start = Offset(14f * u, 14f * u),
                end = Offset(50f * u, 50f * u),
            ),
            startAngle = 28f,
            sweepAngle = 220f,
            useCenter = false,
            topLeft = Offset(32f * u - outerR, 32f * u - outerR),
            size = Size(outerR * 2f, outerR * 2f),
            style = Stroke(width = 4.5f * u, cap = StrokeCap.Round),
        )

        val innerR = 11.2f * u
        drawArc(
            brush = Brush.linearGradient(
                colors = listOf(Color(0xFF5EEAD4), Color(0xFF38BDF8)),
                start = Offset(20f * u, 18f * u),
                end = Offset(44f * u, 44f * u),
            ),
            startAngle = 200.5f,
            sweepAngle = 235f,
            useCenter = false,
            topLeft = Offset(32f * u - innerR, 32f * u - innerR),
            size = Size(innerR * 2f, innerR * 2f),
            style = Stroke(width = 3.3f * u, cap = StrokeCap.Round),
        )

        val center = Offset(32f * u, 32f * u)
        drawCircle(
            brush = Brush.radialGradient(
                colorStops = arrayOf(
                    0.0f to Color(0x855EEAD4),
                    0.55f to Color(0x3838BDF8),
                    1.0f to Color(0x0038BDF8),
                ),
                center = center,
                radius = 10f * u,
            ),
            radius = 10f * u,
            center = center,
        )

        drawCircle(
            brush = Brush.radialGradient(
                colorStops = arrayOf(
                    0.0f to Color(0xFFFFFFFF),
                    0.68f to Color(0xFFF8FAFC),
                    1.0f to Color(0xFFE0F2FE),
                ),
                center = Offset(30.6f * u, 30.6f * u),
                radius = 6.4f * u,
            ),
            radius = 4.85f * u,
            center = center,
        )

        val satRad = -42.0 * PI / 180.0
        val satCenter = Offset(
            (32.0 + 18.5 * cos(satRad)).toFloat() * u,
            (32.0 + 18.5 * sin(satRad)).toFloat() * u,
        )
        drawCircle(
            brush = Brush.radialGradient(
                colors = listOf(Color(0x7A5EEAD4), Color(0x005EEAD4)),
                center = satCenter,
                radius = 7.2f * u,
            ),
            radius = 7.2f * u,
            center = satCenter,
        )

        drawCircle(
            brush = Brush.radialGradient(
                colors = listOf(Color(0xFFF8FAFC), Color(0xFF5EEAD4)),
                center = Offset(satCenter.x - 0.9f * u, satCenter.y - 0.9f * u),
                radius = 4.2f * u,
            ),
            radius = 3.45f * u,
            center = satCenter,
        )
    }
}
