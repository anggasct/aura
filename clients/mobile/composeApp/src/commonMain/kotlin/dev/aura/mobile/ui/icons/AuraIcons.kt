package dev.aura.mobile.ui.icons

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.path
import androidx.compose.ui.unit.dp

object AuraIcons {
    private fun strokeIcon(
        name: String,
        block: ImageVector.Builder.() -> Unit,
    ): ImageVector = ImageVector.Builder(
        name = name,
        defaultWidth = 24.dp,
        defaultHeight = 24.dp,
        viewportWidth = 24f,
        viewportHeight = 24f,
    ).apply(block).build()

    private val stroke = SolidColor(Color.Black)

    val Menu: ImageVector by lazy {
        strokeIcon("Menu") {
            path(stroke = stroke, strokeLineWidth = 1.7f, strokeLineCap = StrokeCap.Round) {
                moveTo(4f, 8f)
                lineTo(20f, 8f)
                moveTo(4f, 16f)
                lineTo(16f, 16f)
            }
        }
    }

    val Shield: ImageVector by lazy {
        strokeIcon("Shield") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(12f, 3f)
                lineTo(19f, 6f)
                lineTo(19f, 11f)
                curveTo(19f, 16f, 15.5f, 19.5f, 12f, 21f)
                curveTo(8.5f, 19.5f, 5f, 16f, 5f, 11f)
                lineTo(5f, 6f)
                close()
            }
        }
    }

    val ChevronDown: ImageVector by lazy {
        strokeIcon("ChevronDown") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.8f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(6f, 9f)
                lineTo(12f, 15f)
                lineTo(18f, 9f)
            }
        }
    }

    val ChevronUp: ImageVector by lazy {
        strokeIcon("ChevronUp") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.8f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(6f, 15f)
                lineTo(12f, 9f)
                lineTo(18f, 15f)
            }
        }
    }

    val Check: ImageVector by lazy {
        strokeIcon("Check") {
            path(
                stroke = stroke,
                strokeLineWidth = 2.0f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(5f, 12.5f)
                lineTo(9.5f, 17f)
                lineTo(19f, 7.5f)
            }
        }
    }

    val ChevronLeft: ImageVector by lazy {
        strokeIcon("ChevronLeft") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.8f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(15f, 18f)
                lineTo(9f, 12f)
                lineTo(15f, 6f)
            }
        }
    }

    val ChevronRight: ImageVector by lazy {
        strokeIcon("ChevronRight") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.8f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(9f, 18f)
                lineTo(15f, 12f)
                lineTo(9f, 6f)
            }
        }
    }

    val Close: ImageVector by lazy {
        strokeIcon("Close") {
            path(stroke = stroke, strokeLineWidth = 1.8f, strokeLineCap = StrokeCap.Round) {
                moveTo(18f, 6f)
                lineTo(6f, 18f)
                moveTo(6f, 6f)
                lineTo(18f, 18f)
            }
        }
    }

    val Plus: ImageVector by lazy {
        strokeIcon("Plus") {
            path(stroke = stroke, strokeLineWidth = 1.8f, strokeLineCap = StrokeCap.Round) {
                moveTo(12f, 5f)
                lineTo(12f, 19f)
                moveTo(5f, 12f)
                lineTo(19f, 12f)
            }
        }
    }

    val Waveform: ImageVector by lazy {
        strokeIcon("Waveform") {
            path(stroke = stroke, strokeLineWidth = 1.8f, strokeLineCap = StrokeCap.Round) {
                moveTo(5f, 10f); lineTo(5f, 14f)
                moveTo(9f, 7f); lineTo(9f, 17f)
                moveTo(13f, 4f); lineTo(13f, 20f)
                moveTo(17f, 8f); lineTo(17f, 16f)
                moveTo(21f, 11f); lineTo(21f, 13f)
            }
        }
    }

    val ArrowUp: ImageVector by lazy {
        strokeIcon("ArrowUp") {
            path(
                stroke = stroke,
                strokeLineWidth = 2.0f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(12f, 19f)
                lineTo(12f, 5f)
                moveTo(5f, 12f)
                lineTo(12f, 5f)
                lineTo(19f, 12f)
            }
        }
    }

    val ComposeNew: ImageVector by lazy {
        strokeIcon("ComposeNew") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(11f, 4f)
                lineTo(5.5f, 4f)
                curveTo(4.7f, 4f, 4f, 4.7f, 4f, 5.5f)
                lineTo(4f, 18.5f)
                curveTo(4f, 19.3f, 4.7f, 20f, 5.5f, 20f)
                lineTo(18.5f, 20f)
                curveTo(19.3f, 20f, 20f, 19.3f, 20f, 18.5f)
                lineTo(20f, 13f)
                moveTo(18.5f, 3.5f)
                lineTo(20.5f, 5.5f)
                lineTo(12f, 14f)
                lineTo(9.5f, 14.5f)
                lineTo(10f, 12f)
                close()
            }
        }
    }

    val RenamePencil: ImageVector by lazy {
        strokeIcon("RenamePencil") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(16.5f, 3.5f)
                lineTo(20.5f, 7.5f)
                lineTo(8f, 20f)
                lineTo(4f, 20f)
                lineTo(4f, 16f)
                close()
                moveTo(14f, 6f)
                lineTo(18f, 10f)
            }
        }
    }

    val EditNew: ImageVector
        get() = ComposeNew

    val Search: ImageVector by lazy {
        strokeIcon("Search") {
            path(stroke = stroke, strokeLineWidth = 1.7f, strokeLineCap = StrokeCap.Round) {
                moveTo(11f, 4f)
                arcTo(7f, 7f, 0f, true, true, 10.99f, 4f)
                moveTo(20f, 20f)
                lineTo(16f, 16f)
            }
        }
    }

    val Settings: ImageVector by lazy {
        strokeIcon("Settings") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(12f, 9.2f)
                arcTo(2.8f, 2.8f, 0f, true, true, 11.99f, 9.2f)
                moveTo(19.4f, 15f)
                lineTo(21f, 13.7f)
                lineTo(21f, 10.3f)
                lineTo(19.4f, 9f)
                lineTo(18.7f, 7.3f)
                lineTo(19.3f, 5.3f)
                lineTo(16.9f, 3.9f)
                lineTo(15.2f, 5f)
                lineTo(13.5f, 4.3f)
                lineTo(12.8f, 2.5f)
                lineTo(11.2f, 2.5f)
                lineTo(10.5f, 4.3f)
                lineTo(8.8f, 5f)
                lineTo(7.1f, 3.9f)
                lineTo(4.7f, 5.3f)
                lineTo(5.3f, 7.3f)
                lineTo(4.6f, 9f)
                lineTo(3f, 10.3f)
                lineTo(3f, 13.7f)
                lineTo(4.6f, 15f)
                lineTo(5.3f, 16.7f)
                lineTo(4.7f, 18.7f)
                lineTo(7.1f, 20.1f)
                lineTo(8.8f, 19f)
                lineTo(10.5f, 19.7f)
                lineTo(11.2f, 21.5f)
                lineTo(12.8f, 21.5f)
                lineTo(13.5f, 19.7f)
                lineTo(15.2f, 19f)
                lineTo(16.9f, 20.1f)
                lineTo(19.3f, 18.7f)
                lineTo(18.7f, 16.7f)
                close()
            }
        }
    }

    val Mic: ImageVector by lazy {
        strokeIcon("Mic") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(12f, 3f)
                arcTo(3f, 3f, 0f, false, true, 15f, 6f)
                lineTo(15f, 11f)
                arcTo(3f, 3f, 0f, false, true, 9f, 11f)
                lineTo(9f, 6f)
                arcTo(3f, 3f, 0f, false, true, 12f, 3f)
                moveTo(5f, 11f)
                arcTo(7f, 7f, 0f, false, false, 19f, 11f)
                moveTo(12f, 18f); lineTo(12f, 21f)
            }
        }
    }

    val MicOff: ImageVector by lazy {
        strokeIcon("MicOff") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(4f, 4f); lineTo(20f, 20f)
                moveTo(9f, 9f); lineTo(9f, 11f)
                arcTo(3f, 3f, 0f, false, false, 14.1f, 13.1f)
                moveTo(15f, 10f); lineTo(15f, 6f)
                arcTo(3f, 3f, 0f, false, false, 9.6f, 4.2f)
                moveTo(5f, 11f)
                arcTo(7f, 7f, 0f, false, false, 16.4f, 16.4f)
                moveTo(18.7f, 13f)
                arcTo(7f, 7f, 0f, false, false, 19f, 11f)
                moveTo(12f, 18f); lineTo(12f, 21f)
            }
        }
    }

    val Keyboard: ImageVector by lazy {
        strokeIcon("Keyboard") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(3f, 6f); lineTo(21f, 6f); lineTo(21f, 18f); lineTo(3f, 18f); close()
                moveTo(7f, 10f); lineTo(7.5f, 10f)
                moveTo(11f, 10f); lineTo(11.5f, 10f)
                moveTo(15f, 10f); lineTo(15.5f, 10f)
                moveTo(8f, 14f); lineTo(16f, 14f)
            }
        }
    }

    val Lock: ImageVector by lazy {
        strokeIcon("Lock") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(6f, 11f); lineTo(18f, 11f); lineTo(18f, 20f); lineTo(6f, 20f); close()
                moveTo(8f, 11f); lineTo(8f, 8f)
                arcTo(4f, 4f, 0f, false, true, 16f, 8f)
                lineTo(16f, 11f)
            }
        }
    }

    val Copy: ImageVector by lazy {
        strokeIcon("Copy") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(9f, 9f); lineTo(20f, 9f); lineTo(20f, 20f); lineTo(9f, 20f); close()
                moveTo(5f, 15f); lineTo(4f, 15f); lineTo(4f, 4f); lineTo(15f, 4f); lineTo(15f, 5f)
            }
        }
    }

    val Share: ImageVector by lazy {
        strokeIcon("Share") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(18f, 6f)
                arcTo(2.2f, 2.2f, 0f, true, true, 17.99f, 6f)
                moveTo(6f, 12f)
                arcTo(2.2f, 2.2f, 0f, true, true, 5.99f, 12f)
                moveTo(18f, 18f)
                arcTo(2.2f, 2.2f, 0f, true, true, 17.99f, 18f)
                moveTo(8f, 10.9f); lineTo(16f, 7.1f)
                moveTo(8f, 13.1f); lineTo(16f, 16.9f)
            }
        }
    }

    val Flash: ImageVector by lazy {
        strokeIcon("Flash") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(13f, 2.5f)
                lineTo(5.5f, 13f)
                lineTo(12f, 13f)
                lineTo(11f, 21.5f)
                lineTo(18.5f, 11f)
                lineTo(12f, 11f)
                close()
            }
        }
    }

    val Download: ImageVector by lazy {
        strokeIcon("Download") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(12f, 3f); lineTo(12f, 15f)
                moveTo(7f, 10f); lineTo(12f, 15f); lineTo(17f, 10f)
                moveTo(5f, 15f); lineTo(5f, 20f); lineTo(19f, 20f); lineTo(19f, 15f)
            }
        }
    }

    val Retry: ImageVector by lazy {
        strokeIcon("Retry") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(20f, 12f)
                arcTo(8f, 8f, 0f, true, true, 17.6f, 6.3f)
                moveTo(20f, 4f); lineTo(20f, 9f); lineTo(15f, 9f)
            }
        }
    }

    val ArrowDown: ImageVector by lazy {
        strokeIcon("ArrowDown") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(12f, 5f)
                lineTo(12f, 19f)
                moveTo(5f, 12f)
                lineTo(12f, 19f)
                lineTo(19f, 12f)
            }
        }
    }

    val Image: ImageVector by lazy {
        strokeIcon("Image") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(5f, 5f)
                lineTo(19f, 5f)
                arcTo(2f, 2f, 0f, false, true, 21f, 7f)
                lineTo(21f, 17f)
                arcTo(2f, 2f, 0f, false, true, 19f, 19f)
                lineTo(5f, 19f)
                arcTo(2f, 2f, 0f, false, true, 3f, 17f)
                lineTo(3f, 7f)
                arcTo(2f, 2f, 0f, false, true, 5f, 5f)
                close()
                moveTo(8.5f, 9.5f)
                arcTo(1f, 1f, 0f, true, true, 8.49f, 9.5f)
                moveTo(21f, 15f)
                lineTo(16f, 10f)
                lineTo(7f, 19f)
            }
        }
    }

    val File: ImageVector by lazy {
        strokeIcon("File") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(6f, 3f)
                lineTo(14f, 3f)
                lineTo(19f, 8f)
                lineTo(19f, 21f)
                lineTo(6f, 21f)
                close()
                moveTo(14f, 3f)
                lineTo(14f, 8f)
                lineTo(19f, 8f)
                moveTo(9f, 13f)
                lineTo(16f, 13f)
                moveTo(9f, 16.5f)
                lineTo(14f, 16.5f)
            }
        }
    }

    val AlertTriangle: ImageVector by lazy {
        strokeIcon("AlertTriangle") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(12f, 3.5f)
                lineTo(21f, 19.5f)
                lineTo(3f, 19.5f)
                close()
                moveTo(12f, 9.5f)
                lineTo(12f, 13.5f)
                moveTo(12f, 16.5f)
                lineTo(12.01f, 16.5f)
            }
        }
    }

    val Layers: ImageVector by lazy {
        strokeIcon("Layers") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(12f, 3.5f)
                lineTo(20.5f, 8f)
                lineTo(12f, 12.5f)
                lineTo(3.5f, 8f)
                close()
                moveTo(3.5f, 12.5f)
                lineTo(12f, 17f)
                lineTo(20.5f, 12.5f)
                moveTo(3.5f, 16.5f)
                lineTo(12f, 21f)
                lineTo(20.5f, 16.5f)
            }
        }
    }

    val Sliders: ImageVector by lazy {
        strokeIcon("Sliders") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(4f, 7f); lineTo(9f, 7f)
                moveTo(13f, 7f); lineTo(20f, 7f)
                moveTo(11f, 5f); arcTo(2f, 2f, 0f, true, true, 10.99f, 5f)
                moveTo(4f, 17f); lineTo(14f, 17f)
                moveTo(18f, 17f); lineTo(20f, 17f)
                moveTo(16f, 15f); arcTo(2f, 2f, 0f, true, true, 15.99f, 15f)
            }
        }
    }

    val Pause: ImageVector by lazy {
        strokeIcon("Pause") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.9f,
                strokeLineCap = StrokeCap.Round,
            ) {
                moveTo(9f, 6f); lineTo(9f, 18f)
                moveTo(15f, 6f); lineTo(15f, 18f)
            }
        }
    }

    val Moon: ImageVector by lazy {
        strokeIcon("Moon") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(19f, 14.5f)
                arcTo(7.5f, 7.5f, 0f, true, true, 9.5f, 5f)
                arcTo(6f, 6f, 0f, false, false, 19f, 14.5f)
                close()
            }
        }
    }

    val Camera: ImageVector by lazy {
        strokeIcon("Camera") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(4f, 8.5f)
                curveTo(4f, 7.4f, 4.9f, 6.5f, 6f, 6.5f)
                lineTo(8.2f, 6.5f)
                lineTo(9.6f, 4.5f)
                lineTo(14.4f, 4.5f)
                lineTo(15.8f, 6.5f)
                lineTo(18f, 6.5f)
                curveTo(19.1f, 6.5f, 20f, 7.4f, 20f, 8.5f)
                lineTo(20f, 17.5f)
                curveTo(20f, 18.6f, 19.1f, 19.5f, 18f, 19.5f)
                lineTo(6f, 19.5f)
                curveTo(4.9f, 19.5f, 4f, 18.6f, 4f, 17.5f)
                close()
                moveTo(15.5f, 13f)
                arcTo(3.5f, 3.5f, 0f, true, true, 8.5f, 13f)
                arcTo(3.5f, 3.5f, 0f, true, true, 15.5f, 13f)
            }
        }
    }

    val Trash: ImageVector by lazy {
        strokeIcon("Trash") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(4.5f, 6.5f); lineTo(19.5f, 6.5f)
                moveTo(9.5f, 4f); lineTo(14.5f, 4f)
                moveTo(6.5f, 6.5f); lineTo(7.4f, 18.5f)
                curveTo(7.5f, 19.4f, 8.2f, 20f, 9.1f, 20f)
                lineTo(14.9f, 20f)
                curveTo(15.8f, 20f, 16.5f, 19.4f, 16.6f, 18.5f)
                lineTo(17.5f, 6.5f)
                moveTo(10f, 10.5f); lineTo(10f, 16.5f)
                moveTo(14f, 10.5f); lineTo(14f, 16.5f)
            }
        }
    }

    val Terminal: ImageVector by lazy {
        strokeIcon("Terminal") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.6f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(4.5f, 7f)
                lineTo(10f, 12f)
                lineTo(4.5f, 17f)
                moveTo(12f, 17f)
                lineTo(19.5f, 17f)
            }
        }
    }

    val Sparkles: ImageVector by lazy {
        strokeIcon("Sparkles") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.5f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(12f, 3f)
                lineTo(13.8f, 8.7f)
                lineTo(19.5f, 10.5f)
                lineTo(13.8f, 12.3f)
                lineTo(12f, 18f)
                lineTo(10.2f, 12.3f)
                lineTo(4.5f, 10.5f)
                lineTo(10.2f, 8.7f)
                close()
                moveTo(18.5f, 15.5f)
                lineTo(19.2f, 17.8f)
                lineTo(21.5f, 18.5f)
                lineTo(19.2f, 19.2f)
                lineTo(18.5f, 21.5f)
                lineTo(17.8f, 19.2f)
                lineTo(15.5f, 18.5f)
                lineTo(17.8f, 17.8f)
                close()
            }
        }
    }

    val Play: ImageVector by lazy {
        strokeIcon("Play") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.6f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(7f, 5f)
                lineTo(19f, 12f)
                lineTo(7f, 19f)
                close()
            }
        }
    }

    val Plug: ImageVector by lazy {
        strokeIcon("Plug") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.6f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(9f, 3.5f); lineTo(9f, 8.5f)
                moveTo(15f, 3.5f); lineTo(15f, 8.5f)
                moveTo(6.5f, 8.5f); lineTo(17.5f, 8.5f)
                lineTo(17.5f, 11.5f)
                curveTo(17.5f, 14.5f, 15f, 17f, 12f, 17f)
                curveTo(9f, 17f, 6.5f, 14.5f, 6.5f, 11.5f)
                close()
                moveTo(12f, 17f); lineTo(12f, 21f)
            }
        }
    }

    val Clock: ImageVector by lazy {
        strokeIcon("Clock") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.6f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(12f, 3f)
                curveTo(17f, 3f, 21f, 7f, 21f, 12f)
                curveTo(21f, 17f, 17f, 21f, 12f, 21f)
                curveTo(7f, 21f, 3f, 17f, 3f, 12f)
                curveTo(3f, 7f, 7f, 3f, 12f, 3f)
                close()
                moveTo(12f, 7.5f)
                lineTo(12f, 12f)
                lineTo(15.5f, 14f)
            }
        }
    }

    val Activity: ImageVector by lazy {
        strokeIcon("Activity") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.6f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(3f, 12f)
                lineTo(7f, 12f)
                lineTo(9.5f, 5.5f)
                lineTo(14.5f, 18.5f)
                lineTo(17f, 12f)
                lineTo(21f, 12f)
            }
        }
    }

    val History: ImageVector by lazy {
        strokeIcon("History") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.6f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(3.5f, 12f)
                arcTo(8.5f, 8.5f, 0f, true, false, 6f, 6f)
                lineTo(3.5f, 8.5f)
                moveTo(3.5f, 4.5f)
                lineTo(3.5f, 8.5f)
                lineTo(7.5f, 8.5f)
                moveTo(12f, 7.5f)
                lineTo(12f, 12f)
                lineTo(15f, 14f)
            }
        }
    }

    val GitBranch: ImageVector by lazy {
        strokeIcon("GitBranch") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.6f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(6f, 4f); lineTo(6f, 16f)
                moveTo(6f, 16f); arcTo(2f, 2f, 0f, true, false, 6.01f, 16f)
                moveTo(18f, 6f); arcTo(2f, 2f, 0f, true, false, 18.01f, 6f)
                moveTo(18f, 8f)
                curveTo(18f, 12.5f, 14f, 13.5f, 6f, 14f)
            }
        }
    }

    val ScreenShare: ImageVector by lazy {
        strokeIcon("ScreenShare") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.6f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(3.5f, 5.5f)
                lineTo(20.5f, 5.5f)
                lineTo(20.5f, 16.5f)
                lineTo(3.5f, 16.5f)
                close()
                moveTo(8.5f, 20f); lineTo(15.5f, 20f)
                moveTo(12f, 16.5f); lineTo(12f, 20f)
                moveTo(12f, 9f); lineTo(12f, 13.5f)
                moveTo(9.5f, 11f); lineTo(12f, 8.5f); lineTo(14.5f, 11f)
            }
        }
    }

    val Monitor: ImageVector by lazy {
        strokeIcon("Monitor") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.65f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(5f, 5f)
                lineTo(19f, 5f)
                lineTo(19f, 15f)
                lineTo(5f, 15f)
                close()
                moveTo(3f, 19f)
                lineTo(21f, 19f)
            }
        }
    }

    val CameraFlip: ImageVector by lazy {
        strokeIcon("CameraFlip") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.6f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(17f, 6f)
                lineTo(20f, 9f)
                lineTo(17f, 12f)
                moveTo(4f, 11f)
                curveTo(4f, 9.5f, 5.5f, 9f, 7.5f, 9f)
                lineTo(20f, 9f)
                moveTo(7f, 18f)
                lineTo(4f, 15f)
                lineTo(7f, 12f)
                moveTo(20f, 13f)
                curveTo(20f, 14.5f, 18.5f, 15f, 16.5f, 15f)
                lineTo(4f, 15f)
            }
        }
    }

    val Gauge: ImageVector by lazy {
        strokeIcon("Gauge") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.6f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(4.5f, 16.5f)
                arcTo(8.5f, 8.5f, 0f, true, true, 19.5f, 16.5f)
                moveTo(12f, 14f)
                lineTo(15.5f, 9.5f)
            }
        }
    }

    val MoreHorizontal: ImageVector by lazy {
        strokeIcon("MoreHorizontal") {
            path(
                stroke = stroke,
                strokeLineWidth = 2.2f,
                strokeLineCap = StrokeCap.Round,
            ) {
                moveTo(6f, 12f)
                lineTo(6.01f, 12f)
                moveTo(12f, 12f)
                lineTo(12.01f, 12f)
                moveTo(18f, 12f)
                lineTo(18.01f, 12f)
            }
        }
    }

    val Minus: ImageVector by lazy {
        strokeIcon("Minus") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.8f,
                strokeLineCap = StrokeCap.Round,
            ) {
                moveTo(5f, 12f)
                lineTo(19f, 12f)
            }
        }
    }

    val Folder: ImageVector by lazy {
        strokeIcon("Folder") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(3f, 7f)
                curveTo(3f, 5.9f, 3.9f, 5f, 5f, 5f)
                lineTo(9.5f, 5f)
                lineTo(11.5f, 7.5f)
                lineTo(19f, 7.5f)
                curveTo(20.1f, 7.5f, 21f, 8.4f, 21f, 9.5f)
                lineTo(21f, 17f)
                curveTo(21f, 18.1f, 20.1f, 19f, 19f, 19f)
                lineTo(5f, 19f)
                curveTo(3.9f, 19f, 3f, 18.1f, 3f, 17f)
                close()
            }
        }
    }

    val Code: ImageVector by lazy {
        strokeIcon("Code") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(8f, 8f)
                lineTo(4f, 12f)
                lineTo(8f, 16f)
                moveTo(16f, 8f)
                lineTo(20f, 12f)
                lineTo(16f, 16f)
                moveTo(14f, 5f)
                lineTo(10f, 19f)
            }
        }
    }

    val Globe: ImageVector by lazy {
        strokeIcon("Globe") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(12f, 3f)
                arcTo(9f, 9f, 0f, true, true, 11.99f, 3f)
                moveTo(3f, 12f)
                lineTo(21f, 12f)
                moveTo(12f, 3f)
                curveTo(14.5f, 5.5f, 15.8f, 8.7f, 15.8f, 12f)
                curveTo(15.8f, 15.3f, 14.5f, 18.5f, 12f, 21f)
                curveTo(9.5f, 18.5f, 8.2f, 15.3f, 8.2f, 12f)
                curveTo(8.2f, 8.7f, 9.5f, 5.5f, 12f, 3f)
            }
        }
    }

    val Cpu: ImageVector by lazy {
        strokeIcon("Cpu") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(8f, 7f)
                lineTo(16f, 7f)
                curveTo(16.6f, 7f, 17f, 7.4f, 17f, 8f)
                lineTo(17f, 16f)
                curveTo(17f, 16.6f, 16.6f, 17f, 16f, 17f)
                lineTo(8f, 17f)
                curveTo(7.4f, 17f, 7f, 16.6f, 7f, 16f)
                lineTo(7f, 8f)
                curveTo(7f, 7.4f, 7.4f, 7f, 8f, 7f)
                close()
                moveTo(10f, 3f); lineTo(10f, 7f)
                moveTo(14f, 3f); lineTo(14f, 7f)
                moveTo(10f, 17f); lineTo(10f, 21f)
                moveTo(14f, 17f); lineTo(14f, 21f)
                moveTo(3f, 10f); lineTo(7f, 10f)
                moveTo(3f, 14f); lineTo(7f, 14f)
                moveTo(17f, 10f); lineTo(21f, 10f)
                moveTo(17f, 14f); lineTo(21f, 14f)
            }
        }
    }

    val Book: ImageVector by lazy {
        strokeIcon("Book") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(5f, 4.5f)
                curveTo(5f, 3.7f, 5.7f, 3f, 6.5f, 3f)
                lineTo(19f, 3f)
                lineTo(19f, 19f)
                lineTo(6.5f, 19f)
                curveTo(5.7f, 19f, 5f, 19.7f, 5f, 20.5f)
                close()
                moveTo(5f, 18.5f)
                lineTo(5f, 4.5f)
                moveTo(19f, 19f)
                lineTo(19f, 21f)
                lineTo(6.5f, 21f)
                curveTo(5.7f, 21f, 5f, 20.3f, 5f, 19.5f)
            }
        }
    }

    val Pin: ImageVector by lazy {
        strokeIcon("Pin") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(15f, 4f)
                lineTo(20f, 9f)
                lineTo(16f, 12f)
                lineTo(14.5f, 16.5f)
                lineTo(7.5f, 9.5f)
                lineTo(12f, 8f)
                close()
                moveTo(10.5f, 13.5f)
                lineTo(4f, 20f)
            }
        }
    }

    val Archive: ImageVector by lazy {
        strokeIcon("Archive") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(3f, 5f)
                lineTo(21f, 5f)
                lineTo(21f, 9f)
                lineTo(3f, 9f)
                close()
                moveTo(5f, 9f)
                lineTo(5f, 18f)
                curveTo(5f, 19.1f, 5.9f, 20f, 7f, 20f)
                lineTo(17f, 20f)
                curveTo(18.1f, 20f, 19f, 19.1f, 19f, 18f)
                lineTo(19f, 9f)
                moveTo(10f, 13f)
                lineTo(14f, 13f)
            }
        }
    }

    val QrCode: ImageVector by lazy {
        strokeIcon("QrCode") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(4f, 4f); lineTo(10f, 4f); lineTo(10f, 10f); lineTo(4f, 10f); close()
                moveTo(14f, 4f); lineTo(20f, 4f); lineTo(20f, 10f); lineTo(14f, 10f); close()
                moveTo(4f, 14f); lineTo(10f, 14f); lineTo(10f, 20f); lineTo(4f, 20f); close()
                moveTo(14f, 14f); lineTo(16.5f, 14f); lineTo(16.5f, 16.5f)
                moveTo(14f, 20f); lineTo(16.5f, 20f)
                moveTo(20f, 14f); lineTo(20f, 20f); lineTo(19f, 20f)
            }
        }
    }

    val MessageSquare: ImageVector by lazy {
        strokeIcon("MessageSquare") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(20f, 14f)
                curveTo(20f, 15.1f, 19.1f, 16f, 18f, 16f)
                lineTo(8f, 16f)
                lineTo(4f, 20f)
                lineTo(4f, 6f)
                curveTo(4f, 4.9f, 4.9f, 4f, 6f, 4f)
                lineTo(18f, 4f)
                curveTo(19.1f, 4f, 20f, 4.9f, 20f, 6f)
                close()
            }
        }
    }

    val CheckCircle: ImageVector by lazy {
        strokeIcon("CheckCircle") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(12f, 3f)
                arcTo(9f, 9f, 0f, true, true, 11.99f, 3f)
                moveTo(8.5f, 12.2f)
                lineTo(10.8f, 14.5f)
                lineTo(15.8f, 9.5f)
            }
        }
    }

    val StopCircle: ImageVector by lazy {
        strokeIcon("StopCircle") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(12f, 3f)
                arcTo(9f, 9f, 0f, true, true, 11.99f, 3f)
                moveTo(9f, 9f)
                lineTo(15f, 9f)
                lineTo(15f, 15f)
                lineTo(9f, 15f)
                close()
            }
        }
    }

    val MinusCircle: ImageVector by lazy {
        strokeIcon("MinusCircle") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(12f, 3f)
                arcTo(9f, 9f, 0f, true, true, 11.99f, 3f)
                moveTo(8f, 12f)
                lineTo(16f, 12f)
            }
        }
    }

    val WifiOff: ImageVector by lazy {
        strokeIcon("WifiOff") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(3f, 3f)
                lineTo(21f, 21f)
                moveTo(8.5f, 15.5f)
                curveTo(10.4f, 13.7f, 13.6f, 13.7f, 15.5f, 15.5f)
                moveTo(5.5f, 12.2f)
                curveTo(6.7f, 11.1f, 8.1f, 10.3f, 9.5f, 9.9f)
                moveTo(14.5f, 9.9f)
                curveTo(15.9f, 10.3f, 17.3f, 11.1f, 18.5f, 12.2f)
                moveTo(12f, 19f)
                lineTo(12.01f, 19f)
            }
        }
    }

    val Users: ImageVector by lazy {
        strokeIcon("Users") {
            path(
                stroke = stroke,
                strokeLineWidth = 1.7f,
                strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round,
            ) {
                moveTo(9f, 7f)
                arcTo(3f, 3f, 0f, true, true, 8.99f, 7f)
                moveTo(3f, 19f)
                curveTo(3f, 16.2f, 5.7f, 14f, 9f, 14f)
                curveTo(12.3f, 14f, 15f, 16.2f, 15f, 19f)
                moveTo(16f, 8f)
                arcTo(2.5f, 2.5f, 0f, true, true, 15.99f, 8f)
                moveTo(17f, 14.3f)
                curveTo(19.3f, 14.8f, 21f, 16.7f, 21f, 19f)
            }
        }
    }
}
