package dev.aura.mobile

import android.Manifest
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.provider.OpenableColumns
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity
import androidx.lifecycle.lifecycleScope
import dev.aura.mobile.android.AndroidAppLock
import dev.aura.mobile.android.AndroidCrashReporter
import dev.aura.mobile.android.AndroidPushNotifications
import dev.aura.mobile.android.AndroidQrScannerView
import dev.aura.mobile.android.AndroidVoicePlayer
import dev.aura.mobile.android.AndroidVoiceRecorder
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.security.AndroidHardwareKeyStore
import dev.aura.mobile.security.AndroidSecureCredentialStore
import dev.aura.mobile.storage.AndroidEncryptedLocalStore
import dev.aura.mobile.ui.screens.AuraAppRoot
import dev.aura.mobile.ui.state.AuraAppController
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.ByteArrayOutputStream

class MainActivity : FragmentActivity() {
    private lateinit var controller: AuraAppController
    private lateinit var apiClient: AuraApiClient
    private lateinit var realtimeClient: AuraRealtimeClient
    private lateinit var voiceRecorder: AndroidVoiceRecorder
    private lateinit var voicePlayer: AndroidVoicePlayer

    private val pickAttachmentLauncher =
        registerForActivityResult(ActivityResultContracts.GetContent()) { uri: Uri? ->
            if (uri != null) {
                readAndUploadAttachment(uri)
            }
        }

    private val notificationPermissionLauncher =
        registerForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
            if (!granted) {
                controller.showToast("Notifications disabled — Aura cannot alert proactively")
            }
        }

    private val audioPermissionLauncher =
        registerForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
            if (granted) {
                voiceRecorder.start()
            } else {
                controller.showToast("Microphone permission required for Voice Mode")
            }
        }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        AndroidPushNotifications.ensureChannels(applicationContext)

        val credentialStore = AndroidSecureCredentialStore(applicationContext)
        val localStore = AndroidEncryptedLocalStore(applicationContext, credentialStore)
        val hardwareKeyStore = AndroidHardwareKeyStore { this }
        voicePlayer = AndroidVoicePlayer()

        lateinit var appController: AuraAppController
        apiClient = AuraApiClient(
            onDeviceRevoked = { appController.handleRevoked() },
        )
        realtimeClient = AuraRealtimeClient(
            httpClient = apiClient.httpClient,
            onCursorAdvance = { epoch, seq -> credentialStore.updateCursor(epoch, seq) },
            onDeviceRevoked = { appController.handleRevoked() },
        )

        val pairing = PairingCoordinator(apiClient, hardwareKeyStore, credentialStore)
        val outbox = OutboxCoordinator(apiClient, localStore, credentialStore) { System.currentTimeMillis() }
        val approvals = ApprovalCoordinator(apiClient, hardwareKeyStore, credentialStore, localStore)
        val revocation = RevocationCoordinator(realtimeClient, localStore, credentialStore, hardwareKeyStore)

        appController = AuraAppController(
            scope = lifecycleScope,
            api = apiClient,
            realtime = realtimeClient,
            localStore = localStore,
            credentialStore = credentialStore,
            pairingCoordinator = pairing,
            outboxCoordinator = outbox,
            approvalCoordinator = approvals,
            revocationCoordinator = revocation,
            deviceNameProvider = { "${Build.MANUFACTURER} ${Build.MODEL}".trim().take(80) },
            platformName = "android",
            onOutboundAudioFrame = { frame -> voicePlayer.playFrame(frame) },
        )
        controller = appController
        voiceRecorder = AndroidVoiceRecorder(lifecycleScope) { seq, bytes, eou ->
            controller.sendPcmAudioChunk(seq, bytes, eou)
        }

        val pairUri = extractPairUri(intent)
        controller.start(deepLinkPairUri = pairUri)
        dispatchNotificationDeepLink(intent)
        val previousCrash = AndroidCrashReporter.readLastCrash(applicationContext)

        setContent {
            AuraAppRoot(
                controller = controller,
                qrScannerSlot = { onScanned -> AndroidQrScannerView(onScanned = onScanned) },
                onPickPhoto = { pickAttachmentLauncher.launch("image/*") },
                onPickFile = { pickAttachmentLauncher.launch("*/*") },
                onCopyText = { text -> copyToClipboard(text) },
                onShareText = { text -> sharePlainText(text) },
                onRequestPushPermission = { requestNotificationsPermissionIfNeeded() },
                onUnlockAppBiometric = {
                    AndroidAppLock.authenticate(
                        activity = this,
                        onUnlocked = { controller.unlockAppLock() },
                        onError = { msg -> controller.showToast(msg) },
                    )
                },
                onStopVoicePlayback = { voicePlayer.stopAndFlush() },
                onVoiceStateChanged = { active, muted ->
                    if (active && !muted) {
                        ensureMicAndStartVoice()
                    } else {
                        voiceRecorder.stop()
                        if (!active) voicePlayer.stopAndFlush()
                    }
                },
                initialCrashReport = previousCrash,
                onDismissCrashReport = { AndroidCrashReporter.clearLastCrash(applicationContext) },
            )
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        val pairUri = extractPairUri(intent)
        if (!pairUri.isNullOrBlank()) {
            controller.verifyPairingUri(pairUri)
        }
        dispatchNotificationDeepLink(intent)
    }

    override fun onDestroy() {
        voiceRecorder.stop()
        voicePlayer.release()
        realtimeClient.disconnect()
        apiClient.close()
        super.onDestroy()
    }

    private fun extractPairUri(intent: Intent?): String? {
        val data = intent?.dataString ?: return null
        return if (data.startsWith("aura://pair?")) data else null
    }

    private fun dispatchNotificationDeepLink(intent: Intent?) {
        val eventType = intent?.getStringExtra(AndroidPushNotifications.EXTRA_EVENT_TYPE) ?: return
        val refId = intent.getStringExtra(AndroidPushNotifications.EXTRA_REF_ID).orEmpty()
        controller.handleDeepLink(eventType, refId)
    }

    private fun copyToClipboard(text: String) {
        val cm = getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return
        cm.setPrimaryClip(ClipData.newPlainText("Aura", text))
    }

    private fun sharePlainText(text: String) {
        val sendIntent = Intent(Intent.ACTION_SEND).apply {
            type = "text/plain"
            putExtra(Intent.EXTRA_TEXT, text)
        }
        startActivity(Intent.createChooser(sendIntent, "Share from Aura"))
    }

    private fun requestNotificationsPermissionIfNeeded() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            val granted = ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS) ==
                PackageManager.PERMISSION_GRANTED
            if (!granted) {
                notificationPermissionLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
            }
        }
    }

    private fun ensureMicAndStartVoice() {
        val granted = ContextCompat.checkSelfPermission(this, Manifest.permission.RECORD_AUDIO) ==
            PackageManager.PERMISSION_GRANTED
        if (granted) {
            voiceRecorder.start()
        } else {
            audioPermissionLauncher.launch(Manifest.permission.RECORD_AUDIO)
        }
    }

    private fun readAndUploadAttachment(uri: Uri) {
        lifecycleScope.launch {
            val result = withContext(Dispatchers.IO) {
                runCatching {
                    val mime = contentResolver.getType(uri) ?: "application/octet-stream"
                    val name = queryFilename(uri) ?: "attachment.bin"
                    val maxBytes = AuraApiClient.MAX_ATTACHMENT_BYTES
                    val out = ByteArrayOutputStream()
                    contentResolver.openInputStream(uri)?.use { input ->
                        val buf = ByteArray(16 * 1024)
                        var total = 0
                        while (true) {
                            val n = input.read(buf)
                            if (n <= 0) break
                            total += n
                            if (total > maxBytes) {
                                throw IllegalArgumentException("File exceeds 25 MiB limit")
                            }
                            out.write(buf, 0, n)
                        }
                    } ?: throw IllegalArgumentException("Unable to read selected file")
                    Triple(name, mime, out.toByteArray())
                }
            }
            result.onSuccess { (name, mime, bytes) ->
                controller.uploadAttachment(name, mime, bytes)
            }.onFailure { err ->
                controller.showToast(err.message ?: "Failed to read attachment")
            }
        }
    }

    private fun queryFilename(uri: Uri): String? {
        return contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { c ->
            if (c.moveToFirst()) c.getString(0) else null
        }
    }
}
