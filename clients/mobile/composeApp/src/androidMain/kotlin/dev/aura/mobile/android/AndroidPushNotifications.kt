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
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import dev.aura.mobile.AuraApplication
import dev.aura.mobile.MainActivity
import dev.aura.mobile.R
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.PushRegistrationRequest
import dev.aura.mobile.protocol.PushWakeupPayload
import dev.aura.mobile.relay.RelayProtocol
import dev.aura.mobile.relay.toRelayRouteConfig
import dev.aura.mobile.security.AndroidSecureCredentialStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.QuietHoursPolicy
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnifiedPushValidator
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import java.util.Calendar

object AndroidPushNotifications {
    const val CHANNEL_APPROVALS = "aura_approvals"
    const val CHANNEL_TASKS = "aura_tasks"
    const val CHANNEL_PROACTIVE = "aura_proactive"

    const val EXTRA_EVENT_TYPE = "dev.aura.mobile.extra.EVENT_TYPE"
    const val EXTRA_REF_ID = "dev.aura.mobile.extra.REF_ID"
    const val ACTION_UNIFIEDPUSH_REGISTER = "org.unifiedpush.android.distributor.REGISTER"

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

    fun registerUnifiedPushDistributor(
        context: Context,
        distributorPackage: String,
        token: String,
    ) {
        val registerIntent = Intent(ACTION_UNIFIEDPUSH_REGISTER).apply {
            setPackage(distributorPackage)
            putExtra("token", token)
            putExtra("application", context.packageName)
            val messenger = PendingIntent.getBroadcast(
                context,
                0,
                Intent(context, AndroidUnifiedPushReceiver::class.java),
                PendingIntent.FLAG_IMMUTABLE,
            )
            putExtra("app", messenger)
        }
        context.sendBroadcast(registerIntent)
    }

    internal fun resolveNotificationDelivery(
        payload: PushWakeupPayload,
        paired: PairedDeviceState?,
        nowMinutes: Int,
    ): NotificationSpec {
        val quietActive = paired != null && QuietHoursPolicy.isQuietNow(
            nowMinutes = nowMinutes,
            startMinutes = paired.quietHoursStartMinutes,
            endMinutes = paired.quietHoursEndMinutes,
            enabled = paired.quietHoursEnabled,
        )
        val base = when (payload.eventType) {
            "approval" -> NotificationSpec(
                channelId = CHANNEL_APPROVALS,
                title = "Approval required",
                body = "Open Aura to inspect full arguments and decide.",
                priority = NotificationCompat.PRIORITY_HIGH,
                silent = false,
            )
            "clarification" -> NotificationSpec(
                channelId = CHANNEL_TASKS,
                title = "Aura has a question",
                body = "Tap to answer and resume your turn.",
                priority = NotificationCompat.PRIORITY_HIGH,
                silent = false,
            )
            "turn_completed" -> NotificationSpec(
                channelId = CHANNEL_TASKS,
                title = "Task finished",
                body = "Tap to view the result in Aura.",
                priority = NotificationCompat.PRIORITY_DEFAULT,
                silent = false,
            )
            "incoming_call" -> NotificationSpec(
                channelId = CHANNEL_APPROVALS,
                title = "Aura Voice",
                body = "Tap to open voice session.",
                priority = NotificationCompat.PRIORITY_HIGH,
                silent = false,
            )
            else -> NotificationSpec(
                channelId = CHANNEL_PROACTIVE,
                title = "Aura update",
                body = "Tap to open in Aura.",
                priority = NotificationCompat.PRIORITY_DEFAULT,
                silent = false,
            )
        }
        return if (quietActive) {
            base.copy(priority = NotificationCompat.PRIORITY_LOW, silent = true)
        } else {
            base
        }
    }

    fun showContentFreeNotification(
        context: Context,
        payload: PushWakeupPayload,
        paired: PairedDeviceState? = null,
    ) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            val granted = ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) ==
                PackageManager.PERMISSION_GRANTED
            if (!granted) return
        }
        ensureChannels(context)

        val cal = Calendar.getInstance()
        val nowMinutes = cal.get(Calendar.HOUR_OF_DAY) * 60 + cal.get(Calendar.MINUTE)
        val spec = resolveNotificationDelivery(payload, paired, nowMinutes)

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

        val notification = NotificationCompat.Builder(context, spec.channelId)
            .setSmallIcon(R.drawable.ic_aura_notification)
            .setContentTitle(spec.title)
            .setContentText(spec.body)
            .setPriority(spec.priority)
            .setSilent(spec.silent)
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

    internal data class NotificationSpec(
        val channelId: String,
        val title: String,
        val body: String,
        val priority: Int,
        val silent: Boolean,
    )
}

class AndroidUnifiedPushReceiver : BroadcastReceiver() {
    companion object {
        private const val LOG_TAG = "AuraSecureStore"
        const val ACTION_NEW_ENDPOINT = "org.unifiedpush.android.connector.NEW_ENDPOINT"
        const val ACTION_MESSAGE = "org.unifiedpush.android.connector.MESSAGE"
        const val ACTION_UNREGISTERED = "org.unifiedpush.android.connector.UNREGISTERED"

        internal fun shouldAcceptBroadcast(
            paired: PairedDeviceState?,
            senderPackage: String?,
            intentToken: String?,
        ): Boolean {
            if (paired == null) return false
            return UnifiedPushValidator.isAuthorizedBroadcast(
                registeredDistributor = paired.unifiedPushDistributor,
                registeredToken = paired.unifiedPushToken,
                senderPackage = senderPackage,
                intentToken = intentToken,
            )
        }
    }

    override fun onReceive(context: Context, intent: Intent) {
        val action = intent.action ?: return
        if (action != ACTION_MESSAGE && action != ACTION_NEW_ENDPOINT && action != ACTION_UNREGISTERED) {
            return
        }
        val senderPackage = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            sentFromPackage
        } else {
            null
        }
        val intentToken = intent.getStringExtra("token")
        val pending = goAsync()
        val executionScope = (context.applicationContext as? AuraApplication)?.container?.appScope
            ?: CoroutineScope(SupervisorJob() + Dispatchers.IO)
        executionScope.launch(Dispatchers.IO) {
            try {
                val credStore = resolveCredentialStore(context)
                val paired = credStore.load()
                if (!shouldAcceptBroadcast(paired, senderPackage, intentToken)) {
                    Log.w(LOG_TAG, "Rejected unauthorized UnifiedPush broadcast action=$action")
                    return@launch
                }
                val authorized = paired ?: return@launch
                when (action) {
                    ACTION_MESSAGE -> {
                        val raw = intent.getByteArrayExtra("bytesMessage")?.decodeToString()
                            ?: intent.getStringExtra("message")
                            ?: return@launch
                        val payload = runCatching {
                            AuraWireJson.decodeFromString(PushWakeupPayload.serializer(), raw)
                        }.getOrNull() ?: return@launch
                        if (payload.v == 1) {
                            AndroidPushNotifications.showContentFreeNotification(context, payload, authorized)
                        }
                    }

                    ACTION_NEW_ENDPOINT -> {
                        val endpoint = intent.getStringExtra("endpoint")?.trim().orEmpty()
                        if (endpoint.isEmpty()) return@launch
                        val (api, ownsClient) = resolveApiClient(context, authorized) ?: return@launch
                        try {
                            api.registerPush(
                                baseUrl = authorized.baseUrl,
                                credential = authorized.credential,
                                request = PushRegistrationRequest(
                                    pushProvider = "unifiedpush",
                                    pushTarget = endpoint,
                                ),
                            )
                            credStore.save(authorized.copy(pushProvider = "unifiedpush", pushTarget = endpoint))
                        } finally {
                            if (ownsClient) {
                                api.close()
                            }
                        }
                    }

                    ACTION_UNREGISTERED -> {
                        val (api, ownsClient) = resolveApiClient(context, authorized) ?: return@launch
                        try {
                            api.unregisterPush(authorized.baseUrl, authorized.credential)
                            credStore.save(
                                authorized.copy(
                                    pushProvider = null,
                                    pushTarget = null,
                                    unifiedPushDistributor = null,
                                    unifiedPushToken = null,
                                ),
                            )
                        } finally {
                            if (ownsClient) {
                                api.close()
                            }
                        }
                    }
                }
            } catch (_: Exception) {
            } finally {
                pending.finish()
            }
        }
    }

    private fun resolveCredentialStore(context: Context): SecureCredentialStore {
        val app = context.applicationContext as? AuraApplication
        return app?.container?.credentialStore ?: AndroidSecureCredentialStore(context)
    }

    private suspend fun resolveApiClient(
        context: Context,
        paired: PairedDeviceState,
    ): Pair<AuraApiClient, Boolean>? {
        val app = context.applicationContext as? AuraApplication
        if (app != null) {
            app.container.relayManager?.setPersistentRoute(paired.toRelayRouteConfig())
            return app.container.apiClient to false
        }
        if (RelayProtocol.isRelaySyntheticUrl(paired.baseUrl)) {
            Log.w(LOG_TAG, "Skipping push registration without relay container for synthetic relay host")
            return null
        }
        return AuraApiClient() to true
    }
}
