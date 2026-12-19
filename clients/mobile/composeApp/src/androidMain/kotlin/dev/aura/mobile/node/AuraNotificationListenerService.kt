package dev.aura.mobile.node

import android.app.Notification
import android.service.notification.NotificationListenerService
import android.service.notification.StatusBarNotification
import dev.aura.mobile.AuraApplication
import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.protocol.NodeEventFrame
import dev.aura.mobile.protocol.NodeNotificationFilter
import dev.aura.mobile.protocol.sanitizeUntrustedDisplay
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import java.time.Instant

object NotificationRelayFilter {
    const val MAX_JSON_BYTES = 16 * 1024

    fun shouldRelay(
        sourcePackage: String,
        ownPackage: String,
        filters: List<NodeNotificationFilter>,
    ): Boolean {
        if (sourcePackage.isBlank() || sourcePackage == ownPackage) return false
        val denied = filters.filter { it.mode == "deny" }.map { it.packageName }.toSet()
        if (sourcePackage in denied) return false
        val allowed = filters.filter { it.mode == "allow" }.map { it.packageName }.toSet()
        if (allowed.isNotEmpty() && sourcePackage !in allowed) return false
        return true
    }

    fun buildRelayedEvent(
        sourcePackage: String,
        notificationKey: String,
        postTimeMs: Long,
        title: String,
        text: String,
    ): NodeEventFrame {
        val safeTitle = sanitizeUntrustedDisplay(title, 256)
        val safeText = sanitizeUntrustedDisplay(text, 4096)
        val dedupeRaw = "$sourcePackage|$notificationKey|$postTimeMs"
        val dedupeKey = HexCodec.encodeLower(PlatformCrypto.sha256(dedupeRaw.encodeToByteArray()))
        val payload = buildJsonObject {
            put("package_name", sourcePackage)
            put("title", safeTitle)
            put("text", safeText)
            put("post_time_ms", postTimeMs)
        }
        val cappedPayload = if (payload.toString().encodeToByteArray().size <= MAX_JSON_BYTES) {
            payload
        } else {
            buildJsonObject {
                put("package_name", sourcePackage)
                put("title", safeTitle.take(128))
                put("text", safeText.take(2048))
                put("post_time_ms", postTimeMs)
                put("truncated", true)
            }
        }
        return NodeEventFrame(
            eventKind = "notification.relayed",
            dedupeKey = dedupeKey,
            occurredAt = Instant.ofEpochMilli(postTimeMs).toString(),
            payload = cappedPayload,
        )
    }
}

class AuraNotificationListenerService : NotificationListenerService() {
    private val serviceScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    override fun onNotificationPosted(sbn: StatusBarNotification?) {
        if (sbn == null) return
        val pkg = sbn.packageName.orEmpty()
        if (pkg == packageName) return
        val extras = sbn.notification?.extras ?: return
        val title = extras.getCharSequence(Notification.EXTRA_TITLE)?.toString().orEmpty()
        val text = extras.getCharSequence(Notification.EXTRA_TEXT)?.toString().orEmpty()
        if (title.isBlank() && text.isBlank()) return

        serviceScope.launch {
            val container = (application as? AuraApplication)?.container ?: return@launch
            val filters = runCatching { container.localStore.listNodeNotificationFilters() }.getOrDefault(emptyList())
            if (!NotificationRelayFilter.shouldRelay(pkg, packageName, filters)) return@launch
            val event = NotificationRelayFilter.buildRelayedEvent(
                sourcePackage = pkg,
                notificationKey = sbn.key.orEmpty(),
                postTimeMs = sbn.postTime,
                title = title,
                text = text,
            )
            runCatching { container.localStore.enqueueNodeEvent(event) }
            runCatching { container.controller.flushNodeEventsIfOnline() }
        }
    }

    override fun onDestroy() {
        serviceScope.cancel()
        super.onDestroy()
    }
}
