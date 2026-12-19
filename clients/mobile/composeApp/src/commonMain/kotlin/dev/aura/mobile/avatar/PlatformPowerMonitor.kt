package dev.aura.mobile.avatar

import androidx.compose.runtime.Composable

data class PlatformPowerStatus(
    val powerSaverEnabled: Boolean = false,
    val thermalState: ThermalState = ThermalState.NOMINAL,
)

@Composable
expect fun rememberPlatformPowerStatus(): PlatformPowerStatus
