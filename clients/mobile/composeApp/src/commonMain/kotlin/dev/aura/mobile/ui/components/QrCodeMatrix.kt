package dev.aura.mobile.ui.components

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

class QrBitMatrix(
    val size: Int,
    private val bits: BooleanArray,
) {
    fun get(x: Int, y: Int): Boolean {
        if (x !in 0 until size || y !in 0 until size) return false
        return bits[y * size + x]
    }
}

expect fun encodeQrMatrix(content: String): QrBitMatrix?

@Composable
fun QrCodeDisplay(
    content: String,
    modifier: Modifier = Modifier,
    size: Dp = 188.dp,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val matrix = remember(content) {
        if (content.isBlank()) null else encodeQrMatrix(content)
    }

    Box(
        modifier = modifier
            .size(size)
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(Color.White)
            .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Lg))
            .padding(12.dp),
        contentAlignment = Alignment.Center,
    ) {
        if (matrix != null && matrix.size > 0) {
            Canvas(modifier = Modifier.fillMaxSize()) {
                val cellW = this.size.width / matrix.size.toFloat()
                val cellH = this.size.height / matrix.size.toFloat()
                for (y in 0 until matrix.size) {
                    for (x in 0 until matrix.size) {
                        if (matrix.get(x, y)) {
                            drawRect(
                                color = Color.Black,
                                topLeft = Offset(x * cellW, y * cellH),
                                size = Size(cellW + 0.5f, cellH + 0.5f),
                            )
                        }
                    }
                }
            }
        } else {
            Text(
                text = content.ifBlank { "No QR payload" },
                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                color = Color.Black,
                textAlign = TextAlign.Center,
            )
        }
    }
}
