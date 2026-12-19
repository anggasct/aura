package dev.aura.mobile.avatar

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.os.Build
import android.os.PowerManager
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext

private fun mapAndroidThermalStatus(status: Int): ThermalState = when (status) {
    PowerManager.THERMAL_STATUS_NONE -> ThermalState.NOMINAL
    PowerManager.THERMAL_STATUS_LIGHT -> ThermalState.LIGHT
    PowerManager.THERMAL_STATUS_MODERATE -> ThermalState.MODERATE
    else -> ThermalState.SEVERE
}

@Composable
actual fun rememberPlatformPowerStatus(): PlatformPowerStatus {
    val context = LocalContext.current
    val pm = remember(context) { context.getSystemService(Context.POWER_SERVICE) as? PowerManager }

    var status by remember(pm) {
        mutableStateOf(
            PlatformPowerStatus(
                powerSaverEnabled = pm?.isPowerSaveMode == true,
                thermalState = if (pm != null && Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    mapAndroidThermalStatus(pm.currentThermalStatus)
                } else {
                    ThermalState.NOMINAL
                },
            ),
        )
    }

    DisposableEffect(context, pm) {
        val receiver = object : BroadcastReceiver() {
            override fun onReceive(ctx: Context?, intent: Intent?) {
                if (intent?.action == PowerManager.ACTION_POWER_SAVE_MODE_CHANGED) {
                    status = status.copy(powerSaverEnabled = pm?.isPowerSaveMode == true)
                }
            }
        }
        val filter = IntentFilter(PowerManager.ACTION_POWER_SAVE_MODE_CHANGED)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            context.registerReceiver(receiver, filter, Context.RECEIVER_NOT_EXPORTED)
        } else {
            @Suppress("UnspecifiedRegisterReceiverFlag")
            context.registerReceiver(receiver, filter)
        }

        val thermalListener = if (pm != null && Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            val listener = PowerManager.OnThermalStatusChangedListener { thermal ->
                status = status.copy(thermalState = mapAndroidThermalStatus(thermal))
            }
            pm.addThermalStatusListener(listener)
            listener
        } else {
            null
        }

        onDispose {
            runCatching { context.unregisterReceiver(receiver) }
            if (pm != null && thermalListener != null && Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                runCatching { pm.removeThermalStatusListener(thermalListener) }
            }
        }
    }

    return status
}
