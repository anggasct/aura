package dev.aura.mobile

import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.MultiFormatReader
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeWriter
import dev.aura.mobile.android.extractCompactLuminance
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Test
import java.nio.ByteBuffer

class QrScannerLuminanceTest {

    @Test
    fun extractsCompactLuminanceWithRowStrideAndUnpaddedLastRow() {
        val width = 4
        val height = 3
        val rowStride = 6 // 2 padding bytes per row, except last row omitted (Qualcomm/Xiaomi HAL)
        val raw = byteArrayOf(
            1, 2, 3, 4, 99, 99,
            5, 6, 7, 8, 99, 99,
            9, 10, 11, 12,
        )

        val compact = extractCompactLuminance(
            buffer = ByteBuffer.wrap(raw),
            width = width,
            height = height,
            rowStride = rowStride,
            pixelStride = 1,
        )

        assertArrayEquals(
            byteArrayOf(1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12),
            compact,
        )
    }

    @Test
    fun decodesDenseAuraPairingQrFromRowStridePaddedBuffer() {
        val payload = "aura://pair?v=1&url=https%3A%2F%2Faura.example.com&fp=sha256%3A" + "a".repeat(64) + "&code=SETUP-123456"
        val size = 320
        val matrix = QRCodeWriter().encode(payload, BarcodeFormat.QR_CODE, size, size)

        // Simulate rowStride padding of +64 bytes per row (like Qualcomm 64-byte alignment)
        val rowStride = size + 64
        val padded = ByteArray(rowStride * (size - 1) + size) { 0x7F.toByte() }
        for (y in 0 until size) {
            val rowOffset = y * rowStride
            for (x in 0 until size) {
                padded[rowOffset + x] = if (matrix[x, y]) 0x00.toByte() else 0xFF.toByte()
            }
        }

        val compact = extractCompactLuminance(
            buffer = ByteBuffer.wrap(padded),
            width = size,
            height = size,
            rowStride = rowStride,
            pixelStride = 1,
        )
        val source = PlanarYUVLuminanceSource(compact, size, size, 0, 0, size, size, false)
        val reader = MultiFormatReader().apply {
            setHints(
                mapOf(
                    DecodeHintType.POSSIBLE_FORMATS to listOf(BarcodeFormat.QR_CODE),
                    DecodeHintType.TRY_HARDER to true,
                    DecodeHintType.ALSO_INVERTED to true,
                ),
            )
        }
        val decoded = reader.decodeWithState(BinaryBitmap(HybridBinarizer(source))).text
        assertEquals(payload, decoded)
    }
}
