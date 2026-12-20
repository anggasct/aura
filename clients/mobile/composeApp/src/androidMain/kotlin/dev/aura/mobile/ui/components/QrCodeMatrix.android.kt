package dev.aura.mobile.ui.components

import com.google.zxing.BarcodeFormat
import com.google.zxing.EncodeHintType
import com.google.zxing.qrcode.QRCodeWriter

actual fun encodeQrMatrix(content: String): QrBitMatrix? = runCatching {
    val hints = mapOf(EncodeHintType.MARGIN to 1)
    val bitMatrix = QRCodeWriter().encode(content, BarcodeFormat.QR_CODE, 0, 0, hints)
    val w = bitMatrix.width
    val h = bitMatrix.height
    val dim = maxOf(w, h)
    val bits = BooleanArray(dim * dim)
    for (y in 0 until h) {
        for (x in 0 until w) {
            bits[y * dim + x] = bitMatrix.get(x, y)
        }
    }
    QrBitMatrix(dim, bits)
}.getOrNull()
