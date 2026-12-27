package dev.aura.mobile

import android.app.Application
import android.content.Context
import android.content.Intent
import android.os.Build
import androidx.fragment.app.FragmentActivity
import dev.aura.mobile.android.AndroidCrashReporter
import dev.aura.mobile.android.AndroidDeviceSpeechSynthesizer
import dev.aura.mobile.android.AndroidNetworkMonitor
import dev.aura.mobile.android.AndroidOnDeviceSpeechRecognizer
import dev.aura.mobile.android.AndroidPushBridge
import dev.aura.mobile.android.AndroidPushNotifications
import dev.aura.mobile.android.AndroidTalkAudioCoordinator
import dev.aura.mobile.android.AndroidVoicePlayer
import dev.aura.mobile.android.AndroidVoiceRecorder
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.domain.OperationCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.ReviewerCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.network.createPlatformHttpEngine
import dev.aura.mobile.node.AndroidPlatformNodeExecutor
import dev.aura.mobile.relay.RelayHttpClientEngine
import dev.aura.mobile.relay.RelayTransportManager
import dev.aura.mobile.security.AndroidHardwareKeyStore
import dev.aura.mobile.security.AndroidSecureCredentialStore
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.storage.AndroidEncryptedLocalStore
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.update.createPlatformAppUpdateManager
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import java.util.concurrent.atomic.AtomicReference

interface ActivityHostHandle {
    val fragmentActivity: FragmentActivity?
    val isActivityForeground: Boolean
        get() = fragmentActivity != null
    suspend fun requestMediaProjectionConsent(): Pair<Int, Intent>? = null
}

class AuraAppContainer(
    val appScope: CoroutineScope,
    val credentialStore: SecureCredentialStore,
    val hardwareKeyStore: HardwareKeyStore,
    val localStore: AuraLocalStore,
    val apiClient: AuraApiClient,
    val realtimeClient: AuraRealtimeClient,
    val controller: AuraAppController,
    val relayManager: RelayTransportManager? = null,
    val talkAudioCoordinator: AndroidTalkAudioCoordinator? = null,
    val networkMonitor: AndroidNetworkMonitor? = null,
    private val activitySlot: AtomicReference<ActivityHostHandle?> = AtomicReference(null),
    private val onCloseLocalStore: () -> Unit = {},
) : AutoCloseable {
    companion object {
        fun create(context: Context): AuraAppContainer {
            val appContext = context.applicationContext
            val appScope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
            val activitySlot = AtomicReference<ActivityHostHandle?>(null)

            val credentialStore = AndroidSecureCredentialStore(appContext)
            val localStore = AndroidEncryptedLocalStore(appContext, credentialStore)
            val hardwareKeyStore = AndroidHardwareKeyStore(appContext) { activitySlot.get()?.fragmentActivity }

            lateinit var appController: AuraAppController
            lateinit var talkCoordinator: AndroidTalkAudioCoordinator

            val voicePlayer = AndroidVoicePlayer(
                onPlaybackRms = { rms -> appController.onPlaybackRmsUpdated(rms) },
            )
            val onDeviceSpeechRecognizer = AndroidOnDeviceSpeechRecognizer(appContext)
            val deviceSpeechSynthesizer = AndroidDeviceSpeechSynthesizer(appContext)

            val directEngine = createPlatformHttpEngine()
            val relayManager = RelayTransportManager(directEngine = directEngine)
            val httpEngine = RelayHttpClientEngine(
                directDelegate = directEngine,
                relayManager = relayManager,
            )

            val apiClient = AuraApiClient(
                engine = httpEngine,
                onDeviceRevoked = { appController.handleRevoked() },
                onUnexpectedError = { statusCode, errorCode, path, message ->
                    appController.reportClientApiError(statusCode, errorCode, path, message)
                },
                onClientUpgradeRequired = { err ->
                    appController.handleClientUpgradeRequired(err)
                },
            )
            val realtimeClient = AuraRealtimeClient(
                httpClient = apiClient.httpClient,
                onCursorAdvance = { epoch, seq -> credentialStore.updateCursor(epoch, seq) },
                onDeviceRevoked = { appController.handleRevoked() },
                onUpgradeRequired = { event ->
                    appController.handleClientUpgradeRequired(
                        minVersion = event.minVersion,
                        currentVersion = event.currentVersion,
                        platform = event.platform,
                        downloadUrl = event.downloadUrl,
                        message = event.message,
                    )
                },
                ioDispatcher = Dispatchers.IO,
            )

            val pairing = PairingCoordinator(apiClient, hardwareKeyStore, credentialStore, relayManager = relayManager)
            val outbox = OutboxCoordinator(apiClient, localStore, credentialStore) { System.currentTimeMillis() }
            val approvals = ApprovalCoordinator(apiClient, hardwareKeyStore, credentialStore, localStore)
            val operations = OperationCoordinator(apiClient, hardwareKeyStore, credentialStore, localStore) { System.currentTimeMillis() }
            val reviewer = ReviewerCoordinator(apiClient, hardwareKeyStore, credentialStore)
            val configControl = ConfigControlCoordinator(apiClient, hardwareKeyStore, credentialStore)
            val revocation = RevocationCoordinator(realtimeClient, localStore, credentialStore, hardwareKeyStore)
            val platformNodeExecutor = AndroidPlatformNodeExecutor(
                context = appContext,
                localStore = localStore,
                lifecycleOwnerProvider = { activitySlot.get()?.fragmentActivity },
                isForegroundProvider = { activitySlot.get()?.isActivityForeground == true },
                mediaProjectionConsentRequester = { activitySlot.get()?.requestMediaProjectionConsent() },
            )

            val appUpdateManager = createPlatformAppUpdateManager(appContext)
            val platformPushBridge = AndroidPushBridge(appContext)

            appController = AuraAppController(
                scope = appScope,
                api = apiClient,
                realtime = realtimeClient,
                localStore = localStore,
                credentialStore = credentialStore,
                pairingCoordinator = pairing,
                outboxCoordinator = outbox,
                approvalCoordinator = approvals,
                revocationCoordinator = revocation,
                operationCoordinator = operations,
                reviewerCoordinator = reviewer,
                configControlCoordinator = configControl,
                platformNodeExecutor = platformNodeExecutor,
                deviceNameProvider = { "${Build.MANUFACTURER} ${Build.MODEL}".trim().take(80) },
                platformName = "android",
                onOutboundAudioFrame = { frame -> voicePlayer.playFrame(frame) },
                onStopAudioPlayback = { voicePlayer.stopAndFlush() },
                deviceSpeechSynthesizer = deviceSpeechSynthesizer,
                pendingCrashStore = AndroidCrashReporter.pendingCrashStore(appContext),
                appUpdateManager = appUpdateManager,
                relayManager = relayManager,
                platformPush = platformPushBridge,
                nowMs = { System.currentTimeMillis() },
            )

            val voiceRecorder = AndroidVoiceRecorder(
                scope = appScope,
                onPcmChunk = { seq, bytes, eou -> appController.sendPcmAudioChunk(seq, bytes, eou) },
                onMicRms = { rms -> appController.onMicRmsUpdated(rms) },
                onBargeInDetected = { talkCoordinator.onVadBargeInDetected() },
                isPlaybackActive = { appController.state.value.talk.isSpeaking },
                isBargeInEnabled = {
                    val st = appController.state.value
                    talkCoordinator.isAcousticBargeInAllowed(st.talk, st.talkPreferences)
                },
            )
            talkCoordinator = AndroidTalkAudioCoordinator(
                context = appContext,
                scope = appScope,
                controller = appController,
                recorder = voiceRecorder,
                player = voicePlayer,
                speechRecognizer = onDeviceSpeechRecognizer,
                speechSynthesizer = deviceSpeechSynthesizer,
            )

            val networkMonitor = AndroidNetworkMonitor(appContext) {
                realtimeClient.reconnectIfNeeded()
            }
            networkMonitor.start()

            return AuraAppContainer(
                appScope = appScope,
                credentialStore = credentialStore,
                hardwareKeyStore = hardwareKeyStore,
                localStore = localStore,
                apiClient = apiClient,
                realtimeClient = realtimeClient,
                controller = appController,
                relayManager = relayManager,
                talkAudioCoordinator = talkCoordinator,
                networkMonitor = networkMonitor,
                activitySlot = activitySlot,
                onCloseLocalStore = { localStore.close() },
            )
        }
    }

    val currentActivityHost: ActivityHostHandle?
        get() = activitySlot.get()

    val currentActivity: FragmentActivity?
        get() = activitySlot.get()?.fragmentActivity

    fun attachActivity(host: ActivityHostHandle) {
        activitySlot.set(host)
    }

    fun detachActivity(host: ActivityHostHandle) {
        activitySlot.compareAndSet(host, null)
    }

    fun onAppForegrounded() {
        controller.onAppForegrounded()
        controller.onAppForegroundChanged(true)
        controller.refreshNodePermissions()
    }

    fun onAppBackgrounded() {
        controller.onAppForegroundChanged(false)
        controller.onAppBackgrounded()
        talkAudioCoordinator?.stopAllAudio(stopPlayback = false)
    }

    fun flushCursorOnConfigurationChange() {
        realtimeClient.flushCursorAsync(appScope)
    }

    override fun close() {
        activitySlot.set(null)
        networkMonitor?.close()
        talkAudioCoordinator?.release()
        apiClient.close()
        onCloseLocalStore()
        appScope.cancel()
    }
}

class AuraApplication : Application() {
    val container: AuraAppContainer by lazy { AuraAppContainer.create(this) }

    override fun onCreate() {
        super.onCreate()
        AndroidCrashReporter.install(this)
        AndroidPushNotifications.ensureChannels(this)
        AndroidPushNotifications.ensureFirebaseInitialized(this)
    }

    override fun onTerminate() {
        container.close()
        super.onTerminate()
    }
}
