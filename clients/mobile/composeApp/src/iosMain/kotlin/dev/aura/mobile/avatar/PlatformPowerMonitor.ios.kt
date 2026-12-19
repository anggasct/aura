package dev.aura.mobile.avatar

import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import platform.Foundation.NSNotificationCenter
import platform.Foundation.NSProcessInfo
import platform.Foundation.NSProcessInfoPowerStateDidChangeNotification
import platform.Foundation.NSProcessInfoThermalStateCritical
import platform.Foundation.NSProcessInfoThermalStateDidChangeNotification
import platform.Foundation.NSProcessInfoThermalStateFair
import platform.Foundation.NSProcessInfoThermalStateNominal
import platform.Foundation.NSProcessInfoThermalStateSerious
import platform.Foundation.lowPowerModeEnabled
import platform.Foundation.thermalState

private fun currentIosPowerStatus(): PlatformPowerStatus {
    val info = NSProcessInfo.processInfo
    val thermal = when (info.thermalState) {
        NSProcessInfoThermalStateNominal -> ThermalState.NOMINAL
        NSProcessInfoThermalStateFair -> ThermalState.LIGHT
        NSProcessInfoThermalStateSerious -> ThermalState.MODERATE
        NSProcessInfoThermalStateCritical -> ThermalState.SEVERE
        else -> ThermalState.NOMINAL
    }
    return PlatformPowerStatus(
        powerSaverEnabled = info.lowPowerModeEnabled,
        thermalState = thermal,
    )
}

@Composable
actual fun rememberPlatformPowerStatus(): PlatformPowerStatus {
    var status by remember { mutableStateOf(currentIosPowerStatus()) }

    DisposableEffect(Unit) {
        val center = NSNotificationCenter.defaultCenter
        val powerObserver = center.addObserverForName(
            name = NSProcessInfoPowerStateDidChangeNotification,
            `object` = null,
            queue = null,
        ) {
            status = currentIosPowerStatus()
        }
        val thermalObserver = center.addObserverForName(
            name = NSProcessInfoThermalStateDidChangeNotification,
            `object` = null,
            queue = null,
        ) {
            status = currentIosPowerStatus()
        }
        onDispose {
            center.removeObserver(powerObserver)
            center.removeObserver(thermalObserver)
        }
    }

    return status
}
