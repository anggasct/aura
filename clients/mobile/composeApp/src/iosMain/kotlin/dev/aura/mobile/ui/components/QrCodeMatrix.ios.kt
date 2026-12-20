package dev.aura.mobile.ui.components

actual fun encodeQrMatrix(content: String): QrBitMatrix? = IsoQrEncoder.encode(content)
