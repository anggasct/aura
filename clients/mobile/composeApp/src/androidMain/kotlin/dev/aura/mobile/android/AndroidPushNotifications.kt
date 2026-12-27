package dev.aura.mobile.android

import android.Manifest
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import androidx.work.BackoffPolicy
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.ExistingWorkPolicy
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import com.google.android.gms.tasks.Task
import com.google.firebase.FirebaseApp
import com.google.firebase.FirebaseOptions
import com.google.firebase.messaging.FirebaseMessaging
import com.google.firebase.messaging.FirebaseMessagingService
import com.google.firebase.messaging.RemoteMessage
import dev.aura.mobile.AuraApplication
import dev.aura.mobile.BuildConfig
import dev.aura.mobile.MainActivity
import dev.aura.mobile.R
import dev.aura.mobile.crypto.PushDeliveryDeduper
import dev.aura.mobile.domain.PlatformPushBridge
import dev.aura.mobile.domain.PushDisplaySpec
import dev.aura.mobile.domain.PushHandleOutcome
import dev.aura.mobile.domain.PushMessageProcessor
import dev.aura.mobile.domain.PushNotificationChannel
import dev.aura.mobile.domain.PushNotificationsCoordinator
import dev.aura.mobile.domain.PushRegistrationResult
import dev.aura.mobile.domain.UnifiedPushDistributorInfo
import dev.aura.mobile.domain.UnifiedPushEndpointResult
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.relay.RelayProtocol
import dev.aura.mobile.relay.toRelayRouteConfig
import dev.aura.mobile.security.AndroidSecureCredentialStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeoutOrNull
import org.unifiedpush.android.connector.FailedReason
import org.unifiedpush.android.connector.PushService
import org.unifiedpush.android.connector.UnifiedPush
import org.unifiedpush.android.connector.data.PushEndpoint
import org.unifiedpush.android.connector.data.PushMessage
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicReference
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

object AndroidPushNotifications {
    const val CHANNEL_APPROVALS = "aura_approvals"
    const val CHANNEL_TASKS = "aura_tasks"
    const val CHANNEL_PROACTIVE = "aura_proactive"

    const val EXTRA_EVENT_TYPE = "dev.aura.mobile.extra.EVENT_TYPE"
    const val EXTRA_REF_ID = "dev.aura.mobile.extra.REF_ID"
    internal const val UNIFIEDPUSH_INSTANCE = "default"
    internal const val WORK_WEEKLY_REFRESH = "aura_push_weekly_refresh"
    internal const val WORK_RETRY_REFRESH = "aura_push_retry_refresh"

    private const val LOG_TAG = "AuraPush"
    internal const val FCM_WAKELOCK_TIMEOUT_MS = 15_000L
    private val deduperRef = AtomicReference<PushDeliveryDeduper?>(null)
    private val firebaseInitLock = Any()

    fun isFirebaseConfigured(): Boolean =
        BuildConfig.FIREBASE_APP_ID.isNotBlank() &&
            BuildConfig.FIREBASE_API_KEY.isNotBlank() &&
            BuildConfig.FIREBASE_PROJECT_ID.isNotBlank() &&
            BuildConfig.FIREBASE_GCM_SENDER_ID.isNotBlank()

    fun ensureFirebaseInitialized(context: Context): Boolean {
        if (!isFirebaseConfigured()) return false
        val appContext = context.applicationContext
        return synchronized(firebaseInitLock) {
            val existing = runCatching { FirebaseApp.getApps(appContext) }.getOrDefault(emptyList())
            if (existing.isNotEmpty()) return@synchronized true
            val options = FirebaseOptions.Builder()
                .setApplicationId(BuildConfig.FIREBASE_APP_ID.trim())
                .setApiKey(BuildConfig.FIREBASE_API_KEY.trim())
                .setProjectId(BuildConfig.FIREBASE_PROJECT_ID.trim())
                .setGcmSenderId(BuildConfig.FIREBASE_GCM_SENDER_ID.trim())
                .build()
            runCatching {
                FirebaseApp.initializeApp(appContext, options)
                true
            }.getOrDefault(false)
        }
    }

    fun resetDeduper() {
        deduperRef.set(null)
    }

    fun ensureChannels(context: Context) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        val mgr = context.getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager ?: return

        val approvals = NotificationChannel(
            CHANNEL_APPROVALS,
            "Approvals and questions",
            NotificationManager.IMPORTANCE_HIGH,
        ).apply {
            description = "Questions, approvals, and incoming calls from Aura"
            setBypassDnd(true)
        }
        val tasks = NotificationChannel(
            CHANNEL_TASKS,
            "Completed work",
            NotificationManager.IMPORTANCE_DEFAULT,
        ).apply {
            description = "Finished jobs, ready changes, and update notices"
        }
        val proactive = NotificationChannel(
            CHANNEL_PROACTIVE,
            "Updates and reminders",
            NotificationManager.IMPORTANCE_DEFAULT,
        ).apply {
            description = "Scheduled briefs, watched items, and reminders"
        }
        mgr.createNotificationChannels(listOf(approvals, tasks, proactive))
    }

    fun hasNotificationPermission(context: Context): Boolean {
        val appContext = context.applicationContext
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            val granted = ContextCompat.checkSelfPermission(
                appContext,
                Manifest.permission.POST_NOTIFICATIONS,
            ) == PackageManager.PERMISSION_GRANTED
            if (!granted) return false
        }
        return NotificationManagerCompat.from(appContext).areNotificationsEnabled()
    }

    fun sharedDeduper(context: Context): PushDeliveryDeduper {
        val existing = deduperRef.get()
        if (existing != null) return existing
        val appContext = context.applicationContext
        val credStore = (appContext as? AuraApplication)?.container?.credentialStore as? AndroidSecureCredentialStore
            ?: AndroidSecureCredentialStore(appContext)
        val created = PushDeliveryDeduper(
            capacity = PushDeliveryDeduper.DEFAULT_CAPACITY,
            loadPersisted = { credStore.loadPushDedupeIds() },
            savePersisted = { ids -> credStore.savePushDedupeIds(ids) },
        )
        return if (deduperRef.compareAndSet(null, created)) created else deduperRef.get() ?: created
    }

    fun showNotification(context: Context, spec: PushDisplaySpec): Boolean {
        if (!hasNotificationPermission(context)) return false
        ensureChannels(context)

        val channelId = when (spec.channel) {
            PushNotificationChannel.APPROVALS -> CHANNEL_APPROVALS
            PushNotificationChannel.TASKS -> CHANNEL_TASKS
            PushNotificationChannel.PROACTIVE -> CHANNEL_PROACTIVE
        }
        val tapIntent = Intent(context, MainActivity::class.java).apply {
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
            putExtra(EXTRA_EVENT_TYPE, spec.event)
            putExtra(EXTRA_REF_ID, spec.ref)
        }
        val pendingIntent = PendingIntent.getActivity(
            context,
            spec.notificationId,
            tapIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )

        val builder = NotificationCompat.Builder(context, channelId)
            .setSmallIcon(R.drawable.ic_aura_notification)
            .setContentTitle(spec.title)
            .setPriority(if (spec.highPriority) NotificationCompat.PRIORITY_HIGH else NotificationCompat.PRIORITY_DEFAULT)
            .setSilent(false)
            .setCategory(
                when (spec.event) {
                    "incoming_call" -> NotificationCompat.CATEGORY_CALL
                    "approval" -> NotificationCompat.CATEGORY_ALARM
                    "reminder" -> NotificationCompat.CATEGORY_REMINDER
                    else -> NotificationCompat.CATEGORY_MESSAGE
                },
            )
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setAutoCancel(true)
            .setContentIntent(pendingIntent)

        if (spec.text.isNotEmpty()) {
            builder.setContentText(spec.text)
            builder.setStyle(NotificationCompat.BigTextStyle().bigText(spec.text))
        }

        return runCatching {
            NotificationManagerCompat.from(context).notify(spec.tag, spec.notificationId, builder.build())
            true
        }.getOrElse { err ->
            Log.w(LOG_TAG, "Failed to post notification: ${err.javaClass.simpleName}")
            false
        }
    }

    fun cancelNotification(context: Context, tag: String?, notificationId: Int) {
        runCatching {
            NotificationManagerCompat.from(context).cancel(tag, notificationId)
        }
    }

    internal suspend fun createMessageProcessor(
        context: Context,
        paired: PairedDeviceState,
    ): Pair<PushMessageProcessor, () -> Unit> {
        val (api, ownsClient) = resolveApiClient(context, paired)
        val appContext = context.applicationContext
        val processor = PushMessageProcessor(
            deduper = sharedDeduper(appContext),
            hasNotificationPermission = { hasNotificationPermission(appContext) },
            showNotification = { spec -> showNotification(appContext, spec) },
            cancelNotification = { tag, id -> cancelNotification(appContext, tag, id) },
            sendAck = { deliveryId, shown ->
                val client = api ?: return@PushMessageProcessor false
                try {
                    client.ackPushDelivery(paired.baseUrl, paired.credential, deliveryId, shown)
                    true
                } catch (c: CancellationException) {
                    throw c
                } catch (_: Exception) {
                    false
                }
            },
            triggerReregister = {
                if (paired.pushConsentGiven) {
                    triggerBackgroundReregister(appContext)
                }
            },
        )
        return processor to {
            if (ownsClient) {
                api?.close()
            }
        }
    }

    internal suspend fun triggerBackgroundReregister(context: Context) {
        val appContext = context.applicationContext
        val credStore = resolveCredentialStore(appContext)
        val paired = credStore.load() ?: return
        if (!paired.pushConsentGiven) return
        val (api, ownsClient) = resolveApiClient(appContext, paired)
        if (api == null) return
        try {
            val bridge = AndroidPushBridge(appContext)
            val coordinator = PushNotificationsCoordinator(
                api = api,
                credentialStore = credStore,
                platformPush = bridge,
                nowMs = { System.currentTimeMillis() },
            )
            coordinator.register(paired, markConsent = false)
        } finally {
            if (ownsClient) {
                api.close()
            }
        }
    }

    internal fun resolveCredentialStore(context: Context): SecureCredentialStore {
        val app = context.applicationContext as? AuraApplication
        return app?.container?.credentialStore ?: AndroidSecureCredentialStore(context.applicationContext)
    }

    internal fun resolveExecutionScope(context: Context): CoroutineScope {
        val app = context.applicationContext as? AuraApplication
        return app?.container?.appScope ?: CoroutineScope(SupervisorJob() + Dispatchers.IO)
    }

    internal suspend fun resolveApiClient(
        context: Context,
        paired: PairedDeviceState,
    ): Pair<AuraApiClient?, Boolean> {
        val app = context.applicationContext as? AuraApplication
        if (app != null) {
            app.container.relayManager?.setPersistentRoute(paired.toRelayRouteConfig())
            return app.container.apiClient to false
        }
        if (RelayProtocol.isRelaySyntheticUrl(paired.baseUrl)) {
            Log.w(LOG_TAG, "Relay container unavailable for synthetic relay host")
            return null to false
        }
        return AuraApiClient() to true
    }

    internal fun notifyLocalTestShown(context: Context, outcome: PushHandleOutcome) {
        if (outcome is PushHandleOutcome.Shown && outcome.spec.event == "test") {
            val app = context.applicationContext as? AuraApplication
            app?.container?.controller?.onLocalPushTestShown(outcome.spec.deliveryId)
        }
    }
}

internal object UnifiedPushRegistrationLatch {
    private val pending = AtomicReference<CompletableDeferred<UnifiedPushEndpointResult?>?>(null)

    fun begin(): CompletableDeferred<UnifiedPushEndpointResult?> {
        val next = CompletableDeferred<UnifiedPushEndpointResult?>()
        pending.getAndSet(next)?.complete(null)
        return next
    }

    fun hasPending(): Boolean = pending.get()?.isActive == true

    fun completeEndpoint(result: UnifiedPushEndpointResult): Boolean {
        val deferred = pending.getAndSet(null) ?: return false
        return deferred.complete(result)
    }

    fun completeFailure() {
        pending.getAndSet(null)?.complete(null)
    }

    fun clearIfSame(deferred: CompletableDeferred<UnifiedPushEndpointResult?>) {
        pending.compareAndSet(deferred, null)
    }
}

class AndroidPushBridge(
    context: Context,
) : PlatformPushBridge {
    private val appContext = context.applicationContext

    override fun hasNotificationPermission(): Boolean =
        AndroidPushNotifications.hasNotificationPermission(appContext)

    override fun isFirebaseConfigured(): Boolean =
        AndroidPushNotifications.isFirebaseConfigured()

    override fun firebaseProjectId(): String = BuildConfig.FIREBASE_PROJECT_ID.trim()

    override fun detectUnifiedPushDistributor(): UnifiedPushDistributorInfo? {
        val installed = runCatching { UnifiedPush.getDistributors(appContext) }.getOrDefault(emptyList())
        if (installed.isEmpty()) return null
        val saved = runCatching { UnifiedPush.getSavedDistributor(appContext) }.getOrNull()
        val chosenPkg = if (!saved.isNullOrBlank() && saved in installed) saved else installed.first()
        val label = resolveAppLabel(chosenPkg)
        return UnifiedPushDistributorInfo(packageName = chosenPkg, displayName = label)
    }

    override suspend fun getFirebaseToken(): String? {
        if (!AndroidPushNotifications.ensureFirebaseInitialized(appContext)) return null
        return try {
            val messaging = FirebaseMessaging.getInstance()
            messaging.isAutoInitEnabled = true
            messaging.token.awaitResult()?.trim()?.takeIf { it.isNotEmpty() }
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            null
        }
    }

    override suspend fun deleteFirebaseToken() {
        if (!AndroidPushNotifications.ensureFirebaseInitialized(appContext)) return
        try {
            val messaging = FirebaseMessaging.getInstance()
            messaging.isAutoInitEnabled = false
            messaging.deleteToken().awaitResult()
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
        }
    }

    override suspend fun registerUnifiedPush(
        distributorPackage: String,
        vapidPublicKey: String,
    ): UnifiedPushEndpointResult? {
        val deferred = UnifiedPushRegistrationLatch.begin()
        return try {
            UnifiedPush.saveDistributor(appContext, distributorPackage)
            UnifiedPush.register(
                context = appContext,
                instance = AndroidPushNotifications.UNIFIEDPUSH_INSTANCE,
                messageForDistributor = "Aura notifications",
                vapid = vapidPublicKey.trim().ifEmpty { null },
            )
            withTimeoutOrNull(20_000L) { deferred.await() }
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            null
        } finally {
            UnifiedPushRegistrationLatch.clearIfSame(deferred)
        }
    }

    override suspend fun unregisterUnifiedPush() {
        runCatching {
            UnifiedPush.unregister(appContext, AndroidPushNotifications.UNIFIEDPUSH_INSTANCE)
            UnifiedPush.removeDistributor(appContext)
        }
    }

    override fun scheduleWeeklyRefresh() {
        runCatching {
            val constraints = Constraints.Builder()
                .setRequiredNetworkType(NetworkType.CONNECTED)
                .build()
            val req = PeriodicWorkRequestBuilder<PushRefreshWorker>(7, TimeUnit.DAYS)
                .setConstraints(constraints)
                .build()
            WorkManager.getInstance(appContext).enqueueUniquePeriodicWork(
                AndroidPushNotifications.WORK_WEEKLY_REFRESH,
                ExistingPeriodicWorkPolicy.KEEP,
                req,
            )
            WorkManager.getInstance(appContext).cancelUniqueWork(AndroidPushNotifications.WORK_RETRY_REFRESH)
        }
    }

    override fun scheduleRetryRefresh() {
        runCatching {
            val constraints = Constraints.Builder()
                .setRequiredNetworkType(NetworkType.CONNECTED)
                .build()
            val req = OneTimeWorkRequestBuilder<PushRefreshWorker>()
                .setConstraints(constraints)
                .setBackoffCriteria(BackoffPolicy.EXPONENTIAL, 5, TimeUnit.MINUTES)
                .build()
            WorkManager.getInstance(appContext).enqueueUniqueWork(
                AndroidPushNotifications.WORK_RETRY_REFRESH,
                ExistingWorkPolicy.REPLACE,
                req,
            )
        }
    }

    override fun cancelScheduledRefresh() {
        runCatching {
            val wm = WorkManager.getInstance(appContext)
            wm.cancelUniqueWork(AndroidPushNotifications.WORK_WEEKLY_REFRESH)
            wm.cancelUniqueWork(AndroidPushNotifications.WORK_RETRY_REFRESH)
        }
    }

    override fun clearDeduper() {
        AndroidPushNotifications.resetDeduper()
    }

    private fun resolveAppLabel(packageName: String): String = runCatching {
        val pm = appContext.packageManager
        val appInfo = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            pm.getApplicationInfo(packageName, PackageManager.ApplicationInfoFlags.of(0))
        } else {
            @Suppress("DEPRECATION")
            pm.getApplicationInfo(packageName, 0)
        }
        pm.getApplicationLabel(appInfo).toString().trim().ifEmpty { packageName }
    }.getOrDefault(packageName)
}

class AuraFirebaseMessagingService : FirebaseMessagingService() {
    override fun onNewToken(token: String) {
        super.onNewToken(token)
        val appContext = applicationContext
        runBlocking(Dispatchers.IO) {
            withTimeoutOrNull(AndroidPushNotifications.FCM_WAKELOCK_TIMEOUT_MS) {
                try {
                    AndroidPushNotifications.triggerBackgroundReregister(appContext)
                } catch (c: CancellationException) {
                    throw c
                } catch (_: Exception) {
                }
            }
        }
    }

    override fun onMessageReceived(message: RemoteMessage) {
        super.onMessageReceived(message)
        val encoded = message.data["e"]?.trim().orEmpty()
        if (encoded.isEmpty()) return
        val appContext = applicationContext
        runBlocking(Dispatchers.IO) {
            withTimeoutOrNull(AndroidPushNotifications.FCM_WAKELOCK_TIMEOUT_MS) {
                val credStore = AndroidPushNotifications.resolveCredentialStore(appContext)
                val paired = credStore.load() ?: return@withTimeoutOrNull
                val (processor, cleanup) = AndroidPushNotifications.createMessageProcessor(appContext, paired)
                try {
                    val outcome = processor.handleGatewayMessage(paired, encoded)
                    AndroidPushNotifications.notifyLocalTestShown(appContext, outcome)
                } catch (c: CancellationException) {
                    throw c
                } catch (_: Exception) {
                } finally {
                    cleanup()
                }
            }
        }
    }
}

class AuraUnifiedPushService : PushService() {
    override fun onNewEndpoint(endpoint: PushEndpoint, instance: String) {
        val url = endpoint.url.trim()
        val p256dh = endpoint.pubKeySet?.pubKey?.trim().orEmpty()
        val auth = endpoint.pubKeySet?.auth?.trim().orEmpty()
        if (url.isEmpty() || p256dh.isEmpty() || auth.isEmpty()) {
            UnifiedPushRegistrationLatch.completeFailure()
            return
        }
        val result = UnifiedPushEndpointResult(url = url, p256dh = p256dh, auth = auth)
        if (UnifiedPushRegistrationLatch.completeEndpoint(result)) {
            return
        }
        val appContext = applicationContext
        AndroidPushNotifications.resolveExecutionScope(appContext).launch(Dispatchers.IO) {
            val credStore = AndroidPushNotifications.resolveCredentialStore(appContext)
            val paired = credStore.load() ?: return@launch
            if (!paired.pushConsentGiven) return@launch
            val (api, ownsClient) = AndroidPushNotifications.resolveApiClient(appContext, paired)
            if (api == null) return@launch
            try {
                val bridge = AndroidPushBridge(appContext)
                val coordinator = PushNotificationsCoordinator(
                    api = api,
                    credentialStore = credStore,
                    platformPush = bridge,
                    nowMs = { System.currentTimeMillis() },
                )
                coordinator.registerUnifiedPushEndpointDirect(
                    paired = paired,
                    endpoint = result,
                    distributor = bridge.detectUnifiedPushDistributor(),
                )
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
            } finally {
                if (ownsClient) {
                    api.close()
                }
            }
        }
    }

    override fun onMessage(message: PushMessage, instance: String) {
        val appContext = applicationContext
        AndroidPushNotifications.resolveExecutionScope(appContext).launch(Dispatchers.IO) {
            val credStore = AndroidPushNotifications.resolveCredentialStore(appContext)
            val paired = credStore.load() ?: return@launch
            val (processor, cleanup) = AndroidPushNotifications.createMessageProcessor(appContext, paired)
            try {
                val outcome = processor.handleUnifiedPushBytes(message.content, message.decrypted)
                AndroidPushNotifications.notifyLocalTestShown(appContext, outcome)
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
            } finally {
                cleanup()
            }
        }
    }

    override fun onRegistrationFailed(reason: FailedReason, instance: String) {
        UnifiedPushRegistrationLatch.completeFailure()
    }

    override fun onUnregistered(instance: String) {
        UnifiedPushRegistrationLatch.completeFailure()
        val appContext = applicationContext
        AndroidPushNotifications.resolveExecutionScope(appContext).launch(Dispatchers.IO) {
            val credStore = AndroidPushNotifications.resolveCredentialStore(appContext)
            val paired = credStore.load() ?: return@launch
            val (api, ownsClient) = AndroidPushNotifications.resolveApiClient(appContext, paired)
            try {
                if (api != null) {
                    try {
                        api.unregisterPush(paired.baseUrl, paired.credential)
                    } catch (c: CancellationException) {
                        throw c
                    } catch (_: Exception) {
                    }
                }
                credStore.save(
                    paired.copy(
                        pushProvider = null,
                        pushTarget = null,
                        pushRegisteredAtMs = 0L,
                        unifiedPushDistributor = null,
                        unifiedPushDistributorName = null,
                    ),
                )
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
            } finally {
                if (ownsClient) {
                    api?.close()
                }
            }
        }
    }
}

class PushRefreshWorker(
    appContext: Context,
    workerParams: WorkerParameters,
) : CoroutineWorker(appContext, workerParams) {
    override suspend fun doWork(): Result {
        val credStore = AndroidPushNotifications.resolveCredentialStore(applicationContext)
        val paired = credStore.load() ?: return Result.success()
        if (!paired.pushConsentGiven) return Result.success()
        val (api, ownsClient) = AndroidPushNotifications.resolveApiClient(applicationContext, paired)
        if (api == null) return Result.retry()
        return try {
            val bridge = AndroidPushBridge(applicationContext)
            val coordinator = PushNotificationsCoordinator(
                api = api,
                credentialStore = credStore,
                platformPush = bridge,
                nowMs = { System.currentTimeMillis() },
            )
            if (!bridge.hasNotificationPermission()) {
                coordinator.syncPermissionOnStart(paired)
                return Result.success()
            }
            when (coordinator.register(paired, markConsent = false)) {
                is PushRegistrationResult.Registered -> Result.success()
                PushRegistrationResult.ServiceUnreachable -> Result.retry()
                PushRegistrationResult.PermissionDenied,
                PushRegistrationResult.GatewayForbidden,
                PushRegistrationResult.Unavailable,
                -> Result.success()
            }
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            Result.retry()
        } finally {
            if (ownsClient) {
                api.close()
            }
        }
    }
}

private suspend fun <T> Task<T>.awaitResult(): T? = suspendCancellableCoroutine { cont ->
    addOnCompleteListener { task ->
        if (!cont.isActive) return@addOnCompleteListener
        if (task.isSuccessful) {
            cont.resume(task.result)
        } else {
            val err = task.exception
            if (err != null) cont.resumeWithException(err) else cont.resume(null)
        }
    }
}
