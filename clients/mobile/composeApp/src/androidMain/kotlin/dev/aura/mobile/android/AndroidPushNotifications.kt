package dev.aura.mobile.android

import android.Manifest
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import dev.aura.mobile.MainActivity
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.PushRegistrationRequest
import dev.aura.mobile.protocol.PushWakeupPayload
import dev.aura.mobile.security.AndroidSecureCredentialStore
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch

object AndroidPushNotifications {
    const val CHANNEL_APPROVALS = "aura_approvals"
    const val CHANNEL_TASKS = "aura_tasks"
    const val CHANNEL_PROACTIVE = "aura_proactive"

    const val EXTRA_EVENT_TYPE = "dev.aura.mobile.extra.EVENT_TYPE"
    const val EXTRA_REF_ID = "dev.aura.mobile.extra.REF_ID"

    fun ensureChannels(context: Context) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        val mgr = context.getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager ?: return

        val approvals = NotificationChannel(
            CHANNEL_APPROVALS,
            "Approvals",
            NotificationManager.IMPORTANCE_HIGH,
        ).apply {
            description = "Action approvals and security prompts from Aura"
            setBypassDnd(true)
        }
        val tasks = NotificationChannel(
            CHANNEL_TASKS,
            "Completed Tasks",
            NotificationManager.IMPORTANCE_DEFAULT,
        ).apply {
            description = "Finished background tasks and clarifications"
        }
        val proactive = NotificationChannel(
            CHANNEL_PROACTIVE,
            "Proactive Alerts",
            NotificationManager.IMPORTANCE_DEFAULT,
        ).apply {
            description = "Scheduled briefs and proactive updates"
        }
        mgr.createNotificationChannels(listOf(approvals, tasks, proactive))
    }

    fun showContentFreeNotification(context: Context, payload: PushWakeupPayload) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            val granted = ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) ==
                PackageManager.PERMISSION_GRANTED
            if (!granted) return
        }
        ensureChannels(context)

        val (channelId, title, body, priority) = when (payload.eventType) {
            "approval" -> NotificationSpec(
                channelId = CHANNEL_APPROVALS,
                title = "Approval required",
                body = "Open Aura to inspect full arguments and decide.",
                priority = NotificationCompat.PRIORITY_HIGH,
            )
            "clarification" -> NotificationSpec(
                channelId = CHANNEL_TASKS,
                title = "Aura has a question",
                body = "Tap to answer and resume your turn.",
                priority = NotificationCompat.PRIORITY_HIGH,
            )
            "turn_completed" -> NotificationSpec(
                channelId = CHANNEL_TASKS,
                title = "Task finished",
                body = "Tap to view the result in Aura.",
                priority = NotificationCompat.PRIORITY_DEFAULT,
            )
            "incoming_call" -> NotificationSpec(
                channelId = CHANNEL_APPROVALS,
                title = "Aura Voice",
                body = "Tap to open voice session.",
                priority = NotificationCompat.PRIORITY_HIGH,
            )
            else -> NotificationSpec(
                channelId = CHANNEL_PROACTIVE,
                title = "Aura update",
                body = "Tap to open in Aura.",
                priority = NotificationCompat.PRIORITY_DEFAULT,
            )
        }

        val tapIntent = Intent(context, MainActivity::class.java).apply {
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
            putExtra(EXTRA_EVENT_TYPE, payload.eventType)
            putExtra(EXTRA_REF_ID, payload.refId)
        }
        val notifId = (payload.collapseKey ?: "${payload.eventType}:${payload.refId}").hashCode()
        val pendingIntent = PendingIntent.getActivity(
            context,
            notifId,
            tapIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )

        val notification = NotificationCompat.Builder(context, channelId)
            .setSmallIcon(android.R.drawable.ic_dialog_info)
            .setContentTitle(title)
            .setContentText(body)
            .setPriority(priority)
            .setCategory(
                if (payload.eventType == "approval") {
                    NotificationCompat.CATEGORY_ALARM
                } else {
                    NotificationCompat.CATEGORY_MESSAGE
                },
            )
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setAutoCancel(true)
            .setContentIntent(pendingIntent)
            .build()

        runCatching {
            NotificationManagerCompat.from(context).notify(notifId, notification)
        }
    }

    private data class NotificationSpec(
        val channelId: String,
        val title: String,
        val body: String,
        val priority: Int,
    )
}

class AndroidUnifiedPushReceiver : BroadcastReceiver() {
    companion object {
        const val ACTION_NEW_ENDPOINT = "org.unifiedpush.android.connector.NEW_ENDPOINT"
        const val ACTION_MESSAGE = "org.unifiedpush.android.connector.MESSAGE"
        const val ACTION_UNREGISTERED = "org.unifiedpush.android.connector.UNREGISTERED"
    }

    private val receiverScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    override fun onReceive(context: Context, intent: Intent) {
        when (intent.action) {
            ACTION_MESSAGE -> {
                val raw = intent.getByteArrayExtra("bytesMessage")?.decodeToString()
                    ?: intent.getStringExtra("message")
                    ?: return
                val payload = runCatching {
                    AuraWireJson.decodeFromString(PushWakeupPayload.serializer(), raw)
                }.getOrNull() ?: return
                if (payload.v == 1) {
                    AndroidPushNotifications.showContentFreeNotification(context, payload)
                }
            }

            ACTION_NEW_ENDPOINT -> {
                val endpoint = intent.getStringExtra("endpoint")?.trim().orEmpty()
                if (endpoint.isEmpty()) return
                val pending = goAsync()
                receiverScope.launch {
                    try {
                        val credStore = AndroidSecureCredentialStore(context)
                        val paired = credStore.load() ?: return@launch
                        val api = AuraApiClient()
                        try {
                            api.registerPush(
                                baseUrl = paired.baseUrl,
                                credential = paired.credential,
                                request = PushRegistrationRequest(
                                    pushProvider = "unifiedpush",
                                    pushTarget = endpoint,
                                ),
                            )
                            credStore.save(paired.copy(pushProvider = "unifiedpush", pushTarget = endpoint))
                        } finally {
                            api.close()
                        }
                    } catch (_: Exception) {
                        // Registration retries on next distributor refresh or manual Settings save.
                    } finally {
                        pending.finish()
                    }
                }
            }

            ACTION_UNREGISTERED -> {
                val pending = goAsync()
                receiverScope.launch {
                    try {
                        val credStore = AndroidSecureCredentialStore(context)
                        val paired = credStore.load() ?: return@launch
                        val api = AuraApiClient()
                        try {
                            api.unregisterPush(paired.baseUrl, paired.credential)
                            credStore.save(paired.copy(pushProvider = null, pushTarget = null))
                        } finally {
                            api.close()
                        }
                    } catch (_: Exception) {
                        // Ignore best-effort cleanup failure.
                    } finally {
                        pending.finish()
                    }
                }
            }
        }
    }
}
