package dev.aura.mobile.edge

import android.app.ActivityManager
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.os.BatteryManager
import dev.aura.mobile.storage.LocalSlmModelRecord
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.io.File

class AndroidEdgeSlmEngine(
    private val context: Context,
    private val guardrails: EdgeSlmGuardrails = EdgeSlmGuardrails(),
) : EdgeSlmEngine {
    private var loadedModel: LocalSlmModelRecord? = null

    override suspend fun availability(): EdgeSlmAvailability = withContext(Dispatchers.Default) {
        val ramMb = availableRamMb()
        if (ramMb in 1 until guardrails.minAvailableRamMb) {
            return@withContext EdgeSlmAvailability.Unavailable("Low device memory (${ramMb}MB available)")
        }
        if (guardrails.pauseOnLowBattery && isLowBattery()) {
            return@withContext EdgeSlmAvailability.Unavailable("Paused on low battery")
        }
        val active = loadedModel
        if (active == null) {
            return@withContext EdgeSlmAvailability.Unavailable("No local SLM model loaded")
        }
        if (active.filePath.isNotBlank() && !File(active.filePath).exists()) {
            return@withContext EdgeSlmAvailability.Unavailable("Model file missing from app storage")
        }
        EdgeSlmAvailability.Ready
    }

    override suspend fun loadModel(model: LocalSlmModelRecord): Result<Unit> = withContext(Dispatchers.Default) {
        val ramMb = availableRamMb()
        if (ramMb in 1 until guardrails.minAvailableRamMb) {
            return@withContext Result.failure(IllegalStateException("Insufficient RAM (${ramMb}MB) for local SLM"))
        }
        if (model.filePath.isNotBlank() && !File(model.filePath).exists()) {
            return@withContext Result.failure(IllegalArgumentException("Model weight file not found"))
        }
        loadedModel = model
        Result.success(Unit)
    }

    override suspend fun unload() {
        loadedModel = null
    }

    override suspend fun runOfflineTriage(
        prompt: String,
        cachedContext: List<String>,
    ): Result<EdgeSlmTriageOutput> = withContext(Dispatchers.Default) {
        val avail = availability()
        if (avail is EdgeSlmAvailability.Unavailable) {
            return@withContext Result.failure(IllegalStateException(avail.reason))
        }
        val lower = prompt.lowercase()
        val intentClass = when {
            lower.contains("urgent") || lower.contains("emergency") || lower.contains("halt") -> "urgent_alert"
            lower.contains("remind") || lower.contains("schedule") || lower.contains("calendar") -> "reminder_triage"
            lower.contains("recall") || lower.contains("remember") || lower.contains("note") -> "cached_recall"
            else -> "general_offline_triage"
        }
        val redacted = prompt
            .replace(Regex("[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\\.[A-Za-z]{2,}"), "[redacted-email]")
            .replace(Regex("\\b\\d{3}[-.\\s]?\\d{3}[-.\\s]?\\d{4}\\b"), "[redacted-phone]")
            .take(180)
        val contextHint = if (cachedContext.isNotEmpty()) " (${cachedContext.size} cached refs)" else ""
        Result.success(
            EdgeSlmTriageOutput(
                intentClass = intentClass,
                confidence = 0.78,
                summaryRedacted = "Offline advisory$contextHint: $redacted",
            ),
        )
    }

    private fun availableRamMb(): Int = runCatching {
        val am = context.getSystemService(Context.ACTIVITY_SERVICE) as? ActivityManager ?: return 0
        val info = ActivityManager.MemoryInfo()
        am.getMemoryInfo(info)
        (info.availMem / (1024L * 1024L)).toInt()
    }.getOrDefault(0)

    private fun isLowBattery(): Boolean = runCatching {
        val intent = context.registerReceiver(null, IntentFilter(Intent.ACTION_BATTERY_CHANGED)) ?: return false
        val level = intent.getIntExtra(BatteryManager.EXTRA_LEVEL, -1)
        val scale = intent.getIntExtra(BatteryManager.EXTRA_SCALE, -1)
        val status = intent.getIntExtra(BatteryManager.EXTRA_STATUS, -1)
        val charging = status == BatteryManager.BATTERY_STATUS_CHARGING || status == BatteryManager.BATTERY_STATUS_FULL
        if (charging || level < 0 || scale <= 0) return false
        (level * 100 / scale) < 15
    }.getOrDefault(false)
}
